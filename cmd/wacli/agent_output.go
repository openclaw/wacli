package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/spf13/cobra"
)

// agentOutput holds the fork's output options for agents.
type agentOutput struct {
	compact bool
	maxText int
}

var agentOut agentOutput

func addAgentOutputFlags(root *cobra.Command) {
	agentOut = agentOutput{}
	root.PersistentFlags().BoolVar(&agentOut.compact, "compact", false, "with --json: short snake_case messages (id, chat, from, from_name, ts, text…), empty fields left out, sender names filled in")
	root.PersistentFlags().IntVar(&agentOut.maxText, "max-text", 0, "with --compact: cut message text to this many characters (0 = no limit)")
}

// installAgentOutput turns compaction on for this run when asked.
func installAgentOutput(flags *rootFlags) {
	if !agentOut.compact || !flags.asJSON {
		out.Transform = nil
		return
	}
	names := &senderNames{flags: flags}
	maxText := agentOut.maxText
	out.Transform = func(data any) any { return compactJSON(data, names, maxText) }
}

// compactJSON rewrites every message object in data (anything with MsgID and
// ChatJID) into the compact shape, and turns a null "messages" into [].
func compactJSON(data any, names *senderNames, maxText int) any {
	b, err := json.Marshal(data)
	if err != nil {
		return data
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return data
	}
	return walkCompact(v, names, maxText)
}

func walkCompact(v any, names *senderNames, maxText int) any {
	switch t := v.(type) {
	case map[string]any:
		if _, ok := t["MsgID"]; ok {
			if _, ok := t["ChatJID"]; ok {
				return compactMessage(t, names, maxText)
			}
		}
		for k, val := range t {
			if k == "messages" && val == nil {
				t[k] = []any{}
				continue
			}
			t[k] = walkCompact(val, names, maxText)
		}
		return t
	case []any:
		for i := range t {
			t[i] = walkCompact(t[i], names, maxText)
		}
		return t
	}
	return v
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return strings.TrimSpace(s)
}

func truthy(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

func compactMessage(m map[string]any, names *senderNames, maxText int) map[string]any {
	c := map[string]any{"id": str(m, "MsgID"), "chat": str(m, "ChatJID"), "ts": m["Timestamp"]}
	set := func(k, v string) {
		if v != "" {
			c[k] = v
		}
	}
	flag := func(k string, v bool) {
		if v {
			c[k] = true
		}
	}
	set("chat_name", str(m, "ChatName"))
	if truthy(m, "FromMe") {
		c["me"] = true
	} else {
		from := str(m, "SenderJID")
		set("from", from)
		name := str(m, "SenderName")
		if name == "" || name == from {
			name = names.lookup(from)
		}
		set("from_name", name)
	}
	text := str(m, "Text")
	if text == "" {
		text = str(m, "DisplayText")
	}
	set("text", clipText(text, maxText))
	set("media", str(m, "MediaType"))
	set("file", str(m, "Filename"))
	set("caption", clipText(str(m, "MediaCaption"), maxText))
	set("reply_to", str(m, "quoted_msg_id"))
	set("reaction", str(m, "ReactionEmoji"))
	set("reaction_to", str(m, "ReactionToID"))
	flag("forwarded", truthy(m, "IsForwarded"))
	flag("edited", truthy(m, "Edited"))
	flag("deleted", truthy(m, "Revoked") || truthy(m, "DeletedForMe"))
	flag("starred", truthy(m, "Starred"))
	if s := str(m, "Snippet"); s != "" && s != text {
		c["snippet"] = s
	}
	return c
}

func clipText(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + fmt.Sprintf("… [+%d chars]", len(r)-max)
}

// senderNames finds a readable name for a sender JID in the local contacts,
// once per JID and run.
type senderNames struct {
	flags *rootFlags
	once  sync.Once
	db    *store.DB
	mu    sync.Mutex
	cache map[string]string
}

func (s *senderNames) open() {
	dir, err := resolveStoreDir(s.flags)
	if err != nil {
		return
	}
	path := filepath.Join(dir, "wacli.db")
	if _, err := os.Stat(path); err != nil {
		return
	}
	if db, err := store.OpenReadOnly(path); err == nil {
		s.db = db
	}
}

func (s *senderNames) lookup(jid string) string {
	if jid == "" {
		return ""
	}
	s.once.Do(s.open)
	if s.db == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		s.cache = map[string]string{}
	}
	if name, ok := s.cache[jid]; ok {
		return name
	}
	name := ""
	if c, err := s.db.GetContact(jid); err == nil {
		for _, n := range []string{c.Alias, c.SystemName, c.Name} {
			if strings.TrimSpace(n) != "" {
				name = strings.TrimSpace(n)
				break
			}
		}
	}
	s.cache[jid] = name
	return name
}

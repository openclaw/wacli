package main

import (
	"strings"
	"testing"

	"github.com/openclaw/wacli/internal/guard"
	"github.com/spf13/cobra"
)

// readRuns gives each read-classed command arguments that get it past flag
// parsing, so it reaches its RunE against an empty store.
var readRuns = map[string][]string{
	"accounts list":            nil,
	"accounts show":            {"personal"},
	"auth status":              nil,
	"calls list":               nil,
	"chats list":               nil,
	"chats show":               {"--jid", "123@s.whatsapp.net"},
	"contacts search":          {"x"},
	"contacts show":            {"--jid", "123@s.whatsapp.net"},
	"contacts resolve":         {"123"},
	"groups list":              nil,
	"groups participants list": {"--jid", "123@g.us"},
	"groups requests list":     {"--jid", "123@g.us"},
	"history coverage":         nil,
	"messages list":            nil,
	"messages search":          {"x"},
	"messages show":            {"--chat", "123@s.whatsapp.net", "--id", "x"},
	"messages context":         {"--chat", "123@s.whatsapp.net", "--id", "x"},
	"messages starred":         nil,
	"messages export":          nil,
	"messages changes":         {"--checkpoint"},
	"poll show":                {"--to", "123@s.whatsapp.net", "--id", "x"},
	"polls list":               nil,
	"store stats":              nil,
	"write-access":             nil,
	"inbox":                    nil,
}

var readSkip = map[string]bool{"": true, "help": true, "completion": true, "docs": true, "version": true}

// TestReadCommandsNeverWrite runs every read-classed command with the run-time
// class check on: one that reaches requireWritable() is misclassified.
func TestReadCommandsNeverWrite(t *testing.T) {
	guard.StrictClassCheck = true
	t.Cleanup(func() { guard.StrictClassCheck = false })
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		path := commandPath(c)
		if !c.Runnable() || readSkip[path] || guard.Classify(path) != guard.Read {
			return
		}
		args, ok := readRuns[path]
		if !ok {
			t.Errorf("read command %q has no entry in readRuns", path)
			return
		}
		argv := append([]string{"--store", t.TempDir(), "--timeout", "2s"}, strings.Fields(path)...)
		err := execute(append(argv, args...))
		if err != nil && strings.Contains(err.Error(), "classified as read") {
			t.Errorf("%q writes: classify it local or outbound in internal/guard/classify.go", path)
		}
	}
	walk(buildRootCmd(&rootFlags{}))
}

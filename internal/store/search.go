package store

import (
	"fmt"
	"strings"
	"time"
)

type SearchMessagesParams struct {
	key       *messagePageKey
	Query     string
	ChatJID   string
	ChatJIDs  []string
	From      string
	Limit     int
	Before    *time.Time
	After     *time.Time
	HasMedia  bool
	Type      string
	Forwarded bool
	Starred   bool
}

func (d *DB) SearchMessages(p SearchMessagesParams) ([]Message, error) {
	if strings.TrimSpace(p.Query) == "" {
		return nil, fmt.Errorf("query is required")
	}
	msgType := normalizedMessageType(p.Type)
	if msgType != "" && !validSearchMessageType(msgType) {
		return nil, fmt.Errorf("unsupported message type %q", p.Type)
	}
	if p.HasMedia && msgType == "text" {
		return nil, fmt.Errorf("cannot combine has-media with type=text")
	}
	if p.Limit <= 0 {
		p.Limit = 50
	}

	if d.ftsEnabled {
		return d.searchFTS(p)
	}
	return d.searchLIKE(p)
}

// escapeLIKE escapes SQL LIKE wildcard characters (%, _) and the escape
// character itself so that user input is treated as a literal string (#56).
func escapeLIKE(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func likeContains(s string) string {
	return "%" + escapeLIKE(s) + "%"
}

// Only labels and links are searchable, never IDs or serialized JSON keys.
// The leading space separates the first label from the indexed display text.
func buttonSearchText(column string) string {
	return `CASE WHEN json_valid(` + column + `) THEN COALESCE((
		SELECT group_concat(' ' || COALESCE(b.value->>'display_text','') || ' ' || COALESCE(b.value->>'url',''), '')
		FROM json_each(` + column + `) b WHERE b.type='object'
	), '') ELSE '' END`
}

func (d *DB) searchLIKE(p SearchMessagesParams) ([]Message, error) {
	query := `
		SELECT ` + d.messageSelectColumns("") + `
		FROM messages m
		LEFT JOIN chats c ON c.jid = m.chat_jid
		LEFT JOIN starred s ON s.chat_jid = m.chat_jid AND s.msg_id = m.msg_id
	WHERE m.deleted_at IS NULL AND (LOWER(m.text) LIKE LOWER(?) ESCAPE '\' OR LOWER(m.display_text) LIKE LOWER(?) ESCAPE '\' OR LOWER(m.media_caption) LIKE LOWER(?) ESCAPE '\' OR LOWER(m.filename) LIKE LOWER(?) ESCAPE '\' OR LOWER(COALESCE(m.chat_name,'')) LIKE LOWER(?) ESCAPE '\' OR LOWER(COALESCE(m.sender_name,'')) LIKE LOWER(?) ESCAPE '\' OR LOWER(COALESCE(c.name,'')) LIKE LOWER(?) ESCAPE '\'
		OR (m.buttons IS NOT NULL AND LOWER(` + buttonSearchText("m.buttons") + `) LIKE LOWER(?) ESCAPE '\'))`
	// Escape wildcards before wrapping in % so user input is literal (#56).
	needle := likeContains(p.Query)
	args := []any{needle, needle, needle, needle, needle, needle, needle, needle}
	query, args = applyMessageFilters(query, args, p)
	if p.key != nil {
		query += ` AND (m.ts<? OR (m.ts=? AND m.rowid<?))`
		args = append(args, p.key.ts, p.key.ts, p.key.row)
	}
	query += " ORDER BY m.ts DESC, m.rowid DESC LIMIT ?"
	args = append(args, p.Limit)
	return d.scanMessages(query, args...)
}

// sanitizeFTSQuery converts a raw user query into a safe FTS5 expression by
// quoting each whitespace-delimited token individually. This prevents FTS5
// query-syntax injection (AND/OR/NOT/NEAR/column filters) while preserving
// intuitive multi-word search: "hello world" matches messages containing both
// words (implicit AND), not necessarily as an exact phrase.
func sanitizeFTSQuery(q string) string {
	tokens := strings.Fields(q)
	if len(tokens) == 0 {
		return `""`
	}
	quoted := make([]string, len(tokens))
	for i, tok := range tokens {
		// Escape embedded double-quotes by doubling them (FTS5 convention).
		quoted[i] = `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " ")
}

func (d *DB) searchFTS(p SearchMessagesParams) ([]Message, error) {
	query := `
		SELECT ` + d.messageSelectColumns("snippet(messages_fts, 0, '[', ']', '…', 12)") + `,bm25(messages_fts)` + `
		FROM messages_fts
		JOIN messages m ON messages_fts.rowid = m.rowid
		LEFT JOIN chats c ON c.jid = m.chat_jid
		LEFT JOIN starred s ON s.chat_jid = m.chat_jid AND s.msg_id = m.msg_id
		WHERE messages_fts MATCH ? AND m.deleted_at IS NULL`
	// Sanitize to prevent FTS5 query-syntax injection (#57).
	// Each token is individually quoted so multi-word queries still work
	// as implicit AND (both words present, any order).
	args := []any{sanitizeFTSQuery(p.Query)}
	query, args = applyMessageFilters(query, args, p)
	if p.key != nil {
		query += ` AND (bm25(messages_fts)>? OR (bm25(messages_fts)=? AND m.rowid<?))`
		args = append(args, p.key.score, p.key.score, p.key.row)
	}
	query += " ORDER BY bm25(messages_fts), m.rowid DESC LIMIT ?"
	args = append(args, p.Limit)
	return scanMessagesFrom(d.readQuery(), true, query, args...)
}

func applyMessageFilters(query string, args []any, p SearchMessagesParams) (string, []any) {
	query, args = appendStringFilter(query, args, "m.chat_jid", p.ChatJID, p.ChatJIDs)
	if strings.TrimSpace(p.From) != "" {
		query += " AND m.sender_jid = ?"
		args = append(args, p.From)
	}
	if p.After != nil {
		query += " AND m.ts > ?"
		args = append(args, unix(*p.After))
	}
	if p.Before != nil {
		query += " AND m.ts < ?"
		args = append(args, unix(*p.Before))
	}
	if p.HasMedia {
		query += " AND COALESCE(m.media_type,'') != ''"
	}
	if p.Forwarded {
		query += " AND m.is_forwarded = 1"
	}
	if p.Starred {
		query += " AND s.msg_id IS NOT NULL"
	}
	if msgType := normalizedMessageType(p.Type); msgType != "" {
		if msgType == "text" {
			query += " AND COALESCE(m.media_type,'') = ''"
		} else {
			query += " AND LOWER(COALESCE(m.media_type,'')) = ?"
			args = append(args, msgType)
		}
	}
	return query, args
}

func normalizedMessageType(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func validSearchMessageType(s string) bool {
	switch s {
	case "text", "image", "video", "audio", "document":
		return true
	default:
		return false
	}
}

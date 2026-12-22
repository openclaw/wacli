package app

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"go.mau.fi/whatsmeow/types/events"
)

// Exact message ranges describe a handled prefix, including when its echo is
// persisted before local completion or replayed after restart. Their events do
// not carry the originating CLI flags, so preserve an existing marker whenever
// newer readable rows remain. Timestamp-only events keep their legacy behavior.
func clearChatUnreadFromEvent(db *store.DB, chat string, through time.Time, ids []string, at time.Time) error {
	return clearChatUnreadInOrder(db, chat, through, ids, at, time.Time{})
}

func clearChatUnreadInOrder(db *store.DB, chat string, through time.Time, ids []string, at, received time.Time) error {
	var latest time.Time
	named := false
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		named = true
		ts, err := db.ReceiptAnchorTimestamp(chat, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if ts.After(latest) {
			latest = ts
		}
	}
	// Phone and local timestamps can differ for the same outgoing message.
	if !latest.IsZero() {
		through = latest
	}
	if !received.IsZero() {
		return db.ApplySnapshotRead(chat, through, ids, at, received)
	}
	return db.ClearChatUnreadThroughAt(chat, through, ids, named, at)
}

func markChatAsReadPosition(evt *events.MarkChatAsRead) (time.Time, []string) {
	r := evt.Action.GetMessageRange()
	ts := r.GetLastMessageTimestamp()
	var ids []string
	for _, m := range r.GetMessages() {
		if id := m.GetKey().GetID(); id != "" {
			ids = append(ids, id)
		}
		if m.GetTimestamp() > ts {
			ts = m.GetTimestamp()
		}
	}
	if ts > 0 {
		return time.Unix(ts, 0), ids
	}
	return evt.Timestamp, ids
}

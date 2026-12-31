package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Participant change actions, as WhatsApp reports them in group notifications.
const (
	GroupParticipantJoin    = "join"
	GroupParticipantLeave   = "leave"
	GroupParticipantPromote = "promote"
	GroupParticipantDemote  = "demote"
)

// GroupParticipantEvent is one observed membership change in a group. EventAt
// is WhatsApp's time for the change; ObservedAt is when this store first
// recorded it, which is later for changes replayed after a reconnect.
type GroupParticipantEvent struct {
	ID             int64     `json:"id"`
	GroupJID       string    `json:"group_jid"`
	ParticipantJID string    `json:"participant_jid"`
	Action         string    `json:"action"`
	ActorJID       string    `json:"actor_jid,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	EventAt        time.Time `json:"event_at"`
	ObservedAt     time.Time `json:"observed_at"`
}

// GroupParticipantEventFilter selects events for one group. A zero Since
// keeps every event; Limit <= 0 keeps every match.
type GroupParticipantEventFilter struct {
	GroupJID string
	Since    time.Time
	Limit    int
}

// The journal is separate from group_participants: it never adds, removes or
// changes a roster row. It has no age or size limit and is deleted only with
// the group's local data (groups prune, chats cleanup, store cleanup).
func migrateGroupParticipantEvents(d *DB) error {
	if _, err := d.sql.Exec(`CREATE TABLE IF NOT EXISTS group_participant_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 group_jid TEXT NOT NULL,
 participant_jid TEXT NOT NULL,
 action TEXT NOT NULL CHECK (action IN ('join','leave','promote','demote')),
 actor_jid TEXT NOT NULL DEFAULT '',
 reason TEXT NOT NULL DEFAULT '',
 event_at INTEGER NOT NULL,
 observed_at INTEGER NOT NULL,
 UNIQUE (group_jid, participant_jid, action, event_at));
 CREATE INDEX IF NOT EXISTS idx_group_participant_events_group_time
 ON group_participant_events(group_jid, event_at)`); err != nil {
		return err
	}
	for _, table := range []string{"groups", "chats"} {
		exists, err := d.tableExists(table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if _, err := d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS group_participant_events_%s_delete AFTER DELETE ON %s BEGIN
 DELETE FROM group_participant_events WHERE group_jid=old.jid; END`, table, table)); err != nil {
			return err
		}
	}
	return nil
}

func validGroupParticipantAction(action string) bool {
	switch action {
	case GroupParticipantJoin, GroupParticipantLeave, GroupParticipantPromote, GroupParticipantDemote:
		return true
	}
	return false
}

func normalizeGroupParticipantEvent(ev GroupParticipantEvent) (GroupParticipantEvent, error) {
	ev.GroupJID = strings.TrimSpace(ev.GroupJID)
	ev.ParticipantJID = strings.TrimSpace(ev.ParticipantJID)
	ev.ActorJID = strings.TrimSpace(ev.ActorJID)
	ev.Reason = strings.TrimSpace(ev.Reason)
	if !strings.HasSuffix(ev.GroupJID, "@g.us") || ev.ParticipantJID == "" {
		return ev, fmt.Errorf("group and participant JIDs are required")
	}
	if !validGroupParticipantAction(ev.Action) {
		return ev, fmt.Errorf("unknown group participant action %q", ev.Action)
	}
	if ev.EventAt.IsZero() {
		return ev, fmt.Errorf("group participant event time is required")
	}
	if ev.ObservedAt.IsZero() {
		ev.ObservedAt = nowUTC()
	}
	return ev, nil
}

// RecordGroupParticipantEvents appends one notification's changes in a single
// transaction and returns how many were new. A replayed change (same group,
// participant, action and event time) is ignored and keeps its first
// observation time. Group rosters are never touched.
func (d *DB) RecordGroupParticipantEvents(events []GroupParticipantEvent) (int, error) {
	normalized := make([]GroupParticipantEvent, 0, len(events))
	for _, ev := range events {
		ev, err := normalizeGroupParticipantEvent(ev)
		if err != nil {
			return 0, err
		}
		normalized = append(normalized, ev)
	}
	if len(normalized) == 0 {
		return 0, nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stored := 0
	for _, ev := range normalized {
		res, err := tx.Exec(`INSERT INTO group_participant_events
 (group_jid,participant_jid,action,actor_jid,reason,event_at,observed_at) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(group_jid,participant_jid,action,event_at) DO NOTHING`,
			ev.GroupJID, ev.ParticipantJID, ev.Action, ev.ActorJID, ev.Reason, unix(ev.EventAt.UTC()), unix(ev.ObservedAt.UTC()))
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		stored += int(n)
	}
	return stored, tx.Commit()
}

// ListGroupParticipantEvents returns a group's journal, newest event first.
func (d *DB) ListGroupParticipantEvents(f GroupParticipantEventFilter) ([]GroupParticipantEvent, error) {
	group := strings.TrimSpace(f.GroupJID)
	if group == "" {
		return nil, fmt.Errorf("group JID is required")
	}
	exists, err := d.tableExists("group_participant_events")
	if err != nil || !exists {
		return []GroupParticipantEvent{}, err
	}
	query := `SELECT id,group_jid,participant_jid,action,actor_jid,reason,event_at,observed_at
 FROM group_participant_events WHERE group_jid=?`
	args := []any{group}
	if !f.Since.IsZero() {
		query += ` AND event_at>=?`
		args = append(args, unix(f.Since.UTC()))
	}
	query += ` ORDER BY event_at DESC, id DESC`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := d.readQuery().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []GroupParticipantEvent{}
	for rows.Next() {
		var ev GroupParticipantEvent
		var eventAt, observedAt int64
		if err := rows.Scan(&ev.ID, &ev.GroupJID, &ev.ParticipantJID, &ev.Action, &ev.ActorJID, &ev.Reason, &eventAt, &observedAt); err != nil {
			return nil, err
		}
		ev.EventAt = fromUnix(eventAt)
		ev.ObservedAt = fromUnix(observedAt)
		events = append(events, ev)
	}
	return events, rows.Err()
}

// migrateGroupParticipantEventIdentity rewrites a hidden-user identity to its
// phone-number JID. A row that would duplicate an existing phone-number row is
// dropped: it is the same event.
func migrateGroupParticipantEventIdentity(tx *sql.Tx, lid, pn string) error {
	if _, err := tx.Exec(`UPDATE OR IGNORE group_participant_events SET participant_jid=? WHERE participant_jid=?`, pn, lid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_participant_events WHERE participant_jid=?`, lid); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE group_participant_events SET actor_jid=? WHERE actor_jid=?`, pn, lid)
	return err
}

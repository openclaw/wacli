package store

import (
	"database/sql"
	"fmt"
	"strings"
)

type MessageDiagnostic struct {
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
	ObservedAt int64  `json:"observed_at"`
}

func migrateMessageDiagnostics(d *DB) error {
	exists, err := d.tableExists("messages")
	if err != nil || !exists {
		return err
	}
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS message_diagnostics (
 chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,kind TEXT NOT NULL,detail TEXT NOT NULL,observed_at INTEGER NOT NULL,
 PRIMARY KEY(chat_jid,msg_id));
 CREATE TRIGGER IF NOT EXISTS message_diagnostics_delete AFTER DELETE ON messages BEGIN
 DELETE FROM message_diagnostics WHERE chat_jid=old.chat_jid AND msg_id=old.msg_id; END;`)
	if err != nil {
		return err
	}
	for _, operation := range []string{"INSERT", "UPDATE"} {
		_, err = d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS message_diagnostics_resolved_%s AFTER %s ON messages
 WHEN new.deleted_at IS NOT NULL OR new.payload_purged_at IS NOT NULL OR new.revoked!=0 OR new.deleted_for_me!=0
 OR COALESCE(new.text,'')!='' OR COALESCE(new.media_type,'')!=''
 OR COALESCE(new.display_text,'') NOT IN ('','(message)')
 BEGIN DELETE FROM message_diagnostics WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id; END;`, operation, operation))
		if err != nil {
			return err
		}
	}
	for _, operation := range []string{"INSERT", "UPDATE", "DELETE"} {
		_, err = d.sql.Exec(fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS message_diagnostics_revision_%s AFTER %s ON message_diagnostics BEGIN
 UPDATE retrieval_state SET revision=revision+1 WHERE id=1; END;`, operation, operation))
		if err != nil {
			return err
		}
	}

	return err
}

// DeferEncryptedEdit uses the envelope ID so an unavailable edit cannot
// overwrite its target. Remember only the first failure within retention.
func (d *DB) DeferEncryptedEdit(chat, id string) (bool, error) {
	const detail = "secretEncryptedMessage:missing_edit_secret"
	if chat == "" || id == "" {
		return false, nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var seen bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM message_diagnostics
		WHERE chat_jid=? AND msg_id=? AND detail=?)`, chat, id, detail).Scan(&seen); err != nil {
		return false, err
	}
	if seen {
		return false, nil
	}
	if err := recordMessageDiagnostic(tx, chat, id, "undecryptable", detail, false); err != nil {
		return false, err
	}
	// A purged or already resolved envelope cannot retain a diagnostic.
	var saved bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM message_diagnostics
		WHERE chat_jid=? AND msg_id=? AND detail=?)`, chat, id, detail).Scan(&saved); err != nil {
		return false, err
	}
	return saved, tx.Commit()
}

// One content-free classification per identity; retention is seven days and 1000 entries.
func (d *DB) RecordMessageDiagnostic(chat, id, kind, detail string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recordMessageDiagnostic(tx, chat, id, kind, detail, false); err != nil {
		return err
	}
	return tx.Commit()
}

func recordMessageDiagnostic(tx *sql.Tx, chat, id, kind, detail string, history bool) error {
	if chat == "" || id == "" {
		return nil
	}
	switch kind {
	case "unavailable", "undecryptable", "protocol", "unhandled_payload":
	default:
		return fmt.Errorf("invalid diagnostic kind")
	}
	runes := []rune(detail)
	detail = string(runes[:min(len(runes), 160)])
	// Record a history diagnostic only on first insertion. Replays cannot
	// renew an observation after the retention limit has evicted it.
	_, err := tx.Exec(`INSERT INTO message_diagnostics SELECT ?,?,?,?,?
 WHERE NOT EXISTS(SELECT 1 FROM message_payload_purges WHERE chat_jid=? AND msg_id=?)
 AND NOT EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=? AND
 (? OR deleted_at IS NOT NULL OR payload_purged_at IS NOT NULL OR revoked!=0 OR deleted_for_me!=0 OR COALESCE(text,'')!='' OR COALESCE(media_type,'')!='' OR COALESCE(display_text,'') NOT IN ('','(message)')))
 ON CONFLICT(chat_jid,msg_id) DO UPDATE SET kind=excluded.kind,detail=excluded.detail,observed_at=excluded.observed_at WHERE ?`, chat, id, kind, detail, nowUTC().Unix(), chat, id, chat, id, history, !history)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM message_diagnostics WHERE observed_at<? OR rowid NOT IN
 (SELECT rowid FROM message_diagnostics ORDER BY observed_at DESC,rowid DESC LIMIT 1000)`, nowUTC().AddDate(0, 0, -7).Unix())
	return err
}

func attachMessageDiagnostics(db queryRows, messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	var exists int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='message_diagnostics'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	for i := range messages {
		m := &messages[i]
		var diag MessageDiagnostic
		err := db.QueryRow(`SELECT kind,detail,observed_at FROM message_diagnostics WHERE chat_jid=? AND msg_id=? AND observed_at>=?`, m.ChatJID, m.MsgID, nowUTC().AddDate(0, 0, -7).Unix()).Scan(&diag.Kind, &diag.Detail, &diag.ObservedAt)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		m.Diagnostic = &diag
	}
	return nil
}

func migrateDiagnosticIdentity(tx *sql.Tx, lid, pn string) error {
	_, err := tx.Exec(`INSERT INTO message_diagnostics SELECT ?,msg_id,kind,detail,observed_at FROM message_diagnostics WHERE chat_jid=?
 AND NOT EXISTS(SELECT 1 FROM message_payload_purges WHERE chat_jid=? AND msg_id=message_diagnostics.msg_id)
 AND NOT EXISTS(SELECT 1 FROM messages WHERE chat_jid=? AND msg_id=message_diagnostics.msg_id AND
 (deleted_at IS NOT NULL OR payload_purged_at IS NOT NULL OR revoked!=0 OR deleted_for_me!=0 OR COALESCE(text,'')!='' OR COALESCE(media_type,'')!='' OR COALESCE(display_text,'') NOT IN ('','(message)')))
 ON CONFLICT(chat_jid,msg_id) DO UPDATE SET kind=excluded.kind,detail=excluded.detail,observed_at=excluded.observed_at
 WHERE excluded.observed_at>message_diagnostics.observed_at`, pn, lid, pn, pn)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM message_diagnostics WHERE chat_jid=?`, lid)
	return err
}

func DiagnosticKind(payload string) string {
	if strings.HasPrefix(payload, "encCommentMessage:") {
		return "undecryptable"
	}
	if strings.HasPrefix(payload, "protocolMessage:") {
		return "protocol"
	}
	return "unhandled_payload"
}

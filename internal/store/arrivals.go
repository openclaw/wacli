package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

func migrateArrivals(d *DB) error {
	exists, err := d.tableExists("messages")
	if err != nil || !exists {
		return err
	}
	_, err = d.sql.Exec(`CREATE TABLE IF NOT EXISTS local_send_intents(chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,created_at INTEGER NOT NULL,PRIMARY KEY(chat_jid,msg_id));
 CREATE TABLE IF NOT EXISTS message_origins(chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,local_send INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(chat_jid,msg_id));
 INSERT OR IGNORE INTO message_origins SELECT chat_jid,msg_id,0 FROM messages;
 CREATE TABLE IF NOT EXISTS message_arrivals(sequence INTEGER PRIMARY KEY AUTOINCREMENT,chat_jid TEXT NOT NULL,msg_id TEXT NOT NULL,local_send INTEGER NOT NULL,recorded_at INTEGER NOT NULL);
 CREATE INDEX IF NOT EXISTS message_arrivals_recorded_at ON message_arrivals(recorded_at);
 CREATE TABLE IF NOT EXISTS arrival_state(id INTEGER PRIMARY KEY CHECK(id=1),floor INTEGER NOT NULL DEFAULT 0);
 INSERT OR IGNORE INTO arrival_state(id) VALUES(1);
 CREATE TRIGGER IF NOT EXISTS message_arrival_record AFTER INSERT ON messages
 WHEN (SELECT suppress FROM change_state WHERE id=1)=0 AND NOT EXISTS(SELECT 1 FROM message_origins WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id)
 BEGIN
 INSERT INTO message_origins VALUES(new.chat_jid,new.msg_id,new.from_me!=0 AND EXISTS(SELECT 1 FROM local_send_intents WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id));
 INSERT INTO message_arrivals(chat_jid,msg_id,local_send,recorded_at) SELECT chat_jid,msg_id,local_send,strftime('%s','now') FROM message_origins WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id;
 DELETE FROM local_send_intents WHERE chat_jid=new.chat_jid AND msg_id=new.msg_id;
 DELETE FROM message_arrivals WHERE recorded_at<=strftime('%s','now')-2592000 OR sequence<=(SELECT max(sequence) FROM message_arrivals)-100000;
 END;
 CREATE TRIGGER IF NOT EXISTS message_arrival_removed AFTER DELETE ON message_arrivals WHEN (SELECT suppress FROM change_state WHERE id=1)=0 BEGIN UPDATE arrival_state SET floor=max(floor,old.sequence) WHERE id=1; END;`)
	return err
}

// RecordLocalSendIntent runs before network transmission, so an early echo is local too.
func (d *DB) RecordLocalSendIntent(ctx context.Context, chat, id string) error {
	return d.recordSendIntent(ctx, chat, id, "")
}

// Persist the verified destination before the first possible echo. Keep the
// routing key after a payload purge so a replay still finds its tombstone.
func (d *DB) RecordPrivateReplyIntent(ctx context.Context, chat, id, authorLID string) error {
	return d.recordSendIntent(ctx, chat, id, authorLID)
}

func (d *DB) recordSendIntent(ctx context.Context, chat, id, authorLID string) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if authorLID != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO private_group_replies(msg_id,chat_jid,author_lid) VALUES(?,?,?)`, id, chat, authorLID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO local_send_intents VALUES(?,?,?)`, chat, id, nowUTC().Unix()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM local_send_intents WHERE created_at<?`, nowUTC().AddDate(0, 0, -30).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) HasPrivateReplyAuthor(lid string) (bool, error) {
	var found bool
	err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM private_group_replies WHERE author_lid=?)`, lid).Scan(&found)
	return found, err
}

func (d *DB) PrivateReplyDestination(id string) (chat, authorLID string, err error) {
	err = d.sql.QueryRow(`SELECT chat_jid,author_lid FROM private_group_replies WHERE msg_id=?`, id).Scan(&chat, &authorLID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return chat, authorLID, err
}

type arrivalCheckpoint struct {
	Version  int    `json:"v"`
	Kind     string `json:"kind"`
	Store    string `json:"store"`
	Position int64  `json:"pos"`
	Filter   string `json:"filter"`
}

type MessageArrival struct {
	LocalSend      bool     `json:"local_send"`
	Message        *Message `json:"message"`
	NextCheckpoint string   `json:"next_checkpoint"`
}

func (d *DB) NextMessageArrival(chats []string, after string, excludeLocal bool) (MessageArrival, error) {
	var out MessageArrival
	chats = slices.Clone(chats)
	slices.Sort(chats)
	chats = slices.Compact(chats)
	if len(chats) == 0 {
		return out, fmt.Errorf("at least one chat is required")
	}
	encoded, _ := json.Marshal(struct {
		Chats        []string
		ExcludeLocal bool
	}{chats, excludeLocal})
	digest := sha256.Sum256(encoded)
	filter := hex.EncodeToString(digest[:])
	err := d.ReadView(func(view *DB) error {
		db := view.readQuery()
		var exists int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='arrival_state'`).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("message wait requires a writable migration with the current version")
		}
		var storeID string
		var high, floor int64
		if err := db.QueryRow(`SELECT store_id FROM retrieval_state WHERE id=1`).Scan(&storeID); err != nil {
			return err
		}
		if err := db.QueryRow(`SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='message_arrivals'),0)`).Scan(&high); err != nil {
			return err
		}
		if err := db.QueryRow(`SELECT max(floor,COALESCE((SELECT max(sequence) FROM message_arrivals WHERE recorded_at<=?),0)) FROM arrival_state WHERE id=1`, time.Now().Unix()-changeRetentionSeconds).Scan(&floor); err != nil {
			return err
		}
		token := arrivalCheckpoint{Version: 1, Kind: "arrivals", Store: storeID, Position: high, Filter: filter}
		if after == "" {
			out.NextCheckpoint = encodeRetrievalToken(token)
			return nil
		}
		if err := decodeRetrievalToken(after, &token); err != nil {
			return err
		}
		if token.Version != 1 || token.Kind != "arrivals" || token.Store != storeID || token.Filter != filter || token.Position < 0 || token.Position > high {
			return fmt.Errorf("invalid message wait checkpoint or changed chat filter")
		}
		if token.Position < floor {
			return fmt.Errorf("message wait checkpoint expired; restart without --after")
		}
		args := []any{token.Position}
		for _, chat := range chats {
			args = append(args, chat)
		}
		query := `SELECT a.sequence,a.chat_jid,a.msg_id,a.local_send FROM message_arrivals a JOIN messages m ON m.chat_jid=a.chat_jid AND m.msg_id=a.msg_id WHERE a.sequence>? AND a.chat_jid IN (` + strings.TrimSuffix(strings.Repeat("?,", len(chats)), ",") + `) AND m.deleted_at IS NULL AND m.revoked=0 AND m.deleted_for_me=0`
		if excludeLocal {
			query += ` AND a.local_send=0`
		}
		query += ` ORDER BY a.sequence LIMIT 1`
		rows, err := db.Query(query, args...)
		if err != nil {
			return err
		}
		var seq int64
		var chat, id string
		found := rows.Next()
		if found {
			err = rows.Scan(&seq, &chat, &id, &out.LocalSend)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return err
		}
		if found {
			m, err := view.GetMessage(chat, id)
			if err != nil {
				return err
			}
			out.Message = &m
			token.Position = seq
		} else {
			token.Position = high
		}
		out.NextCheckpoint = encodeRetrievalToken(token)
		return nil
	})
	return out, err
}

// ReconcileLocalSendIntent binds a newly resolved alias before its echo is stored.
func (d *DB) ReconcileLocalSendIntent(ctx context.Context, alias, chat, id string) error {
	_, err := d.sql.ExecContext(ctx, `INSERT OR IGNORE INTO local_send_intents SELECT ?,msg_id,created_at FROM local_send_intents WHERE chat_jid=? AND msg_id=?`, chat, alias, id)
	return err
}

package store

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/openclaw/wacli/internal/store/storedb"
)

type MessageLocation struct {
	ChatJID   string
	MsgID     string
	Latitude  float64
	Longitude float64
	Name      string
	Address   string
	IsLive    bool
}

func (d *DB) UpsertMessageLocation(loc MessageLocation) error {
	if d == nil {
		return fmt.Errorf("nil db")
	}
	if strings.TrimSpace(loc.ChatJID) == "" || strings.TrimSpace(loc.MsgID) == "" {
		return fmt.Errorf("message location requires chat_jid and msg_id")
	}
	if err := validateCoordinates(loc.Latitude, loc.Longitude); err != nil {
		return err
	}
	if err := d.q.UpsertMessageLocation(storeCtx(), storedb.UpsertMessageLocationParams{
		ChatJid:   loc.ChatJID,
		MsgID:     loc.MsgID,
		Latitude:  loc.Latitude,
		Longitude: loc.Longitude,
		Name:      nullString(loc.Name),
		Address:   nullString(loc.Address),
		IsLive:    int64(boolToInt(loc.IsLive)),
		ChatJid_2: loc.ChatJID,
		MsgID_2:   loc.MsgID,
	}); err != nil {
		return fmt.Errorf("upsert message location: %w", err)
	}
	return nil
}

func (d *DB) GetMessageLocation(chatJID, msgID string) (MessageLocation, error) {
	if d == nil {
		return MessageLocation{}, fmt.Errorf("nil db")
	}
	row, err := d.q.GetMessageLocation(storeCtx(), storedb.GetMessageLocationParams{
		ChatJid: chatJID,
		MsgID:   msgID,
	})
	if err != nil {
		return MessageLocation{}, err
	}
	return MessageLocation{
		ChatJID:   row.ChatJid,
		MsgID:     row.MsgID,
		Latitude:  row.Latitude,
		Longitude: row.Longitude,
		Name:      row.Name,
		Address:   row.Address,
		IsLive:    row.IsLive != 0,
	}, nil
}

func (d *DB) DeleteMessageLocation(chatJID, msgID string) error {
	if d == nil {
		return fmt.Errorf("nil db")
	}
	if err := d.q.DeleteMessageLocation(storeCtx(), storedb.DeleteMessageLocationParams{
		ChatJid: chatJID,
		MsgID:   msgID,
	}); err != nil {
		return fmt.Errorf("delete message location: %w", err)
	}
	return nil
}

func validateCoordinates(lat, lng float64) error {
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) {
		return fmt.Errorf("message location requires finite coordinates")
	}
	if lat < -90 || lat > 90 {
		return fmt.Errorf("latitude %v out of range", lat)
	}
	if lng < -180 || lng > 180 {
		return fmt.Errorf("longitude %v out of range", lng)
	}
	return nil
}

func attachMessageLocations(db queryRows, messages []Message) error {
	var ids []string
	byID := make(map[int64]*Message)
	for i := range messages {
		m := &messages[i]
		if (m.MediaType == "location" || m.MediaType == "live_location") && m.PayloadPurgedAt == nil && m.DeletedAt == nil && !m.Revoked && !m.DeletedForMe {
			ids = append(ids, strconv.FormatInt(m.rowID, 10))
			byID[m.rowID] = m
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var exists bool
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='message_locations')`).Scan(&exists); err != nil || !exists {
		return err
	}
	rows, err := db.Query(`SELECT m.rowid,l.latitude,l.longitude,COALESCE(l.name,''),COALESCE(l.address,''),l.is_live
		FROM messages m JOIN message_locations l ON l.chat_jid=m.chat_jid AND l.msg_id=m.msg_id
		WHERE m.deleted_at IS NULL AND m.payload_purged_at IS NULL AND m.rowid IN (` + strings.Join(ids, ",") + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var loc MessageLocation
		if err := rows.Scan(&id, &loc.Latitude, &loc.Longitude, &loc.Name, &loc.Address, &loc.IsLive); err != nil {
			return err
		}
		m := byID[id]
		loc.ChatJID, loc.MsgID = m.ChatJID, m.MsgID
		m.Location = &loc
	}
	return rows.Err()
}

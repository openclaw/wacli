package store

import (
	"fmt"
	"strings"
	"time"
)

// receiptRank orders how far a message has travelled. WhatsApp never goes back,
// so a later receipt for the same recipient only counts when it reaches further.
var receiptRank = map[string]int{"delivered": 1, "read": 2, "played": 3}

// UpsertMessageReceipt records what one recipient reported about one message.
func (d *DB) UpsertMessageReceipt(chatJID, msgID, recipientJID, status string, ts time.Time) error {
	chatJID = strings.TrimSpace(chatJID)
	msgID = strings.TrimSpace(msgID)
	recipientJID = strings.TrimSpace(recipientJID)
	status = strings.ToLower(strings.TrimSpace(status))
	if chatJID == "" || msgID == "" || recipientJID == "" {
		return fmt.Errorf("chat JID, message ID and recipient JID are required")
	}
	rank, ok := receiptRank[status]
	if !ok {
		return fmt.Errorf("unknown receipt status %q", status)
	}
	// Only a message of ours that we hold can carry a state worth showing: a
	// report about anything else says nothing about our own ticks.
	_, err := d.sql.ExecContext(storeCtx(), `
		INSERT INTO message_receipts(chat_jid, msg_id, recipient_jid, status, ts)
		SELECT ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM messages WHERE chat_jid = ? AND msg_id = ? AND from_me = 1)
		ON CONFLICT(chat_jid, msg_id, recipient_jid) DO UPDATE SET
			status = excluded.status,
			ts = excluded.ts
		WHERE ? > CASE message_receipts.status
			WHEN 'delivered' THEN 1 WHEN 'read' THEN 2 WHEN 'played' THEN 3 ELSE 0 END
	`, chatJID, msgID, recipientJID, status, unix(ts), chatJID, msgID, rank)
	return err
}

// MessageReceipt is the furthest state one recipient reported for a message.
type MessageReceipt struct {
	RecipientJID  string
	RecipientName string `json:",omitempty"`
	Status        string
	Timestamp     time.Time
}

type ReceiptSummary struct {
	Delivered  int
	Read       int
	Recipients []MessageReceipt
}

// Compute counts from the same snapshot as the individual reports.
func (d *DB) MessageReceipts(chatJID, msgID string) (ReceiptSummary, error) {
	var result ReceiptSummary
	if !d.receiptsEnabled {
		return result, nil
	}
	rows, err := d.readQuery().Query(`
  SELECT recipient_jid, status, ts
  FROM message_receipts WHERE chat_jid = ? AND msg_id = ?
  ORDER BY ts, recipient_jid
 `, strings.TrimSpace(chatJID), strings.TrimSpace(msgID))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var r MessageReceipt
		var ts int64
		if err := rows.Scan(&r.RecipientJID, &r.Status, &ts); err != nil {
			return ReceiptSummary{}, err
		}
		r.Timestamp = fromUnix(ts)
		result.Recipients = append(result.Recipients, r)
		if r.Status == "read" || r.Status == "played" {
			result.Read++
		}
	}
	result.Delivered = len(result.Recipients)
	return result, rows.Err()
}

package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/openclaw/wacli/internal/fsutil"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Keep the structured reply separate from the searchable message. A bot can
// stream several replacements, each with its own event ID and the same target.
type botReplyExport struct {
	Chat      string          `json:"chat"`
	EventID   string          `json:"event_id"`
	MessageID string          `json:"message_id"`
	EditMS    int64           `json:"edit_ms,omitempty"`
	Response  json.RawMessage `json:"response"`
}

func (a *App) exportBotReply(v *events.Message) error {
	if v.Info.Chat.Server != types.BotServer || v.Info.IsFromMe || v.Info.ID == "" {
		return nil
	}
	record := botReplyExport{Chat: v.Info.Chat.String(), EventID: v.Info.ID, MessageID: v.Info.ID}
	message := v.Message
	if protocol := message.GetProtocolMessage(); protocol.GetType() == waE2E.ProtocolMessage_MESSAGE_EDIT {
		record.MessageID = protocol.GetKey().GetID()
		if record.MessageID == "" {
			return nil
		}
		record.EditMS = protocol.GetTimestampMS()
		message = protocol.GetEditedMessage()
	}
	record.Response = message.GetRichResponseMessage().GetUnifiedResponse().GetData()
	if len(record.Response) == 0 {
		return nil
	}
	// Never copy the surrounding WhatsApp event or send this payload to webhooks.
	if len(record.Response) > 4<<20 || !json.Valid(record.Response) {
		return errors.New("invalid or oversized unified response")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	dir := filepath.Join(a.StoreDir(), "bot-replies")
	if err := fsutil.EnsurePrivateDir(dir); err != nil {
		return err
	}
	// Do not interpret remote IDs as file names. Redelivery replaces the same export.
	name := fmt.Sprintf("%x.json", sha256.Sum256([]byte(record.Chat+"\x00"+record.EventID)))
	return fsutil.WritePrivateFileAtomic(filepath.Join(dir, name), data)
}

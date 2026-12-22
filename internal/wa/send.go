package wa

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func (c *Client) SendText(ctx context.Context, to types.JID, text string) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	msg := &waProto.Message{Conversation: &text}
	resp, err := c.sendTrackedMessage(ctx, cli, to, msg)
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) SendProtoMessage(ctx context.Context, to types.JID, msg *waProto.Message) (types.MessageID, error) {
	return c.SendProtoMessageWithExtra(ctx, to, msg, "")
}

func (c *Client) SendProtoMessageWithExtra(ctx context.Context, to types.JID, msg *waProto.Message, mediaHandle string) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	if mediaHandle == "" {
		resp, err := c.sendTrackedMessage(ctx, cli, to, msg)
		if err != nil {
			return "", err
		}
		return resp.ID, nil
	}
	resp, err := c.sendTrackedMessage(ctx, cli, to, msg, whatsmeow.SendRequestExtra{MediaHandle: mediaHandle})
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) SendReaction(ctx context.Context, chat, sender types.JID, targetID types.MessageID, reaction string) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	resp, err := c.sendTrackedMessage(ctx, cli, chat, cli.BuildReaction(chat, sender, targetID, reaction))
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// RevokeMessage deletes a message for everyone. Pass types.EmptyJID as sender
// for own messages; pass the original sender's JID to perform a group admin
// revoke of another member's message.
func (c *Client) RevokeMessage(ctx context.Context, chat, sender types.JID, targetID types.MessageID) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	resp, err := c.sendTrackedMessage(ctx, cli, chat, cli.BuildRevoke(chat, sender, targetID))
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

func (c *Client) DeleteMessageForMe(ctx context.Context, info types.MessageInfo, deleteMedia bool) error {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return fmt.Errorf("not connected")
	}
	if info.Chat.IsEmpty() || strings.TrimSpace(string(info.ID)) == "" {
		return fmt.Errorf("message chat and ID are required")
	}
	return cli.SendAppState(ctx, buildDeleteForMePatch(info, deleteMedia))
}

func buildDeleteForMePatch(info types.MessageInfo, deleteMedia bool) appstate.PatchInfo {
	fromMe := "0"
	if info.IsFromMe {
		fromMe = "1"
	}
	sender := "0"
	if !info.IsFromMe && !info.Sender.IsEmpty() && info.Chat.User != info.Sender.User {
		sender = info.Sender.String()
	}
	return appstate.PatchInfo{
		Type: appstate.WAPatchRegularHigh,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexDeleteMessageForMe, info.Chat.String(), string(info.ID), fromMe, sender},
			Version: 2,
			Value: &waSyncAction.SyncActionValue{
				DeleteMessageForMeAction: &waSyncAction.DeleteMessageForMeAction{
					DeleteMedia:      proto.Bool(deleteMedia),
					MessageTimestamp: proto.Int64(info.Timestamp.UnixMilli()),
				},
			},
		}},
	}
}

func (c *Client) EditMessage(ctx context.Context, chat types.JID, targetID types.MessageID, text string, mentionedJIDs []string) (types.MessageID, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return "", fmt.Errorf("not connected")
	}
	resp, err := c.sendTrackedMessage(ctx, cli, chat, cli.BuildEdit(chat, targetID, editedText(text, mentionedJIDs)))
	if err != nil {
		return "", err
	}
	return resp.ID, nil
}

// editedText is the new content of an edited text message. WhatsApp replaces the
// whole message, so mentions must be sent again or they show as plain numbers.
func editedText(text string, mentionedJIDs []string) *waE2E.Message {
	if len(mentionedJIDs) == 0 {
		return &waE2E.Message{Conversation: proto.String(text)}
	}
	return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text:        proto.String(text),
		ContextInfo: &waE2E.ContextInfo{MentionedJID: append([]string(nil), mentionedJIDs...)},
	}}
}

func (c *Client) Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	c.mu.Lock()
	cli := c.client
	c.mu.Unlock()
	if cli == nil || !cli.IsConnected() {
		return whatsmeow.UploadResponse{}, fmt.Errorf("not connected")
	}
	return cli.Upload(ctx, data, mediaType)
}

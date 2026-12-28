package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// privateReplyTextKind is its own delegated kind, so a sync process that
// predates --reply-to-chat refuses the request instead of ignoring the field
// and sending without the group quote.
const privateReplyTextKind = "text_private_reply"

func textDelegateKind(replyToChat string) string {
	if replyToChat != "" {
		return privateReplyTextKind
	}
	return "text"
}

func explainPrivateReplyDelegateError(err error) error {
	if err == nil || !strings.Contains(err.Error(), "unsupported send kind") || !strings.Contains(err.Error(), privateReplyTextKind) {
		return err
	}
	return fmt.Errorf("the running sync process does not support send text --reply-to-chat and sent nothing; restart `wacli sync` after upgrading, then run this again: %w", err)
}

// parsePrivateReplySource checks the flags that need no store or connection.
func parsePrivateReplySource(replyTo, replyToChat string) (types.JID, error) {
	if strings.TrimSpace(replyTo) == "" {
		return types.JID{}, fmt.Errorf("--reply-to-chat requires --reply-to")
	}
	group, err := types.ParseJID(strings.TrimSpace(replyToChat))
	if err != nil {
		return types.JID{}, fmt.Errorf("invalid --reply-to-chat: %w", err)
	}
	// ParseJID accepts device suffixes and ignores everything after a second @.
	if group.Server != types.GroupServer || group.User == "" || group.ToNonAD().String() != strings.TrimSpace(replyToChat) {
		return types.JID{}, fmt.Errorf("--reply-to-chat must be a group JID ending in @%s, got %q", types.GroupServer, replyToChat)
	}
	return group, nil
}

// validateDelegatedPrivateReply keeps the kind and the source chat together:
// either one alone means the caller and this process disagree on the quote.
func validateDelegatedPrivateReply(req sendDelegateRequest) error {
	if (req.Kind == privateReplyTextKind) != (req.ReplyToChat != "") {
		return fmt.Errorf("a private reply requires both the %q request kind and reply_to_chat", privateReplyTextKind)
	}
	if req.ReplyToChat == "" {
		return nil
	}
	_, err := parsePrivateReplySource(req.ReplyTo, req.ReplyToChat)
	return err
}

// buildPrivateReplyContextInfo builds WhatsApp's "Reply privately" quote: a
// group message quoted in the direct chat with its author. RemoteJID names the
// source group; the official clients set it whenever the quoted message lives
// in another chat. The destination must match the stored author address.
func buildPrivateReplyContextInfo(ctx context.Context, sender textMessageSender, db *store.DB, to types.JID, replyTo, replyToSender, replyToChat string) (*waProto.ContextInfo, error) {
	group, err := parsePrivateReplySource(replyTo, replyToChat)
	if err != nil {
		return nil, err
	}
	if to.Server != types.DefaultUserServer && to.Server != types.HiddenUserServer {
		return nil, fmt.Errorf("--reply-to-chat can only be used when sending to a person, not to %s", to)
	}
	replyTo = strings.TrimSpace(replyTo)
	quoted, err := db.GetMessage(group.String(), replyTo)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("quoted message %s not found in local store for group %s; run `wacli sync` first", replyTo, group)
	}
	if err != nil {
		return nil, fmt.Errorf("lookup quoted message: %w", err)
	}
	quotedMessage, err := storedQuotedMessage(db, quoted)
	if err != nil {
		return nil, fmt.Errorf("cannot quote message %s: %w", replyTo, err)
	}
	saved, err := db.GroupAuthorLID(quoted)
	if err != nil {
		return nil, fmt.Errorf("read group author identity: %w", err)
	}
	participant, err := types.ParseJID(saved)
	if err != nil || participant.Server != types.HiddenUserServer || participant.User == "" {
		if !quoted.FromMe && quoted.SenderJID == "" {
			return nil, fmt.Errorf("the author of quoted message %s is unknown", quoted.MsgID)
		}
		return nil, fmt.Errorf("cannot verify the original author of quoted message %s without a stored linked ID", quoted.MsgID)
	}
	participant = participant.ToNonAD()
	if err := requirePrivateReplyAuthor(ctx, sender, to, quoted, participant, replyToSender); err != nil {
		return nil, err
	}
	return &waProto.ContextInfo{
		StanzaID:      proto.String(replyTo),
		Participant:   proto.String(participant.String()),
		RemoteJID:     proto.String(group.String()),
		QuotedMessage: quotedMessage,
	}, nil
}

// requirePrivateReplyAuthor trusts only the stored author. --reply-to-sender
// may repeat that author but can never replace it.
func requirePrivateReplyAuthor(ctx context.Context, sender textMessageSender, to types.JID, quoted store.Message, lid types.JID, replyToSender string) error {
	notAuthor := fmt.Errorf("recipient %s did not write quoted message %s; a group message can only be quoted privately to its author", to, quoted.MsgID)
	if quoted.FromMe {
		if !isSelfTextRecipient(sender, to) {
			return notAuthor
		}
		self, err := types.ParseJID(sender.LinkedLID())
		if err != nil || self.ToNonAD() != lid {
			return fmt.Errorf("linked account LID does not match the original author")
		}
	} else {
		if isSelfTextRecipient(sender, to) {
			return notAuthor
		}
		author, err := types.ParseJID(strings.TrimSpace(quoted.SenderJID))
		if err != nil || author.User == "" || (author.Server == types.HiddenUserServer && author.ToNonAD() != lid) {
			return notAuthor
		}
		// A saved LID remains valid after a phone-number change. Verify
		// phone destinations against that account before every send.
		same, err := sameWhatsAppUser(ctx, sender, lid, to)
		if err != nil {
			return fmt.Errorf("check the author of quoted message %s: %w", quoted.MsgID, err)
		}
		if !same {
			return notAuthor
		}
	}
	if strings.TrimSpace(replyToSender) == "" {
		return nil
	}
	claimed, err := wa.ParseUserOrJID(replyToSender)
	if err != nil {
		return fmt.Errorf("invalid --reply-to-sender: %w", err)
	}
	same, err := sameWhatsAppUser(ctx, sender, claimed, to)
	if err != nil {
		return fmt.Errorf("check --reply-to-sender: %w", err)
	}
	if !same {
		return fmt.Errorf("--reply-to-sender %s is not the author of quoted message %s", claimed, quoted.MsgID)
	}
	return nil
}

// sameWhatsAppUser compares two user JIDs across the phone-number and LID
// forms. An unknown mapping counts as a different person. A failed lookup is
// returned as an error, so the send can reconnect and retry instead of blaming
// the recipient.
func sameWhatsAppUser(ctx context.Context, sender textMessageSender, a, b types.JID) (bool, error) {
	// Different LIDs may have used the same number at different times.
	a, b = a.ToNonAD(), b.ToNonAD()
	if a == b {
		return a.User != "", nil
	}
	if a.Server == types.HiddenUserServer {
		a, b = b, a
	}
	if a.Server != types.DefaultUserServer || b.Server != types.HiddenUserServer {
		return false, nil
	}
	info, err := sender.GetUserInfo(ctx, []types.JID{a})
	if err != nil {
		// Nothing has been sent yet, and isRetryableSendError matches this text.
		return false, fmt.Errorf("failed to get user info for %s: %w", a, err)
	}
	return info[a].LID.ToNonAD() == b, nil
}

// Keep an existing phone DM only when a fresh lookup binds it to this LID.
// Failure to identify a local alias never redirects the private send.
func privateReplyHistoryChat(ctx context.Context, sender textMessageSender, db *store.DB, to types.JID) types.JID {
	if to.Server != types.HiddenUserServer {
		return to
	}
	ctx, stop := wa.WithCallerCancel(ctx)
	defer stop()
	phone := sender.ResolveLIDToPN(ctx, to).ToNonAD()
	if phone.Server != types.DefaultUserServer {
		return to
	}
	if _, err := db.GetChat(phone.String()); err != nil {
		return to
	}
	if ok, err := sameWhatsAppUser(ctx, sender, phone, to); err == nil && ok {
		return phone
	}
	return to
}

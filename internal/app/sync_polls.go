package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// handlePollSideEffects writes Poll / PollVote rows after the underlying
// message has been persisted to the messages table.
func (a *App) handlePollSideEffects(ctx context.Context, pm wa.ParsedMessage, evt *events.Message, opts messageStoreOptions) bool {
	ok := true
	if pm.Poll != nil {
		ok = a.upsertPollFromParsed(ctx, pm, evt, opts.localOnly)
	}
	if pm.PollAdd != nil && evt != nil {
		ok = a.handlePollAddOption(ctx, pm, evt, opts) && ok
	}
	if pm.PollVote != nil && evt != nil {
		ok = a.handlePollVote(ctx, pm, evt, opts) && ok
	}
	return ok
}

func (a *App) handleHistoryPollSideEffects(ctx context.Context, item historyPollSideEffect) bool {
	pm, evt, hist := item.pm, item.evt, item.hist
	if evt == nil {
		if normalized, parsed, ok := a.normalizeHistoryPollMessage(pm, hist); ok {
			pm = normalized
			evt = parsed
		}
	}
	if evt == nil && hist != nil && (pm.PollVote != nil || pm.PollAdd != nil) {
		parsed, err := a.wa.ParseWebMessage(pm.Chat, hist)
		if err != nil {
			kind := "vote"
			if pm.PollAdd != nil {
				kind = "add"
			}
			a.emitWarning("poll_"+kind+"_parse_failed", fmt.Sprintf("warning: failed to parse history poll %s %s: %v", kind, pm.ID, err), map[string]any{"message_id": pm.ID, "error": err.Error()})
			return true
		}
		evt = parsed
	}
	if evt == nil && pm.PollVote != nil {
		a.emitWarning("poll_vote_parse_failed", fmt.Sprintf("warning: failed to parse history poll vote %s: missing history message", pm.ID), map[string]any{"message_id": pm.ID, "error": "missing history message"})
	}
	return a.handlePollSideEffects(ctx, pm, evt, messageStoreOptions{historySync: true})
}

type historyPollSideEffect struct {
	pm   wa.ParsedMessage
	evt  *events.Message
	hist *waProto.WebMessageInfo
}

func (a *App) handleHistoryPollSideEffectsBatch(ctx context.Context, pending []historyPollSideEffect) bool {
	complete := true
	for _, item := range pending {
		if item.pm.Poll != nil {
			complete = a.handleHistoryPollSideEffects(ctx, item) && complete
		}
	}
	for _, item := range pending {
		if item.pm.Poll == nil && item.pm.PollAdd != nil {
			complete = a.handleHistoryPollSideEffects(ctx, item) && complete
		}
	}
	for _, item := range pending {
		if item.pm.Poll == nil && item.pm.PollAdd == nil && item.pm.PollVote != nil {
			complete = a.handleHistoryPollSideEffects(ctx, item) && complete
		}
	}
	return complete
}

func (a *App) normalizeHistoryPollMessage(pm wa.ParsedMessage, hist *waProto.WebMessageInfo) (wa.ParsedMessage, *events.Message, bool) {
	if hist == nil || !historyPollNeedsEventParse(pm, hist) {
		return pm, nil, false
	}
	parsed, err := a.wa.ParseWebMessage(pm.Chat, hist)
	if err != nil {
		a.emitWarning(
			"poll_history_parse_failed",
			fmt.Sprintf("warning: failed to parse history poll message %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return pm, nil, false
	}
	normalized := wa.ParseLiveMessage(parsed)
	if normalized.Poll == nil && normalized.PollAdd == nil && normalized.PollVote == nil {
		return pm, parsed, false
	}
	if pm.StarredKnown {
		normalized.StarredKnown = true
		normalized.Starred = pm.Starred
	}
	return normalized, parsed, true
}

func historyPollNeedsEventParse(pm wa.ParsedMessage, hist *waProto.WebMessageInfo) bool {
	if pm.Poll != nil || pm.PollAdd != nil || pm.PollVote != nil {
		return true
	}
	if hist == nil {
		return false
	}
	msg := hist.GetMessage()
	if msg == nil {
		return false
	}
	return msg.GetDeviceSentMessage().GetMessage() != nil ||
		msg.GetEphemeralMessage().GetMessage() != nil ||
		msg.GetViewOnceMessage().GetMessage() != nil ||
		msg.GetViewOnceMessageV2().GetMessage() != nil ||
		msg.GetViewOnceMessageV2Extension().GetMessage() != nil
}

// Missing secrets can arrive later. The pinned SDK only wraps database
// lookup errors with context, without a separate sentinel for that case.
func secretLookupFailed(err error) bool {
	return strings.Contains(err.Error(), "failed to get original message secret key:")
}

func (a *App) pollRetryExhausted(ctx context.Context, pm wa.ParsedMessage, reason store.PollRetry) bool {
	chat := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
	retry, err := a.messageDB(ctx).ClaimPollRetry(chat, pm.ID, reason)
	if err != nil {
		a.emitStoreFailed(pm.ID, chat, err)
		return false
	}
	return !retry
}

func (a *App) pollDecryptHandled(ctx context.Context, pm wa.ParsedMessage, err error) bool {
	if errors.Is(err, whatsmeow.ErrOriginalMessageSecretNotFound) {
		return a.pollRetryExhausted(ctx, pm, store.RetryMissingPollSecret)
	}
	return !secretLookupFailed(err)
}

func (a *App) handlePollAddOption(ctx context.Context, pm wa.ParsedMessage, evt *events.Message, opts messageStoreOptions) bool {
	if a.db == nil || pm.PollAdd == nil {
		return true
	}
	add := pm.PollAdd
	if strings.TrimSpace(add.Option) == "" && evt != nil && evt.Message.GetSecretEncryptedMessage() != nil {
		decrypted, err := a.wa.DecryptSecretEncryptedMessage(ctx, evt)
		if err != nil {
			a.emitWarning(
				"poll_add_decrypt_failed",
				fmt.Sprintf("warning: failed to decrypt poll option %s: %v", pm.ID, err),
				map[string]any{"message_id": pm.ID, "error": err.Error()},
			)
			return a.pollDecryptHandled(ctx, pm, err)
		}
		parsed := wa.ParseLiveMessage(&events.Message{Info: evt.Info, Message: decrypted})
		if parsed.PollAdd != nil {
			add = mergePollAddOption(add, parsed.PollAdd)
		}
	}
	option := strings.TrimSpace(add.Option)
	if option == "" {
		return true
	}
	chatJID, pollMsgID, err := resolvePollKey(pm.Chat, add.PollChatJID, add.PollMessageID)
	if err != nil {
		a.emitWarning(
			"poll_add_unknown_key",
			fmt.Sprintf("warning: poll option %s has invalid key: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return true
	}
	poll, err := a.referencedPoll(chatJID, pollMsgID)
	if err != nil {
		a.emitWarning(
			"poll_add_unknown_poll",
			fmt.Sprintf("warning: poll option %s references unknown poll %s/%s: %v", pm.ID, chatJID, pollMsgID, err),
			map[string]any{"message_id": pm.ID, "poll_chat_jid": chatJID, "poll_msg_id": pollMsgID, "error": err.Error()},
		)
		// A history page can start after the poll was created. A failed
		// creation in this page already prevents confirming the chunk.
		return errors.Is(err, sql.ErrNoRows) && (opts.historySync || a.pollRetryExhausted(ctx, pm, store.RetryMissingPoll))
	}
	if slices.Contains(poll.Options, option) {
		return true
	}
	poll.Options = append(poll.Options, option)
	if err := a.messageDB(ctx).UpsertPoll(poll); err != nil {
		a.emitWarning(
			"poll_add_store_failed",
			fmt.Sprintf("warning: failed to store poll option %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return false
	}
	return true
}

func (a *App) upsertPollFromParsed(ctx context.Context, pm wa.ParsedMessage, evt *events.Message, localOnly bool) bool {
	if a.db == nil || pm.Poll == nil {
		return true
	}
	chatJID := canonicalJIDString(a.canonicalStoreJID(ctx, pm.Chat))
	if chatJID == "" {
		return true
	}
	senderJID := strings.TrimSpace(pm.SenderJID)
	if jid, err := types.ParseJID(senderJID); err == nil && pm.Chat.Server != types.GroupServer {
		senderJID = canonicalJIDString(a.canonicalStoreJID(ctx, jid))
	} else if err == nil && pm.FromMe && jid.Server == types.DefaultUserServer {
		var mode types.AddressingMode
		if evt != nil {
			mode = evt.Info.AddressingMode
		}
		if mode == "" && !localOnly {
			if info, infoErr := a.wa.GetGroupInfo(ctx, pm.Chat); infoErr == nil && info != nil {
				mode = info.AddressingMode
			}
		}
		if mode == types.AddressingModeLID {
			var lid types.JID
			if evt != nil {
				lid = evt.Info.SenderAlt
			}
			if lid.Server != types.HiddenUserServer {
				if localOnly {
					lid = a.wa.CachedPNToLID(ctx, jid)
				} else {
					lid = a.wa.ResolvePNToLID(ctx, jid)
				}
			}
			if lid.Server != types.HiddenUserServer {
				lid, _ = types.ParseJID(a.wa.LinkedLID())
			}
			if !lid.IsEmpty() && lid.Server == types.HiddenUserServer {
				senderJID = canonicalJIDString(lid)
			}
		}
	}
	if err := a.messageDB(ctx).UpsertPoll(store.Poll{
		ChatJID:         chatJID,
		MsgID:           pm.ID,
		SenderJID:       senderJID,
		Question:        pm.Poll.Question,
		Options:         pm.Poll.Options,
		SelectableCount: pm.Poll.SelectableCount,
		CreatedAt:       pm.Timestamp,
	}); err != nil {
		a.emitWarning(
			"poll_upsert_failed",
			fmt.Sprintf("warning: failed to store poll %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return false
	}
	return true
}

func (a *App) handlePollVote(ctx context.Context, pm wa.ParsedMessage, evt *events.Message, opts messageStoreOptions) bool {
	if a.db == nil || pm.PollVote == nil || evt == nil {
		return true
	}
	chatJID, pollMsgID, err := resolvePollKey(pm.Chat, pm.PollVote.PollChatJID, pm.PollVote.PollMessageID)
	if err != nil {
		a.emitWarning(
			"poll_vote_unknown_key",
			fmt.Sprintf("warning: poll vote %s has invalid key: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return true
	}

	poll, err := a.referencedPoll(chatJID, pollMsgID)
	if err != nil {
		a.emitWarning(
			"poll_vote_unknown_poll",
			fmt.Sprintf("warning: poll vote %s references unknown poll %s/%s: %v", pm.ID, chatJID, pollMsgID, err),
			map[string]any{
				"message_id":    pm.ID,
				"poll_chat_jid": chatJID,
				"poll_msg_id":   pollMsgID,
				"error":         err.Error(),
			},
		)
		return errors.Is(err, sql.ErrNoRows) && (opts.historySync || a.pollRetryExhausted(ctx, pm, store.RetryMissingPoll))
	}

	decrypted, err := a.wa.DecryptPollVote(ctx, evt)
	if err != nil {
		a.emitWarning(
			"poll_vote_decrypt_failed",
			fmt.Sprintf("warning: failed to decrypt poll vote %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return a.pollDecryptHandled(ctx, pm, err)
	}

	selectedHashes := decrypted.GetSelectedOptions()
	selected := matchPollOptions(poll.Options, selectedHashes)

	voterJID := strings.TrimSpace(pm.SenderJID)
	if voterJID == "" && pm.FromMe {
		voterJID = a.wa.LinkedJID()
	}
	if parsed, err := types.ParseJID(voterJID); err == nil {
		voterJID = canonicalJIDString(a.wa.ResolveLIDToPN(ctx, parsed))
	}
	if voterJID == "" {
		a.emitWarning(
			"poll_vote_no_voter",
			fmt.Sprintf("warning: poll vote %s has no voter JID", pm.ID),
			map[string]any{"message_id": pm.ID},
		)
		return true
	}

	votedAt := pollVoteTimestamp(pm)
	// Retain empty selections so older replay cannot undo a retraction.
	if err := a.messageDB(ctx).UpsertPollVote(store.PollVote{
		ChatJID:       poll.ChatJID,
		PollMsgID:     pollMsgID,
		VoterJID:      voterJID,
		VoteMsgID:     pm.ID,
		Selected:      selected.Selected,
		UnknownHashes: selected.UnknownHashes,
		VotedAt:       votedAt,
	}); err != nil {
		a.emitWarning(
			"poll_vote_store_failed",
			fmt.Sprintf("warning: failed to store poll vote %s: %v", pm.ID, err),
			map[string]any{"message_id": pm.ID, "error": err.Error()},
		)
		return false
	}
	return true
}

func pollVoteTimestamp(pm wa.ParsedMessage) time.Time {
	if pm.PollVote != nil && pm.PollVote.SenderTsMS > 0 {
		return time.UnixMilli(pm.PollVote.SenderTsMS).UTC()
	}
	return pm.Timestamp
}

// WhatsApp can reference a self-poll under its LID after it was stored
// under the phone JID.
func (a *App) referencedPoll(chat, id string) (store.Poll, error) {
	poll, err := a.db.GetPoll(chat, id)
	if errors.Is(err, sql.ErrNoRows) {
		return a.db.FindPollByMsgID(id)
	}
	return poll, err
}

func resolvePollKey(chat types.JID, rawChat, id string) (string, string, error) {
	chatJID := ""
	if rawChat = strings.TrimSpace(rawChat); rawChat != "" {
		if jid, err := types.ParseJID(rawChat); err == nil {
			chatJID = canonicalJIDString(jid)
		}
	}
	if chatJID == "" {
		chatJID = canonicalJIDString(chat)
	}
	id = strings.TrimSpace(id)
	if chatJID == "" || id == "" {
		return "", "", fmt.Errorf("missing poll chat or id")
	}
	return chatJID, id, nil
}

func mergePollAddOption(wrapper, decrypted *wa.PollAddOptionRef) *wa.PollAddOptionRef {
	if wrapper == nil {
		return decrypted
	}
	if decrypted == nil {
		return wrapper
	}
	merged := *wrapper
	if strings.TrimSpace(decrypted.Option) != "" {
		merged.Option = decrypted.Option
	}
	if strings.TrimSpace(merged.PollMessageID) == "" {
		merged.PollMessageID = decrypted.PollMessageID
	}
	if strings.TrimSpace(merged.PollChatJID) == "" {
		merged.PollChatJID = decrypted.PollChatJID
	}
	if strings.TrimSpace(merged.PollSenderJID) == "" {
		merged.PollSenderJID = decrypted.PollSenderJID
	}
	return &merged
}

type pollOptionMatches struct {
	Selected      []string
	UnknownHashes []string
}

// matchPollOptions maps SHA-256 vote hashes back to option names by hashing
// the stored option list (whatsmeow.HashPollOptions) and matching by bytes.
func matchPollOptions(stored []string, hashes [][]byte) pollOptionMatches {
	if len(hashes) == 0 {
		return pollOptionMatches{Selected: []string{}}
	}
	storedHashes := whatsmeow.HashPollOptions(stored)
	out := pollOptionMatches{Selected: make([]string, 0, len(hashes))}
	for _, h := range hashes {
		matched := false
		for i, sh := range storedHashes {
			if bytes.Equal(h, sh) {
				out.Selected = append(out.Selected, stored[i])
				matched = true
				break
			}
		}
		if !matched {
			out.UnknownHashes = append(out.UnknownHashes, hex.EncodeToString(h))
		}
	}
	return out
}

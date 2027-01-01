package app

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func scheduledEnvelope(m *waE2E.Message) bool {
	return m.GetConditionalRevealMessage().GetConditionalRevealMessageType() == waE2E.ConditionalRevealMessage_SCHEDULED_MESSAGE
}

func (a *App) scheduledIdentity(ctx context.Context, chat, sender types.JID) store.ScheduledPart {
	canonical := a.canonicalStoreJID(ctx, sender.ToNonAD())
	part := store.ScheduledPart{Chat: a.canonicalStoreJID(ctx, chat.ToNonAD()).String(), Sender: canonical.String()}
	if canonical.Server == types.DefaultUserServer {
		if lid := a.wa.CachedPNToLID(ctx, canonical); lid.Server == types.HiddenUserServer {
			part.Alias = lid.ToNonAD().String()
		}
	}
	return part
}

// Unscheduled messages have no visible row to revoke. A revoke of an already
// released message still goes through normal tombstone handling.
func (a *App) cancelScheduled(ctx context.Context, v *events.Message) (bool, bool) {
	p := v.Message.GetProtocolMessage()
	unschedule := p.GetType() == waE2E.ProtocolMessage_MESSAGE_UNSCHEDULE
	if p == nil || (!unschedule && p.GetType() != waE2E.ProtocolMessage_REVOKE) || p.GetKey().GetID() == "" {
		return false, true
	}
	if unschedule && !a.messageKeyChatMatches(ctx, v.Info.Chat, v.Info.IsFromMe, p.GetKey()) {
		return true, true
	}
	part := a.scheduledIdentity(ctx, v.Info.Chat, v.Info.Sender)
	a.scheduledMu.Lock()
	defer a.scheduledMu.Unlock()
	part.ID = p.GetKey().GetID()
	part.KeyID = v.Info.ID
	// A revoke is final. Unscheduling only cancels revisions through that event.
	part.CreatedAt = math.MaxInt64
	if unschedule && v.Info.Timestamp.Unix() > 0 {
		part.CreatedAt = v.Info.Timestamp.Unix()
	}
	handled, err := a.messageDB(ctx).CancelScheduled(part, unschedule)
	if err != nil {
		a.emitStoreFailed(v.Info.ID, part.Chat, err)
		return true, false
	}
	if handled && !unschedule {
		// The regular tombstone also suppresses plaintext history replays.
		db := a.messageDB(ctx)
		if err := db.UpsertChat(part.Chat, chatKind(v.Info.Chat), "", v.Info.Timestamp); err != nil {
			return true, false
		}
		if err := db.UpsertMessage(store.UpsertMessageParams{ChatJID: part.Chat, MsgID: part.ID, SenderJID: part.Sender, Timestamp: v.Info.Timestamp, Revoked: true, DisplayText: store.DeletedMessageDisplayText}); err != nil {
			return true, false
		}
	}
	return handled, true
}

func (a *App) receiveScheduled(ctx context.Context, opts SyncOptions, sealed *events.Message, reveal *events.ScheduledMessageReveal, stored *atomic.Int64, media func(string, string), webhook func(wa.ParsedMessage), history bool, limits ...*syncStorageLimits) bool {
	var part store.ScheduledPart
	if sealed != nil {
		c := sealed.Message.GetConditionalRevealMessage()
		part = a.scheduledIdentity(ctx, sealed.Info.Chat, sealed.Info.Sender)
		part.History = history
		part.ID, part.PushName, part.CreatedAt = sealed.Info.ID, sealed.Info.PushName, sealed.Info.Timestamp.Unix()
		if part.SentByAI = wa.ParseLiveMessage(sealed).SentByAI; part.SentByAI == "" {
			part.SentByAI = a.wa.SentByAI(sealed.Info)
		}
		if part.ID == "" || c.GetRevealKeyID() == "" {
			return false
		}
		part.KeyID = "key:" + c.GetRevealKeyID()
		var err error
		part.Envelope, err = proto.Marshal(c)
		if err != nil {
			return false
		}
	} else {
		part = a.scheduledIdentity(ctx, reveal.ChatJID, reveal.SenderJID)
		if reveal.RevealKeyID == "" || len(reveal.RevealKey) != 32 {
			return false
		}
		part.KeyID = "key:" + reveal.RevealKeyID
		part.RevealKey = reveal.RevealKey
		part.ScheduledAt = reveal.ScheduledTimestamp.Unix()
		if part.ScheduledAt <= 0 {
			part.ScheduledAt = reveal.Mex.Timestamp.Unix()
			if part.ScheduledAt <= 0 {
				part.ScheduledAt = nowUTC().Unix()
			}
		}
	}
	return a.processScheduled(ctx, opts, part, stored, media, webhook, history, limits...)
}

type scheduledRecheck struct{}

func (a *App) recheckScheduled(ctx context.Context, opts SyncOptions, stored *atomic.Int64, media func(string, string), webhook func(wa.ParsedMessage), limits *syncStorageLimits) bool {
	pairs, err := a.messageDB(ctx).ScheduledPairs()
	if err != nil {
		a.emitStoreFailed("", "", err)
		return false
	}
	ok := true
	for _, pair := range pairs {
		chat, err := types.ParseJID(pair.Chat)
		if err != nil {
			return false
		}
		sender, err := types.ParseJID(pair.Sender)
		if err != nil {
			return false
		}
		part := a.scheduledIdentity(ctx, chat, sender)
		part.KeyID = pair.KeyID
		ok = a.processScheduled(ctx, opts, part, stored, media, webhook, false, limits) && ok
	}
	return ok
}

func (a *App) processScheduled(ctx context.Context, opts SyncOptions, part store.ScheduledPart, stored *atomic.Int64, media func(string, string), webhook func(wa.ParsedMessage), history bool, limits ...*syncStorageLimits) bool {
	if part.Chat == "" || part.Sender == "" || ctx.Err() != nil {
		return false
	}
	for _, l := range limits {
		if l != nil && l.opts.MaxDBSizeBytes > 0 {
			sizeLimit := SyncOptions{MaxDBSizeBytes: l.opts.MaxDBSizeBytes}
			if err := a.checkSyncStorageLimits(sizeLimit); err != nil {
				l.setErr(err)
				return false
			}
			defer func() { l.setErr(a.checkSyncStorageLimits(sizeLimit)) }()
		}
	}
	// A session has one ingestion owner. Serialize both arrival orders with
	// cancellation until the stored message and replay marker are durable.
	a.scheduledMu.Lock()
	defer a.scheduledMu.Unlock()
	db := a.messageDB(ctx)
	ready, err := db.StageScheduled(part)
	if err != nil {
		a.emitStoreFailed(part.ID, part.Chat, err)
		return false
	}
	if ready == nil {
		return true
	}

	var envelope waE2E.ConditionalRevealMessage
	if err := proto.Unmarshal(ready.Envelope, &envelope); err != nil {
		return false
	}
	inner, err := whatsmeow.DecryptConditionalRevealMessage(&envelope, ready.RevealKey)
	if err != nil {
		a.emitWarning("scheduled_decrypt_failed", "could not open scheduled message", map[string]any{"message_id": ready.ID})
		return false
	}
	chat, err := types.ParseJID(ready.Chat)
	if err != nil {
		return false
	}
	sender, err := types.ParseJID(ready.Sender)
	if err != nil {
		return false
	}
	msg := (&events.Message{Info: types.MessageInfo{
		MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == types.GroupServer},
		ID:            ready.ID, Timestamp: time.Unix(ready.ScheduledAt, 0).UTC(), PushName: ready.PushName,
	}, RawMessage: inner}).UnwrapRaw()
	parsed := wa.ParseLiveMessage(msg)
	if msg.Message.GetProtocolMessage() != nil || msg.Info.DeviceSentMeta != nil || scheduledEnvelope(msg.Message) ||
		isSecretEdit(msg.Message) || parsed.Edited || parsed.Revoked || parsed.ID != ready.ID || parsed.Chat != chat || parsed.FromMe {
		a.emitStoreFailed(ready.ID, ready.Chat, errors.New("invalid scheduled content"))
		return false
	}
	var pm wa.ParsedMessage
	history = history || ready.History
	if history {
		pm = parsed
		pm.SentByAI = ready.SentByAI
		a.validateHDParent(ctx, &pm)
		options := messageStoreOptions{scheduled: ready, localOnly: opts.standalone, historySync: true, skipOwnReadMark: true}
		if err := a.storeParsedMessageForSync(ctx, pm, options, limits...); err != nil {
			a.emitStoreFailed(ready.ID, ready.Chat, err)
			return false
		}
		if !a.handlePollSideEffects(ctx, pm, msg, options) {
			return false
		}
	} else {
		// Defer external effects until a replay can no longer enqueue them.
		quiet := opts
		quiet.scheduled = ready
		quiet.DownloadMedia = false
		if !a.handleLiveSyncMessage(ctx, quiet, msg, stored, nil, func(m wa.ParsedMessage) { pm = m }, limits...) {
			return false
		}
	}
	if err := db.FinishScheduled(*ready); err != nil {
		a.emitStoreFailed(ready.ID, ready.Chat, err)
		return false
	}
	if history && !opts.standalone {
		a.emitSyncProgress(stored.Add(1))
	} else if webhook != nil && !opts.standalone && pm.ID != "" {
		webhook(pm)
	}
	if opts.DownloadMedia && pm.Media != nil && media != nil {
		media(ready.Chat, ready.ID)
	}
	return true
}

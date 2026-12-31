package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/delegate"
	"github.com/openclaw/wacli/internal/lock"
	"github.com/openclaw/wacli/internal/out"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow/types"
)

const (
	sendDelegateVersion       = 1
	sendDelegateResponseGrace = 5 * time.Second
	// sendDelegateReplyMargin is reserved before the caller's deadline so a
	// refusal can reach the caller before it gives up on the connection. An
	// explicit "not sent" is only useful if it arrives.
	sendDelegateReplyMargin = 500 * time.Millisecond
)

type sendDelegateRequest struct {
	ForMe *store.DeleteForMeIdentity `json:"delete_for_me,omitempty"`

	TargetChat           string   `json:"target_chat,omitempty"`
	TargetAlias          string   `json:"target_alias,omitempty"`
	HealthVersion        int      `json:"health_version,omitempty"`
	HealthNonce          string   `json:"health_nonce,omitempty"`
	Version              int      `json:"version"`
	Kind                 string   `json:"kind"`
	JID                  string   `json:"jid,omitempty"`
	Preview              bool     `json:"preview,omitempty"`
	ExistingID           string   `json:"existing_id,omitempty"`
	To                   string   `json:"to,omitempty"`
	Pick                 int      `json:"pick,omitempty"`
	Message              string   `json:"message,omitempty"`
	StatusBackground     string   `json:"status_background_color,omitempty"`
	StatusFont           *int32   `json:"status_font,omitempty"`
	Mentions             []string `json:"mentions,omitempty"`
	ReplyTo              string   `json:"reply_to,omitempty"`
	ReplyToSender        string   `json:"reply_to_sender,omitempty"`
	ReplyToChat          string   `json:"reply_to_chat,omitempty"`
	NoPreview            bool     `json:"no_preview,omitempty"`
	AllowSelf            bool     `json:"allow_self,omitempty"`
	Ephemeral            bool     `json:"ephemeral,omitempty"`
	EphemeralDuration    string   `json:"ephemeral_duration,omitempty"`
	EphemeralDurationSet bool     `json:"ephemeral_duration_set,omitempty"`
	File                 string   `json:"file,omitempty"`
	Filename             string   `json:"filename,omitempty"`
	Caption              string   `json:"caption,omitempty"`
	MIME                 string   `json:"mime,omitempty"`
	As                   string   `json:"as,omitempty"`
	PTT                  bool     `json:"ptt,omitempty"`
	MaxSizeBytes         int64    `json:"max_size_bytes,omitempty"`
	ID                   string   `json:"id,omitempty"`
	Reaction             string   `json:"reaction,omitempty"`
	Sender               string   `json:"sender,omitempty"`
	Label                string   `json:"label,omitempty"`
	ButtonID             string   `json:"button_id,omitempty"`
	SelectIndex          int      `json:"select_index,omitempty"`
	Type                 string   `json:"type,omitempty"`
	Latitude             float64  `json:"latitude,omitempty"`
	Longitude            float64  `json:"longitude,omitempty"`
	Name                 string   `json:"name,omitempty"`
	VCard                string   `json:"vcard,omitempty"`
	Question             string   `json:"question,omitempty"`
	Options              []string `json:"options,omitempty"`
	Selectable           int      `json:"selectable,omitempty"`
	PresenceState        string   `json:"presence_state,omitempty"`
	PresenceMedia        string   `json:"presence_media,omitempty"`
	PresenceWaitMS       int64    `json:"presence_wait_ms,omitempty"`
	Read                 *bool    `json:"read,omitempty"`
	Receipts             bool     `json:"receipts,omitempty"`
	ThroughMessageID     string   `json:"through_message_id,omitempty"`
	Phones               []string `json:"phones,omitempty"`
	FirstName            string   `json:"first_name,omitempty"`
	AccountWide          bool     `json:"account_wide,omitempty"`
	Phonebook            bool     `json:"phonebook,omitempty"`
	ChatStateAction      string   `json:"chat_state_action,omitempty"`
	MuteDurationMS       int64    `json:"mute_duration_ms,omitempty"`
	Users                []string `json:"users,omitempty"`
	GroupAnnounceOnly    bool     `json:"group_announce_only,omitempty"`
	GroupLocked          bool     `json:"group_locked,omitempty"`
	GroupJoinApproval    bool     `json:"group_join_approval,omitempty"`
	GroupCommunity       bool     `json:"group_community,omitempty"`
	GroupLinkedParent    string   `json:"group_linked_parent,omitempty"`
	GroupResetInvite     bool     `json:"group_reset_invite,omitempty"`
	PostSendWaitMS       int64    `json:"post_send_wait_ms,omitempty"`
	TimeoutMS            int64    `json:"timeout_ms,omitempty"`
	DeadlineUnixMS       int64    `json:"deadline_unix_ms,omitempty"`
	RetryOnPhone         bool     `json:"retry_on_phone,omitempty"`
	PinSeconds           uint32   `json:"pin_seconds,omitempty"`
	Unpin                bool     `json:"unpin,omitempty"`
	// Seconds and Waveform are a voice note's length and its 64 levels
	// (0..100) as the caller measured them. Each one given is used as is and
	// spares the daemon its ffprobe or ffmpeg run; each one left out is probed.
	Seconds  *int64 `json:"seconds,omitempty"`
	Waveform []int  `json:"waveform,omitempty"`
	// Block is the state a `block` request asks for: true blocks, false
	// unblocks. Left out, the request is refused.
	Block *bool `json:"block,omitempty"`
	// Confirm must be true on the account-changing kinds `block` and
	// `leave_group`: the delegated form of their commands' --confirm.
	Confirm *bool `json:"confirm,omitempty"`
}

type sendDelegateResponse struct {
	DeletedForMe   bool                `json:"deleted_for_me,omitempty"`
	RapidWarning   string              `json:"rapid_send_warning,omitempty"`
	Health         *syncHealthResult   `json:"health,omitempty"`
	OK             bool                `json:"ok"`
	Error          string              `json:"error,omitempty"`
	ErrorCode      string              `json:"error_code,omitempty"`
	ProfilePicture *profilePictureInfo `json:"profile_picture,omitempty"`
	Sent           bool                `json:"sent,omitempty"`
	To             string              `json:"to,omitempty"`
	ID             string              `json:"id,omitempty"`
	Target         string              `json:"target,omitempty"`
	Reaction       string              `json:"reaction,omitempty"`
	Question       string              `json:"question,omitempty"`
	Options        []string            `json:"options,omitempty"`
	Selected       []string            `json:"selected,omitempty"`
	SelectedOption *selectOption       `json:"selected_option,omitempty"`
	File           map[string]string   `json:"file,omitempty"`
	StoreWarning   string              `json:"store_warning,omitempty"`
	// GroupInfoSuperseded marks a delegated group info answer that the sync
	// did not store because the group changed while it was in flight.
	GroupInfoSuperseded bool                 `json:"group_info_superseded,omitempty"`
	PreviewWarning      string               `json:"preview_warning,omitempty"`
	ThumbWarning        string               `json:"thumbnail_warning,omitempty"`
	VoiceWarning        string               `json:"voice_warning,omitempty"`
	ReactWarning        string               `json:"reaction_warning,omitempty"`
	Chat                string               `json:"chat,omitempty"`
	Action              string               `json:"action,omitempty"`
	Receipts            *int                 `json:"receipts,omitempty"`
	ReceiptType         string               `json:"receipt_type,omitempty"`
	Contacts            []contactCheckResult `json:"contacts,omitempty"`
	Contact             *contactSaveResult   `json:"contact,omitempty"`
	Presence            *app.PresenceState   `json:"presence,omitempty"`
	Media               *mediaDownloadResult `json:"media,omitempty"`
	Group               *types.GroupInfo     `json:"group,omitempty"`
	Link                string               `json:"link,omitempty"`
	// Code says how a block or leave_group request went: its outcome's word,
	// or the refusal's code beside the sentence in Error.
	Code string `json:"code,omitempty"`
	// JID is the user a block request named, or the group leave_group left.
	JID string `json:"jid,omitempty"`
	// Blocked is the user's state in the blocklist WhatsApp answered a block
	// request with.
	Blocked *bool `json:"blocked,omitempty"`
}

type sendDelegateExecutor func(context.Context, sendDelegateRequest) (sendDelegateResponse, error)

func delegateSend(ctx context.Context, flags *rootFlags, req sendDelegateRequest) (sendDelegateResponse, error) {
	req.Version = sendDelegateVersion
	req.TimeoutMS = durationMillis(flags.timeout)
	conn := delegate.ReadyConn(ctx)
	if conn == nil {
		storeDir, err := resolveStoreDir(flags)
		if err != nil {
			return sendDelegateResponse{}, err
		}
		conn, err = delegate.Dial(ctx, storeDir)
		if err != nil {
			return sendDelegateResponse{}, fmt.Errorf("%w: %v", delegate.ErrUnavailable, err)
		}
		defer conn.Close()
	}

	deadline := time.Now().Add(commandTimeout(flags))
	// Lock waits and validation have already consumed part of the caller's budget.
	if parentDeadline, ok := ctx.Deadline(); ok && parentDeadline.Before(deadline) {
		deadline = parentDeadline
	}
	if err := ctx.Err(); err != nil {
		return sendDelegateResponse{}, err
	}
	// DialContext does not cancel an established socket.
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	req.DeadlineUnixMS = deadline.UnixMilli()
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		if errors.Is(err, delegate.ErrUnavailable) {
			return sendDelegateResponse{}, err
		}
		if req.Kind == deleteKind || req.Kind == deleteForMeKind {
			return sendDelegateResponse{}, req.deleteOutcomeUnknown(err)
		}
		return sendDelegateResponse{}, fmt.Errorf("could not write the %s request to sync; check before retrying: %w", req.Kind, err)
	}
	var resp sendDelegateResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		if req.Kind == deleteKind || req.Kind == deleteForMeKind {
			return sendDelegateResponse{}, req.deleteOutcomeUnknown(err)
		}
		if req.Kind == mediaDownloadKind && ctx.Err() != nil {
			return sendDelegateResponse{}, fmt.Errorf("media caller stopped waiting; recovery may have completed, check the exact local file before retrying: %w", ctx.Err())
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			if req.Kind == syncHealthKind {
				return sendDelegateResponse{}, fmt.Errorf("sync health timed out: %w", err)
			}
			if req.Kind == mediaDownloadKind {
				return sendDelegateResponse{}, fmt.Errorf("no recovery reply before the timeout; check the exact verified local file before retrying: %w", err)
			}
			// The request reached the daemon, which may have started it just
			// before the deadline. Say so, because a blind retry can send twice.
			return sendDelegateResponse{}, fmt.Errorf("no reply from the running sync process before the timeout; the %s may still have gone through, so check before retrying: %w", req.Kind, err)
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return sendDelegateResponse{}, fmt.Errorf("lost reply from the running sync process; the %s may still have gone through, so check before retrying: %w", req.Kind, err)
	}
	if !resp.OK {
		if (req.Kind == deleteKind || req.Kind == deleteForMeKind) && resp.Error == "" {
			return sendDelegateResponse{}, req.deleteOutcomeUnknown(errors.New("malformed reply from the running sync process"))
		}
		return sendDelegateResponse{}, errors.New(resp.Error)
	}
	return resp, nil
}

func tryDelegateSend(ctx context.Context, flags *rootFlags, lockErr error, req sendDelegateRequest) (sendDelegateResponse, bool, error) {
	if !lock.IsLocked(lockErr) {
		return sendDelegateResponse{}, false, lockErr
	}
	resp, err := delegateSend(ctx, flags, req)
	if err != nil {
		if errors.Is(err, delegate.ErrUnavailable) {
			return sendDelegateResponse{}, false, lockErr
		}
		return sendDelegateResponse{}, true, err
	}
	return resp, true, nil
}

func startSendDelegateServer(ctx context.Context, a *app.App, spacing sendSpacing) (func(), error) {
	return startSendDelegateServerForStore(ctx, a.StoreDir(), spacing, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		return executeDelegatedSend(ctx, a, req)
	})
}

func startSendDelegateServerForStore(ctx context.Context, storeDir string, spacing sendSpacing, execute sendDelegateExecutor) (func(), error) {
	ln, err := delegate.Listen(storeDir)
	if err != nil {
		return nil, err
	}

	done := make(chan struct{})
	// One slot serializes delegated operations. Waiting for it is bounded by
	// each caller's deadline, paced or not, so an operation still queued when
	// its caller gives up is refused instead of running late (#446).
	sendSlot := make(chan struct{}, 1)
	sendSlot <- struct{}{}
	// Media waits never consume a send slot. A separate per-owner slot ensures
	// concurrent exact downloads recheck the cache before requesting the phone.
	mediaSlot := make(chan struct{}, 1)
	mediaSlot <- struct{}{}
	// One pacer shared across connections: it spaces the serialized delegated
	// sends so a burst of `wacli send` processes delegating to this daemon
	// leaves the wire paced instead of back-to-back. Disabled = no-op.
	pacer := newSendPacer(spacing)
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSendDelegateConn(ctx, conn, execute, sendSlot, pacer, mediaSlot)
		}
	}()

	stop := func() {
		_ = ln.Close()
		<-done
	}
	return stop, nil
}

func handleSendDelegateConn(ctx context.Context, conn net.Conn, execute sendDelegateExecutor, sendSlot chan struct{}, pacer *sendPacer, mediaSlots ...chan struct{}) {
	// Existing direct handler tests omit media support; the production server
	// supplies one shared media slot across all of its accepted connections.
	var mediaSlot chan struct{}
	if len(mediaSlots) != 0 {
		mediaSlot = mediaSlots[0]
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Minute))

	var req sendDelegateRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return
		}
		resp := sendDelegateResponse{OK: false, Error: err.Error()}
		if refusal := refuseMistypedField(req.Kind, err); refusal != nil {
			resp.Error, resp.Code = refusal.Error(), refusal.code
		}
		_ = json.NewEncoder(conn).Encode(resp)
		return
	}

	// Every request gets one budget: its own timeout, capped by the caller's
	// absolute deadline less the reply margin. Queueing, pacing and the
	// operation itself all share it.
	deadline := time.Now().Add(millisDuration(req.TimeoutMS, 5*time.Minute))
	if req.DeadlineUnixMS > 0 {
		callerDeadline := time.UnixMilli(req.DeadlineUnixMS)
		if callerDeadline.Before(deadline) {
			deadline = callerDeadline
		}
	}
	// Reserve at most a tenth of the remaining budget for the reply, so
	// sub-second requests still have time to execute.
	if remaining := time.Until(deadline); remaining > 0 {
		deadline = deadline.Add(-min(sendDelegateReplyMargin, remaining/10))
	}
	requestCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	deadline, _ = requestCtx.Deadline()
	// The fixed initial deadline only protects request decoding. A queued or
	// paced request may intentionally run longer than five minutes, so keep the
	// transport alive through its budget and the final response write.
	_ = conn.SetDeadline(deadline.Add(sendDelegateResponseGrace))

	if req.Kind != syncHealthKind {
		// A disconnected caller cancels queued work. Drain any trailing
		// framing bytes first. End of input alone is no disconnect: the caller
		// may have closed only its writing side and still wait for the reply.
		go func() {
			if _, err := io.Copy(io.Discard, conn); err == nil {
				delegate.WaitPeerClosed(conn)
			}
			cancel()
		}()
	}
	// The queue can release a slot before the disconnect watcher runs.
	callerGone := func() bool {
		return requestCtx.Err() != nil || delegate.PeerClosed(conn)
	}
	if req.Kind == mediaDownloadKind {
		if mediaSlot == nil || req.Version != sendDelegateVersion {
			_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: "unsupported media recovery delegate"})
			return
		}
		select {
		case <-requestCtx.Done():
			_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: "media request expired before recovery dispatch"})
			return
		case <-mediaSlot:
			defer func() { mediaSlot <- struct{}{} }()
		}
		if callerGone() {
			_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: "media request expired before recovery dispatch"})
			return
		}
		resp, err := execute(requestCtx, req)
		// A lost answer is uncertain recovery, never permission to repeat a
		// phone request without reconciling the exact verified local file.
		if err != nil {
			resp = sendDelegateResponse{OK: false, Error: err.Error()}
		}
		_ = json.NewEncoder(conn).Encode(resp)
		return
	}
	if req.Kind == chatStateKind || req.Kind == contactsSaveKind || req.Kind == deleteForMeKind {
		// The app-state coordinator owns these writes; recovery must not hold
		// the message-send queue (#454).
		if callerGone() {
			_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: "request deadline passed before dispatch; it was not sent"})
			return
		}
		resp, err := execute(requestCtx, req)
		writeDelegateResult(conn, requestCtx, req, resp, err)
		return
	}
	if req.Kind == presenceSubscribeKind || req.Kind == profilePictureInfoKind || req.Kind == syncHealthKind || req.Kind == groupInfoKind {
		// Watching presence puts nothing in a chat, and it may wait for an
		// answer: it neither queues behind sends nor takes a paced send slot,
		// but it keeps the same budget.
		resp, err := execute(requestCtx, req)
		if err != nil {
			resp = sendDelegateResponse{OK: false, Error: err.Error()}
		}
		_ = json.NewEncoder(conn).Encode(resp)
		return
	}

	if err := validateAccountChange(req); err != nil {
		writeDelegateResult(conn, requestCtx, req, sendDelegateResponse{}, err)
		return
	}

	refuse := func() {
		msg := "request timed out in the send queue before dispatch; it was not sent"
		if pacer.enabled() {
			msg = "send spacing exceeded request timeout before dispatch; it was not sent"
		}
		_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: msg})
	}

	select {
	case <-requestCtx.Done():
		refuse()
		return
	case <-sendSlot:
		defer func() { sendSlot <- struct{}{} }()
	}
	// select picks at random when the slot frees up at the same moment the
	// deadline passes. Never start an operation after its caller gave up.
	if requestCtx.Err() != nil || !time.Now().Before(deadline) {
		refuse()
		return
	}

	// Space this send from the previous one while serialized. Bound the wait by
	// the same deadline. Disabled spacing leaves the path untouched.
	if pacer.enabled() {
		if !pacer.wait(requestCtx) {
			refuse()
			return
		}
	}

	// Timer delivery can lag wall-clock expiry, including while pacing.
	if callerGone() || !time.Now().Before(deadline) {
		refuse()
		return
	}

	resp, err := execute(requestCtx, req)
	if pacer.enabled() {
		// Record completion, not handler entry: recipient resolution, media
		// preparation, and the actual wire send all happen inside execute.
		// Starting the gap here prevents a slow operation from consuming it.
		pacer.record()
	}
	writeDelegateResult(conn, requestCtx, req, resp, err)
}

func writeDelegateResult(conn net.Conn, requestCtx context.Context, req sendDelegateRequest, resp sendDelegateResponse, err error) {
	// A refusal is an answer, not a failure: nothing was sent, whatever the
	// deadline did meanwhile, and its code tells the caller why. A failure
	// already worded by its fate keeps its words.
	var refusal *delegateRefusal
	var fate *fateError
	switch {
	case errors.As(err, &refusal):
		_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: err.Error(), Code: refusal.code})
		return
	case errors.As(err, &fate):
		_ = json.NewEncoder(conn).Encode(sendDelegateResponse{OK: false, Error: err.Error()})
		return
	}
	if err != nil {
		if req.Kind != deleteKind && req.Kind != deleteForMeKind && (requestCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
			err = fmt.Errorf("delegated %s failed after dispatch and may still have gone through; check before retrying: %w", req.Kind, err)
		}
		resp = sendDelegateResponse{OK: false, Error: err.Error()}
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

func executeDelegatedSend(parent context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	if req.Version != sendDelegateVersion {
		return sendDelegateResponse{}, fmt.Errorf("unsupported send delegate version %d", req.Version)
	}
	if (req.ForMe != nil) != (req.Kind == deleteForMeKind) {
		return sendDelegateResponse{}, fmt.Errorf("delete-for-me identity and request kind must match; nothing was deleted")
	}
	ctx, cancel := context.WithTimeout(parent, millisDuration(req.TimeoutMS, 5*time.Minute))
	defer cancel()

	switch req.Kind {
	case syncHealthKind:
		client, ok := a.WA().(syncHealthClient)
		if !ok {
			return sendDelegateResponse{}, fmt.Errorf("sync transport health is unavailable; upgrade and restart sync")
		}
		return executeSyncHealth(ctx, client, req), nil
	case profilePictureInfoKind:
		return executeProfilePictureInfo(ctx, a.WA(), req), nil
	case groupInfoKind:
		// A lookup, not a chat write: it skips the send queue and pacing.
		return executeDelegatedGroupInfo(ctx, a, req)
	case sendStatusKind:
		return executeDelegatedStatus(ctx, a, req)
	case mediaDownloadKind:
		if req.To == "" || req.ID == "" {
			return sendDelegateResponse{}, fmt.Errorf("exact media chat and message ID are required")
		}
		maxSize, err := resolveMediaDownloadMaxSize(req.MaxSizeBytes)
		if err != nil {
			return sendDelegateResponse{}, err
		}
		result, err := executeExactMediaDownload(ctx, a, req.To, req.ID, req.RetryOnPhone, maxSize)
		return sendDelegateResponse{OK: err == nil, Media: result}, err
	case "text", privateReplyTextKind:
		return executeDelegatedText(ctx, a, req)
	case "file", "voice", voiceMetadataKind:
		return executeDelegatedFile(ctx, a, req)
	case "sticker":
		return executeDelegatedSticker(ctx, a, req)
	case "react":
		return executeDelegatedReact(ctx, a, req)
	case "location":
		return executeDelegatedLocation(ctx, a, req)
	case "contact":
		return executeDelegatedContact(ctx, a, req)
	case "poll":
		return executeDelegatedPoll(ctx, a, req)
	case "poll_vote":
		return executeDelegatedPollVote(ctx, a, req)
	case "button_list_select":
		return executeDelegatedButtonListSelect(ctx, a, req)
	case "presence":
		return executeDelegatedPresence(ctx, a, req)
	case presenceSubscribeKind:
		return executeDelegatedPresenceSubscribe(ctx, a, req)
	case deleteKind:
		return executeDelegatedDelete(ctx, delegatedDeleteFor(a), req)
	case deleteForMeKind:
		return executeDelegatedDeleteForMe(ctx, delegatedDeleteFor(a), req)
	case "edit", editMentionsKind:
		return executeDelegatedEdit(ctx, a, req)
	case pinMessageKind:
		return executeDelegatedPin(ctx, a, req)
	case markReadKind:
		return executeDelegatedMarkRead(ctx, a, req)
	case markReadThroughKind:
		return executeDelegatedMarkRead(ctx, a, req)
	case markReadReceiptsKind:
		// Its own kind, so daemons without receipt support reject it here
		// instead of marking the chat read and dropping the unread count.
		req.Receipts = true
		return executeDelegatedMarkRead(ctx, a, req)
	case contactsCheckKind:
		return executeDelegatedContactsCheck(ctx, a.WA(), req)
	case chatStateKind:
		return executeDelegatedChatState(ctx, a, req)
	case contactsSaveKind:
		return executeDelegatedContactsSave(ctx, a, req)
	case groupCreateKind:
		// Group operations share the serialized send queue and its pacing:
		// they are wire requests like sends, and the caller's deadline still
		// bounds the wait (#551).
		return executeDelegatedGroupCreate(ctx, a.WA(), a.DB(), req)
	case groupInviteLinkKind:
		return executeDelegatedGroupInviteLink(ctx, a.WA(), req)
	case blockKind:
		return executeDelegatedBlock(ctx, a.WA(), req)
	case leaveGroupKind:
		return executeDelegatedLeaveGroup(ctx, a.WA(), a, req)
	default:
		return sendDelegateResponse{}, fmt.Errorf("unsupported send kind %q", req.Kind)
	}
}

type delegatedMarkReadApp interface {
	recipientResolverApp
	MarkChatRead(context.Context, types.JID, bool) error
	MarkChatReadThrough(context.Context, types.JID, string) error
	MarkChatReadWithReceipts(context.Context, types.JID) (int, types.ReceiptType, error)
	MarkChatReadWithReceiptsThrough(context.Context, types.JID, string) (int, types.ReceiptType, error)
}

func executeDelegatedMarkRead(ctx context.Context, a delegatedMarkReadApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	read := true
	if req.Read != nil {
		read = *req.Read
	}
	if req.Receipts && !read {
		return sendDelegateResponse{}, fmt.Errorf("--receipts only applies to mark-read")
	}
	if req.Kind == markReadThroughKind {
		if !read || strings.TrimSpace(req.ThroughMessageID) == "" || req.ThroughMessageID != strings.TrimSpace(req.ThroughMessageID) {
			return sendDelegateResponse{}, fmt.Errorf("bounded mark-read requires an exact nonempty inbound message ID and read=true")
		}
	} else if req.ThroughMessageID != "" {
		return sendDelegateResponse{}, fmt.Errorf("explicit read boundary requires send kind %q", markReadThroughKind)
	}
	toJID, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	// Receipt mode never enters app-state recovery.
	var receipts *int
	var receiptType string
	if req.Receipts {
		n, kind, err := markReadReceipts(ctx, a, toJID, req.ThroughMessageID)
		if err != nil {
			return sendDelegateResponse{}, err
		}
		receipts = &n
		receiptType = string(kind)
	} else {
		var err error
		if req.ThroughMessageID != "" {
			err = a.MarkChatReadThrough(ctx, toJID, req.ThroughMessageID)
		} else {
			err = a.MarkChatRead(ctx, toJID, read)
		}
		if err != nil {
			return sendDelegateResponse{}, err
		}
	}
	action := "mark-read"
	if !read {
		action = "mark-unread"
	}
	return sendDelegateResponse{OK: true, Chat: toJID.String(), Action: action, Receipts: receipts, ReceiptType: receiptType}, nil
}

type delegatedChatStateApp interface {
	recipientResolverApp
	ArchiveChat(context.Context, types.JID, bool) error
	PinChat(context.Context, types.JID, bool) error
	MuteChat(context.Context, types.JID, bool, time.Duration) error
}

func executeDelegatedChatState(ctx context.Context, a delegatedChatStateApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	var run func(types.JID) error
	switch req.ChatStateAction {
	case "archive", "unarchive":
		run = func(jid types.JID) error { return a.ArchiveChat(ctx, jid, req.ChatStateAction == "archive") }
	case "pin", "unpin":
		run = func(jid types.JID) error { return a.PinChat(ctx, jid, req.ChatStateAction == "pin") }
	case "mute":
		run = func(jid types.JID) error { return a.MuteChat(ctx, jid, true, millisDuration(req.MuteDurationMS, 0)) }
	case "unmute":
		run = func(jid types.JID) error { return a.MuteChat(ctx, jid, false, 0) }
	default:
		return sendDelegateResponse{}, fmt.Errorf("unsupported chat state action %q", req.ChatStateAction)
	}
	toJID, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if err := run(toJID); err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, Chat: toJID.String(), Action: req.ChatStateAction}, nil
}

func executeDelegatedPresence(ctx context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	state, err := presenceStateFromString(req.PresenceState)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	toJID, err := wa.ParseUserOrJID(req.To)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	toJID = warmupDelegatedRecipient(ctx, a, toJID)
	chatMedia, err := presenceMediaFromString(req.PresenceMedia)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if err := sendPresenceWithRetry(ctx, reconnectForSend(a), func(ctx context.Context) error {
		return a.WA().SendChatPresence(ctx, toJID, state, chatMedia)
	}); err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, Sent: true, To: toJID.String()}, nil
}

type delegatedPresenceWatchApp interface {
	WatchPresence(context.Context, types.JID, time.Duration) (*app.PresenceState, error)
}

func executeDelegatedPresenceSubscribe(ctx context.Context, a delegatedPresenceWatchApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	if req.PresenceWaitMS < 0 {
		return sendDelegateResponse{}, fmt.Errorf("presence wait must be >= 0")
	}
	toJID, err := wa.ParseUserOrJID(req.To)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	state, err := a.WatchPresence(ctx, toJID, time.Duration(req.PresenceWaitMS)*time.Millisecond)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	return sendDelegateResponse{OK: true, To: toJID.String(), Presence: state}, nil
}

func executeDelegatedEdit(ctx context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	mentionedJIDs, err := parseMentionedJIDs(req.Mentions)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	msg, chatJID, err := loadMessageMutationTarget(ctx, a, req.To, req.ID)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if err := validateMessageCanEdit(msg, time.Now().UTC()); err != nil {
		return sendDelegateResponse{}, err
	}
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
		return a.WA().EditMessage(ctx, chatJID, types.MessageID(msg.MsgID), req.Message, mentionedJIDs)
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if err := a.DB().UpdateMessageText(msg.ChatJID, msg.MsgID, req.Message); err != nil {
		return sendDelegateResponse{}, fmt.Errorf("store edited message text: %w", err)
	}
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	return sendDelegateResponse{OK: true, Sent: true, To: chatJID.String(), ID: string(sentID), Target: msg.MsgID}, nil
}

func executeDelegatedText(ctx context.Context, a delegatedFileApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	if err := validateDelegatedPrivateReply(req); err != nil {
		return sendDelegateResponse{}, err
	}
	ephemeral := textEphemeralOptions{
		Enabled:     req.Ephemeral,
		Duration:    req.EphemeralDuration,
		DurationSet: req.EphemeralDurationSet,
	}
	if err := validateTextEphemeralOptions(ephemeral); err != nil {
		return sendDelegateResponse{}, err
	}
	toJID, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if !req.AllowSelf {
		if err := validateTextRecipient(a.WA(), toJID); err != nil {
			return sendDelegateResponse{}, err
		}
	}
	toJID = warmupDelegatedRecipient(ctx, a, toJID)
	mentionedJIDs, err := parseMentionedJIDs(req.Mentions)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	preview, previewWarning := fetchLinkPreview(ctx, req.Message, req.NoPreview)
	var thumbnailWarning string
	msgID, storeErr, err := sendTextWithHistory(ctx, a, reconnectForSend(a), toJID, req.Message, req.ReplyTo, req.ReplyToSender, preview, mentionedJIDs, ephemeral, textSendOptions{allowSelf: req.AllowSelf, replyToChat: req.ReplyToChat, warn: func(msg string) { thumbnailWarning = msg }})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	resp := sendDelegateResponse{OK: true, Sent: true, To: toJID.String(), ID: string(msgID), PreviewWarning: previewWarning, ThumbWarning: thumbnailWarning}
	if storeErr != nil {
		resp.StoreWarning = storeErr.Error()
	}
	return resp, nil
}

// delegatedSendFileOptions reads a file or voice request into sendFile's
// options, refusing a malformed one before anything is resolved or uploaded.
func delegatedSendFileOptions(req sendDelegateRequest) (sendFileOptions, error) {
	maxSize, err := resolveSendFileMaxSize(req.MaxSizeBytes)
	if err != nil {
		return sendFileOptions{}, err
	}
	ptt := req.PTT || req.Kind == "voice" || req.Kind == voiceMetadataKind
	mediaAs, err := validateSendFileMediaOptions(req.As, ptt)
	if err != nil {
		return sendFileOptions{}, err
	}
	voice, err := parseVoiceNoteMetadata(req.Seconds, req.Waveform, ptt)
	if err != nil {
		return sendFileOptions{}, err
	}
	if (req.Seconds != nil || req.Waveform != nil) && req.Kind != voiceMetadataKind {
		return sendFileOptions{}, fmt.Errorf("voice metadata requires the %q request kind; restart sync after upgrading", voiceMetadataKind)
	}
	return sendFileOptions{
		filename:      req.Filename,
		caption:       req.Caption,
		mimeOverride:  req.MIME,
		mediaAs:       mediaAs,
		replyTo:       req.ReplyTo,
		replyToSender: req.ReplyToSender,
		ptt:           ptt,
		maxSize:       maxSize,
		voice:         voice,
	}, nil
}

// delegatedFileApp is what a delegated file or voice send needs of the sync
// process's app.
type delegatedFileApp interface {
	DB() *store.DB
	WA() app.WAClient
	StoreDir() string
	Events() *out.EventWriter
	Connect(context.Context, bool, func(string)) error
}

func executeDelegatedFile(ctx context.Context, a delegatedFileApp, req sendDelegateRequest) (sendDelegateResponse, error) {
	opts, err := delegatedSendFileOptions(req)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	toJID, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	toJID = warmupDelegatedRecipient(ctx, a, toJID)
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	res, err := runFileSendOperation(ctx, reconnectForSend(a), req.File, func(ctx context.Context) (sendDelegateResponse, error) {
		outcome, err := sendFile(ctx, a, toJID, req.File, opts)
		if err != nil {
			return sendDelegateResponse{}, err
		}
		resp := sendDelegateResponse{OK: true, Sent: true, To: toJID.String(), ID: outcome.id, File: outcome.meta, VoiceWarning: outcome.voiceWarning}
		if outcome.storeWarning != nil {
			resp.StoreWarning = outcome.storeWarning.Error()
		}
		return resp, nil
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	// The sync process says it too, since a socket client may not, without
	// breaking its NDJSON event stream.
	warnDelegatedVoiceNoteMetadata(a.Events(), os.Stderr, res.VoiceWarning)
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	return res, nil
}

func executeDelegatedSticker(ctx context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	toJID, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	toJID = warmupDelegatedRecipient(ctx, a, toJID)
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	res, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (sendDelegateResponse, error) {
		outcome, err := sendSticker(ctx, a, toJID, req.File, sendStickerOptions{
			replyTo:       req.ReplyTo,
			replyToSender: req.ReplyToSender,
		})
		if err != nil {
			return sendDelegateResponse{}, err
		}
		resp := sendDelegateResponse{OK: true, Sent: true, To: toJID.String(), ID: outcome.id, File: outcome.meta}
		if outcome.storeWarning != nil {
			resp.StoreWarning = outcome.storeWarning.Error()
		}
		return resp, nil
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	return res, nil
}

func executeDelegatedReact(ctx context.Context, a *app.App, req sendDelegateRequest) (sendDelegateResponse, error) {
	chat, senderJID, ownershipWarning, err := resolveReactionTarget(ctx, a.DB(), a.WA(), req.To, req.Sender, req.ID)
	if err != nil {
		return sendDelegateResponse{}, err
	}
	chat = warmupDelegatedRecipient(ctx, a, chat)
	if err := warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr); err != nil {
		return sendDelegateResponse{}, err
	}
	sentID, err := runSendOperation(ctx, reconnectForSend(a), func(ctx context.Context) (types.MessageID, error) {
		return a.WA().SendReaction(ctx, chat, senderJID, types.MessageID(req.ID), req.Reaction)
	})
	if err != nil {
		return sendDelegateResponse{}, err
	}
	now := time.Now().UTC()
	storeErr := upsertSentReaction(ctx, a.DB(), a.WA(), chat, sentID, req.ID, req.Reaction, now)
	waitForPostSendRetryReceipts(ctx, millisDuration(req.PostSendWaitMS, 0))
	resp := sendDelegateResponse{OK: true, Sent: true, To: chat.String(), ID: string(sentID), Target: req.ID, Reaction: req.Reaction, ReactWarning: ownershipWarning}
	if storeErr != nil {
		resp.StoreWarning = storeErr.Error()
	}
	return resp, nil
}

func writeDelegatedSendOutput(flags *rootFlags, kind string, resp sendDelegateResponse) error {
	warnLinkPreviewSkipped(os.Stderr, resp.PreviewWarning)
	warnSend(os.Stderr, resp.ThumbWarning)
	warnSend(os.Stderr, resp.VoiceWarning)
	warnSend(os.Stderr, resp.ReactWarning)
	warnSendStoreFailureMsg(os.Stderr, resp.ID, resp.StoreWarning)
	if flags.asJSON {
		body := map[string]any{"sent": resp.Sent, "to": resp.To, "id": resp.ID}
		if resp.File != nil {
			body["file"] = resp.File
		}
		if resp.StoreWarning != "" {
			body["store_warning"] = resp.StoreWarning
		}
		if kind == "react" {
			body["target"] = resp.Target
			body["reaction"] = resp.Reaction
		}
		if kind == "poll" {
			body["question"] = resp.Question
			body["options"] = resp.Options
		}
		if kind == "poll_vote" {
			body["target"] = resp.Target
			body["selected"] = resp.Selected
		}
		if kind == "button_list_select" {
			body["target"] = resp.Target
			body["selected"] = resp.SelectedOption
		}
		return out.WriteJSON(os.Stdout, body)
	}
	switch kind {
	case "file":
		fmt.Fprintf(os.Stdout, "Sent %s to %s (id %s)\n", resp.File["name"], resp.To, resp.ID)
	case "sticker":
		fmt.Fprintf(os.Stdout, "Sent sticker to %s (id %s)\n", resp.To, resp.ID)
	case "location":
		fmt.Fprintf(os.Stdout, "Sent location to %s (id %s)\n", resp.To, resp.ID)
	case "contact":
		fmt.Fprintf(os.Stdout, "Sent contact to %s (id %s)\n", resp.To, resp.ID)
	case "voice":
		fmt.Fprintf(os.Stdout, "Sent voice note to %s (id %s)\n", resp.To, resp.ID)
	case "react":
		if resp.Reaction == "" {
			fmt.Fprintf(os.Stdout, "Removed reaction from %s (id %s)\n", resp.Target, resp.ID)
		} else {
			fmt.Fprintf(os.Stdout, "Reacted %s to %s (id %s)\n", resp.Reaction, resp.Target, resp.ID)
		}
	case "poll":
		fmt.Fprintf(os.Stdout, "Sent poll to %s (id %s)\n", resp.To, resp.ID)
	case "poll_vote":
		fmt.Fprintf(os.Stdout, "Voted on %s in %s (id %s)\n", resp.Target, resp.To, resp.ID)
	case "button_list_select":
		label := ""
		if resp.SelectedOption != nil {
			label = resp.SelectedOption.DisplayText
		}
		fmt.Fprintf(os.Stdout, "Selected %q on %s in %s (id %s)\n", label, resp.Target, resp.To, resp.ID)
	default:
		fmt.Fprintf(os.Stdout, "Sent to %s (id %s)\n", resp.To, resp.ID)
	}
	return nil
}

func warmupDelegatedRecipient(ctx context.Context, a interface{ WA() app.WAClient }, jid types.JID) types.JID {
	return wa.WarmupRecipient(ctx, a.WA(), jid, os.Stderr)
}

func durationMillis(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64(d / time.Millisecond)
}

func millisDuration(ms int64, fallback time.Duration) time.Duration {
	if ms <= 0 {
		return fallback
	}
	return time.Duration(ms) * time.Millisecond
}

func commandTimeout(flags *rootFlags) time.Duration {
	if flags == nil || flags.timeout <= 0 {
		return 5 * time.Minute
	}
	return flags.timeout
}

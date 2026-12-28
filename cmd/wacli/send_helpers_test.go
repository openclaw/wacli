package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/fsutil"
	"github.com/openclaw/wacli/internal/store"
	"github.com/openclaw/wacli/internal/wa"
	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
)

func TestRunSendOperationRetriesRetryableError(t *testing.T) {
	var reconnects int
	attempts := 0

	got, err := runSendOperation(context.Background(), func(ctx context.Context) error {
		reconnects++
		return nil
	}, func(ctx context.Context) (string, error) {
		attempts++
		if attempts == 1 {
			return "", fmt.Errorf("failed to get device list: failed to send usync query: %w", whatsmeow.ErrIQTimedOut)
		}
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("runSendOperation: %v", err)
	}
	if got != "ok" {
		t.Fatalf("expected ok, got %q", got)
	}
	if reconnects != 1 {
		t.Fatalf("expected 1 reconnect, got %d", reconnects)
	}
}

func TestRunSendOperationDoesNotRetryValidationError(t *testing.T) {
	var reconnects int

	_, err := runSendOperation(context.Background(), func(ctx context.Context) error {
		reconnects++
		return nil
	}, func(ctx context.Context) (string, error) {
		return "", errors.New("permission denied")
	})
	if err == nil {
		t.Fatalf("expected error")
	}
	if reconnects != 0 {
		t.Fatalf("expected no reconnect, got %d", reconnects)
	}
}

func TestRunSendAttemptTimesOut(t *testing.T) {
	_, err := runSendAttempt(context.Background(), 20*time.Millisecond, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if err.Error() != "send timed out after 20ms" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunSendAttemptReportsCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := runSendAttempt(ctx, time.Hour, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "1h0m0s") {
		t.Fatalf("err = %v, want caller deadline", err)
	}
}

func TestWaitForPostSendRetryReceipts(t *testing.T) {
	start := time.Now()
	waitForPostSendRetryReceipts(context.Background(), 10*time.Millisecond)
	if elapsed := time.Since(start); elapsed < 10*time.Millisecond {
		t.Fatalf("wait elapsed %s, want at least 10ms", elapsed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start = time.Now()
	waitForPostSendRetryReceipts(ctx, time.Minute)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("canceled wait elapsed %s, want quick return", elapsed)
	}

	start = time.Now()
	waitForPostSendRetryReceipts(context.Background(), 0)
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("disabled wait elapsed %s, want quick return", elapsed)
	}
}

func TestIsRetryableSendError(t *testing.T) {
	if !isRetryableSendError(fmt.Errorf("wrapped: %w", whatsmeow.ErrIQTimedOut)) {
		t.Fatalf("expected ErrIQTimedOut to be retryable")
	}
	if !isRetryableSendError(errors.New("failed to get user info for 123@s.whatsapp.net to fill LID cache: failed to send usync query: info query timed out")) {
		t.Fatalf("expected wrapped usync timeout to be retryable")
	}
	if isRetryableSendError(errors.New("permission denied")) {
		t.Fatalf("did not expect arbitrary error to be retryable")
	}
}

func TestWarnRapidSendIfNeededWarnsAndUpdatesMarker(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	var stderr bytes.Buffer

	if err := warnRapidSendIfNeeded(dir, now, &stderr); err != nil {
		t.Fatalf("first warning check: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("first send warned: %q", stderr.String())
	}

	if err := warnRapidSendIfNeeded(dir, now.Add(time.Second), &stderr); err != nil {
		t.Fatalf("second warning check: %v", err)
	}
	if got := stderr.String(); !strings.Contains(got, "warning: send command was invoked 1s after the previous send") {
		t.Fatalf("expected rapid-send warning, got %q", got)
	}

	info, err := os.Stat(filepath.Join(dir, lastSendAttemptFile))
	if err != nil {
		t.Fatalf("stat marker: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("marker mode = %04o, want 0600", got)
	}
}

func TestWarnRapidSendIfNeededSkipsOldOrInvalidMarker(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(dir, lastSendAttemptFile)

	if err := fsutil.WritePrivateFile(path, []byte(now.Add(-rapidSendWarningThreshold).Format(time.RFC3339Nano))); err != nil {
		t.Fatalf("write old marker: %v", err)
	}
	var stderr bytes.Buffer
	if err := warnRapidSendIfNeeded(dir, now, &stderr); err != nil {
		t.Fatalf("old marker warning check: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("old marker warned: %q", stderr.String())
	}

	if err := fsutil.WritePrivateFile(path, []byte("not a timestamp")); err != nil {
		t.Fatalf("write invalid marker: %v", err)
	}
	if err := warnRapidSendIfNeeded(dir, now.Add(time.Second), &stderr); err != nil {
		t.Fatalf("invalid marker warning check: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("invalid marker warned: %q", stderr.String())
	}
}

type mockUserInfoClient struct {
	storedLIDs   map[types.JID]types.JID
	storedPN     types.JID
	getUserInfo  func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
	isOnWhatsApp func(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error)
}

func (m *mockUserInfoClient) GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
	if m.getUserInfo == nil {
		return nil, nil
	}
	return m.getUserInfo(ctx, jids)
}

func (m *mockUserInfoClient) CachedPNToLID(_ context.Context, jid types.JID) types.JID {
	if lid, ok := m.storedLIDs[jid]; ok {
		return lid
	}
	return jid
}

func (m *mockUserInfoClient) ResolveLIDToPN(context.Context, types.JID) types.JID {
	return m.storedPN
}

func (m *mockUserInfoClient) IsOnWhatsApp(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
	if m.isOnWhatsApp == nil {
		return nil, nil
	}
	return m.isOnWhatsApp(ctx, phones)
}

func TestWarmupRecipientSkipNonUserServer(t *testing.T) {
	called := false
	mock := &mockUserInfoClient{
		getUserInfo: func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
			called = true
			return nil, nil
		},
	}

	var stderr bytes.Buffer
	groupJID := types.NewJID("12345", types.GroupServer)
	got := wa.WarmupRecipient(context.Background(), mock, groupJID, &stderr)
	if got != groupJID {
		t.Fatalf("warmupRecipient returned %s, want %s", got, groupJID)
	}
	if called {
		t.Fatal("GetUserInfo should not be called for group JIDs")
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestWarmupRecipientCallsGetUserInfoForUserServer(t *testing.T) {
	called := false
	mock := &mockUserInfoClient{
		getUserInfo: func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
			called = true
			if len(jids) != 1 {
				t.Fatalf("expected 1 JID, got %d", len(jids))
			}
			if jids[0].String() != "15551234567@s.whatsapp.net" {
				t.Fatalf("unexpected JID: %s", jids[0].String())
			}
			return nil, nil
		},
	}

	var stderr bytes.Buffer
	userJID := types.NewJID("15551234567", types.DefaultUserServer)
	got := wa.WarmupRecipient(context.Background(), mock, userJID, &stderr)
	if got != userJID {
		t.Fatalf("warmupRecipient returned %s, want %s", got, userJID)
	}
	if !called {
		t.Fatal("GetUserInfo should be called for user JIDs")
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestWarmupRecipientCanonicalizesRegisteredPhone(t *testing.T) {
	input := types.NewJID("15559991234567", types.DefaultUserServer)
	canonical := types.NewJID("15551234567", types.DefaultUserServer)
	mock := &mockUserInfoClient{
		isOnWhatsApp: func(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
			if len(phones) != 1 || phones[0] != "+15559991234567" {
				t.Fatalf("unexpected phone query: %v", phones)
			}
			return []types.IsOnWhatsAppResponse{{
				JID:  canonical,
				IsIn: true,
			}}, nil
		},
		getUserInfo: func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
			if len(jids) != 1 || jids[0] != canonical {
				t.Fatalf("expected canonical JID %s, got %v", canonical, jids)
			}
			return nil, nil
		},
	}

	var stderr bytes.Buffer
	got := wa.WarmupRecipient(context.Background(), mock, input, &stderr)
	if got != canonical {
		t.Fatalf("warmupRecipient returned %s, want %s", got, canonical)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestWarmupRecipientRequestsUserInfoOnlyForNewRecipient(t *testing.T) {
	pn := types.NewJID("15551234567", types.DefaultUserServer)
	lid := types.NewJID("999123456789", types.HiddenUserServer)
	previousOwner := types.NewJID("999000000000", types.HiddenUserServer)
	other := types.NewJID("15550000000", types.DefaultUserServer)
	device := lid
	device.Device = 7
	for _, tc := range []struct {
		name                                     string
		input, stored, reverse, registered, want types.JID
		registrations, userInfo                  int
	}{
		{"new number", pn, pn, types.EmptyJID, pn, lid, 1, 1},
		{"known pair", pn, lid, pn, pn, lid, 1, 0},
		{"new owner", pn, previousOwner, pn, pn, lid, 1, 1},
		{"changed registration phone", pn, lid, pn, other, lid, 1, 1},
		{"stale reverse mapping", pn, lid, other, pn, lid, 1, 1},
		{"unknown LID", lid, pn, types.EmptyJID, pn, lid, 0, 1},
		{"known LID", lid, lid, pn, pn, lid, 0, 0},
		{"reassigned LID", lid, previousOwner, pn, pn, lid, 0, 1},
		{"specific device", device, lid, pn, pn, device, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var registrations, userInfo int
			storedLIDs := map[types.JID]types.JID{pn: tc.stored}
			mock := &mockUserInfoClient{
				storedLIDs: storedLIDs, storedPN: tc.reverse,
				isOnWhatsApp: func(context.Context, []string) ([]types.IsOnWhatsAppResponse, error) {
					registrations++
					storedLIDs[pn] = lid // whatsmeow stores the LID it finds.
					return []types.IsOnWhatsAppResponse{{JID: lid, PhoneNumber: tc.registered, IsIn: true}}, nil
				},
				getUserInfo: func(context.Context, []types.JID) (map[types.JID]types.UserInfo, error) {
					userInfo++
					return nil, nil
				},
			}
			got := wa.WarmupRecipient(t.Context(), mock, tc.input, io.Discard)
			if got != tc.want || registrations != tc.registrations || userInfo != tc.userInfo {
				t.Fatalf("recipient=%s registrations=%d user info=%d, want %s, %d and %d", got, registrations, userInfo, tc.want, tc.registrations, tc.userInfo)
			}
		})
	}
}

func TestWarmupRecipientKeepsOriginalOnRegistrationError(t *testing.T) {
	input := types.NewJID("15559991234567", types.DefaultUserServer)
	mock := &mockUserInfoClient{
		isOnWhatsApp: func(ctx context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
			return nil, errors.New("registration failed")
		},
		getUserInfo: func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
			if len(jids) != 1 || jids[0] != input {
				t.Fatalf("expected original JID %s, got %v", input, jids)
			}
			return nil, nil
		},
	}

	var stderr bytes.Buffer
	got := wa.WarmupRecipient(context.Background(), mock, input, &stderr)
	if got != input {
		t.Fatalf("warmupRecipient returned %s, want %s", got, input)
	}
	if !strings.Contains(stderr.String(), "warn: send registration warmup for") {
		t.Fatalf("expected registration warning, got %q", stderr.String())
	}
}

func TestWarmupRecipientLogsErrorToStderr(t *testing.T) {
	mock := &mockUserInfoClient{
		getUserInfo: func(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
			return nil, errors.New("simulated failure")
		},
	}

	var stderr bytes.Buffer
	userJID := types.NewJID("15551234567", types.DefaultUserServer)
	got := wa.WarmupRecipient(context.Background(), mock, userJID, &stderr)
	if got != userJID {
		t.Fatalf("warmupRecipient returned %s, want %s", got, userJID)
	}
	if stderr.Len() == 0 {
		t.Fatal("expected stderr output on error")
	}
	if !strings.Contains(stderr.String(), "warn: send warmup for") {
		t.Fatalf("expected warning in stderr, got: %q", stderr.String())
	}
}

type uploadDeadlineWA struct {
	*fakeSendFileWA
	deadline time.Time
}

func (f *uploadDeadlineWA) Upload(ctx context.Context, data []byte, mediaType whatsmeow.MediaType) (whatsmeow.UploadResponse, error) {
	f.deadline, _ = ctx.Deadline()
	return f.fakeSendFileWA.Upload(ctx, data, mediaType)
}

func TestFileSendUploadDeadlineGrowsWithFileSize(t *testing.T) {
	a, _, _ := newSendFileFixture(t)
	wa := &uploadDeadlineWA{fakeSendFileWA: a.wa.(*fakeSendFileWA)}
	a.wa = wa
	path := filepath.Join(t.TempDir(), "large.zip")
	if err := os.WriteFile(path, make([]byte, 17*1024*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	to := types.NewJID("15550000001", types.DefaultUserServer)
	send := func(ctx context.Context) {
		t.Helper()
		_, err := runFileSendOperation(ctx, nil, path, func(ctx context.Context) (sendFileOutcome, error) {
			return sendFile(ctx, a, to, path, sendFileOptions{})
		})
		if err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	start := time.Now()
	send(context.Background())
	if got, want := wa.deadline.Sub(start), sendAttemptTimeout+272*time.Second; got < want-time.Second || got > want+time.Second {
		t.Fatalf("upload deadline in %s, want %s", got, want)
	}

	callerCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	callerDeadline, _ := callerCtx.Deadline()
	send(callerCtx)
	if !wa.deadline.Equal(callerDeadline) {
		t.Fatalf("upload deadline = %s, want caller deadline %s", wa.deadline, callerDeadline)
	}
}

// A caller that left gets no second attempt. Sync doesn't reconnect for it, but
// finishes a reconnect that already started.
func TestDepartedCallerIsNotRetried(t *testing.T) {
	lookupErr := fmt.Errorf("failed to get device list: %w", whatsmeow.ErrIQTimedOut)
	for _, at := range []string{"lookup", "reconnect", "second attempt"} {
		t.Run(at, func(t *testing.T) {
			caller, leave := context.WithCancel(t.Context())
			defer leave()
			attempts, reconnected := 0, false
			_, err := runSendOperation(wa.WithCaller(t.Context(), caller), func(ctx context.Context) error {
				if at == "reconnect" {
					leave()
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(50 * time.Millisecond):
					reconnected = true
					return nil
				}
			}, func(context.Context) (string, error) {
				attempts++
				if at == "lookup" || attempts == 2 {
					leave()
				}
				if attempts == 1 {
					return "", lookupErr
				}
				return "ok", nil
			})
			if reconnected != (at != "lookup") {
				t.Errorf("reconnected=%v", reconnected)
			}
			if at == "second attempt" {
				if err != nil || attempts != 2 {
					t.Fatalf("err=%v attempts=%d, want the second attempt to succeed", err, attempts)
				}
				return
			}
			if !errors.Is(err, whatsmeow.ErrIQTimedOut) || attempts != 1 {
				t.Fatalf("err=%v attempts=%d, want the first error alone", err, attempts)
			}
		})
	}
}

// heldLookupWA never answers a lookup, and its caller leaves or its attempt
// ends during it.
type heldLookupWA struct {
	app.WAClient
	leave     func()
	keptGoing bool
}

func (f *heldLookupWA) hold(ctx context.Context) error {
	f.leave()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		f.keptGoing = true
	}
	return errors.New("no answer")
}

func (f *heldLookupWA) IsOnWhatsApp(ctx context.Context, _ []string) ([]types.IsOnWhatsAppResponse, error) {
	return nil, f.hold(ctx)
}

func (f *heldLookupWA) GetGroupInfo(ctx context.Context, _ types.JID) (*types.GroupInfo, error) {
	return nil, f.hold(ctx)
}

func (f *heldLookupWA) ResolvePNToLID(ctx context.Context, jid types.JID) types.JID {
	_ = f.hold(ctx)
	return jid
}

func (*heldLookupWA) CachedPNToLID(_ context.Context, jid types.JID) types.JID { return jid }

func (*heldLookupWA) ResolveLIDToPN(_ context.Context, jid types.JID) types.JID { return jid }

func (*heldLookupWA) GetUserInfo(ctx context.Context, _ []types.JID) (map[types.JID]types.UserInfo, error) {
	return nil, ctx.Err()
}

func (*heldLookupWA) LinkedJID() string { return "" }

func (*heldLookupWA) SendProtoMessage(ctx context.Context, _ types.JID, _ *waProto.Message) (types.MessageID, error) {
	return "", errors.Join(ctx.Err(), wa.CallerContext(ctx).Err())
}

func (*heldLookupWA) SendPollVote(ctx context.Context, _ *types.MessageInfo, _ []string) (types.MessageID, error) {
	return "", errors.Join(ctx.Err(), wa.CallerContext(ctx).Err())
}

type heldLookupApp struct {
	pollVoteApp
	wa  *heldLookupWA
	db  *store.DB
	dir string
}

func (a heldLookupApp) WA() app.WAClient                          { return a.wa }
func (a heldLookupApp) DB() *store.DB                             { return a.db }
func (a heldLookupApp) StoreDir() string                          { return a.dir }
func (a heldLookupApp) LocalResolver() (app.LocalResolver, error) { return a.wa, nil }

// heldIdentityWA knows the phone number of an account, and never answers
// whose number it is now.
type heldIdentityWA struct {
	*heldLookupWA
	phone types.JID
}

func (f heldIdentityWA) ResolveLIDToPN(context.Context, types.JID) types.JID { return f.phone }

func (f heldIdentityWA) GetUserInfo(ctx context.Context, _ []types.JID) (map[types.JID]types.UserInfo, error) {
	return nil, f.hold(ctx)
}

// The lookups before a send must not hold up the next one: they end when the
// caller leaves, and when their own attempt does.
func TestDepartedCallerEndsLookups(t *testing.T) {
	person := types.NewJID("15550000001", types.DefaultUserServer)
	group := types.NewJID("120363000000000001", types.GroupServer)
	for name, lookup := range map[string]func(context.Context, heldLookupApp, string) error{
		"registration": func(ctx context.Context, a heldLookupApp, _ string) error {
			warmupDelegatedRecipient(ctx, a, person)
			return errors.Join(ctx.Err(), wa.CallerContext(ctx).Err())
		},
		"private reply chat": func(ctx context.Context, a heldLookupApp, _ string) error {
			lid := types.NewJID("20001", types.HiddenUserServer)
			if err := a.db.UpsertChat(person.String(), "dm", "Synthetic", time.Now()); err != nil {
				return err
			}
			if got := privateReplyHistoryChat(ctx, heldIdentityWA{a.wa, person}, a.db, lid); got != lid {
				t.Errorf("history chat = %s, want the unverified number left alone", got)
			}
			return errors.Join(ctx.Err(), wa.CallerContext(ctx).Err())
		},
		"text quote": func(ctx context.Context, a heldLookupApp, _ string) error {
			_, err := sendTextMessage(ctx, a, person, "hi", "quoted", "", nil, nil, textEphemeralOptions{}, textSendOptions{})
			return err
		},
		"text timer": func(ctx context.Context, a heldLookupApp, _ string) error {
			_, err := sendTextMessage(ctx, a, group, "hi", "", "", nil, nil, textEphemeralOptions{Enabled: true}, textSendOptions{})
			return err
		},
		"file quote": func(ctx context.Context, a heldLookupApp, path string) error {
			_, err := sendFile(ctx, a, person, path, sendFileOptions{replyTo: "quoted"})
			return err
		},
		"sticker quote": func(ctx context.Context, a heldLookupApp, path string) error {
			_, err := sendSticker(ctx, a, person, path, sendStickerOptions{replyTo: "quoted"})
			return err
		},
		"edited or pinned message": func(ctx context.Context, a heldLookupApp, _ string) error {
			_, _, err := loadMessageMutationTarget(ctx, a, person.String(), "target")
			return err
		},
		"selected message": func(ctx context.Context, a heldLookupApp, _ string) error {
			_, _, err := loadSelectTargetMessage(ctx, a, person, "target")
			return err
		},
		"voted poll": func(ctx context.Context, a heldLookupApp, _ string) error {
			_, err := sendPollVote(ctx, a, person, "target", "", nil)
			return err
		},
	} {
		for _, end := range []string{"caller leaves", "attempt ends"} {
			t.Run(name+" "+end, func(t *testing.T) {
				_, db, _ := newSendFileFixture(t)
				caller, leave := context.WithCancel(t.Context())
				defer leave()
				attempt, expire := context.WithCancel(t.Context())
				defer expire()
				ended, stop := caller, leave
				if end == "attempt ends" {
					ended, stop = attempt, expire
				}
				a := heldLookupApp{wa: &heldLookupWA{leave: stop}, db: db, dir: t.TempDir()}
				sticker := filepath.Join(a.dir, "sticker.webp")
				for path, data := range map[string][]byte{sticker: testWebPVP8X(512, 512, false, nil), filepath.Join(a.dir, "session.db"): nil} {
					if err := os.WriteFile(path, data, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if err := lookup(wa.WithCaller(attempt, caller), a, sticker); err == nil {
					t.Error("the send went on")
				}
				if ended.Err() == nil || a.wa.keptGoing {
					t.Fatalf("looked up=%v kept going=%v, want the lookup canceled", ended.Err() != nil, a.wa.keptGoing)
				}
			})
		}
	}
}

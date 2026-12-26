package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openclaw/wacli/internal/app"
	"github.com/openclaw/wacli/internal/fsutil"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

const sendAttemptTimeout = 45 * time.Second
const minUploadBytesPerSecond = 64 * 1024
const postSendRetryReceiptWait = 2 * time.Second
const rapidSendWarningThreshold = 5 * time.Second
const lastSendAttemptFile = ".last-send-at"

func delegateSendAndPrint(ctx context.Context, flags *rootFlags, openErr error, req sendDelegateRequest) error {
	kind := req.Kind
	if req.File != "" {
		if abs, err := filepath.Abs(req.File); err == nil {
			req.File = abs
		}
	}
	// Older sync processes must reject caller-supplied metadata. The CLI
	// still formats the result as the original file or voice command.
	if req.Seconds != nil || req.Waveform != nil {
		req.Kind = voiceMetadataKind
	}
	resp, delegated, err := tryDelegateSend(ctx, flags, openErr, req)
	if !delegated {
		return openErr
	}
	if err != nil {
		return err
	}
	return writeDelegatedSendOutput(flags, kind, resp)
}

func prepareDirectSend(ctx context.Context, a *app.App, to string, opts recipientOptions) (types.JID, error) {
	if err := a.EnsureAuthed(ctx); err != nil {
		return types.JID{}, err
	}
	jid, err := resolveRecipient(a, to, opts)
	if err != nil {
		return types.JID{}, err
	}
	return connectForSend(ctx, a, jid)
}

func connectForSend(ctx context.Context, a *app.App, jid types.JID) (types.JID, error) {
	if err := a.Connect(ctx, false, nil); err != nil {
		return types.JID{}, err
	}
	jid = warmupRecipient(ctx, a.WA(), jid, os.Stderr)
	return jid, warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr)
}

func prepareDelegatedSend(ctx context.Context, a *app.App, req sendDelegateRequest) (types.JID, error) {
	jid, err := resolveRecipient(a, req.To, recipientOptions{pick: req.Pick, asJSON: true})
	if err != nil {
		return types.JID{}, err
	}
	jid = warmupDelegatedRecipient(ctx, a, jid)
	return jid, warnRapidSendIfNeeded(a.StoreDir(), time.Now().UTC(), os.Stderr)
}

func runSendOperation[T any](
	ctx context.Context,
	reconnect func(context.Context) error,
	op func(context.Context) (T, error),
) (T, error) {
	return runOperationWithRetry(ctx, reconnect, op, isRetryableSendError, sendAttemptTimeout)
}

func runFileSendOperation[T any](
	ctx context.Context,
	reconnect func(context.Context) error,
	filePath string,
	op func(context.Context) (T, error),
) (T, error) {
	return runOperationWithRetry(ctx, reconnect, op, isRetryableSendError, fileSendAttemptTimeout(filePath))
}

func fileSendAttemptTimeout(filePath string) time.Duration {
	info, err := os.Stat(filePath)
	if err != nil {
		return sendAttemptTimeout
	}
	return sendAttemptTimeout + time.Duration(info.Size()/minUploadBytesPerSecond)*time.Second
}

// Share the bounded attempt/reconnect mechanics while allowing idempotent
// presence updates to retain a broader policy than fresh message operations.
func runOperationWithRetry[T any](
	ctx context.Context,
	reconnect func(context.Context) error,
	op func(context.Context) (T, error),
	retryable func(error) bool,
	timeout time.Duration,
) (T, error) {
	result, err := runSendAttempt(ctx, timeout, op)
	if err == nil {
		return result, nil
	}

	var zero T
	if !retryable(err) || ctx.Err() != nil {
		return zero, err
	}
	if reconnectErr := reconnect(ctx); reconnectErr != nil {
		return zero, fmt.Errorf("%w; reconnect failed: %v", err, reconnectErr)
	}
	return runSendAttempt(ctx, timeout, op)
}

func runSendAttempt[T any](ctx context.Context, timeout time.Duration, op func(context.Context) (T, error)) (T, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		value T
		err   error
	}
	ch := make(chan result, 1)
	go func() {
		value, err := op(attemptCtx)
		ch <- result{value: value, err: err}
	}()

	select {
	case res := <-ch:
		if errors.Is(res.err, context.DeadlineExceeded) && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			var zero T
			return zero, fmt.Errorf("send timed out after %s", timeout)
		}
		return res.value, res.err
	case <-attemptCtx.Done():
		var zero T
		if errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return zero, fmt.Errorf("send timed out after %s", timeout)
		}
		return zero, attemptCtx.Err()
	}
}

func isRetryableSendError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, whatsmeow.ErrIQTimedOut) {
		return true
	}

	msg := strings.ToLower(err.Error())
	// Lookup failures precede message transmission. A generic disconnect does
	// not: whatsmeow can return it while recovering an already-submitted frame.
	// Starting the whole operation again could create a second message ID.
	return strings.Contains(msg, "failed to send usync query") ||
		strings.Contains(msg, "failed to get user info") ||
		strings.Contains(msg, "failed to get device list") ||
		strings.Contains(msg, "info query timed out")
}

func reconnectForSend(a interface {
	WA() app.WAClient
	Connect(context.Context, bool, func(string)) error
}) func(context.Context) error {
	return func(ctx context.Context) error {
		a.WA().Disconnect()
		return a.Connect(ctx, false, nil)
	}
}

func waitForPostSendRetryReceipts(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

func warnRapidSendIfNeeded(storeDir string, now time.Time, stderr io.Writer) error {
	path := filepath.Join(storeDir, lastSendAttemptFile)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read last send marker: %w", err)
	}
	if err == nil {
		last, parseErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
		if parseErr == nil {
			if elapsed := now.Sub(last); elapsed >= 0 && elapsed < rapidSendWarningThreshold {
				fmt.Fprintf(stderr, "warning: send command was invoked %s after the previous send; rapid automated sends may trigger WhatsApp rate limits or account restrictions\n", elapsed.Round(time.Second))
			}
		}
	}
	if err := fsutil.WritePrivateFile(path, []byte(now.Format(time.RFC3339Nano)+"\n")); err != nil {
		return fmt.Errorf("write last send marker: %w", err)
	}
	return nil
}

type userInfoResolver interface {
	GetUserInfo(ctx context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error)
}

type recipientWarmer interface {
	userInfoResolver
	CachedPNToLID(ctx context.Context, jid types.JID) types.JID
}

// A missing privacy token can drop a send even after a successful response.
// Resolve the registered number and prime user info for a new recipient,
// keeping lookup failures nonfatal.
func warmupRecipient(ctx context.Context, wa recipientWarmer, jid types.JID, stderr io.Writer) types.JID {
	if jid.Server != types.DefaultUserServer && jid.Server != types.HiddenUserServer {
		return jid
	}
	stored := jid
	if jid.Server == types.DefaultUserServer {
		// Read this first: the registration lookup stores the LID it finds.
		stored = wa.CachedPNToLID(ctx, jid)
		if resolver, ok := wa.(registrationChecker); ok {
			registrations, regErr := resolver.IsOnWhatsApp(ctx, []string{"+" + jid.User})
			if regErr != nil {
				fmt.Fprintf(stderr, "warn: send registration warmup for %s failed (send will proceed): %v\n", jid, regErr)
			} else if len(registrations) > 0 && registrations[0].IsIn && !registrations[0].JID.IsEmpty() {
				jid = registrations[0].JID.ToNonAD()
			}
		}
	}
	if jid.Server == types.HiddenUserServer && jid == stored {
		return jid
	}
	_, err := wa.GetUserInfo(ctx, []types.JID{jid})
	if err != nil {
		fmt.Fprintf(stderr, "warn: send warmup for %s failed (send will proceed): %v\n", jid, err)
	}
	return jid
}

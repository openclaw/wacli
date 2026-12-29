package app

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/openclaw/wacli/internal/wa"
)

// A revocation can queue both Disconnected and LoggedOut. Even if select
// chooses Disconnected first, a queued logout must prevent another dial.
func loggedOutPending(loggedOut <-chan struct{}) bool {
	select {
	case <-loggedOut:
		return true
	default:
		return false
	}
}

func (a *App) stopLoggedOut(messagesStored *atomic.Int64) (SyncResult, error) {
	a.emitOrPrint("stopping", map[string]any{
		"messages_synced": messagesStored.Load(),
		"reason":          "logged_out",
	}, "\nStopping sync (logged out).\n")
	return SyncResult{MessagesStored: messagesStored.Load()}, nil
}

func (a *App) runSyncFollow(ctx context.Context, maxReconnect time.Duration, presenceMode SyncPresenceMode, messagesStored, connectionEpoch *atomic.Int64, disconnected chan struct{}, loggedOut <-chan struct{}, staleReconnect <-chan staleReconnectRequest) (SyncResult, error) {
	// The SDK can learn a sender mapping without a new message event.
	scheduled := time.NewTicker(time.Minute)
	defer scheduled.Stop()
	giveUp := a.limitReconnect(maxReconnect)
	a.following.Store(true)
	defer a.following.Store(false)
	a.reportRefusedLogin()
	for {
		select {
		case <-scheduled.C:
			if a.wa.IsConnected() {
				a.dispatchSessionEvent(scheduledRecheck{})
			} else if a.canReconnect() {
				// A connection can end or fail to open without a Disconnected event.
				select {
				case disconnected <- struct{}{}:
				default:
				}
			}
			continue
		case <-ctx.Done():
			a.emitOrPrint("stopping", map[string]any{"messages_synced": messagesStored.Load()}, "\nStopping sync.\n")
			return SyncResult{MessagesStored: messagesStored.Load()}, nil
		case <-giveUp:
			if loggedOutPending(loggedOut) {
				return a.stopLoggedOut(messagesStored)
			}
			if _, err := a.reconnectLeft(); err != nil && ctx.Err() == nil {
				return SyncResult{MessagesStored: messagesStored.Load()}, err
			}
			continue
		case req := <-staleReconnect:
			if loggedOutPending(loggedOut) {
				return a.stopLoggedOut(messagesStored)
			}
			if epoch := connectionEpoch.Load(); epoch > 0 && req.lastSuccess.Before(time.Unix(0, epoch)) {
				continue
			}
			a.emitOrPrint("stale", map[string]any{
				"threshold":     req.threshold.String(),
				"idle_duration": req.idle.String(),
				"error_count":   req.errorCount,
				"source":        req.source,
			}, "\nKeepalive has been failing for %s (threshold %s), reconnecting...\n", req.idle, req.threshold)
			// Force-close before reconnecting, matching StreamReplaced. Without this,
			// Client.Connect can see the existing socket as still live and return nil.
			a.wa.Disconnect()
		case <-disconnected:
			if loggedOutPending(loggedOut) {
				return a.stopLoggedOut(messagesStored)
			}
			a.emitOrPrint("reconnecting", nil, "Reconnecting...\n")
		case <-loggedOut:
			return a.stopLoggedOut(messagesStored)
		}
		left, err := a.reconnectLeft()
		if err != nil && ctx.Err() == nil {
			return SyncResult{MessagesStored: messagesStored.Load()}, err
		}
		connectionEpoch.Store(nowUTC().UnixNano())
		loggedOutDuringReconnect, err := a.reconnectWhileWatchingLogout(ctx, left, presenceMode, loggedOut)
		if loggedOutDuringReconnect {
			return a.stopLoggedOut(messagesStored)
		}
		if err != nil && ctx.Err() == nil {
			// Something else may have logged in meanwhile.
			if _, err := a.reconnectLeft(); err != nil {
				return SyncResult{MessagesStored: messagesStored.Load()}, err
			}
		}
	}
}

func (a *App) runSyncUntilIdle(ctx context.Context, idleExit, maxReconnect time.Duration, presenceMode SyncPresenceMode, messagesStored, lastEvent *atomic.Int64, disconnected <-chan struct{}, loggedOut <-chan struct{}) (SyncResult, error) {
	poll := 250 * time.Millisecond
	if idleExit >= 2*time.Second {
		poll = 1 * time.Second
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.emitOrPrint("stopping", map[string]any{"messages_synced": messagesStored.Load()}, "\nStopping sync.\n")
			return SyncResult{MessagesStored: messagesStored.Load()}, nil
		case <-disconnected:
			if loggedOutPending(loggedOut) {
				return a.stopLoggedOut(messagesStored)
			}
			a.emitOrPrint("reconnecting", nil, "Reconnecting...\n")
			loggedOutDuringReconnect, err := a.reconnectWhileWatchingLogout(ctx, maxReconnect, presenceMode, loggedOut)
			if loggedOutDuringReconnect {
				return a.stopLoggedOut(messagesStored)
			}
			if err != nil {
				return SyncResult{MessagesStored: messagesStored.Load()}, err
			}
		case <-loggedOut:
			return a.stopLoggedOut(messagesStored)
		case <-ticker.C:
			if a.wa.PhoneRecoveryPending() {
				continue
			}
			last := time.Unix(0, lastEvent.Load())
			if time.Since(last) >= idleExit {
				a.emitOrPrint("idle_exit", map[string]any{
					"idle_duration":   idleExit.String(),
					"messages_synced": messagesStored.Load(),
				}, "\nIdle for %s, exiting.\n", idleExit)
				return SyncResult{MessagesStored: messagesStored.Load()}, nil
			}
		}
	}
}

// reconnect wraps ReconnectWithBackoff with an optional deadline. If maxDuration
// is positive, reconnection gives up after that long; otherwise it retries until
// ctx is cancelled.
func (a *App) reconnect(ctx context.Context, maxDuration time.Duration, presenceMode SyncPresenceMode) error {
	rctx := ctx
	var cancel context.CancelFunc
	if maxDuration > 0 {
		rctx, cancel = context.WithTimeout(ctx, maxDuration)
		defer cancel()
	}
	err := a.wa.ReconnectWithBackoff(rctx, 2*time.Second, 30*time.Second, wa.ConnectOptions{
		SuppressInitialAvailablePresence: !presenceMode.SendsAvailablePresence(),
	})
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("could not reconnect after %s: %w", maxDuration, err)
	}
	return err
}

// reconnectWhileWatchingLogout lets the terminal logout signal interrupt an
// active reconnect. Checking the channel only before reconnecting is not enough:
// LoggedOut may arrive while ReconnectWithBackoff is sleeping or dialing.
func (a *App) reconnectWhileWatchingLogout(ctx context.Context, maxDuration time.Duration, presenceMode SyncPresenceMode, loggedOut <-chan struct{}) (bool, error) {
	reconnectCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- a.reconnect(reconnectCtx, maxDuration, presenceMode)
	}()

	select {
	case <-loggedOut:
		cancel()
		<-done
		return true, nil
	case err := <-done:
		// If reconnect and logout complete together, the terminal signal still
		// wins. Otherwise it remains queued for the loop's next select.
		if loggedOutPending(loggedOut) {
			return true, nil
		}
		return false, err
	}
}

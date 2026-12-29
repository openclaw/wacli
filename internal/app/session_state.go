package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/openclaw/wacli/internal/fsutil"
	"go.mau.fi/whatsmeow/types/events"
)

const sessionRevokedFilename = "SESSION_REVOKED"

// MarkSessionRevoked records a terminal remote logout independently of
// whatsmeow's session-row cleanup. This prevents a stale device row from being
// reported as authenticated if shutdown races the dependency's asynchronous
// delete.
func MarkSessionRevoked(storeDir, reason string) error {
	if err := fsutil.EnsurePrivateDir(storeDir); err != nil {
		return fmt.Errorf("create store directory: %w", err)
	}
	contents := fmt.Sprintf("reason=%s\nrecorded_at=%s\n", reason, nowUTC().Format(time.RFC3339))
	if err := fsutil.WritePrivateFileAtomic(filepath.Join(storeDir, sessionRevokedFilename), []byte(contents)); err != nil {
		return fmt.Errorf("write session revoked marker: %w", err)
	}
	return nil
}

// SessionRevoked reports whether the last observed terminal session state was
// a remote logout.
func SessionRevoked(storeDir string) (bool, error) {
	_, err := os.Stat(filepath.Join(storeDir, sessionRevokedFilename))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	default:
		return false, fmt.Errorf("read session revoked marker: %w", err)
	}
}

// ClearSessionRevoked removes stale logout state after a confirmed login or
// explicit deletion of the revoked local session under the store lock.
func ClearSessionRevoked(storeDir string) error {
	err := os.Remove(filepath.Join(storeDir, sessionRevokedFilename))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear session revoked marker: %w", err)
	}
	return nil
}

// One observer owns marker writes for the client lifetime. Revocation remains
// terminal for that client, including delayed Connected callbacks.
type sessionObservation struct {
	mu             sync.Mutex
	storeDir       string
	revoked        bool
	confirmed      bool
	terminalErr    error
	persistenceErr error
	refusedUntil   time.Time
	refusals       int // logins refused in a row that sync tries again
	refusal        loginRefusal
	saidRefusal    loginRefusal
	offlineSince   time.Time     // zero from a good login until it is lost
	maxOffline     time.Duration // sync --follow's --max-reconnect, 0 for no limit
	giveUp         *time.Timer   // fires when maxOffline may have run out
	changed        chan struct{}
}

// loginRefusal is the login WhatsApp refused last, zero after a good one.
type loginRefusal struct {
	code   int
	reason string
	final  bool          // not tried again until a restart
	wait   time.Duration // how long sync waits, 0 if it grows
}

func newSessionObservation(storeDir string) *sessionObservation {
	return &sessionObservation{storeDir: storeDir, changed: make(chan struct{}, 1)}
}

func (s *sessionObservation) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *sessionObservation) prepareConnect(isConnected func() bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked {
		return s.terminalErr
	}
	if !isConnected() {
		s.loseLogin()
		s.terminalErr = nil
		s.persistenceErr = nil
	}
	return nil
}

// loseLogin starts the time that --max-reconnect limits, unless it is running.
func (s *sessionObservation) loseLogin() {
	s.confirmed = false
	if !s.offlineSince.IsZero() {
		return
	}
	s.offlineSince = nowUTC()
	if s.giveUp != nil {
		s.giveUp.Reset(s.maxOffline)
	}
}

func (s *sessionObservation) confirmLogin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.notify()
	if s.revoked || s.confirmed {
		return nil
	}
	s.terminalErr = nil
	s.refusedUntil, s.refusals = time.Time{}, 0
	s.refusal, s.saidRefusal = loginRefusal{}, loginRefusal{}
	s.offlineSince = time.Time{}
	s.persistenceErr = ClearSessionRevoked(s.storeDir)
	s.confirmed = s.persistenceErr == nil
	return s.persistenceErr
}

func (s *sessionObservation) observe(evt any) error {
	switch v := evt.(type) {
	case *events.Connected:
		return s.confirmLogin()
	case *events.LoggedOut:
		return s.rejectLogin(fmt.Errorf("WhatsApp session was revoked: %s", v.Reason), v.Reason.String())
	case *events.ConnectFailure:
		var revokedReason string
		if v.Reason.IsLoggedOut() {
			revokedReason = v.Reason.String()
		} else if v.Reason == events.ConnectFailureBadUserAgent {
			s.refuse(v.Reason, "", math.MaxInt64)
		} else {
			s.refuse(v.Reason, "", 0)
		}
		return s.rejectLogin(fmt.Errorf("WhatsApp login failed: %s", v.Reason), revokedReason)
	case *events.ClientOutdated:
		s.refuse(events.ConnectFailureClientOutdated, "", math.MaxInt64)
		return s.rejectLogin(fmt.Errorf("WhatsApp client is outdated; update wacli and try again"), "")
	case *events.TemporaryBan:
		wait := v.Expire
		if wait <= 0 || wait%time.Second != 0 { // No end, or whatsmeow overflowed: it multiplies whole seconds.
			wait = math.MaxInt64
		}
		s.refuse(events.ConnectFailureTempBanned, ", "+v.Code.String(), wait)
		return s.rejectLogin(fmt.Errorf("WhatsApp account is temporarily banned: %s", v), "")
	case *events.StreamReplaced:
		return s.rejectLogin(fmt.Errorf("WhatsApp stream was replaced by another client"), "")
	case *events.CATRefreshError:
		return s.rejectLogin(fmt.Errorf("failed to refresh WhatsApp authentication token: %w", v.Error), "")
	case *events.StreamError:
		return s.rejectLogin(fmt.Errorf("WhatsApp stream error before login: %s", v.Code), "")
	case *events.ManualLoginReconnect:
		return s.rejectLogin(fmt.Errorf("WhatsApp login requires a reconnect"), "")
	case *events.Disconnected:
		s.mu.Lock()
		s.loseLogin()
		s.mu.Unlock()
		s.notify()
		return nil
	default:
		return nil
	}
}

func (s *sessionObservation) rejectLogin(err error, revokedReason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.notify()
	s.confirmed = false
	if s.terminalErr == nil || revokedReason != "" {
		s.terminalErr = err
	}
	if revokedReason != "" {
		s.revoked = true
		s.persistenceErr = MarkSessionRevoked(s.storeDir, revokedReason)
	}
	return s.persistenceErr
}

// Sync looks once a minute. A wait ends half a minute early, to take the look
// nearest to its end.
const halfTick = 30 * time.Second

// refuse keeps sync from reconnecting on its own for wait or, if it is 0, for
// longer after each refusal in a row. terminalErr isn't enough: it keeps only
// the first error, and the next Connect clears it.
func (s *sessionObservation) refuse(code events.ConnectFailureReason, detail string, wait time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loseLogin()
	now := nowUTC()
	s.refusal = loginRefusal{code: int(code), reason: code.String() + detail, final: wait == math.MaxInt64, wait: wait}
	if wait > 0 {
		s.refusedUntil, s.refusals = now.Add(wait), 0
		return
	}
	if s.refusals > 0 && now.Before(s.refusedUntil) {
		return // A command tried in between. Sync still tries when it was going to.
	}
	wait = min(time.Minute<<min(s.refusals, 6), time.Hour)
	s.refusals++
	s.refusedUntil = now.Add(wait - halfTick)
}

// reportRefusedLogin says once why sync is offline and when it tries again. It
// says so again for another code, or for a longer ban than the one it said.
func (a *App) reportRefusedLogin() {
	s := a.sessionState
	if s == nil || !a.following.Load() {
		return
	}
	s.mu.Lock()
	refusal, said := s.refusal, s.saidRefusal
	longer := refusal.wait > said.wait
	said.wait = refusal.wait
	if refusal == (loginRefusal{}) || refusal == said && !longer {
		s.mu.Unlock()
		return
	}
	s.saidRefusal = refusal
	wait, growing := s.refusedUntil.Sub(nowUTC()), s.refusals > 0
	limited, left := s.maxOffline > 0, s.maxOffline-nowUTC().Sub(s.offlineSince)
	s.mu.Unlock()
	// The look that tries again comes up to a minute after the wait.
	retries := !limited || wait+2*halfTick <= left
	data := map[string]any{"reason": refusal.reason, "reason_code": refusal.code}
	next := " Not retrying until restarted."
	switch {
	case refusal.code == int(events.ConnectFailureClientOutdated):
		next = " Update wacli, then restart sync."
	case refusal.final:
	case growing:
		data["retry_in"] = max((wait + halfTick).Round(time.Minute), time.Minute).String()
		next = ""
		if retries {
			next = fmt.Sprintf(" Next attempt in about %s, then less often", data["retry_in"])
			if !limited {
				next += ", down to once an hour"
			}
			next += "."
		}
	default:
		data["retry_in"] = wait.Round(time.Second).String()
		next = fmt.Sprintf(" The ban ends in %s.", data["retry_in"])
		if retries {
			next = fmt.Sprintf(" Next attempt when the ban ends, in %s.", data["retry_in"])
		}
	}
	if limited {
		data["stops_in"] = max(left, 0).Round(time.Second).String()
		next += fmt.Sprintf(" Without a login, sync stops in %s.", data["stops_in"])
	}
	a.emitOrPrint("login_refused", data, "\nWhatsApp refused the login (%s).%s\n", refusal.reason, next)
}

// limitReconnect applies --max-reconnect to the time without a confirmed login.
// The channel can also receive after a good one, so reconnectLeft decides.
func (a *App) limitReconnect(limit time.Duration) <-chan time.Time {
	s := a.sessionState
	if s == nil || limit <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.confirmed && s.persistenceErr == nil {
		s.loseLogin() // The first login has no answer yet, or a refusal.
	}
	s.maxOffline, s.giveUp = limit, time.NewTimer(limit)
	if !s.offlineSince.IsZero() {
		s.giveUp.Reset(limit - nowUTC().Sub(s.offlineSince))
	}
	return s.giveUp.C
}

// reconnectLeft returns how long sync may still take to log in, 0 for no limit,
// or an error if that time is over.
func (a *App) reconnectLeft() (time.Duration, error) {
	s := a.sessionState
	if s == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offlineSince.IsZero() && !a.wa.IsConnected() {
		s.loseLogin() // It ended without an event.
	}
	if s.maxOffline <= 0 || s.offlineSince.IsZero() {
		return s.maxOffline, nil
	}
	if left := s.maxOffline - nowUTC().Sub(s.offlineSince); left > 0 {
		return left, nil
	}
	err := context.DeadlineExceeded
	if s.refusal.reason != "" {
		err = fmt.Errorf("WhatsApp refused the login (%s)", s.refusal.reason)
	}
	return 0, fmt.Errorf("could not reconnect after %s: %w", s.maxOffline, err)
}

// canReconnect reports whether sync may connect on its own: no other Connect is
// running, and WhatsApp isn't refusing this client.
func (a *App) canReconnect() bool {
	if len(a.connectGate) == 0 {
		return false
	}
	a.sessionState.mu.Lock()
	defer a.sessionState.mu.Unlock()
	return !nowUTC().Before(a.sessionState.refusedUntil)
}

func (s *sessionObservation) waitForLogin(ctx context.Context) error {
	for {
		s.mu.Lock()
		confirmed, err := s.confirmed, s.terminalErr
		if err == nil {
			err = s.persistenceErr
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if confirmed {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.changed:
		}
	}
}

func (a *App) observeSessionState(state *sessionObservation, evt any) {
	if err := state.observe(evt); err != nil {
		a.emitWarning("session_state_persistence_failed",
			fmt.Sprintf("warning: failed to persist session state: %v", err),
			map[string]any{"error": err.Error()})
	}
	a.reportRefusedLogin()
}

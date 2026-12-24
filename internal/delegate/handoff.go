package delegate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/openclaw/wacli/internal/lock"
)

type handoffKey struct{}

var ErrUnavailable = errors.New("send delegate unavailable")

// RequireLock marks a target that sync cannot bind yet. During the wait
// either the writer can exit or the missing row can arrive.
type RequireLock struct{ Cause error }

func (e *RequireLock) Error() string { return e.Cause.Error() }
func (e *RequireLock) Unwrap() error { return e.Cause }

// AcquireOrDelegate uses one connection for readiness and the request. The
// lock budget bounds dialing only. Once connected the original command
// context owns the operation, including queue time and the reply.
func AcquireOrDelegate(ctx context.Context, dir string, wait time.Duration, run func(context.Context, error) error) (*lock.Lock, error) {
	var result error
	var handled bool
	var direct *RequireLock
	lk, err := lock.AcquireUnless(ctx, dir, wait, func(waitCtx context.Context, locked error) bool {
		dialCtx, cancel := context.WithTimeout(waitCtx, 250*time.Millisecond)
		conn, err := Dial(dialCtx, dir)
		cancel()
		if err != nil {
			return false
		}
		defer conn.Close()
		if waitCtx.Err() != nil {
			return false
		}
		h := &handoff{Conn: conn}
		result = run(context.WithValue(ctx, handoffKey{}, h), locked)
		if !h.wrote && errors.As(result, &direct) {
			return false
		}
		// Only an unavailable endpoint before the first byte permits
		// another attempt. A lost reply must never turn into a local send.
		handled = h.wrote || !lock.IsLocked(result)
		return handled
	})
	if handled {
		return nil, result
	}
	if direct != nil && lock.IsLocked(err) {
		return nil, direct
	}
	if wait <= 0 && lock.IsLocked(err) {
		return nil, run(ctx, err)
	}
	return lk, err
}

type handoff struct {
	net.Conn
	wrote bool
}

func (h *handoff) Write(p []byte) (int, error) {
	n, err := h.Conn.Write(p)
	h.wrote = h.wrote || n > 0
	if err != nil && !h.wrote {
		return 0, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return n, err
}

// ReadyConn is the same-store connection opened during a positive lock wait.
func ReadyConn(ctx context.Context) net.Conn {
	if h, ok := ctx.Value(handoffKey{}).(*handoff); ok {
		return h
	}
	return nil
}

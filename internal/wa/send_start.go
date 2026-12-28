package wa

import (
	"context"
	"sync"

	"go.mau.fi/whatsmeow/store"
)

type callerKey struct{}

// WithCaller lets a delegated change finish after its caller disconnects, while
// the waits before and after the change still end with the caller.
func WithCaller(ctx, caller context.Context) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

// CallerContext returns the caller's context, or ctx itself without one.
func CallerContext(ctx context.Context) context.Context {
	if caller, ok := ctx.Value(callerKey{}).(context.Context); ok {
		return caller
	}
	return ctx
}

type sendStartKey struct{}

// untilSendStarts returns a context that also ends with the caller, until the
// returned start is called. If the caller left first, start fails and the
// message must not be sent.
func untilSendStarts(ctx context.Context) (context.Context, func() error, context.CancelFunc) {
	caller := CallerContext(ctx)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(caller, cancel)
	start := sync.OnceValue(func() error {
		if stop() {
			return nil
		}
		return caller.Err()
	})
	return context.WithValue(ctx, sendStartKey{}, start), start, cancel
}

// sendStartStore starts a send when whatsmeow saves its encryption sessions:
// after the last lookup and right before writing the message.
type sendStartStore struct{ store.SessionStore }

func guardSendStart(device *store.Device) {
	if _, ok := device.Sessions.(*sendStartStore); !ok && device.Sessions != nil {
		device.Sessions = &sendStartStore{device.Sessions}
	}
}

func (s *sendStartStore) PutManySessions(ctx context.Context, sessions map[string][]byte) error {
	if start, ok := ctx.Value(sendStartKey{}).(func() error); ok {
		if err := start(); err != nil {
			return err
		}
	}
	return s.SessionStore.PutManySessions(ctx, sessions)
}

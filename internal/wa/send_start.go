package wa

import (
	"context"
	"sync"

	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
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

// WithCallerCancel also ends ctx when its caller leaves. What a change waits
// for before it goes out uses it, and so keeps the limit of its own attempt.
func WithCallerCancel(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(CallerContext(ctx), cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

type sendStartKey struct{}

// untilSendStarts returns a context that also ends with the caller until
// startSend is called with it.
func untilSendStarts(ctx context.Context) (context.Context, context.CancelFunc) {
	caller := CallerContext(ctx)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(caller, cancel)
	start := sync.OnceValue(func() error {
		if stop() {
			return nil
		}
		return caller.Err()
	})
	return context.WithValue(ctx, sendStartKey{}, start), cancel
}

// startSend fails if the caller left first. The message must then not be sent.
func startSend(ctx context.Context) error {
	if start, ok := ctx.Value(sendStartKey{}).(func() error); ok {
		return start()
	}
	return nil
}

// sendStartStore starts a send when whatsmeow saves its encryption sessions:
// after the last lookup and right before writing the message.
type sendStartStore struct{ store.SessionStore }

// sendStartBuffer starts a channel message, which is not encrypted, when
// whatsmeow saves its copy for resends: once no other send holds it up, and
// with nothing left to look up.
type sendStartBuffer struct{ store.EventBuffer }

func guardSendStart(device *store.Device) {
	if _, ok := device.Sessions.(*sendStartStore); !ok && device.Sessions != nil {
		device.Sessions = &sendStartStore{device.Sessions}
	}
	if _, ok := device.EventBuffer.(*sendStartBuffer); !ok && device.EventBuffer != nil {
		device.EventBuffer = &sendStartBuffer{device.EventBuffer}
	}
}

func (s *sendStartStore) PutManySessions(ctx context.Context, sessions map[string][]byte) error {
	if err := startSend(ctx); err != nil {
		return err
	}
	return s.SessionStore.PutManySessions(ctx, sessions)
}

func (b *sendStartBuffer) AddOutgoingEvent(ctx context.Context, chat types.JID, id types.MessageID, format string, plaintext []byte) error {
	if chat.Server == types.NewsletterServer {
		if err := startSend(ctx); err != nil {
			return err
		}
	}
	return b.EventBuffer.AddOutgoingEvent(ctx, chat, id, format, plaintext)
}

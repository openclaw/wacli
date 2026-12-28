package wa

import (
	"context"
	"sync"
)

type sendCallerKey struct{}

// sendCaller decides which came first: the message going out or its caller
// leaving.
type sendCaller struct {
	mu     sync.Mutex
	sent   bool
	cancel context.CancelFunc
	left   chan struct{}
}

// WithSendCaller returns a context for one send and a function to call when
// its caller leaves. That cancels the context unless whatsmeow is already
// writing the message.
func WithSendCaller(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	s := &sendCaller{cancel: cancel, left: make(chan struct{})}
	return context.WithValue(ctx, sendCallerKey{}, s), sync.OnceFunc(s.leave)
}

// CallerLeft is closed when the caller of a send leaves, even if its message
// already went out. It is nil for any other context.
func CallerLeft(ctx context.Context) <-chan struct{} {
	if s, ok := ctx.Value(sendCallerKey{}).(*sendCaller); ok {
		return s.left
	}
	return nil
}

func (s *sendCaller) leave() {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Cancel under the lock: whatsmeow checks the context right after start.
	if !s.sent {
		s.cancel()
	}
	close(s.left)
}

func (s *sendCaller) start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = true
}

// startSend runs right before whatsmeow writes a message to its socket.
func (c *Client) startSend(id string) {
	if s, ok := c.sending.Load(id); ok {
		s.(*sendCaller).start()
	}
}

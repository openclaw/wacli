package wa

import (
	"context"
	"runtime"
	"strings"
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
// its caller leaves. That cancels the context unless the message is already
// going out.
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
	if !s.sent {
		s.cancel()
	}
	close(s.left)
}

// sendContext is the context of one message. whatsmeow checks it for the last
// time when it is the message's turn to be written to the socket. From that
// check on, the message goes out.
type sendContext struct {
	context.Context
	caller *sendCaller
}

func (c sendContext) Err() error { return c.check(writingMessage()) }

func (c sendContext) check(writing bool) error {
	// leave cancels under the same lock, so only one of the two comes first.
	c.caller.mu.Lock()
	defer c.caller.mu.Unlock()
	err := c.Context.Err()
	if err == nil && writing {
		c.caller.sent = true
	}
	return err
}

// writingMessage reports whether Err was called by the pinned SDK's socket
// writer, for a message. Lookups for that message use the same context and
// writer, and database/sql checks the context from its own goroutines, even
// while the message waits to be written. Only the call stack tells them apart.
func writingMessage() bool {
	pcs := make([]uintptr, 3)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	writer, _ := frames.Next()
	if !strings.HasSuffix(writer.Function, "whatsmeow/socket.(*NoiseSocket).SendFrame") {
		return false
	}
	frames.Next() // sendNodeAndGetData
	sender, _ := frames.Next()
	switch _, method, _ := strings.Cut(sender.Function, "whatsmeow.(*Client)."); method {
	case "sendDM", "sendGroup", "sendNewsletter":
		return true
	}
	return false
}

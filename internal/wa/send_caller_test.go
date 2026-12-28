package wa

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The caller leaves just as whatsmeow writes the message. What the socket sees
// then must hold: a canceled send stays unsent, and a started one keeps its
// context.
func TestCallerLeavesAsSendStarts(t *testing.T) {
	c := &Client{}
	for range 5000 {
		ctx, leave := WithSendCaller(t.Context())
		attempt, cancel := context.WithTimeout(ctx, time.Minute)
		c.sending.Store("id", ctx.Value(sendCallerKey{}))
		go leave()
		c.startSend("id")
		atWrite := attempt.Err()
		<-CallerLeft(ctx)
		leave()
		if err := attempt.Err(); !errors.Is(err, atWrite) {
			t.Fatalf("context at the write: %v, later: %v", atWrite, err)
		}
		cancel()
	}
}

// whatsmeow checks the context right after start, so start must wait for a
// cancellation that is under way.
func TestSendStartWaitsForCancellation(t *testing.T) {
	c := &Client{}
	ctx, leave := WithSendCaller(t.Context())
	caller := ctx.Value(sendCallerKey{}).(*sendCaller)
	canceling, cancel := make(chan struct{}), caller.cancel
	caller.cancel = func() {
		close(canceling)
		time.Sleep(50 * time.Millisecond)
		cancel()
	}
	c.sending.Store("id", caller)
	go leave()
	<-canceling
	c.startSend("id")
	if ctx.Err() == nil {
		t.Fatal("the message would go out after its caller left")
	}
}

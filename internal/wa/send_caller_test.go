package wa

import (
	"context"
	"errors"
	"testing"
	"time"
)

func callerSend(ctx context.Context) sendContext {
	return sendContext{ctx, ctx.Value(sendCallerKey{}).(*sendCaller)}
}

// Only the check before the write lets a message outlive its caller, and any
// context made from it behaves the same.
func TestCallerLeavesAroundLastCheck(t *testing.T) {
	for _, writing := range []bool{false, true} {
		ctx, leave := WithSendCaller(t.Context())
		send := callerSend(ctx)
		child, cancel := context.WithCancel(send)
		defer cancel()
		if err := send.check(writing); err != nil {
			t.Fatal(err)
		}
		leave()
		for _, ctx := range []context.Context{send, child} {
			if canceled := ctx.Err() != nil; canceled == writing {
				t.Fatalf("writing=%v: canceled=%v after the caller left", writing, canceled)
			}
		}
	}
}

// The caller leaves just as whatsmeow checks the context. What that check sees
// must hold: a canceled send stays unsent, and a sent one keeps its context.
func TestCallerLeavesDuringLastCheck(t *testing.T) {
	for range 5000 {
		ctx, leave := WithSendCaller(t.Context())
		attempt, cancel := context.WithTimeout(ctx, time.Minute)
		send := callerSend(attempt)
		go leave()
		atWrite := send.check(true)
		<-CallerLeft(ctx)
		leave()
		if err := send.Err(); !errors.Is(err, atWrite) {
			t.Fatalf("context at the write: %v, later: %v", atWrite, err)
		}
		cancel()
	}
}

// The last check must wait for a cancellation that is under way.
func TestLastCheckWaitsForCancellation(t *testing.T) {
	ctx, leave := WithSendCaller(t.Context())
	send := callerSend(ctx)
	canceling, cancel := make(chan struct{}), send.caller.cancel
	send.caller.cancel = func() {
		close(canceling)
		time.Sleep(50 * time.Millisecond)
		cancel()
	}
	go leave()
	<-canceling
	if send.check(true) == nil {
		t.Fatal("the message would go out after its caller left")
	}
}

package app

import (
	"context"
	"testing"
)

func TestConnectDoesNotShowAsOnline(t *testing.T) {
	a := newTestApp(t)
	f := newFakeWA()
	a.wa = f
	if err := a.Connect(context.Background(), false, nil); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if f.connectCalls != 1 || len(f.presenceCalls) != 0 {
		t.Fatalf("connects = %d, presence sent = %v; want 1 and none", f.connectCalls, f.presenceCalls)
	}
}

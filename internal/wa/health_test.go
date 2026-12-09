package wa

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTransportProbeGenerationAndReply(t *testing.T) {
	for _, name := range []string{"healthy", "disconnected", "replaced", "logged-out", "iq-error", "canceled", "socket-replaced"} {
		t.Run(name, func(t *testing.T) {
			gen := uint64(1)
			connected, authed := true, true
			channel := make(chan struct{})
			calls := 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if name == "disconnected" {
				connected = false
			}
			g, err := probeTransportConnection(ctx, 1, func() uint64 { return gen }, func() bool { return connected }, func() bool { return authed }, func() any { return channel }, func() error {
				calls++
				switch name {
				case "replaced":
					gen++
				case "logged-out":
					authed = false
				case "iq-error":
					return errors.New("IQ rejected")
				case "canceled":
					cancel()
				case "socket-replaced":
					channel = make(chan struct{})
				}
				return nil
			})
			if name == "healthy" {
				if err != nil || g != 1 || calls != 1 {
					t.Fatalf("%d %v calls=%d", g, err, calls)
				}
			} else if err == nil {
				t.Fatal("accepted invalid connection")
			}
			if name == "disconnected" && calls != 0 {
				t.Fatal("probed disconnected client")
			}
		})
	}
}

func TestTransportProbeBoundsClientLock(t *testing.T) {
	c := &Client{}
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.ProbeTransport(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("unbounded lock: %v %v", err, time.Since(start))
	}
}

func TestTransportProbeBoundsOutstandingSDKWork(t *testing.T) {
	c := &Client{}
	c.healthProbeInFlight.Store(true)
	if _, err := c.ProbeTransport(context.Background()); err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatalf("overlapping probe accepted: %v", err)
	}
	c.healthProbeInFlight.Store(false)
	if _, err := c.ProbeTransport(context.Background()); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	if c.healthProbeInFlight.Load() {
		t.Fatal("failed synchronous probe retained guard")
	}
}

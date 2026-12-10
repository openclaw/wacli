package wa

import (
	"context"
	"fmt"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"time"
)

// ProbeTransport proves only one authenticated round trip on this connection.
func (c *Client) ProbeTransport(ctx context.Context) (uint64, error) {
	if !c.healthProbeInFlight.CompareAndSwap(false, true) {
		return 0, fmt.Errorf("transport health probe already in progress")
	}
	async := false
	defer func() {
		if !async {
			c.healthProbeInFlight.Store(false)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Disconnect can hold the client mutex while the SDK drains its queue.
	for !c.mu.TryLock() {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	cli := c.client
	generation := c.healthGeneration.Load()
	c.mu.Unlock()
	if cli == nil {
		return 0, ErrNotConnected
	}
	type result struct {
		generation uint64
		err        error
	}
	done := make(chan result, 1)
	async = true
	go func() {
		defer c.healthProbeInFlight.Store(false)
		g, err := probeTransportConnection(ctx, generation, c.healthGeneration.Load,
			cli.IsConnected, cli.IsLoggedIn,
			func() any { return cli.DangerousInternals().GetSocketWaitChan() },
			func() error {
				_, err := cli.DangerousInternals().SendIQ(ctx, whatsmeow.DangerousInfoQuery{Namespace: "w:p", Type: "get", To: types.ServerJID, Timeout: 5 * time.Second, NoRetry: true})
				return err
			})
		done <- result{g, err}
	}()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case result := <-done:
		return result.generation, result.err
	}
}

func probeTransportConnection(ctx context.Context, generation uint64, current func() uint64, connected, authenticated func() bool, socket func() any, roundTrip func() error) (uint64, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if generation == 0 || !connected() || !authenticated() {
		return 0, ErrNotConnected
	}
	initial := socket()
	if err := roundTrip(); err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if !connected() || !authenticated() || initial != socket() || generation != current() {
		return 0, fmt.Errorf("connection changed during health probe")
	}
	return generation, nil
}

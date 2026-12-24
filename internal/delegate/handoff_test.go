package delegate

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/lock"
)

// Runs on both the Windows named-pipe job and Unix. Count actual accepted
// connections as well as decoded requests to detect a throwaway probe.
func TestHandoffSingleConnection(t *testing.T) {
	for _, mode := range []string{"ready", "starting", "lost reply", "old sync"} {
		t.Run(mode, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "wa-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			owner, err := lock.Acquire(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Release()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var connections, requests atomic.Int32
			ready := make(chan net.Listener, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				if mode == "starting" {
					time.Sleep(150 * time.Millisecond)
				}
				ln, err := Listen(dir)
				ready <- ln
				if err != nil {
					t.Error(err)
					return
				}
				for {
					peer, err := ln.Accept()
					if err != nil {
						return
					}
					connections.Add(1)
					_ = peer.SetDeadline(time.Now().Add(4 * time.Second))
					var b [1]byte
					if _, err := io.ReadFull(peer, b[:]); err == nil && b[0] == 'Q' {
						requests.Add(1)
						switch mode {
						case "old sync":
							_, _ = peer.Write([]byte("N"))
						case "lost reply":
						default:
							_, _ = peer.Write([]byte("Y"))
						}
					}
					_ = peer.Close()
				}
			}()
			var ln net.Listener
			if mode != "starting" {
				ln = <-ready
				if ln == nil {
					t.Fatal("listener unavailable")
				}
			}
			refusal := errors.New("unsupported")
			lk, err := AcquireOrDelegate(ctx, dir, 3*time.Second, func(ctx context.Context, locked error) error {
				conn := ReadyConn(ctx)
				if conn == nil || !lock.IsLocked(locked) {
					return errors.New("missing handoff")
				}
				_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
				if _, err := conn.Write([]byte("Q")); err != nil {
					return err
				}
				var reply [1]byte
				if _, err := io.ReadFull(conn, reply[:]); err != nil {
					// Even a lock error after writing must be terminal.
					return locked
				}
				if reply[0] != 'Y' {
					return refusal
				}
				return nil
			})
			if ln == nil {
				ln = <-ready
			}
			if ln != nil {
				_ = ln.Close()
			}
			<-done
			if lk != nil || connections.Load() != 1 || requests.Load() != 1 {
				t.Fatalf("lock=%v connections=%d requests=%d err=%v", lk, connections.Load(), requests.Load(), err)
			}
			switch mode {
			case "old sync":
				if !errors.Is(err, refusal) {
					t.Fatalf("lost refusal: %v", err)
				}
			case "lost reply":
				if !lock.IsLocked(err) {
					t.Fatalf("lost reply: %v", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestHandoffShortWaitWithoutListener(t *testing.T) {
	dir := t.TempDir()
	lk, err := lock.Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	start := time.Now()
	calls := 0
	got, err := AcquireOrDelegate(t.Context(), dir, 50*time.Millisecond, func(context.Context, error) error {
		calls++
		return nil
	})
	if got != nil || calls != 0 || !lock.IsLocked(err) || time.Since(start) < 50*time.Millisecond {
		t.Fatalf("lock=%v calls=%d err=%v", got, calls, err)
	}
}

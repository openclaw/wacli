package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openclaw/wacli/internal/delegate"
)

func writeSocketRequest(t *testing.T, dir, kind string, timeout time.Duration, halfClose bool) net.Conn {
	t.Helper()
	conn, err := delegate.Dial(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := fmt.Fprintf(conn, `{"version":1,"kind":%q,"timeout_ms":%d}`+"\n", kind, timeout.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	if halfClose {
		if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// startBusySync serves requests while a "blocker" send occupies the queue until
// release is closed. It counts every other request that starts.
func startBusySync(t *testing.T) (dir string, release chan struct{}, started *atomic.Int32) {
	t.Helper()
	dir = shortPresenceDelegateStoreDir(t)
	release, started = make(chan struct{}), &atomic.Int32{}
	busy := make(chan struct{})
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, req sendDelegateRequest) (sendDelegateResponse, error) {
		if req.Kind == "blocker" {
			close(busy)
			<-release
			return sendDelegateResponse{OK: true}, nil
		}
		started.Add(1)
		return sendDelegateResponse{OK: true}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	writeSocketRequest(t, dir, "blocker", 30*time.Second, false)
	<-busy
	return dir, release, started
}

func readSocketReply(conn net.Conn) (sendDelegateResponse, error) {
	var resp sendDelegateResponse
	raw, err := io.ReadAll(conn)
	if err == nil {
		err = json.Unmarshal(raw, &resp)
	}
	return resp, err
}

func TestHalfClosedCallerGetsReply(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	for _, kind := range []string{profilePictureInfoKind, groupInfoKind, chatStateKind, deleteForMeKind, deleteKind, mediaDownloadKind, "text"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			dir := shortPresenceDelegateStoreDir(t)
			var started atomic.Int32
			stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
				started.Add(1)
				select {
				case <-time.After(300 * time.Millisecond):
					return sendDelegateResponse{OK: true}, nil
				case <-ctx.Done():
					return sendDelegateResponse{}, ctx.Err()
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			resp, err := readSocketReply(writeSocketRequest(t, dir, kind, 15*time.Second, true))
			if err != nil || !resp.OK || started.Load() != 1 {
				t.Fatalf("err=%v reply=%+v started=%d", err, resp, started.Load())
			}
		})
	}
}

func TestHalfClosedCallerKeepsItsPlaceInQueue(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir, release, started := startBusySync(t)
	conn := writeSocketRequest(t, dir, "text", 15*time.Second, true)
	time.Sleep(200 * time.Millisecond)
	close(release)
	resp, err := readSocketReply(conn)
	if err != nil || !resp.OK || started.Load() != 1 {
		t.Fatalf("err=%v reply=%+v started=%d", err, resp, started.Load())
	}
}

func TestDisconnectedCallerNeverStartsQueuedSend(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	for _, halfFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("half-closed first=%v", halfFirst), func(t *testing.T) {
			dir, release, started := startBusySync(t)
			conn := writeSocketRequest(t, dir, "text", 15*time.Second, halfFirst)
			time.Sleep(200 * time.Millisecond)
			_ = conn.Close()
			time.Sleep(200 * time.Millisecond)
			close(release)
			// This send joins the queue last, so its reply means the queue is empty.
			resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 15*time.Second, false))
			if err != nil || !resp.OK || started.Load() != 1 {
				t.Fatalf("err=%v reply=%+v started=%d, want only the connected caller's send", err, resp, started.Load())
			}
		})
	}
}

func TestHalfClosedCallerStillExpiresInQueue(t *testing.T) {
	skipPresenceDelegateSocketTestOnUnsupportedOS(t)
	dir, release, started := startBusySync(t)
	resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 400*time.Millisecond, true))
	if err != nil || resp.OK || !strings.Contains(resp.Error, "timed out in the send queue before dispatch; it was not sent") {
		t.Fatalf("err=%v reply=%+v, want the queue refusal", err, resp)
	}
	close(release)
	if resp, err := readSocketReply(writeSocketRequest(t, dir, "text", 15*time.Second, true)); err != nil || !resp.OK || started.Load() != 1 {
		t.Fatalf("err=%v reply=%+v started=%d, want only the later send", err, resp, started.Load())
	}
}

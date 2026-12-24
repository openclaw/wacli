//go:build darwin || linux || dragonfly || freebsd || netbsd || openbsd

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
			select {
			case <-release:
			case <-ctx.Done():
				return sendDelegateResponse{}, ctx.Err()
			}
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
	select {
	case <-busy:
	case <-time.After(5 * time.Second):
		t.Fatal("blocking send did not take the slot")
	}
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
	for _, kind := range []string{profilePictureInfoKind, groupInfoKind, chatStateKind, deleteForMeKind, deleteChatKind, deleteKind, mediaDownloadKind, "text"} {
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

func TestDisconnectedCallerAtDispatch(t *testing.T) {
	for _, kind := range []string{"text", deleteKind, mediaDownloadKind, deleteForMeKind, deleteChatKind} {
		t.Run(kind, func(t *testing.T) {
			dir := shortPresenceDelegateStoreDir(t)
			ln, err := delegate.Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			client := writeSocketRequest(t, dir, kind, 5*time.Second, true)
			server, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			slot := make(chan struct{}, 1)
			slot <- struct{}{}
			pacer := newSendPacer(sendSpacing{min: time.Second, max: time.Second})
			if kind == "text" || kind == deleteKind {
				pacer.record()
				// Close as the last pacing wait ends, without giving a
				// background watcher an extra scheduling turn.
				pacer.sleep = func(context.Context, time.Duration) { _ = client.Close() }
			} else {
				_ = client.Close()
			}
			var calls int
			handleSendDelegateConn(t.Context(), server, func(context.Context, sendDelegateRequest) (sendDelegateResponse, error) {
				calls++
				return sendDelegateResponse{OK: true}, nil
			}, slot, pacer, slot)
			if calls != 0 {
				t.Fatalf("dispatched %d operations after disconnect", calls)
			}
		})
	}
}

// The app-state coordinator can hold a chat delete back for minutes. It must
// not go ahead once nobody is left to read what became of it.
func TestDisconnectedCallerCancelsWaitingChatDelete(t *testing.T) {
	dir := shortPresenceDelegateStoreDir(t)
	waiting, stopped := make(chan struct{}), make(chan struct{})
	stop, err := startSendDelegateServerForStore(t.Context(), dir, sendSpacing{}, func(ctx context.Context, _ sendDelegateRequest) (sendDelegateResponse, error) {
		close(waiting)
		<-ctx.Done()
		close(stopped)
		return sendDelegateResponse{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	conn := writeSocketRequest(t, dir, deleteChatKind, 30*time.Second, true)
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("the delete did not start")
	}
	select {
	case <-stopped:
		t.Fatal("closing only the write side cancelled the delete")
	case <-time.After(200 * time.Millisecond):
	}
	_ = conn.Close()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting delete survived its caller")
	}
}

func TestHalfClosedCallerStillExpiresInQueue(t *testing.T) {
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

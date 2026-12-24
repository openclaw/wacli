//go:build darwin || linux || dragonfly || freebsd || netbsd || openbsd

package delegate

import (
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

func TestWaitPeerClosedTellsHalfCloseFromDisconnect(t *testing.T) {
	for _, unread := range []bool{false, true} {
		dir, err := os.MkdirTemp("", "wacli-ipc-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		ln, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		client, err := Dial(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		server, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		if _, err := io.WriteString(client, "request\n"); err != nil {
			t.Fatal(err)
		}
		if err := client.(*net.UnixConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if !unread {
			if _, err := io.Copy(io.Discard, server); err != nil {
				t.Fatal(err)
			}
		}
		if PeerClosed(server) {
			t.Fatalf("unread=%v: half-closed client counted as disconnected", unread)
		}
		done := make(chan struct{})
		go func() {
			WaitPeerClosed(server)
			close(done)
		}()
		select {
		case <-done:
			t.Fatal("stopped waiting while the caller could still receive")
		case <-time.After(100 * time.Millisecond):
		}
		if _, err := io.WriteString(server, "reply"); err != nil {
			t.Fatal(err)
		}
		if err := client.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, len("reply"))
		if _, err := io.ReadFull(client, buf); err != nil || string(buf) != "reply" {
			t.Fatalf("reply=%q err=%v", buf, err)
		}
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("unread=%v: disconnected client was not noticed", unread)
		}
		if !PeerClosed(server) {
			t.Fatal("full disconnect was missed")
		}
	}
}

// Run checks concurrently with both kinds of close. All waiters must exit
// even if a handler finishes before the half-closed reader disconnects.
func TestWaitPeerClosedConcurrentCleanup(t *testing.T) {
	dir, err := os.MkdirTemp("", "wa-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const clients = 32
	var callers, servers []net.Conn
	var waiting, finished sync.WaitGroup
	for range clients {
		client, err := Dial(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		server, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		if err := client.(*net.UnixConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, server); err != nil {
			t.Fatal(err)
		}
		callers = append(callers, client)
		servers = append(servers, server)
		waiting.Add(1)
		finished.Go(func() {
			waiting.Done()
			WaitPeerClosed(server)
		})
	}
	waiting.Wait()
	for i, server := range servers {
		if PeerClosed(server) {
			t.Fatal("early disconnect")
		}
		finished.Go(func() {
			for range 10 {
				PeerClosed(server)
			}
		})
		if i%2 == 0 {
			_ = server.Close()
		} else {
			_ = callers[i].Close()
		}
	}
	done := make(chan struct{})
	go func() { finished.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect watchers did not exit")
	}
}

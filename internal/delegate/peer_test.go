//go:build linux || darwin

package delegate

import (
	"context"
	"io"
	"net"
	"os"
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
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		WaitPeerClosed(ctx, server)
		if ctx.Err() == nil {
			t.Fatalf("unread=%v: half-closed client counted as disconnected", unread)
		}
		cancel()
		_ = client.Close()
		ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
		WaitPeerClosed(ctx, server)
		if ctx.Err() != nil {
			t.Fatalf("unread=%v: disconnected client was not noticed", unread)
		}
		cancel()
	}
}

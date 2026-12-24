package delegate

import (
	"context"
	"net"
	"syscall"
	"time"
)

const peerCheckInterval = 50 * time.Millisecond

// WaitPeerClosed returns when the client can no longer receive a reply, or when
// ctx ends. Call it after conn reports end of input: a Unix socket client may
// close only its writing side and still wait for the answer.
func WaitPeerClosed(ctx context.Context, conn net.Conn) {
	ticker := time.NewTicker(peerCheckInterval)
	defer ticker.Stop()
	for !peerClosed(conn) {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// peerClosed asks the kernel and sends the client nothing. Transports that have
// no half-close count as closed.
func peerClosed(conn net.Conn) bool {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return true
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return true
	}
	closed := true
	if err := raw.Control(func(fd uintptr) { closed = peerClosedFD(int(fd)) }); err != nil {
		return true
	}
	return closed
}

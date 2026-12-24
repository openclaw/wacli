//go:build darwin || linux || dragonfly || freebsd || netbsd || openbsd

package delegate

import (
	"net"

	"golang.org/x/sys/unix"
)

// A zero-byte send on a Unix stream tests the reply direction without
// putting data on the wire. In particular, macOS reports POLLHUP even for
// CloseWrite. Only use the descriptor inside a RawConn callback.
func peerClosedFD(fd uintptr) bool {
	for {
		err := unix.Sendto(int(fd), nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL, nil)
		if err != unix.EINTR {
			return err != nil && err != unix.EAGAIN && err != unix.EWOULDBLOCK
		}
	}
}

// WaitPeerClosed runs after EOF. Go's edge-triggered kqueue/epoll poller
// wakes the read side again on full disconnect. The reply can be written
// concurrently. The handler's Close or read deadline releases this wait.
func WaitPeerClosed(conn net.Conn) {
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	if raw, err := socket.SyscallConn(); err == nil {
		_ = raw.Read(peerClosedFD)
	}
}

// PeerClosed also checks synchronously at dispatch, since the waiting
// goroutine may not have run yet when a slot becomes available.
func PeerClosed(conn net.Conn) bool {
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return true
	}
	closed := true
	if err := raw.Control(func(fd uintptr) { closed = peerClosedFD(fd) }); err != nil {
		return true
	}
	return closed
}

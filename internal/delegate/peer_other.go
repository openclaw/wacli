//go:build !darwin && !linux && !dragonfly && !freebsd && !netbsd && !openbsd

package delegate

import "net"

// Windows named pipes have no half-close. Keep the existing EOF behavior
// on transports without a Unix stream disconnect notification.
func WaitPeerClosed(net.Conn)  {}
func PeerClosed(net.Conn) bool { return false }

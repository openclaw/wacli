package delegate

import "golang.org/x/sys/unix"

// Linux reports a hangup only once both directions are closed.
func peerClosedFD(fd int) bool {
	fds := []unix.PollFd{{Fd: int32(fd)}}
	n, err := unix.Poll(fds, 0)
	return err == nil && n > 0 && fds[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0
}

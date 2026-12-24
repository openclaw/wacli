package delegate

import "golang.org/x/sys/unix"

// On macOS, poll reports a hangup for a half-close too. Only the write filter
// tells whether the client can still receive.
func peerClosedFD(fd int) bool {
	kq, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(kq)
	var change, event [1]unix.Kevent_t
	unix.SetKevent(&change[0], fd, unix.EVFILT_WRITE, unix.EV_ADD|unix.EV_ONESHOT)
	n, err := unix.Kevent(kq, change[:], event[:], &unix.Timespec{})
	return err == nil && n > 0 && event[0].Flags&unix.EV_EOF != 0
}

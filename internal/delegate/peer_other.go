//go:build !linux && !darwin

package delegate

// Windows named pipes have no half-close. Elsewhere, end of input keeps
// counting as a disconnect.
func peerClosedFD(int) bool { return true }

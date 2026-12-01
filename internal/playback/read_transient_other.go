//go:build !windows

package playback

// isTransientReadErr reports whether err is a read failure that clears by itself.
// Nothing qualifies off Windows: a permission fault there is real and fails at once.
func isTransientReadErr(error) bool { return false }

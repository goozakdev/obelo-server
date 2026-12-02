//go:build !windows && !darwin

package main

// useBundledTools is a no-op off Windows and macOS: only those release archives bundle ffmpeg.
func useBundledTools() {}

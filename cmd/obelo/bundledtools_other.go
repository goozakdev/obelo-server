//go:build !windows

package main

// useBundledTools is a no-op off Windows: only the Windows release zip bundles ffmpeg.
func useBundledTools() {}

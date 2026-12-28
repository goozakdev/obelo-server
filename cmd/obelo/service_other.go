//go:build !windows

package main

import "context"

func isWindowsService() bool { return false }

func runWindowsService() error { return nil }

func startShutdownEventWatcher(_ context.Context, _ context.CancelFunc) func() {
	return func() {}
}

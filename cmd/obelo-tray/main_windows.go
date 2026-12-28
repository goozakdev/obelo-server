//go:build windows

package main

import (
	"io"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func main() {
	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	}
	if abs, absErr := filepath.Abs(exePath); absErr == nil {
		exePath = abs
	}
	paths := resolveDefaultTrayPaths(exePath)

	// Enforce a single tray instance per user session. Re-launching the app
	// while it is already running simply opens Obelo in the default browser.
	mutexHandle, alreadyRunning, err := acquireSingletonMutex(traySingletonMutexName)
	if alreadyRunning {
		_ = openShellTarget(resolveBrowserURL(paths))
		return
	}
	if err == nil && mutexHandle != 0 {
		defer func() { _ = windows.CloseHandle(mutexHandle) }()
	}

	if dirErr := ensureTrayDirs(paths); dirErr != nil {
		// Best effort: proceed to open log if possible or fall back to stderr.
		log.Printf("obelo-tray: warning: %v", dirErr)
	}
	if _, envErr := ensureStarterEnvFile(paths.envFile, paths.dataDir); envErr != nil {
		log.Printf("obelo-tray: warning: %v", envErr)
	}

	var logOut io.Writer
	if w, logErr := newRotatingLogWriter(paths.logFile, defaultTrayLogMaxBytes); logErr == nil {
		logOut = w
		log.SetOutput(w)
		defer func() { _ = w.Close() }()
	}

	if err != nil {
		log.Printf("obelo-tray: warning: failed to acquire single-instance mutex %q: %v", traySingletonMutexName, err)
	}

	log.Printf("obelo-tray: starting (exe=%s, base=%s)", exePath, paths.baseDir)
	if runErr := runTrayApp(paths, exePath, logOut); runErr != nil {
		log.Fatalf("obelo-tray: fatal: %v", runErr)
	}
}

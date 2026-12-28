//go:build windows

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

func isWindowsService() bool {
	inService, err := svc.IsWindowsService()
	if err != nil {
		log.Printf("obelo: unable to determine Windows service context (%v); running interactively", err)
		return false
	}
	return inService
}

func runWindowsService() error {
	paths := resolveWindowsServicePaths(os.Getenv("ProgramData"), filepath.Join)

	prevLogOut := log.Writer()
	logWriter, err := newRotatingLogWriter(paths.logFile, defaultServiceLogMaxBytes)
	if err != nil {
		reportWindowsEventError(fmt.Sprintf("obelo: failed to open service log %s: %v", paths.logFile, err))
	} else {
		log.SetOutput(logWriter)
		defer func() {
			log.SetOutput(prevLogOut)
			_ = logWriter.Close()
		}()
	}

	if err := applyWindowsServiceEnvDefaults(paths); err != nil {
		msg := fmt.Sprintf("obelo: failed to configure Windows service defaults: %v", err)
		log.Print(msg)
		reportWindowsEventError(msg)
		return err
	}

	handler := &windowsServiceHandler{
		runner: &serviceRunner{
			run:         run,
			stopTimeout: defaultServiceStopTimeout,
			logf:        log.Printf,
			reportError: reportWindowsEventError,
		},
	}

	if err := svc.Run(windowsServiceName, handler); err != nil {
		msg := fmt.Sprintf("obelo: Windows service run failed: %v", err)
		log.Print(msg)
		reportWindowsEventError(msg)
		return err
	}
	return nil
}

type windowsServiceHandler struct {
	runner *serviceRunner
}

func (h *windowsServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	execDone := make(chan struct{})
	defer close(execDone)

	reqs := make(chan serviceCommand)
	go func() {
		defer close(reqs)
		for {
			select {
			case <-execDone:
				return
			case c, ok := <-r:
				if !ok {
					return
				}
				select {
				case reqs <- mapSvcCmd(c.Cmd):
				case <-execDone:
					return
				}
			}
		}
	}()

	return h.runner.execute(reqs, func(st serviceStatus) {
		s <- toSvcStatus(st)
	})
}

func mapSvcCmd(cmd svc.Cmd) serviceCommand {
	switch cmd {
	case svc.Interrogate:
		return serviceCmdInterrogate
	case svc.Stop:
		return serviceCmdStop
	case svc.Shutdown:
		return serviceCmdShutdown
	default:
		return serviceCmdOther
	}
}

func toSvcStatus(st serviceStatus) svc.Status {
	var out svc.Status
	switch st.state {
	case serviceStateStartPending:
		out.State = svc.StartPending
	case serviceStateRunning:
		out.State = svc.Running
	case serviceStateStopPending:
		out.State = svc.StopPending
	}
	if st.acceptStopShutdown {
		out.Accepts = svc.AcceptStop | svc.AcceptShutdown
	}
	return out
}

// reportWindowsEventError writes msg to the Windows Application Event Log under
// source "obelo" on a best-effort basis, falling back silently if the event
// source is not registered or cannot be opened.
func reportWindowsEventError(msg string) {
	elog, err := eventlog.Open(windowsServiceName)
	if err != nil {
		return
	}
	defer func() { _ = elog.Close() }()
	_ = elog.Error(1, msg)
}

// startShutdownEventWatcher honors the optional OBELO_SHUTDOWN_EVENT env var in
// non-service Windows mode. A parent supervisor (such as obelo-tray.exe)
// creates a named Win32 Event object via CreateEventW and passes its name in
// OBELO_SHUTDOWN_EVENT; signaling that event cancels ctx so obelo.exe shuts
// down gracefully through shutdownAll.
//
// The returned stop function wakes the waiter via an anonymous manual-reset
// cancel event, waits for the goroutine to exit, and closes both Windows
// handles so neither goroutines nor kernel handles leak.
func startShutdownEventWatcher(ctx context.Context, cancel context.CancelFunc) func() {
	name := strings.TrimSpace(os.Getenv(shutdownEventEnvVar))
	if name == "" {
		return func() {}
	}

	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		log.Printf("obelo: invalid %s value %q: %v", shutdownEventEnvVar, name, err)
		return func() {}
	}

	shutdownEvent, err := windows.OpenEvent(windows.SYNCHRONIZE, false, namePtr)
	if err != nil {
		log.Printf("obelo: failed to open %s %q: %v", shutdownEventEnvVar, name, err)
		return func() {}
	}

	cancelEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		log.Printf("obelo: failed to create internal cancel event for %s: %v", shutdownEventEnvVar, err)
		_ = windows.CloseHandle(shutdownEvent)
		return func() {}
	}

	var (
		mu        sync.Mutex
		closed    bool
		closeOnce sync.Once
	)
	signalCancel := func() {
		mu.Lock()
		if !closed {
			_ = windows.SetEvent(cancelEvent)
		}
		mu.Unlock()
	}
	stopAfter := context.AfterFunc(ctx, signalCancel)

	done := make(chan struct{})
	go func() {
		defer close(done)
		handles := []windows.Handle{shutdownEvent, cancelEvent}
		event, waitErr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
		switch {
		case waitErr != nil:
			log.Printf("obelo: shutdown event wait failed: %v", waitErr)
		case event == windows.WAIT_OBJECT_0:
			log.Printf("obelo: shutdown event %q signaled", name)
			cancel()
		case event == windows.WAIT_OBJECT_0+1:
			// Context cancelled or watcher stopped; exit cleanly.
		}
	}()

	return func() {
		closeOnce.Do(func() {
			stopAfter()
			signalCancel()
			<-done
			mu.Lock()
			closed = true
			_ = windows.CloseHandle(cancelEvent)
			_ = windows.CloseHandle(shutdownEvent)
			mu.Unlock()
		})
	}
}

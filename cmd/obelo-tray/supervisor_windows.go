//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	// defaultGracefulStopTimeout matches obelo's HTTP drain window before
	// falling back to forceful termination.
	defaultGracefulStopTimeout = 10 * time.Second
	forcedKillWaitTimeout      = 3 * time.Second
)

type runningServer struct {
	cmd      *exec.Cmd
	done     chan error
	stopping atomic.Bool

	eventMu       sync.Mutex
	shutdownEvent windows.Handle
}

func (r *runningServer) signalShutdown() error {
	r.eventMu.Lock()
	defer r.eventMu.Unlock()
	if r.shutdownEvent == 0 {
		return nil
	}
	return windows.SetEvent(r.shutdownEvent)
}

func (r *runningServer) closeEvent() {
	r.eventMu.Lock()
	defer r.eventMu.Unlock()
	if r.shutdownEvent != 0 {
		_ = windows.CloseHandle(r.shutdownEvent)
		r.shutdownEvent = 0
	}
}

// serverSupervisor owns the child obelo.exe process, its Windows Job Object,
// and graceful OBELO_SHUTDOWN_EVENT stop/restart transitions.
type serverSupervisor struct {
	paths          trayPaths
	logWriter      io.Writer
	stopTimeout    time.Duration
	onStatusChange func(trayStatus)

	// opMu serializes Start / Stop / Restart operations so overlapping user
	// actions never race or launch duplicate child processes.
	opMu sync.Mutex

	mu      sync.Mutex
	job     windows.Handle
	seq     uint64
	running *runningServer
	status  trayStatus
}

func newServerSupervisor(paths trayPaths, logWriter io.Writer, onStatusChange func(trayStatus)) *serverSupervisor {
	job, err := createKillOnCloseJob()
	if err != nil {
		log.Printf("obelo-tray: warning: failed to create Windows Job Object (%v); continuing without job containment", err)
	}
	return &serverSupervisor{
		paths:          paths,
		logWriter:      logWriter,
		stopTimeout:    defaultGracefulStopTimeout,
		onStatusChange: onStatusChange,
		job:            job,
		status: trayStatus{
			state:      stateStopped,
			browserURL: resolveBrowserURL(paths),
		},
	}
}

func (s *serverSupervisor) Status() trayStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *serverSupervisor) setStatus(st trayStatus) {
	s.mu.Lock()
	s.status = st
	cb := s.onStatusChange
	s.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

// Start launches the sibling obelo.exe hidden if it is not already running.
func (s *serverSupervisor) Start() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.startLocked()
}

func (s *serverSupervisor) startLocked() error {
	s.mu.Lock()
	if s.running != nil {
		s.mu.Unlock()
		return nil
	}
	s.seq++
	seq := s.seq
	job := s.job
	s.mu.Unlock()

	browserURL := resolveBrowserURL(s.paths)
	s.setStatus(trayStatus{state: stateStarting, browserURL: browserURL})

	eventName := fmt.Sprintf(`Local\ObeloShutdown-%d-%d`, os.Getpid(), seq)
	eventNamePtr, err := windows.UTF16PtrFromString(eventName)
	if err != nil {
		s.setStatus(trayStatus{state: stateError, browserURL: browserURL, errMsg: err.Error()})
		return err
	}

	// Manual-reset (1), initially non-signaled (0) Win32 Event opened by
	// obelo.exe's startShutdownEventWatcher.
	shutdownEvent, err := windows.CreateEvent(nil, 1, 0, eventNamePtr)
	if err != nil {
		msg := fmt.Sprintf("creating shutdown event: %v", err)
		log.Printf("obelo-tray: %s", msg)
		s.setStatus(trayStatus{state: stateError, browserURL: browserURL, errMsg: msg})
		return err
	}

	cmd := exec.Command(s.paths.serverExe)
	cmd.Dir = s.paths.baseDir
	cmd.Env = buildServerEnv(os.Environ(), s.paths, eventName)
	cmd.Stdout = s.logWriter
	cmd.Stderr = s.logWriter
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}

	log.Printf("obelo-tray: starting %s (env=%s, data=%s)", s.paths.serverExe, s.paths.envFile, s.paths.dataDir)
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(shutdownEvent)
		msg := fmt.Sprintf("starting obelo.exe: %v", err)
		log.Printf("obelo-tray: %s", msg)
		s.setStatus(trayStatus{state: stateError, browserURL: browserURL, errMsg: msg})
		return err
	}

	if job != 0 {
		if err := assignPIDToJob(job, cmd.Process.Pid); err != nil {
			log.Printf("obelo-tray: warning: failed to assign obelo.exe (pid %d) to Job Object: %v", cmd.Process.Pid, err)
		}
	}

	rp := &runningServer{
		cmd:           cmd,
		done:          make(chan error, 1),
		shutdownEvent: shutdownEvent,
	}

	s.mu.Lock()
	s.running = rp
	s.mu.Unlock()

	s.setStatus(trayStatus{state: stateRunning, browserURL: browserURL})
	go s.watch(rp, browserURL)
	return nil
}

func (s *serverSupervisor) watch(rp *runningServer, browserURL string) {
	waitErr := rp.cmd.Wait()
	rp.done <- waitErr
	close(rp.done)

	s.mu.Lock()
	isCurrent := s.running == rp
	if isCurrent {
		s.running = nil
	}
	s.mu.Unlock()

	if !rp.stopping.Load() {
		rp.closeEvent()
		code := exitCodeFromError(waitErr)
		log.Printf("obelo-tray: obelo.exe exited unexpectedly (exit code %d, err=%v)", code, waitErr)
		if isCurrent {
			s.setStatus(trayStatus{
				state:       stateStopped,
				browserURL:  browserURL,
				exitCode:    code,
				hasExitCode: true,
			})
		}
	}
}

// Stop gracefully signals obelo.exe via OBELO_SHUTDOWN_EVENT, waits up to
// stopTimeout for a clean exit, and falls back to Kill only on timeout.
func (s *serverSupervisor) Stop() {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.stopLocked()
}

func (s *serverSupervisor) stopLocked() {
	s.mu.Lock()
	rp := s.running
	curURL := s.status.browserURL
	s.mu.Unlock()

	if rp == nil {
		return
	}

	rp.stopping.Store(true)
	s.setStatus(trayStatus{state: stateStopping, browserURL: curURL})

	log.Printf("obelo-tray: signaling graceful shutdown to obelo.exe (pid %d)", rp.cmd.Process.Pid)
	if err := rp.signalShutdown(); err != nil {
		log.Printf("obelo-tray: warning: failed to signal shutdown event: %v", err)
	}

	timer := time.NewTimer(s.stopTimeout)
	defer timer.Stop()

	select {
	case err := <-rp.done:
		log.Printf("obelo-tray: obelo.exe stopped gracefully (err=%v)", err)
	case <-timer.C:
		log.Printf("obelo-tray: obelo.exe did not exit within %s; terminating forcefully", s.stopTimeout)
		if err := rp.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("obelo-tray: failed to kill obelo.exe: %v", err)
		}
		killTimer := time.NewTimer(forcedKillWaitTimeout)
		select {
		case <-rp.done:
		case <-killTimer.C:
		}
		killTimer.Stop()
	}

	rp.closeEvent()

	s.mu.Lock()
	if s.running == rp {
		s.running = nil
	}
	s.mu.Unlock()

	s.setStatus(trayStatus{state: stateStopped, browserURL: curURL})
}

// Restart stops obelo.exe gracefully (if running) and starts a fresh instance,
// picking up any edits to obelo.env.
func (s *serverSupervisor) Restart() error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.stopLocked()
	return s.startLocked()
}

// Close stops the child process (if running) and closes the Job Object handle.
func (s *serverSupervisor) Close() {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.stopLocked()

	s.mu.Lock()
	job := s.job
	s.job = 0
	s.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func exitCodeFromError(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

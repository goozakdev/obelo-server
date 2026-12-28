package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/goozakdev/obelo-server/internal/config"
)

const (
	// windowsServiceName is the registered Windows Service Control Manager
	// service name and Windows Event Log source name.
	windowsServiceName = "obelo"

	// shutdownEventEnvVar names a Windows kernel Event object (created by a
	// child-process supervisor such as obelo-tray.exe via CreateEventW) that
	// obelo.exe waits on in non-service mode. Signaling the event cancels
	// run(ctx) so the server drains gracefully through shutdownAll.
	shutdownEventEnvVar = "OBELO_SHUTDOWN_EVENT"

	// defaultWindowsProgramData is the fallback root used when the ProgramData
	// environment variable is empty in a Windows Service context.
	defaultWindowsProgramData = `C:\ProgramData`

	// defaultServiceStopTimeout bounds how long the Windows Service handler waits
	// for run(ctx) to finish draining after cancelling ctx. It is deliberately
	// longer than run(ctx)'s 10s HTTP drain budget so shutdownAll and deferred
	// SQLite close can finish cleanly while still staying inside SCM's stop limit.
	defaultServiceStopTimeout = 15 * time.Second
)

// windowsServicePaths holds the standard Windows Service (Advanced install)
// filesystem layout under %ProgramData%\Obelo.
type windowsServicePaths struct {
	baseDir string
	dataDir string
	envFile string
	logDir  string
	logFile string
}

// resolveWindowsServicePaths derives the default Windows Service paths from
// ProgramData (falling back to C:\ProgramData when unset or blank). join is
// passed in so path construction can be verified with OS-specific or Windows
// separators on any host OS.
func resolveWindowsServicePaths(programData string, join func(...string) string) windowsServicePaths {
	root := strings.TrimSpace(programData)
	if root == "" {
		root = defaultWindowsProgramData
	}
	baseDir := join(root, "Obelo")
	logDir := join(baseDir, "logs")
	return windowsServicePaths{
		baseDir: baseDir,
		dataDir: join(baseDir, "data"),
		envFile: join(baseDir, "obelo.env"),
		logDir:  logDir,
		logFile: join(logDir, "obelo.log"),
	}
}

// applyWindowsServiceEnvDefaults populates the default OBELO_ENV_FILE and
// OBELO_DATA_DIR environment variables for Windows Service execution without
// clobbering explicit process environment overrides (such as service registry
// Environment values) or an OBELO_DATA_DIR configured inside obelo.env.
func applyWindowsServiceEnvDefaults(paths windowsServicePaths) error {
	if _, exists := os.LookupEnv(config.EnvFileVar); !exists {
		if err := os.Setenv(config.EnvFileVar, paths.envFile); err != nil {
			return fmt.Errorf("setting default %s: %w", config.EnvFileVar, err)
		}
	}

	if _, exists := os.LookupEnv("OBELO_DATA_DIR"); !exists {
		// Check whether obelo.env defines OBELO_DATA_DIR before setting the
		// fallback process env default: config.ApplyEnvFile skips keys already
		// present in the process environment, so setting OBELO_DATA_DIR here when
		// obelo.env also specifies it would silently shadow the operator's setting.
		// If ReadEnvFile returns an error (unreadable env file), skip setting the
		// fallback and let loadConfig() fail loudly during run(ctx).
		envVals, err := config.ReadEnvFile(os.Getenv(config.EnvFileVar))
		if err == nil {
			if _, inEnvFile := envVals["OBELO_DATA_DIR"]; !inEnvFile {
				if err := os.Setenv("OBELO_DATA_DIR", paths.dataDir); err != nil {
					return fmt.Errorf("setting default OBELO_DATA_DIR: %w", err)
				}
			}
		}
	}

	return nil
}

// serviceState mirrors the subset of golang.org/x/sys/windows/svc.State values
// reported by obelo's Windows Service handler so the lifecycle state machine is
// unit-testable on non-Windows platforms.
type serviceState int

const (
	serviceStateStartPending serviceState = iota + 1
	serviceStateRunning
	serviceStateStopPending
)

type serviceCommand int

const (
	serviceCmdOther serviceCommand = iota
	serviceCmdInterrogate
	serviceCmdStop
	serviceCmdShutdown
)

type serviceStatus struct {
	state              serviceState
	acceptStopShutdown bool
}

// serviceRunner drives the Windows Service Control Manager lifecycle around
// run(ctx). Extracted from service_windows.go so every transition (startup,
// interrogate, stop/shutdown drain, early fatal error, and drain timeout) is
// unit-tested on all platforms.
type serviceRunner struct {
	run         func(context.Context) error
	stopTimeout time.Duration
	logf        func(format string, args ...any)
	reportError func(msg string)
}

func (r *serviceRunner) execute(requests <-chan serviceCommand, reportStatus func(serviceStatus)) (svcSpecificEC bool, exitCode uint32) {
	logf := r.logf
	if logf == nil {
		logf = log.Printf
	}
	stopTimeout := r.stopTimeout
	if stopTimeout <= 0 {
		stopTimeout = defaultServiceStopTimeout
	}
	recordFatal := func(msg string) {
		logf("%s", msg)
		if r.reportError != nil {
			r.reportError(msg)
		}
	}

	current := serviceStatus{state: serviceStateStartPending}
	reportStatus(current)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- r.run(ctx)
	}()

	current = serviceStatus{
		state:              serviceStateRunning,
		acceptStopShutdown: true,
	}
	reportStatus(current)

	for {
		select {
		case err := <-runDone:
			if err != nil {
				recordFatal(fmt.Sprintf("obelo: service exited with fatal error: %v", err))
				return true, 1
			}
			return false, 0

		case cmd, ok := <-requests:
			if !ok {
				cmd = serviceCmdStop
			}
			switch cmd {
			case serviceCmdInterrogate:
				reportStatus(current)

			case serviceCmdStop, serviceCmdShutdown:
				current = serviceStatus{state: serviceStateStopPending}
				reportStatus(current)
				cancel()

				timer := time.NewTimer(stopTimeout)
				defer timer.Stop()

				// Drain run(ctx) up to stopTimeout while continuing to answer
				// SCM Interrogate requests with StopPending.
				stopReqs := requests
				if !ok {
					stopReqs = nil
				}
				for {
					select {
					case err := <-runDone:
						if err != nil {
							recordFatal(fmt.Sprintf("obelo: service shutdown failed: %v", err))
							return true, 1
						}
						return false, 0
					case <-timer.C:
						recordFatal(fmt.Sprintf("obelo: service shutdown timed out after %s", stopTimeout))
						return true, 1
					case req, reqOK := <-stopReqs:
						if !reqOK {
							stopReqs = nil
							continue
						}
						if req == serviceCmdInterrogate {
							reportStatus(current)
						}
					}
				}

			default:
				// Ignore control codes we do not advertise as accepted.
			}
		}
	}
}

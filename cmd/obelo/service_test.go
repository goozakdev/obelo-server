package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/config"
)

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("Unsetenv(%s): %v", key, err)
	}
}

// TestRunPreCancelledContextReturnsImmediately verifies run(ctx) returns nil
// without booting the app or binding a port when ctx is already cancelled.
func TestRunPreCancelledContextReturnsImmediately(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Point OBELO_ENV_FILE at a directory; if run(ctx) ignored pre-cancellation
	// and called loadConfig(), it would fail instead of returning nil.
	t.Setenv(config.EnvFileVar, t.TempDir())

	if err := run(ctx); err != nil {
		t.Fatalf("run(pre-cancelled ctx) = %v, want nil", err)
	}
}

// TestRunContextCancellationShutsDownCleanly verifies cancelling ctx triggers
// run(ctx)'s graceful shutdownAll drain and closes the HTTP listener cleanly.
func TestRunContextCancellationShutsDownCleanly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	unsetEnvForTest(t, config.EnvFileVar)
	t.Setenv("OBELO_LISTEN_ADDR", addr)
	t.Setenv("OBELO_DATA_DIR", t.TempDir())
	t.Setenv("OBELO_TLS_MODE", "off")
	t.Setenv("OBELO_HARDWARE_ACCEL", "off")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- run(ctx)
	}()

	// Wait until the HTTP listener is serving requests. Under full-repo parallel
	// `go test ./...` on a 2-vCPU CI runner, cold wazero compilation of all 10
	// bundled plugins can exceed 30s, so allow generous headroom.
	client := &http.Client{Timeout: 2 * time.Second}
	url := "http://" + addr + "/api/v1/server"
	readyDeadline := time.Now().Add(2 * time.Minute)
	ready := false
	var lastErr error
	for time.Now().Before(readyDeadline) {
		select {
		case err := <-runErrCh:
			t.Fatalf("run(ctx) exited prematurely before serving: %v", err)
		default:
		}
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
			lastErr = fmt.Errorf("unexpected status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		cancel()
		t.Fatalf("server on %s did not become ready in time (last error: %v)", addr, lastErr)
	}

	// Cancel ctx and confirm run(ctx) drains cleanly and returns nil.
	cancel()
	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("run(ctx) returned error on graceful shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run(ctx) did not exit after ctx cancellation")
	}

	// Confirm the listener is closed after run(ctx) returns.
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("listener on %s is still accepting connections after shutdown", addr)
	}
}

func TestResolveWindowsServicePaths(t *testing.T) {
	winJoin := func(parts ...string) string {
		return strings.Join(parts, `\`)
	}

	t.Run("uses ProgramData when set", func(t *testing.T) {
		got := resolveWindowsServicePaths(`D:\ProgramData`, winJoin)
		if got.dataDir != `D:\ProgramData\Obelo\data` {
			t.Errorf("dataDir = %q, want %q", got.dataDir, `D:\ProgramData\Obelo\data`)
		}
		if got.envFile != `D:\ProgramData\Obelo\obelo.env` {
			t.Errorf("envFile = %q, want %q", got.envFile, `D:\ProgramData\Obelo\obelo.env`)
		}
		if got.logDir != `D:\ProgramData\Obelo\logs` {
			t.Errorf("logDir = %q, want %q", got.logDir, `D:\ProgramData\Obelo\logs`)
		}
		if got.logFile != `D:\ProgramData\Obelo\logs\obelo.log` {
			t.Errorf("logFile = %q, want %q", got.logFile, `D:\ProgramData\Obelo\logs\obelo.log`)
		}
	})

	t.Run("falls back to C:\\ProgramData when blank", func(t *testing.T) {
		got := resolveWindowsServicePaths("   ", winJoin)
		if got.dataDir != `C:\ProgramData\Obelo\data` {
			t.Errorf("dataDir = %q, want %q", got.dataDir, `C:\ProgramData\Obelo\data`)
		}
		if got.envFile != `C:\ProgramData\Obelo\obelo.env` {
			t.Errorf("envFile = %q, want %q", got.envFile, `C:\ProgramData\Obelo\obelo.env`)
		}
		if got.logFile != `C:\ProgramData\Obelo\logs\obelo.log` {
			t.Errorf("logFile = %q, want %q", got.logFile, `C:\ProgramData\Obelo\logs\obelo.log`)
		}
	})
}

func TestApplyWindowsServiceEnvDefaults(t *testing.T) {
	t.Run("sets defaults when unset", func(t *testing.T) {
		paths := resolveWindowsServicePaths(t.TempDir(), filepath.Join)
		unsetEnvForTest(t, config.EnvFileVar)
		unsetEnvForTest(t, "OBELO_DATA_DIR")

		if err := applyWindowsServiceEnvDefaults(paths); err != nil {
			t.Fatalf("applyWindowsServiceEnvDefaults: %v", err)
		}
		if got := os.Getenv(config.EnvFileVar); got != paths.envFile {
			t.Errorf("OBELO_ENV_FILE = %q, want %q", got, paths.envFile)
		}
		if got := os.Getenv("OBELO_DATA_DIR"); got != paths.dataDir {
			t.Errorf("OBELO_DATA_DIR = %q, want %q", got, paths.dataDir)
		}
	})

	t.Run("preserves explicit process env overrides", func(t *testing.T) {
		paths := resolveWindowsServicePaths(t.TempDir(), filepath.Join)
		customEnv := filepath.Join(t.TempDir(), "custom.env")
		customData := filepath.Join(t.TempDir(), "custom-data")
		t.Setenv(config.EnvFileVar, customEnv)
		t.Setenv("OBELO_DATA_DIR", customData)

		if err := applyWindowsServiceEnvDefaults(paths); err != nil {
			t.Fatalf("applyWindowsServiceEnvDefaults: %v", err)
		}
		if got := os.Getenv(config.EnvFileVar); got != customEnv {
			t.Errorf("OBELO_ENV_FILE = %q, want %q", got, customEnv)
		}
		if got := os.Getenv("OBELO_DATA_DIR"); got != customData {
			t.Errorf("OBELO_DATA_DIR = %q, want %q", got, customData)
		}
	})

	t.Run("allows obelo.env to override default OBELO_DATA_DIR", func(t *testing.T) {
		paths := resolveWindowsServicePaths(t.TempDir(), filepath.Join)
		if err := os.MkdirAll(paths.baseDir, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		envDataDir := filepath.Join(t.TempDir(), "from-env-file")
		if err := os.WriteFile(paths.envFile, []byte("OBELO_DATA_DIR="+envDataDir+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		unsetEnvForTest(t, config.EnvFileVar)
		unsetEnvForTest(t, "OBELO_DATA_DIR")

		if err := applyWindowsServiceEnvDefaults(paths); err != nil {
			t.Fatalf("applyWindowsServiceEnvDefaults: %v", err)
		}
		cfg, err := loadConfig()
		if err != nil {
			t.Fatalf("loadConfig: %v", err)
		}
		if cfg.DataDir != envDataDir {
			t.Errorf("cfg.DataDir = %q, want %q (from obelo.env)", cfg.DataDir, envDataDir)
		}
	})

	t.Run("preserves unreadable env file error for loadConfig", func(t *testing.T) {
		paths := resolveWindowsServicePaths(t.TempDir(), filepath.Join)
		// Create a directory at envFile so reading it fails.
		if err := os.MkdirAll(paths.envFile, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		unsetEnvForTest(t, config.EnvFileVar)
		unsetEnvForTest(t, "OBELO_DATA_DIR")

		if err := applyWindowsServiceEnvDefaults(paths); err != nil {
			t.Fatalf("applyWindowsServiceEnvDefaults: %v", err)
		}
		if _, err := loadConfig(); err == nil {
			t.Fatal("loadConfig() = nil, want error for unreadable env file")
		}
	})
}

func TestRotatingLogWriter(t *testing.T) {
	t.Run("rotates at threshold and overwrites backup", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "logs", "obelo.log")
		w, err := newRotatingLogWriter(logPath, 20)
		if err != nil {
			t.Fatalf("newRotatingLogWriter: %v", err)
		}
		defer func() { _ = w.Close() }()

		// 12 bytes: stays in obelo.log, no backup yet.
		if _, err := w.Write([]byte("first-line!\n")); err != nil {
			t.Fatalf("Write 1: %v", err)
		}
		if _, err := os.Stat(logPath + ".1"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup file should not exist yet, stat err = %v", err)
		}

		// +12 bytes = 24 > 20: rotates first-line! to .1 and writes second-line to active.
		if _, err := w.Write([]byte("second-line\n")); err != nil {
			t.Fatalf("Write 2: %v", err)
		}
		gotBackup, err := os.ReadFile(logPath + ".1")
		if err != nil {
			t.Fatalf("ReadFile(.1): %v", err)
		}
		if string(gotBackup) != "first-line!\n" {
			t.Errorf("backup = %q, want %q", string(gotBackup), "first-line!\n")
		}
		gotActive, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile(active): %v", err)
		}
		if string(gotActive) != "second-line\n" {
			t.Errorf("active = %q, want %q", string(gotActive), "second-line\n")
		}

		// +12 bytes = 24 > 20: rotates second-line over old .1, writes third-line! to active.
		if _, err := w.Write([]byte("third-line!\n")); err != nil {
			t.Fatalf("Write 3: %v", err)
		}
		gotBackup, err = os.ReadFile(logPath + ".1")
		if err != nil {
			t.Fatalf("ReadFile(.1 after 2nd rotation): %v", err)
		}
		if string(gotBackup) != "second-line\n" {
			t.Errorf("backup after overwrite = %q, want %q", string(gotBackup), "second-line\n")
		}
		gotActive, err = os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile(active after 2nd rotation): %v", err)
		}
		if string(gotActive) != "third-line!\n" {
			t.Errorf("active after 2nd rotation = %q, want %q", string(gotActive), "third-line!\n")
		}
	})

	t.Run("oversized single write on empty file does not create empty backup", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "obelo.log")
		w, err := newRotatingLogWriter(logPath, 10)
		if err != nil {
			t.Fatalf("newRotatingLogWriter: %v", err)
		}
		defer func() { _ = w.Close() }()

		payload := "this-line-is-longer-than-10-bytes\n"
		if _, err := w.Write([]byte(payload)); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if _, err := os.Stat(logPath + ".1"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup should not exist after single write to empty file, stat err = %v", err)
		}
		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if string(got) != payload {
			t.Errorf("active = %q, want %q", string(got), payload)
		}
	})

	t.Run("reopen accounts for existing file size", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "obelo.log")
		if err := os.WriteFile(logPath, []byte("123456789012345"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		w, err := newRotatingLogWriter(logPath, 20)
		if err != nil {
			t.Fatalf("newRotatingLogWriter: %v", err)
		}
		defer func() { _ = w.Close() }()

		if _, err := w.Write([]byte("abcdef")); err != nil {
			t.Fatalf("Write: %v", err)
		}
		gotBackup, err := os.ReadFile(logPath + ".1")
		if err != nil {
			t.Fatalf("ReadFile(.1): %v", err)
		}
		if string(gotBackup) != "123456789012345" {
			t.Errorf("backup = %q, want existing content", string(gotBackup))
		}
	})

	t.Run("concurrent writes are safe and bounded", func(t *testing.T) {
		logPath := filepath.Join(t.TempDir(), "obelo.log")
		w, err := newRotatingLogWriter(logPath, 128)
		if err != nil {
			t.Fatalf("newRotatingLogWriter: %v", err)
		}

		var wg sync.WaitGroup
		const workers = 8
		const writesPerWorker = 25
		errCh := make(chan error, workers*writesPerWorker)
		for g := 0; g < workers; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < writesPerWorker; i++ {
					line := fmt.Sprintf("worker-%02d-entry-%02d\n", id, i)
					if _, err := w.Write([]byte(line)); err != nil {
						errCh <- err
					}
				}
			}(g)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent Write error: %v", err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		// Subsequent writes after Close return os.ErrClosed.
		if _, err := w.Write([]byte("after-close\n")); !errors.Is(err, os.ErrClosed) {
			t.Errorf("Write after Close err = %v, want os.ErrClosed", err)
		}

		info, err := os.Stat(logPath)
		if err != nil {
			t.Fatalf("Stat(active): %v", err)
		}
		if info.Size() == 0 || info.Size() > 128 {
			t.Errorf("active log size = %d, want in (0, 128]", info.Size())
		}
		backupInfo, err := os.Stat(logPath + ".1")
		if err != nil {
			t.Fatalf("Stat(.1): %v", err)
		}
		if backupInfo.Size() == 0 || backupInfo.Size() > 128 {
			t.Errorf("backup log size = %d, want in (0, 128]", backupInfo.Size())
		}
	})
}

func TestServiceRunnerLifecycle(t *testing.T) {
	t.Run("start, interrogate, stop drains cleanly", func(t *testing.T) {
		var (
			mu       sync.Mutex
			statuses []serviceStatus
			reported []string
		)
		started := make(chan struct{})
		unblockDrain := make(chan struct{})

		runner := &serviceRunner{
			run: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				<-unblockDrain
				return nil
			},
			stopTimeout: 5 * time.Second,
			logf:        func(string, ...any) {},
			reportError: func(msg string) {
				mu.Lock()
				reported = append(reported, msg)
				mu.Unlock()
			},
		}

		reqs := make(chan serviceCommand, 4)
		statusCh := make(chan serviceStatus, 10)
		type result struct {
			ssec bool
			code uint32
		}
		resCh := make(chan result, 1)
		go func() {
			ssec, code := runner.execute(reqs, func(st serviceStatus) {
				mu.Lock()
				statuses = append(statuses, st)
				mu.Unlock()
				statusCh <- st
			})
			resCh <- result{ssec: ssec, code: code}
		}()

		// StartPending -> Running
		if st := <-statusCh; st.state != serviceStateStartPending || st.acceptStopShutdown {
			t.Fatalf("status[0] = %+v, want StartPending", st)
		}
		<-started
		if st := <-statusCh; st.state != serviceStateRunning || !st.acceptStopShutdown {
			t.Fatalf("status[1] = %+v, want Running with AcceptStop|AcceptShutdown", st)
		}

		// Interrogate while Running
		reqs <- serviceCmdInterrogate
		if st := <-statusCh; st.state != serviceStateRunning || !st.acceptStopShutdown {
			t.Fatalf("interrogate while running = %+v, want Running", st)
		}

		// Stop -> StopPending
		reqs <- serviceCmdStop
		if st := <-statusCh; st.state != serviceStateStopPending || st.acceptStopShutdown {
			t.Fatalf("stop status = %+v, want StopPending", st)
		}

		// Interrogate while StopPending must reply without blocking
		reqs <- serviceCmdInterrogate
		if st := <-statusCh; st.state != serviceStateStopPending {
			t.Fatalf("interrogate while stopping = %+v, want StopPending", st)
		}

		// Finish drain
		close(unblockDrain)
		res := <-resCh
		if res.ssec || res.code != 0 {
			t.Fatalf("execute returned (%v, %d), want (false, 0)", res.ssec, res.code)
		}
		if len(reported) != 0 {
			t.Errorf("unexpected error reports: %v", reported)
		}
	})

	t.Run("shutdown command exits cleanly", func(t *testing.T) {
		runner := &serviceRunner{
			run: func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			},
			stopTimeout: 5 * time.Second,
			logf:        func(string, ...any) {},
		}
		reqs := make(chan serviceCommand, 1)
		reqs <- serviceCmdShutdown

		var sawStopPending bool
		ssec, code := runner.execute(reqs, func(st serviceStatus) {
			if st.state == serviceStateStopPending {
				sawStopPending = true
			}
		})
		if !sawStopPending {
			t.Error("expected StopPending transition on Shutdown")
		}
		if ssec || code != 0 {
			t.Fatalf("execute returned (%v, %d), want (false, 0)", ssec, code)
		}
	})

	t.Run("early fatal error reports to event log and returns non-zero", func(t *testing.T) {
		var reported []string
		runner := &serviceRunner{
			run: func(context.Context) error {
				return errors.New("port already in use")
			},
			stopTimeout: 5 * time.Second,
			logf:        func(string, ...any) {},
			reportError: func(msg string) {
				reported = append(reported, msg)
			},
		}
		reqs := make(chan serviceCommand)
		ssec, code := runner.execute(reqs, func(serviceStatus) {})
		if !ssec || code == 0 {
			t.Fatalf("execute returned (%v, %d), want non-zero service-specific error", ssec, code)
		}
		if len(reported) != 1 || !strings.Contains(reported[0], "port already in use") {
			t.Errorf("reported = %v, want error mentioning port already in use", reported)
		}
	})

	t.Run("error during stop drain returns non-zero", func(t *testing.T) {
		var reported []string
		runner := &serviceRunner{
			run: func(ctx context.Context) error {
				<-ctx.Done()
				return errors.New("drain failed")
			},
			stopTimeout: 5 * time.Second,
			logf:        func(string, ...any) {},
			reportError: func(msg string) {
				reported = append(reported, msg)
			},
		}
		reqs := make(chan serviceCommand, 1)
		reqs <- serviceCmdStop
		ssec, code := runner.execute(reqs, func(serviceStatus) {})
		if !ssec || code == 0 {
			t.Fatalf("execute returned (%v, %d), want non-zero service-specific error", ssec, code)
		}
		if len(reported) != 1 || !strings.Contains(reported[0], "drain failed") {
			t.Errorf("reported = %v, want error mentioning drain failed", reported)
		}
	})

	t.Run("drain timeout reports error and returns non-zero", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		var reported []string
		runner := &serviceRunner{
			run: func(context.Context) error {
				<-release
				return nil
			},
			stopTimeout: 50 * time.Millisecond,
			logf:        func(string, ...any) {},
			reportError: func(msg string) {
				reported = append(reported, msg)
			},
		}
		reqs := make(chan serviceCommand, 1)
		reqs <- serviceCmdStop
		ssec, code := runner.execute(reqs, func(serviceStatus) {})
		if !ssec || code == 0 {
			t.Fatalf("execute returned (%v, %d), want non-zero service-specific error on timeout", ssec, code)
		}
		if len(reported) != 1 || !strings.Contains(reported[0], "timed out") {
			t.Errorf("reported = %v, want timeout message", reported)
		}
	})
}

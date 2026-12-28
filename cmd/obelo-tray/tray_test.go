package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/goozakdev/obelo-server/internal/config"
)

func winJoin(elems ...string) string {
	var parts []string
	for _, e := range elems {
		e = strings.TrimRight(e, `\`)
		if e != "" {
			parts = append(parts, e)
		}
	}
	return strings.Join(parts, `\`)
}

func winDir(p string) string {
	idx := strings.LastIndexAny(p, `\/`)
	if idx < 0 {
		return "."
	}
	return p[:idx]
}

func TestResolveTrayPaths(t *testing.T) {
	t.Run("uses LOCALAPPDATA when set", func(t *testing.T) {
		p := resolveTrayPaths(
			`C:\Users\Alice\AppData\Local`,
			`C:\Users\Alice`,
			`C:\Users\Alice\AppData\Local\Programs\Obelo\obelo-tray.exe`,
			winJoin,
			winDir,
		)
		if p.baseDir != `C:\Users\Alice\AppData\Local\Obelo` {
			t.Errorf("baseDir = %q", p.baseDir)
		}
		if p.dataDir != `C:\Users\Alice\AppData\Local\Obelo\data` {
			t.Errorf("dataDir = %q", p.dataDir)
		}
		if p.envFile != `C:\Users\Alice\AppData\Local\Obelo\obelo.env` {
			t.Errorf("envFile = %q", p.envFile)
		}
		if p.logDir != `C:\Users\Alice\AppData\Local\Obelo\logs` {
			t.Errorf("logDir = %q", p.logDir)
		}
		if p.logFile != `C:\Users\Alice\AppData\Local\Obelo\logs\obelo.log` {
			t.Errorf("logFile = %q", p.logFile)
		}
		if p.serverExe != `C:\Users\Alice\AppData\Local\Programs\Obelo\obelo.exe` {
			t.Errorf("serverExe = %q", p.serverExe)
		}
	})

	t.Run("falls back to UserHomeDir AppData Local when LOCALAPPDATA blank", func(t *testing.T) {
		p := resolveTrayPaths(
			"   ",
			`C:\Users\Bob`,
			`C:\Program Files\Obelo\obelo-tray.exe`,
			winJoin,
			winDir,
		)
		if p.baseDir != `C:\Users\Bob\AppData\Local\Obelo` {
			t.Errorf("baseDir = %q", p.baseDir)
		}
		if p.dataDir != `C:\Users\Bob\AppData\Local\Obelo\data` {
			t.Errorf("dataDir = %q", p.dataDir)
		}
		if p.serverExe != `C:\Program Files\Obelo\obelo.exe` {
			t.Errorf("serverExe = %q", p.serverExe)
		}
	})
}

func TestEnsureTrayDirsAndStarterEnvFile(t *testing.T) {
	tmp := t.TempDir()
	paths := resolveTrayPaths(tmp, tmp, filepath.Join(tmp, "bin", "obelo-tray.exe"), filepath.Join, filepath.Dir)

	if err := ensureTrayDirs(paths); err != nil {
		t.Fatalf("ensureTrayDirs: %v", err)
	}
	for _, d := range []string{paths.baseDir, paths.dataDir, paths.logDir} {
		info, err := os.Stat(d)
		if err != nil || !info.IsDir() {
			t.Fatalf("expected directory %q to exist (err=%v)", d, err)
		}
	}

	created, err := ensureStarterEnvFile(paths.envFile, paths.dataDir)
	if err != nil {
		t.Fatalf("first ensureStarterEnvFile: %v", err)
	}
	if !created {
		t.Fatal("expected first ensureStarterEnvFile to report created=true")
	}

	raw, err := os.ReadFile(paths.envFile)
	if err != nil {
		t.Fatalf("reading starter env file: %v", err)
	}
	if !bytes.Contains(raw, []byte("\r\n")) {
		t.Error("expected CRLF line endings in starter obelo.env")
	}
	vals, err := config.ParseEnvFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseEnvFile on starter obelo.env: %v", err)
	}
	if len(vals) != 0 {
		t.Fatalf("expected all settings commented out in starter obelo.env, got %v", vals)
	}

	// Custom user edits must NEVER be overwritten on subsequent launches.
	custom := "OBELO_LISTEN_ADDR=:9090\r\n"
	if err := os.WriteFile(paths.envFile, []byte(custom), 0o644); err != nil {
		t.Fatalf("writing custom env file: %v", err)
	}
	created, err = ensureStarterEnvFile(paths.envFile, paths.dataDir)
	if err != nil {
		t.Fatalf("second ensureStarterEnvFile: %v", err)
	}
	if created {
		t.Fatal("expected second ensureStarterEnvFile to report created=false")
	}
	after, err := os.ReadFile(paths.envFile)
	if err != nil {
		t.Fatalf("reading env file after second call: %v", err)
	}
	if string(after) != custom {
		t.Fatalf("existing obelo.env was modified: got %q, want %q", string(after), custom)
	}
}

func TestRunRegistryValueFormattingAndMatching(t *testing.T) {
	exe := `C:\Program Files\Obelo\obelo-tray.exe`
	got := formatRunRegistryValue(exe)
	want := `"C:\Program Files\Obelo\obelo-tray.exe"`
	if got != want {
		t.Fatalf("formatRunRegistryValue = %q, want %q", got, want)
	}
	if got2 := formatRunRegistryValue(got); got2 != want {
		t.Fatalf("formatRunRegistryValue not idempotent: %q", got2)
	}

	if !isRunRegistryValueMatching(want, exe) {
		t.Error("expected exact quoted match")
	}
	if !isRunRegistryValueMatching(`"c:\program files\obelo\OBELO-TRAY.EXE"`, exe) {
		t.Error("expected case-insensitive match")
	}
	if !isRunRegistryValueMatching(`C:/Program Files/Obelo/obelo-tray.exe`, exe) {
		t.Error("expected unquoted slash-normalized match")
	}
	if isRunRegistryValueMatching(`"C:\Other\obelo-tray.exe"`, exe) {
		t.Error("expected non-matching path to return false")
	}
}

func TestBuildServerEnvPrecedence(t *testing.T) {
	tmp := t.TempDir()
	paths := resolveTrayPaths(tmp, tmp, filepath.Join(tmp, "obelo-tray.exe"), filepath.Join, filepath.Dir)
	if err := ensureTrayDirs(paths); err != nil {
		t.Fatalf("ensureTrayDirs: %v", err)
	}

	t.Run("defaults env file, data dir, and shutdown event", func(t *testing.T) {
		env := buildServerEnv([]string{"PATH=C:\\Windows"}, paths, `Local\ObeloShutdown-42-1`)
		if v, ok := lookupEnvSlice(env, config.EnvFileVar); !ok || v != paths.envFile {
			t.Errorf("OBELO_ENV_FILE = (%q, %v), want %q", v, ok, paths.envFile)
		}
		if v, ok := lookupEnvSlice(env, dataDirEnvVar); !ok || v != paths.dataDir {
			t.Errorf("OBELO_DATA_DIR = (%q, %v), want %q", v, ok, paths.dataDir)
		}
		if v, ok := lookupEnvSlice(env, shutdownEventEnvVar); !ok || v != `Local\ObeloShutdown-42-1` {
			t.Errorf("OBELO_SHUTDOWN_EVENT = (%q, %v)", v, ok)
		}
	})

	t.Run("does not shadow OBELO_DATA_DIR configured in obelo.env", func(t *testing.T) {
		if err := os.WriteFile(paths.envFile, []byte("OBELO_DATA_DIR=D:\\MediaData\r\n"), 0o644); err != nil {
			t.Fatalf("write env file: %v", err)
		}
		env := buildServerEnv([]string{"PATH=C:\\Windows"}, paths, `Local\ObeloShutdown-42-2`)
		if v, ok := lookupEnvSlice(env, dataDirEnvVar); ok {
			t.Errorf("expected OBELO_DATA_DIR to remain unset in process env so obelo.env wins, got %q", v)
		}
	})

	t.Run("preserves explicit process env and replaces stale shutdown event", func(t *testing.T) {
		base := []string{
			"obelo_data_dir=E:\\ExplicitData",
			"OBELO_SHUTDOWN_EVENT=Local\\StaleEvent",
		}
		env := buildServerEnv(base, paths, `Local\FreshEvent`)
		if v, ok := lookupEnvSlice(env, dataDirEnvVar); !ok || v != `E:\ExplicitData` {
			t.Errorf("OBELO_DATA_DIR = (%q, %v), want E:\\ExplicitData", v, ok)
		}
		if v, ok := lookupEnvSlice(env, shutdownEventEnvVar); !ok || v != `Local\FreshEvent` {
			t.Errorf("OBELO_SHUTDOWN_EVENT = (%q, %v), want Local\\FreshEvent", v, ok)
		}
		// Ensure no duplicate shutdown event keys exist.
		count := 0
		for _, e := range env {
			k, _, _ := strings.Cut(e, "=")
			if strings.EqualFold(k, shutdownEventEnvVar) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("expected exactly 1 OBELO_SHUTDOWN_EVENT entry, got %d (%v)", count, env)
		}
	})

	t.Run("skips default OBELO_DATA_DIR when obelo.env is unreadable", func(t *testing.T) {
		badDir := filepath.Join(tmp, "unreadable-as-file")
		if err := os.MkdirAll(badDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		badPaths := paths
		badPaths.envFile = badDir
		env := buildServerEnv(nil, badPaths, `Local\Ev`)
		if v, ok := lookupEnvSlice(env, dataDirEnvVar); ok {
			t.Errorf("expected OBELO_DATA_DIR omitted when env file unreadable, got %q", v)
		}
	})
}

func TestResolveBrowserURLAndDisplayHostPort(t *testing.T) {
	t.Setenv(config.EnvFileVar, "")
	_ = os.Unsetenv(config.EnvFileVar)
	_ = os.Unsetenv("OBELO_LISTEN_ADDR")

	tmp := t.TempDir()
	paths := resolveTrayPaths(tmp, tmp, filepath.Join(tmp, "obelo-tray.exe"), filepath.Join, filepath.Dir)
	if err := ensureTrayDirs(paths); err != nil {
		t.Fatalf("ensureTrayDirs: %v", err)
	}

	if got := resolveBrowserURL(paths); got != "http://localhost:8080" {
		t.Fatalf("default browser URL = %q, want http://localhost:8080", got)
	}

	if err := os.WriteFile(paths.envFile, []byte("OBELO_LISTEN_ADDR=0.0.0.0:9090\r\n"), 0o644); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	if got := resolveBrowserURL(paths); got != "http://localhost:9090" {
		t.Fatalf("env file browser URL = %q, want http://localhost:9090", got)
	}

	t.Setenv("OBELO_LISTEN_ADDR", "[::1]:9443")
	if got := resolveBrowserURL(paths); got != "http://[::1]:9443" {
		t.Fatalf("process env browser URL = %q, want http://[::1]:9443", got)
	}
	if got := displayHostPort(gotURL("http://[::1]:9443")); got != "[::1]:9443" {
		t.Fatalf("displayHostPort = %q, want [::1]:9443", got)
	}
}

func gotURL(s string) string { return s }

func TestStatusMenuLabelAndTrayTooltip(t *testing.T) {
	cases := []struct {
		st        trayStatus
		wantLabel string
		wantTip   string
	}{
		{
			st:        trayStatus{state: stateStarting},
			wantLabel: "Starting...",
			wantTip:   "Obelo Server \u2014 Starting...",
		},
		{
			st:        trayStatus{state: stateRunning, browserURL: "http://localhost:8080"},
			wantLabel: "Running (localhost:8080)",
			wantTip:   "Obelo Server \u2014 Running (localhost:8080)",
		},
		{
			st:        trayStatus{state: stateStopped, exitCode: 2, hasExitCode: true},
			wantLabel: "Stopped (exit code 2)",
			wantTip:   "Obelo Server \u2014 Stopped (exit code 2)",
		},
		{
			st:        trayStatus{state: stateStopped},
			wantLabel: "Stopped",
			wantTip:   "Obelo Server \u2014 Stopped",
		},
		{
			st:        trayStatus{state: stateError, errMsg: "obelo.exe not found\r\ncheck install"},
			wantLabel: "Error: obelo.exe not found check install",
			wantTip:   "Obelo Server \u2014 Error: obelo.exe not found check install",
		},
	}

	for _, tc := range cases {
		if got := statusMenuLabel(tc.st); got != tc.wantLabel {
			t.Errorf("statusMenuLabel(%+v) = %q, want %q", tc.st, got, tc.wantLabel)
		}
		if got := trayTooltip(tc.st); got != tc.wantTip {
			t.Errorf("trayTooltip(%+v) = %q, want %q", tc.st, got, tc.wantTip)
		}
	}

	// Verify tooltip strictly obeys NOTIFYICONDATAW.szTip 127 UTF-16 unit limit
	// even with multi-unit emoji / surrogate pairs.
	longErr := trayStatus{
		state:  stateError,
		errMsg: strings.Repeat("🔥error ", 40),
	}
	tip := trayTooltip(longErr)
	if units := len(utf16.Encode([]rune(tip))); units > maxNotifyIconTipUTF16 {
		t.Fatalf("trayTooltip UTF-16 length = %d, exceeds %d (%q)", units, maxNotifyIconTipUTF16, tip)
	}
	if !strings.HasSuffix(tip, "...") {
		t.Errorf("expected truncated tooltip to end with ..., got %q", tip)
	}
}

func TestRotatingLogWriter(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "logs", "obelo.log")
	w, err := newRotatingLogWriter(logPath, 32)
	if err != nil {
		t.Fatalf("newRotatingLogWriter: %v", err)
	}

	if _, err := w.Write([]byte("01234567890123456789\n")); err != nil { // 21 bytes
		t.Fatalf("write 1: %v", err)
	}
	if _, err := w.Write([]byte("second-line-triggers-rotate\n")); err != nil { // 28 bytes -> triggers rotate
		t.Fatalf("write 2: %v", err)
	}
	if _, err := w.Write([]byte("third-line-rotates-again-here\n")); err != nil { // 30 bytes -> replaces .1
		t.Fatalf("write 3: %v", err)
	}

	// Concurrent writes under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				_, _ = fmt.Fprintf(w, "worker-%d-msg-%d\n", id, j)
			}
		}(i)
	}
	wg.Wait()

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := w.Write([]byte("after close")); err == nil {
		t.Fatal("expected Write after Close to fail")
	}

	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("expected active log %q to exist: %v", logPath, err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated backup %q to exist: %v", logPath+".1", err)
	}
}

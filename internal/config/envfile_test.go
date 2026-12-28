package config_test

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/config"
)

// captureLog redirects the standard logger for the duration of a test and
// returns the buffer collecting its output.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut := log.Writer()
	prevFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

func TestParseEnvFile(t *testing.T) {
	logBuf := captureLog(t)

	input := strings.Join([]string{
		"\xef\xbb\xbf# UTF-8 BOM on a leading comment line",
		"",
		"   # Indented comment",
		"OBELO_LISTEN_ADDR=:9090",
		"  OBELO_DATA_DIR  =  /var/lib/obelo  ",
		"export OBELO_SERVER_NAME=Living Room # inline comment",
		"\texport\tOBELO_MDNS_INTERFACE=eth0\t# tab inline comment",
		`export_dir=/keep/prefix`,
		`export=literal-key`,
		`OBELO_TMDB_API_KEY=abc#123 # hash without space stays in value`,
		`QUOTED_DOUBLE="hello # not a comment" # trailing comment`,
		`QUOTED_SINGLE='hello # not a comment' # trailing comment`,
		`QUOTED_SPACES="  padded  "`,
		`SINGLE_SPACES='  padded  '`,
		`DOUBLE_ESCAPES="say \"hi\" \\ slash"`,
		`WINDOWS_PATH_DOUBLE="C:\Users\nick\temp\obelo"`,
		`WINDOWS_PATH_DOUBLE_TRAILING="C:\Users\alice\\"`,
		`WINDOWS_PATH_SINGLE='C:\Users\nick\temp\"quoted"'`,
		`WINDOWS_PATH_UNQUOTED=C:\ProgramData\Obelo\data`,
		`EMPTY_UNQUOTED=`,
		`EMPTY_COMMENT= # only a comment`,
		`LEADING_HASH=#not-a-comment`,
		`EMPTY_DOUBLE=""`,
		`EMPTY_SINGLE=''`,
		`DUP_KEY=first`,
		`DUP_KEY=second`,
	}, "\r\n") + "\r\n"

	got, err := config.ParseEnvFile(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseEnvFile: %v", err)
	}
	if logBuf.Len() != 0 {
		t.Errorf("unexpected parser warnings for valid input:\n%s", logBuf.String())
	}

	want := map[string]string{
		"OBELO_LISTEN_ADDR":            ":9090",
		"OBELO_DATA_DIR":               "/var/lib/obelo",
		"OBELO_SERVER_NAME":            "Living Room",
		"OBELO_MDNS_INTERFACE":         "eth0",
		"export_dir":                   "/keep/prefix",
		"export":                       "literal-key",
		"OBELO_TMDB_API_KEY":           "abc#123",
		"QUOTED_DOUBLE":                "hello # not a comment",
		"QUOTED_SINGLE":                "hello # not a comment",
		"QUOTED_SPACES":                "  padded  ",
		"SINGLE_SPACES":                "  padded  ",
		"DOUBLE_ESCAPES":               `say "hi" \ slash`,
		"WINDOWS_PATH_DOUBLE":          `C:\Users\nick\temp\obelo`,
		"WINDOWS_PATH_DOUBLE_TRAILING": `C:\Users\alice\`,
		"WINDOWS_PATH_SINGLE":          `C:\Users\nick\temp\"quoted"`,
		"WINDOWS_PATH_UNQUOTED":        `C:\ProgramData\Obelo\data`,
		"EMPTY_UNQUOTED":               "",
		"EMPTY_COMMENT":                "",
		"LEADING_HASH":                 "#not-a-comment",
		"EMPTY_DOUBLE":                 "",
		"EMPTY_SINGLE":                 "",
		"DUP_KEY":                      "second",
	}

	if len(got) != len(want) {
		t.Errorf("got %d keys, want %d\ngot:  %#v\nwant: %#v", len(got), len(want), got, want)
	}
	for k, w := range want {
		if g, ok := got[k]; !ok || g != w {
			t.Errorf("key %q = %q (present=%v), want %q", k, g, ok, w)
		}
	}
}

func TestParseEnvFileBOMOnKeyLineAndTrailingCR(t *testing.T) {
	input := "\xef\xbb\xbfOBELO_LISTEN_ADDR=:9191\r"
	got, err := config.ParseEnvFile(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseEnvFile: %v", err)
	}
	if got["OBELO_LISTEN_ADDR"] != ":9191" {
		t.Errorf("OBELO_LISTEN_ADDR = %q, want %q (full map: %#v)", got["OBELO_LISTEN_ADDR"], ":9191", got)
	}
}

func TestReadEnvFileMalformedLinesLogAndSkip(t *testing.T) {
	logBuf := captureLog(t)

	path := filepath.Join(t.TempDir(), "obelo.env")
	content := strings.Join([]string{
		"GOOD_BEFORE=1",
		"no-equals-sign-here",
		"=missing-key",
		"bad key=has space",
		"bad#key=has hash",
		`UNCLOSED_DOUBLE="oops`,
		`UNCLOSED_DOUBLE_ESC="oops\"`,
		`UNCLOSED_SINGLE='oops`,
		`TRAILING_DOUBLE="ok" extra`,
		`TRAILING_SINGLE='ok' extra`,
		"GOOD_AFTER=2",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := config.ReadEnvFile(path)
	if err != nil {
		t.Fatalf("ReadEnvFile: %v", err)
	}
	if got["GOOD_BEFORE"] != "1" || got["GOOD_AFTER"] != "2" || len(got) != 2 {
		t.Fatalf("got = %#v, want only GOOD_BEFORE=1 and GOOD_AFTER=2", got)
	}

	logged := logBuf.String()
	for _, wantLine := range []string{
		path + ":2:",
		path + ":3:",
		path + ":4:",
		path + ":5:",
		path + ":6:",
		path + ":7:",
		path + ":8:",
		path + ":9:",
		path + ":10:",
	} {
		if !strings.Contains(logged, wantLine) {
			t.Errorf("expected warning mentioning %q in log output:\n%s", wantLine, logged)
		}
	}
}

func TestReadEnvFileMissingAndErrors(t *testing.T) {
	// Empty path is a silent no-op.
	if vals, err := config.ReadEnvFile(""); err != nil || vals != nil {
		t.Errorf("ReadEnvFile(\"\") = (%v, %v), want (nil, nil)", vals, err)
	}
	if vals, err := config.ReadEnvFile("   "); err != nil || vals != nil {
		t.Errorf("ReadEnvFile(\"   \") = (%v, %v), want (nil, nil)", vals, err)
	}

	// Missing file is silently tolerated.
	missing := filepath.Join(t.TempDir(), "does-not-exist.env")
	if vals, err := config.ReadEnvFile(missing); err != nil || vals != nil {
		t.Errorf("ReadEnvFile(missing) = (%v, %v), want (nil, nil)", vals, err)
	}

	// A directory path is a real read error, not os.ErrNotExist.
	dir := t.TempDir()
	if _, err := config.ReadEnvFile(dir); err == nil {
		t.Errorf("ReadEnvFile(directory) = nil error, want an error")
	} else if !mentionsPath(err, dir) {
		t.Errorf("ReadEnvFile(directory) error = %v, want it to mention %q", err, dir)
	}

	// Permission denied returns a clear error naming the file (skipped as root
	// and on Windows, where POSIX mode 0o000 only sets the read-only attribute
	// and still permits reading).
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadable := filepath.Join(dir, "unreadable.env")
		if err := os.WriteFile(unreadable, []byte("OBELO_LISTEN_ADDR=:9090\n"), 0o000); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if _, err := config.ReadEnvFile(unreadable); err == nil {
			t.Errorf("ReadEnvFile(unreadable) = nil error, want an error")
		} else if !mentionsPath(err, unreadable) {
			t.Errorf("ReadEnvFile(unreadable) error = %v, want it to mention %q", err, unreadable)
		}
	}
}

func TestApplyEnvFilePrecedence(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "obelo.env")
	content := strings.Join([]string{
		"OBELO_LISTEN_ADDR=:9090",
		"OBELO_DATA_DIR=" + filepath.Join(dir, "from-file"),
		"OBELO_SERVER_NAME=From Env File",
		"OBELO_SCAN_INTERVAL=15m",
	}, "\n")
	if err := os.WriteFile(envPath, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Ensure keys we test are cleanly restored after the test. Use t.Setenv
	// followed by os.Unsetenv for keys that should start unset so t.Setenv's
	// cleanup still restores whatever the outer environment had.
	unsetForTest := func(key string) {
		t.Helper()
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("Unsetenv(%s): %v", key, err)
		}
	}

	// 1. Explicit non-empty process env MUST win over obelo.env.
	t.Setenv("OBELO_LISTEN_ADDR", ":7070")
	// 2. Explicit process env set to empty string MUST STILL win over obelo.env
	//    (checked via os.LookupEnv, not os.Getenv != ""), so FromEnv falls back
	//    to Defaults().DataDir rather than reading from obelo.env.
	t.Setenv("OBELO_DATA_DIR", "")
	// 3. Unset process env vars come from obelo.env.
	unsetForTest("OBELO_SERVER_NAME")
	unsetForTest("OBELO_SCAN_INTERVAL")
	// 4. Variables in neither process env nor obelo.env come from Defaults().
	unsetForTest("OBELO_TLS_LISTEN_ADDR")

	if err := config.ApplyEnvFile(envPath); err != nil {
		t.Fatalf("ApplyEnvFile: %v", err)
	}

	cfg := config.FromEnv()
	if cfg.ListenAddr != ":7070" {
		t.Errorf("ListenAddr = %q, want %q (process env wins over obelo.env)", cfg.ListenAddr, ":7070")
	}
	if cfg.DataDir != config.Defaults().DataDir {
		t.Errorf("DataDir = %q, want default %q (explicit empty process env must block obelo.env)", cfg.DataDir, config.Defaults().DataDir)
	}
	if cfg.ServerName != "From Env File" {
		t.Errorf("ServerName = %q, want %q (loaded from obelo.env)", cfg.ServerName, "From Env File")
	}
	if cfg.ScanInterval.String() != "15m0s" {
		t.Errorf("ScanInterval = %v, want 15m0s (loaded from obelo.env)", cfg.ScanInterval)
	}
	if cfg.TLSListenAddr != config.Defaults().TLSListenAddr {
		t.Errorf("TLSListenAddr = %q, want default %q", cfg.TLSListenAddr, config.Defaults().TLSListenAddr)
	}
}

func TestApplyEnvFileMissingAndUnreadable(t *testing.T) {
	if err := config.ApplyEnvFile(""); err != nil {
		t.Errorf("ApplyEnvFile(\"\") = %v, want nil", err)
	}
	missing := filepath.Join(t.TempDir(), "missing.env")
	if err := config.ApplyEnvFile(missing); err != nil {
		t.Errorf("ApplyEnvFile(missing) = %v, want nil", err)
	}
	if err := config.ApplyEnvFile(t.TempDir()); err == nil {
		t.Errorf("ApplyEnvFile(directory) = nil, want error")
	}
}

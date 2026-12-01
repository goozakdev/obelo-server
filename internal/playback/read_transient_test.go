package playback

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A transient read error (on Windows, a file mid-rename or held by a scanner) must
// be retried until the read succeeds, not surfaced as a failure.
func TestWaitReadFileRetriesATransientReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segment000.ts")
	if err := os.WriteFile(path, []byte("ts"), 0o600); err != nil {
		t.Fatal(err)
	}
	errBusy := errors.New("busy")
	reads := 0
	prevRead, prevClass := readFile, isTransient
	t.Cleanup(func() { readFile, isTransient = prevRead, prevClass })
	readFile = func(p string) ([]byte, error) {
		reads++
		if reads == 1 {
			return nil, &os.PathError{Op: "open", Path: p, Err: errBusy}
		}
		return os.ReadFile(p)
	}
	isTransient = func(err error) bool { return errors.Is(err, errBusy) }

	b, err := waitReadFile(path, 5*time.Second)
	if err != nil || string(b) != "ts" {
		t.Fatalf("waitReadFile = %q, %v; want the file after one retried transient error", b, err)
	}
	if reads != 2 {
		t.Fatalf("reads = %d, want 2", reads)
	}
}

// A non-transient error still fails at once, and a transient one that never clears
// gives up at the deadline with the error itself.
func TestWaitReadFileGivesUpWithTheLastTransientError(t *testing.T) {
	errBusy := errors.New("busy")
	prevRead, prevClass := readFile, isTransient
	t.Cleanup(func() { readFile, isTransient = prevRead, prevClass })
	readFile = func(string) ([]byte, error) { return nil, errBusy }

	isTransient = func(error) bool { return false }
	if _, err := waitReadFile("x", 5*time.Second); !errors.Is(err, errBusy) {
		t.Fatalf("non-transient: err = %v, want immediate %v", err, errBusy)
	}
	isTransient = func(err error) bool { return errors.Is(err, errBusy) }
	if _, err := waitReadFile("x", 100*time.Millisecond); !errors.Is(err, errBusy) {
		t.Fatalf("transient never clearing: err = %v, want %v", err, errBusy)
	}
}

// A read that succeeds after transient errors logs once, naming the file, the retry
// count and the last error, so the errno behind a recovered retry is not lost; a
// read that succeeds first time logs nothing.
func TestWaitReadFileLogsARecoveryFromTransientErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "segment000.ts")
	if err := os.WriteFile(path, []byte("ts"), 0o600); err != nil {
		t.Fatal(err)
	}
	errBusy := errors.New("busy")
	var logs bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	prevRead, prevClass := readFile, isTransient
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags); readFile, isTransient = prevRead, prevClass })
	isTransient = func(err error) bool { return errors.Is(err, errBusy) }

	if _, err := waitReadFile(path, 5*time.Second); err != nil || logs.Len() != 0 {
		t.Fatalf("plain success: err = %v, log = %q; want no log", err, logs.String())
	}

	reads := 0
	readFile = func(p string) ([]byte, error) {
		reads++
		if reads <= 2 {
			return nil, &os.PathError{Op: "open", Path: p, Err: errBusy}
		}
		return os.ReadFile(p)
	}
	if _, err := waitReadFile(path, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	got := logs.String()
	if strings.Count(got, "\n") != 1 {
		t.Fatalf("want exactly one log line, got %q", got)
	}
	for _, want := range []string{"segment000.ts", "2 transient", "busy"} {
		if !strings.Contains(got, want) {
			t.Errorf("log %q lacks %q", got, want)
		}
	}
}

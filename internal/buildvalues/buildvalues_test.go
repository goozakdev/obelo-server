package buildvalues

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, tg := range targets {
		if err := os.MkdirAll(filepath.Join(root, tg.Dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGeneratedFilesHoldNoPlaintext(t *testing.T) {
	root := tree(t)
	vals := map[string]string{
		"OBELO_BOOTSTRAP_TMDB_KEY": "TESTTMDB0123456789abcdef",
		"OBELO_APP_ENC_KEY":        "YWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXowMTIzNDU=",
		"OBELO_ROTATION_URL":       "https://rotation.example.invalid/v1",
		"OBELO_RELEASE_PUBLIC_KEY": "releasepubkeyvalue",
	}
	if err := Generate(root, env(vals), Random); err != nil {
		t.Fatal(err)
	}
	for _, tg := range targets {
		src, err := os.ReadFile(filepath.Join(root, tg.Dir, FileName))
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			if bytes.Contains(src, []byte(v)) || bytes.Contains(src, []byte(base64.StdEncoding.EncodeToString([]byte(v)))) {
				t.Errorf("%s contains a plaintext value", tg.Dir)
			}
		}
	}
}

func TestUnsetWritesNothingAndRemovesStale(t *testing.T) {
	root := tree(t)
	stale := filepath.Join(root, "internal/config", FileName)
	if err := os.WriteFile(stale, []byte("package config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Generate(root, env(nil), Random); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale file still present: %v", err)
	}
	if err := Generate(root, env(map[string]string{"OBELO_RELEASE_PUBLIC_KEY": "k"}), Random); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/config", FileName)); !os.IsNotExist(err) {
		t.Fatal("config file written with no config values set")
	}
	if err := Clean(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal/bundled", FileName)); !os.IsNotExist(err) {
		t.Fatal("Clean left a file")
	}
}

// TestGeneratedInitRecoversValues compiles the generated file against stub vars and
// checks the init() assigns exactly what -X used to: base64 for the provider keys,
// verbatim for the rest.
func TestGeneratedInitRecoversValues(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	root := tree(t)
	vals := map[string]string{
		"OBELO_BOOTSTRAP_TMDB_KEY":   "TESTTMDB0123456789abcdef",
		"OBELO_BOOTSTRAP_FANART_KEY": "TESTFANART0123456789",
		"OBELO_APP_ENC_KEY":          "encKey==",
		"OBELO_BOOTSTRAP_ENVELOPE":   "envelopePayload",
		"OBELO_ROTATION_URL":         "https://rotation.example.invalid/v1",
	}
	if err := Generate(root, env(vals), Random); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "internal/config")
	stub := `package config

import "fmt"

var bootstrapTMDBKey, bootstrapFanartKey, kAppEncKey, bootstrapEnvelope, DefaultKeyRotationURL string

func main() {
	fmt.Println(bootstrapTMDBKey, bootstrapFanartKey, kAppEncKey, bootstrapEnvelope, DefaultKeyRotationURL)
}
`
	stub = strings.Replace(stub, "package config", "package main", 1)
	gen, _ := os.ReadFile(filepath.Join(dir, FileName))
	gen = bytes.Replace(gen, []byte("package config"), []byte("package main"), 1)
	if err := os.WriteFile(filepath.Join(dir, FileName), gen, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"main.go": stub, "go.mod": "module stub\n\ngo 1.21\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// go build + exec, not go run: on Windows go run cannot unlink its own temporary
	// stub.exe afterwards (access denied) and exits 1.
	stubExe := filepath.Join(exeDir(t), "stub"+exeSuffix())
	build := exec.Command(gobin, "build", "-o", stubExe, ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(stubExe).CombinedOutput()
	if err != nil {
		t.Fatalf("running the stub: %v\n%s", err, out)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	want := strings.Join([]string{b64(vals["OBELO_BOOTSTRAP_TMDB_KEY"]), b64(vals["OBELO_BOOTSTRAP_FANART_KEY"]),
		"encKey==", "envelopePayload", "https://rotation.example.invalid/v1"}, " ")
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// exeDir is a scratch directory for an executable the test is about to run. t.TempDir
// is not used because its cleanup fails the test when Windows still has the just-run
// exe locked (Defender's real-time scan holds it for a moment: "Access is denied").
// Here the removal is retried for a few seconds, and if it still fails it is logged:
// leaking one stub in the OS temp dir is acceptable, a red test is not.
func exeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "buildvalues-exe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for i := 0; i < 20; i++ {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Logf("could not remove %s (leaked): %v", dir, err)
	})
	return dir
}

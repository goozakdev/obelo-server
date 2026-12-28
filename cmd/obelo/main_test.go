package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/config"
)

// TestNewHTTPServerTimeouts pins the connection timeouts the server binds with.
// They are not arbitrary — each one is a decision recorded in newHTTPServer — and
// none of them is observable from any other test, since nothing else in the suite
// constructs a real *http.Server (the API tests drive the handler via httptest,
// which has its own zero-valued server).
func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(config.Config{ListenAddr: ":8080"}, http.NotFoundHandler())

	if srv.Addr != ":8080" {
		t.Errorf("Addr = %q, want %q — the server must bind the configured address", srv.Addr, ":8080")
	}
	if srv.Handler == nil {
		t.Error("Handler is nil — newHTTPServer dropped the handler it was given")
	}

	// Headers: the slowloris bound. Loosening this re-opens the cheapest way to
	// pin a connection open with no intent to send a request.
	if got, want := srv.ReadHeaderTimeout, 10*time.Second; got != want {
		t.Errorf("ReadHeaderTimeout = %v, want %v", got, want)
	}

	// Whole request including body, sized against the 16 MiB artwork upload plus
	// multipart slack over a slow domestic uplink. Shortening it truncates large
	// poster uploads before it inconveniences an attacker.
	if got, want := srv.ReadTimeout, 5*time.Minute; got != want {
		t.Errorf("ReadTimeout = %v, want %v (see the 17 MiB upload math in newHTTPServer)", got, want)
	}

	// Keep-alive idle bound — the reason this hardening happened. Zero here means
	// no idle deadline at all and connections that never get reaped.
	if got, want := srv.IdleTimeout, 2*time.Minute; got != want {
		t.Errorf("IdleTimeout = %v, want %v", got, want)
	}

	// This assertion exists to make a well-meaning future change fail loudly rather
	// than silently break streaming. WriteTimeout is an absolute deadline on the
	// entire response, so ANY non-zero value truncates progressive/HLS media
	// delivery (ADR-0004), the direct-file download, and the SSE stream at
	// GET /api/v1/events (ADR-0016), which is designed never to end. Someone will
	// eventually notice that ReadTimeout is set and WriteTimeout is not, read it as
	// an oversight, and "fix" it — the resulting breakage is intermittent, looks
	// like a flaky network, and would not otherwise be caught by any test here.
	// If this test brought you here: bound slow responses with a per-handler
	// http.ResponseController deadline on the non-streaming handlers instead.
	if srv.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want 0 — a non-zero WriteTimeout cuts off media streaming and the SSE stream mid-response; see the comment in newHTTPServer", srv.WriteTimeout)
	}
}

// TestLoadConfigAppliesEnvFile verifies cmd/obelo's startup path applies
// OBELO_ENV_FILE before reading config.FromEnv(), while preserving process env
// precedence and unchanged defaults when OBELO_ENV_FILE is unset or missing.
func TestLoadConfigAppliesEnvFile(t *testing.T) {
	unsetForTest := func(key string) {
		t.Helper()
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("Unsetenv(%s): %v", key, err)
		}
	}

	dir := t.TempDir()
	envPath := filepath.Join(dir, "obelo.env")
	dataDir := filepath.Join(dir, "data")
	envContent := "OBELO_LISTEN_ADDR=:9292\nOBELO_DATA_DIR=" + dataDir + "\nOBELO_SERVER_NAME=\"Home Box\"\n"
	if err := os.WriteFile(envPath, []byte(envContent), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	t.Run("applies obelo.env with process env winning", func(t *testing.T) {
		t.Setenv(config.EnvFileVar, envPath)
		t.Setenv("OBELO_LISTEN_ADDR", ":7373")
		unsetForTest("OBELO_DATA_DIR")
		unsetForTest("OBELO_SERVER_NAME")

		cfg, err := loadConfig()
		if err != nil {
			t.Fatalf("loadConfig: %v", err)
		}
		if cfg.ListenAddr != ":7373" {
			t.Errorf("ListenAddr = %q, want %q (process env wins)", cfg.ListenAddr, ":7373")
		}
		if cfg.DataDir != dataDir {
			t.Errorf("DataDir = %q, want %q (from obelo.env)", cfg.DataDir, dataDir)
		}
		if cfg.ServerName != "Home Box" {
			t.Errorf("ServerName = %q, want %q (from obelo.env)", cfg.ServerName, "Home Box")
		}
	})

	t.Run("missing env file falls back to defaults", func(t *testing.T) {
		t.Setenv(config.EnvFileVar, filepath.Join(dir, "does-not-exist.env"))
		unsetForTest("OBELO_LISTEN_ADDR")
		unsetForTest("OBELO_DATA_DIR")

		cfg, err := loadConfig()
		if err != nil {
			t.Fatalf("loadConfig(missing): %v", err)
		}
		if cfg.ListenAddr != config.Defaults().ListenAddr {
			t.Errorf("ListenAddr = %q, want default %q", cfg.ListenAddr, config.Defaults().ListenAddr)
		}
	})

	t.Run("unreadable env file fails boot", func(t *testing.T) {
		t.Setenv(config.EnvFileVar, dir)
		if _, err := loadConfig(); err == nil {
			t.Error("loadConfig(directory) = nil error, want refusal to boot")
		}
	})
}

package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/goozakdev/obelo-server/internal/config"
)

func TestLocalBrowserURL(t *testing.T) {
	cases := []struct {
		name string
		addr string
		want string
	}{
		{"empty uses default", "", "http://localhost:8080"},
		{"whitespace uses default", "   ", "http://localhost:8080"},
		{"colon default port", ":8080", "http://localhost:8080"},
		{"colon custom port", ":9090", "http://localhost:9090"},
		{"wildcard ipv4", "0.0.0.0:9090", "http://localhost:9090"},
		{"wildcard ipv6", "[::]:8080", "http://localhost:8080"},
		{"wildcard ipv6 custom port", "[::]:9090", "http://localhost:9090"},
		{"wildcard ipv6 expanded", "[0:0:0:0:0:0:0:0]:8081", "http://localhost:8081"},
		{"wildcard ipv4-mapped ipv6", "[::ffff:0.0.0.0]:8082", "http://localhost:8082"},
		{"wildcard star", "*:8085", "http://localhost:8085"},
		{"explicit ipv4 loopback", "127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"explicit ipv4 loopback custom port", "127.0.0.1:9000", "http://127.0.0.1:9000"},
		{"explicit ipv6 loopback", "[::1]:8080", "http://[::1]:8080"},
		{"explicit ipv6 loopback custom port", "[::1]:9000", "http://[::1]:9000"},
		{"explicit LAN ipv4", "192.168.1.10:8080", "http://192.168.1.10:8080"},
		{"explicit hostname", "localhost:9090", "http://localhost:9090"},
		{"explicit local hostname", "mybox.local:8080", "http://mybox.local:8080"},
		{"leading and trailing whitespace", "  0.0.0.0:9191  ", "http://localhost:9191"},
		{"malformed no port", "not-an-address", "http://localhost:8080"},
		{"malformed empty port", "127.0.0.1:", "http://localhost:8080"},
		{"malformed non-numeric port", ":abc", "http://localhost:8080"},
		{"malformed port zero", ":0", "http://localhost:8080"},
		{"malformed negative port", ":-1", "http://localhost:8080"},
		{"malformed port out of range", ":65536", "http://localhost:8080"},
		{"malformed full url", "http://localhost:9090", "http://localhost:8080"},
		{"malformed unbracketed ipv6", "::1:8080", "http://localhost:8080"},
		{"malformed host with space", "bad host:8080", "http://localhost:8080"},
		{"malformed host with slash", "bad/host:8080", "http://localhost:8080"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := config.LocalBrowserURL(tc.addr); got != tc.want {
				t.Errorf("LocalBrowserURL(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}

func TestLocalBrowserURLFromEnvFile(t *testing.T) {
	unsetListenAddr := func() {
		t.Helper()
		t.Setenv("OBELO_LISTEN_ADDR", "")
		if err := os.Unsetenv("OBELO_LISTEN_ADDR"); err != nil {
			t.Fatalf("Unsetenv: %v", err)
		}
	}

	dir := t.TempDir()
	envPath := filepath.Join(dir, "obelo.env")
	if err := os.WriteFile(envPath, []byte("OBELO_LISTEN_ADDR=0.0.0.0:9191\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Reads from obelo.env when OBELO_LISTEN_ADDR is unset — without mutating process env.
	unsetListenAddr()
	if got := config.LocalBrowserURLFromEnvFile(envPath); got != "http://localhost:9191" {
		t.Errorf("LocalBrowserURLFromEnvFile(file) = %q, want %q", got, "http://localhost:9191")
	}
	if _, exists := os.LookupEnv("OBELO_LISTEN_ADDR"); exists {
		t.Errorf("LocalBrowserURLFromEnvFile mutated process env OBELO_LISTEN_ADDR")
	}

	// Process env wins over obelo.env.
	t.Setenv("OBELO_LISTEN_ADDR", "127.0.0.1:7777")
	if got := config.LocalBrowserURLFromEnvFile(envPath); got != "http://127.0.0.1:7777" {
		t.Errorf("LocalBrowserURLFromEnvFile(with process env) = %q, want %q", got, "http://127.0.0.1:7777")
	}

	// Explicit empty process env wins over obelo.env and yields the default URL.
	t.Setenv("OBELO_LISTEN_ADDR", "")
	if got := config.LocalBrowserURLFromEnvFile(envPath); got != "http://localhost:8080" {
		t.Errorf("LocalBrowserURLFromEnvFile(with empty process env) = %q, want %q", got, "http://localhost:8080")
	}

	// Missing or unreadable file falls back cleanly to default.
	unsetListenAddr()
	if got := config.LocalBrowserURLFromEnvFile(filepath.Join(dir, "missing.env")); got != "http://localhost:8080" {
		t.Errorf("LocalBrowserURLFromEnvFile(missing) = %q, want %q", got, "http://localhost:8080")
	}
	if got := config.LocalBrowserURLFromEnvFile(dir); got != "http://localhost:8080" {
		t.Errorf("LocalBrowserURLFromEnvFile(directory) = %q, want %q", got, "http://localhost:8080")
	}
}

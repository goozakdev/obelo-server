package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// traySingletonMutexName is the per-user Win32 named mutex used to ensure
	// only one obelo-tray.exe instance runs in a Windows user session.
	traySingletonMutexName = `Local\ObeloTraySingleton`

	// runRegistryPath is the per-user HKCU Run key for "Start at Login".
	runRegistryPath = `Software\Microsoft\Windows\CurrentVersion\Run`

	// runRegistryValueName is the value name under runRegistryPath.
	runRegistryValueName = "Obelo"

	// serverBinaryName is the sibling Obelo server executable launched by
	// obelo-tray.exe.
	serverBinaryName = "obelo.exe"
)

// trayPaths holds the standardized Windows Basic (system tray) filesystem
// layout under %LOCALAPPDATA%\Obelo plus the sibling obelo.exe binary path.
type trayPaths struct {
	baseDir   string
	dataDir   string
	envFile   string
	logDir    string
	logFile   string
	serverExe string
}

// resolveDefaultTrayPaths resolves trayPaths for the current user environment
// and executable path.
func resolveDefaultTrayPaths(exePath string) trayPaths {
	homeDir, _ := os.UserHomeDir()
	return resolveTrayPaths(os.Getenv("LOCALAPPDATA"), homeDir, exePath, filepath.Join, filepath.Dir)
}

// resolveTrayPaths derives the standardized Windows Basic (tray) paths from
// LOCALAPPDATA (falling back to <homeDir>\AppData\Local when unset) and the
// sibling obelo.exe next to exePath. join and dir are injected so Windows path
// construction can be unit-tested on any host OS.
func resolveTrayPaths(localAppData, homeDir, exePath string, join func(...string) string, dir func(string) string) trayPaths {
	root := strings.TrimSpace(localAppData)
	if root == "" {
		home := strings.TrimSpace(homeDir)
		if home != "" {
			root = join(home, "AppData", "Local")
		}
	}

	var baseDir string
	if root != "" {
		baseDir = join(root, "Obelo")
	} else {
		baseDir = "Obelo"
	}

	logDir := join(baseDir, "logs")
	exeDir := ""
	if trimmedExe := strings.TrimSpace(exePath); trimmedExe != "" {
		exeDir = dir(trimmedExe)
	}
	serverExe := serverBinaryName
	if exeDir != "" && exeDir != "." {
		serverExe = join(exeDir, serverBinaryName)
	}

	return trayPaths{
		baseDir:   baseDir,
		dataDir:   join(baseDir, "data"),
		envFile:   join(baseDir, "obelo.env"),
		logDir:    logDir,
		logFile:   join(logDir, "obelo.log"),
		serverExe: serverExe,
	}
}

// ensureTrayDirs creates the base, data, and logs directories if they do not
// already exist.
func ensureTrayDirs(paths trayPaths) error {
	for _, d := range []string{paths.baseDir, paths.dataDir, paths.logDir} {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("creating directory %q: %w", d, err)
		}
	}
	return nil
}

// starterEnvFileContent builds the commented starter obelo.env written on first
// launch when no obelo.env exists yet. Uses CRLF line endings so Windows
// Notepad displays it cleanly; every line is a comment or blank line so
// Obelo's built-in defaults remain active until the user uncomments a setting.
func starterEnvFileContent(dataDir string) string {
	displayDataDir := dataDir
	if strings.TrimSpace(displayDataDir) == "" {
		displayDataDir = `%LOCALAPPDATA%\Obelo\data`
	}
	lines := []string{
		"# Obelo Media Server configuration (Windows Basic / System Tray)",
		"#",
		"# All settings are commented out by default so Obelo's built-in defaults apply.",
		"# Uncomment and edit any lines you need, then click \"Restart Server\" in the",
		"# Obelo system tray menu to apply your changes.",
		"#",
		"# Full reference: https://github.com/goozakdev/obelo-server#configuration",
		"",
		"# --- Network & storage ---",
		"",
		"# HTTP listen address (host:port).",
		"#OBELO_LISTEN_ADDR=:8080",
		"",
		"# Writable data directory (SQLite database, artwork/subtitle caches, transcode",
		"# scratch). Defaults to the path below when launched from the system tray.",
		"#OBELO_DATA_DIR=" + displayDataDir,
		"",
		"# Comma-separated proxy IPs/CIDRs whose X-Forwarded-* headers are trusted.",
		"# Leave unset unless running behind a reverse proxy you control.",
		"#OBELO_TRUSTED_PROXIES=127.0.0.1/32",
		"",
		"# LAN discovery (mDNS / Bonjour) overrides. Auto-detected by default.",
		"#OBELO_ADVERTISE_IP=",
		"#OBELO_MDNS_INTERFACE=",
		"",
		"# --- Scanning & transcoding ---",
		"",
		"# Scheduled incremental library scan cadence (0 disables).",
		"#OBELO_SCAN_INTERVAL=1h",
		"",
		"# Hardware transcoding backend: auto, off, nvenc, qsv, or amf.",
		"#OBELO_HARDWARE_ACCEL=auto",
		"",
		"# Maximum simultaneous transcodes (0 = unlimited).",
		"#OBELO_MAX_CONCURRENT_TRANSCODES=3",
		"",
		"# --- Native HTTPS / TLS (optional, runs alongside plain HTTP) ---",
		"",
		"# TLS mode: off, acme (automatic Let's Encrypt via TLS-ALPN-01), or files.",
		"#OBELO_TLS_MODE=off",
		"#OBELO_TLS_LISTEN_ADDR=:8443",
		"",
	}
	return strings.Join(lines, "\r\n")
}

// ensureStarterEnvFile atomically creates a commented starter obelo.env at
// envFilePath if and only if no file already exists there (O_CREATE|O_EXCL).
// It never overwrites an existing configuration file.
func ensureStarterEnvFile(envFilePath, dataDir string) (created bool, err error) {
	if strings.TrimSpace(envFilePath) == "" {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(envFilePath), 0o755); err != nil {
		return false, fmt.Errorf("creating env file directory for %q: %w", envFilePath, err)
	}

	f, err := os.OpenFile(envFilePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("creating starter env file %q: %w", envFilePath, err)
	}

	content := starterEnvFileContent(dataDir)
	_, writeErr := f.WriteString(content)
	closeErr := f.Close()
	if writeErr != nil {
		return false, fmt.Errorf("writing starter env file %q: %w", envFilePath, writeErr)
	}
	if closeErr != nil {
		return false, fmt.Errorf("closing starter env file %q: %w", envFilePath, closeErr)
	}
	return true, nil
}

// formatRunRegistryValue formats an executable path for the HKCU\...\Run
// registry value by wrapping it in double quotes (idempotently) so paths with
// spaces launch reliably at login.
func formatRunRegistryValue(exePath string) string {
	trimmed := strings.TrimSpace(exePath)
	trimmed = strings.Trim(trimmed, `"`)
	if trimmed == "" {
		return ""
	}
	return `"` + trimmed + `"`
}

// isRunRegistryValueMatching reports whether an existing HKCU\...\Run value
// refers to exePath (ignoring surrounding quotes, slash style, and Windows
// case differences).
func isRunRegistryValueMatching(currentVal, exePath string) bool {
	got := normalizeWindowsPath(currentVal)
	want := normalizeWindowsPath(exePath)
	if got == "" || want == "" {
		return false
	}
	return strings.EqualFold(got, want)
}

func normalizeWindowsPath(p string) string {
	s := strings.TrimSpace(p)
	s = strings.Trim(s, `"`)
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", `\`)
	return s
}

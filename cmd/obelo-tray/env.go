package main

import (
	"net/url"
	"os"
	"strings"

	"github.com/goozakdev/obelo-server/internal/config"
)

const (
	// shutdownEventEnvVar must match cmd/obelo/service.go's shutdownEventEnvVar.
	shutdownEventEnvVar = "OBELO_SHUTDOWN_EVENT"
	dataDirEnvVar       = "OBELO_DATA_DIR"
)

// buildServerEnv builds the child process environment for obelo.exe starting
// from baseEnv (typically os.Environ()), applying Windows tray defaults with
// the exact same precedence as cmd/obelo/service.go:
//
//   - Explicit process OBELO_ENV_FILE wins; otherwise OBELO_ENV_FILE is set to
//     paths.envFile.
//   - Explicit process OBELO_DATA_DIR wins; otherwise, if the effective
//     obelo.env does NOT define OBELO_DATA_DIR (and is readable), OBELO_DATA_DIR
//     is defaulted to paths.dataDir. If obelo.env is unreadable, OBELO_DATA_DIR
//     is left unset so obelo.exe fails loudly during loadConfig().
//   - OBELO_SHUTDOWN_EVENT is always set to shutdownEventName when non-empty,
//     replacing any inherited value so the child listens to this supervisor's
//     event handle.
func buildServerEnv(baseEnv []string, paths trayPaths, shutdownEventName string) []string {
	env := make([]string, len(baseEnv))
	copy(env, baseEnv)

	effectiveEnvFile, hasEnvFile := lookupEnvSlice(env, config.EnvFileVar)
	if !hasEnvFile {
		effectiveEnvFile = paths.envFile
		env = setEnvSlice(env, config.EnvFileVar, effectiveEnvFile)
	}

	if _, hasDataDir := lookupEnvSlice(env, dataDirEnvVar); !hasDataDir {
		envVals, err := config.ReadEnvFile(effectiveEnvFile)
		if err == nil {
			if _, inEnvFile := envVals[dataDirEnvVar]; !inEnvFile {
				env = setEnvSlice(env, dataDirEnvVar, paths.dataDir)
			}
		}
	}

	if name := strings.TrimSpace(shutdownEventName); name != "" {
		env = setEnvSlice(env, shutdownEventEnvVar, name)
	}

	return env
}

// resolveBrowserURL resolves the clickable local browser URL freshly from the
// active process environment and obelo.env file.
func resolveBrowserURL(paths trayPaths) string {
	envFile := paths.envFile
	if v, exists := os.LookupEnv(config.EnvFileVar); exists {
		envFile = v
	}
	return config.LocalBrowserURLFromEnvFile(envFile)
}

// displayHostPort extracts the "host:port" portion of a browser URL (such as
// "http://localhost:8080" -> "localhost:8080") for compact menu and tooltip
// status labels.
func displayHostPort(browserURL string) string {
	u, err := url.Parse(strings.TrimSpace(browserURL))
	if err == nil && u.Host != "" {
		return u.Host
	}
	return "localhost:8080"
}

// lookupEnvSlice looks up key in an os.Environ-style slice using Windows
// case-insensitive environment variable name matching.
func lookupEnvSlice(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// setEnvSlice sets key=val in an os.Environ-style slice, replacing any
// existing case-insensitive match(es) so duplicate Windows env entries are
// never passed to CreateProcessW.
func setEnvSlice(env []string, key, val string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, key+"="+val)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, key+"="+val)
	}
	return out
}

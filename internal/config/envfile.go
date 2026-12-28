package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"sort"
	"strings"
)

// EnvFileVar is the environment variable naming an optional KEY=VALUE file
// applied at startup before FromEnv reads process configuration.
//
// When OBELO_ENV_FILE is unset or empty, no file is read and server startup is
// unchanged (Docker, bare CLI, and tests). When set, explicit process
// environment variables always win over the file, and the file wins over
// Defaults().
//
// The server binary never guesses a config file path on its own — each OS
// package or launcher passes OBELO_ENV_FILE explicitly so multiple installs
// cannot silently cross-read each other's settings. The standardized installed
// paths across packaging targets are:
//
//   - Linux (systemd):            /etc/obelo/obelo.env
//     (data dir: /var/lib/obelo)
//   - Windows Basic (tray):       %LOCALAPPDATA%\Obelo\obelo.env
//     (data dir: %LOCALAPPDATA%\Obelo\data)
//   - Windows Advanced (service): %ProgramData%\Obelo\obelo.env
//     (data dir: %ProgramData%\Obelo\data)
//   - macOS (.app):               ~/Library/Application Support/Obelo/obelo.env
//     (data dir: ~/Library/Application Support/Obelo/data)
//   - macOS (Homebrew):           $(brew --prefix)/etc/obelo/obelo.env
//     (data dir: $(brew --prefix)/var/obelo)
const EnvFileVar = "OBELO_ENV_FILE"

// envFileMaxLineBytes caps a single line read from obelo.env. The standard
// bufio.Scanner 64 KiB limit is already generous for env files; raising it to
// 1 MiB avoids surprising failures on long comma-separated lists.
const envFileMaxLineBytes = 1024 * 1024

// ParseEnvFile parses KEY=VALUE pairs from r without touching the filesystem or
// process environment.
//
// Syntax rules:
//   - A leading UTF-8 BOM (EF BB BF) on the first line and Windows CRLF line
//     endings are tolerated so files edited in Notepad work cleanly.
//   - Blank lines and comment lines (first non-whitespace character is '#') are
//     ignored.
//   - An optional leading "export " (or "export\t") prefix before the key is
//     stripped.
//   - Keys are trimmed of surrounding whitespace; keys containing whitespace or
//     '#' are treated as malformed.
//   - Values may be unquoted, single-quoted ('...'), or double-quoted ("..."):
//   - Unquoted values are trimmed of leading/trailing whitespace. An inline
//     comment starts at '#' preceded by whitespace (' ' or '\t'); a '#'
//     immediately following a non-whitespace character (e.g. a token or URL
//     fragment) is preserved as part of the value.
//   - Single-quoted values are completely literal (no escape sequences, and
//     internal '#' and whitespace are preserved).
//   - Double-quoted values preserve internal '#' and whitespace, and unescape
//     only \" and \\. Other backslash sequences (such as \n or \t) are kept
//     verbatim so Windows paths like "C:\Users\nick\temp" are never corrupted
//     into control characters; no OBELO_* setting is multiline.
//   - Quoted values may be followed by whitespace and an optional '# ...'
//     trailing comment.
//   - Duplicate keys in the same file follow last-write-wins semantics.
//   - Malformed lines (missing '=', empty/invalid key, unclosed quote, or
//     non-comment text after a closing quote) are logged with source and line
//     number and skipped rather than halting boot.
func ParseEnvFile(r io.Reader) (map[string]string, error) {
	return parseEnvFile(r, "<env>")
}

// ReadEnvFile reads and parses a KEY=VALUE file at path without modifying the
// process environment. Callers that only need to inspect configured values
// (such as a tray helper resolving the browser URL) should call ReadEnvFile
// rather than ApplyEnvFile.
//
// An empty path or a missing file (os.ErrNotExist) is silently tolerated and
// returns (nil, nil): service wrappers and launchers pass OBELO_ENV_FILE
// unconditionally so operators can create or remove obelo.env at any time
// without editing service definitions. Other open or read errors (for example,
// permission denied or a directory path) return a wrapped error naming path —
// silently ignoring an unreadable config file could boot the server against the
// wrong OBELO_DATA_DIR and create a fresh empty database.
func ReadEnvFile(path string) (map[string]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("config: opening env file %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	vals, err := parseEnvFile(f, path)
	if err != nil {
		return nil, fmt.Errorf("config: reading env file %q: %w", path, err)
	}
	return vals, nil
}

// ApplyEnvFile reads path via ReadEnvFile and sets each parsed key into the
// process environment ONLY when that key is not already present (checked with
// os.LookupEnv). Explicit process environment variables — including ones set to
// the empty string — therefore always take precedence over obelo.env, and
// obelo.env takes precedence over Defaults().
//
// Missing files and empty paths are a no-op returning nil; unreadable files
// return an error.
func ApplyEnvFile(path string) error {
	vals, err := ReadEnvFile(path)
	if err != nil || len(vals) == 0 {
		return err
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		if _, exists := os.LookupEnv(k); exists {
			continue
		}
		if err := os.Setenv(k, vals[k]); err != nil {
			return fmt.Errorf("config: setting %s from env file %q: %w", k, path, err)
		}
	}
	return nil
}

func parseEnvFile(r io.Reader, source string) (map[string]string, error) {
	vals := make(map[string]string)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 4096), envFileMaxLineBytes)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		if lineNum == 1 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		}

		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		rest := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(rest, "export ") || strings.HasPrefix(rest, "export\t") {
			rest = strings.TrimLeft(rest[len("export"):], " \t")
		}

		rawKey, rawVal, hasEq := strings.Cut(rest, "=")
		if !hasEq {
			log.Printf("obelo: %s:%d: ignoring malformed env line (missing '=')", source, lineNum)
			continue
		}

		key := strings.TrimSpace(rawKey)
		if key == "" {
			log.Printf("obelo: %s:%d: ignoring malformed env line (empty key)", source, lineNum)
			continue
		}
		if strings.ContainsAny(key, " \t#") {
			log.Printf("obelo: %s:%d: ignoring malformed env line (invalid key %q)", source, lineNum, key)
			continue
		}

		val, reason := parseEnvValue(rawVal)
		if reason != "" {
			log.Printf("obelo: %s:%d: ignoring malformed env line for %s (%s)", source, lineNum, key, reason)
			continue
		}
		vals[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return vals, nil
}

// parseEnvValue extracts the value portion to the right of '='. On syntax error
// (unclosed quote or unexpected trailing characters after a closing quote) it
// returns a non-empty reason string for the caller's warning log.
func parseEnvValue(raw string) (string, string) {
	val := strings.TrimLeft(raw, " \t")
	if val == "" {
		return "", ""
	}

	switch val[0] {
	case '\'':
		return parseSingleQuotedValue(val)
	case '"':
		return parseDoubleQuotedValue(val)
	default:
		return parseUnquotedValue(raw), ""
	}
}

func parseSingleQuotedValue(val string) (string, string) {
	endIdx := strings.IndexByte(val[1:], '\'')
	if endIdx < 0 {
		return "", "unclosed single quote"
	}
	endIdx++ // offset for the leading quote
	if trailing := strings.TrimSpace(val[endIdx+1:]); trailing != "" && !strings.HasPrefix(trailing, "#") {
		return "", "unexpected trailing text after closing single quote"
	}
	return val[1:endIdx], ""
}

func parseDoubleQuotedValue(val string) (string, string) {
	var b strings.Builder
	closed := false
	endIdx := 0
	for i := 1; i < len(val); i++ {
		ch := val[i]
		if ch == '\\' && i+1 < len(val) {
			next := val[i+1]
			if next == '"' || next == '\\' {
				b.WriteByte(next)
				i++
				continue
			}
			// Preserve other backslash sequences literally so quoted Windows
			// paths like "C:\Users\nick\temp" are never rewritten into newlines
			// or tabs.
			b.WriteByte('\\')
			b.WriteByte(next)
			i++
			continue
		}
		if ch == '"' {
			closed = true
			endIdx = i
			break
		}
		b.WriteByte(ch)
	}
	if !closed {
		return "", "unclosed double quote"
	}
	if trailing := strings.TrimSpace(val[endIdx+1:]); trailing != "" && !strings.HasPrefix(trailing, "#") {
		return "", "unexpected trailing text after closing double quote"
	}
	return b.String(), ""
}

func parseUnquotedValue(raw string) string {
	// Strip an inline comment starting at '#' preceded by whitespace (' ' or
	// '\t'). Checking against raw (before trimming leading spaces) ensures
	// "KEY= # comment" yields "" while "KEY=foo#bar" keeps "#bar".
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i > 0 && (raw[i-1] == ' ' || raw[i-1] == '\t') {
			raw = raw[:i]
			break
		}
	}
	return strings.TrimSpace(raw)
}

package config

import (
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// LocalBrowserURL converts an OBELO_LISTEN_ADDR value into a clickable HTTP URL
// suitable for opening the local web UI in a browser (for example from a system
// tray menu, desktop launcher, or installer completion screen).
//
// Mapping rules:
//   - Empty address uses Defaults().ListenAddr (":8080") -> "http://localhost:8080".
//   - Wildcard hosts ("", "0.0.0.0", "::", "*", and any unspecified IP) map to
//     "localhost" with the configured port (e.g. "0.0.0.0:9090" -> "http://localhost:9090").
//   - Explicit loopback or interface addresses are preserved as written (with
//     brackets for IPv6), e.g. "127.0.0.1:9000" -> "http://127.0.0.1:9000",
//     "[::1]:9000" -> "http://[::1]:9000", "192.168.1.50:8080" ->
//     "http://192.168.1.50:8080". Keeping explicit loopback families intact
//     avoids breaking browsers when "localhost" resolves to the other IP family.
//   - Malformed addresses or out-of-range ports fall back gracefully to the
//     default local URL ("http://localhost:8080").
func LocalBrowserURL(listenAddr string) string {
	fallback := defaultLocalBrowserURL()

	addr := strings.TrimSpace(listenAddr)
	if addr == "" {
		return fallback
	}

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fallback
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fallback
	}

	host = strings.TrimSpace(host)
	switch {
	case host == "", host == "*":
		host = "localhost"
	default:
		if ip, ipErr := netip.ParseAddr(host); ipErr == nil {
			if ip.IsUnspecified() || ip.Unmap().IsUnspecified() {
				host = "localhost"
			}
		} else if strings.ContainsAny(host, " \t/\\?#") {
			return fallback
		}
	}

	return "http://" + net.JoinHostPort(host, strconv.Itoa(p))
}

// LocalBrowserURLFromEnvFile resolves the clickable local browser URL using the
// same precedence as server startup — explicit process OBELO_LISTEN_ADDR wins
// over envFilePath, which wins over Defaults().ListenAddr — without mutating
// the caller's process environment. If envFilePath is empty, missing, or
// unreadable, it falls back to the default local URL.
func LocalBrowserURLFromEnvFile(envFilePath string) string {
	if v, exists := os.LookupEnv("OBELO_LISTEN_ADDR"); exists {
		return LocalBrowserURL(v)
	}
	vals, err := ReadEnvFile(envFilePath)
	if err != nil {
		return defaultLocalBrowserURL()
	}
	return LocalBrowserURL(vals["OBELO_LISTEN_ADDR"])
}

func defaultLocalBrowserURL() string {
	_, port, err := net.SplitHostPort(Defaults().ListenAddr)
	if err != nil || port == "" {
		port = "8080"
	}
	return "http://" + net.JoinHostPort("localhost", port)
}

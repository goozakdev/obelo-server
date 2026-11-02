package api

import (
	"net/http"
	"testing"
)

// TestResolveOriginLocal pins the locality rule behind the claim-token waiver
// (ADR-0072): a private-looking peer is NOT local when it is a proxy hiding the
// real client behind a forwarding header we are not allowed to read.
func TestResolveOriginLocal(t *testing.T) {
	t.Parallel()
	xff := func(v string) http.Header { return http.Header{"X-Forwarded-For": {v}} }
	tests := []struct {
		name    string
		peer    string
		trusted []string
		header  http.Header
		want    bool
	}{
		{"loopback v4", "127.0.0.1:1", nil, nil, true},
		{"loopback v6", "[::1]:1", nil, nil, true},
		{"rfc1918", "192.168.1.20:1", nil, nil, true},
		{"v6 ula", "[fd12:3456::1]:1", nil, nil, true},
		{"link local", "169.254.3.4:1", nil, nil, true},
		{"tailnet cgnat", "100.101.102.103:1", nil, nil, true},
		{"public", "8.8.8.8:1", nil, nil, false},
		{"untrusted peer with XFF", "127.0.0.1:1", nil, xff("8.8.8.8"), false},
		{"untrusted peer with XFF naming a LAN host", "127.0.0.1:1", nil, xff("192.168.1.5"), false},
		{"untrusted peer with X-Real-IP", "127.0.0.1:1", nil, http.Header{"X-Real-Ip": {"192.168.1.5"}}, false},
		{"untrusted peer with Forwarded", "127.0.0.1:1", nil, http.Header{"Forwarded": {"for=192.168.1.5"}}, false},
		{"trusted proxy forwarding public", "127.0.0.1:1", []string{"127.0.0.1/32"}, xff("8.8.8.8"), false},
		{"trusted proxy forwarding LAN", "127.0.0.1:1", []string{"127.0.0.1/32"}, xff("192.168.1.5"), true},
		{"trusted proxy forwarding v6 ula", "127.0.0.1:1", []string{"127.0.0.1/32"}, xff("fd00::5"), true},
		{"trusted proxy, garbage XFF", "127.0.0.1:1", []string{"127.0.0.1/32"}, xff("unknown"), false},
		{"trusted proxy, no header", "127.0.0.1:1", []string{"127.0.0.1/32"}, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := resolveOrigin(requestFrom(tc.peer, tc.header), prefixes(t, tc.trusted...)).Local
			if got != tc.want {
				t.Errorf("Local = %v, want %v", got, tc.want)
			}
		})
	}
}

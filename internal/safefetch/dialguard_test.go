package safefetch

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestCheckDialedAddress: the dial-time judgment is IsBlockedAddress applied to the
// address being connected to, with a name or garbage refused (fail closed).
func TestCheckDialedAddress(t *testing.T) {
	for _, tc := range []struct {
		addr    string
		wantErr bool
	}{
		{"93.184.216.34:443", false},
		{"[2606:2800:220:1:248:1893:25c8:1946]:443", false},
		{"127.0.0.1:80", true},
		{"[::1]:80", true},
		{"10.0.0.5:80", true},
		{"192.168.1.1:8080", true},
		{"169.254.169.254:80", true},
		{"100.64.0.1:80", true},
		{"0.0.0.0:80", true},
		{"240.0.0.1:80", true},
		{"example.com:80", true},
		{"no-port", true},
	} {
		err := CheckDialedAddress("tcp", tc.addr, nil)
		if (err != nil) != tc.wantErr || (err != nil && !errors.Is(err, ErrDialRefused)) {
			t.Errorf("CheckDialedAddress(%q) = %v, wantErr %v", tc.addr, err, tc.wantErr)
		}
	}
}

// TestDialGuardedClientRefusesTheFirstHop: a URL naming a loopback server is
// refused at the dial, so the server is never asked; the operator's own host:port
// is the one exemption, and only at exactly that port.
func TestDialGuardedClientRefusesTheFirstHop(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte("internal"))
	}))
	defer srv.Close()

	_, err := DialGuardedClient(5*time.Second, nil).Get(srv.URL)
	if !errors.Is(err, ErrDialRefused) {
		t.Fatalf("first hop onto loopback: err = %v, want ErrDialRefused", err)
	}
	if hits != 0 {
		t.Fatalf("the internal server was asked %d times, want 0", hits)
	}

	exempt := &OperatorAddrs{}
	exempt.Add(srv.URL)
	resp, err := DialGuardedClient(5*time.Second, exempt).Get(srv.URL)
	if err != nil {
		t.Fatalf("the operator's own host:port was refused: %v", err)
	}
	_ = resp.Body.Close()

	// Same host, another port: not the operator's address.
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer other.Close()
	if _, err := DialGuardedClient(5*time.Second, exempt).Get(other.URL); !errors.Is(err, ErrDialRefused) {
		t.Fatalf("the same host on another port: err = %v, want ErrDialRefused", err)
	}
}

func TestOperatorAddrs(t *testing.T) {
	var o *OperatorAddrs
	if o.Has("127.0.0.1:80") {
		t.Error("a nil set exempted something")
	}
	o = &OperatorAddrs{}
	o.Add("http://Mirror.lan/img", "https://cdn.lan:8443/x", "not a url", "")
	for addr, want := range map[string]bool{
		"mirror.lan:80": true, "cdn.lan:8443": true, "cdn.lan:443": false, "other.lan:80": false,
	} {
		if got := o.Has(addr); got != want {
			t.Errorf("Has(%q) = %v, want %v", addr, got, want)
		}
	}
}

// TestAddrOfURLUsesTheSchemesRealDefaultPort: a proxy URL's host:port is what the
// transport dials, so a SOCKS proxy given without a port is on 1080, not 80.
func TestAddrOfURLUsesTheSchemesRealDefaultPort(t *testing.T) {
	for raw, want := range map[string]string{
		"http://Host.example/x":   "host.example:80",
		"https://host.example/x":  "host.example:443",
		"socks5://proxy.lan":      "proxy.lan:1080",
		"socks5h://proxy.lan":     "proxy.lan:1080",
		"socks5://proxy.lan:9050": "proxy.lan:9050",
		"http://[::1]/":           "[::1]:80",
		"socks5://[fd00::2]":      "[fd00::2]:1080",
		"not a url":               "",
		"http:///no-host":         "",
	} {
		if got := AddrOfURL(raw); got != want {
			t.Errorf("AddrOfURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

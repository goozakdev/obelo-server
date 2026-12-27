package discovery

import (
	"io"
	"log"
	"net"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/server"
)

func TestParseListenAddr(t *testing.T) {
	// Advertising the wrong port or ignoring a loopback/specific bind host
	// yields a server that is discoverable and unreachable — strictly worse
	// than not being discoverable. So parse both host and port, never guess.
	cases := []struct {
		addr     string
		wantPort int
		wantKind listenKind
		wantIP   string
	}{
		// Wildcard binds: all local interfaces accept connections.
		{addr: ":8080", wantPort: 8080, wantKind: listenWildcard},
		{addr: "  :8080  ", wantPort: 8080, wantKind: listenWildcard},
		{addr: "0.0.0.0:8099", wantPort: 8099, wantKind: listenWildcard},
		{addr: "[::]:8080", wantPort: 8080, wantKind: listenWildcard},
		{addr: "[::ffff:0.0.0.0]:8080", wantPort: 8080, wantKind: listenWildcard},
		{addr: "media.lan:8080", wantPort: 8080, wantKind: listenWildcard},

		// Loopback and link-local binds: unreachable from other hosts on the LAN.
		{addr: "127.0.0.1:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "127.0.1.1:18080", wantPort: 18080, wantKind: listenUnreachable},
		{addr: "[::1]:9000", wantPort: 9000, wantKind: listenUnreachable},
		{addr: "[::ffff:127.0.0.1]:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "localhost:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "LOCALHOST:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "localhost.:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "obelo.localhost:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "169.254.7.7:8080", wantPort: 8080, wantKind: listenUnreachable},
		{addr: "[fe80::1%en0]:8080", wantPort: 8080, wantKind: listenUnreachable},

		// Specific LAN/global binds: only the bound IP is listening.
		{addr: "192.168.1.50:8080", wantPort: 8080, wantKind: listenSpecific, wantIP: "192.168.1.50"},
		{addr: "10.0.0.5:8099", wantPort: 8099, wantKind: listenSpecific, wantIP: "10.0.0.5"},
		{addr: "[fd00::1]:8080", wantPort: 8080, wantKind: listenSpecific, wantIP: "fd00::1"},
		{addr: "[2001:db8::1]:8080", wantPort: 8080, wantKind: listenSpecific, wantIP: "2001:db8::1"},
		{addr: "[::ffff:192.168.1.50]:8080", wantPort: 8080, wantKind: listenSpecific, wantIP: "192.168.1.50"},
	}

	for _, tc := range cases {
		got, err := parseListenAddr(tc.addr)
		if err != nil {
			t.Errorf("parseListenAddr(%q) errored: %v", tc.addr, err)
			continue
		}
		if got.port != tc.wantPort {
			t.Errorf("parseListenAddr(%q).port = %d, want %d", tc.addr, got.port, tc.wantPort)
		}
		if got.kind != tc.wantKind {
			t.Errorf("parseListenAddr(%q).kind = %v, want %v", tc.addr, got.kind, tc.wantKind)
		}
		if tc.wantIP == "" {
			if got.ip != nil {
				t.Errorf("parseListenAddr(%q).ip = %v, want nil", tc.addr, got.ip)
			}
		} else {
			if got.ip == nil || got.ip.String() != tc.wantIP {
				t.Errorf("parseListenAddr(%q).ip = %v, want %s", tc.addr, got.ip, tc.wantIP)
			}
		}
	}

	for _, addr := range []string{"", "8080", "0.0.0.0", ":", ":0", ":notaport", ":99999"} {
		if got, err := parseListenAddr(addr); err == nil {
			t.Errorf("parseListenAddr(%q) = %+v, want an error", addr, got)
		}
	}
}

func TestResolveAdvertisedIPs(t *testing.T) {
	discoveredLAN := ipsOf(t, "192.168.1.10", "10.0.0.2")

	t.Run("wildcard discovers interface IPs", func(t *testing.T) {
		for _, addr := range []string{":8080", "0.0.0.0:8080", "[::]:8080"} {
			target, err := parseListenAddr(addr)
			if err != nil {
				t.Fatalf("parseListenAddr(%q): %v", addr, err)
			}
			called := false
			got, err := resolveAdvertisedIPs(target, nil, func() ([]net.IP, error) {
				called = true
				return discoveredLAN, nil
			})
			if err != nil {
				t.Fatalf("resolveAdvertisedIPs(%q) errored: %v", addr, err)
			}
			if !called {
				t.Errorf("resolveAdvertisedIPs(%q) did not invoke interface discovery", addr)
			}
			if want := "192.168.1.10,10.0.0.2"; strings.Join(strsOf(got), ",") != want {
				t.Errorf("resolveAdvertisedIPs(%q) = %v, want %s", addr, strsOf(got), want)
			}
		}
	})

	t.Run("wildcard with explicit opts.IPs skips discovery", func(t *testing.T) {
		target, err := parseListenAddr(":8080")
		if err != nil {
			t.Fatalf("parseListenAddr: %v", err)
		}
		got, err := resolveAdvertisedIPs(target, []string{"192.168.1.99"}, func() ([]net.IP, error) {
			t.Fatal("discover should not be called when opts.IPs is set")
			return nil, nil
		})
		if err != nil {
			t.Fatalf("resolveAdvertisedIPs errored: %v", err)
		}
		if want := "192.168.1.99"; strings.Join(strsOf(got), ",") != want {
			t.Errorf("resolveAdvertisedIPs = %v, want %s", strsOf(got), want)
		}
	})

	t.Run("loopback without opts.IPs skips advertisement", func(t *testing.T) {
		for _, addr := range []string{
			"127.0.0.1:18080",
			"127.0.0.2:18080",
			"[::1]:18080",
			"[::ffff:127.0.0.1]:18080",
			"localhost:18080",
			"LOCALHOST.:18080",
			"obelo.localhost:18080",
			"169.254.1.2:18080",
			"[fe80::1%en0]:18080",
		} {
			target, err := parseListenAddr(addr)
			if err != nil {
				t.Fatalf("parseListenAddr(%q): %v", addr, err)
			}
			got, err := resolveAdvertisedIPs(target, nil, func() ([]net.IP, error) {
				t.Fatalf("discover should not be called for unreachable bind %q", addr)
				return nil, nil
			})
			if err != nil {
				t.Errorf("resolveAdvertisedIPs(%q) errored: %v", addr, err)
			}
			if got != nil {
				t.Errorf("resolveAdvertisedIPs(%q) = %v, want nil (skip advertising)", addr, strsOf(got))
			}
		}
	})

	t.Run("loopback with explicit opts.IPs honours override", func(t *testing.T) {
		for _, addr := range []string{"127.0.0.1:18080", "[::1]:18080", "localhost:18080"} {
			target, err := parseListenAddr(addr)
			if err != nil {
				t.Fatalf("parseListenAddr(%q): %v", addr, err)
			}
			got, err := resolveAdvertisedIPs(target, []string{"192.168.1.50", "fd00::1"}, func() ([]net.IP, error) {
				t.Fatalf("discover should not be called when opts.IPs is set")
				return nil, nil
			})
			if err != nil {
				t.Fatalf("resolveAdvertisedIPs(%q) errored: %v", addr, err)
			}
			if want := "192.168.1.50,fd00::1"; strings.Join(strsOf(got), ",") != want {
				t.Errorf("resolveAdvertisedIPs(%q) = %v, want %s", addr, strsOf(got), want)
			}
		}
	})

	t.Run("loopback with malformed opts.IPs fails loudly", func(t *testing.T) {
		target, err := parseListenAddr("127.0.0.1:18080")
		if err != nil {
			t.Fatalf("parseListenAddr: %v", err)
		}
		if _, err := resolveAdvertisedIPs(target, []string{"not-an-ip"}, func() ([]net.IP, error) {
			t.Fatal("discover should not be called when opts.IPs is set")
			return nil, nil
		}); err == nil {
			t.Fatal("resolveAdvertisedIPs accepted malformed opts.IPs on loopback")
		}
	})

	t.Run("specific LAN IP advertises only that bound IP", func(t *testing.T) {
		cases := map[string]string{
			"192.168.1.50:8080":          "192.168.1.50",
			"[fd00::1]:8080":             "fd00::1",
			"[::ffff:192.168.1.50]:8080": "192.168.1.50",
		}
		for addr, want := range cases {
			target, err := parseListenAddr(addr)
			if err != nil {
				t.Fatalf("parseListenAddr(%q): %v", addr, err)
			}
			got, err := resolveAdvertisedIPs(target, nil, func() ([]net.IP, error) {
				t.Fatalf("discover should not be called for specific bind %q", addr)
				return discoveredLAN, nil
			})
			if err != nil {
				t.Fatalf("resolveAdvertisedIPs(%q) errored: %v", addr, err)
			}
			if strings.Join(strsOf(got), ",") != want {
				t.Errorf("resolveAdvertisedIPs(%q) = %v, want [%s]", addr, strsOf(got), want)
			}
		}
	})

	t.Run("specific LAN IP with explicit opts.IPs honours override", func(t *testing.T) {
		target, err := parseListenAddr("192.168.1.50:8080")
		if err != nil {
			t.Fatalf("parseListenAddr: %v", err)
		}
		got, err := resolveAdvertisedIPs(target, []string{"10.0.0.9"}, func() ([]net.IP, error) {
			t.Fatal("discover should not be called when opts.IPs is set")
			return nil, nil
		})
		if err != nil {
			t.Fatalf("resolveAdvertisedIPs errored: %v", err)
		}
		if want := "10.0.0.9"; strings.Join(strsOf(got), ",") != want {
			t.Errorf("resolveAdvertisedIPs = %v, want %s", strsOf(got), want)
		}
	})
}

func TestAdvertiseSkipsLoopback(t *testing.T) {
	id := server.Identity{ID: "00000000-0000-0000-0000-000000000001", Name: "Test"}

	for _, addr := range []string{
		"127.0.0.1:18080",
		"127.0.0.2:18080",
		"[::1]:18080",
		"[::ffff:127.0.0.1]:18080",
		"localhost:18080",
		"LOCALHOST.:18080",
		"obelo.localhost:18080",
		"169.254.1.2:18080",
		"[fe80::1%en0]:18080",
	} {
		adv, err := Advertise(id, addr, Options{})
		if err != nil {
			t.Errorf("Advertise(%q) returned error %v, want nil", addr, err)
		}
		if adv != nil {
			_ = adv.Close()
			t.Errorf("Advertise(%q) returned %+v, want nil (no responder started)", addr, adv)
		}
		// Nil *Advertiser must remain a safe no-op closer.
		if err := adv.Close(); err != nil {
			t.Errorf("nil Advertiser.Close() for %q returned %v, want nil", addr, err)
		}
	}

	// Skipping loopback happens before interface resolution, so an unset or
	// unrelated interface name does not turn a clean skip into an error.
	adv, err := Advertise(id, "127.0.0.1:18080", Options{Interface: "nonexistent-iface-0"})
	if err != nil || adv != nil {
		if adv != nil {
			_ = adv.Close()
		}
		t.Fatalf("Advertise(loopback, nonexistent iface) = (%v, %v), want (nil, nil)", adv, err)
	}

	// Explicit opts.IPs on loopback is still validated rather than silently
	// skipped, so an operator typo surfaces in the boot log.
	if adv, err := Advertise(id, "127.0.0.1:18080", Options{IPs: []string{"not-an-ip"}}); err == nil {
		if adv != nil {
			_ = adv.Close()
		}
		t.Fatal("Advertise(loopback, malformed opts.IPs) succeeded, want error")
	}
}

func TestInstanceNameEscapesDots(t *testing.T) {
	// The instance name is assembled into <instance>.<service>.<domain>, so a raw
	// dot splits the label and produces a malformed record.
	got := instanceName("living.room")
	if strings.Contains(got, ".") {
		t.Fatalf("instanceName(%q) = %q, still contains a dot", "living.room", got)
	}
}

func TestInstanceNameNeverEmpty(t *testing.T) {
	for _, in := range []string{"", "   ", ".", "..."} {
		if got := instanceName(in); got == "" {
			t.Errorf("instanceName(%q) = %q, want a fallback", in, got)
		}
	}
}

func TestInstanceNameFitsDNSLabel(t *testing.T) {
	// DNS labels cap at 63 octets.
	got := instanceName(strings.Repeat("a", 200))
	if len(got) > 63 {
		t.Fatalf("instanceName length = %d, want <= 63", len(got))
	}
}

func TestInstanceNameTruncatesOnRuneBoundary(t *testing.T) {
	// Cutting a multi-byte name at byte 63 would emit invalid UTF-8 into a record
	// that Bonjour then rejects — a failure that would look like "discovery just
	// doesn't work" rather than a name bug.
	got := instanceName(strings.Repeat("é", 100))
	if len(got) > 63 {
		t.Fatalf("length = %d, want <= 63", len(got))
	}
	for i, r := range got {
		if r == '�' {
			t.Fatalf("invalid UTF-8 at byte %d in %q", i, got)
		}
	}
}

func TestInstanceNameKeepsOrdinaryNames(t *testing.T) {
	if got := instanceName("Living Room"); got != "Living Room" {
		t.Fatalf("instanceName(%q) = %q, want it unchanged", "Living Room", got)
	}
}

// up is the flag set of an ordinary, usable LAN interface.
const up = net.FlagUp | net.FlagMulticast | net.FlagBroadcast | net.FlagRunning

func ipsOf(t *testing.T, addrs ...string) []net.IP {
	t.Helper()
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil {
			t.Fatalf("test setup: %q is not an IP", a)
		}
		out = append(out, ip)
	}
	return out
}

func strsOf(ips []net.IP) []string {
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out
}

func TestSelectIPsSkipsUnreachableAddresses(t *testing.T) {
	// Everything here is an address a client either cannot use or cannot route to.
	// Publishing one is not free: a client resolves to a list and tries it in
	// order, so a bad entry costs a TCP timeout and reads as "the server is
	// broken".
	links := []link{
		{name: "lo", flags: net.FlagUp | net.FlagLoopback, addrs: ipsOf(t, "127.0.0.1", "::1")},
		{name: "eth1", flags: net.FlagMulticast, addrs: ipsOf(t, "192.168.9.9")},        // down
		{name: "wg0", flags: net.FlagUp, addrs: ipsOf(t, "100.64.0.2")},                 // no multicast
		{name: "docker0", flags: up, addrs: ipsOf(t, "172.17.0.1")},                     // container bridge
		{name: "br-1a2b3c", flags: up, addrs: ipsOf(t, "172.18.0.1")},                   // docker user network
		{name: "veth7f3a", flags: up, addrs: ipsOf(t, "172.19.0.1")},                    // container pair
		{name: "eth0", flags: up, addrs: ipsOf(t, "169.254.7.7", "fe80::1", "0.0.0.0")}, // link-local/unspecified
	}
	if got := selectIPs(links, nil); len(got) != 0 {
		t.Fatalf("selectIPs = %v, want none of these advertised", strsOf(got))
	}
}

func TestSelectIPsKeepsRealLANAddresses(t *testing.T) {
	// br0 is the trap: a hand-built LAN bridge (Proxmox, KVM hosts) is a real
	// interface real clients reach the server through, and the virtual-link filter
	// must not eat it just because Docker names its own bridges br-<hash>.
	links := []link{
		{name: "eth0", flags: up, addrs: ipsOf(t, "192.168.1.50")},
		{name: "br0", flags: up, addrs: ipsOf(t, "10.0.0.5")},
		{name: "eth0.100", flags: up, addrs: ipsOf(t, "2001:db8::1")},
	}
	want := []string{"192.168.1.50", "10.0.0.5", "2001:db8::1"}
	got := strsOf(selectIPs(links, nil))
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("selectIPs = %v, want %v", got, want)
	}
}

func TestSelectIPsDedupes(t *testing.T) {
	// An alias or a second address family on the same wire must not publish the
	// same A record twice.
	links := []link{
		{name: "eth0", flags: up, addrs: ipsOf(t, "192.168.1.50", "192.168.1.50")},
		{name: "eth0:1", flags: up, addrs: ipsOf(t, "192.168.1.50")},
	}
	if got := selectIPs(links, nil); len(got) != 1 {
		t.Fatalf("selectIPs = %v, want one address", strsOf(got))
	}
}

func TestSelectIPsHoistsThePreferredSource(t *testing.T) {
	// The address the kernel would send from is the one most likely to work, and a
	// client tries the list in order.
	links := []link{
		{name: "eth0", flags: up, addrs: ipsOf(t, "10.0.0.5")},
		{name: "eth1", flags: up, addrs: ipsOf(t, "192.168.1.50")},
		{name: "eth2", flags: up, addrs: ipsOf(t, "172.20.0.9")},
	}
	got := strsOf(selectIPs(links, net.ParseIP("192.168.1.50")))
	want := []string{"192.168.1.50", "10.0.0.5", "172.20.0.9"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("selectIPs = %v, want %v (preferred first, rest in order)", got, want)
	}

	// A preferred address that did not survive the filter changes nothing.
	got = strsOf(selectIPs(links, net.ParseIP("172.17.0.1")))
	want = []string{"10.0.0.5", "192.168.1.50", "172.20.0.9"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("selectIPs = %v, want %v unchanged", got, want)
	}
}

func TestParseIPsRejectsGarbage(t *testing.T) {
	// An operator sets OBELO_ADVERTISE_IP because discovery is already broken.
	// Dropping the entry they typo'd and advertising the rest would leave them
	// debugging a half-configured server; failing loudly puts it in the boot log.
	if _, err := parseIPs([]string{"192.168.1.50", "not-an-ip"}); err == nil {
		t.Fatal("parseIPs accepted a malformed address")
	}
	if _, err := parseIPs([]string{"", "   "}); err == nil {
		t.Fatal("parseIPs accepted a list with no addresses in it")
	}

	got, err := parseIPs([]string{" 192.168.1.50 ", "fd00::1"})
	if err != nil {
		t.Fatalf("parseIPs errored: %v", err)
	}
	if want := []string{"192.168.1.50", "fd00::1"}; strings.Join(strsOf(got), ",") != strings.Join(want, ",") {
		t.Fatalf("parseIPs = %v, want %v", strsOf(got), want)
	}
}

func TestLocalHostNameIsAlwaysInTheLocalDomain(t *testing.T) {
	// The .local suffix is load-bearing: Apple's resolver only multicasts names in
	// .local, so a bare Linux hostname ("nuc.") goes to unicast DNS, where nothing
	// answers — the service is discovered and then fails to resolve.
	cases := map[string]string{
		"nuc":             "nuc.local.",
		"nuc.lan":         "nuc.local.",
		"nuc.local":       "nuc.local.", // never nuc.local.local.
		"  Living Room  ": "Living-Room.local.",
		"media_server":    "media-server.local.",
		"":                fallbackHost + ".local.",
		"...":             fallbackHost + ".local.",
		"-":               fallbackHost + ".local.",
		"3f2a9b1c4d5e":    "3f2a9b1c4d5e.local.", // a container id is a fine label
	}
	for in, want := range cases {
		if got := localHostName(in); got != want {
			t.Errorf("localHostName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLocalHostNameFitsADNSLabel(t *testing.T) {
	got := localHostName(strings.Repeat("a", 100))
	label := strings.TrimSuffix(got, ".local.")
	if len(label) > 63 {
		t.Fatalf("label length = %d, want <= 63", len(label))
	}
	if !strings.HasSuffix(got, ".local.") {
		t.Fatalf("localHostName = %q, want a .local. suffix", got)
	}
}

func TestServiceTypeIsThePublishedContract(t *testing.T) {
	// Clients browse for exactly this string. Changing it breaks discovery for
	// every deployed client, silently — they just find nothing. This test exists
	// to make that change deliberate rather than incidental.
	if ServiceType != "_obelo._tcp" {
		t.Fatalf("ServiceType = %q — this is a published interface (ADR-0034); "+
			"changing it strands every deployed client", ServiceType)
	}
	if APIPath != "/api/v1" {
		t.Fatalf("APIPath = %q, want /api/v1 (must mirror internal/api's prefix)", APIPath)
	}
}

func TestResponderLoggerDropsTruncatedBitNotice(t *testing.T) {
	// Verbatim from a real link: a truncated Known-Answer query for _ipp._tcp,
	// which RFC 6762 §7.2 permits and hashicorp/mdns reports as an error. It is
	// not about this server and there is nothing an operator can do about it, so
	// it must not reach the log — once per query, forever, is the whole problem.
	const noisy = `[ERR] mdns: Failed to handle query: [ERR] mdns: support for DNS ` +
		`requests with high truncated bit not implemented: {{0 false 0 false true ` +
		`false false false false false 0} false [{canon\ mf741c/743c._ipp._tcp.local. 16 1}] [] [] []}`

	var buf strings.Builder
	logger := log.New(dropTruncatedBitNotice{out: &buf}, "", 0)

	logger.Printf("%s", noisy)
	if buf.Len() != 0 {
		t.Fatalf("truncated-bit notice reached the log: %q", buf.String())
	}

	// A real responder failure still must.
	logger.Printf("[ERR] mdns: Failed to unpack packet: %v", "boom")
	if !strings.Contains(buf.String(), "Failed to unpack packet") {
		t.Fatalf("dropped a log line that should have been kept: %q", buf.String())
	}
}

func TestResponderLoggerWriteReportsFullCount(t *testing.T) {
	// A short count is an error to log.Logger, which prints it to stderr — that
	// would trade one line of noise for another.
	w := dropTruncatedBitNotice{out: io.Discard}
	p := []byte("x " + truncatedBitNotice + " y\n")
	n, err := w.Write(p)
	if err != nil || n != len(p) {
		t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(p))
	}
}

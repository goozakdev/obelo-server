package safefetch

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrDialRefused is the dial guard's refusal: the socket was about to connect to an
// address a third-party-chosen URL must not reach. Callers get it wrapped in a
// *url.Error out of Client.Do and, like ErrRedirectBlocked, collapse it into their
// ordinary "upstream failed" outcome.
var ErrDialRefused = errors.New("safefetch: dial refused: the address is one a third-party URL may not reach")

// OperatorAddrs is the set of host:port addresses the OPERATOR configured as a
// fetch target (a TMDB image mirror on their LAN, say). A dial guard exempts
// exactly these, and nothing else on the same host: a redirect off the mirror to
// another port is still judged. It is safe for concurrent use and only ever grows
// while the process runs (a mirror the operator removed stays exempt until the
// next start), which is the price of not having a settings rebuild for one
// library's snapshot shrink the set under another's fetch.
//
// The zero value, and a nil *OperatorAddrs, exempt nothing.
type OperatorAddrs struct {
	mu  sync.RWMutex
	set map[string]struct{}
}

// Add exempts the host:port of each URL in urls. A URL that does not parse, or
// names no host, is skipped.
func (o *OperatorAddrs) Add(urls ...string) {
	var addrs []string
	for _, raw := range urls {
		if a := AddrOfURL(raw); a != "" {
			addrs = append(addrs, a)
		}
	}
	o.AddAddrs(addrs...)
}

// AddAddrs exempts each host:port as given.
func (o *OperatorAddrs) AddAddrs(hostports ...string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.set == nil {
		o.set = map[string]struct{}{}
	}
	for _, hp := range hostports {
		host, port, err := net.SplitHostPort(hp)
		if err != nil {
			continue
		}
		o.set[net.JoinHostPort(strings.ToLower(host), port)] = struct{}{}
	}
}

// Has reports whether hostport (as net.Dialer hands it to a dial: "host:port") is
// one the operator configured.
func (o *OperatorAddrs) Has(hostport string) bool {
	if o == nil {
		return false
	}
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	_, ok := o.set[net.JoinHostPort(strings.ToLower(host), port)]
	return ok
}

// AddrOfURL is the host:port a request to raw dials: the URL's own port, else the
// scheme's. Empty when raw names no host.
func AddrOfURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// CheckDialedAddress is the net.Dialer Control behind DialGuardedClient: it judges
// the address the socket is about to connect to with IsBlockedAddress. There is no
// second lookup to disagree with, so a resolver that answers public for a
// CheckRedirect lookup and private for the dial (DNS rebinding) gets nothing. An
// address that does not parse as an IP is refused: failing closed costs an image.
func CheckDialedAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrDialRefused
	}
	ip := net.ParseIP(host)
	if ip == nil || IsBlockedAddress(ip) {
		return ErrDialRefused
	}
	return nil
}

// DialGuardedClient builds the http.Client for a fetch of a URL a THIRD PARTY chose
// (a metadata Plugin's artwork URL, a provider's image candidate): the redirect
// policy of Client, plus CheckDialedAddress on every dial including the first.
//
// This is the first-hop half of the policy that CheckRedirect deliberately is not
// (see its doc). The first-hop exemption exists for URLs the operator typed, so it
// is carried here as exempt: a dial to exactly one of those host:port addresses is
// not checked, every other is. When an environment HTTP(S) proxy applies to a
// request, t.Proxy resolves and judges the target host with IsBlockedAddress
// before the request is handed to the proxy, so a proxy cannot launder a private
// target. Transport stays a plain *http.Transport so callers may tune fields such
// as ResponseHeaderTimeout directly.
func DialGuardedClient(timeout time.Duration, exempt *OperatorAddrs) *http.Client {
	base, _ := http.DefaultTransport.(*http.Transport)
	if base == nil {
		base = &http.Transport{}
	}
	t := base.Clone()
	var proxies sync.Map
	if proxy := base.Proxy; proxy != nil {
		t.Proxy = func(req *http.Request) (*url.URL, error) {
			u, err := proxy(req)
			if err != nil {
				return nil, err
			}
			if u != nil {
				if err := checkProxiedTarget(req, exempt); err != nil {
					return nil, err
				}
				proxies.Store(AddrOfURL(u.String()), struct{}{})
			}
			return u, nil
		}
	}
	plain := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	guarded := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: CheckDialedAddress}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, isProxy := proxies.Load(strings.ToLower(addr)); isProxy || exempt.Has(addr) {
			return plain.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
	return &http.Client{Timeout: timeout, Transport: t, CheckRedirect: CheckRedirect}
}

func checkProxiedTarget(req *http.Request, exempt *OperatorAddrs) error {
	if req.URL == nil {
		return ErrDialRefused
	}
	if exempt.Has(AddrOfURL(req.URL.String())) {
		return nil
	}
	host := req.URL.Hostname()
	if host == "" {
		return ErrDialRefused
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedAddress(ip) {
			return ErrDialRefused
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(req.Context(), host)
	if err != nil || len(addrs) == 0 {
		return ErrDialRefused
	}
	for _, a := range addrs {
		if IsBlockedAddress(a.IP) {
			return ErrDialRefused
		}
	}
	return nil
}

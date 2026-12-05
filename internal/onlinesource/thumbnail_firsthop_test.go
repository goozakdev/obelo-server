package onlinesource

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// thumbFirstHopService is a Service whose one source "tube" offers one item "x1" with the
// given thumbnail URL, fetched through client, with the given media host policy.
func thumbFirstHopService(t *testing.T, thumb string, client *http.Client, allow func(_, host string) bool) *Service {
	t.Helper()
	prov := &pagedProvider{}
	prov.search = func(pluginapi.OnlineSearchRequest) pluginapi.OnlineSearchResponse {
		return pluginapi.OnlineSearchResponse{Items: []pluginapi.OnlineItem{{ID: "x1", Title: "Item", ThumbnailURL: thumb, DurationMs: 1000}}}
	}
	reg := pluginapi.NewRegistry()
	reg.RegisterOnlineSourceProvider(pluginapi.OnlineSourceProviderRegistration{
		Descriptor: pluginapi.Descriptor{Slug: "tube", Name: "tube"},
		New:        func(pluginapi.Settings) (pluginapi.OnlineSourceProvider, error) { return prov, nil },
	})
	s := New(reg, client)
	s.SetMediaHostPolicy(allow)
	if items, err := s.Search(context.Background(), "tube", "q"); err != nil || len(items) != 1 {
		t.Fatalf("search = %v, %v", items, err)
	}
	return s
}

// A thumbnail URL is a Plugin's choice like a media URL is, and gets the same
// judgment BEFORE the host connects: a host the manifest does not license, or one
// that is not a public address, is never asked — even by a client that would
// happily trust the server there.
func TestThumbnailIsJudgedLikeAMediaURLBeforeConnecting(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR-internal"))
	}))
	defer srv.Close()
	u := srv.URL + "/internal/snap.png"

	// Not on the manifest's allowlist.
	s := thumbFirstHopService(t, u, srv.Client(), func(_, host string) bool { return host == "cdn.example.com" })
	if _, _, err := s.Thumbnail(context.Background(), "tube", "x1"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("a host off the allowlist: err = %v, want ErrUnavailable", err)
	}
	if n := gets.Load(); n != 0 {
		t.Errorf("the server was asked %d times for a host off the allowlist, want 0", n)
	}

	// Allowlisted, but a loopback address.
	s = thumbFirstHopService(t, u, srv.Client(), func(_, host string) bool { return host == "127.0.0.1" })
	if _, _, err := s.Thumbnail(context.Background(), "tube", "x1"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("an allowlisted loopback address: err = %v, want ErrUnavailable", err)
	}
	if n := gets.Load(); n != 0 {
		t.Errorf("the server was asked %d times for a loopback address, want 0", n)
	}

	// The test-only address exemption still reaches it, so the refusals above are the
	// check and not a broken fixture.
	s = thumbFirstHopService(t, u, srv.Client(), func(_, host string) bool { return host == "127.0.0.1" })
	s.ExemptMediaAddrs(srv.Listener.Addr().String())
	body, ct, err := s.Thumbnail(context.Background(), "tube", "x1")
	if err != nil || ct != "image/png" || len(body) == 0 {
		t.Errorf("an exempt, allowlisted thumbnail = %q, %q, %v; want the image", body, ct, err)
	}
}

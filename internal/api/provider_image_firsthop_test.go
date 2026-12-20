package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/goozakdev/obelo-server/internal/safefetch"
)

// TestProviderImageRefusesAnInternalFirstHop: a signed reference is only as good as
// the URL it was minted for, and that URL came from a provider. One naming a
// loopback / LAN / metadata address is refused at the dial — the server behind it
// is never asked — unless it is an address the operator configured.
func TestProviderImageRefusesAnInternalFirstHop(t *testing.T) {
	var hits int
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\ninternal"))
	}))
	defer internal.Close()

	get := func(p *providerImageProxy) int {
		ref := p.proxyURL(internal.URL + "/snap.png")
		u, err := url.Parse(ref)
		if err != nil || ref == "" {
			t.Fatalf("proxyURL = %q, %v", ref, err)
		}
		rec := httptest.NewRecorder()
		handleProviderImage(p)(rec, httptest.NewRequest(http.MethodGet, APIPrefix+providerImagePath+"?"+u.RawQuery, nil))
		return rec.Code
	}

	if code := get(newProviderImageProxy(nil)); code != http.StatusNotFound {
		t.Errorf("a loopback first hop answered %d, want 404", code)
	}
	if hits != 0 {
		t.Fatalf("the internal server was asked %d times, want 0", hits)
	}

	exempt := &safefetch.OperatorAddrs{}
	exempt.Add(internal.URL)
	if code := get(newProviderImageProxy(exempt)); code != http.StatusOK {
		t.Errorf("the operator's configured host:port answered %d, want 200", code)
	}
}

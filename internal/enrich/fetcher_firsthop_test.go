package enrich

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/goozakdev/obelo-server/internal/safefetch"
)

// An artwork URL a Plugin or provider returned is a third party's choice, so its
// FIRST hop is judged too: a URL naming a loopback / LAN / metadata address is
// refused at the dial and the server behind it is never asked. Only an address
// the operator configured (Exempt) is reachable.
func TestArtworkFetcherRefusesAnInternalFirstHop(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff\xe0 internal bytes"))
	}))
	defer srv.Close()

	_, _, err := HTTPArtworkFetcher{}.Fetch(context.Background(), srv.URL+"/snap.jpg")
	if err == nil {
		t.Fatal("an artwork URL naming a loopback server was fetched")
	}
	if !errors.Is(err, safefetch.ErrDialRefused) {
		t.Errorf("got %v, want it to wrap safefetch.ErrDialRefused", err)
	}
	if hits != 0 {
		t.Errorf("the internal server was asked %d times, want 0", hits)
	}

	if _, _, err := (HTTPArtworkFetcher{Exempt: exemptAt(srv)}).Fetch(context.Background(), srv.URL+"/snap.jpg"); err != nil {
		t.Errorf("the operator's configured host:port was refused: %v", err)
	}
}

// exemptAt is the operator exemption for one httptest server: the fetcher tests
// serve from loopback, which the first-hop check refuses unless the operator named
// it. Only that host:port is exempt, so a redirect off it is still judged.
func exemptAt(srv *httptest.Server) *safefetch.OperatorAddrs {
	o := &safefetch.OperatorAddrs{}
	o.Add(srv.URL)
	return o
}

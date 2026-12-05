package enrich

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/goozakdev/obelo-server/internal/safefetch"
)

// A URL the Admin TYPED is the operator's own choice, so its first hop is not
// dial-checked (a LAN image on a NAS is the product's use case) — but only when the
// caller says so: the same URL fetched as a plugin's or provider's is refused.
func TestArtworkFetcherReachesALANHostOnlyForAnOperatorChosenURL(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte("\xff\xd8\xff\xe0 lan bytes"))
	}))
	defer srv.Close()

	if _, _, err := (HTTPArtworkFetcher{}).Fetch(context.Background(), srv.URL+"/a.jpg"); !errors.Is(err, safefetch.ErrDialRefused) {
		t.Fatalf("a third party's LAN URL: got %v, want ErrDialRefused", err)
	}
	if hits != 0 {
		t.Fatalf("the LAN server was asked %d times for a third party's URL", hits)
	}
	data, _, err := (HTTPArtworkFetcher{}).Fetch(WithOperatorChosenURL(context.Background()), srv.URL+"/a.jpg")
	if err != nil || len(data) == 0 {
		t.Fatalf("an operator-typed LAN URL was not fetched: %v", err)
	}
	if hits != 1 {
		t.Errorf("LAN server hits = %d, want 1", hits)
	}
}

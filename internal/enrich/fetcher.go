package enrich

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/goozakdev/obelo-server/internal/safefetch"
	"github.com/goozakdev/obelo-server/internal/useragent"
)

// THERE IS NO providerClient HERE ANY MORE (.scratch/bundled-plugins: issue 08).
// It was the one place the seven JSON metadata clients turned their injectable
// HTTPClient field into the client they actually used, so that all of them got
// safefetch's redirect policy and none could quietly opt out. Every one of those
// sources is a WebAssembly guest now (ADR-0059) and has no HTTP client at all: its
// only way out is the host's own `http_fetch`, which applies the allowlist, the
// private-address rule and the same redirect policy to every guest at once
// (internal/plugins/hostfuncs.go). One control, one place, for a source the
// maintainer ships and one an Admin uploaded alike.
//
// What is left in this file is the ARTWORK fetcher, which is the host's own
// outbound call and still needs the policy for the same reason it always did: the
// URL is a third party's choice and so is the redirect off it.

// ErrArtworkNotFound is the benign "the source has no image at this URL" outcome
// (an HTTP 404) — e.g. a Cover Art Archive release-group with no cover. It is
// distinct from a real fetch failure so callers can skip it quietly instead of
// logging it as an error (graceful degradation, ADR-0001).
var ErrArtworkNotFound = errors.New("enrich: artwork not found")

// ErrArtworkRefused is a fetch the address policy turned away: the URL's first hop (a
// third party's choice) or a redirect off it named an address it may not reach. It is
// the Admin's answer for a picked image, as opposed to a fetch that merely failed.
var ErrArtworkRefused = errors.New("enrich: artwork address refused")

type operatorChosenKey struct{}

// WithOperatorChosenURL marks a Fetch as one of a URL the Admin typed by hand, so the
// default client does not dial-check its FIRST hop (a LAN image on a NAS is the
// operator's own choice). Redirects off it are still judged. A URL a provider or
// Plugin supplied, including a candidate the Admin merely selects, is fetched without
// this mark and stays checked.
func WithOperatorChosenURL(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorChosenKey{}, true)
}

func operatorChosen(ctx context.Context) bool {
	v, _ := ctx.Value(operatorChosenKey{}).(bool)
	return v
}

// HTTPArtworkFetcher is the production ArtworkFetcher: a guarded HTTP GET for an
// image URL the provider returned. It bounds the response size and verifies the
// content-type is an image, so a redirect to an HTML error page or an oversized
// body can't poison the artwork cache. A failure is non-fatal upstream (the
// metadata still applies; only the image is skipped).
//
// The URL is a THIRD PARTY'S choice — it comes out of a provider's JSON, or out of
// an admin's PUT /titles/{id}/artwork — and so is any redirect off it, which is why
// every fetch here runs under safefetch's redirect policy AND, on the default
// client, a dial-time address check that covers the FIRST hop as well: a hop onto
// 127.0.0.1, an RFC1918 address or 169.254.169.254 would otherwise put the bytes of
// a LAN admin panel or a cloud metadata endpoint into the artwork cache, and from
// there into an admin's browser. The one exemption is an address the operator
// configured (Exempt), because a LAN image mirror is the product's own use case
// (ADR-0001).
//
// HTTPClient stays injectable (the tests point it at httptest servers), but it is
// NOT where the redirect policy lives: Fetch applies safefetch.Guard to whatever
// client it was handed. That is the difference between a control and a
// control-shaped comment — a future line assigning a bare &http.Client{} must not
// be able to disarm it silently. An injected client's own transport is NOT
// dial-checked, so a stub server on loopback is still fetchable through one, which
// is what keeps that injection useful; production injects none.
type HTTPArtworkFetcher struct {
	HTTPClient *http.Client
	// Exempt is the set of host:port addresses the OPERATOR configured (a LAN image
	// mirror), the only dials the first-hop check lets through to private space.
	// Used when HTTPClient is nil; an injected client brings its own transport and
	// is the test seam, as it always was.
	Exempt *safefetch.OperatorAddrs
	// MaxBytes caps a downloaded image; 0 uses defaultMaxArtworkBytes.
	MaxBytes int64
	// UserAgent identifies Obelo on the image download itself; empty uses
	// useragent.Default. The bytes behind a Cover Art Archive cover come from here,
	// not from the MusicBrainz provider's own request, so leaving this unset sent
	// every cover fetch out as Go's "Go-http-client/1.1" — precisely the anonymous
	// agent MusicBrainz throttles hardest — while the manifest request beside it was
	// properly identified.
	UserAgent string
}

const defaultMaxArtworkBytes = 16 << 20 // 16 MiB — generous for a poster/backdrop.

// Fetch downloads the image at url, returning its bytes and content-type.
func (f HTTPArtworkFetcher) Fetch(ctx context.Context, url string) ([]byte, string, error) {
	client := f.HTTPClient
	if client == nil {
		// The first hop is judged here too, at the dial: the URL is a third party's
		// choice, and only an address in Exempt is the operator's. A URL the Admin
		// typed (WithOperatorChosenURL) is the operator's own, so only its redirects
		// are judged.
		if operatorChosen(ctx) {
			client = safefetch.Client(30 * time.Second)
		} else {
			client = safefetch.DialGuardedClient(30*time.Second, f.Exempt)
		}
	}
	// Guard, not assume: this is applied per fetch, to the injected client as much
	// as to the default one, and it copies rather than mutating the caller's.
	client = safefetch.Guard(client)
	max := f.MaxBytes
	if max <= 0 {
		max = defaultMaxArtworkBytes
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", fmt.Errorf("enrich: building artwork request: %w", err)
	}
	ua := f.UserAgent
	if ua == "" {
		ua = useragent.Default
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("enrich: artwork request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", fmt.Errorf("enrich: artwork %s: %w", url, ErrArtworkNotFound)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("enrich: artwork %s: status %d", url, resp.StatusCode)
	}

	ct := resp.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if !strings.HasPrefix(ct, "image/") {
		return nil, "", fmt.Errorf("enrich: artwork %s: non-image content-type %q", url, ct)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, "", fmt.Errorf("enrich: reading artwork body: %w", err)
	}
	if int64(len(data)) > max {
		return nil, "", fmt.Errorf("enrich: artwork %s exceeds %d bytes", url, max)
	}
	return data, ct, nil
}

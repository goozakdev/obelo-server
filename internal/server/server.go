// Package server holds server-wide metadata and feature advertisement: the
// data behind the GET /api/v1/server handshake (ADR-0010, api-contract.md).
//
// Keeping this separate from the HTTP layer lets the api package stay a thin
// transport over domain values, and lets later slices grow feature flags and
// version negotiation without touching routing code.
package server

// Version is the server build version. Release builds stamp it with
// -ldflags -X github.com/goozakdev/obelo-server/internal/server.Version=<v>
// (make VERSION=<v>); an unstamped build keeps this default. It is a var, not a
// const, because -X cannot set a constant.
var Version = "0.1.0"

// SupportedAPIVersions lists the API major versions this server can serve.
// The contract versions via URL path (/api/v1); clients branch on this list
// and the feature flags, not on the server version string.
var SupportedAPIVersions = []int{1}

// LinkProtocolVersion is the one small integer two Servers agree on before they
// link (ADR-0055 §3). It stamps the invite, the redeem request, the export and
// the relay, and it is checked for EQUALITY before anything is redeemed — so a
// mismatch fails at paste time with "their server needs an upgrade" or "yours
// does", never mid-sync and never mid-film.
//
// It is emphatically NOT a substitute for the feature flags. Clients branch on
// features and never on a version string, and that rule has already earned its
// keep once; this version exists only for the server-to-server contract, which
// has no equivalent of a client's "hide the button" fallback — two Servers
// either speak the same linking protocol or must not try.
//
// Bumping it is a deliberate act with a compatibility note, and it breaks every
// existing Link until both sides are upgraded. That is the intended cost: the
// alternative is a half-understood export silently mirroring the wrong thing.
const LinkProtocolVersion = 1

// Info is the payload behind the handshake. The api layer serializes it to the
// camelCase JSON shape defined in docs/api-contract.md.
type Info struct {
	// Identity is the Server's stable id + display name (ADR-0034). Additive to
	// the handshake, so it never bumps the API major version; a client written
	// against an older server must treat both as optional.
	Identity          Identity
	Version           string
	SupportedVersions []int
	Features          map[string]bool
	SetupRequired     bool
	// LinkProtocolVersion is the server-to-server linking contract's version
	// (ADR-0055 §3). Additive to the handshake like Identity; a redeeming Server
	// reads it alongside features.serverLinking BEFORE it posts an invite code, so
	// a mismatch is refused at link time rather than discovered later.
	LinkProtocolVersion int
}

// UserCounter reports how many Users exist. *store.DB satisfies it; tests can
// substitute a fake. This is the only dependency server metadata has on the
// store, keeping the seam clean.
type UserCounter interface {
	CountUsers() (int, error)
}

// Capabilities are the startup-resolved facts about THIS deployment that the
// handshake advertises but that cannot be answered by "does the binary serve this
// route" — the ones that depend on the host the server happens to be running on.
// They are resolved once, before Metadata is built, and only read from here after:
// Info() is the unauthenticated endpoint every client hits on connect, so it must
// never probe anything (ADR-0009's setup-time posture, applied to the handshake).
//
// A zero Capabilities is the honest answer for a deployment where nothing
// host-dependent resolved — every flag here is false-by-default and false means
// "not available", never "unknown".
type Capabilities struct {
	// Transcode reports whether a usable ffmpeg was resolved at startup, and so
	// whether the remux/transcode delivery tiers of ADR-0003 can run here at all.
	// It comes from transcode.Availability; the server package deliberately takes
	// the resolved bool rather than importing the transcode domain, keeping the
	// handshake a thin advertiser of decisions made elsewhere (ADR-0006).
	Transcode bool

	// Tailnet reports whether this BUILD can join the operator's Tailnet — i.e.
	// whether it was compiled with `-tags tailscale` (ADR-0043). It comes from
	// tailnet.Supported, a build constant, for the same reason Transcode comes from
	// the resolved availability rather than a probe: the handshake advertises facts
	// already settled, never facts it goes and finds out.
	//
	// It is NOT route existence. The Tailnet routes are served in BOTH builds — a
	// tag-less binary answers them with an error naming the build rather than a 404
	// that reads like a typo'd path — so this is the only way a client can tell the
	// two binaries apart, and the reason the flag exists at all.
	Tailnet bool
}

// Metadata assembles handshake Info. It is the single source of truth for what
// the server advertises.
type Metadata struct {
	users    UserCounter
	identity Identity
	caps     Capabilities
}

// NewMetadata builds a Metadata backed by the given user counter, advertising the
// given Identity (ADR-0034) and the given startup-resolved Capabilities. A zero
// Identity is legal — the handshake simply omits the fields.
func NewMetadata(users UserCounter, identity Identity, caps Capabilities) *Metadata {
	return &Metadata{users: users, identity: identity, caps: caps}
}

// Identity returns the Server identity this metadata advertises. The mDNS
// advertiser reads it from here so there is exactly one source of truth for what
// the handshake and the TXT record claim.
func (m *Metadata) Identity() Identity { return m.identity }

// Features returns the advertised feature-flags map. Clients branch on these
// rather than version strings, so a flag that lags its routes is a bug: it tells
// every client to hide a feature this server serves. Flip the flag in the same
// commit that lands the route, and keep TestFeaturesMatchRoutes honest.
func (m *Metadata) Features() map[string]bool {
	return map[string]bool{
		"auth":           true,
		"libraries":      true,
		"scanner":        true,
		"directPlay":     true,
		"watchState":     true,
		"home":           true,
		"homeRows":       true,
		"search":         true,
		"collections":    true,
		"playlists":      true,
		"realtimeEvents": true,
		// deviceAuth advertises the Device authorization grant (ADR-0036) — the
		// QR/one-time-code sign-in. A client MUST branch on this rather than on a
		// version: an older server has no /auth/device/* routes, and the correct
		// behaviour there is to fall back to the username/password form, which
		// every client keeps anyway as the manual path.
		"deviceAuth": true,
		// remuxSelectedOnly advertises the playback route's remuxSelectedOnly request
		// field (PRD remux-selected): the client may force a lean, copy-only directStream
		// (one video + one audio Stream) on an otherwise-directPlay File. A client MUST
		// branch on this rather than a version — an older server rejects the unknown field
		// with 400 — and grey the "Force Remux on Server" affordance when it is absent.
		"remuxSelectedOnly": true,
		// stepDown advertises the two halves of automatic step-down (ADR-0071): every
		// playback decision carries a `stepDown` ladder, and the playback route accepts
		// `replacesSessionId` so a client can swap its stream inside the cap. A client
		// MUST branch on this rather than a version — an older server rejects
		// replacesSessionId with 400 (an unknown field), so the negotiate-first swap would
		// fail outright — and keep DELETE-then-negotiate and manual-only stepping when it
		// is absent.
		"stepDown": true,
		// relayCeiling advertises the ceilingResolution request field on the playback
		// route, which a LINKED Server (never a client) sends on a relayed negotiation so
		// this one applies its User's resolution ceiling as its own (directplay-ceiling
		// bypass). A linked Server MUST branch on this rather than a version — an older
		// server rejects the unknown field with 400 — and re-ask for the approved track
		// itself when it is absent.
		"relayCeiling": true,
		// mediaCookieRefresh advertises POST /auth/media-cookie: a bearer-authenticated
		// re-issue of the HttpOnly ms_media cookie carrying the CURRENT bearer's token
		// (appletv-parity/12). The web instant user switch swaps the bearer from JS but
		// cannot touch the HttpOnly cookie, so it calls this to flip browser byte-serving
		// to the switched-in identity. A client MUST branch on this rather than a version:
		// an older server has no such route, and the correct behaviour there is to skip the
		// refresh (media falls back to today's behaviour until the next real login).
		"mediaCookieRefresh": true,
		// streamToken advertises the path-carried media routes
		// (GET /stream/{streamToken}/stream and .../hls/{file}, ADR-0039) plus the
		// streamToken/streamTokenExpiresAt fields on a Decision and
		// POST /sessions/{id}/stream-token. A client MUST branch on this rather than a
		// version: an older server 404s those paths, and the correct behaviour there is
		// to hide any affordance that hands a media URL to somebody else (AirPlay video,
		// a cast receiver) — because the failure surfaces as a television going black,
		// not as an error the app can catch. Every other credential path is unchanged,
		// so an absent flag costs nothing else.
		"streamToken": true,
		// serverLinking advertises the SHARING half of linking (ADR-0055): POST
		// /users/{id}/invite for the Admin and POST /auth/link/redeem for the Server
		// that redeems it. A redeeming Server MUST branch on this rather than on a
		// version — an older server has no such routes, and the correct behaviour
		// there is to say "that server does not support linking" at paste time
		// instead of posting a code into a 404.
		//
		// It is route existence and nothing else, so TestFeaturesMatchRoutes covers
		// it like the rest. Whether the two sides can actually TALK is the separate
		// question linkProtocolVersion answers, and a client checks both.
		"serverLinking": true,
		// linkedLibraries advertises the RECEIVING half of linking (ADR-0056): the
		// /links routes an Admin manages Links on, and — the part every client cares
		// about — that Libraries here may have arrived over one, so a Library and its
		// Titles can carry the `linked` and `available` fields (issue 07) and a play
		// can answer LINK_UNREACHABLE. A client MUST branch on this rather than on a
		// version: an older server has no such Libraries and no such fields, and the
		// correct behaviour there is to render every Library as local, which is what
		// it always did.
		//
		// It says nothing about whether this Server HAS any Links. That is what
		// GET /links answers, and a household with none is the common case.
		"linkedLibraries": true,
		// favorites advertises per-User music Favorites: GET /favorites, PUT and DELETE
		// /favorites/{id}, and the isFavorite fields on GET /albums/{id}/tracks (the
		// Album and each Track). A client MUST branch on this rather than a version: an
		// older server has no /favorites routes and no isFavorite fields, so every heart
		// tap would 404, and the correct behaviour there is to hide the hearts and the
		// Favorites entry.
		"favorites": true,
		// transcode is the one flag that is NOT route-existence — which is why
		// TestFeaturesMatchRoutes excludes it: /transcoding is only the admin
		// observability snapshot (ADR-0029) and is served either way. It advertises the
		// transcode DELIVERY TIER (ADR-0003), computed at startup from whether a usable
		// ffmpeg was resolved on this host (transcode.Availability). True means the
		// remux/transcode half of negotiation can actually run here; false means this
		// deployment has no working ffmpeg, so every playback that is not direct play
		// will fail, and the correct client behaviour is to HIDE the affordance rather
		// than offer it and collect an error. A client that cannot direct-play a File
		// (an AVPlayer profile facing Matroska, say) should treat a false flag as "this
		// Title is unplayable here" rather than attempting negotiation.
		"transcode": m.caps.Transcode,
		// tailscale is the SECOND flag that is not route-existence, and it is excluded
		// from TestFeaturesMatchRoutes for exactly the reason transcode is: the
		// /settings/tailscale routes are served in BOTH builds (a tag-less binary
		// answers them with an error naming the build, deliberately, so the operator
		// can tell "not in your binary" from "broken"), so a route probe would report
		// true on a binary that cannot join anything.
		//
		// What it advertises is whether `tailscale.com` is linked in — a property of
		// the BUILD, not of the host and not of the settings (ADR-0043). False means
		// remote access over a Tailnet is unavailable here whatever the settings say,
		// and the correct client behaviour is to explain that rather than to offer a
		// Connect button that can only fail. It says nothing about whether the feature
		// is switched ON: that is the settings endpoint's business.
		"tailscale": m.caps.Tailnet,
	}
}

// Info computes the current handshake payload, including setupRequired, which
// is true while zero Users exist (the server still needs its first Admin
// bootstrapped — ADR-0013).
func (m *Metadata) Info() (Info, error) {
	n, err := m.users.CountUsers()
	if err != nil {
		return Info{}, err
	}
	return Info{
		Identity:            m.identity,
		Version:             Version,
		SupportedVersions:   SupportedAPIVersions,
		Features:            m.Features(),
		SetupRequired:       n == 0,
		LinkProtocolVersion: LinkProtocolVersion,
	}, nil
}

// Package api is the HTTP/JSON transport for the unified API (ADR-0010).
//
// It serves everything under the /api/v1 path prefix with camelCase JSON
// fields and the standard error envelope (docs/api-contract.md). The package
// is deliberately thin: it routes requests and translates domain values to and
// from JSON, leaving behavior to the domain packages (server metadata here;
// auth/library/catalog in later slices).
package api

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/enrich"
	"github.com/goozakdev/obelo-server/internal/events"
	"github.com/goozakdev/obelo-server/internal/eventsink"
	"github.com/goozakdev/obelo-server/internal/gpu"
	"github.com/goozakdev/obelo-server/internal/library"
	"github.com/goozakdev/obelo-server/internal/link"
	"github.com/goozakdev/obelo-server/internal/lyricfetch"
	"github.com/goozakdev/obelo-server/internal/markerfetch"
	"github.com/goozakdev/obelo-server/internal/match"
	"github.com/goozakdev/obelo-server/internal/onlinesource"
	"github.com/goozakdev/obelo-server/internal/organize"
	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/safefetch"
	"github.com/goozakdev/obelo-server/internal/scanner"
	"github.com/goozakdev/obelo-server/internal/server"
	"github.com/goozakdev/obelo-server/internal/signin"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/subfetch"
	"github.com/goozakdev/obelo-server/internal/tailnet"
	"github.com/goozakdev/obelo-server/internal/transcode"
	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// APIPrefix is the version path prefix every route lives under.
const APIPrefix = "/api/v1"

// ScanStatusReader reads the pollable per-Library scan status. *store.DB
// satisfies it; the narrow interface keeps the HTTP layer testable.
type ScanStatusReader interface {
	ScanStatusByLibrary(libraryID string) (store.ScanStatus, error)
}

// LibraryExister reports whether a Library exists, so a status read can answer
// 404 for an unknown Library without loading it.
type LibraryExister interface {
	LibraryExists(id string) (bool, error)
}

// LibraryTitleCounter counts a Library's top-level browsable entries (Movies /
// Shows / Albums by kind) so the admin scan-status surface can report "N titles"
// in the User's sense — not the leaf Episode/Track count. *store.DB satisfies it.
type LibraryTitleCounter interface {
	LibraryTitleCount(libraryID string) (int, error)
}

// ExportReader is the Library Export's one read (ADR-0056 §4): a page of the
// flat, keyset-ordered change feed a linked Server's mirror pulls. *store.DB
// satisfies it. May be nil in narrow unit tests, and the route then answers 503
// rather than pretending the Library is empty.
type ExportReader interface {
	ExportLibrary(libraryID string, filter store.AccessFilter, after store.ExportCursor, limit int) (store.ExportPage, error)
}

// FavoritesStore is the per-User Favorites persistence (music Albums + Tracks).
// *store.DB satisfies it. May be nil in narrow unit tests, and the routes then
// answer 503.
type FavoritesStore interface {
	FavoriteTarget(id string, filter store.AccessFilter) (store.FavoriteKind, error)
	AddFavorite(userID string, kind store.FavoriteKind, id string) error
	RemoveFavorite(userID, id string) error
	FavoriteStates(userID string, ids []string) (map[string]bool, error)
	ListFavorites(userID string, filter store.AccessFilter) ([]store.Favorite, error)
}

// ScanScopeResolver resolves a Targeted scan's on-disk scope from a browsable
// entity (ADR-0030): the entity's Library (roots + kind), display label, and
// present File paths. *store.DB satisfies it. May be nil in narrow unit tests
// that don't exercise targeted scanning.
type ScanScopeResolver interface {
	TitleScanScope(id string) (store.EntityScanScope, error)
	ShowScanScope(id string) (store.EntityScanScope, error)
	AlbumScanScope(id string) (store.EntityScanScope, error)
	ArtistScanScope(id string) (store.EntityScanScope, error)
	LibraryByID(id string) (store.Library, error)
}

// Deps are the dependencies the API surface needs. Later slices extend this
// (auth service, library service, ...). Keeping it a struct of interfaces keeps
// the HTTP layer testable without a live database.
type Deps struct {
	Meta     *server.Metadata
	Auth     *auth.Service
	Access   *access.Service
	Library  *library.Service
	Scanner  *scanner.Service
	Catalog  *catalog.Service
	Match    *match.Service
	Playback *playback.Service
	// Backend is the setup-time resolved hardware-accel Resolution (ADR-0009): the
	// active/requested/reason/degraded story the admin /transcoding surface projects
	// (ADR-0029). The zero value (CPU, not degraded, empty reason) is a valid state —
	// it is what a narrow unit test or an `off` config yields.
	Backend transcode.Resolution
	// GPU is the best-effort GPU-telemetry probe for /transcoding (ADR-0029). It is
	// queried ONLY when the active Backend is NVENC; nil (or an unavailable probe)
	// yields a null gpu block. May be nil in narrow unit tests.
	GPU    gpu.Probe
	Enrich *enrich.Service
	// Organize is the authored-grouping domain (Collections now; Playlists later).
	Organize *organize.Service
	// Events is the realtime SSE Broker (ADR-0016): the /events handler subscribes
	// to it and producers publish enrichProgress. May be nil in narrow unit tests.
	Events *events.Broker
	// EnrichTrigger enqueues a non-blocking background Enrichment pass for a
	// Library after a successful scan (auto-after-scan). The app wires it to the
	// enrich worker queue; it is a no-op when auto-enrich is off (or nil in unit
	// tests), so the scan path never blocks on enrichment.
	EnrichTrigger func(libraryID string)
	// EnrichStart starts a BACKGROUND Enrichment pass over a Library and returns at
	// once — the Admin's manual pass (POST /libraries/{id}/enrich). It is the
	// counterpart of scanner.StartScan, and for the same reason: a recheck of a
	// large Library is a fifteen-minute job, and a job that long must not be tied to
	// the lifetime of the request that asked for it (ADR-0051 amendment — the
	// operator reloaded the page and killed their own pass).
	//
	// `done`, when non-nil, fires once the Library has no pass in flight, with the
	// summary and error. It is StartScan's done affordance: a test awaits a
	// background job rather than sleeping.
	//
	// It returns enrich.ErrPassWorkerUnavailable, enrich.ErrPassQueueFull or
	// enrich.ErrPassInProgress when the start cannot become a pass; the handler
	// turns each into a reply the operator can read. Nil in narrow unit tests, and
	// the endpoint then answers 503 rather than pretending it queued something.
	EnrichStart func(libraryID string, mode enrich.Mode, done func(enrich.Result, error)) error
	// EnrichStatus answers whether a pass is running over a Library, its mode and
	// progress, and the summary of the most recent finished one (GET
	// /libraries/{id}/enrich) — so a page reloaded mid-pass rejoins it instead of
	// showing an idle button. In-memory on the App by design: a persisted status
	// would claim a pass was running across a restart that killed it. Nil in narrow
	// unit tests (every Library then reads idle).
	EnrichStatus func(libraryID string) enrich.PassStatus
	ScanStatus   ScanStatusReader
	Libraries    LibraryExister
	// TitleCounts reports a Library's top-level browsable entry count (Movies /
	// Shows / Albums by kind) for the admin scan-status "N titles" summary. *store.DB
	// satisfies it; may be nil in narrow unit tests (the count is then omitted).
	TitleCounts LibraryTitleCounter
	// Export is the Library Export's reader (GET /libraries/{id}/export,
	// ADR-0056 §4). *store.DB satisfies it; nil in narrow unit tests.
	Export ExportReader
	// Favorites is the per-User Favorites store; nil in narrow unit tests.
	Favorites FavoritesStore
	// LinkedLibrary reports whether a Library on this Server is itself a mirror of
	// somebody else's (ADR-0056 §1) — the one thing the Export refuses to serve,
	// because sharing does not travel (ADR-0054 §4, ADR-0056 §7). It is a hook
	// rather than a column read: `libraries.source` arrives with the mirror in
	// issue 07, and issue 11 wires this to it. Nil means no Library here came over
	// a Link, which is true of every Server until then.
	LinkedLibrary func(libraryID string) bool
	// Now is the clock the Home Discovery rows are seeded from (the Server-local
	// day). Nil means time.Now; a test injects a fixed instant so the rows are
	// reproducible.
	Now func() time.Time
	// Mirror is the mirror's read side (ADR-0056 §1, issue 07): which Libraries
	// here came over a Link, whether the Server behind each is reachable, and the
	// entity→Library resolution the writer guards need. *store.DB satisfies it;
	// nil in a narrow unit test, and nothing is then linked.
	Mirror LinkedLibraryReader
	// Links is the receiving half of linking (ADR-0055, ADR-0056): the Links this
	// Server holds against other households' Servers, and the flow that redeems an
	// invite into one. It owns the dialer choice and the credential; the API layer
	// only pastes strings at it.
	//
	// May be nil in narrow unit tests, and the /links routes then answer 503 with a
	// message rather than a 404 that reads identically to a typo'd path.
	Links *link.Service
	// ScanScope resolves a Targeted scan's folder set from a browsable entity
	// (ADR-0030, per-entity POST /{titles|shows|albums|artists}/{id}/scan). *store.DB
	// satisfies it; nil in narrow unit tests that don't exercise targeted scanning.
	ScanScope ScanScopeResolver
	// Providers is the DB-backed metadata-provider settings store (Admin-scope
	// /settings/metadata-providers). *store.DB satisfies it. May be nil in narrow
	// unit tests that don't exercise the settings surface.
	Providers ProviderSettingsStore
	// ProviderManager rebuilds + hot-swaps the running Enrichment provider after a
	// settings save (metadata-providers 02). The PUT handler calls Reload; nil
	// leaves persistence working without the runtime swap.
	ProviderManager *enrich.Manager
	// MetadataCredentialSource reports WHICH layer of ADR-0032's default-credential
	// precedence chain currently supplies the metadata key — "operator" (the
	// operator's own BYOK key), "rotation" / "bootstrap" (a default credential that
	// shipped with an official build), or "none" (a build-from-source binary with no
	// keys at all). It exists for the first-run consent prompt, which must be able to
	// say whose key it is about to use: on a pre-compiled binary or Docker image the
	// answer is "ours, baked in", and an operator consenting to external calls
	// deserves to be told that and pointed at BYOK. The app wires it to a closure
	// over config.Config.ResolveTMDBKey so the precedence chain is derived in ONE
	// place; nil (every narrow unit test) omits the field and the SPA renders
	// source-neutral copy.
	MetadataCredentialSource func() string

	// SettingsChanged, when set, is poked by the settings PUT after a successful
	// save + Manager.Reload to wake the scheduled-enrich goroutine so a changed
	// EnrichInterval applies promptly (enrichment-runtime-settings). Nil-safe: a
	// unit test without the app wiring simply skips the wake.
	SettingsChanged func()

	// Per-Library Enrichment policy (ADR-0027, Admin-scope
	// /libraries/{id}/enrichment-policy). EnrichmentPolicy persists the sparse
	// policy; PolicyResolver derives the effective/inherited enablement for display
	// (*enrich.Manager satisfies it); ReEnrichLibrary invalidates the Library's
	// cached effective provider and kicks an immediate re-enrich. Each may be nil in
	// narrow unit tests that don't exercise the policy surface.
	EnrichmentPolicy EnrichmentPolicyStore
	PolicyResolver   EnrichmentPolicyResolver
	ReEnrichLibrary  func(libraryID string)

	// SubFetch is the external subtitle-fetch domain (ADR-0021, subtitles slice 05):
	// the "search online → pick → track appears" flow behind the captions menu. Nil
	// in narrow unit tests that don't exercise fetching.
	SubFetch *subfetch.Service
	// SubtitleProviders is the DB-backed subtitle-provider settings store (Admin-scope
	// /settings/subtitle-providers). *store.DB satisfies it. May be nil in narrow tests.
	SubtitleProviders SubtitleProviderSettingsStore
	// SubtitleProviderManager rebuilds + hot-swaps the running subtitle provider after
	// a settings save. The PUT handler calls Reload; nil leaves persistence working
	// without the runtime swap.
	SubtitleProviderManager *subfetch.Manager

	// Plugins is the registry of Plugins this server was composed with (ADR-0057):
	// the Built-ins the composition root registered, and later any Installed plugin.
	// It is what the provider settings surfaces render — the static facts about a
	// source live in its registration, never in the database — and it is a VALUE,
	// so a test composes a server with exactly the Plugins it means. Nil in narrow
	// unit tests reads as "no Plugins": the settings list is empty and every slug is
	// unknown, rather than a panic.
	Plugins *pluginapi.Registry

	// Lyrics answers a Track's lyrics, asking its Lyric providers the first time
	// the lyrics view is opened for a Track with no usable Local lyrics
	// (internal/lyricfetch). Nil in narrow tests, where GET /titles/{id}/lyrics
	// serves the Local lyrics alone.
	Lyrics *lyricfetch.Service
	// LyricProviderOrder persists the Admin's Lyric provider order (Admin-scope
	// /settings/lyric-providers). *store.DB satisfies it. May be nil in narrow
	// tests, and the route then answers 503.
	LyricProviderOrder LyricProviderOrderStore

	// MarkerFetch asks a played File's Marker providers the first time a session
	// reads its Markers (internal/markerfetch). Nil in narrow tests, where GET
	// /sessions/{id}/markers serves the stored Markers alone.
	MarkerFetch *markerfetch.Service

	// SeekPreviews reads a File's Seek preview record, and SeekPreviewsDir is where
	// its tile sheets live (<data>/seekpreviews/<fileID>/<n>.jpg). Both are nil/empty
	// in narrow tests, where no File has previews.
	SeekPreviews    SeekPreviewReader
	SeekPreviewsDir string
	// SeekPreviewGenerator is Seek preview generation, nil on a host with no usable
	// ffmpeg (GET reports it unavailable; retry and generate-now answer 503; DELETE
	// still works), and SeekPreviewAdmin
	// the store behind the admin routes (ADR-0070).
	SeekPreviewGenerator SeekPreviewGenerator
	SeekPreviewAdmin     SeekPreviewAdminStore

	// Online lists the Online sources, serves their pages and relays their media
	// (internal/onlinesource, ADR-0068). Nil in narrow tests, where every
	// /onlineSources route reads as "no source is enabled".
	Online *onlinesource.Service

	// EventSinks is the DB-backed Event sink settings store (Admin-scope
	// /settings/event-sinks). *store.DB satisfies it. May be nil in narrow tests,
	// which then read as "no sink has ever been configured".
	EventSinks EventSinkSettingsStore
	// EventSinkManager rebuilds + hot-swaps the live Event sinks after a settings
	// save (ADR-0057 decision 6). The PUT handler calls Reload; nil leaves
	// persistence working without the runtime swap.
	EventSinkManager *eventsink.Manager

	// InstalledPlugins reports the runtime state of the Installed plugins this
	// server loaded from disk (ADR-0058): whether each is still being called, and
	// the sentence that says why not. A Built-in has no such state — it either
	// compiled into this binary or it is not here — so this is joined onto the
	// settings response only for a slug the loader knows.
	//
	// Nil in a narrow test, and on a server with no Installed plugins, both of
	// which read as "every Plugin on this screen is a Built-in".
	InstalledPlugins InstalledPluginStatus

	// PluginManager installs, enables, disables, re-enables and uninstalls an
	// Installed plugin on a RUNNING server (ADR-0058, Admin-scope
	// /settings/plugins). *plugins.Manager satisfies it.
	//
	// Nil in a narrow test, and the /settings/plugins routes then answer 503 with a
	// sentence rather than a 404 that reads identically to a typo'd path. It is
	// separate from InstalledPlugins above because they answer different questions:
	// that one is "what is the loader's view of this slug", read by the Extension
	// points' own settings surfaces, and this one is the lifecycle.
	PluginManager PluginManager

	// Tailnet remote access (ADR-0043, Admin-scope /settings/tailscale).
	// TailnetSettings persists the four settings; Tailnet is the state machine the
	// GET reads live status from and the three verbs drive. Either may be nil in a
	// narrow unit test, and the routes then answer 503 with a message rather than a
	// 404 that reads identically to a typo'd path.
	TailnetSettings TailnetSettingsStore
	Tailnet         *tailnet.Manager

	// TrustedProxies is the operator's parsed OBELO_TRUSTED_PROXIES allowlist
	// (config.Config.TrustedProxyPrefixes). NIL — the zero value every narrow unit
	// test carries — trusts nothing, so X-Forwarded-For and X-Forwarded-Proto are
	// ignored and the peer address and r.TLS are the whole truth. See forwarded.go
	// for what a non-empty list changes and for why the direction of the walk is
	// the security property.
	TrustedProxies []netip.Prefix

	// SetupRequireClaim forces the first-Admin claim token for every origin
	// (OBELO_SETUP_REQUIRE_CLAIM, ADR-0072). False lets local-network requests
	// skip it.
	SetupRequireClaim bool

	// MarkerDetection is Marker detection (ADR-0065 §4): queued by a completed
	// scan and by an Admin's "detect markers now" on a Show. MarkerDetectionToggle
	// persists the per-Library toggle, which only a TV Library has. Either may be
	// nil in a narrow unit test: a scan then queues nothing, and the routes answer
	// 503.
	MarkerDetection       MarkerDetector
	MarkerDetectionToggle MarkerDetectionToggleStore

	// MarkerAutoSkip persists each User's auto-skip kinds (ADR-0065 §6), read by
	// /me/marker-auto-skip and by a session's Markers. Nil in a narrow unit test:
	// the route then answers 503 and every Marker is offered, never auto-skipped.
	MarkerAutoSkip MarkerAutoSkipStore

	// providerImages signs + serves the metadata-provider thumbnail proxy
	// (provider_image.go). Unexported on purpose: it is not a wiring choice a caller
	// gets to make. Handler builds it with a fresh per-boot key and threads THAT
	// instance into both halves — the candidate handlers that mint references and the
	// /providerImage route that verifies them — because a second instance would carry
	// a second key and would refuse every reference the first one signed.
	providerImages *providerImageProxy

	// SignInProviders is the ordered set of password-flow Sign-in providers
	// (ADR-0063, Admin-scope /settings/sign-in-providers). Nil in a narrow test,
	// and the route then answers 503 with a sentence.
	SignInProviders *signin.Source

	// SignInRedirect is the redirect flow of the Sign-in providers (ADR-0063
	// decision 2): the public /auth/redirect routes and the Admin screen's
	// verified flag. Nil in a narrow test, and the routes then answer 503.
	SignInRedirect *signin.Redirects

	// SignInRecheck is the periodic re-check of External identities and the
	// Admin's "re-sync now" (ADR-0063 decision 4), and GroupMappings the Admin's
	// Group mappings it applies. Nil in a narrow test, and the routes then answer
	// 503; the Users list then flags nobody.
	SignInRecheck *signin.Rechecker
	GroupMappings GroupMappingStore
	// OperatorAddrs are the host:port addresses the operator configured as fetch
	// targets (a LAN image mirror): the only first hops the provider-image proxy may
	// dial into private space. Nil exempts nothing.
	OperatorAddrs *safefetch.OperatorAddrs
}

// Handler builds the root http.Handler for the whole API, mounted at /api/v1.
// Unknown paths under the prefix return the standard NOT_FOUND envelope rather
// than Go's plain-text 404, so every response a client sees is well-formed.
func Handler(deps Deps) http.Handler {
	mux := http.NewServeMux()

	// One proxy (one per-boot signing key) for this process, captured by every
	// closure below through the deps copy. See provider_image.go.
	deps.providerImages = newProviderImageProxy(deps.OperatorAddrs)

	// Register /server for all methods and gate the method inside the handler:
	// a catch-all "/" route (below) would otherwise shadow ServeMux's built-in
	// 405 handling, so requireMethod gives us an enveloped 405 with an Allow
	// header for non-GET requests to a known path.
	mux.HandleFunc("/server", requireMethod(http.MethodGet, handleServerInfo(deps.Meta, deps.Auth, deps.Tailnet, deps.SetupRequireClaim)))

	// Authentication spine (ADR-0013, ADR-0015). Setup and login are public;
	// logout and the devices endpoints sit behind the bearer-auth middleware,
	// which attaches the authenticated identity to the request context.
	mux.HandleFunc("/setup", requireMethod(http.MethodPost, handleSetup(deps.Auth, deps.SetupRequireClaim)))
	mux.HandleFunc("/auth/login", requireMethod(http.MethodPost, handleLogin(deps.Auth)))
	mux.HandleFunc("/auth/logout",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleLogout(deps.Auth, deps.Events))))
	// POST /auth/media-cookie re-issues the ms_media cookie carrying the CURRENT
	// bearer's token (appletv-parity/12). Bearer-only (requireAuth), NOT
	// requireAuthAllowCookie: a lone ms_media cookie must not authorize re-issuing
	// itself. Advertised via the mediaCookieRefresh feature flag so clients gate on
	// the flag, never on a version.
	mux.HandleFunc("/auth/media-cookie",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleRefreshMediaCookie())))

	// Device authorization grant (ADR-0036): sign a TV in from a phone, so nobody
	// types a password on a remote. /code and /token are unauthenticated by
	// design — a TV that could authenticate would not need the flow — while
	// /approve is the authenticated half, and is the only one that decides
	// anything. See auth/device_code.go for why the codes carry the weight here.
	mux.HandleFunc("/auth/device/code",
		requireMethod(http.MethodPost, handleDeviceCode(deps.Auth)))
	mux.HandleFunc("/auth/device/token",
		requireMethod(http.MethodPost, handleDeviceToken(deps.Auth)))
	mux.HandleFunc("/auth/device/approve",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleDeviceApprove(deps.Auth))))
	mux.HandleFunc("/auth/device/preview",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleDevicePreview(deps.Auth))))

	// Linking, the sharing side (ADR-0055): another household's Server redeems the
	// one-time invite an Admin minted for a `remote` User, and receives an ordinary
	// Device-bound bearer. Unauthenticated for the same reason the device grant's
	// /token is — the caller has no credential here yet, which is what the invite
	// is FOR — and rate-limited per client IP inside the service. Advertised via
	// features.serverLinking, with the protocol version top-level on GET /server.
	mux.HandleFunc("/auth/link/redeem",
		requireMethod(http.MethodPost, handleRedeemLinkInvite(deps.Auth)))

	// GET /devices lists the caller's Devices.
	mux.HandleFunc("/devices",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, handleListDevices(deps.Auth))))
	// DELETE /devices/{id} revokes a Device (self or Admin).
	mux.HandleFunc("/devices/",
		requireMethod(http.MethodDelete, requireAuth(deps.Auth, handleDeleteDevice(deps.Auth, deps.Events))))

	// User management (ADR-0010 admin scope): create/list/get/delete Users and
	// reset passwords. Every route is Admin-only — requireAdmin layers on
	// requireAuth, which attaches the identity. Method dispatch happens inside the
	// handlers because both subtrees serve more than one method (POST/GET on the
	// collection; GET/DELETE on a single User, PUT on its /password sub-resource).
	mux.HandleFunc("/users",
		requireAuth(deps.Auth, requireAdmin(handleUsersCollection(deps))))
	mux.HandleFunc("/users/",
		requireAuth(deps.Auth, requireAdmin(handleUserSubtree(deps))))

	// Linking, the RECEIVING side (ADR-0055, ADR-0056; issue 06). An Admin pastes
	// the one string a friend sent and this Server holds the credential from then
	// on: POST /links, GET /links, POST /links/{id}/rekey, DELETE /links/{id}.
	// Admin-only — a Link is the household's relationship with another household,
	// not a per-User one — and advertised via features.linkedLibraries, which is
	// what tells a client to expect the linked/available fields (issue 07).
	//
	// The counterpart routes for the SHARING side are /users/{id}/invite and
	// /auth/link/redeem above; both halves ship in one binary because every Server
	// can be either side, but nothing here is reachable by the other one.
	mux.HandleFunc("/links",
		requireAuth(deps.Auth, requireAdmin(handleLinksCollection(deps))))
	mux.HandleFunc("/links/",
		requireAuth(deps.Auth, requireAdmin(handleLinkSubtree(deps))))

	// Library management (ADR-0010 admin scope). Every route is Admin-only:
	// requireAdmin layers on requireAuth, which attaches the identity. Method
	// dispatch happens inside the handlers because both subtrees serve more than
	// one method. POST/GET on the collection; GET/DELETE on a single Library.
	mux.HandleFunc("/libraries",
		requireAuth(deps.Auth, handleLibrariesCollection(deps)))
	// The /libraries/ subtree carries both Admin single-Library ops
	// (GET/DELETE /libraries/{id}) and the authenticated browse/scan
	// sub-resources (/libraries/{id}/titles, /libraries/{id}/scan). A single
	// dispatcher routes by sub-resource so each leaf applies its own auth scope
	// (scan POST is Admin; browse + status are any authenticated User).
	mux.HandleFunc("/libraries/",
		requireAuth(deps.Auth, handleLibrarySubtree(deps)))

	// The /titles/ subtree serves these leaves (all authenticated):
	//   GET  /titles/{id}            → one Title with nested Editions/Files/Streams
	//   GET  /titles/{id}/artwork/.. → local artwork bytes (bearer OR media cookie)
	//   POST /titles/{id}/playback   → direct-play negotiation (ADR-0003 tier 1)
	//   PUT  /titles/{id}/watchState → manual watched/unwatched toggle
	// The dispatcher applies auth PER LEAF (not an outer requireAuth) because the
	// artwork GET must also accept the media cookie (browser <img>), while every
	// other leaf stays bearer-only.
	mux.HandleFunc("/titles/", handleTitleSubtree(deps))

	// The Online source routes (ADR-0068): the tile list, and /onlineSources/{id}/…
	// for a source's page, thumbnails and playback. Their own endpoints, never part
	// of the home response.
	mux.HandleFunc("/onlineSources", requireMethod(http.MethodGet, requireAuth(deps.Auth, handleOnlineSources(deps))))
	mux.HandleFunc(onlineSourcesPrefix, handleOnlineSourceSubtree(deps))

	// TV browse hierarchy (issue tv-music/01), both authenticated GETs:
	//   GET /shows/{id}/seasons   → a Show's Seasons (ordered, hidden excluded)
	//   GET /seasons/{id}/episodes → a Season's Episodes (Titles)
	// Access control is 404-not-403 (a Show/Season in no accessible Library is
	// hidden), exactly like Movies. An unknown id is also 404.
	//   GET /shows/{id}/artwork/{role}    → fetched Show poster/backdrop (cookie ok)
	//   GET /seasons/{id}/artwork/{role}  → fetched Season poster (cookie ok)
	// The subtree dispatchers apply auth per leaf so the artwork GET accepts the
	// media cookie (browser <img>) while the listings stay bearer-only.
	mux.HandleFunc("/shows/", handleShowSubtree(deps))
	mux.HandleFunc("/seasons/", handleSeasonSubtree(deps))

	// Music browse hierarchy (issue tv-music/03), all authenticated:
	//   GET /artists/{id}/albums  → an Artist's Albums (ordered, hidden excluded)
	//   GET /albums/{id}/tracks   → an Album's Tracks (Titles) in disc/track order
	//   GET /albums/{id}/artwork  → the Album's local cover image (cookie-capable
	//                               so a browser <img> can load it)
	// Access control is 404-not-403 (an Artist/Album in no accessible Library is
	// hidden), exactly like Movies/TV. An unknown id is also 404.
	//   GET /artists/{id}/artwork/{role} → fetched Artist image (cookie ok)
	mux.HandleFunc("/artists/", handleArtistSubtree(deps))
	mux.HandleFunc("/albums/", handleAlbumSubtree(deps))

	// Cast headshots (cast-photos/01), cookie-capable so a browser <img> loads a
	// face with only the media cookie:
	//   GET /people/{personRef}/artwork/{role}  → fetched person headshot bytes
	// A person is not a catalog entity with a Library; access follows the Titles
	// that credit the ref (a person only reachable through an inaccessible Library
	// is hidden as 404), and an unknown/photoless ref is also 404. Auth is applied
	// per leaf so the GET accepts the media cookie, mirroring the artwork subtrees.
	mux.HandleFunc("/people/", handlePersonSubtree(deps))

	// Playback session lifecycle (ADR-0004 progressive byte-range). The dispatcher
	// applies auth PER LEAF because GET {id}/stream must also accept the media
	// cookie (browser <video>), while POST {id}/progress and DELETE {id} stay
	// bearer-only. Ownership is enforced inside the handlers (another User's
	// session is hidden as 404). GET {id}/stream serves the File bytes with Range
	// support; DELETE {id} is the clean stop.
	mux.HandleFunc("/sessions/", handleSessionSubtree(deps))

	// GET /stream/{streamToken}/stream and /stream/{streamToken}/hls/{file}: the
	// SAME session media as the /sessions/{id}/… routes above, authenticated by a
	// session-scoped stream token carried in the URL PATH
	// (.scratch/session-stream-tokens). It exists for the player that hands the URL
	// to somebody else and lets THEM fetch it — an AirPlay receiver is a television
	// that will set no Authorization header and carry no ms_media cookie.
	//
	// The token is in the PATH and not a query parameter, and that is not a style
	// choice: every playlist this server emits uses bare relative URIs, which a
	// player resolves against the playlist URL with the query string DISCARDED — so
	// "?token=" would authenticate the manifest and 401 every segment under it. The
	// path prefix carries down to the segments for free, so ZERO playlist bytes
	// change. See stream_routes.go before "tidying" this into a query parameter; the
	// breakage only shows on a real receiver.
	//
	// GET and HEAD, plus the CORS OPTIONS preflight, and the method is checked
	// before the token so the refusal cannot be used as a validity oracle. Keep this
	// a plain path pattern: a method-pattern route ("GET /stream/") would 405 the
	// OPTIONS preflight before the dispatcher could answer it, breaking Cast. Auth lives inside the dispatcher rather than in a
	// middleware because this credential answers a dead token with an
	// existence-hiding 404, not the 401 the bearer/cookie middlewares produce.
	mux.HandleFunc("/stream/", handleStreamTokenSubtree(deps))

	// GET /relay/{sessionId}/{the sharer's path tail}: the media of a session that
	// is playing a Title from a LINKED Library (ADR-0056 §5). The bytes are on
	// another household's Server; this Server negotiated with it under the Link's
	// credential and rewrote every URL in its answer onto this route, preserving
	// the remote path tail so relative playlist URIs keep resolving. Bearer or the
	// media cookie, bound to the local Session's User — the same middleware the
	// /sessions media GETs use; the stream token reaches the same bytes through its
	// own route above. See relay_handlers.go.
	mux.HandleFunc(relayRoutePrefix, handleRelaySubtree(deps))

	// Collections (collections-playlists 01): Admin-curated, shared groupings of
	// Titles. Writes (POST/PUT/DELETE on the Collection and its items) are Admin
	// scope; reads (GET list/detail) are any authenticated User. A `/collections`
	// + `/collections/` pair mirrors the `/libraries` dispatcher, routing by
	// sub-resource and gating each leaf's scope inside the handler. Reads return
	// FULL membership in this slice (the per-viewer access filter is issue 02).
	mux.HandleFunc("/collections",
		requireAuth(deps.Auth, handleCollectionsCollection(deps)))
	mux.HandleFunc("/collections/",
		requireAuth(deps.Auth, handleCollectionSubtree(deps)))

	// Playlists (collections-playlists 03): User-owned, ordered, single-media-kind
	// queues. Every route is public scope with the caller as owner — no Admin
	// override. A `/playlists` + `/playlists/` pair mirrors the `/collections`
	// dispatcher; ownership is enforced inside each handler and a foreign Playlist
	// is hidden as 404 (like another User's playback session). The GET detail leaf
	// is wrapped with requireScope inside the subtree so member resolution uses the
	// caller's (== owner's) access Scope. Ordering ops (reorder, remove-by-item-id)
	// land in issue 04.
	mux.HandleFunc("/playlists",
		requireAuth(deps.Auth, handlePlaylistsCollection(deps)))
	mux.HandleFunc("/playlists/",
		requireAuth(deps.Auth, handlePlaylistSubtree(deps)))

	// Favorites: per-User marks on music Albums and Tracks. Authenticated; every
	// route acts on the caller's own list. `/favorites` lists, `/favorites/{id}`
	// adds (PUT) or removes (DELETE) — {id} is an Album id or a Track Title id.
	mux.HandleFunc("/favorites",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, requireScope(deps.Access, handleListFavorites(deps)))))
	mux.HandleFunc("/favorites/",
		requireAuth(deps.Auth, handleFavoriteSubtree(deps)))

	// Watchlist (watchlist 01): the per-User system Playlist, addressed by NAME
	// rather than id — the server resolves (and lazily seeds) "the caller's
	// Watchlist" on every touch. Owner == caller like /playlists; the GET detail
	// resolves the caller's access Scope inside the handler.
	mux.HandleFunc("/watchlist",
		requireAuth(deps.Auth, handleWatchlist(deps)))
	mux.HandleFunc("/watchlist/",
		requireAuth(deps.Auth, handleWatchlistSubtree(deps)))

	// Metadata-provider settings (ADR-0010 admin scope, metadata-providers 02).
	// Every route is Admin-only — requireAdmin layers on requireAuth. Method +
	// sub-resource dispatch happen inside the handler (like /users): GET/PUT on the
	// collection, POST on the {slug}/test leaf.
	mux.HandleFunc("/settings/",
		requireAuth(deps.Auth, requireAdmin(handleSettingsSubtree(deps))))

	// GET /transcoding: the admin-only transcode-observability snapshot (ADR-0029) —
	// resolved backend (+ its degraded story), live transcode load, and best-effort
	// GPU telemetry. Read-only; requireAdmin over requireAuth like /settings/. A
	// non-admin gets 403, not a filtered view.
	mux.HandleFunc("/transcoding",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, requireAdmin(handleTranscoding(deps)))))

	// GET /filesystem/directories: Admin-only host directory browser used when
	// picking Library root folders. Strictly honors the OS permissions of the user
	// running obelo-server.
	mux.HandleFunc("/filesystem/directories",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, requireAdmin(handleFilesystemDirectories()))))

	// GET /files/{id}/download: the sessionless direct-file stream behind the
	// "Open in VLC" affordance. Auth is bearer OR ?token= (an external player on a
	// downloaded .xspf cannot send a header or the media cookie). Original bytes,
	// byte-range capable; no Playback session is involved.
	mux.HandleFunc("/files/", handleFileSubtree(deps))

	// GET /home: the per-User computed Home surface — Continue Watching +
	// Recently Added rows (issue 08). Authenticated; computed, never stored.
	mux.HandleFunc("/home",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, requireScope(deps.Access, handleHome(deps)))))

	// GET /search?q=: cross-kind search (issue tv-music/04) — Movies, Shows,
	// Artists/Albums, and (drilling in) Episodes/Tracks in one grouped response,
	// access-filtered (hidden excluded) exactly like browse. Authenticated.
	mux.HandleFunc("/search",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, requireScope(deps.Access, handleSearch(deps)))))

	// GET /providerImage?ref=: the metadata-provider thumbnail proxy behind the admin
	// Edit-item pickers (provider_image.go). It exists so the browser never contacts
	// TMDB / the Cover Art Archive / fanart.tv itself (ADR-0001), which is also what
	// lets the CSP say img-src 'self' (internal/webui/webui.go).
	//
	// Cookie-capable because it is an <img src> (no Authorization header possible),
	// Admin-only because the pickers are, and read-only. The ?ref= is NOT a URL the
	// caller chooses — it is an HMAC-signed reference this process minted when it
	// emitted the candidate. Read the header comment in provider_image.go before
	// touching the parameter; a plain ?url= here would be an open proxy.
	mux.HandleFunc(providerImagePath,
		requireMethod(http.MethodGet,
			requireAuthAllowCookie(deps.Auth, requireAdmin(handleProviderImage(deps.providerImages)))))

	// GET /events: the single server→client SSE stream (ADR-0016). Cookie-capable
	// auth because a browser EventSource cannot set an Authorization header (same
	// rationale as the media GETs); native clients may use the bearer header.
	mux.HandleFunc("/events",
		requireMethod(http.MethodGet, requireAuthAllowCookie(deps.Auth, requireScope(deps.Access, handleEvents(deps.Events, deps.Auth, deps.Access)))))

	// Sign-in providers (ADR-0063): GET/PUT /settings/sign-in-providers, the order
	// a login asks the password-flow Sign-in providers in after the Local password.
	// Admin-only. An exact pattern, so it wins over the /settings/ subtree above
	// without that dispatcher knowing it exists.
	mux.HandleFunc("/settings/sign-in-providers",
		requireAuth(deps.Auth, requireAdmin(handleSignInProviders(deps))))
	// Each provider's Group mapping, re-check interval and "re-sync now". See
	// group_mapping_handlers.go.
	mux.HandleFunc("/settings/sign-in-providers/",
		requireAuth(deps.Auth, requireAdmin(handleSignInProviderSubtree(deps))))

	// The redirect flow (ADR-0063 decisions 2 and 8), web-only. Public for the
	// reason /auth/login is: the caller has no session yet. See
	// sign_in_redirect_handlers.go.
	mux.HandleFunc("/auth/sign-in-providers",
		requireMethod(http.MethodGet, handleRedirectSignInProviders(deps)))
	mux.HandleFunc("/auth/redirect/start",
		requireMethod(http.MethodPost, handleRedirectSignInStart(deps)))
	mux.HandleFunc("/auth/redirect/callback",
		requireMethod(http.MethodPost, handleRedirectSignInCallback(deps)))
	// Attaching an External identity to the caller's own User (ADR-0063
	// decision 3), by either flow, and the re-authentication an attach needs.
	// Authenticated: the User is always the caller. See
	// external_identity_handlers.go.
	mux.HandleFunc("/auth/external-identities",
		requireMethod(http.MethodGet, requireAuth(deps.Auth, handleExternalIdentities(deps))))
	mux.HandleFunc("/auth/external-identities/password",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleAttachPasswordIdentity(deps))))
	mux.HandleFunc("/auth/redirect/attach/start",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleAttachRedirectStart(deps))))
	mux.HandleFunc("/auth/redirect/attach/callback",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleAttachRedirectCallback(deps))))
	mux.HandleFunc("/auth/reauth/password",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleReauthPassword(deps))))
	mux.HandleFunc("/auth/redirect/reauth/start",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleReauthRedirectStart(deps))))
	mux.HandleFunc("/auth/redirect/reauth/callback",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleReauthRedirectCallback(deps))))

	// POST /me/password: the caller changes their own Local password. See
	// password_handlers.go.
	mux.HandleFunc("/me/password",
		requireMethod(http.MethodPost, requireAuth(deps.Auth, handleChangeOwnPassword(deps))))

	// GET/PUT /me/marker-auto-skip: the caller's own auto-skip kinds (ADR-0065 §6).
	// Any authenticated User, and only ever their own.
	mux.HandleFunc("/me/marker-auto-skip",
		requireAuth(deps.Auth, handleMarkerAutoSkip(deps)))

	// Catch-all: anything not matched returns the standard NOT_FOUND envelope.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// ServeMux routed here because no pattern matched. If the path exists
		// but the method is wrong, net/http's mux would have returned 405 with
		// an Allow header; this handler covers genuinely unknown paths.
		writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
	})

	// Mount under the version prefix and strip it so handlers register clean
	// paths ("/server"). The trailing-slash redirect for the bare prefix is
	// handled by registering both forms.
	root := http.NewServeMux()
	root.Handle(APIPrefix+"/", http.StripPrefix(APIPrefix, mux))
	root.HandleFunc(APIPrefix, func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
	})

	// Anything outside /api/v1 entirely.
	root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
	})

	// Settle who the client is and whether their hop was encrypted BEFORE any
	// route runs, so every handler below reads one already-made decision instead of
	// re-deriving trust from raw headers (forwarded.go). Outermost on purpose: the
	// 404 branches above are the only things it wraps needlessly, and a middleware
	// applied per-route is a middleware somebody forgets on the next route.
	return resolveRequestOrigin(deps.TrustedProxies, root)
}

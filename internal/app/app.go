// Package app wires the modules into a running server: config -> store
// (open + migrate) -> server metadata -> HTTP API. Both the cmd binary and the
// test harness boot through here, so production and tests exercise identical
// wiring (the testing goal of the PRD).
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/api"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/bglane"
	"github.com/goozakdev/obelo-server/internal/builtins"
	"github.com/goozakdev/obelo-server/internal/bundled"
	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/config"
	"github.com/goozakdev/obelo-server/internal/enrich"
	"github.com/goozakdev/obelo-server/internal/events"
	"github.com/goozakdev/obelo-server/internal/eventsink"
	"github.com/goozakdev/obelo-server/internal/gpu"
	"github.com/goozakdev/obelo-server/internal/library"
	"github.com/goozakdev/obelo-server/internal/link"
	"github.com/goozakdev/obelo-server/internal/lyricfetch"
	"github.com/goozakdev/obelo-server/internal/markerdetect"
	"github.com/goozakdev/obelo-server/internal/markerfetch"
	"github.com/goozakdev/obelo-server/internal/match"
	"github.com/goozakdev/obelo-server/internal/onlinesource"
	"github.com/goozakdev/obelo-server/internal/organize"
	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/plugins"
	"github.com/goozakdev/obelo-server/internal/rotation"
	"github.com/goozakdev/obelo-server/internal/safefetch"
	"github.com/goozakdev/obelo-server/internal/scanner"
	"github.com/goozakdev/obelo-server/internal/seekpreview"
	"github.com/goozakdev/obelo-server/internal/server"
	"github.com/goozakdev/obelo-server/internal/signin"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/subfetch"
	"github.com/goozakdev/obelo-server/internal/tailnet"
	"github.com/goozakdev/obelo-server/internal/transcode"
	"github.com/goozakdev/obelo-server/internal/webui"
	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// relayEndTimeout bounds the courtesy call that ends a relayed session on the
// sharing Server (ADR-0056 §5). It is short on purpose: nobody is waiting for it,
// the local session is already gone, and the sharer's own idle reaper ends the
// stream anyway — so a friend's Server that has become unreachable must not hold
// a goroutine here for anything like as long as a real request would.
const relayEndTimeout = 10 * time.Second

// App is a fully wired server: an http.Handler ready to serve, plus the
// resources it owns so callers can shut it down cleanly.
type App struct {
	Config   config.Config
	DB       *store.DB
	Auth     *auth.Service
	Library  *library.Service
	Scanner  *scanner.Service
	Catalog  *catalog.Service
	Match    *match.Service
	Playback *playback.Service
	// Online is the Online source provider's host half (ADR-0068): the tiles, the
	// pages, the thumbnail proxy and the relayed plays. Nothing it holds survives a
	// restart.
	Online   *onlinesource.Service
	Enrich   *enrich.Service
	Organize *organize.Service
	SubFetch *subfetch.Service
	Events   *events.Broker
	Handler  http.Handler

	// Identity is this Server's stable id + display name (ADR-0034). Exposed so the
	// mDNS advertiser and the handshake advertise the same values — cmd/obelo
	// owns the advertiser because only it knows the listen address, but the
	// identity is resolved here, once.
	Identity server.Identity

	// providerManager rebuilds + hot-swaps the running Enrichment provider and owns
	// the per-Library effective-provider cache (ADR-0027). Held here so a policy
	// change can invalidate the affected Library's cache before its re-enrich.
	providerManager *enrich.Manager

	// enrichQueue feeds the enrich worker; the scan auto-trigger, the scheduled
	// enrich, a policy change and the Admin's manual POST enqueue (Library id +
	// Mode) onto it. A policy change enqueues ModeFull (re-enrich every Title so the
	// change is visible); the scan/sweep triggers enqueue ModeNew; the manual pass
	// carries whichever mode was asked for. Nil when no enrich worker runs.
	enrichQueue chan enrichRequest
	// enrichWorkerUp reports whether runEnrichWorker is actually draining that
	// queue. Without it "enqueue" is a silent no-op on a server with no worker — the
	// operator presses the button and nothing happens, forever, with no message
	// (ADR-0051 amendment). Read by every start; flipped by the worker itself, so a
	// shut-down App answers honestly too.
	enrichWorkerUp atomic.Bool
	// enrichPasses is the IN-MEMORY status of Enrichment passes, keyed by Library
	// (enrich_pass.go): what is running, how far along, and what the last finished
	// pass came to. Deliberately not a table — see enrich.PassStatus. Guarded by
	// enrichMu.
	enrichMu     sync.Mutex
	enrichPasses map[string]*enrichPassState
	// relayEnds tracks the courtesy "end the shared session" calls a session end
	// fires on the sharing Server, so Close waits for them (each is bounded by
	// relayEndTimeout) before the link Service and DB they use go away.
	relayEnds *sync.WaitGroup
	// enrichReschedule wakes the scheduled-enrich goroutine so a saved
	// EnrichInterval change applies promptly (enabling from 0, or shrinking a long
	// interval, takes effect immediately rather than on the next tick). Buffered
	// size 1: the settings PUT pokes it non-blockingly via SettingsChanged.
	enrichReschedule chan struct{}

	// keyRotator polls the optional rotation endpoint for replacement default keys
	// (ADR-0032, layer 2) and applies them to the running provider. Nil when the
	// channel is disabled (build-from-source with no enc key, OBELO_KEY_ROTATION=
	// off, no URL, or full BYOK). rotationWake pokes its loop so a just-granted
	// consent triggers a fetch promptly (buffered size 1, coalescing like
	// enrichReschedule); rotationDone closes when the loop exits.
	keyRotator   *keyRotator
	rotationWake chan struct{}
	rotationDone chan struct{}

	// tailnetMgr is the Tailnet node's state machine (ADR-0043): the one place the
	// node is started and stopped, driven by boot, by the settings PUT, and by the
	// connect/disconnect/forget verbs. Never nil, and inert while the feature is off.
	// Reached from outside through Tailnet().
	tailnetMgr *tailnet.Manager

	// sinkManager and sinkTranslator are the Event sink half of the Plugin system
	// (ADR-0057 decision 6): the manager owns the "read settings → build → swap the
	// live sinks" cycle the settings PUT calls Reload on, and the translator holds
	// the Broker subscription the curated events are derived from. Both are stopped
	// before the Broker goes, for the Tailnet's reason — nothing may be left
	// publishing into, or subscribed to, a closed Broker.
	sinkManager    *eventsink.Manager
	sinkTranslator *eventsink.Translator

	// installedPlugins is the Installed half of the Plugin system (ADR-0058): every
	// Plugin found under <dataDir>/plugins at boot, the refused ones included, each
	// holding its compiled module and the state that decides whether this server is
	// still willing to call it. Closed with the App so no wasm runtime outlives the
	// process that built it.
	installedPlugins *plugins.Set

	// pluginManager installs, enables, disables and uninstalls an Installed plugin
	// on a RUNNING server (issue 10). It owns the live Set from here on —
	// installedPlugins above is only what boot found — so Close releases the
	// runtimes through it and never through the boot-time value, which an install
	// will have replaced.
	pluginManager *plugins.Manager

	// markerDetector is Marker detection (ADR-0065 §4): the one worker that
	// listens to a TV Library's Seasons after a scan, yielding to Transcodes.
	// Closed with the App before the DB, killing any decoder in flight.
	markerDetector *markerdetect.Detector

	// seekPreviews is Seek preview generation (ADR-0070): the one worker that cuts
	// each video File of a Movie or TV Library into tile sheets after a scan,
	// yielding to Transcodes, ahead of Marker detection in their shared lane. Nil
	// without ffmpeg. Closed with the App before the DB, killing any decoder in
	// flight.
	seekPreviews *seekpreview.Generator

	// markerFetch asks the Marker providers about a played File in the
	// background. Closed with the App before the DB and the Plugins, ending any
	// asking in flight.
	markerFetch *markerfetch.Service

	// Background-goroutine lifecycle: cancel stops every long-running goroutine
	// (the periodic scan, the session reaper, the enrich worker + scheduled
	// enrich); each closes its done channel once it has fully exited, so Close
	// shuts them down cleanly. A goroutine that was never started leaves its done
	// channel nil (skipped by Close).
	// linkSyncer keeps every linked Library's mirror fresh (ADR-0056 §4): one
	// goroutine per Link holding that sharer's /events subscription and running the
	// periodic sweep. Nil on a build wired without linking; Close stops it before
	// the Broker goes, so a last state transition still has somewhere to land.
	linkSyncer *link.Syncer

	// signInRecheck re-checks External identities between sign-ins (ADR-0063
	// decision 4). Its loop has its own cancel, stopped by Close.
	signInRecheck *signin.Rechecker
	recheckCancel context.CancelFunc
	recheckDone   chan struct{}

	// tokenSweepDone closes when the stream-token sweeper exits; it runs under the
	// re-check's context, so recheckCancel stops it too.
	tokenSweepDone chan struct{}

	cancel          context.CancelFunc
	schedDone       chan struct{}
	reaperDone      chan struct{}
	enrichDone      chan struct{}
	enrichSchedDone chan struct{}
}

// Option overrides a wiring decision at boot. The only overridable seams today
// are the two Enrichment network boundaries (MetadataProvider + ArtworkFetcher),
// so the black-box tests can inject fakes and drive enrichment with zero network
// while production wires the real TMDB provider + HTTP fetcher. Mirrors how the
// scanner takes a Prober; kept as functional options so adding a seam later
// doesn't churn the signature.
type Option func(*options)

type options struct {
	metadataProvider enrich.MetadataProvider
	artworkFetcher   enrich.ArtworkFetcher
	providerBuilder  enrich.BuildFunc
	// metadataPlugins are extra Metadata provider Plugins registered alongside the
	// Built-ins (ADR-0057). It is the seam for "a Plugin this binary does not ship":
	// a test registers one and the real Catalog, builder, settings API and
	// Enrichment policy then treat it exactly as they treat a Built-in, which is the
	// only honest way to check that decision 4 holds.
	metadataPlugins []pluginapi.MetadataProviderRegistration
	// pluginOptions tunes the Installed-plugin loader (ADR-0058). The zero value
	// is production: a ten-second per-call budget, a one-mebibyte fetch cap and
	// three consecutive failures before a Plugin is disabled. A test shortens the
	// call budget so a guest that never returns can be observed being stopped
	// without the suite waiting half a minute for it.
	pluginOptions plugins.Options
	// pluginSourcesMayBePrivate drops the address check on a URL install (issue
	// 10). TESTS ONLY: the suite serves its fixture plugin from an httptest.Server
	// on 127.0.0.1 and there is no hermetic public address to serve it from. In
	// production a pasted URL that resolves into loopback/RFC1918/link-local space
	// is refused, because a plugin is code this server will run.
	pluginSourcesMayBePrivate bool
	// pluginFetchesExemptAt are host:port addresses a guest's fetch treats as the
	// operator's own (plugins.Options.ExemptFetchAddrs). TESTS ONLY: the suite
	// serves a Lyric or Marker plugin's default source from an httptest.Server on
	// 127.0.0.1, which a manifest default may not reach. Nothing but
	// WithPluginFetchesExemptAt sets it; no config value or environment variable
	// is read into it.
	pluginFetchesExemptAt []string
	// subtitleProviderBuilder overrides how the subtitle-fetch Manager composes a
	// SubtitleProvider from settings (default: subfetch.BuildProvider). It is the
	// test seam for the fetch flow: a black-box test maps settings → a fake
	// provider, so a fetch drives the whole flow with ZERO network.
	subtitleProviderBuilder subfetch.BuildFunc
	// detector overrides the setup-time hardware-accel Detector (default:
	// transcode.NewDetector). It is the test seam for the transcoding-observability
	// backend projection: a StaticDetector pins the resolved {active, requested,
	// reason, degraded} outcome so the degraded/HW-active states can be asserted on
	// a GPU-less box (the real detector only ever resolves to CPU without hardware).
	detector transcode.Detector
	// availability overrides the setup-time ffmpeg-availability probe (default:
	// transcode.NewAvailabilityProbe). It is the test seam for the handshake's
	// features.transcode flag AND for the no-ffmpeg failure path: pinning a
	// transcode.StaticAvailability decides both what the server advertises and which
	// binary the Runner tries to spawn, so a test can assert the flag in EITHER
	// direction — and that the advertisement matches the behaviour — on a box that
	// does have ffmpeg as well as one that does not.
	availability transcode.AvailabilityProbe
	// gpuProbe overrides the best-effort GPU-telemetry probe (default: the
	// nvidia-smi probe). It is the test seam for the /transcoding gpu block: a fake
	// returns fixed telemetry or "unavailable" so the endpoint is exercised across
	// every availability state without a real GPU.
	gpuProbe gpu.Probe
	// rotationURL / rotationEncKey override the key-rotation endpoint URL and its
	// decryption key (ADR-0032). Production sources the URL from config and the enc
	// key from the build-injected config.AppEncKey(); a black-box test injects a stub
	// URL + a known key so it can drive the full fetch→decrypt→cache→propagate path
	// (including a rotated key picked up on the next poll) with no deployed Worker and
	// no ldflags injection. A non-empty rotationURL marks the override as active.
	rotationURL    string
	rotationEncKey string
	// tailnetNode is the Tailnet node (ADR-0043), and it is ALWAYS injected — there
	// is no default here on purpose. cmd/obelo passes tailnet.NewNode(), which is the
	// `tsnet` adapter under `-tags tailscale` and a stub that answers ErrNoNode
	// without it; the test harness passes the package's Fake. Constructing one here
	// would put a real node behind every test in the suite, one enabled setting away
	// from trying to join somebody's Tailnet, so this stays nil unless a caller says
	// otherwise — and a nil node answers ErrNoNode exactly as the stub does.
	tailnetNode tailnet.Node
	// noEnrichWorker suppresses the background enrich worker, and enrichQueueSize
	// overrides its queue depth (default enrichQueueDepth). Both exist for ONE
	// reason: the two states in which starting a pass cannot become a pass —
	// "nobody is draining the queue" and "the queue is full" — are unreachable in a
	// running server, and both used to be answered with silence. ADR-0051's
	// amendment says an operator who presses a button must be told what happened,
	// which makes those branches load-bearing; a branch nobody can run is a promise
	// nobody has checked. Production sets neither.
	noEnrichWorker  bool
	enrichQueueSize int
	// tailnetAuthKey overrides where the pre-authorized join key comes from
	// (default: tailnet.EnvAuthKey, i.e. OBELO_TAILSCALE_AUTHKEY read at join time).
	// A test injects a known value so it can then prove that value reaches no table,
	// no log line, and no API response.
	tailnetAuthKey func() string
	// markerAnalyzer overrides how Marker detection listens to a File (default:
	// markerdetect.FFmpeg with the resolved ffmpeg binary). The test harness pins
	// one that decodes nothing, so the many TV fixtures scanned across the suite
	// do not each spawn decoders; a detection test injects a recording one, or the
	// real one.
	markerAnalyzer markerdetect.Analyzer
	// seekPreviewExtractor overrides how Seek preview generation decodes a frame
	// (default: the ffmpeg binary).
	seekPreviewExtractor seekpreview.Extractor
	// noSeekPreviews leaves Seek preview generation off altogether (tests).
	noSeekPreviews bool
	// onlineSourceClient carries the Online source relay's upstream fetches
	// (thumbnails and relayed media). nil is production: a default transport, under
	// the https and private-address redirect policy. A test supplies the client that
	// trusts its fake https media host.
	onlineSourceClient *http.Client
	// onlineSourceRunner replaces the ffmpeg Runner an Online item's encode runs
	// under, and onlineSourceMediaExempt lists the host:port addresses whose
	// private-address check the first-URL judgment skips. TESTS ONLY: the suite's
	// fake media host is a loopback httptest server and its encode must not spawn
	// the real ffmpeg at an address with a self-signed certificate.
	onlineSourceRunner      transcode.Runner
	onlineSourceMediaExempt []string
}

// WithOnlineSourceRunner sets the Runner Online ffmpeg encodes run under (tests).
func WithOnlineSourceRunner(r transcode.Runner) Option {
	return func(o *options) { o.onlineSourceRunner = r }
}

// WithOnlineSourceMediaExemptAt skips the private-address check of the first-URL
// judgment for these host:port addresses (tests). https and the manifest allowlist
// still apply to them.
func WithOnlineSourceMediaExemptAt(addrs ...string) Option {
	return func(o *options) { o.onlineSourceMediaExempt = append(o.onlineSourceMediaExempt, addrs...) }
}

// WithOnlineSourceClient sets the HTTP client the Online source relay fetches
// upstream bytes with (tests). The redirect policy is applied on top of it, so a
// client cannot be given one that follows a redirect into a private address.
func WithOnlineSourceClient(c *http.Client) Option {
	return func(o *options) { o.onlineSourceClient = c }
}

// WithSeekPreviewExtractor overrides how Seek preview generation decodes a frame (tests).
func WithSeekPreviewExtractor(x seekpreview.Extractor) Option {
	return func(o *options) { o.seekPreviewExtractor, o.noSeekPreviews = x, false }
}

// WithoutSeekPreviews leaves Seek preview generation off: no Generator exists, so
// it takes no turn of the shared background lane (tests). A later
// WithSeekPreviewExtractor turns it back on.
func WithoutSeekPreviews() Option {
	return func(o *options) { o.noSeekPreviews = true }
}

// WithMarkerAnalyzer overrides how Marker detection listens to a File (tests).
func WithMarkerAnalyzer(a markerdetect.Analyzer) Option {
	return func(o *options) { o.markerAnalyzer = a }
}

// WithMetadataProvider overrides the Enrichment MetadataProvider (tests inject a
// fake). It pins a FIXED provider: the settings-driven manager does NOT rebuild
// or swap at boot, so the injected provider stays live and its per-kind
// enablement comes from config (as before this feature). Existing enrichment
// tests rely on this.
func WithMetadataProvider(p enrich.MetadataProvider) Option {
	return func(o *options) { o.metadataProvider = p }
}

// WithArtworkFetcher overrides the Enrichment ArtworkFetcher (tests inject a fake).
func WithArtworkFetcher(f enrich.ArtworkFetcher) Option {
	return func(o *options) { o.artworkFetcher = f }
}

// WithProviderBuilder substitutes the function the provider Manager uses to
// compose a MetadataProvider + Enablement from settings (default:
// enrich.Catalog.BuildProvider). It is the test seam for the write→rebuild→enrich
// loop: a black-box test maps settings → fake sub-providers, so a PUT that enables
// a kind makes the next pass enrich it with ZERO network. Unlike WithMetadataProvider,
// the manager stays active and rebuilds from the DB at boot and after each save.
func WithProviderBuilder(build enrich.BuildFunc) Option {
	return func(o *options) { o.providerBuilder = build }
}

// WithMetadataPlugins registers extra Metadata provider Plugins into the Plugin
// registry alongside the Built-ins, in the order given and after them (so the
// catalog order — which decides the settings list, the supplement order and each
// kind's default lead — still starts with the Built-ins).
//
// Nothing else about the composition changes: the Catalog, the builder, the
// settings API and the per-Library Enrichment policy see one registry and cannot
// tell a registration that came from here from one that came from builtins.
// Registering a duplicate slug panics, exactly as a Built-in would.
func WithMetadataPlugins(regs ...pluginapi.MetadataProviderRegistration) Option {
	return func(o *options) { o.metadataPlugins = append(o.metadataPlugins, regs...) }
}

// WithPluginOptions tunes the Installed-plugin loader (ADR-0058). Every field
// falls back to its production default, so a caller sets only what it means to
// change — in practice the per-call budget, because a test that has to watch a
// guest be killed three times for spinning should not wait thirty seconds to see
// it.
// WithPluginSourcesFromPrivateAddresses lets a URL install fetch from an address
// this server would otherwise refuse to fetch CODE from (loopback, RFC1918,
// link-local).
//
// It exists for one reason: the black-box suite serves its fixture plugin from an
// httptest.Server, which binds 127.0.0.1, and there is no hermetic public address
// to serve it from instead. Nothing else about the install path changes — the
// same safe fetcher, the same redirect policy, the same byte caps — and the
// refusal itself is asserted by a test that does NOT pass this option.
func WithPluginSourcesFromPrivateAddresses() Option {
	return func(o *options) { o.pluginSourcesMayBePrivate = true }
}

// WithPluginFetchesExemptAt has a guest's fetch treat each host:port address
// named as the operator's own, at the lookup and the dial — the exemption a URL an
// Admin typed gets.
//
// It exists for one reason: the black-box suite serves a Lyric or Marker plugin's
// source from an httptest.Server, which binds 127.0.0.1, and that source is the
// plugin's manifest DEFAULT, which the fetch policy refuses on a private address.
// There is no hermetic public address to serve it from instead. Nothing else about
// the fetch changes, and the refusal itself is asserted by tests that do NOT pass
// this option. It is kept apart from WithPluginOptions so the two compose.
func WithPluginFetchesExemptAt(addrs ...string) Option {
	return func(o *options) { o.pluginFetchesExemptAt = append(o.pluginFetchesExemptAt, addrs...) }
}

func WithPluginOptions(opts plugins.Options) Option {
	return func(o *options) { o.pluginOptions = opts }
}

// WithDetector overrides the setup-time hardware-accel Detector (default:
// transcode.NewDetector). Tests inject a transcode.StaticDetector to pin the
// resolved backend Resolution — the degraded/active/reason projection the
// /transcoding admin surface reports — deterministically, without a GPU.
func WithDetector(d transcode.Detector) Option {
	return func(o *options) { o.detector = d }
}

// WithFFmpegAvailability overrides the setup-time ffmpeg-availability probe
// (default: transcode.NewAvailabilityProbe). Tests inject a
// transcode.StaticAvailability to pin whether this deployment has a usable ffmpeg
// — which decides both the handshake's features.transcode flag and the binary the
// transcode Runner invokes, so the flag and the behaviour it advertises are pinned
// TOGETHER rather than able to disagree.
func WithFFmpegAvailability(p transcode.AvailabilityProbe) Option {
	return func(o *options) { o.availability = p }
}

// WithGPUProbe overrides the best-effort GPU-telemetry probe (default: the
// nvidia-smi probe). Tests inject a fake returning fixed telemetry or "unavailable"
// so the /transcoding gpu block is exercised across NVENC-with-telemetry,
// NVENC-without-nvidia-smi, and non-NVENC states without a real GPU.
func WithGPUProbe(p gpu.Probe) Option {
	return func(o *options) { o.gpuProbe = p }
}

// WithoutEnrichWorker boots the App with NO background enrich worker, so nothing
// ever drains the enrich queue. It models the server on which starting a pass can
// never become a pass — the state POST /libraries/{id}/enrich must report plainly
// rather than accept and forget (ADR-0051 amendment). No configuration produces
// it today, which is exactly why the branch needs a seam: the alternative is an
// unreachable answer nobody has ever seen the server give.
func WithoutEnrichWorker() Option {
	return func(o *options) { o.noEnrichWorker = true }
}

// WithEnrichQueueCapacity overrides the background enrich queue's depth (default
// enrichQueueDepth). A test sets it to 1 to reach the queue-FULL refusal in three
// requests instead of sixty-six; production leaves the default.
func WithEnrichQueueCapacity(n int) Option {
	return func(o *options) { o.enrichQueueSize = n }
}

// WithKeyRotation pins the rotation endpoint URL and its base64 AES-256-GCM
// decryption key (ADR-0032), overriding the production sources (cfg.KeyRotationURL
// and the build-injected config.AppEncKey()). It is the black-box test seam for the
// rotation channel: a test stands up a stub endpoint serving an encrypted envelope
// and injects its URL + the matching key here, so the full fetch→decrypt→cache→
// propagate loop — and a rotated key being adopted on the next poll — is verifiable
// with no deployed Worker and no ldflags injection. Passing a URL also enables the
// channel regardless of cfg.KeyRotationEnabled.
func WithKeyRotation(url, encKeyB64 string) Option {
	return func(o *options) { o.rotationURL, o.rotationEncKey = url, encKeyB64 }
}

// WithSubtitleProviderBuilder substitutes the function the subtitle-fetch Manager
// uses to compose a SubtitleProvider from settings (default:
// subfetch.BuildProvider). It is the test seam for the "search online → pick →
// track appears" flow: a black-box test maps settings → a fake provider, so the
// whole fetch flow runs with ZERO network. The Manager stays active and rebuilds
// from the DB at boot and after each settings save.
func WithSubtitleProviderBuilder(build subfetch.BuildFunc) Option {
	return func(o *options) { o.subtitleProviderBuilder = build }
}

// WithTailnet injects the Tailnet node (ADR-0043) the state machine drives.
//
// It is how PRODUCTION gets its node too: cmd/obelo passes tailnet.NewNode() —
// the `tsnet` adapter under `-tags tailscale`, a stub that answers ErrNoNode
// without it — because this layer must not construct one. app.New is also the
// test harness's entry point, and a harness that silently built a real node would
// leave every test in the suite one enabled setting away from joining a real
// Tailnet. Tests inject tailnet.Fake to drive connect / disconnect / forget, the
// login-and-expiry states, and the boot path with no network at all.
func WithTailnet(n tailnet.Node) Option {
	return func(o *options) { o.tailnetNode = n }
}

// WithTailnetAuthKey pins the pre-authorized Tailnet join key, overriding the
// production source (OBELO_TAILSCALE_AUTHKEY, read at join time). It exists so a
// test can put a known value through the join and then assert that value appears
// in no table, no log line, and no API response — the property that makes "no
// long-lived Tailnet credential is ever stored here" (ADR-0043) checkable rather
// than merely stated.
func WithTailnetAuthKey(key string) Option {
	return func(o *options) { o.tailnetAuthKey = func() string { return key } }
}

// New boots the application from cfg: ensures the data directory exists and is
// writable, opens the SQLite database in WAL mode, runs migrations idempotently,
// and builds the HTTP handler. It does not start listening — the caller owns the
// http.Server lifecycle.
//
// New validates only what the handler wiring needs (the data directory). It does
// not require ListenAddr, because it never binds a listener — that is the serving
// caller's concern (main.go calls Config.Validate before ListenAndServe; the test
// harness drives the handler via httptest and has no listen address at all).
func New(cfg config.Config, opts ...Option) (*App, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if cfg.DataDir == "" {
		return nil, fmt.Errorf("config: DataDir must not be empty")
	}
	if err := cfg.EnsureDataDir(); err != nil {
		return nil, err
	}

	// The trusted-proxy allowlist (ADR-0041), parsed before anything opens so a
	// typo in it fails the boot rather than the first forwarded request. Empty is
	// the default and means no X-Forwarded-* header is ever believed; Validate has
	// usually already rejected a malformed entry, but app.New is also reached
	// directly (the test harness, an embedder) so it checks rather than assumes.
	trustedProxies, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		return nil, err
	}

	db, err := store.Open(cfg.DBPath())
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("app: running migrations: %w", err)
	}

	// Server identity (ADR-0034): minted once into the data dir on first boot, then
	// stable forever. Resolved before anything advertises it — the handshake and
	// the mDNS TXT record must agree, so both read it from Metadata.
	//
	// A failure here is fatal rather than degraded: an unwritable data dir has
	// already failed EnsureDataDir above, so reaching this error means something is
	// wrong we should not paper over by serving an anonymous server.
	identity, err := server.LoadOrCreateIdentity(cfg.DataDir, cfg.ServerName)
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	authSvc, err := auth.NewService(db)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("app: initializing auth: %w", err)
	}
	// First-Admin bootstrap (ADR-0013): with zero Users, a one-time claim token
	// is generated and printed to the logs. It is held only in memory and never
	// persisted; an operator reads it from stdout/container logs to complete
	// POST /api/v1/setup. We log the token itself here (and nowhere else) — this
	// is the single, intentional disclosure point. Once an Admin exists the token
	// is empty and nothing is logged.
	if tok := authSvc.ClaimToken(); tok != "" {
		log.Printf("obelo: no users yet — first-Admin claim token: %s", tok)
		if cfg.SetupRequireClaim {
			log.Printf("obelo: complete setup in the browser; the claim token is required from every origin (OBELO_SETUP_REQUIRE_CLAIM)")
		} else {
			log.Printf("obelo: complete setup in the browser from the local network; the claim token is needed only from outside it")
		}
	}

	librarySvc := library.NewService(db)

	// Access resolves each User's browse/play scope (granted Libraries + Rating
	// ceiling). Today it resolves every User to all-access; the read/play handlers
	// thread the Scope so the enforcing slices only change what Resolve returns.
	accessSvc := access.NewService(db)

	// Scanner derives the catalog from on-disk paths + ffprobe (ADR-0002); the
	// real Prober shells out to the ffprobe binary on PATH. Catalog is the
	// browse/read side over what the scanner persists.
	scannerSvc := scanner.NewService(db, scanner.FFprobe{})
	catalogSvc := catalog.NewService(db, cfg.ArtworkCacheDir())
	matchSvc := match.NewService(db)
	// Organize is the authored-grouping domain (Collections now; Playlists later),
	// over the same store. Its resolved member Titles are decorated by the api
	// layer with the catalog bulk readers, so a Collection grid matches a browse grid.
	organizeSvc := organize.NewService(db)
	// Playback is the negotiation domain (ADR-0003 tiers 1–2): it reads the catalog
	// tree (TitleByID) to negotiate against ffprobed attributes and owns the
	// ephemeral in-memory Playback sessions backing the stream/HLS URLs. The remux
	// (directStream) tier shells out to ffmpeg via the transcode.Runner seam,
	// writing HLS scratch under the data dir (ADR-0007). Stale scratch from a prior
	// run is cleared at boot — sessions are in-memory, so nothing on disk survives.
	scratchRoot := cfg.TranscodeScratchDir()
	if err := os.RemoveAll(scratchRoot); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("app: clearing transcode scratch %q: %w", scratchRoot, err)
	}
	// Is there a usable ffmpeg here AT ALL? Resolved ONCE at setup, before the
	// backend question below, because it is the question underneath it: without
	// ffmpeg there is no encoder to choose. The answer feeds BOTH the Runner that
	// will spawn ffmpeg and the handshake's features.transcode flag, so the server
	// advertises exactly the ffmpeg it would actually run — one resolution, not two
	// notions that can drift. availability is the real probe unless a test pinned an
	// answer via WithFFmpegAvailability.
	availabilityProbe := o.availability
	if availabilityProbe == nil {
		availabilityProbe = transcode.NewAvailabilityProbe("")
	}
	ffmpegAvailability := resolveFFmpegAvailability(availabilityProbe)
	// Governance (ADR-0009): the global concurrent-transcode cap and the HW-accel
	// knob (auto by default, falling back to CPU libx264 when none validate).
	// Direct play and remux stay unmetered; only the transcode tier is bounded by
	// the cap.
	// Resolve the hardware-accel backend ONCE at setup (ADR-0009). The full
	// Resolution — active/requested/reason/degraded — is retained (not just its
	// Accel) so the admin /transcoding surface (ADR-0029) can project the "did my
	// GPU config take" story that today lives only in the boot log line. detector
	// is the real ffmpeg-probing detector unless a test pinned one via WithDetector.
	detector := o.detector
	if detector == nil {
		detector = transcode.NewDetector("")
	}
	backendResolution := resolveBackend(detector, cfg.HardwareAccel)
	playbackSvc := playback.NewService(db, transcode.FFmpeg{Binary: ffmpegAvailability.Binary}, scratchRoot, playback.Governance{
		MaxConcurrentTranscodes: cfg.MaxConcurrentTranscodes,
		Accel:                   backendResolution.Accel,
	})
	// The Step-down ladder offers Transcode rungs only where this host can transcode
	// (ADR-0071), the same fact the handshake advertises as features.transcode.
	playbackSvc.SetCanTranscode(ffmpegAvailability.Available)
	// Marker detection (ADR-0065 §4): queued after a scan and by an Admin's
	// "detect markers now", one Season at a time. It never starts while ffmpeg
	// re-encodes anything on this host — cap-exempt video copies, audio-only
	// encodes and a remux encoding its audio included — and holds no slot of the
	// cap. Without ffmpeg there is nothing to listen with, so it does not run at
	// all rather than recording every File as heard with nothing found.
	//
	// Seek preview generation (ADR-0070 §3) shares one background lane with it, so
	// only one of the two heavy jobs runs at a time, previews first.
	backgroundLane := &bglane.Lane{}
	transcodeRunning := func() bool { return playbackSvc.Sessions().LocalTranscodes() > 0 }
	var seekPreviews *seekpreview.Generator
	var markerDetector *markerdetect.Detector
	if ffmpegAvailability.Available {
		if !o.noSeekPreviews {
			extractor := o.seekPreviewExtractor
			if extractor == nil {
				extractor = &seekpreview.FFmpeg{Binary: ffmpegAvailability.Binary}
			}
			seekPreviews = seekpreview.New(db, extractor, filepath.Join(cfg.DataDir, "seekpreviews"), seekpreview.Options{
				Busy: transcodeRunning,
				Lane: backgroundLane,
			})
			playbackSvc.SetOnPlay(seekPreviews.Bump)
		}
		markerAnalyzer := o.markerAnalyzer
		if markerAnalyzer == nil {
			markerAnalyzer = markerdetect.FFmpeg{Binary: ffmpegAvailability.Binary}
		}
		markerDetector = markerdetect.New(db, markerAnalyzer, markerdetect.Options{
			Busy: transcodeRunning,
			Lane: backgroundLane,
		})
	} else {
		log.Printf("obelo: marker detection: off — no usable ffmpeg")
		log.Printf("obelo: seek previews: off — no usable ffmpeg")
	}
	// Handed to the API as an interface: a nil *Detector must reach it as nil, so
	// a scan queues nothing and "detect markers now" answers 503.
	var markerDetection api.MarkerDetector
	if markerDetector != nil {
		markerDetection = markerDetector
	}
	// Likewise a nil *Generator must reach the API as a nil interface.
	var seekPreviewGenerator api.SeekPreviewGenerator
	if seekPreviews != nil {
		seekPreviewGenerator = seekPreviews
	}
	// The handshake advertises what THIS host can do (ADR-0034 identity + the
	// feature flags). Built here, after the setup-time resolutions above, so
	// Metadata.Info() only ever reads already-resolved values — an unauthenticated
	// endpoint every client hits on connect must not probe the host.
	meta := server.NewMetadata(db, identity, server.Capabilities{
		Transcode: ffmpegAvailability.Available,
		// A build constant, not a setting and not a probe: it says whether this binary
		// has `tailscale.com` linked in at all (ADR-0043). The routes exist either way.
		Tailnet: tailnet.Supported,
	})
	// Best-effort GPU-telemetry probe for the admin /transcoding surface (ADR-0029).
	// Constructed unconditionally (it spawns nothing until queried) but the handler
	// only samples it when the active backend is NVENC. Tests pin a fake via
	// WithGPUProbe; production shells out to nvidia-smi behind a short-TTL cache.
	gpuProbe := o.gpuProbe
	if gpuProbe == nil {
		gpuProbe = gpu.NewNvidiaSMIProbe("", 0)
	}

	// The Plugin registry (ADR-0057): every unit of code that talks to an external
	// source goes through one contract, and this is where the server is told which
	// of them it has. Registration is EXPLICIT — builtins.Register is the only way a
	// Built-in reaches a running server, there is no init() side effect anywhere —
	// and the registry is a VALUE, so the builders and the settings handlers consume
	// what this composition root put in it rather than a package-level catalog. The
	// Installed-plugin loader below adds to this same value, which is what makes an
	// Installed plugin indistinguishable from a Built-in everywhere downstream.
	registry := pluginapi.NewRegistry()
	// registerBase is everything that is NOT an Installed plugin, as one closure,
	// because it is needed TWICE and the two must agree: here, and again inside the
	// Manager's rebuild-and-swap, so that "a rebuild produces what a reboot would"
	// stays true (see plugins.Set.RegisterEnabledAround, which sequences it
	// between the Bundled plugins and the rest).
	registerBase := func(reg *pluginapi.Registry) {
		builtins.Register(reg)
		for _, r := range o.metadataPlugins {
			reg.RegisterMetadataProvider(r)
		}
	}

	// The Bundled plugins (ADR-0059): the metadata providers this server SHIPS, as
	// WebAssembly modules it carries. They are written into <dataDir>/plugins/<id>/
	// BEFORE the loader below reads that directory — on a first boot, and again on
	// every boot after it, so a server upgrade delivers a fixed provider without an
	// operator doing anything.
	//
	// An Admin's own plugin under a shipped id, and a shipped plugin an Admin
	// uninstalled, are both left exactly alone; internal/bundled holds the table
	// and the reasons. Nothing here can stop a boot: a plugin whose files could not
	// be written is a logged line and a provider that is not there.
	// An upgrade a crash interrupted is finished or undone first, so the assertion
	// below and the loader after it see one consistent directory (ADR-0069).
	plugins.RecoverUpgrades(filepath.Join(cfg.DataDir, plugins.DirName), db, log.Printf)
	shipped := bundled.NewSource(cfg.DataDir, db, log.Printf)
	shipped.AssertAll(context.Background())

	// Installed plugins (ADR-0058), and the Bundled ones are among them:
	// a module and a manifest an Admin placed by hand under <dataDir>/plugins/<id>/,
	// compiled into its own wazero sandbox and registered as the seam its manifest
	// says it fills. From here on nothing can tell one from a Built-in — which is
	// the point, and the proof that the contract was honest.
	//
	// NOTHING HERE MAY STOP A BOOT (ADR-0001, and the ADR-0043 template). A Plugin
	// that will not load is registered anyway, disabled, carrying the sentence that
	// says why, so an operator sees it on the settings screen instead of wondering
	// where their files went. Even an unreadable plugins directory is a logged
	// warning and an empty set.
	//
	// The Plugin-scoped key-value namespace (ADR-0058 decision 5) is the database
	// itself: the kv_get/kv_set host functions write into plugin_kv, scoped by the
	// Plugin id the manifest on disk carries. It is supplied here rather than
	// defaulted inside the loader so that a narrow test can still build a Set with
	// no database at all — a Plugin that cannot cache a cursor is a slower Plugin,
	// not a broken server.
	pluginOpts := o.pluginOptions
	if len(o.pluginFetchesExemptAt) > 0 {
		pluginOpts.ExemptFetchAddrs = append(append([]string(nil), pluginOpts.ExemptFetchAddrs...), o.pluginFetchesExemptAt...)
	}
	if pluginOpts.KV == nil {
		pluginOpts.KV = db
	}
	// The shipped order, handed to the loader so that registration puts the
	// Bundled plugins first (ADR-0059 decision 3). It is what makes TMDB lead video
	// and MusicBrainz lead music on a fresh install, by the EXISTING "first
	// authoritative Full provider of a kind" rule and with no provider name in the
	// host.
	if pluginOpts.BundledFirst == nil {
		pluginOpts.BundledFirst = bundled.IDs()
	}
	installed, err := plugins.Load(context.Background(), filepath.Join(cfg.DataDir, plugins.DirName), pluginOpts)
	if err != nil {
		log.Printf("obelo: installed plugins were not loaded: %v", err)
	}
	// Everything built from here on that holds a goroutine, a subscription or a wasm
	// runtime registers its undo, so a boot failure releases it (newest first) rather
	// than leaking it past an embedder or harness that outlives the failed New.
	var undo []func()
	abort := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
		_ = db.Close()
	}
	undo = append(undo, func() { _ = installed.Close(context.Background()) })
	// The Admin's enable switch lives in the plugins table (issue 10) and is read
	// HERE, before anything is registered: a Plugin an Admin switched off is not
	// registered at all, so nothing downstream can reach it — which is what makes
	// "disable stops delivery" a property of the composition rather than of a flag
	// some delivery path has to remember to check. An unreadable table registers
	// everything, because a settings read failing must not silently turn a working
	// Plugin off.
	disabledPluginIDs, err := db.DisabledPluginIDs()
	if err != nil {
		log.Printf("obelo: the plugin enable switches could not be read, so every installed plugin is registered: %v", err)
	}
	// The Bundled plugins, then the Built-ins, then every other Installed plugin
	// alphabetically. ORDER IS THE CATALOG ORDER and three things read it: the
	// settings screen lists sources in it, the fill-only Supplements are composed
	// behind the Authoritative provider in it (ADR-0027), and the first
	// authoritative-role Full provider of a kind is that kind's default lead.
	installed.RegisterEnabledAround(registry, disabledPluginIDs, registerBase)

	// Enrichment (external-metadata-enrichment): the separate, optional decorator
	// step (ADR-0002). Its two network seams default to the real TMDB provider +
	// guarded HTTP fetcher, but tests inject fakes via Options so the black-box
	// suite runs with zero network. Disabled (a logged no-op, status 'disabled')
	// until a provider key is configured (ADR-0001). Fetched artwork lands in the
	// durable artwork cache under the data dir (ADR-0007); unlike transcode scratch
	// it is NOT cleared at boot.
	// Compose the enrichment provider + its per-kind enablement snapshot. The
	// composition logic lives once, in enrich.Catalog.BuildProvider (a future
	// settings-driven rebuild calls the same builder and hot-swaps via SetProvider).
	// app.New maps config.Config → the builder's decoupled ProviderConfig, mirroring
	// how it maps config → playback.Governance (ADR-0006: the domain never imports
	// config). A test-injected fixed provider (WithMetadataProvider) bypasses the
	// builder but still takes its enablement from config, exactly as before.
	//
	// The enrichment Catalog is the Metadata provider half of that registry, seen in
	// the enrichment domain's own vocabulary: the value the builder, the Manager and
	// the settings handlers consume instead of a package-level provider catalog.
	metadataCatalog := enrich.NewCatalog(registry)
	provider := o.metadataProvider
	enablement := enrich.Enablement{Video: cfg.VideoEnrichmentEnabled(), Music: cfg.MusicEnrichmentEnabled()}
	if provider == nil {
		provider, enablement = metadataCatalog.BuildProvider(providerConfigFromConfig(cfg))
	}
	// The addresses the OPERATOR configured as fetch targets (a LAN image mirror):
	// the only first hops the artwork fetcher and the provider-image proxy may dial
	// into private space. Everything else a Plugin or provider names is judged at the
	// dial (safefetch.DialGuardedClient). Filled from the same settings the provider
	// build reads, below; the test-only exemptions the plugin host takes are the
	// operator's here too.
	operatorAddrs := &safefetch.OperatorAddrs{}
	operatorAddrs.AddAddrs(o.pluginFetchesExemptAt...)
	fetcher := o.artworkFetcher
	if fetcher == nil {
		fetcher = enrich.HTTPArtworkFetcher{Exempt: operatorAddrs}
	}
	if err := enrich.EnsureCacheDir(cfg.ArtworkCacheDir()); err != nil {
		abort()
		return nil, err
	}
	enrichSvc := enrich.NewService(db, provider, fetcher, enablement, cfg.ArtworkCacheDir(), cfg.ArtworkCandidateCacheTTL)

	// Rotation cache (ADR-0032, layer 2): load the last successfully fetched default
	// keys from the data dir so the boot-time resolver, seed, and posture log see any
	// keys a prior run picked up. Absent/corrupt is a normal fall-through to the
	// bootstrap key (the live rotation fetch happens post-boot in the key rotator,
	// consent-gated); a corrupt cache is logged, not fatal.
	rotCache, _, cacheErr := rotation.LoadCache(cfg.MetadataKeysPath())
	if cacheErr != nil {
		log.Printf("obelo: metadata credentials: ignoring unreadable rotation cache: %v", cacheErr)
	}
	rotKeys := config.RotationKeys{TMDB: rotCache.TMDB, Fanart: rotCache.Fanart}

	// Default-credential posture (ADR-0032): log once at boot where the effective
	// metadata credentials come from — so an official build confirms the bundled
	// default is active, and a build-from-source binary gets a plain "no bundled
	// keys, use BYOK" explanation rather than a mysterious absence of enrichment.
	logCredentialPosture(cfg, rotKeys)

	// First-boot seed + source-of-truth handoff (metadata-providers 02): if the
	// DB-backed provider settings have never been written, seed them from
	// config.Config. Thereafter the DB is authoritative and the config provider
	// values are ignored at runtime (documented in config.go). Idempotent — seeds
	// only when empty.
	seedInput := seedInputFromConfig(cfg, rotKeys)
	if _, err := enrich.SeedIfEmpty(db, seedInput); err != nil {
		abort()
		return nil, fmt.Errorf("app: seeding metadata provider settings: %w", err)
	}

	// The provider Manager reads settings → builds → atomically swaps the running
	// Service (metadata-providers 02). Production composes via the Catalog's own
	// BuildProvider; a black-box test substitutes a fake builder
	// (WithProviderBuilder) to drive the write→rebuild→enrich loop with zero
	// network. Every provider input is DB-backed — including the MusicBrainz
	// throttle, which the Manager reads from store.EnrichmentBehavior on each Reload
	// (so app.New no longer passes it from cfg), and every base URL including the
	// TMDB image host.
	providerBuild := enrich.BuilderFor(metadataCatalog)
	if o.providerBuilder != nil {
		providerBuild = o.providerBuilder
	}
	// Every build — boot, a settings save, a per-Library snapshot — says which URLs
	// the Admin ENTERED; those are the operator's own hosts, exempt from the
	// first-hop check. A default the Plugin's manifest supplied is not.
	buildProvider := providerBuild
	providerBuild = func(cfg enrich.ProviderConfig) (enrich.MetadataProvider, enrich.Enablement) {
		for _, e := range cfg.ProviderEndpoints {
			if e.URLEntered {
				operatorAddrs.Add(e.URL)
			}
			if e.URL2Entered {
				operatorAddrs.Add(e.URL2)
			}
		}
		return buildProvider(cfg)
	}
	providerManager := enrich.NewManager(db, enrichSvc, metadataCatalog, providerBuild)
	// Apply the persisted settings at boot so the DB is authoritative — UNLESS a
	// fixed provider was injected (WithMetadataProvider), which pins that provider
	// and its config-derived enablement for the existing enrichment tests.
	if o.metadataProvider == nil {
		if err := providerManager.Reload(context.Background()); err != nil {
			abort()
			return nil, fmt.Errorf("app: applying metadata provider settings: %w", err)
		}
		// Per-Library Enrichment policy (ADR-0027): now that the global config is
		// loaded, install the per-Library resolver so each pass layers a Library's
		// policy over it. Only on this settings-driven path — a fixed injected
		// provider (WithMetadataProvider) keeps using the global snapshot unchanged.
		providerManager.EnablePerLibraryResolution()
	}

	// Key rotation (ADR-0032, layer 2): build the poller that fetches replacement
	// default keys and applies them to the running provider. It returns nil (channel
	// disabled) for a build-from-source binary (no enc key to decrypt with),
	// OBELO_KEY_ROTATION=off, no URL, or an all-BYOK operator — so the goroutine
	// below is skipped and zero maintainer contact is made. A fixed injected provider
	// (WithMetadataProvider) has no running Manager to rebuild, so rotation is off too.
	var keyRot *keyRotator
	if o.metadataProvider == nil {
		keyRot = newKeyRotator(cfg, db, providerManager, o.rotationURL, o.rotationEncKey)
	}

	// External subtitle fetching (ADR-0021), mirroring the enrichment wiring above:
	// a durable cache dir + a Service whose provider the Manager rebuilds from
	// DB-backed settings (seeded once from config), so a "search online" hot-swaps
	// with no restart and a disabled server does zero outbound work.
	if err := subfetch.EnsureCacheDir(cfg.SubtitleCacheDir()); err != nil {
		abort()
		return nil, err
	}
	subFetchSvc := subfetch.NewService(db, cfg.SubtitleCacheDir())
	if _, err := subfetch.SeedIfEmpty(db, subfetch.SeedInput{
		OpenSubtitlesAPIKey:  cfg.OpenSubtitlesAPIKey,
		OpenSubtitlesBaseURL: cfg.OpenSubtitlesBaseURL,
		AutoFetchLang:        cfg.SubtitleAutoFetchLang,
	}); err != nil {
		abort()
		return nil, fmt.Errorf("app: seeding subtitle provider settings: %w", err)
	}
	subtitleBuild := subfetch.BuilderFor(registry)
	if o.subtitleProviderBuilder != nil {
		subtitleBuild = o.subtitleProviderBuilder
	}
	subtitleManager := subfetch.NewManager(db, subFetchSvc, subtitleBuild)
	if err := subtitleManager.Reload(context.Background()); err != nil {
		abort()
		return nil, fmt.Errorf("app: applying subtitle provider settings: %w", err)
	}

	// Realtime spine (ADR-0016): one Broker fans out enrichProgress to the SSE
	// /events stream. Created unconditionally (cheap) so /events always works; the
	// producers below publish onto it.
	broker := events.NewBroker()
	undo = append(undo, broker.Close)

	// Event sinks (ADR-0057 decision 6): the operator's outbound integrations. The
	// translator subscribes to the Broker exactly as an Admin's browser does and
	// derives the curated events from its terminal snapshots; the Dispatcher hands
	// each to the sinks that asked for it, off the publish path and under their own
	// deadline, so a webhook pointed at a dead host can never slow a scan.
	//
	// Reloaded at boot and again on every settings save, like both provider
	// Managers. A read failure here is a boot failure for the same reason theirs is:
	// the settings the operator saved are not optional state.
	sinkManager := eventsink.NewManager(db, registry, eventsink.NewDispatcher())
	undo = append(undo, sinkManager.Dispatcher().Close)
	if err := sinkManager.Reload(context.Background()); err != nil {
		abort()
		return nil, fmt.Errorf("app: applying event sink settings: %w", err)
	}
	sinkTranslator := eventsink.NewTranslator(sinkManager.Dispatcher(), db)
	sinkTranslator.Start(broker)
	undo = append(undo, sinkTranslator.Stop)

	// Installing a Plugin without a restart (issue 10). The Manager owns the
	// lifecycle the loader deliberately does not: the files, the rows, the Admin's
	// switch, and the REBUILD-AND-SWAP that makes all three take effect on a
	// running server.
	//
	// It is built here, last of the Plugin wiring, because it needs the three
	// Managers that compose FROM the registry: an install swaps a freshly built
	// registry into the value every reader holds and then tells each of them to
	// Reload, in this order — providers, subtitles, sinks — so nothing is left
	// composed from Plugins that are no longer there. Only then is the old Set
	// closed, which app.Close does in the same order for the same reason.
	// The Online source service is built further down; the Manager only calls
	// OnChange after boot, by which time the variable is set.
	var onlineSvc *onlinesource.Service
	pluginManager := plugins.NewManager(plugins.ManagerConfig{
		Dir:      filepath.Join(cfg.DataDir, plugins.DirName),
		Registry: registry,
		Set:      installed,
		Store:    db,
		// The SAME options the boot load used, key-value store and all. Handing the
		// Manager the caller's raw options instead would give every Plugin loaded
		// after an install a nil KV — so a guest's kv_get would answer "this server
		// has no key-value store" until the next restart, and only then start
		// working. A rebuild has to produce what a reboot would.
		Loader: pluginOpts,
		// Exactly what this composition root registered above, sequenced by the
		// same function (RegisterEnabledAround), so a rebuilt registry is the one a
		// reboot would have built — Bundled plugins first, then this, then the rest.
		Base: registerBase,
		// The shipped plugins, for the two lifecycle verbs that need them:
		// uninstalling one has to remember the Admin declined it, and "reinstall
		// the shipped version" has to put it back (ADR-0059 decision 2).
		Bundled: shipped,
		Reload: func(ctx context.Context) error {
			// A fixed injected provider (WithMetadataProvider) has no Manager
			// driving it, exactly as at boot, so it is not reloaded here either.
			if o.metadataProvider == nil {
				if err := providerManager.Reload(ctx); err != nil {
					return err
				}
			}
			if err := subtitleManager.Reload(ctx); err != nil {
				return err
			}
			return sinkManager.Reload(ctx)
		},
		// An Online source's cached rows were answered under the settings and the
		// build that were in force then.
		OnChange: func(pluginID string) {
			if onlineSvc != nil {
				onlineSvc.ClearCache(pluginID)
			}
		},
		AllowPrivateSources: o.pluginSourcesMayBePrivate,
	})
	// The manifest-declared settings an Admin saved before the last restart, read
	// onto the Plugins the loader has already built (.scratch/plugin-system issue
	// 13). NewManager performs no I/O by design, and every later load goes through
	// its own rebuild, so this is the one place boot has to say it.
	pluginManager.ApplySettings()

	// Declared before the session observer below because that observer must be able
	// to end a RELAY session on the sharing Server (ADR-0056 §5), and the link
	// Service itself cannot be built until the Tailnet manager exists further down.
	// The closure reads the variable when a session ends, by which time it is set.
	var linkSvc *link.Service
	relayEnds := &sync.WaitGroup{}

	// Session lifecycle → realtime (issue 03): translate the Playback Manager's
	// observer transitions into the Broker's Admin-only session events. Wired via
	// the setter AFTER both the Service and Broker exist (the Broker is created
	// below the Service), mirroring how SetNow is applied post-construction rather
	// than threaded through NewService. The idle reaper (runSessionReaper →
	// ReapIdle → Reap) fires the same observer, so reaped sessions emit
	// sessionEnded automatically — no separate wiring.
	playbackSvc.Sessions().SetObserver(func(e playback.SessionEvent) {
		var eventType string
		switch e.Kind {
		case playback.SessionStarted:
			eventType = events.TypeSessionStarted
		case playback.SessionNowPlaying:
			eventType = events.TypeNowPlaying
		case playback.SessionEnded:
			eventType = events.TypeSessionEnded
			// Session end IS revocation for stream tokens
			// (.scratch/session-stream-tokens): the credential a client may have handed
			// to a television dies with the stream it authorised. It hangs off this
			// observer rather than off the DELETE handler precisely because the idle
			// reaper fires the SAME event — so an abandoned session cannot leave a live
			// credential behind, and there is one revocation path instead of two that
			// can drift. Failure is logged, not fatal: the token's own TTL is the
			// backstop, and there is nobody to report a failure to (the reaper has no
			// caller, and the DELETE has already succeeded).
			if err := authSvc.RevokeStreamTokens(e.SessionID); err != nil {
				log.Printf("obelo: revoking stream tokens for ended session %s: %v", e.SessionID, err)
			}
			// A RELAY session wraps one on another household's Server (ADR-0056 §5), and
			// ending this one ends that one. It hangs off this observer for the same
			// reason the revocation above does — the idle reaper fires the identical
			// event, so an abandoned relay cannot leave a session, and possibly a
			// transcode, running on somebody else's machine. Best effort in the
			// background: the DELETE that triggered it has already answered, and the
			// sharer's own reaper is the backstop.
			if e.RelayLinkID != "" && e.RemoteSessionID != "" {
				linkID, remoteID := e.RelayLinkID, e.RemoteSessionID
				relayEnds.Add(1)
				go func() {
					defer relayEnds.Done()
					ctx, cancel := context.WithTimeout(context.Background(), relayEndTimeout)
					defer cancel()
					if err := linkSvc.RelayEndSession(ctx, linkID, remoteID); err != nil {
						log.Printf("obelo: link: ending the shared session %s: %v", remoteID, err)
					}
				}()
			}
		default:
			return
		}
		broker.PublishSessionEvent(eventType, events.SessionEvent{
			SessionID:  e.SessionID,
			UserID:     e.UserID,
			DeviceID:   e.DeviceID,
			TitleID:    e.TitleID,
			PositionMs: e.PositionMs,
		})
	})

	// Tailnet remote access (ADR-0043): seed the DB-backed settings from the
	// OBELO_TAILSCALE_* env vars exactly once, then hand authority to the database —
	// the metadata-provider handoff, applied to the first piece of this server's
	// NETWORK configuration to live in the DB rather than in the environment. The
	// hostname is derived from the Server's display name here and then frozen, so a
	// later cosmetic rename cannot silently change the address roaming clients have
	// stored (ADR-0034).
	if _, err := tailnet.SeedIfEmpty(db, tailnet.SeedInput{
		Enabled:      cfg.TailnetEnabled,
		Hostname:     cfg.TailnetHostname,
		ControlURL:   cfg.TailnetControlURL,
		HTTPSEnabled: cfg.TailnetHTTPSEnabled,
		ServerName:   identity.Name,
	}); err != nil {
		abort()
		return nil, fmt.Errorf("app: seeding tailnet settings: %w", err)
	}
	// The state machine every path funnels through. It is built unconditionally
	// because it is inert until asked — with the feature off it starts no goroutine,
	// creates no state directory, and makes no outbound contact of any kind — while
	// existing unconditionally is what lets the settings screen answer questions
	// about a feature that is off, on a build that may not even have it linked in.
	tailnetAuthKey := o.tailnetAuthKey
	if tailnetAuthKey == nil {
		tailnetAuthKey = tailnet.EnvAuthKey
	}
	tailnetManager := tailnet.NewManager(db, o.tailnetNode, tailnet.ManagerOptions{
		StateDir: cfg.TailnetStateDir(),
		AuthKey:  tailnetAuthKey,
		// Every transition nudges connected Admins to refetch, so the login URL
		// appears without anybody reloading the page (ADR-0043).
		OnChange: broker.PublishTailscaleState,
	})

	// Linking, the receiving half (ADR-0055, ADR-0056; .scratch/linked-servers
	// issue 06). It is handed the Tailnet MANAGER rather than the node, for
	// Listen's reason: "is the node up?" must have exactly one answer, and the
	// state machine is the only thing that has it. On a build or a deployment with
	// no Tailnet this changes nothing — every origin then goes to the operating
	// system, which is what a household with no Tailnet has always had.
	//
	// The identity closure is what the sharer records as the Device (ADR-0055 §4).
	// It is read at each use rather than captured as a value so a re-key months
	// later presents the CURRENT display name.
	linkSvc = link.New(db, func() link.Identity {
		return link.Identity{ID: identity.ID, Name: identity.Name}
	}, link.Options{
		Tailnet:    tailnetManager,
		Mirror:     db,
		Events:     broker,
		ArtworkDir: cfg.ArtworkCacheDir(),
	})
	// The one-hop playback relay (ADR-0056 §5; issue 09). It is installed on the
	// playback Service rather than passed to NewService because the link Service
	// needs the Tailnet manager and the mirror, both of which are built after
	// playback — the same post-construction wiring the session observer uses. With
	// it set, and ONLY with it set, a play on a Title in a linked Library is
	// negotiated by the Server that holds the file.
	playbackSvc.SetRelay(linkSvc)

	// Marker providers (ADR-0065): asked when a session first reads its File's
	// Markers, and what they answered served only while one is enabled.
	markerFetch := markerfetch.New(db, registry)
	playbackSvc.SetFetchedMarkersServed(markerFetch.Serving)

	// Online sources (ADR-0068): played from a session of their own, whose end
	// revokes its stream token as a Title session's does.
	onlineSvc = onlinesource.New(registry, o.onlineSourceClient)
	// The first URL of a variant must be on the Plugin's manifest allowlist, read
	// from the Set the Manager holds NOW so an install or removal is seen at once.
	onlineSvc.SetMediaHostPolicy(func(sourceID, host string) bool {
		return pluginManager.Plugins().MediaHostAllowed(sourceID, host)
	})
	onlineSvc.ExemptMediaAddrs(o.onlineSourceMediaExempt...)
	// A variant the client cannot take as is is encoded by ffmpeg, under the same
	// transcode cap and cache as a Title's; without ffmpeg it is refused as a Title
	// that needs a transcode is.
	if ffmpegAvailability.Available {
		var onlineRunner transcode.Runner = transcode.FFmpeg{Binary: ffmpegAvailability.Binary}
		if o.onlineSourceRunner != nil {
			onlineRunner = o.onlineSourceRunner
		}
		onlineSvc.SetTranscoder(onlinesource.Transcoder{
			Runner:      onlineRunner,
			ScratchRoot: scratchRoot,
			Accel:       backendResolution.Accel,
			Reserve:     playbackSvc.Sessions().ReserveTranscode,
		})
	}
	onlineSvc.SetOnEnd(func(sessionID string) {
		if err := authSvc.RevokeStreamTokens(sessionID); err != nil {
			log.Printf("obelo: revoking stream tokens for ended online session %s: %v", sessionID, err)
		}
	})
	// A live session outlasts neither the grant that opened it nor the role it was
	// opened under (Q19): the API ends them on a grant change, and a Group mapping
	// that moves a User's role does here.
	onlineSvc.SetAccess(func(userID, sourceID string) bool {
		view, err := accessSvc.OnlineSourcesFor(userID)
		return err == nil && view.Allows(sourceID)
	})
	// The same rule for Title sessions and open /events streams: they outlast neither
	// the grant that opened them nor the User. A stream is ended rather than
	// re-scoped; its reconnect is authenticated and scoped afresh.
	playbackSvc.SetScopeResolver(accessSvc.Resolve)
	accessChanged := func(userID string) {
		onlineSvc.Revalidate(userID)
		playbackSvc.Revalidate(userID)
		broker.CloseUser(userID)
	}
	authSvc.SetOnAccessChange(accessChanged)
	pluginManager.SetOnUsersDeleted(func(ids []string) {
		for _, id := range ids {
			accessChanged(id)
		}
	})

	// Enrichment triggering (external-metadata-enrichment issue 02, made runtime-
	// configurable by enrichment-runtime-settings). Auto-after-scan and the
	// scheduled enrich both feed one worker via enrichQueue; the worker AND the
	// scheduler now run UNCONDITIONALLY and read the CURRENT behavior settings from
	// the DB at trigger time, so toggling AutoEnrichAfterScan or changing
	// EnrichInterval in the UI takes effect with no restart. Every trigger also
	// gates on the live per-kind enablement (enqueueEnrichIfEnabled), so a fully
	// unconfigured server enqueues nothing and the idle worker just blocks on its
	// queue — no outbound call is ever made (ADR-0001 offline-first).
	runEnrichWorker := !o.noEnrichWorker

	app := &App{
		relayEnds:        relayEnds,
		Config:           cfg,
		Identity:         identity,
		DB:               db,
		Auth:             authSvc,
		Library:          librarySvc,
		Scanner:          scannerSvc,
		Catalog:          catalogSvc,
		Match:            matchSvc,
		Playback:         playbackSvc,
		Online:           onlineSvc,
		Enrich:           enrichSvc,
		Organize:         organizeSvc,
		SubFetch:         subFetchSvc,
		Events:           broker,
		providerManager:  providerManager,
		enrichReschedule: make(chan struct{}, 1),
		keyRotator:       keyRot,
		rotationWake:     make(chan struct{}, 1),
		tailnetMgr:       tailnetManager,
		sinkManager:      sinkManager,
		sinkTranslator:   sinkTranslator,
		installedPlugins: installed,
		pluginManager:    pluginManager,
		markerDetector:   markerDetector,
		seekPreviews:     seekPreviews,
		markerFetch:      markerFetch,
	}
	if markerDetector != nil {
		markerDetector.Start()
	}
	if seekPreviews != nil {
		seekPreviews.Start()
		// Files that have no set yet are queued now, not only after the next scan
		// (DECISIONS 21); the idle-only and lane rules still decide when.
		seekPreviews.Backfill()
	}
	queueDepth := enrichQueueDepth
	if o.enrichQueueSize > 0 {
		queueDepth = o.enrichQueueSize
	}
	app.enrichQueue = make(chan enrichRequest, queueDepth)

	// The Placement Apply (ADR-0044) is the second writer of catalog rows, so it
	// takes the SAME per-Library scan lock a scan does (ADR-0031) — one writer per
	// Library at a time, and an Apply during a scan is refused idempotently rather
	// than racing it. Its post-commit re-enrich rides the existing non-blocking
	// enrich queue: the rearranged Titles were marked 'pending' inside the
	// transaction, so a ModeNew pass picks up exactly them, and a provider timeout
	// can never fail an Apply that already committed.
	catalogSvc.SetLibraryLock(scannerSvc)
	catalogSvc.SetReenricher(reenricherFunc(app.enqueueEnrich))

	// The matcher's Slot RECORDS come from the Enrichment provider's optional
	// episode-listing capability. Wiring it is optional by design: unwired (or
	// unavailable) the matcher serves bare numbered Slots and says why, which is
	// all pure renumbering needs and is the offline-first posture ADR-0044
	// requires (ADR-0001).
	catalogSvc.SetSlotLister(enrichSlotLister{enrichSvc})

	// The scan handler's auto-after-scan hook, wired unconditionally: it enqueues a
	// non-blocking background pass only when AutoEnrichAfterScan is CURRENTLY on
	// (live DB read) AND a kind is currently enabled, so a toggle in the UI applies
	// to the next scan with no restart and a disabled server does no background work.
	// Seek preview generation is queued after the same scans (manual and scheduled).
	enrichTrigger := func(libraryID string) {
		app.enqueueEnrichAfterScan(libraryID)
		if app.seekPreviews != nil {
			app.seekPreviews.AfterScan(libraryID)
		}
	}

	// The Admin's manual pass (ADR-0051 amendment). Handed to the API layer as two
	// functions, exactly as enrichTrigger is, rather than letting a handler reach
	// into App: the transport gets "start one" and "what is happening", and stays
	// ignorant of queues, workers and locks.
	enrichStart := app.StartEnrichPass
	enrichStatus := app.EnrichPassStatus

	// Sign-in providers (ADR-0063): the password-flow ones a login asks after the
	// Local password, in the Admin's order, read from the SAME registry value the
	// plugin Manager swaps — so an install or an enable switch is seen by the very
	// next login with no rewiring here.
	signInSource := signin.NewSource(registry, db)
	authSvc.UseSignInProviders(signInSource)

	// The periodic re-check of External identities (ADR-0063 decision 4), over
	// the same registry, applying Group mappings and revoking sessions through
	// the auth service a sign-in uses.
	signInRecheck := signin.NewRechecker(registry, db, authSvc)
	app.signInRecheck = signInRecheck

	apiHandler := api.Handler(api.Deps{
		Meta:          meta,
		Auth:          authSvc,
		Access:        accessSvc,
		Library:       librarySvc,
		Scanner:       scannerSvc,
		Catalog:       catalogSvc,
		Match:         matchSvc,
		Playback:      playbackSvc,
		Backend:       backendResolution,
		GPU:           gpuProbe,
		Enrich:        enrichSvc,
		Organize:      organizeSvc,
		Events:        broker,
		EnrichTrigger: enrichTrigger,
		EnrichStart:   enrichStart,
		EnrichStatus:  enrichStatus,
		ScanStatus:    db,
		Libraries:     db,
		TitleCounts:   db,
		ScanScope:     db,
		Export:        db,
		Favorites:     db,
		Links:         linkSvc,
		Mirror:        db,
		// The Export refuses a Library this Server itself mirrored: sharing does not
		// travel (ADR-0054 §4, ADR-0056 §7). Issue 05 left the hook nil because
		// `libraries.source` did not exist yet; it does now.
		LinkedLibrary: func(libraryID string) bool {
			linked, err := db.IsLinkedLibrary(libraryID)
			return err == nil && linked
		},
		Providers:       db,
		ProviderManager: providerManager,
		SettingsChanged: app.notifyEnrichReschedule,

		// Which credential the first-run consent prompt is actually asking about
		// (ADR-0032). Same resolver, same rotation-cache snapshot, as the boot posture
		// log above — so the sentence the operator reads in the browser and the line
		// in the server log can never disagree about whose API key this server would
		// use. Bootstrap and rotation are the same fact to the operator ("a default
		// key that came with this build"), which is why a later rotation swap does not
		// need to reach back into this closure.
		MetadataCredentialSource: func() string {
			_, src := cfg.ResolveTMDBKey(rotKeys)
			return src.String()
		},

		// Per-Library Enrichment policy (ADR-0027): persistence + the derived-
		// enablement resolver + the immediate-re-enrich trigger.
		EnrichmentPolicy: db,
		PolicyResolver:   providerManager,
		ReEnrichLibrary:  app.reEnrichLibraryForPolicy,

		SubFetch:                subFetchSvc,
		SubtitleProviders:       db,
		SubtitleProviderManager: subtitleManager,
		Plugins:                 registry,
		EventSinks:              db,
		EventSinkManager:        sinkManager,
		InstalledPlugins:        pluginManager,
		PluginManager:           pluginManager,

		// Lyric providers: asked when a Track's lyrics view is first opened, and the
		// Admin's order they are asked in.
		Lyrics:             lyricfetch.New(db, registry),
		LyricProviderOrder: db,

		// Marker providers: asked when a session first reads its File's Markers.
		MarkerFetch: markerFetch,
		Online:      onlineSvc,

		// Seek preview sets are served whether or not generation is running.
		SeekPreviews:    db,
		SeekPreviewsDir: filepath.Join(cfg.DataDir, "seekpreviews"),
		// Seek preview administration (ADR-0070): nil generation on a host with no
		// usable ffmpeg.
		SeekPreviewGenerator: seekPreviewGenerator,
		SeekPreviewAdmin:     db,

		// Tailnet remote access (ADR-0043): the persisted settings + the state machine.
		TailnetSettings: db,
		Tailnet:         tailnetManager,

		// Which upstreams may assert a client address / original scheme
		// (OBELO_TRUSTED_PROXIES). Empty trusts nothing — see api/forwarded.go.
		TrustedProxies: trustedProxies,

		// Force the first-Admin claim token for every origin (ADR-0072).
		SetupRequireClaim: cfg.SetupRequireClaim,

		// The password-flow Sign-in providers and their Admin order (ADR-0063).
		SignInProviders: signInSource,

		// Marker detection (ADR-0065 §4): the post-scan queue, "detect markers now",
		// and the per-Library toggle.
		MarkerDetection:       markerDetection,
		MarkerDetectionToggle: db,

		// The redirect flow of the same Sign-in providers, over the same registry.
		SignInRedirect: signin.NewRedirects(registry),
		// Group mappings, their re-check and "re-sync now".
		SignInRecheck: signInRecheck,
		GroupMappings: db,
		OperatorAddrs: operatorAddrs,
		// Each User's auto-skip kinds (ADR-0065 §6).
		MarkerAutoSkip: db,
	})

	// Top-level composition (ADR-0012): /api/v1 stays the API's; every other
	// path is served from the embedded SPA bundle with an index.html fallback
	// for client-side routes. One process, one port (ADR-0006).
	app.Handler = webui.Handler(apiHandler)

	// Background goroutines share one cancellable context so Close stops them
	// together. Create it only if at least one is enabled (a zero interval/timeout
	// disables that goroutine), so a fully-quiet server starts none.
	if cfg.ScanInterval > 0 || cfg.SessionIdleTimeout > 0 || runEnrichWorker {
		ctx, cancel := context.WithCancel(context.Background())
		app.cancel = cancel

		// Scheduled scan (ADR-0008): an always-on safety net that re-walks every
		// Library on a configurable interval, so changes a manual scan never picked
		// up still get caught. It is incremental, so an unchanged library costs only
		// a directory walk (no re-ffprobe). A zero interval disables it. NO
		// filesystem watching — explicitly out of scope (ADR-0008).
		if cfg.ScanInterval > 0 {
			app.schedDone = make(chan struct{})
			go app.runScheduledScans(ctx, cfg.ScanInterval)
		}

		// Session reaper (issue 08): progress reports double as keepalive, so a
		// Playback session silent past the idle timeout is abandoned and ended (for
		// direct play there is no transcode scratch to free — just the map delete).
		// A zero timeout disables it. The sweep cadence is independent of the
		// timeout and bounds how long a reaped session lingers before its endpoints
		// answer 404.
		if cfg.SessionIdleTimeout > 0 {
			// Sweep no slower than the timeout itself, so a short test timeout gets a
			// correspondingly short sweep without a separate knob.
			every := config.SessionReapInterval
			if cfg.SessionIdleTimeout < every {
				every = cfg.SessionIdleTimeout
			}
			app.reaperDone = make(chan struct{})
			go app.runSessionReaper(ctx, cfg.SessionIdleTimeout, every)
		}

		// Enrich worker: drains enrichQueue, running one background ModeNew pass per
		// enqueued Library and publishing enrichProgress as it goes. Fed by the auto-
		// after-scan hook and the scheduled enrich below. Started whenever either
		// trigger is on (external-metadata-enrichment issue 02).
		if runEnrichWorker {
			app.enrichDone = make(chan struct{})
			go app.runEnrichWorker(ctx)
		}

		// Scheduled enrich (ADR-0001/0008 safety net): sweeps every Library on the
		// DB-configured interval, enqueuing a pass that backfills still-'pending'
		// Titles. Started UNCONDITIONALLY (enrichment-runtime-settings): the goroutine
		// reads EnrichInterval from the DB each cycle, so a runtime change (including
		// 0→enabled) applies with no restart — it parks on the wake channel while the
		// interval is 0 and is poked awake by the settings PUT.
		app.enrichSchedDone = make(chan struct{})
		go app.runScheduledEnrich(ctx)

		// Key rotation (ADR-0032, layer 2): poll the rotation endpoint for replacement
		// default keys on startup and on a periodic cadence, consent-gated. Started only
		// when the channel is enabled (keyRotator non-nil); it parks until consent is
		// granted (poked by the settings PUT via rotationWake) and never blocks boot.
		if app.keyRotator != nil {
			app.rotationDone = make(chan struct{})
			go app.runKeyRotation(ctx)
		}
	}

	// Linked-server freshness (ADR-0056 §4, §6). Started UNCONDITIONALLY and
	// outside the block above: it owns the three link states as much as it owns the
	// pulls, and a Server whose sync interval is 0 still has to park its Links as
	// `unreachable` at boot and still holds their subscriptions. With no Links it
	// starts no goroutines at all, which is every household that has never linked.
	app.linkSyncer = link.NewSyncer(linkSvc, link.SyncerOptions{Interval: cfg.LinkSyncInterval})
	if err := app.linkSyncer.Start(context.Background()); err != nil {
		// Reading the Links failed. That is a database problem the rest of the boot
		// will hit too; it must not be the thing that stops the living room working.
		log.Printf("obelo: link: the linked servers could not be brought up (%v); "+
			"their libraries stay, marked unavailable", err)
	}

	// The sign-in re-check (ADR-0063 decision 4). Started unconditionally, like
	// the Link syncer: its interval is each provider's own, read on every pass,
	// and a server with no External identity asks nobody.
	recheckCtx, recheckCancel := context.WithCancel(context.Background())
	app.recheckCancel = recheckCancel
	app.recheckDone = make(chan struct{})
	go func() {
		defer close(app.recheckDone)
		signInRecheck.Run(recheckCtx, signInRecheckTick)
	}()

	// Stream-token expiry sweep. Started unconditionally and under the re-check's
	// context: mint no longer deletes expired rows, and the session-end revocation
	// misses tokens whose session died with a crash.
	app.tokenSweepDone = make(chan struct{})
	go func() {
		defer close(app.tokenSweepDone)
		sweepEvery(recheckCtx, streamTokenSweepInterval, authSvc.SweepStreamTokens)
	}()

	// An ENABLED Tailnet node connects at boot (ADR-0043). This is the whole point
	// of persisting the desire rather than treating connect as a live-only action:
	// otherwise a power cut strands the operator outside a house they cannot reach,
	// which is precisely the failure this feature exists to prevent.
	//
	// Nothing here can fail the boot. Apply returns only a settings-read failure —
	// a node that will not start is logged as a warning inside it and recorded in
	// its status — and even that is logged rather than returned, because the LAN
	// listener must come up regardless. `acme` mode's posture, restated
	// (cmd/obelo/tls.go): a coordination server that is down is the world being
	// unavailable, not the operator's mistake.
	//
	// The attempt is bounded and synchronous, mirroring resolveBackend: a join is
	// milliseconds of local work plus a request, an INTERACTIVE join settles into
	// "needs login" without waiting for the human, and doing it here rather than in
	// a goroutine means the boot log tells the truth about the state the server
	// started in. With the feature off it reads one row and does nothing.
	tailnetCtx, cancelTailnet := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelTailnet()
	if err := app.tailnetMgr.Apply(tailnetCtx); err != nil {
		log.Printf("obelo: tailnet: WARNING — reading the remote-access settings: %v", err)
	}

	return app, nil
}

// signInRecheckTick is how often the sign-in re-check looks for identities
// that are due. Each provider's interval decides which are; this only bounds how
// late past it one is asked.
const signInRecheckTick = 5 * time.Minute

// runSessionReaper sweeps idle Playback sessions on each tick until ctx is
// cancelled, ending any whose last progress report is older than idle. Errors
// are impossible here (the sweep is a pure in-memory map walk); the goroutine
// simply runs until shutdown.
// Tailnet is the Tailnet node's state machine (ADR-0043). It is exposed for one
// caller and one reason: cmd/obelo binds the tailnet listener, and only cmd/obelo
// owns listeners — the same split that puts the mDNS advertiser and the TLS
// servers there rather than here, because the test harness drives the handler
// through httptest and must not bind anything.
//
// Never nil. On a build with no Tailnet support linked in it answers every
// operation with an error naming the build, which is what lets the caller wire the
// same code in both builds.
func (a *App) Tailnet() *tailnet.Manager { return a.tailnetMgr }

// streamTokenSweepInterval is how often expired stream-token rows are deleted.
// A token's TTL is four hours and an expired one authorises nothing, so the
// sweep only bounds table growth and need not be prompt.
const streamTokenSweepInterval = 10 * time.Minute

// sweepEvery runs fn once at start and then on every tick until ctx is
// cancelled. A failure is logged and the loop keeps going.
func sweepEvery(ctx context.Context, every time.Duration, fn func() error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := fn(); err != nil {
			log.Printf("obelo: sweeping expired stream tokens: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) runSessionReaper(ctx context.Context, idle, every time.Duration) {
	defer close(a.reaperDone)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.Playback.ReapIdle(idle)
			a.Online.Reap(idle)
		}
	}
}

// runScheduledScans incrementally scans every Library on each tick until ctx is
// cancelled. Errors are logged, never fatal — the safety net must keep running.
func (a *App) runScheduledScans(ctx context.Context, interval time.Duration) {
	defer close(a.schedDone)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			libs, err := a.DB.Libraries()
			if err != nil {
				log.Printf("obelo: scheduled scan: listing libraries: %v", err)
				continue
			}
			// Same scanProgress publish the manual scan handler does, so the
			// scheduled path surfaces an advancing "scanning…" indicator the same
			// way (PRD story 4). LibraryID flows through the payload, so one
			// callback serves every Library in the sweep.
			onProgress := func(p scanner.Progress) {
				a.Events.PublishScanProgress(events.ScanProgress{
					LibraryID:   p.LibraryID,
					TitlesFound: p.TitlesFound,
					FilesFound:  p.FilesFound,
					Complete:    p.Complete,
				})
			}
			for _, lib := range libs {
				if ctx.Err() != nil {
					return
				}
				// A linked Library has no root folders and is never walked
				// (ADR-0056 §1). The Scanner refuses one anyway; skipping here keeps
				// the sweep's log free of a refusal per Library per tick.
				if lib.Linked() {
					continue
				}
				if _, err := a.Scanner.ScanModeProgress(ctx, lib.ID, scanner.ModeIncremental, onProgress); err != nil {
					// A cancelled ctx is shutdown, not a scan failure: don't log it as
					// an error or emit a spurious terminal event — just stop the sweep
					// (mirrors runEnrichPass's ctx.Err() guard).
					if ctx.Err() != nil {
						return
					}
					// A manual scan is already walking this Library: the safety-net tick
					// defers to it — not an error, and no terminal event (the in-flight
					// scan will emit its own).
					if errors.Is(err, scanner.ErrScanInProgress) {
						continue
					}
					log.Printf("obelo: scheduled scan of %q: %v", lib.ID, err)
					// Terminal-on-error: emit a Complete event so a client's
					// "scanning…" indicator clears instead of hanging.
					a.Events.PublishScanProgress(events.ScanProgress{LibraryID: lib.ID, Complete: true})
					continue
				}
				// A completed scan is a content-change point: nudge connected
				// clients to refetch the Library (library-scoped). Same publish the
				// manual scan handler does, so the scheduled path surfaces changes
				// the same way (PRD story 4).
				a.Events.PublishLibraryUpdated(lib.ID)
				// Auto-after-scan: enqueue a background Enrichment pass for any
				// newly-added/changed Titles (non-blocking; a live no-op when
				// AutoEnrichAfterScan is off or no kind is currently enabled).
				a.enqueueEnrichAfterScan(lib.ID)
				// Marker detection runs after a completed scan (ADR-0065 §4).
				if a.markerDetector != nil {
					a.markerDetector.AfterScan(lib.ID)
				}
				if a.seekPreviews != nil {
					a.seekPreviews.AfterScan(lib.ID)
				}
			}
		}
	}
}

// enqueueEnrichIfEnabled enqueues a background pass only when enrichment is
// currently enabled FOR THIS LIBRARY (its Enrichment policy resolved over the
// global config, ADR-0027), so a disabled/unconfigured server — or a Library
// switched off via enrich_enabled=false — does NO background work; its Titles stay
// 'pending' rather than being marked 'disabled' by a pointless pass (ADR-0001
// offline-first). A Library on "inherit" resolves to the global enablement, so an
// untouched Library behaves exactly as before. The manual pass (POST .../enrich)
// and the policy-change re-enrich are unaffected; they go straight through the
// Service, which records 'disabled' when off.
func (a *App) enqueueEnrichIfEnabled(libraryID string) {
	if !a.Enrich.EnrichmentEnabledForLibrary(context.Background(), libraryID) {
		return
	}
	a.enqueueEnrich(libraryID)
}

// reEnrichLibraryForPolicy is the immediate-re-enrich trigger fired when an Admin
// changes a Library's Enrichment policy (ADR-0027): it invalidates the Library's
// cached effective provider (so the pass resolves the NEW policy) and enqueues a
// background FULL pass (every Title re-enriches — needed because the change may
// turn the Library off, which must re-mark its Titles 'disabled', or change what
// leads/fills). Unconditional (not gated on enablement): turning enrichment OFF
// must still run a pass to apply the new 'disabled' state. Non-blocking.
func (a *App) reEnrichLibraryForPolicy(libraryID string) {
	if a.providerManager != nil {
		a.providerManager.InvalidateLibrary(libraryID)
	}
	a.enqueueEnrichFull(libraryID)
}

// enqueueEnrichAfterScan is the auto-after-scan trigger (manual + scheduled scans).
// It reads the CURRENT AutoEnrichAfterScan flag from the DB so a UI toggle applies
// to the next scan with no restart, then defers to enqueueEnrichIfEnabled (which
// gates on live per-kind enablement). A read error is logged and treated as "off"
// so a transient DB hiccup never blocks or crashes the scan path.
func (a *App) enqueueEnrichAfterScan(libraryID string) {
	behavior, err := a.DB.EnrichmentBehavior()
	if err != nil {
		log.Printf("obelo: reading auto-enrich setting: %v", err)
		return
	}
	if !behavior.AutoEnrichAfterScan {
		return
	}
	a.enqueueEnrichIfEnabled(libraryID)
}

// notifyEnrichReschedule pokes the scheduled-enrich goroutine awake so a saved
// EnrichInterval change applies promptly, AND wakes the key-rotation loop so a
// just-granted enrichment consent triggers a rotation fetch without waiting for the
// next tick (ADR-0032: no fetch before consent, then fetch promptly once granted).
// Non-blocking (both channels buffered size 1): a poke that races an already-pending
// one is simply coalesced. Wired into api.Deps as SettingsChanged; the settings PUT
// (including the consent PUT) calls it after a successful save.
func (a *App) notifyEnrichReschedule() {
	select {
	case a.enrichReschedule <- struct{}{}:
	default:
	}
	select {
	case a.rotationWake <- struct{}{}:
	default:
	}
}

// enrichRequest is one queued background pass: a Library, how much to re-enrich
// (ModeNew for the scan/sweep triggers; ModeFull for a policy change; whatever the
// Admin asked for on a manual pass), and an optional settled-callback.
//
// done, when set, fires once no pass is in flight for that Library any more — the
// affordance scanner.StartScan takes for the same reason, so a test can await a
// background job deterministically. The automatic triggers pass nil.
type enrichRequest struct {
	libraryID string
	mode      enrich.Mode
	done      func(enrich.Result, error)
}

// enqueueEnrich requests a background ModeNew Enrichment pass for a Library (the
// scan/sweep triggers — only never-enriched Titles).
func (a *App) enqueueEnrich(libraryID string) {
	a.enqueue(enrichRequest{libraryID: libraryID, mode: enrich.ModeNew})
}

// reenricherFunc adapts App.enqueueEnrich to catalog.Reenricher — the seam the
// Placement Apply asks for re-enrichment through. The queue is non-blocking and
// drops rather than stalls, which is exactly the "must not fail the Apply"
// posture the domain wants.
type reenricherFunc func(libraryID string)

func (f reenricherFunc) ReenrichLibrary(libraryID string) { f(libraryID) }

// enrichSlotLister adapts the enrich service to catalog.SlotLister — the seam the
// file matcher fills a Slot's provider record through (ADR-0044).
//
// The adapter lives here rather than in either package because the two speak
// deliberately different vocabularies: catalog is kind-neutral (groups and slots,
// so the Album matcher is the same contract) while enrich is TV-shaped (seasons
// and episodes, which is what TMDB's API actually is). Translating in the wiring
// keeps the browse domain from importing a metadata provider's world view.
type enrichSlotLister struct{ svc *enrich.Service }

// Unavailable maps enrich's two "cannot list" answers onto the reasons the
// matcher's UI explains. They are distinct because the fixes are: one is a
// switch, the other is a different provider.
func (l enrichSlotLister) Unavailable() string {
	switch l.svc.EpisodeListingUnavailable() {
	case enrich.EpisodeListingDisabled:
		return catalog.SlotsEnrichmentDisabled
	case enrich.EpisodeListingUnsupported:
		return catalog.SlotsProviderCannotList
	}
	return ""
}

func (l enrichSlotLister) ListGroups(ctx context.Context, seriesID string) ([]catalog.SlotGroupSummary, error) {
	seasons, err := l.svc.SeriesSeasons(ctx, seriesID)
	if err != nil {
		return nil, err
	}
	out := make([]catalog.SlotGroupSummary, 0, len(seasons))
	for _, s := range seasons {
		out = append(out, catalog.SlotGroupSummary{Number: s.Season, SlotCount: s.EpisodeCount})
	}
	return out, nil
}

func (l enrichSlotLister) ListSlots(ctx context.Context, seriesID string, group int) ([]catalog.SlotRecord, error) {
	eps, err := l.svc.SeasonEpisodes(ctx, seriesID, group)
	if err != nil {
		return nil, err
	}
	out := make([]catalog.SlotRecord, 0, len(eps))
	for _, e := range eps {
		out = append(out, catalog.SlotRecord{
			Group: e.Season, Slot: e.Episode, Name: e.Name,
			Overview: e.Overview, AirDate: e.AirDate, StillURL: e.StillURL,
		})
	}
	return out, nil
}

// enqueueEnrichFull requests a background ModeFull re-enrich (every Title) — the
// policy-change path, which must re-apply the new policy across the whole Library.
func (a *App) enqueueEnrichFull(libraryID string) {
	a.enqueue(enrichRequest{libraryID: libraryID, mode: enrich.ModeFull})
}

// enqueue is the shared non-blocking enqueue used by the AUTOMATIC triggers
// (auto-after-scan, the scheduled sweep, a policy change, a Placement Apply).
// Their posture is unchanged and deliberately so: they are best-effort background
// work nobody is watching, they never refuse on account of a pass already
// running, and a start that cannot happen is logged rather than surfaced — there
// is no caller to surface it to. The Admin's manual pass goes through
// StartEnrichPass instead, which answers all three failures out loud.
func (a *App) enqueue(req enrichRequest) {
	if err := a.dispatchEnrichPass(req, false); err != nil && !errors.Is(err, enrich.ErrPassQueueFull) {
		// A full queue already logged itself in dispatchEnrichPass; anything else
		// (no worker) is worth one line, because it means this trigger is inert.
		log.Printf("obelo: not enqueuing a %s enrich pass of %q: %v", req.mode, req.libraryID, err)
	}
}

// runEnrichWorker drains enrichQueue until ctx is cancelled, running one
// background Enrichment pass per enqueued Library in the mode it carries.
// Serialized by the enrich service's per-Library lock, so it never races a
// concurrent pass.
//
// ctx is the APPLICATION's background context, never a request's. That is the
// whole point of routing the manual pass through here (ADR-0051 amendment): a
// fifteen-minute recheck cannot be killed by the operator reloading the page that
// started it.
func (a *App) runEnrichWorker(ctx context.Context) {
	a.enrichWorkerUp.Store(true)
	defer func() {
		a.enrichWorkerUp.Store(false)
		close(a.enrichDone)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-a.enrichQueue:
			a.noteEnrichStart(req.libraryID, req.mode)
			res, err := a.runEnrichPass(ctx, req.libraryID, req.mode)
			a.settleEnrichPass(req.libraryID, res, err, true)
		}
	}
}

// runEnrichPass runs one pass (in the given mode) and publishes enrichProgress
// (per-Title) plus a terminal Complete event. Errors are logged, never fatal —
// enrichment is the optional decorator step (ADR-0001/0002) — and returned so the
// caller can settle the Library's status with them.
//
// Every progress tick is recorded on the in-memory status as well as published,
// so a client that was not connected when the tick went out (a page reloaded
// mid-pass) can still ask where the pass has got to.
func (a *App) runEnrichPass(ctx context.Context, libID string, mode enrich.Mode) (enrich.Result, error) {
	cb := func(p enrich.Progress) {
		a.noteEnrichProgress(libID, p)
		a.Events.PublishEnrichProgress(events.EnrichProgress{
			LibraryID: p.LibraryID, Total: p.Total, Done: p.Done,
			Matched: p.Matched, Unmatched: p.Unmatched, Failed: p.Failed,
			Disabled: p.Disabled, Retrying: p.Retrying,
		})
	}
	res, err := a.Enrich.EnrichLibraryProgress(ctx, libID, mode, cb)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("obelo: enrich pass of %q: %v", libID, err)
		}
		// Terminal-on-error, mirroring handleScan's done callback: a failed pass
		// never reaches the success event below, and a client left showing
		// "Re-checking…" forever is the same silence this ADR exists to end.
		a.Events.PublishEnrichProgress(events.EnrichProgress{LibraryID: libID, Complete: true})
		return enrich.Result{}, err
	}
	a.Events.PublishEnrichProgress(events.EnrichProgress{
		LibraryID: libID, Total: res.Total, Done: res.Total,
		Matched: res.Matched, Unmatched: res.Unmatched,
		Failed: res.Failed, Disabled: res.Disabled, Retrying: res.Retrying,
		Complete: true,
	})
	// The pass changed the Library's metadata/artwork: nudge clients to refetch
	// (library-scoped), mirroring the manual enrich handler (PRD story 6).
	a.Events.PublishLibraryUpdated(libID)
	return res, nil
}

// runScheduledEnrich is the always-on safety-net sweep, reworked to be dynamically
// reconfigurable (enrichment-runtime-settings). It does NOT capture a fixed
// interval: each cycle it reads EnrichInterval from the DB and either parks (when
// the interval is <= 0 / disabled) or waits that long and then sweeps every Library,
// enqueuing a pass that backfills still-'pending' Titles. It selects on {a timer
// sized to the current interval, the wake channel, ctx.Done()}: a settings PUT pokes
// the wake channel (via SettingsChanged), so re-enabling from 0 or shrinking a long
// interval applies immediately rather than on the next tick. Errors are logged,
// never fatal — the safety net must keep running.
func (a *App) runScheduledEnrich(ctx context.Context) {
	defer close(a.enrichSchedDone)
	for {
		secs := a.enrichIntervalSeconds()
		if secs <= 0 {
			// Disabled: park until a settings change wakes us (or shutdown).
			select {
			case <-ctx.Done():
				return
			case <-a.enrichReschedule:
				continue
			}
		}
		timer := time.NewTimer(time.Duration(secs) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-a.enrichReschedule:
			// Settings changed: re-read the interval and resize the timer.
			timer.Stop()
			continue
		case <-timer.C:
			// A change to 0 while we waited disables the sweep for this cycle.
			if a.enrichIntervalSeconds() <= 0 {
				continue
			}
			a.sweepEnrich(ctx)
		}
	}
}

// enrichIntervalSeconds reads the current scheduled-enrich cadence from the DB (0
// disables the sweep). A read error is logged and treated as disabled, so a
// transient DB hiccup parks the scheduler rather than spinning.
func (a *App) enrichIntervalSeconds() int {
	behavior, err := a.DB.EnrichmentBehavior()
	if err != nil {
		log.Printf("obelo: reading enrich interval: %v", err)
		return 0
	}
	return behavior.EnrichIntervalSeconds
}

// sweepEnrich enqueues a background enrich pass for every Library (the safety-net
// backfill), gated per-Library on the live enablement snapshot.
func (a *App) sweepEnrich(ctx context.Context) {
	libs, err := a.DB.Libraries()
	if err != nil {
		log.Printf("obelo: scheduled enrich: listing libraries: %v", err)
		return
	}
	for _, lib := range libs {
		if ctx.Err() != nil {
			return
		}
		// Somebody else's Library, enriched by somebody else (ADR-0056 §1).
		if lib.Linked() {
			continue
		}
		a.enqueueEnrichIfEnabled(lib.ID)
	}
}

// Close releases resources owned by the App: it stops the background goroutines
// (the scheduled scan, the session reaper, the enrich worker + scheduled
// enrich), waits for each to exit, closes the realtime Broker (releasing any SSE
// subscribers), and closes the database.
func (a *App) Close() error {
	if a.recheckCancel != nil {
		a.recheckCancel()
		<-a.recheckDone
		if a.tokenSweepDone != nil {
			<-a.tokenSweepDone
		}
		a.recheckCancel = nil
	}
	if a.cancel != nil {
		a.cancel()
		if a.schedDone != nil {
			<-a.schedDone
		}
		if a.reaperDone != nil {
			<-a.reaperDone
		}
		if a.enrichDone != nil {
			<-a.enrichDone
		}
		if a.enrichSchedDone != nil {
			<-a.enrichSchedDone
		}
		if a.rotationDone != nil {
			<-a.rotationDone
		}
		a.cancel = nil
	}
	// Stop Marker detection before anything it reads goes away; its in-flight
	// decoder is killed and waited for.
	if a.markerDetector != nil {
		a.markerDetector.Close()
	}
	if a.seekPreviews != nil {
		a.seekPreviews.Close()
	}
	// The same for the Marker providers' asking: cancelled and waited for, so none
	// saves into a closed database or calls a closed Plugin.
	if a.markerFetch != nil {
		a.markerFetch.Close()
	}
	// End every Playback session once the reaper has stopped, so no remux or
	// transcode ffmpeg outlives the server: each is killed and WAITED for before its
	// scratch dir under the data dir is removed. Left running, a job keeps writing
	// segments into a directory that whoever owns the data dir may be deleting.
	if a.Playback != nil {
		a.Playback.EndAllSessions()
	}
	if a.Online != nil {
		a.Online.EndAll()
	}
	// EndAllSessions fires the observer, which spawns the relay-end calls; let them
	// finish (bounded by relayEndTimeout) before the link Service and DB go away.
	if a.relayEnds != nil {
		a.relayEnds.Wait()
	}
	// Stop the per-Link sync goroutines and their outbound subscriptions before the
	// Broker goes, for the Tailnet's reason: a transition published into a closed
	// Broker is a panic, and a subscription left open is a goroutine leaked past
	// the App that owned it.
	if a.linkSyncer != nil {
		a.linkSyncer.Stop()
	}
	// Stop the Tailnet node and its watcher before the Broker goes, so the last
	// transitions have somewhere to go and nothing is left publishing into a closed
	// Broker. The SETTINGS are untouched: an enabled node must come back up on the
	// next boot, which is the difference between shutting down and disconnecting.
	if a.tailnetMgr != nil {
		_ = a.tailnetMgr.Close()
	}
	// Drop the Event sink subscription and stop the sink workers before the Broker
	// goes, for the same reason: a subscription left open is a goroutine leaked past
	// the App that owned it. Whatever the sinks still had queued is DISCARDED — sink
	// delivery is best-effort and in memory, and a restart losing a queued event is
	// the documented behavior, not a bug (ADR-0057 decision 6).
	if a.sinkTranslator != nil {
		a.sinkTranslator.Stop()
	}
	if a.sinkManager != nil {
		a.sinkManager.Dispatcher().Close()
	}
	// Then the wasm runtimes, AFTER the sinks that call into them have stopped:
	// closing a runtime out from under an in-flight delivery would trap the guest
	// on the way out and record a failure against a Plugin that was doing nothing
	// wrong.
	if a.pluginManager != nil {
		_ = a.pluginManager.Close(context.Background())
	} else if a.installedPlugins != nil {
		_ = a.installedPlugins.Close(context.Background())
	}
	if a.Events != nil {
		a.Events.Close()
	}
	if a.DB != nil {
		return a.DB.Close()
	}
	return nil
}

// resolveBackend turns the operator-facing HardwareAccel knob into the concrete,
// VALIDATED transcode.Resolution the playback Service runs with — the setup-time
// detection/validation pass (ADR-0009: detection is a setup-time concern, never
// per-stream). It maps config → the preference (accelFromConfig), then runs the
// detector ONCE: the preference is validated against the host (encoder present +
// a real test-encode) and resolved to a concrete backend, or warned-and-fallen-
// back to the always-available CPU path. A misconfigured/absent backend can never
// take down playback — the server always boots and plays. A bounded context keeps
// a hung ffmpeg from blocking boot; the probes are sub-second in practice.
//
// It returns the FULL Resolution (not just its Accel): the caller keeps the
// requested/reason/degraded context so the admin /transcoding surface (ADR-0029)
// can show the "did my GPU config take" story, not just the resolved backend.
//
// A single startup log line records the resolution (loudly when an explicitly-
// configured backend fell back to CPU), so an operator can confirm the GPU is
// actually being used or see why it isn't.
func resolveBackend(detector transcode.Detector, h config.HWAccel) transcode.Resolution {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res := detector.Resolve(ctx, accelFromConfig(h))
	if res.Warn {
		log.Printf("obelo: hardware acceleration: WARNING — %s", res.Reason)
	} else {
		log.Printf("obelo: hardware acceleration: %s", res.Reason)
	}
	return res
}

// resolveFFmpegAvailability runs the setup-time "is there a usable ffmpeg here"
// probe ONCE and logs the answer, mirroring resolveBackend's shape (and ADR-0009's
// setup-time posture) for the question underneath it. A bounded context keeps a
// wedged binary from blocking boot; the probe is milliseconds in practice.
//
// The answer is never fatal: a server with no ffmpeg boots and serves direct play
// exactly as before — it just stops CLAIMING a transcode tier it cannot deliver.
// That is why the unavailable branch logs loudly: an operator whose clients have
// quietly hidden their transcode affordance needs one line telling them ffmpeg is
// missing (or broken), not silence.
func resolveFFmpegAvailability(probe transcode.AvailabilityProbe) transcode.Availability {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	av := probe.Resolve(ctx)
	if av.Available {
		log.Printf("obelo: transcode tier: %s", av.Reason)
	} else {
		log.Printf("obelo: transcode tier: WARNING — %s", av.Reason)
	}
	return av
}

// resolvedDefaultKeys is the default-credential chain's answer for the two
// providers the maintainer ships a key for (ADR-0032): the operator's BYOK key
// wins, else the cached rotation key, else the build-injected bootstrap key.
//
// These two ids, and the rotator's matching pair in rotation.go, are the only
// providers this binary still names outside the seeding table
// (.scratch/bundled-plugins: issue 01) — and they are named for a reason that
// survives the port: the keys are the MAINTAINER'S, bundled with official builds
// for these two sources specifically, so which sources they belong to is a fact
// about the release rather than about the provider set.
func resolvedDefaultKeys(cfg config.Config, rot config.RotationKeys) map[string]string {
	tmdbKey, _ := cfg.ResolveTMDBKey(rot)
	fanartKey, _ := cfg.ResolveFanartTVKey(rot)
	return map[string]string{
		config.ProviderTMDB:     tmdbKey,
		config.ProviderFanartTV: fanartKey,
	}
}

// providerConfigFromConfig maps the environment-supplied provider settings into the
// decoupled enrich.ProviderConfig the builder consumes — the boot-time composition,
// used until the Manager's first Reload replaces it with the DB-authoritative one.
// It is the config vocabulary meeting the Enrichment domain (enrich never imports
// config, ADR-0006), and like SettingsToProviderConfig it treats every provider the
// same way (.scratch/bundled-plugins: issue 01).
func providerConfigFromConfig(cfg config.Config) enrich.ProviderConfig {
	rateLimitMs := int(cfg.MusicBrainzRateLimit / time.Millisecond)
	out := enrich.ProviderConfig{
		MetadataLanguage:  cfg.MetadataLanguage,
		RateLimitMillis:   &rateLimitMs,
		ProviderKeys:      map[string]string{},
		ProviderEndpoints: map[string]enrich.ProviderEndpoint{},
		ProviderActive:    map[string]bool{},
	}
	for id, p := range cfg.Providers {
		// A URL the operator set in the environment or the config is theirs, as a
		// URL an Admin typed is; one left at its shipped default is not.
		out.ProviderEndpoints[id] = enrich.ProviderEndpoint{URL: p.URL, URL2: p.URL2, URLEntered: p.URLSet, URL2Entered: p.URL2Set}
		// A source is on when it holds a key or was explicitly opted in — the same
		// rule the settings derivation applies to a row, asked of the environment.
		out.ProviderActive[id] = p.Key != "" || p.Enabled
		if p.Key != "" {
			out.ProviderKeys[id] = p.Key
		}
	}
	// NO SPECIAL CASE, and this comment is what replaces one. The twin of
	// SettingsToProviderConfig's Cover-Art fixup stood here until
	// .scratch/bundled-plugins issue 06: the Cover Art Archive was a provider id of
	// its own whose base URL had to be resolved into the music lead's SECOND URL,
	// because it was an artwork host wearing a provider's clothes. It is now the
	// MusicBrainz plugin's own second host, and OBELO_COVERART_BASE_URL fills
	// `(musicbrainz, url2)` directly in config.ProviderEnvTable() — so the loop
	// above, which copies p.URL2 for every provider alike, is the whole of it.
	return out
}

// seedInputFromConfig maps the config provider knobs to enrich.SeedInput — the one
// place the config vocabulary meets the Enrichment domain (enrich never imports
// config, ADR-0006). Used only for the first-boot seed: after the DB-backed
// provider settings exist, config's provider values are ignored at runtime.
//
// The TMDB and fanart.tv keys are RESOLVED through the default-credential
// precedence chain (ADR-0032): the operator's BYOK key wins, else the cached
// rotation key (rot), else the build-injected bootstrap key bundled with official
// builds — so a fresh OFFICIAL install seeds the bundled default and enriches out
// of the box (still gated by the first-run consent decision, which is undecided on
// a fresh install). A build-from-source binary has no bootstrap key, so this
// resolves to the operator key or none. Seeding only ever fires on a fresh install
// (settings empty), so a deployment whose consent decision is already recorded
// never has it silently overwritten. On a fresh install rot is empty (no fetch has
// happened — consent is undecided), so the seed uses the bootstrap key; the
// rotation layer's live effect is applied post-boot by the key rotator (see
// rotation.go).
func seedInputFromConfig(cfg config.Config, rot config.RotationKeys) enrich.SeedInput {
	rows := cfg.SeedProviderRows(resolvedDefaultKeys(cfg, rot))
	providers := make([]enrich.ProviderSeed, 0, len(rows))
	for _, r := range rows {
		providers = append(providers, enrich.ProviderSeed{
			Slug:         r.Provider,
			Enabled:      r.Enabled,
			APIKey:       r.APIKey,
			BaseURL:      r.BaseURL,
			ImageBaseURL: r.ImageBaseURL,
		})
	}
	return enrich.SeedInput{
		Providers:        providers,
		MetadataLanguage: cfg.MetadataLanguage,
		// Behavior knobs seeded from config on first boot (then DB-authoritative).
		// Durations collapse to the DB's integer units: seconds for the interval,
		// milliseconds for the throttle.
		AutoEnrichAfterScan:    cfg.AutoEnrichAfterScan,
		EnrichIntervalSeconds:  int(cfg.EnrichInterval / time.Second),
		MusicBrainzRateLimitMs: int(cfg.MusicBrainzRateLimit / time.Millisecond),
		// First-run consent (ADR-0032): nil leaves it undecided (fresh install prompts,
		// no outbound calls); a headless OBELO_ENRICHMENT_CONSENT pre-seeds it.
		ConsentGranted: cfg.EnrichmentConsentGranted,
	}
}

// logCredentialPosture logs, once at boot, where the default metadata credentials
// resolve from (ADR-0032), keyed on the TMDB (authoritative video) source; the
// fanart.tv key follows the same precedence chain. It exists mainly for story 4:
// an operator running a build-from-source binary sees a plain message that no
// keys are bundled and BYOK is expected, so the absence of enrichment is
// explained, not mysterious. rot carries any keys already cached from a prior
// rotation fetch (empty on a fresh install). Consent still gates whether any call
// is made.
func logCredentialPosture(cfg config.Config, rot config.RotationKeys) {
	switch _, src := cfg.ResolveTMDBKey(rot); src {
	case config.CredentialOperator:
		log.Printf("obelo: metadata credentials: using your operator key (BYOK); zero maintainer contact")
	case config.CredentialRotation:
		log.Printf("obelo: metadata credentials: using a rotated default key from the rotation endpoint (official build) — set OBELO_TMDB_API_KEY / OBELO_FANART_TV_API_KEY to use your own (BYOK), or OBELO_KEY_ROTATION=off to disable rotation")
	case config.CredentialBootstrap:
		log.Printf("obelo: metadata credentials: using the bundled default keys (official build) — set OBELO_TMDB_API_KEY / OBELO_FANART_TV_API_KEY to use your own (BYOK)")
	default:
		log.Printf("obelo: metadata credentials: no default keys are bundled in this build — set OBELO_TMDB_API_KEY / OBELO_FANART_TV_API_KEY to enable enrichment (BYOK); otherwise metadata stays sparse (ADR-0001)")
	}
}

// accelFromConfig maps the operator-facing config.HWAccel knob to the transcode
// tier's preference Accel — the one place the config vocabulary meets the encode
// backend (config stays low-level and never imports transcode). HWAccelOff (and
// the zero value) is the always-available CPU path; every other value passes its
// 1:1 transcode.Accel through to the detector (resolveAccel), which validates it
// and resolves auto / an explicit backend to a concrete, validated value.
func accelFromConfig(h config.HWAccel) transcode.Accel {
	switch h {
	case config.HWAccelAuto:
		return transcode.AccelAuto
	case config.HWAccelNVENC:
		return transcode.AccelNVENC
	case config.HWAccelVAAPI:
		return transcode.AccelVAAPI
	case config.HWAccelQSV:
		return transcode.AccelQSV
	case config.HWAccelVideoToolbox:
		return transcode.AccelVideoToolbox
	default: // HWAccelOff, "" (zero value), or any unexpected value → CPU.
		return transcode.AccelCPU
	}
}

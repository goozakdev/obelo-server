// Package testharness boots the full server over net/http/httptest against a
// temp SQLite database and a temp data root, for black-box HTTP API tests.
//
// This is the single testing seam for the whole project (PRD: assert external
// behavior through the HTTP API, never internal module shapes). Every later
// slice reuses this: arrange fixtures + temp data dir, drive the server with
// HTTP requests, assert on responses and observable state.
//
// Conventions:
//   - One Server per test (or subtest), torn down via t.Cleanup.
//   - Temp data root via t.TempDir(); the SQLite DB lives inside it, exactly as
//     in production (app.New owns that wiring).
//   - Checked-in fixtures live under each package's testdata/ tree; helpers
//     here resolve paths into it.
package testharness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/goozakdev/obelo-server/internal/app"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/bundled/bundledtest"
	"github.com/goozakdev/obelo-server/internal/config"
	"github.com/goozakdev/obelo-server/internal/enrich"
	"github.com/goozakdev/obelo-server/internal/gpu"
	"github.com/goozakdev/obelo-server/internal/markerdetect"
	"github.com/goozakdev/obelo-server/internal/plugins"
	"github.com/goozakdev/obelo-server/internal/seekpreview"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/subfetch"
	"github.com/goozakdev/obelo-server/internal/tailnet"
	"github.com/goozakdev/obelo-server/internal/transcode"
	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// Server is a running test server plus the handles a test needs to drive and
// inspect it.
type Server struct {
	t         *testing.T
	app       *app.App
	http      *httptest.Server
	DataDir   string
	closeOnce sync.Once
}

// Option customizes how a Server boots. Most options tweak the config; the
// Enrichment seam options inject fakes into the app wiring so the black-box
// tests drive enrichment with zero network (mirroring how the scanner fakes the
// Prober).
type Option func(*builder)

// builder accumulates the boot config plus any app-level wiring overrides.
type builder struct {
	cfg     config.Config
	appOpts []app.Option
}

// WithDataDir overrides the data directory (default: a fresh t.TempDir()).
func WithDataDir(dir string) Option {
	return func(b *builder) { b.cfg.DataDir = dir }
}

// WithScanInterval sets the scheduled-scan cadence (0 disables it). Tests that
// want to observe the periodic scan firing set a short interval; the default
// harness disables it so unrelated tests are deterministic and quiet.
func WithScanInterval(d time.Duration) Option {
	return func(b *builder) { b.cfg.ScanInterval = d }
}

// WithLinkSyncInterval turns the background refresh of linked Libraries on and
// sets its cadence (0 disables it). The default harness disables it, for the
// scheduled scan's reason and one more: a linked home Server holds a LONG-LIVED
// /events subscription to its sharer, and httptest.Server.Close blocks on an
// in-flight request — so a test that closes a sharer mid-run would hang on a
// stream it never asked for. Tests that exercise the nudge, the timer or the
// backoff opt in.
func WithLinkSyncInterval(d time.Duration) Option {
	return func(b *builder) { b.cfg.LinkSyncInterval = d }
}

// WithSessionIdleTimeout sets the Playback-session reaper's idle window (0
// disables the reaper). The default harness disables it so unrelated tests stay
// deterministic; the reaping test opts in with a short value to watch a silent
// session get ended.
func WithSessionIdleTimeout(d time.Duration) Option {
	return func(b *builder) { b.cfg.SessionIdleTimeout = d }
}

// WithTrustedProxies sets the reverse-proxy allowlist (OBELO_TRUSTED_PROXIES,
// ADR-0041) as CIDR prefixes or bare addresses. The default harness sets none,
// which is the production default and means no X-Forwarded-* header is believed
// from anyone — so the spoofing tests that assert a forged header cannot mint a
// fresh rate-limit budget need no option at all, and keep asserting the shipped
// default.
//
// A test that opts in is describing the OTHER deployment: a proxy the operator
// vouched for. Pair it with JSONFrom, which is the only helper that can present a
// chosen peer address — from the httptest listener every request arrives from
// 127.0.0.1, so trusting that CIDR there makes the LISTENER the trusted proxy,
// which is exactly what the X-Forwarded-Proto cookie tests want and exactly what
// an X-Forwarded-For test must avoid.
func WithTrustedProxies(cidrs ...string) Option {
	return func(b *builder) { b.cfg.TrustedProxies = append(b.cfg.TrustedProxies, cidrs...) }
}

// WithSetupRequireClaim forces the first-Admin claim token for every origin
// (OBELO_SETUP_REQUIRE_CLAIM, ADR-0072). Without it the harness's loopback
// requests are local and setup skips the token.
func WithSetupRequireClaim() Option {
	return func(b *builder) { b.cfg.SetupRequireClaim = true }
}

// WithTranscodeCap sets the global concurrent-transcode cap (ADR-0009
// governance; 0 = unlimited). The governance tests set it to 1 to drive the
// SERVER_BUSY path — start one transcode, then assert a second transcode-
// requiring request is rejected while direct play / remux still succeed.
func WithTranscodeCap(n int) Option {
	return func(b *builder) { b.cfg.MaxConcurrentTranscodes = n }
}

// WithHardwareAccel sets the hardware-acceleration knob (ADR-0009). Production
// defaults to auto, whereas the test harness defaults to off (CPU libx264) so
// tests stay deterministic and avoid spawning per-boot ffmpeg encoder probes;
// tests exercising a real hardware backend opt in here.
func WithHardwareAccel(a config.HWAccel) Option {
	return func(b *builder) { b.cfg.HardwareAccel = a }
}

// WithBackendResolution pins the setup-time hardware-accel Resolution (ADR-0009)
// so the admin /transcoding surface's backend projection — active/requested/
// reason/degraded — can be asserted deterministically on a GPU-less box. It
// injects a transcode.StaticDetector, bypassing the real ffmpeg-probing detector
// (which only ever resolves to CPU without hardware, so it cannot exercise the
// degraded or hardware-active states). Unlike WithHardwareAccel (which sets the
// requested config knob and runs the real detector), this fixes the whole outcome.
func WithBackendResolution(res transcode.Resolution) Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithDetector(transcode.StaticDetector{Resolution: res}))
	}
}

// WithFFmpegAvailability pins the setup-time "is there a usable ffmpeg" answer,
// which drives the handshake's features.transcode flag AND the binary the
// transcode Runner spawns. Pass true for a server that advertises and serves the
// transcode tier; false for one that has no ffmpeg at all — which points the
// Runner at a path that cannot exist, so the advertisement and the actual failure
// mode are exercised together rather than the flag being asserted in isolation.
//
// It exists because neither direction is otherwise testable: a developer box has
// ffmpeg (so the false case is unreachable) and a CI box may not (so the true case
// is), and no test may install or delete a binary to find out.
func WithFFmpegAvailability(available bool) Option {
	return func(b *builder) {
		av := transcode.Availability{
			Available: available,
			Reason:    "pinned by the test harness",
		}
		if !available {
			// A path no host has, so a transcode request really does fail to spawn
			// ffmpeg — the honest error the false flag promises clients they will get.
			av.Binary = filepath.Join(string(filepath.Separator), "nonexistent", "obelo-test-", "ffmpeg")
		}
		b.appOpts = append(b.appOpts, app.WithFFmpegAvailability(transcode.StaticAvailability{Availability: av}))
	}
}

// WithGPUProbe injects the best-effort GPU-telemetry probe (ADR-0029) so the
// /transcoding gpu block can be driven across every availability state — populated
// telemetry, unavailable, and (via a non-NVENC backend) never-queried — without a
// real GPU, mirroring the encode-probe discipline of detect_test.go.
func WithGPUProbe(p gpu.Probe) Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithGPUProbe(p))
	}
}

// WithTailnet injects the Tailnet node (ADR-0043) the state machine drives,
// following WithGPUProbe / WithMetadataProvider. It is how the settings, the five
// admin endpoints, the connect/disconnect/forget state machine, the expiry
// reporting and the boot path are exercised at all — against tailnet.Fake, with no
// coordination server and no network, in BOTH builds.
//
// The default harness injects NONE, and that is deliberate rather than lazy: it
// keeps the tag-less and tagged suites identical, and it means a test that forgets
// to inject a fake cannot accidentally get the real `tsnet` node and go looking
// for somebody's Tailnet. Production injects its own (cmd/obelo passes
// tailnet.NewNode()); no node here answers every Tailnet operation with the same
// error naming the build.
func WithTailnet(n tailnet.Node) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithTailnet(n)) }
}

// WithTailnetAuthKey pins the pre-authorized Tailnet join key (production reads
// OBELO_TAILSCALE_AUTHKEY at join time). A test uses it to push a known value
// through a join and then prove that value reached no table, no log line, and no
// API response.
func WithTailnetAuthKey(key string) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithTailnetAuthKey(key)) }
}

// WithTailnetEnabled seeds the Tailnet desired state (OBELO_TAILSCALE_ENABLED) on
// the harness's fresh DB, so a server boots with an ENABLED node — the
// connects-at-boot path. Like every OBELO_TAILSCALE_* knob it seeds first boot
// only; a second server over the same data dir ignores it, which is exactly what
// the seeding test asserts.
func WithTailnetEnabled(on bool) Option {
	return func(b *builder) { b.cfg.TailnetEnabled = on }
}

// WithTailnetHostname seeds the MagicDNS hostname (OBELO_TAILSCALE_HOSTNAME).
// Empty (the default) derives one from the Server's display name.
func WithTailnetHostname(h string) Option {
	return func(b *builder) { b.cfg.TailnetHostname = h }
}

// WithTailnetControlURL seeds the coordination server (OBELO_TAILSCALE_CONTROL_URL)
// — the operator's own Headscale rather than Tailscale's.
func WithTailnetControlURL(u string) Option {
	return func(b *builder) { b.cfg.TailnetControlURL = u }
}

// WithTailnetHTTPS seeds the tailnet :443 opt-in (OBELO_TAILSCALE_HTTPS).
func WithTailnetHTTPS(on bool) Option {
	return func(b *builder) { b.cfg.TailnetHTTPSEnabled = on }
}

// WithEnrichmentKey sets the TMDB API key so Enrichment is ENABLED (otherwise it
// is the disabled no-op). The value is opaque to the fake provider; it only flips
// config.EnrichmentEnabled. Pair with WithMetadataProvider to drive a real pass.
func WithEnrichmentKey(key string) Option {
	return func(b *builder) { b.cfg.SetProviderKey(config.ProviderTMDB, key) }
}

// WithEnrichmentConsent seeds the first-run Enrichment consent decision (ADR-0032)
// on the harness's fresh DB: true grants (the harness default), false declines,
// and passing the undecided state is done by seeding declined then driving the API
// — a fresh install with NO decision is modeled by WithoutEnrichmentConsent. Use
// this to prove the gate: a declined server makes zero outbound provider calls even
// with a provider configured.
func WithEnrichmentConsent(granted bool) Option {
	return func(b *builder) { b.cfg.EnrichmentConsentGranted = &granted }
}

// WithoutEnrichmentConsent leaves the first-run consent UNDECIDED on the fresh DB
// (ADR-0032), modeling a brand-new install that has not yet answered the prompt —
// the state under which the server must make no outbound enrichment calls and the
// SPA shows the consent prompt.
func WithoutEnrichmentConsent() Option {
	return func(b *builder) { b.cfg.EnrichmentConsentGranted = nil }
}

// WithMusicBrainzEnabled turns ON Music enrichment without a TMDB key (MusicBrainz
// needs none). Video kinds stay disabled unless WithEnrichmentKey
// is also set. Pair with WithMetadataProvider to drive a Music pass with no network.
func WithMusicBrainzEnabled(on bool) Option {
	return func(b *builder) { b.cfg.SetProviderEnabled(config.ProviderMusicBrainz, on) }
}

// WithAutoEnrich enables (or disables) the auto-after-scan background Enrichment
// trigger. The default harness disables it so the manual-enrich tests stay
// deterministic (a scan won't race a background pass); the auto-enrich test opts
// in. Pair with WithEnrichmentKey + WithMetadataProvider to drive a real pass.
func WithAutoEnrich(on bool) Option {
	return func(b *builder) { b.cfg.AutoEnrichAfterScan = on }
}

// WithEnrichInterval sets the scheduled-enrich cadence (0 disables it). The
// default harness disables it; the scheduled-enrich test sets a short value to
// watch the sweep fire.
func WithEnrichInterval(d time.Duration) Option {
	return func(b *builder) { b.cfg.EnrichInterval = d }
}

// WithArtworkCandidateCacheTTL sets the artwork-picker candidate cache lifetime
// (0 disables the cache with no behavior change). The default harness leaves the
// production default; the candidate-cache tests set a tiny TTL to observe expiry
// re-query, or 0 to assert the disabled path re-queries every open.
func WithArtworkCandidateCacheTTL(d time.Duration) Option {
	return func(b *builder) { b.cfg.ArtworkCandidateCacheTTL = d }
}

// WithoutEnrichWorker boots a server with NO background enrich worker, so nothing
// ever drains the enrich queue. It is the only way to reach the state
// POST /libraries/{id}/enrich must report plainly instead of accepting and
// forgetting (ADR-0051's amendment): a press that can never become a pass. No
// configuration produces it on a running server — which is exactly why the branch
// needs a seam, because until it had one the endpoint's answer for that state had
// never been seen by anybody.
func WithoutEnrichWorker() Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithoutEnrichWorker()) }
}

// WithEnrichQueueCapacity sets how many background Enrichment passes may wait for
// the worker (default 64). A test sets it to 1 so the queue-FULL refusal is three
// requests away instead of sixty-six.
func WithEnrichQueueCapacity(n int) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithEnrichQueueCapacity(n)) }
}

// WithMetadataProvider injects a fake Enrichment MetadataProvider (no network).
func WithMetadataProvider(p enrich.MetadataProvider) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithMetadataProvider(p)) }
}

// WithMetadataPlugins registers extra Metadata provider Plugins beside the
// Built-ins (ADR-0057), so a black-box test can drive a server that has a source
// this binary does not ship. Everything downstream — the settings API, the
// Authoritative-provider candidate list, the per-Library Enrichment policy, the
// composed chain — treats it as a registration like any other, which is the point:
// it is the only way to check that an Installed plugin may LEAD a Library
// (ADR-0057 decision 4) without shipping one.
//
// Unlike WithMetadataProvider and WithProviderBuilder it substitutes nothing: the
// real catalog and the real builder stay in charge, so the Plugin reaches the pass
// only if its settings row and the Library's policy actually say so.
func WithMetadataPlugins(regs ...pluginapi.MetadataProviderRegistration) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithMetadataPlugins(regs...)) }
}

// WithPluginCallTimeout shortens the per-call budget the Installed-plugin loader
// gives a guest (default: plugins.DefaultCallTimeout, ten seconds).
//
// It exists for exactly one kind of test: a guest that NEVER RETURNS has to be
// killed by the runtime, three times over, before the Plugin is disabled, and at
// the production budget that is half a minute of a suite sitting still watching
// something work correctly. Nothing else about the loader changes — the same
// deadline mechanism does the same thing, sooner.
func WithPluginCallTimeout(d time.Duration) Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithPluginOptions(plugins.Options{CallTimeout: d}))
	}
}

// WithPluginMetadataCallBudget shortens the budget ONE call into a Metadata
// provider guest gets, and the slice of it a fetch must leave behind
// (.scratch/bundled-plugins: issue 06).
//
// It exists for one kind of test: a source too slow to answer inside its budget,
// which is what an outage looks like from a pass's point of view. At the production
// figures — 30 seconds, or the 90 a self-paced source may ask for — watching that
// happen costs a minute of a suite sitting still, and the assertion is about the
// RATIO between how long the source takes and how long the call has, not about the
// numbers themselves. Nothing else about the loader changes: the same deadline
// mechanism does the same thing, sooner.
//
// It sets the CAP as well as the default, and it has to: a manifest may raise its
// own metadata budget (ADR-0059 decision 6) and the MusicBrainz plugin does, so
// lowering only the default would leave that plugin running at the ninety seconds
// its manifest asks for. The cap is what a manifest's request is clamped against,
// with a log line naming both numbers.
//
// It REPLACES the whole plugins.Options, as WithPluginCallTimeout does, so the two
// are not usable together.
func WithPluginMetadataCallBudget(budget, fetchGrace time.Duration) Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithPluginOptions(plugins.Options{
			MetadataCallBudget: budget,
			MaxCallBudget:      budget,
			FetchGrace:         fetchGrace,
		}))
	}
}

// WithPluginSourcesFromPrivateAddresses lets a URL install (POST
// /settings/plugins/from-url) fetch from an address this server would otherwise
// refuse to fetch CODE from — loopback, RFC1918, link-local.
//
// The suite serves its fixture plugin from an httptest.Server, which binds
// 127.0.0.1, and there is no hermetic public address to serve it from instead.
// Nothing else about the install path changes: the same safe fetcher, the same
// redirect policy, the same byte caps. The refusal itself is asserted by a test
// that does NOT pass this option, which is the only way round the fact that a
// test cannot have both.
func WithPluginSourcesFromPrivateAddresses() Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithPluginSourcesFromPrivateAddresses())
	}
}

// WithPluginFetchesExemptAt has a guest's fetch treat each host:port address named
// as the operator's own, at the lookup and the dial.
//
// The suite serves a Lyric or Marker plugin's source from an httptest.Server on
// 127.0.0.1, and that source is the plugin's manifest DEFAULT — which the fetch
// policy refuses on a private address, because a default is the plugin author's
// choice and not the operator's. There is no hermetic public address to serve it
// from instead. Nothing else about the fetch changes, and the refusal itself is
// asserted by tests that do NOT pass this option.
func WithPluginFetchesExemptAt(addrs ...string) Option {
	return func(b *builder) {
		b.appOpts = append(b.appOpts, app.WithPluginFetchesExemptAt(addrs...))
	}
}

// WithKeyRotation points the key-rotation channel (ADR-0032, layer 2) at a stub
// endpoint with a known decryption key, and sets the re-poll interval (0 = fetch on
// startup / on demand only, no periodic timer — the deterministic choice for a
// test, which then drives polls via RefreshRotationKeys). It enables the channel
// regardless of the default disable state, so a black-box test can drive the full
// fetch→decrypt→cache→propagate loop — including a rotated key adopted on the next
// poll — with no deployed Worker. Pair with WithProviderBuilder to observe the
// rotated key reach the rebuilt provider with zero network.
func WithKeyRotation(url, encKeyB64 string, interval time.Duration) Option {
	return func(b *builder) {
		b.cfg.KeyRotationEnabled = true
		b.cfg.KeyRotationInterval = interval
		b.appOpts = append(b.appOpts, app.WithKeyRotation(url, encKeyB64))
	}
}

// WithArtworkFetcher injects a fake Enrichment ArtworkFetcher (no network).
func WithArtworkFetcher(f enrich.ArtworkFetcher) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithArtworkFetcher(f)) }
}

// WithProviderBuilder substitutes the function the provider Manager uses to
// compose a provider + enablement from the DB settings (default:
// enrich.Catalog.BuildProvider). Unlike WithMetadataProvider (a pinned fixed provider),
// this keeps the manager active, so a settings PUT rebuilds + hot-swaps via the
// fake builder — letting a black-box test drive the write→rebuild→enrich loop
// with ZERO network by mapping settings → fake sub-providers.
func WithProviderBuilder(build enrich.BuildFunc) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithProviderBuilder(build)) }
}

// WithSubtitleProviderBuilder substitutes how the subtitle-fetch Manager composes a
// SubtitleProvider from the DB settings (default: subfetch.BuildProvider). It keeps
// the manager active, so a subtitle-provider settings PUT rebuilds + hot-swaps via
// the fake builder — letting a black-box test drive the "search online → pick →
// track appears" flow with ZERO network (ADR-0021).
func WithSubtitleProviderBuilder(build subfetch.BuildFunc) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithSubtitleProviderBuilder(build)) }
}

// WithMarkerAnalyzer sets how Marker detection listens to a File (ADR-0065 §4).
// By default a harness server's detection hears nothing — its queue, triggers and
// transcode gate all run, but no decoder is spawned for the TV fixtures scanned
// all over the suite. A detection test passes a recording Analyzer, or
// markerdetect.FFmpeg{} for the real thing.
func WithMarkerAnalyzer(a markerdetect.Analyzer) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithMarkerAnalyzer(a)) }
}

// WithOnlineSourceClient sets the client the Online source relay fetches thumbnails
// and media with, so a test can point it at a fake https host whose certificate it
// trusts. The relay's https-only, private-address redirect policy still applies on
// top of it.
func WithOnlineSourceClient(c *http.Client) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithOnlineSourceClient(c)) }
}

// WithOnlineSourceRunner sets the Runner an Online item's ffmpeg encode runs under,
// so a test can see the arguments and write the output without a real ffmpeg
// reading a fake https host.
func WithOnlineSourceRunner(r transcode.Runner) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithOnlineSourceRunner(r)) }
}

// WithOnlineSourceMediaExemptAt skips the private-address check on the first URL of
// a variant for these host:port addresses, so the suite can serve media from a
// loopback httptest server. https and the manifest allowlist still apply.
func WithOnlineSourceMediaExemptAt(addrs ...string) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithOnlineSourceMediaExemptAt(addrs...)) }
}

// WithSeekPreviewExtractor sets how Seek preview generation decodes a frame
// (ADR-0070) and turns generation on. By default a harness server runs no Seek
// preview generation at all (no Generator, so no turn of the shared background
// lane, which Marker detection tests need free); this is the opt-in.
func WithSeekPreviewExtractor(x seekpreview.Extractor) Option {
	return func(b *builder) { b.appOpts = append(b.appOpts, app.WithSeekPreviewExtractor(x)) }
}

// WithRealSeekPreviews makes Seek preview generation decode with the real ffmpeg
// on PATH (applied after the default, so it wins).
func WithRealSeekPreviews() Option {
	return WithSeekPreviewExtractor(&seekpreview.FFmpeg{})
}

// silentAnalyzer is the harness default Analyzer: it hears nothing at all.
type silentAnalyzer struct{}

func (silentAnalyzer) Analyze(context.Context, string, int64, int64) (markerdetect.Print, error) {
	return markerdetect.Print{}, nil
}

// New boots a server against a temp data root and returns it ready to serve.
// The httptest server and database are torn down automatically via t.Cleanup.
func New(t *testing.T, opts ...Option) *Server {
	t.Helper()

	// The Bundled plugins (ADR-0059) are the metadata providers now: TMDB is a
	// WebAssembly module this server installs on first boot, not compiled-in code.
	// They are BUILD OUTPUT, so on a tree where `make plugins` has not run this
	// compiles what is missing — once per process, with the command `make plugins`
	// runs — and every server below then boots with the REAL modules. When they
	// have been built this does nothing.
	bundledtest.Ensure(t)

	b := &builder{cfg: config.Defaults()}
	b.cfg.DataDir = t.TempDir()
	b.cfg.ListenAddr = ""                   // unused: httptest owns the listener
	b.cfg.ScanInterval = 0                  // scheduled scan off by default; opt in with WithScanInterval
	b.cfg.SessionIdleTimeout = 0            // session reaper off by default; opt in with WithSessionIdleTimeout
	b.cfg.AutoEnrichAfterScan = false       // auto-after-scan enrich off by default; opt in with WithAutoEnrich
	b.cfg.EnrichInterval = 0                // scheduled enrich off by default; opt in with WithEnrichInterval
	b.cfg.LinkSyncInterval = 0              // linked-library refresh off by default; opt in with WithLinkSyncInterval
	b.cfg.HardwareAccel = config.HWAccelOff // HW-accel probing off by default in tests; opt in with WithHardwareAccel / WithBackendResolution
	// First-run Enrichment consent (ADR-0032) is GRANTED by default so a harness
	// represents an operator who has already opted in — existing enrichment tests
	// enrich as before. A consent-gate test overrides this with WithEnrichmentConsent.
	granted := true
	b.cfg.EnrichmentConsentGranted = &granted
	// Marker detection hears nothing unless a test opts in with WithMarkerAnalyzer
	// (applied after this, so it wins).
	b.appOpts = append(b.appOpts, app.WithMarkerAnalyzer(silentAnalyzer{}))
	b.appOpts = append(b.appOpts, app.WithoutSeekPreviews())
	for _, o := range opts {
		o(b)
	}

	application, err := app.New(b.cfg, b.appOpts...)
	if err != nil {
		t.Fatalf("testharness: booting app: %v", err)
	}

	ts := httptest.NewServer(application.Handler)

	s := &Server{t: t, app: application, http: ts, DataDir: b.cfg.DataDir}
	t.Cleanup(s.Close)
	return s
}

// Close shuts this server down early — before the automatic t.Cleanup — leaving
// its DATA DIRECTORY intact. It exists for reboot tests: pass the same
// WithDataDir to a second New and you have modelled a restart of the same
// install, which is the only way to assert the settings handoffs this server is
// full of ("the env seeds first boot and is ignored on the next one" is otherwise
// a claim about code nobody has run twice).
//
// Idempotent, so the registered cleanup can run again harmlessly.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.http.Close()
		_ = s.app.Close()
	})
}

// URL returns the absolute URL for an API path. Pass a path under the version
// prefix, e.g. "/api/v1/server".
func (s *Server) URL(path string) string {
	return s.http.URL + path
}

// Handler returns the fully wired root http.Handler the server serves. Tests
// that need to re-serve the same composition over a different transport — e.g.
// the media-cookie Secure-flag test re-serving over an httptest TLS server to
// exercise the HTTPS path (ADR-0005) — use this instead of reaching into the
// app's internals.
func (s *Server) Handler() http.Handler {
	return s.app.Handler
}

// Tailnet is the remote-access state machine (ADR-0043), exposed for the one
// thing no HTTP route can do: stand in for the LISTENER SUPERVISOR.
//
// The supervisor lives in cmd/obelo — it is the only thing that binds tailnet
// :443, so it is the only thing that can observe whether it came up, and it hands
// that observation back through Manager.ReportHTTPS. A black-box test of the
// settings endpoint cannot bind anything, so it plays the supervisor's part and
// then asks the API what the operator would see. The alternative would be for the
// handler to infer boundness from the settings row, which is precisely the bug
// tailscale/06 exists to remove.
func (s *Server) Tailnet() *tailnet.Manager {
	return s.app.Tailnet()
}

// GET issues a GET and returns the decoded status, raw body, and the body
// decoded into out (if non-nil). It fails the test on transport errors.
func (s *Server) GET(path string, out any) (status int, body []byte) {
	s.t.Helper()
	resp, err := http.Get(s.URL(path))
	if err != nil {
		s.t.Fatalf("testharness: GET %s: %v", path, err)
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("testharness: reading body of GET %s: %v", path, err)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("testharness: decoding body of GET %s: %v\nbody: %s", path, err, body)
		}
	}
	return resp.StatusCode, body
}

// Do issues an arbitrary request against the server and returns the response.
// The caller owns closing resp.Body. Useful for non-GET methods later slices add.
func (s *Server) Do(method, path string, body io.Reader) *http.Response {
	s.t.Helper()
	return s.do(method, path, body, "")
}

// do is the shared request path. token, when non-empty, is sent as a bearer
// credential. Keeping it private lets the public helpers stay intention-named.
func (s *Server) do(method, path string, body io.Reader, token string) *http.Response {
	s.t.Helper()
	req, err := http.NewRequest(method, s.URL(path), body)
	if err != nil {
		s.t.Fatalf("testharness: building %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("testharness: %s %s: %v", method, path, err)
	}
	return resp
}

// Multipart issues a multipart/form-data POST carrying a single file part (the
// artwork upload path, ADR-0026), with an optional bearer token. fieldName is the
// form field (the upload handler reads "image"); filename + contentType label the
// part; content is the raw bytes. It returns the status and raw response body,
// decoding into out when non-nil. Unlike JSON it sets the multipart Content-Type
// with the generated boundary rather than application/json.
func (s *Server) Multipart(method, path, token, fieldName, filename, contentType string, content []byte, out any) (status int, body []byte) {
	s.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	hdr := make(textproto.MIMEHeader)
	hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, fieldName, filename))
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(hdr)
	if err != nil {
		s.t.Fatalf("testharness: building multipart part: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		s.t.Fatalf("testharness: writing multipart part: %v", err)
	}
	if err := mw.Close(); err != nil {
		s.t.Fatalf("testharness: closing multipart writer: %v", err)
	}

	req, err := http.NewRequest(method, s.URL(path), &buf)
	if err != nil {
		s.t.Fatalf("testharness: building %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("testharness: %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("testharness: reading body of %s %s: %v", method, path, err)
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("testharness: decoding body of %s %s: %v\nbody: %s", method, path, err, body)
		}
	}
	return resp.StatusCode, body
}

// MultipartFile is one named file part of a multi-part upload.
type MultipartFile struct {
	// Field is the form field name the handler reads (e.g. "manifest").
	Field string
	// Name is the filename the part is labelled with.
	Name string
	// ContentType labels the part; "" leaves it to the reader to sniff.
	ContentType string
	// Content is the raw bytes.
	Content []byte
}

// MultipartFiles issues a multipart/form-data request carrying SEVERAL named file
// parts, in the order given. Multipart above sends exactly one, which is all the
// artwork upload ever needed; installing a Plugin sends two — a manifest and a
// module — and their ORDER is part of what is being tested, because a server that
// only worked when the module came first would be one nobody could write a client
// for.
func (s *Server) MultipartFiles(method, path, token string, parts []MultipartFile, out any) (status int, body []byte) {
	s.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, p.Field, p.Name))
		if p.ContentType != "" {
			hdr.Set("Content-Type", p.ContentType)
		}
		part, err := mw.CreatePart(hdr)
		if err != nil {
			s.t.Fatalf("testharness: building multipart part %q: %v", p.Field, err)
		}
		if _, err := part.Write(p.Content); err != nil {
			s.t.Fatalf("testharness: writing multipart part %q: %v", p.Field, err)
		}
	}
	if err := mw.Close(); err != nil {
		s.t.Fatalf("testharness: closing multipart writer: %v", err)
	}

	req, err := http.NewRequest(method, s.URL(path), &buf)
	if err != nil {
		s.t.Fatalf("testharness: building %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("testharness: %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("testharness: reading body of %s %s: %v", method, path, err)
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("testharness: decoding body of %s %s: %v\nbody: %s", method, path, err, body)
		}
	}
	return resp.StatusCode, body
}

// ClaimToken returns the one-time first-Admin claim token the booting server
// generated (ADR-0013), or "" if setup is already closed. Tests use it to drive
// POST /setup without scraping logs.
func (s *Server) ClaimToken() string {
	return s.app.Auth.ClaimToken()
}

// JSON issues a request with an optional JSON body (marshaled from in) and an
// optional bearer token, decoding the response body into out (if non-nil). It
// returns the status code and raw body. This is the workhorse for the auth
// endpoints (setup/login/logout/devices) which are POST/DELETE with JSON.
func (s *Server) JSON(method, path, token string, in, out any) (status int, body []byte) {
	s.t.Helper()
	var rdr io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			s.t.Fatalf("testharness: marshaling body for %s %s: %v", method, path, err)
		}
		rdr = bytes.NewReader(buf)
	}
	resp := s.do(method, path, rdr, token)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("testharness: reading body of %s %s: %v", method, path, err)
	}
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("testharness: decoding body of %s %s: %v\nbody: %s", method, path, err, body)
		}
	}
	return resp.StatusCode, body
}

// JSONFrom is JSON with a chosen CLIENT ADDRESS and arbitrary extra request
// headers, and it hands back the response headers too. It exists for the login
// rate limiter (auth/login_limit.go), which keys one of its two counters on the
// source address and answers a refusal with Retry-After — none of which the plain
// JSON helper can drive or observe.
//
// remoteAddr is a "host:port" string and lands verbatim in r.RemoteAddr, which by
// default is the only thing the server will look at — X-Forwarded-For is read
// only from a peer inside OBELO_TRUSTED_PROXIES, which the harness leaves empty
// unless a test passes WithTrustedProxies (see clientIP in the api package). That
// is also why this cannot go over the httptest listener the other helpers use:
// every request there arrives from 127.0.0.1 on a fresh ephemeral port, so a test
// could never present a second address — nor an UNtrusted one — and neither "the
// per-IP counter is per-IP" nor "the allowlist is what makes the header
// believable" would be testable. extraHeaders (nil is fine) is what lets a test
// then SPOOF a forwarding header and prove the server ignores it.
//
// The tradeoff is that this serves the request IN PROCESS, against the same fully
// wired handler the listener serves, rather than over a real socket. Everything
// above the transport is identical; anything that depends on a real connection
// (TLS state, streaming, connection reuse) belongs in JSON or Do instead.
func (s *Server) JSONFrom(method, path, token, remoteAddr string, extraHeaders http.Header, in, out any) (status int, header http.Header, body []byte) {
	s.t.Helper()
	var rdr io.Reader
	if in != nil {
		buf, err := json.Marshal(in)
		if err != nil {
			s.t.Fatalf("testharness: marshaling body for %s %s: %v", method, path, err)
		}
		rdr = bytes.NewReader(buf)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.RemoteAddr = remoteAddr
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, vs := range extraHeaders {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}

	rec := httptest.NewRecorder()
	s.app.Handler.ServeHTTP(rec, req)

	body = rec.Body.Bytes()
	if out != nil && len(body) > 0 {
		if err := json.Unmarshal(body, out); err != nil {
			s.t.Fatalf("testharness: decoding body of %s %s: %v\nbody: %s", method, path, err, body)
		}
	}
	return rec.Code, rec.Result().Header, body
}

// AuthGET issues an authenticated GET (bearer token) and decodes into out.
func (s *Server) AuthGET(path, token string, out any) (status int, body []byte) {
	s.t.Helper()
	return s.JSON(http.MethodGet, path, token, nil, out)
}

// CreateUser creates a User through the real Admin API (POST /users) with the
// given Admin bearer token, returning the new User's id. role may be "" to
// default to a Member. This is the first-class way tests build Users now that
// the management API exists; the direct-insert CreateMember below remains for
// the rare pre-API baseline (e.g. seeding a Member before any Admin exists).
func (s *Server) CreateUser(adminToken, username, password, role string) string {
	s.t.Helper()
	body := map[string]any{"username": username, "password": password}
	if role != "" {
		body["role"] = role
	}
	var out struct {
		ID string `json:"id"`
	}
	status, raw := s.JSON(http.MethodPost, "/api/v1/users", adminToken, body, &out)
	if status != http.StatusCreated {
		s.t.Fatalf("testharness: creating user %q: status %d; body: %s", username, status, raw)
	}
	return out.ID
}

// LoginAs logs in with the given credentials using default Device descriptors
// and returns a usable bearer token, asserting a clean 200. It is the companion
// to CreateUser for building a restricted caller in a test.
func (s *Server) LoginAs(username, password string) string {
	s.t.Helper()
	var out struct {
		Token string `json:"token"`
	}
	status, raw := s.JSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": username,
		"password": password,
		"device": map[string]any{
			"name":     username + "-device",
			"platform": "test",
			"clientId": username + "-client",
		},
	}, &out)
	if status != http.StatusOK {
		s.t.Fatalf("testharness: logging in %q: status %d; body: %s", username, status, raw)
	}
	return out.Token
}

// SetTitleContentRating sets a Title's Content rating directly — the value
// Enrichment would otherwise supply — so a Rating-ceiling test can establish
// fixture ratings without driving a fake metadata provider. A direct seam (like
// CreateMember) for fixture state the public API doesn't author.
func (s *Server) SetTitleContentRating(titleID, rating string) {
	s.t.Helper()
	if _, err := s.app.DB.Exec(
		`UPDATE titles SET content_rating = ? WHERE id = ?`, rating, titleID,
	); err != nil {
		s.t.Fatalf("testharness: setting content rating on title %q: %v", titleID, err)
	}
}

// SetTitleHidden flips a Title's derived hidden flag directly — the soft-delete
// state the scanner sets when every File of a Title goes Missing (ADR-0008). A
// direct seam (like SetTitleContentRating) so a Collection/Playlist test can drive
// the "Missing member is omitted from the resolved view but its membership
// persists" behavior deterministically, without mutating a library on disk and
// rescanning. Pass hidden=false to restore the Title (Files returned) and assert
// it reappears in the grouping with no re-add.
func (s *Server) SetTitleHidden(titleID string, hidden bool) {
	s.t.Helper()
	v := 0
	if hidden {
		v = 1
	}
	if _, err := s.app.DB.Exec(
		`UPDATE titles SET hidden = ? WHERE id = ?`, v, titleID,
	); err != nil {
		s.t.Fatalf("testharness: setting hidden on title %q: %v", titleID, err)
	}
}

// Exec runs one statement against this Server's database — the general form of
// the narrow SetTitleHidden / SetTitleContentRating seams above.
//
// It exists for the Library Export's replay test (.scratch/linked-servers issue
// 05, ADR-0056 §4), whose whole claim is "an empty Server fed nothing but the
// export answers the browse API the same way". Proving that needs a Server whose
// catalog was written by the FEED rather than by a scan of the same folder — the
// mirror's job, which arrives in issue 07 — so the test writes those rows itself
// and this is the one seam that lets it. A per-table helper would be the mirror,
// re-implemented in the harness a release early and wrong.
//
// Use it only for fixture state the public API genuinely cannot author. Anything
// a real client can do belongs in a real request.
func (s *Server) Exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.app.DB.Exec(query, args...); err != nil {
		s.t.Fatalf("testharness: exec %q: %v", query, err)
	}
}

// SetShowContentRating sets a Show's ENRICHED Content rating (stored in
// entity_enrichment, not on the shows row) — the parent-entity equivalent of
// SetTitleContentRating, for cross-system ceiling tests.
func (s *Server) SetShowContentRating(showID, rating string) {
	s.t.Helper()
	if _, err := s.app.DB.Exec(
		`INSERT INTO entity_enrichment (entity_type, entity_id, content_rating, enrichment_status)
		 VALUES ('show', ?, ?, 'matched')
		 ON CONFLICT (entity_type, entity_id) DO UPDATE SET content_rating = excluded.content_rating`,
		showID, rating,
	); err != nil {
		s.t.Fatalf("testharness: setting content rating on show %q: %v", showID, err)
	}
}

// CountPlaylistRowsForOwner returns the raw number of playlists and playlist_items
// rows owned (directly, or via their parent Playlist) by ownerUserID. It is a
// direct-DB seam (like SetTitleHidden) so a cascade test can assert that deleting a
// User removed their Playlists AND their items — the observable owner-private API
// cannot prove the rows are gone (a non-owner just 404s either way).
func (s *Server) CountPlaylistRowsForOwner(ownerUserID string) (playlists, items int) {
	s.t.Helper()
	if err := s.app.DB.QueryRow(
		`SELECT COUNT(*) FROM playlists WHERE owner_user_id = ?`, ownerUserID,
	).Scan(&playlists); err != nil {
		s.t.Fatalf("testharness: counting playlists for %q: %v", ownerUserID, err)
	}
	if err := s.app.DB.QueryRow(
		`SELECT COUNT(*) FROM playlist_items pi
		   JOIN playlists p ON p.id = pi.playlist_id
		  WHERE p.owner_user_id = ?`, ownerUserID,
	).Scan(&items); err != nil {
		s.t.Fatalf("testharness: counting playlist items for %q: %v", ownerUserID, err)
	}
	return playlists, items
}

// CountStreamTokensForSession returns the raw number of stream_tokens rows minted
// for a Playback session (.scratch/session-stream-tokens). It is a direct-DB seam
// (like CountPlaylistRowsForOwner) because revocation is otherwise unobservable
// from outside: the media routes answer an identical 404 for a revoked token, a
// wrong token, and a session that never existed — which is the point of the
// posture, and exactly why a cascade test cannot be written against it.
func (s *Server) CountStreamTokensForSession(sessionID string) int {
	s.t.Helper()
	var n int
	if err := s.app.DB.QueryRow(
		`SELECT COUNT(*) FROM stream_tokens WHERE session_id = ?`, sessionID,
	).Scan(&n); err != nil {
		s.t.Fatalf("testharness: counting stream tokens for session %q: %v", sessionID, err)
	}
	return n
}

// ExpireStreamTokensForSession ages every stream token of a session out, by
// backdating expires_at an hour into the past. It is a direct-DB seam because
// there is no other way to reach the state: the TTL is four hours, nothing in
// the API shortens it, and a test that slept would sleep for four hours.
//
// Expiry is enforced in the lookup's WHERE clause (store.LiveStreamToken), so a
// backdated row is exactly what a genuinely aged-out one looks like — the only
// difference is which clock got there first.
func (s *Server) ExpireStreamTokensForSession(sessionID string) {
	s.t.Helper()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	res, err := s.app.DB.Exec(
		`UPDATE stream_tokens SET expires_at = ? WHERE session_id = ?`, past, sessionID,
	)
	if err != nil {
		s.t.Fatalf("testharness: expiring stream tokens for session %q: %v", sessionID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.t.Fatalf("testharness: no stream tokens to expire for session %q", sessionID)
	}
}

// ExpireLinkInvites ages every one of a User's link invites out, by backdating
// expires_at an hour into the past (ADR-0055 §1).
//
// A direct-DB seam like ExpireStreamTokensForSession, and for the same reason:
// the TTL is 24 hours, nothing in the API shortens it, and a test that waited
// would wait a day. Expiry is enforced in the redeem's WHERE clause
// (store.RedeemLinkInvite), so a backdated row is exactly what a genuinely
// aged-out one looks like — the only difference is which clock got there first.
func (s *Server) ExpireLinkInvites(userID string) {
	s.t.Helper()
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	res, err := s.app.DB.Exec(
		`UPDATE link_invites SET expires_at = ? WHERE user_id = ?`, past, userID,
	)
	if err != nil {
		s.t.Fatalf("testharness: expiring link invites for user %q: %v", userID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.t.Fatalf("testharness: no link invites to expire for user %q", userID)
	}
}

// CreateMember inserts a non-Admin (role "member") User directly into the
// database with the given credentials. Prefer CreateUser (which drives the real
// admin API); this direct-insert seam remains for the pre-API baseline — seeding
// a Member before any Admin exists, where there is no Admin token to call the
// API with.
func (s *Server) CreateMember(username, password string) {
	s.t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.t.Fatalf("testharness: hashing member password: %v", err)
	}
	if _, err := s.app.DB.Exec(
		`INSERT INTO users (id, username, role, password_hash) VALUES (?, ?, 'member', ?)`,
		uuid.NewString(), username, hash,
	); err != nil {
		s.t.Fatalf("testharness: inserting member %q: %v", username, err)
	}
}

// IssueTokenForUser mints a Device and a bearer token for an existing User by
// direct DB insert, returning the raw token.
//
// It exists for the `remote` role (ADR-0054), which is the one User that cannot
// reach LoginAs: it has no password and POST /auth/login refuses the role
// outright. Its real credential comes from redeeming an Invite server-to-server
// (ADR-0055), which is a later slice — so this seam stands in for that redemption
// and produces exactly what it will: an ordinary Device-bound token, indexed by
// its SHA-256 like every other, with the peer's server id as the Device clientId.
//
// The hashing is duplicated here rather than reached for through auth (where it
// is unexported and must stay so). It is a plain SHA-256 of the raw token — see
// auth/token.go for why that is right for a 256-bit random secret — and a
// divergence would surface immediately as a 401 in any test that uses this.
func (s *Server) IssueTokenForUser(userID, clientID string) string {
	s.t.Helper()
	raw := uuid.NewString() + uuid.NewString()
	sum := sha256.Sum256([]byte(raw))
	deviceID := uuid.NewString()
	if _, err := s.app.DB.Exec(
		`INSERT INTO devices (id, user_id, client_id, name, platform) VALUES (?, ?, ?, ?, ?)`,
		deviceID, userID, clientID, clientID, "server",
	); err != nil {
		s.t.Fatalf("testharness: inserting device for user %q: %v", userID, err)
	}
	if _, err := s.app.DB.Exec(
		`INSERT INTO auth_tokens (token_hash, device_id, user_id) VALUES (?, ?, ?)`,
		hex.EncodeToString(sum[:]), deviceID, userID,
	); err != nil {
		s.t.Fatalf("testharness: inserting token for user %q: %v", userID, err)
	}
	return raw
}

// CountWatchRowsForUser returns the raw number of per-Title watch-state rows a
// User owns: watch_state, then the Remembered audio and Remembered video memories
// (Title- and Show-scoped together).
//
// A direct-DB seam like CountPlaylistRowsForOwner, and for the same reason: "this
// User wrote NOTHING" is unobservable from outside. A Title detail read back as
// the same User reports a zero resume for "no row" and for "a row saying zero"
// alike, so the API cannot tell an absent write from a harmless one — which is
// precisely the claim ADR-0054 makes about the `remote` role.
func (s *Server) CountWatchRowsForUser(userID string) (watchState, audioMemory, videoMemory int) {
	s.t.Helper()
	count := func(query string) int {
		var n int
		if err := s.app.DB.QueryRow(query, userID).Scan(&n); err != nil {
			s.t.Fatalf("testharness: counting watch rows for %q: %v", userID, err)
		}
		return n
	}
	watchState = count(`SELECT COUNT(*) FROM watch_state WHERE user_id = ?`)
	audioMemory = count(
		`SELECT (SELECT COUNT(*) FROM title_audio_memory WHERE user_id = ?1)
		      + (SELECT COUNT(*) FROM show_audio_memory  WHERE user_id = ?1)`)
	videoMemory = count(
		`SELECT (SELECT COUNT(*) FROM title_video_memory WHERE user_id = ?1)
		      + (SELECT COUNT(*) FROM show_video_memory  WHERE user_id = ?1)`)
	return watchState, audioMemory, videoMemory
}

// UserOwnedRowCounts returns, for every table that has a user_id column, how many
// rows it holds. It is a direct-DB seam for the claim that an action wrote nothing
// per-User (watch state, memory, history, anything added later): a test snapshots
// it before and after and compares, so a new per-User table is covered the day it
// exists rather than the day someone remembers to list it.
func (s *Server) UserOwnedRowCounts() map[string]int {
	s.t.Helper()
	rows, err := s.app.DB.Query(
		`SELECT m.name FROM sqlite_master m
		  WHERE m.type = 'table'
		    AND EXISTS (SELECT 1 FROM pragma_table_info(m.name) WHERE name = 'user_id')`)
	if err != nil {
		s.t.Fatalf("testharness: listing per-User tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			s.t.Fatalf("testharness: reading a table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatalf("testharness: listing per-User tables: %v", err)
	}
	rows.Close()
	out := make(map[string]int, len(tables))
	for _, name := range tables {
		var n int
		if err := s.app.DB.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&n); err != nil {
			s.t.Fatalf("testharness: counting %s: %v", name, err)
		}
		out[name] = n
	}
	return out
}

// RefreshRotationKeys forces one synchronous key-rotation poll (ADR-0032): fetch
// the stub endpoint, decrypt, cache, propagate the default key into the running
// provider, and rebuild it. It is the deterministic driver for the rotation
// black-box test — a poll on demand instead of waiting on the interval timer — and
// fails the test on error. Pair with WithKeyRotation.
func (s *Server) RefreshRotationKeys() {
	s.t.Helper()
	if err := s.app.RefreshRotationKeysNow(context.Background()); err != nil {
		s.t.Fatalf("testharness: refreshing rotation keys: %v", err)
	}
}

// AwaitEnrichPass blocks until no background Enrichment pass is in flight for the
// Library, and fails the test if that takes longer than a generous deadline.
//
// It is the deterministic counterpart of "the request used to return when the
// pass was done". A pass is STARTED now (ADR-0051's amendment: POST returns 202
// at once), so a test that asserts on what a pass DID has to wait for it — and
// the honest way to wait is on the pass's own settled signal, which is the same
// `done` affordance scanner.StartScan takes. The alternative, polling the status
// route on a timer, is a sleep wearing a hat: it passes on a fast box and flakes
// on a slow one.
//
// Calling it on an idle Library returns immediately, so it is also the way to say
// "let any background pass finish before I start mine".
func (s *Server) AwaitEnrichPass(libraryID string) {
	s.t.Helper()
	select {
	case <-s.app.EnrichPassSettled(libraryID):
	case <-time.After(60 * time.Second):
		s.t.Fatalf("testharness: enrichment pass of %q did not finish within 60s", libraryID)
	}
}

// EnrichPassRunning reports whether a background Enrichment pass is in flight for
// the Library, without waiting. It exists for the one assertion the HTTP surface
// cannot make about itself: that a handler RETURNED while its pass was still
// going, which is the entire point of ADR-0051's amendment.
func (s *Server) EnrichPassRunning(libraryID string) bool {
	s.t.Helper()
	return s.app.EnrichPassStatus(libraryID).Running
}

// HoldLibraryScanLock claims a Library's per-Library scan lock (ADR-0031) and
// returns the release. It is the deterministic stand-in for "a scan is running":
// the lock is what a scan actually holds, and what a Placement Apply refuses on
// (ADR-0044), so holding it directly proves the refusal without racing a real
// scan that may finish before the request lands.
//
// A direct seam (like SetTitleHidden) for a state no HTTP route can hold open.
func (s *Server) HoldLibraryScanLock(libraryID string) func() {
	s.t.Helper()
	if !s.app.Scanner.LockLibrary(libraryID) {
		s.t.Fatalf("testharness: library %q is already locked", libraryID)
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		s.app.Scanner.UnlockLibrary(libraryID)
	}
}

// TestdataPath joins parts onto the calling package's testdata directory.
func TestdataPath(parts ...string) string {
	return filepath.Join(append([]string{"testdata"}, parts...)...)
}

// MutableLibraryDir copies the tree rooted at src into a fresh t.TempDir() and
// returns the absolute copy path. Issue-06 tests MUTATE the library between
// scans (add/remove/rename files); they must never touch the checked-in fixture
// trees, so they point the Library at this throwaway copy. Empty files are
// padded to clear the scanner's sample-size floor so a copied real fixture stays
// recognized media.
func MutableLibraryDir(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	if err := copyTree(src, dst); err != nil {
		t.Fatalf("testharness: copying library tree %q: %v", src, err)
	}
	abs, err := filepath.Abs(dst)
	if err != nil {
		t.Fatalf("testharness: resolving mutable dir: %v", err)
	}
	return abs
}

// copyTree recursively copies src into dst (dst already exists).
func copyTree(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
			if err := copyTree(s, d); err != nil {
				return err
			}
			continue
		}
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		if err := os.WriteFile(d, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ExternalIdentities returns the External identities a User holds (ADR-0063),
// with the groups last recorded on each. It is a direct-DB seam because nothing
// in the API shows them yet, and a sign-in test has to be able to say WHICH
// subject and groups a sign-in was recorded under, not merely that it worked.
func (s *Server) ExternalIdentities(userID string) []store.ExternalIdentity {
	s.t.Helper()
	ids, err := s.app.DB.ExternalIdentitiesByUser(userID)
	if err != nil {
		s.t.Fatalf("testharness: listing external identities for %q: %v", userID, err)
	}
	return ids
}

// CountWatchStateForUser returns the raw number of watch_state rows a User
// owns. It is a direct-DB seam (like CountPlaylistRowsForOwner) because once a
// User is deleted nobody can ask the API about their watch state, and a test
// that says it went with them has to be able to look.
func (s *Server) CountWatchStateForUser(userID string) int {
	s.t.Helper()
	var n int
	if err := s.app.DB.QueryRow(
		`SELECT COUNT(*) FROM watch_state WHERE user_id = ?`, userID,
	).Scan(&n); err != nil {
		s.t.Fatalf("testharness: counting watch state for %q: %v", userID, err)
	}
	return n
}

// MarkSignInProviderUninstalled records pluginID as an uninstalled Sign-in
// provider without touching the running registry. It is a direct-DB seam: it is
// the state a request is in when the uninstall commits after the provider
// answered it, which the API alone cannot hold still long enough to reach.
func (s *Server) MarkSignInProviderUninstalled(pluginID string) {
	s.t.Helper()
	if _, err := s.app.DB.Exec(
		`INSERT OR IGNORE INTO uninstalled_sign_in_providers (plugin_id) VALUES (?)`, pluginID,
	); err != nil {
		s.t.Fatalf("testharness: marking %q uninstalled: %v", pluginID, err)
	}
}

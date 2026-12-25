package config_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/config"
)

// TestScanIntervalFromEnv: the scheduled-scan cadence is env-overridable and a
// sensible default; "0" disables it; garbage falls back to the default.
func TestScanIntervalFromEnv(t *testing.T) {
	if d := config.Defaults().ScanInterval; d != config.DefaultScanInterval {
		t.Errorf("default scan interval = %v, want %v", d, config.DefaultScanInterval)
	}

	t.Setenv("OBELO_SCAN_INTERVAL", "30m")
	if d := config.FromEnv().ScanInterval; d != 30*time.Minute {
		t.Errorf("env scan interval = %v, want 30m", d)
	}

	t.Setenv("OBELO_SCAN_INTERVAL", "0")
	if d := config.FromEnv().ScanInterval; d != 0 {
		t.Errorf("scan interval = %v, want 0 (disabled)", d)
	}

	t.Setenv("OBELO_SCAN_INTERVAL", "not-a-duration")
	if d := config.FromEnv().ScanInterval; d != config.DefaultScanInterval {
		t.Errorf("garbage scan interval = %v, want default %v", d, config.DefaultScanInterval)
	}
}

// TestLinkSyncIntervalFromEnv: the linked-library refresh cadence has the scan's
// shape — a sensible default, env-overridable, "0" turns it off, garbage keeps
// the default rather than failing a boot over a knob for an optional feature.
func TestLinkSyncIntervalFromEnv(t *testing.T) {
	if d := config.Defaults().LinkSyncInterval; d != config.DefaultLinkSyncInterval {
		t.Errorf("default link sync interval = %v, want %v", d, config.DefaultLinkSyncInterval)
	}

	t.Setenv("OBELO_LINK_SYNC_INTERVAL", "15m")
	if d := config.FromEnv().LinkSyncInterval; d != 15*time.Minute {
		t.Errorf("env link sync interval = %v, want 15m", d)
	}

	t.Setenv("OBELO_LINK_SYNC_INTERVAL", "0")
	if d := config.FromEnv().LinkSyncInterval; d != 0 {
		t.Errorf("link sync interval = %v, want 0 (background refresh off)", d)
	}

	t.Setenv("OBELO_LINK_SYNC_INTERVAL", "not-a-duration")
	if d := config.FromEnv().LinkSyncInterval; d != config.DefaultLinkSyncInterval {
		t.Errorf("garbage link sync interval = %v, want default %v", d, config.DefaultLinkSyncInterval)
	}
}

// TestTranscodeCapFromEnv: the concurrent-transcode cap (ADR-0009) has a sensible
// default and is env-overridable; "0" disables it (unlimited); garbage falls back
// to the default.
func TestTranscodeCapFromEnv(t *testing.T) {
	if n := config.Defaults().MaxConcurrentTranscodes; n != config.DefaultMaxConcurrentTranscodes {
		t.Errorf("default cap = %d, want %d", n, config.DefaultMaxConcurrentTranscodes)
	}

	t.Setenv("OBELO_MAX_CONCURRENT_TRANSCODES", "1")
	if n := config.FromEnv().MaxConcurrentTranscodes; n != 1 {
		t.Errorf("env cap = %d, want 1", n)
	}

	t.Setenv("OBELO_MAX_CONCURRENT_TRANSCODES", "0")
	if n := config.FromEnv().MaxConcurrentTranscodes; n != 0 {
		t.Errorf("cap = %d, want 0 (unlimited)", n)
	}

	t.Setenv("OBELO_MAX_CONCURRENT_TRANSCODES", "not-an-int")
	if n := config.FromEnv().MaxConcurrentTranscodes; n != config.DefaultMaxConcurrentTranscodes {
		t.Errorf("garbage cap = %d, want default %d", n, config.DefaultMaxConcurrentTranscodes)
	}
}

// TestHardwareAccelFromEnv: the widened HW-accel knob (ADR-0009) defaults to
// auto, parses each explicit backend name (including off), and keeps the
// default on unrecognized values.
func TestHardwareAccelFromEnv(t *testing.T) {
	if d := config.Defaults().HardwareAccel; d != config.HWAccelAuto {
		t.Errorf("HardwareAccel default = %q, want %q", d, config.HWAccelAuto)
	}
	if got := config.FromEnv().HardwareAccel; got != config.HWAccelAuto {
		t.Errorf("unset HardwareAccel = %q, want %q", got, config.HWAccelAuto)
	}

	// Explicit backend names parse to themselves.
	for _, tc := range []struct {
		env  string
		want config.HWAccel
	}{
		{"", config.HWAccelAuto},
		{"   ", config.HWAccelAuto},
		{"off", config.HWAccelOff},
		{"auto", config.HWAccelAuto},
		{"nvenc", config.HWAccelNVENC},
		{"vaapi", config.HWAccelVAAPI},
		{"qsv", config.HWAccelQSV},
		{"videotoolbox", config.HWAccelVideoToolbox},
		{"VideoToolbox", config.HWAccelVideoToolbox}, // case-insensitive
		// Unrecognized values (including bare booleans) are not a supported
		// spelling and keep the default: auto.
		{"false", config.HWAccelAuto},
		{"0", config.HWAccelAuto},
		{"no", config.HWAccelAuto},
		{"true", config.HWAccelAuto},
		{"1", config.HWAccelAuto},
		{"on", config.HWAccelAuto},
		{"yes", config.HWAccelAuto},
		// Surrounding whitespace is trimmed before matching.
		{"  videotoolbox  ", config.HWAccelVideoToolbox},
		{" off ", config.HWAccelOff},
		{" auto ", config.HWAccelAuto},
	} {
		t.Setenv("OBELO_HARDWARE_ACCEL", tc.env)
		if got := config.FromEnv().HardwareAccel; got != tc.want {
			t.Errorf("env HARDWARE_ACCEL=%q → %q, want %q", tc.env, got, tc.want)
		}
	}

	// Garbage keeps the default (auto).
	t.Setenv("OBELO_HARDWARE_ACCEL", "not-a-backend")
	if got := config.FromEnv().HardwareAccel; got != config.HWAccelAuto {
		t.Errorf("garbage HardwareAccel = %q, want %q (keeps default)", got, config.HWAccelAuto)
	}
}

func TestEnsureDataDirCreatesMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	c := config.Defaults()
	c.DataDir = dir

	if err := c.EnsureDataDir(); err != nil {
		t.Fatalf("EnsureDataDir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("data dir not created: stat err=%v", err)
	}
}

func TestEnsureDataDirRejectsNonDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	c.DataDir = file

	if err := c.EnsureDataDir(); err == nil {
		t.Fatalf("expected clear error when data dir path is a file, got nil")
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*config.Config)
		wantErr bool
	}{
		{"defaults ok", func(*config.Config) {}, false},
		{"empty listen addr", func(c *config.Config) { c.ListenAddr = "" }, true},
		{"empty data dir", func(c *config.Config) { c.DataDir = "" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := config.Defaults()
			tc.mutate(&c)
			err := c.Validate()
			if tc.wantErr != (err != nil) {
				t.Fatalf("Validate err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}

// TestEnrichmentConfig: enrichment is OFF until a provider key is set, the
// language/base-URL knobs are env-overridable, and the artwork cache lives under
// the data dir (ADR-0007, external-metadata-enrichment).
func TestEnrichmentConfig(t *testing.T) {
	if config.Defaults().EnrichmentEnabled() {
		t.Error("enrichment enabled by default; want disabled until a key is set")
	}
	if got := config.Defaults().MetadataLanguage; got != config.DefaultMetadataLanguage {
		t.Errorf("default metadata language = %q, want %q", got, config.DefaultMetadataLanguage)
	}

	t.Setenv("OBELO_TMDB_API_KEY", "secret")
	t.Setenv("OBELO_METADATA_LANGUAGE", "fr-FR")
	t.Setenv("OBELO_TMDB_BASE_URL", "http://stub/3")
	c := config.FromEnv()
	if !c.EnrichmentEnabled() {
		t.Error("enrichment not enabled after setting a key")
	}
	if c.MetadataLanguage != "fr-FR" {
		t.Errorf("metadata language = %q, want fr-FR", c.MetadataLanguage)
	}
	if got := c.ProviderURL(config.ProviderTMDB); got != "http://stub/3" {
		t.Errorf("tmdb base url = %q, want the override", got)
	}

	c.DataDir = "/data"
	if want := filepath.Join("/data", "artwork"); c.ArtworkCacheDir() != want {
		t.Errorf("artwork cache dir = %q, want %q", c.ArtworkCacheDir(), want)
	}
}

// TestMusicEnrichmentWithoutKey: Music enrichment can be turned on without a TMDB
// key via OBELO_MUSICBRAINZ_ENABLED (MusicBrainz + Cover Art Archive need
// none), while video stays off until a key is set. A fresh install enables neither.
func TestMusicEnrichmentWithoutKey(t *testing.T) {
	def := config.Defaults()
	if def.VideoEnrichmentEnabled() || def.MusicEnrichmentEnabled() || def.EnrichmentEnabled() {
		t.Errorf("defaults enable enrichment; want all off: video=%v music=%v any=%v",
			def.VideoEnrichmentEnabled(), def.MusicEnrichmentEnabled(), def.EnrichmentEnabled())
	}

	// Music opt-in, no TMDB key: music on, video off, master switch on.
	t.Setenv("OBELO_MUSICBRAINZ_ENABLED", "true")
	c := config.FromEnv()
	if !c.MusicEnrichmentEnabled() {
		t.Error("music enrichment off with MUSICBRAINZ_ENABLED=true and no key")
	}
	if c.VideoEnrichmentEnabled() {
		t.Error("video enrichment on without a TMDB key")
	}
	if !c.EnrichmentEnabled() {
		t.Error("master switch off while music is enabled")
	}

	// A TMDB key alone still turns on every kind (backward compatible).
	t.Setenv("OBELO_MUSICBRAINZ_ENABLED", "")
	t.Setenv("OBELO_TMDB_API_KEY", "secret")
	c = config.FromEnv()
	if !c.VideoEnrichmentEnabled() || !c.MusicEnrichmentEnabled() {
		t.Errorf("TMDB key did not enable both kinds: video=%v music=%v",
			c.VideoEnrichmentEnabled(), c.MusicEnrichmentEnabled())
	}
}

// TestMusicBrainzServerConfig: the MusicBrainz host and its request rate limit are
// env-overridable so an operator can point at a mirror with its own throttling
// policy. The base URL defaults to the public host; the rate limit defaults to
// DefaultMusicBrainzRateLimit and a "0" value disables throttling entirely. An
// unparseable rate limit keeps the safe default rather than failing boot.
func TestMusicBrainzServerConfig(t *testing.T) {
	d := config.Defaults()
	if got := d.ProviderURL(config.ProviderMusicBrainz); got != config.DefaultMusicBrainzBaseURL {
		t.Errorf("default MusicBrainz base URL = %q, want %q", got, config.DefaultMusicBrainzBaseURL)
	}
	if d.MusicBrainzRateLimit != config.DefaultMusicBrainzRateLimit {
		t.Errorf("default MusicBrainz rate limit = %v, want %v", d.MusicBrainzRateLimit, config.DefaultMusicBrainzRateLimit)
	}

	// Point at a mirror and relax its throttle.
	t.Setenv("OBELO_MUSICBRAINZ_BASE_URL", "https://mirror.example/ws/2")
	t.Setenv("OBELO_MUSICBRAINZ_RATE_LIMIT", "200ms")
	c := config.FromEnv()
	if got := c.ProviderURL(config.ProviderMusicBrainz); got != "https://mirror.example/ws/2" {
		t.Errorf("MusicBrainz base URL not overridden: got %q", got)
	}
	if c.MusicBrainzRateLimit != 200*time.Millisecond {
		t.Errorf("MusicBrainz rate limit = %v, want 200ms", c.MusicBrainzRateLimit)
	}

	// "0" disables throttling on a self-hosted mirror with no rate policy.
	t.Setenv("OBELO_MUSICBRAINZ_RATE_LIMIT", "0")
	if got := config.FromEnv().MusicBrainzRateLimit; got != 0 {
		t.Errorf("MusicBrainz rate limit = %v, want 0 (no throttling)", got)
	}

	// An unparseable value keeps the safe default.
	t.Setenv("OBELO_MUSICBRAINZ_RATE_LIMIT", "not-a-duration")
	if got := config.FromEnv().MusicBrainzRateLimit; got != config.DefaultMusicBrainzRateLimit {
		t.Errorf("MusicBrainz rate limit = %v, want default %v on garbage input", got, config.DefaultMusicBrainzRateLimit)
	}
}

// TestEnrichTriggerConfig: auto-after-scan is ON by default and the scheduled-
// enrich interval defaults to DefaultEnrichInterval; both are env-overridable and
// a "0" interval disables the sweep (external-metadata-enrichment issue 02).
func TestEnrichTriggerConfig(t *testing.T) {
	d := config.Defaults()
	if !d.AutoEnrichAfterScan {
		t.Error("auto-enrich-after-scan disabled by default; want enabled in production")
	}
	if d.EnrichInterval != config.DefaultEnrichInterval {
		t.Errorf("default enrich interval = %v, want %v", d.EnrichInterval, config.DefaultEnrichInterval)
	}

	t.Setenv("OBELO_AUTO_ENRICH", "false")
	t.Setenv("OBELO_ENRICH_INTERVAL", "0")
	c := config.FromEnv()
	if c.AutoEnrichAfterScan {
		t.Error("auto-enrich not disabled by OBELO_AUTO_ENRICH=false")
	}
	if c.EnrichInterval != 0 {
		t.Errorf("enrich interval = %v, want 0 (disabled)", c.EnrichInterval)
	}

	t.Setenv("OBELO_AUTO_ENRICH", "not-a-bool")
	t.Setenv("OBELO_ENRICH_INTERVAL", "45m")
	c = config.FromEnv()
	if !c.AutoEnrichAfterScan {
		t.Error("an unparseable OBELO_AUTO_ENRICH should keep the default (true)")
	}
	if c.EnrichInterval != 45*time.Minute {
		t.Errorf("enrich interval = %v, want 45m", c.EnrichInterval)
	}
}

// TestDiscoveryOverridesFromEnv: the two mDNS escape hatches (ADR-0034). Both are
// empty by default — a bare-metal install needs neither — and both exist for the
// container case, where the host's own interfaces and the kernel's default
// multicast interface are not what the responder should be using.
func TestDiscoveryOverridesFromEnv(t *testing.T) {
	if c := config.Defaults(); len(c.AdvertiseIPs) != 0 || c.MDNSInterface != "" {
		t.Fatalf("defaults advertise %v via %q, want neither set", c.AdvertiseIPs, c.MDNSInterface)
	}

	t.Setenv("OBELO_ADVERTISE_IP", " 192.168.1.50 , fd00::1 ,, ")
	t.Setenv("OBELO_MDNS_INTERFACE", " eth0 ")
	c := config.FromEnv()
	if len(c.AdvertiseIPs) != 2 || c.AdvertiseIPs[0] != "192.168.1.50" || c.AdvertiseIPs[1] != "fd00::1" {
		t.Errorf("AdvertiseIPs = %v, want the two addresses, trimmed, empties dropped", c.AdvertiseIPs)
	}
	if c.MDNSInterface != "eth0" {
		t.Errorf("MDNSInterface = %q, want %q", c.MDNSInterface, "eth0")
	}
}

// TestTLSConfigFromEnv: the native-TLS knobs (ADR-0041) are OFF by default, take
// the same off/false/0 spellings as the other knobs, and — unlike every other
// enum here — carry an unrecognized value through to Validate instead of
// swallowing it. A typo'd mode must not resolve to "plain HTTP, quietly".
func TestTLSConfigFromEnv(t *testing.T) {
	d := config.Defaults()
	if d.TLSMode != config.TLSModeOff {
		t.Errorf("default TLS mode = %q, want %q — TLS is opt-in (ADR-0041)", d.TLSMode, config.TLSModeOff)
	}
	if d.TLSListenAddr != config.DefaultTLSListenAddr {
		t.Errorf("default TLS listen addr = %q, want %q", d.TLSListenAddr, config.DefaultTLSListenAddr)
	}
	if d.TLSCertFile != "" || d.TLSKeyFile != "" {
		t.Errorf("defaults name certificate files (%q/%q), want neither set", d.TLSCertFile, d.TLSKeyFile)
	}

	t.Setenv("OBELO_TLS_MODE", " Files ")
	t.Setenv("OBELO_TLS_CERT", " /etc/obelo/fullchain.pem ")
	t.Setenv("OBELO_TLS_KEY", " /etc/obelo/privkey.pem ")
	t.Setenv("OBELO_TLS_LISTEN_ADDR", " :9443 ")
	c := config.FromEnv()
	if c.TLSMode != config.TLSModeFiles {
		t.Errorf("TLS mode = %q, want %q (case and surrounding space are tolerated)", c.TLSMode, config.TLSModeFiles)
	}
	if c.TLSCertFile != "/etc/obelo/fullchain.pem" || c.TLSKeyFile != "/etc/obelo/privkey.pem" {
		t.Errorf("cert/key = %q/%q, want the trimmed paths", c.TLSCertFile, c.TLSKeyFile)
	}
	if c.TLSListenAddr != ":9443" {
		t.Errorf("TLS listen addr = %q, want %q", c.TLSListenAddr, ":9443")
	}

	t.Setenv("OBELO_TLS_MODE", "off")
	if got := config.FromEnv().TLSMode; got != config.TLSModeOff {
		t.Errorf("TLS mode = %q, want %q", got, config.TLSModeOff)
	}

	// The load-bearing difference from OBELO_HARDWARE_ACCEL: garbage is KEPT so
	// Validate can reject it and name it. If this ever starts resolving to "off",
	// an operator who mistyped the mode gets a server that boots happily and sends
	// their password over the internet in the clear.
	t.Setenv("OBELO_TLS_MODE", "fiels")
	c = config.FromEnv()
	if c.TLSMode != config.TLSMode("fiels") {
		t.Errorf("TLS mode = %q, want the raw value kept for Validate to reject", c.TLSMode)
	}
	if err := c.Validate(); err == nil {
		t.Error("Validate accepted an unknown OBELO_TLS_MODE; want a refusal to boot")
	} else if !strings.Contains(err.Error(), "fiels") {
		t.Errorf("Validate error = %v, want it to quote the value the operator typed", err)
	}
}

// mentionsPath reports whether err names text, either verbatim or as a %q-quoted
// string (which doubles the backslashes of a Windows path).
func mentionsPath(err error, text string) bool {
	return strings.Contains(err.Error(), text) || strings.Contains(err.Error(), strconv.Quote(text))
}

// TestValidateTLSFiles: with `files` mode explicitly asked for, a certificate
// that cannot be used is a refusal to boot, not a fallback to plain HTTP
// (ADR-0041 + the issue's boot posture). Every rejection must name the offending
// path, because the operator's next action is to go and look at that file.
func TestValidateTLSFiles(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeTestKeyPair(t, dir, "obelo.test")
	_, otherKey := writeTestKeyPair(t, filepath.Join(dir, "other"), "somewhere.else")

	base := func() config.Config {
		c := config.Defaults()
		c.TLSMode = config.TLSModeFiles
		c.TLSCertFile = certPath
		c.TLSKeyFile = keyPath
		return c
	}

	if err := base().Validate(); err != nil {
		t.Fatalf("Validate rejected a good certificate pair: %v", err)
	}

	missing := filepath.Join(dir, "not-here.pem")
	cases := []struct {
		name     string
		mutate   func(*config.Config)
		wantText string
	}{
		{"cert path empty", func(c *config.Config) { c.TLSCertFile = "" }, "OBELO_TLS_CERT"},
		{"key path empty", func(c *config.Config) { c.TLSKeyFile = "" }, "OBELO_TLS_KEY"},
		{"cert missing", func(c *config.Config) { c.TLSCertFile = missing }, missing},
		{"key missing", func(c *config.Config) { c.TLSKeyFile = missing }, missing},
		// The one a stat cannot catch: two perfectly readable PEM files that are
		// simply not each other's pair.
		{"key belongs to another certificate", func(c *config.Config) { c.TLSKeyFile = otherKey }, otherKey},
		{"TLS port equals the HTTP port", func(c *config.Config) { c.TLSListenAddr = c.ListenAddr }, "ADDITIONAL listener"},
		{"TLS port empty", func(c *config.Config) { c.TLSListenAddr = "" }, "OBELO_TLS_LISTEN_ADDR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate accepted %s; want a refusal so the server does not boot believing it has TLS", tc.name)
			}
			if !mentionsPath(err, tc.wantText) {
				t.Errorf("Validate error = %v, want it to mention %q", err, tc.wantText)
			}
		})
	}

	// An unreadable certificate is the same story as a missing one. Skipped for
	// root, who can read it regardless (containers commonly run as root).
	if os.Geteuid() != 0 {
		unreadable := filepath.Join(dir, "unreadable.pem")
		if err := os.WriteFile(unreadable, []byte("irrelevant"), 0o000); err != nil {
			t.Fatalf("writing the unreadable fixture: %v", err)
		}
		c := base()
		c.TLSCertFile = unreadable
		if err := c.Validate(); err == nil {
			t.Error("Validate accepted an unreadable certificate file; want a refusal")
		} else if !mentionsPath(err, unreadable) {
			t.Errorf("Validate error = %v, want it to name %q", err, unreadable)
		}
	}
}

// TestValidateTLSOffIgnoresCertificateKnobs: with TLS off nothing binds the HTTPS
// port and nothing reads the certificate, so leftover values in those fields are
// inert. Validating them anyway would refuse to boot a perfectly good plain-HTTP
// server over a field it does not use — e.g. an operator who set
// OBELO_LISTEN_ADDR=:8443 and never turned TLS on.
func TestValidateTLSOffIgnoresCertificateKnobs(t *testing.T) {
	c := config.Defaults()
	c.TLSCertFile = "/nowhere/fullchain.pem"
	c.TLSKeyFile = "/nowhere/privkey.pem"
	c.TLSListenAddr = c.ListenAddr
	if err := c.Validate(); err != nil {
		t.Errorf("Validate = %v, want nil — the TLS fields are inert while the mode is off", err)
	}

	// The zero value is what a hand-built Config carries (tests, embedders). It
	// must mean the same thing as an explicit "off" rather than "unknown mode".
	c = config.Defaults()
	c.TLSMode = ""
	if err := c.Validate(); err != nil {
		t.Errorf("Validate = %v on the zero-value TLS mode, want nil (it means off)", err)
	}
}

// TestValidateTLSACMENeedsDomains: the single most expensive thing to get wrong
// in this mode. autocert's host policy defaults to "allow anything", and a
// manager with no policy obtains a certificate for whatever name arrives in a
// client's SNI — so a port-forwarded server would spend the account's issuance
// rate limit on strangers' domains, at their request, while looking healthy. The
// list has no default and cannot be empty, and that is enforced here rather than
// left to the server to notice.
func TestValidateTLSACMENeedsDomains(t *testing.T) {
	base := func() config.Config {
		c := config.Defaults()
		c.TLSMode = config.TLSModeACME
		c.TLSDomains = []string{"media.example.com"}
		return c
	}

	if err := base().Validate(); err != nil {
		t.Fatalf("Validate rejected a well-formed acme config: %v", err)
	}

	c := base()
	c.TLSDomains = nil
	err := c.Validate()
	if err == nil {
		t.Fatal("Validate accepted acme mode with no OBELO_TLS_DOMAINS; want a refusal — an empty host policy is a rate-limit incinerator")
	}
	if !strings.Contains(err.Error(), "OBELO_TLS_DOMAINS") {
		t.Errorf("Validate error = %v, want it to name the missing variable", err)
	}

	// The port checks apply in acme mode too — both modes bind the HTTPS listener.
	c = base()
	c.TLSListenAddr = c.ListenAddr
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "ADDITIONAL listener") {
		t.Errorf("Validate = %v with both listeners on one port in acme mode, want the two-ports refusal", err)
	}
	c = base()
	c.TLSListenAddr = ""
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "OBELO_TLS_LISTEN_ADDR") {
		t.Errorf("Validate = %v with an empty TLS listen address in acme mode, want a refusal naming it", err)
	}

	// acme mode needs no certificate files, and must not start asking for them.
	c = base()
	c.TLSCertFile, c.TLSKeyFile = "", ""
	if err := c.Validate(); err != nil {
		t.Errorf("Validate = %v in acme mode with no cert/key paths, want nil — the CA supplies them", err)
	}

	// An unreachable directory is emphatically NOT a validation error: whether a
	// certificate can be obtained is the world's business, not the operator's, and
	// ADR-0041 forbids stopping the boot over it. Validate makes no network call.
	c = base()
	c.ACMEDirectoryURL = "http://127.0.0.1:1/directory"
	if err := c.Validate(); err != nil {
		t.Errorf("Validate = %v for an unreachable ACME directory, want nil — reachability is checked by trying, at handshake time, and a CA outage must not stop the boot", err)
	}
}

// TestValidateACMEDomainShapes: each of these entries fails silently and
// permanently if it is let through. autocert's HostWhitelist "silently ignores"
// a name it cannot convert, and the rest produce a CA error that names nothing
// an operator can act on — so the refusal has to happen here, where it can say
// what is wrong.
func TestValidateACMEDomainShapes(t *testing.T) {
	cases := []struct {
		domain   string
		wantText string
	}{
		{"https://media.example.com", "URL"},
		{"media.example.com/", "URL"},
		{"media example.com", "URL"},
		{"*.example.com", "wildcard"},
		{"media.example.com:8443", "port"},
		{"192.168.1.50", "IP address"},
		{"2001:db8::1", "port"}, // a bare IPv6 literal trips the colon check first, which is fine — both messages point at the same fix
		{"localhost", "single label"},
	}
	for _, tc := range cases {
		t.Run(tc.domain, func(t *testing.T) {
			c := config.Defaults()
			c.TLSMode = config.TLSModeACME
			c.TLSDomains = []string{tc.domain}
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate accepted OBELO_TLS_DOMAINS=%q; want a refusal", tc.domain)
			}
			if !mentionsPath(err, tc.wantText) {
				t.Errorf("Validate error = %v, want it to mention %q", err, tc.wantText)
			}
			if !strings.Contains(err.Error(), tc.domain) {
				t.Errorf("Validate error = %v, want it to quote the entry the operator typed", err)
			}
		})
	}
}

// TestACMEConfigFromEnv: the three ACME knobs, plus the defaults an operator who
// sets none of them gets.
func TestACMEConfigFromEnv(t *testing.T) {
	d := config.Defaults()
	if d.ACMEDirectoryURL != config.DefaultACMEDirectoryURL {
		t.Errorf("default ACME directory = %q, want %q", d.ACMEDirectoryURL, config.DefaultACMEDirectoryURL)
	}
	if len(d.TLSDomains) != 0 || d.ACMEEmail != "" {
		t.Errorf("defaults carry domains %v / email %q, want neither — ACME is opt-in", d.TLSDomains, d.ACMEEmail)
	}
	if !strings.Contains(config.DefaultACMEDirectoryURL, "acme-v02.api.letsencrypt.org") {
		t.Errorf("the default ACME directory is %q, want Let's Encrypt production", config.DefaultACMEDirectoryURL)
	}

	t.Setenv("OBELO_TLS_DOMAINS", " media.example.com , www.example.com ,, ")
	t.Setenv("OBELO_ACME_EMAIL", " ops@example.com ")
	t.Setenv("OBELO_ACME_DIRECTORY", " https://acme-staging-v02.api.letsencrypt.org/directory ")
	c := config.FromEnv()
	if len(c.TLSDomains) != 2 || c.TLSDomains[0] != "media.example.com" || c.TLSDomains[1] != "www.example.com" {
		t.Errorf("TLSDomains = %v, want the two names, trimmed, empties dropped", c.TLSDomains)
	}
	if c.ACMEEmail != "ops@example.com" {
		t.Errorf("ACMEEmail = %q, want it trimmed", c.ACMEEmail)
	}
	if c.ACMEDirectoryURL != "https://acme-staging-v02.api.letsencrypt.org/directory" {
		t.Errorf("ACMEDirectoryURL = %q, want the staging override — without it nobody can set this up without burning the production rate limit", c.ACMEDirectoryURL)
	}

	// The cache holds the ACME account key and every issued private key, so it
	// belongs under the data dir with everything else durable (ADR-0007) rather
	// than in a temp directory that a reboot would clear — which would re-issue
	// every time and hit the CA's duplicate-certificate limit.
	c.DataDir = "/srv/obelo"
	if got := c.ACMECacheDir(); got != filepath.Join("/srv/obelo", "acme") {
		t.Errorf("ACMECacheDir = %q, want it under the data dir", got)
	}
}

// writeTestKeyPair generates a throwaway self-signed certificate and its key into
// dir, returning the two paths. In-process with crypto/x509 rather than fixture
// files: a committed certificate expires, and a test that regenerates its own
// cannot rot.
func writeTestKeyPair(t *testing.T, dir, commonName string) (certPath, keyPath string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("creating %s: %v", dir, err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating a key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{commonName},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating the certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshaling the key: %v", err)
	}

	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatalf("writing the certificate: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("writing the key: %v", err)
	}
	return certPath, keyPath
}

// TestTrustedProxiesFromEnv: the allowlist that decides whether any
// X-Forwarded-* header is believed (ADR-0041). Empty by default, which is the
// whole posture — every deployment that has not opted in reads no forwarded
// header from anybody.
func TestTrustedProxiesFromEnv(t *testing.T) {
	d := config.Defaults()
	if len(d.TrustedProxies) != 0 {
		t.Errorf("defaults trust %v, want nothing — a forwarded header is unbelievable until an operator says otherwise", d.TrustedProxies)
	}
	if prefixes, err := d.TrustedProxyPrefixes(); err != nil || len(prefixes) != 0 {
		t.Errorf("default prefixes = %v, %v; want none and no error", prefixes, err)
	}

	t.Setenv("OBELO_TRUSTED_PROXIES", " 127.0.0.1/32 , 10.0.0.0/8 ,, fd00::/8 ")
	c := config.FromEnv()
	if len(c.TrustedProxies) != 3 {
		t.Fatalf("TrustedProxies = %v, want the three entries, trimmed, empties dropped", c.TrustedProxies)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate rejected a well-formed allowlist: %v", err)
	}
	prefixes, err := c.TrustedProxyPrefixes()
	if err != nil {
		t.Fatalf("TrustedProxyPrefixes: %v", err)
	}
	if len(prefixes) != 3 || prefixes[0].String() != "127.0.0.1/32" || prefixes[1].String() != "10.0.0.0/8" {
		t.Errorf("prefixes = %v, want the three parsed", prefixes)
	}
}

// TestSetupRequireClaimFromEnv: the claim token is waived for local origins by
// default (ADR-0072); OBELO_SETUP_REQUIRE_CLAIM forces it everywhere.
func TestSetupRequireClaimFromEnv(t *testing.T) {
	if config.Defaults().SetupRequireClaim {
		t.Error("default requires the claim token everywhere, want local-origin waiver")
	}
	t.Setenv("OBELO_SETUP_REQUIRE_CLAIM", "true")
	if !config.FromEnv().SetupRequireClaim {
		t.Error("OBELO_SETUP_REQUIRE_CLAIM=true did not set SetupRequireClaim")
	}
}

// TestSetupRequireClaimFailsClosed: this knob is a security control, so a value
// ParseBool cannot read forces the token (ADR-0072) instead of being ignored.
func TestSetupRequireClaimFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want bool
	}{
		{"yes", true}, {"on", true}, {" true", true}, {"garbage", true},
		{"false", false}, {"0", false}, {" false ", false}, {"", false},
	} {
		t.Setenv("OBELO_SETUP_REQUIRE_CLAIM", tc.val)
		if got := config.FromEnv().SetupRequireClaim; got != tc.want {
			t.Errorf("OBELO_SETUP_REQUIRE_CLAIM=%q: SetupRequireClaim = %v, want %v", tc.val, got, tc.want)
		}
	}
}

// TestTrustedProxiesAcceptsBareAddress: an operator typing "127.0.0.1" for "the
// proxy on this box" gets the narrowest possible reading of it — a single host —
// rather than a boot failure over a missing /32. Leniency here can only ever
// trust FEWER hosts than they meant.
func TestTrustedProxiesAcceptsBareAddress(t *testing.T) {
	c := config.Defaults()
	c.TrustedProxies = []string{"127.0.0.1", "fd00::1", "10.1.2.3/8"}
	prefixes, err := c.TrustedProxyPrefixes()
	if err != nil {
		t.Fatalf("TrustedProxyPrefixes: %v", err)
	}
	want := []string{"127.0.0.1/32", "fd00::1/128", "10.0.0.0/8"}
	if len(prefixes) != len(want) {
		t.Fatalf("prefixes = %v, want %v", prefixes, want)
	}
	for i, w := range want {
		// The third entry also checks masking: "10.1.2.3/8" is the /8 the operator
		// meant, not a prefix carrying host bits that Contains answers oddly for.
		if got := prefixes[i].String(); got != w {
			t.Errorf("prefixes[%d] = %q, want %q", i, got, w)
		}
	}
}

// TestValidateRejectsMalformedTrustedProxy: a typo REFUSES TO BOOT rather than
// being skipped. Skipping is the tempting choice and the failure is invisible —
// the proxy's forwarded headers are silently ignored, so every client behind it
// collapses into one shared login budget, months before anybody connects the two
// facts.
func TestValidateRejectsMalformedTrustedProxy(t *testing.T) {
	for _, bad := range []string{"10.0.0.0/33", "not-an-address", "10.0.0.0/8/8", "192.168.1.1:8080", "example.com"} {
		c := config.Defaults()
		c.TrustedProxies = []string{"127.0.0.1/32", bad}
		err := c.Validate()
		if err == nil {
			t.Errorf("Validate accepted OBELO_TRUSTED_PROXIES entry %q; want a refusal to boot", bad)
			continue
		}
		if !strings.Contains(err.Error(), bad) {
			t.Errorf("Validate error for %q = %v, want it to quote the entry the operator typed", bad, err)
		}
	}
}

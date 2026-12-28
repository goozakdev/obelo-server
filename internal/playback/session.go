package playback

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/goozakdev/obelo-server/internal/transcode"
)

// Session is one active Playback session: a single stream from the server to one
// client (CONTEXT.md). It records the negotiated tier and enough about the chosen
// File to serve the progressive stream and to enforce ownership — only the User
// (and Device) that created a session may stream it.
//
// Sessions are ephemeral and live only in memory (the Manager); they are NOT
// persisted to SQLite — a session does not survive a server restart, and that is
// correct: a client whose session vanished simply re-negotiates. This matches the
// "in-memory session manager" decision in the issue.
//
// Issue 08 hook: watch-state/progress/keepalive/reaping attach here. LastSeen is
// already stamped on create and refreshed by Touch so a future reaper can sweep
// sessions idle for more than N seconds without reshaping this record; issue 08
// adds a positionMs/state field and the reaper goroutine.
type Session struct {
	ID        string
	UserID    string
	DeviceID  string
	TitleID   string
	EditionID string
	FileID    string
	FilePath  string
	// DurationMs is the chosen EDITION's whole playable duration — the sum of its
	// parts, which for the ordinary single-File Edition is simply that File's
	// duration. The Watched threshold and the resume position are both measured
	// against it (issue 08).
	//
	// It must be the whole Edition, not the playing File: on a two-part Edition a
	// per-File duration would put the ~90% ceiling at the end of PART ONE, so
	// finishing the first half would mark the whole episode watched and clear the
	// resume — losing the viewer's place and moving the Up Next anchor (ADR-0028).
	DurationMs int64
	// Parts is the timeline DurationMs measures, as negotiated: the chosen
	// Edition's parts in play order (one for an ordinary Edition). The Markers
	// served for the session and its Watched point are laid out on it, so a part
	// reordered in the store mid-session cannot move them.
	Parts []SessionPart
	Tier  Tier
	// VideoCopy marks a TierTranscode session that copies the video and transcodes
	// only the audio (ADR-0024). It was NOT counted against the transcode cap (no
	// video encode), so End/Reap must not decrement the counter for it — the release
	// is gated on meteredTranscode, mirroring the create-time
	// metering.
	VideoCopy bool
	// AudioOnly marks a TierTranscode session for an audio-only File (a Music Track).
	// Like VideoCopy it is not metered (ADR-0071 §6), so End/Reap must not release a
	// slot for it; see meteredTranscode.
	AudioOnly bool
	// FMP4 is true when the session delivers fragmented-MP4 (a copied HEVC video,
	// ADR-0024). The demuxed audio-rendition runtimes read it to name their .m4s
	// segments + init segment so they share the video variant's container.
	FMP4 bool
	// Demuxed records IsDemuxed(Decision) at negotiation: the video variant is
	// video-only with one in-band audio rendition per Stream. It is decided once so the
	// master, the streamUrl and the audio runtimes cannot disagree (a remux-selected
	// multi-audio session is NOT demuxed even though its File has 2+ audio Streams).
	Demuxed bool
	// AudioStreamID is the id of the resolved audio Stream the Decision reported (the
	// negotiated default: preferred language → default disposition → first). For a
	// DEMUXED multi-audio session it marks which in-band rendition the master playlist
	// flags DEFAULT=YES — the track a native HLS player turns on unless the viewer
	// picks another (audio-streams/03). "" for a single-audio / silent File.
	AudioStreamID string
	// Subtitles is the Subtitle-track list the Decision offered, frozen at negotiation.
	// The HLS master's SUBTITLES group is built from it (SessionSubtitleContext), not
	// from the store at fetch time, so the master can never list a different set than
	// the one the Decision's playerIndex counted (ADR-0067).
	Subtitles     []SubtitleTrack
	StartPosition int64 // ms; the requested resume offset (informational this slice)
	CreatedAt     time.Time
	// LastSeen is refreshed on create and by Touch; the issue-08 reaper uses it as
	// the idle-since signal — a session silent past the idle timeout is reaped.
	LastSeen time.Time
	// UserCeiling mirrors Decision.UserCeiling: this session's quality was bound by
	// the User's Playback ceiling (ADR-0054 §2), not by what the client asked for.
	// It is the session-level half of the marker, so an observability read of the
	// live sessions can tell a server-capped stream from a client-capped one
	// without re-deriving the negotiation.
	UserCeiling bool
	// ScratchDir is the session's HLS scratch directory under the data dir
	// (ADR-0007), set for directStream/transcode sessions and empty for direct
	// play (which streams the File's bytes and needs no scratch). The Manager
	// creates it on Create and removes it (with any ffmpeg output) on End/Reap.
	ScratchDir string
	// RelayLinkID, RemoteSessionID and RemoteTitleID are set for a RELAY session
	// (ADR-0056 §5): the Link to fetch the bytes under, the session the sharing
	// Server opened for us, and its id for the Title. They are what makes ending
	// this session end that one, and what lets the relay media routes decide
	// whether a requested path belongs to this session at all.
	//
	// A relay session is otherwise an ordinary Session — it is reaped on the same
	// idle clock, keeps the same watch state, and feeds the same nowPlaying — and
	// every field above describes the mirrored row, not a file on this disk
	// (FilePath is empty by construction).
	RelayLinkID     string
	RemoteSessionID string
	RemoteTitleID   string
	// relayMarkers are the sharer's Markers for a relay session, asked for once
	// when it starts (relay.go), the ask ending with the session; nil for every
	// local session.
	relayMarkers *relayMarkers
	// replaced marks a session whose replacement has been minted (ADR-0071 §5): it no
	// longer counts for its User's stream limit, and ends when the grace period elapses
	// or on its own DELETE. slotFreed records that its transcode slot was already
	// released when it was replaced, so End/Reap must not release it a second time.
	replaced  bool
	slotFreed bool
}

// ReplaceGrace is how long a session lives on after a negotiation that named it in
// replacesSessionId has minted its replacement (ADR-0071 §5): long enough for the
// client to load the new URL and DELETE the old one, short enough that a client
// that never does cannot hold two streams for long.
const ReplaceGrace = 30 * time.Second

// SessionPart is one part of a Session's timeline: its File and that File's
// duration when the session started.
type SessionPart struct {
	FileID     string
	DurationMs int64
}

// sessionParts is the timeline a Decision plays: its Edition's parts, falling
// back to the chosen File alone for the same reason sessionDurationMs does.
func sessionParts(d Decision) []SessionPart {
	var out []SessionPart
	if d.Edition.TotalDurationMs() > 0 {
		for _, f := range d.Edition.Parts() {
			out = append(out, SessionPart{FileID: f.ID, DurationMs: f.DurationMs})
		}
		return out
	}
	if d.File.ID != "" {
		out = append(out, SessionPart{FileID: d.File.ID, DurationMs: d.File.DurationMs})
	}
	return out
}

// IsRelay reports whether this Session is a one-hop relay of another Server's
// (ADR-0056 §5).
func (s Session) IsRelay() bool { return s.RemoteSessionID != "" }

// sessionDurationMs is the duration the Watched threshold and resume are measured
// against: the whole Edition (the sum of its parts), falling back to the playing
// File's own duration.
//
// The fallback is not defensive noise. A Decision does not always arrive with its
// Edition's Files populated — some callers build one from a chosen File alone — and
// without the fallback such a session would report duration 0, which disables the
// threshold entirely and silently stops recording resume positions. Falling back
// keeps every single-File session exactly as it was, while a genuine multi-part
// Edition (which always carries its parts, having been selected from them) gets the
// whole-work duration it needs.
func sessionDurationMs(d Decision) int64 {
	if total := d.Edition.TotalDurationMs(); total > 0 {
		return total
	}
	return d.File.DurationMs
}

// SessionEventKind is the closed set of Playback session lifecycle transitions an
// observer is notified of. It is a small enum — NOT an events-package import — so
// playback stays transport-agnostic: app.New translates these into the realtime
// Broker's Admin-only session events (started → sessionStarted, nowPlaying →
// nowPlaying, ended → sessionEnded). Keeping the seam a plain callback is the same
// decoupling enrich uses for onProgress.
type SessionEventKind int

const (
	// SessionStarted fires once when a session is created (CreateGoverned, the
	// common path Create delegates to). A rejected create (ErrTranscodeCapFull,
	// no session minted) does NOT fire it.
	SessionStarted SessionEventKind = iota
	// SessionNowPlaying fires on a progress report (TouchProgress) and carries the
	// reported PositionMs. Plain Touch (manifest/segment keepalives) does NOT fire
	// it — a keepalive has no fresh position.
	SessionNowPlaying
	// SessionEnded fires when a session leaves: a clean End that actually removed
	// one, and every session swept by Reap (the idle-reap path).
	SessionEnded
)

// SessionEvent is one session-lifecycle notification handed to the Manager's
// observer. It carries enough identity to correlate started → nowPlaying → ended
// (SessionID) and render a live row (UserID, TitleID); PositionMs is set only for
// SessionNowPlaying.
type SessionEvent struct {
	Kind      SessionEventKind
	SessionID string
	UserID    string
	// DeviceID is the Device this session is bound to (ADR-0015). It rides on the
	// notification rather than being looked up by an observer because by the time
	// an ENDED event is handled the session is already gone from the Manager — so
	// an observer that wanted the Device would find nothing, and only for the
	// stop, which is the worst kind of asymmetry to debug.
	DeviceID   string
	TitleID    string
	PositionMs int64
	// RelayLinkID and RemoteSessionID are set for a RELAY session (ADR-0056 §5),
	// and they are how the sharer's session ends when this one does. Ending hangs
	// off this observer rather than off the DELETE handler for the same reason the
	// stream-token revocation does: the idle REAPER fires the identical event, so
	// an abandoned relay cannot leave a session (and a transcode) running on
	// somebody else's machine — and there is one path rather than two that drift.
	RelayLinkID     string
	RemoteSessionID string
}

// endedEvent is the SessionEnded notification for a session that has just left,
// built in ONE place because both exits — the clean End and the idle Reap — must
// carry the same thing. The relay ids ride on it so the observer can end the
// sharer's session too; they are empty for every local session.
func endedEvent(s Session) SessionEvent {
	return SessionEvent{
		Kind:            SessionEnded,
		SessionID:       s.ID,
		UserID:          s.UserID,
		DeviceID:        s.DeviceID,
		TitleID:         s.TitleID,
		RelayLinkID:     s.RelayLinkID,
		RemoteSessionID: s.RemoteSessionID,
	}
}

// Manager is the in-memory store of active Playback sessions: a map guarded by a
// mutex. It is the lifecycle owner — Create mints a session from a Decision, Get
// looks one up (for the stream endpoint), and End frees it (the clean stop,
// DELETE /sessions/{id}). It deliberately holds no DB handle: sessions are
// process-local and ephemeral.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]Session
	runtimes map[string]*hlsRuntime // per-session VIDEO HLS runtime; only for directStream/transcode
	// audioRuntimes holds the LAZY per-(session, audio Stream) rendition runtimes of a
	// DEMUXED multi-audio session (audio-streams/03): sessionID → streamID → runtime,
	// each created on the first request for that rendition's playlist/segment and
	// writing its namespaced files into the session's shared scratch dir. audioBuilders
	// holds the per-session ffmpeg-args builder that mints them (closed over the
	// client profile so it can decide copy-vs-AAC per Stream); a session that is not a
	// demuxed multi-audio HLS session has no entry, so it exposes no audio renditions.
	audioRuntimes map[string]map[string]*hlsRuntime
	audioBuilders map[string]func(streamID, outputDir string, seek transcode.SeekOffset) []string
	// audioDurations is each demuxed session's per-audio-Stream length in seconds
	// (CreateInput.AudioDurationsSec or lazily populated by audioProbers), sizing
	// the rendition playlists.
	audioDurations map[string]map[string]float64
	// audioProbers holds each demuxed session's lazy per-Stream length prober
	// (CreateInput.ProbeAudioDuration) and a session-scoped context so ending or
	// reaping the session cancels any in-flight probe promptly.
	audioProbers map[string]*audioProbeState
	// audioProbing deduplicates concurrent EnsureAudioRuntime calls for the same
	// (session, stream) while a lazy probe runs outside m.mu.
	audioProbing map[string]map[string]chan struct{}
	// audioStreams is each demuxed session's set of audio Stream ids (taken from the
	// played File at Create), so a rendition request is validated without a catalog
	// read. A session absent here exposes no renditions.
	audioStreams map[string]map[string]bool
	now          func() time.Time // injectable clock; defaults to time.Now
	// observer, when set, is notified of session lifecycle transitions (started/
	// nowPlaying/ended). It is the seam app.New wires to the realtime Broker so
	// playback imports no events package; nil (the default, and every playback unit
	// test) is a no-op. Set once at boot via SetObserver and invoked OUTSIDE m.mu so
	// a publish never blocks a session operation.
	observer func(SessionEvent)

	// runner is the seam used to lazily start the ffmpeg job (remux OR transcode)
	// for a directStream/transcode session on its first manifest/segment request;
	// scratchRoot is the base dir under which each session's scratch subdir is
	// created. Both are nil/empty for a direct-play-only Manager (the issue-07 unit
	// tests build one with NewManager).
	runner      transcode.Runner
	scratchRoot string

	// transcodeCap is the global concurrent-transcode cap (ADR-0009 governance).
	// activeTranscodes counts live video-encoding TierTranscode sessions and the
	// slots ReserveTranscode hands an Online item's ffmpeg encode — directPlay,
	// directStream (remux) and video-copy never increment it, so they are never
	// blocked. A cap of
	// 0 (or negative) means unlimited: the metering still counts for observability
	// but Create never rejects. The counter is incremented atomically with map
	// insertion in Create and decremented when a transcode session leaves via
	// End/Reap, so a freed slot reliably lets a previously-rejected transcode in.
	transcodeCap     int
	activeTranscodes int

	// replaceGrace is how long a replaced session lives on after its replacement is
	// minted (ReplaceGrace unless a test shortened it). graceTimers holds the pending
	// end of each replaced session, keyed by session id; End stops and drops it.
	replaceGrace time.Duration
	graceTimers  map[string]*time.Timer
}

// audioProbeState binds a session's lazy per-Stream length prober to a
// session-scoped context canceled on End/Reap.
type audioProbeState struct {
	probe  func(ctx context.Context, streamID string) float64
	ctx    context.Context
	cancel context.CancelFunc
}

// NewManager builds an empty session Manager with no HLS runtime — direct play
// only (issue 07). directStream/transcode sessions need NewRemuxManager.
func NewManager() *Manager {
	return &Manager{
		sessions:       make(map[string]Session),
		runtimes:       make(map[string]*hlsRuntime),
		audioRuntimes:  make(map[string]map[string]*hlsRuntime),
		audioBuilders:  make(map[string]func(streamID, outputDir string, seek transcode.SeekOffset) []string),
		audioDurations: make(map[string]map[string]float64),
		audioProbers:   make(map[string]*audioProbeState),
		audioProbing:   make(map[string]map[string]chan struct{}),
		audioStreams:   make(map[string]map[string]bool),
		now:            time.Now,
		replaceGrace:   ReplaceGrace,
		graceTimers:    make(map[string]*time.Timer),
	}
}

// NewRemuxManager builds a Manager that can back directStream (remux) AND
// transcode sessions: runner starts the ffmpeg HLS job lazily, and each session's
// scratch lives in a fresh subdir under scratchRoot (ADR-0007). Direct-play
// sessions still need no scratch and run unchanged. (Named for the slice that
// introduced it; it now backs both HLS tiers since their delivery is identical.)
func NewRemuxManager(runner transcode.Runner, scratchRoot string) *Manager {
	m := NewManager()
	m.runner = runner
	m.scratchRoot = scratchRoot
	return m
}

// SetTranscodeCap sets the global concurrent-transcode cap (ADR-0009). A value
// <= 0 means unlimited (no rejection). The Service wires the config knob through
// here at construction; tests set a small cap (e.g. 1) to exercise the busy
// path. It is set once at boot before any session exists, so it needs no lock.
func (m *Manager) SetTranscodeCap(n int) { m.transcodeCap = n }

// SetReplaceGrace overrides ReplaceGrace for tests, which cannot wait 30 s. Set
// before any replacement exists.
func (m *Manager) SetReplaceGrace(d time.Duration) { m.replaceGrace = d }

// meteredTranscode reports whether a session takes a slot of the transcode cap:
// only a local, video-encoding TierTranscode does. The create-time reservation and
// both releases (End, Reap) use this one predicate so they cannot drift apart.
func meteredTranscode(tier Tier, videoCopy, audioOnly, relay bool) bool {
	return tier == TierTranscode && !videoCopy && !audioOnly && !relay
}

// ErrTranscodeCapFull is returned by Create when a TierTranscode session would
// exceed the configured concurrent-transcode cap (ADR-0009: reject-don't-queue).
// The Service translates it into a ServerBusy negotiation outcome, which the api
// layer renders as 503 SERVER_BUSY. Direct play and remux never trigger it.
var ErrTranscodeCapFull = errors.New("playback: transcode concurrency cap reached")

// ErrStreamLimit is returned by CreateGoverned when the User already holds as
// many unended sessions as their Playback ceiling's maxStreams allows (ADR-0054
// §2). It is the sharer's one lever over LOAD from a household they cannot see
// into, and it is per-User — unrelated to ErrTranscodeCapFull, which is the
// server-wide transcode budget and counts only re-encodes. A direct play costs
// the host nothing and still counts here: the cap is about how many streams a
// User may take, not about CPU.
//
// "Unended" is whatever the reaper has not yet swept: ending a session (DELETE,
// or the idle reap) frees the slot immediately, because both paths remove the
// session from the same map this counts.
var ErrStreamLimit = errors.New("playback: user stream limit reached")

// StreamLimitError is what CreateGoverned actually returns when it refuses,
// carrying the numbers the api layer renders into the 429 STREAM_LIMIT body so
// the client can say "2 of 2 streams in use" rather than a bare refusal. Callers
// that do not care use errors.Is(err, ErrStreamLimit) and never learn this type
// exists — the same shape as auth's LoginThrottledError/DeviceAuthThrottledError.
type StreamLimitError struct {
	// Active is how many unended sessions the User already held.
	Active int
	// Limit is the User's maxStreams ceiling (always > 0 here — 0 is uncapped and
	// never refuses).
	Limit int
}

func (e *StreamLimitError) Error() string { return ErrStreamLimit.Error() }

// Unwrap makes errors.Is(err, ErrStreamLimit) true, so handlers switch on the
// sentinel and only reach for the type when they want the counts.
func (e *StreamLimitError) Unwrap() error { return ErrStreamLimit }

// CheckStreamLimit reports whether userID is already at maxStreams, as the
// *StreamLimitError CreateGoverned would return, without creating anything. It is
// ADVISORY — it lets a caller refuse before doing expensive work (probing a File,
// asking a sharer to open a session) whose result a refusal would throw away;
// CreateGoverned's own check, under the insertion lock, stays authoritative. 0
// (uncapped) never refuses.
func (m *Manager) CheckStreamLimit(userID string, maxStreams int) error {
	return m.CheckStreamLimitReplacing(userID, "", maxStreams, "")
}

// CheckStreamLimitReplacing is CheckStreamLimit for a negotiation that names a
// session it replaces (ADR-0071 §5): the replaced session, if it is the caller's own,
// is counted as already gone, exactly as CreateGoverned will count it.
func (m *Manager) CheckStreamLimitReplacing(userID, deviceID string, maxStreams int, replacesID string) error {
	if maxStreams <= 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.streamCountLocked(userID, m.replaceTargetLocked(userID, deviceID, replacesID))
	if active >= maxStreams {
		return &StreamLimitError{Active: active, Limit: maxStreams}
	}
	return nil
}

// replaceTargetLocked resolves a replacesSessionId to the session it may replace, or
// "" when it may replace nothing: an unknown or expired id, one already replaced, or
// one that is not this User's on this Device, or any while this Device already has a
// session bridging a swap. The caller holds m.mu.
func (m *Manager) replaceTargetLocked(userID, deviceID, id string) string {
	if id == "" {
		return ""
	}
	s, ok := m.sessions[id]
	if !ok || s.replaced || s.UserID != userID || s.DeviceID != deviceID {
		return ""
	}
	// One session bridges a swap per Device (ADR-0071 §5). While another of this
	// Device's sessions is still replaced-in-grace its encode runs outside the cap, so
	// a second swap would leave two; the negotiation is then a plain new session, held
	// to the stream limit and the cap like any other.
	for oid, o := range m.sessions {
		if o.replaced && oid != id && o.UserID == userID && o.DeviceID == deviceID {
			return ""
		}
	}
	return id
}

// ReplaceableSession returns the session a negotiation by userID on deviceID would
// replace by naming id, so the relay can translate it to the sharer's id. False for
// anything replaceTargetLocked refuses.
func (m *Manager) ReplaceableSession(userID, deviceID, id string) (Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := m.replaceTargetLocked(userID, deviceID, id)
	if target == "" {
		return Session{}, false
	}
	return m.sessions[target], true
}

// streamCountLocked counts the User's unended sessions that still take a stream:
// a replaced session does not (its replacement does), nor does skip, the one a
// pending replacement is about to supersede. The caller holds m.mu.
func (m *Manager) streamCountLocked(userID, skip string) int {
	active := 0
	for id, existing := range m.sessions {
		if existing.UserID == userID && !existing.replaced && id != skip {
			active++
		}
	}
	return active
}

// CreateInput is what Create needs beyond the negotiated Decision: who owns the
// session and where they want to start.
type CreateInput struct {
	UserID        string
	DeviceID      string
	TitleID       string
	StartPosition int64
	// BuildHLSArgs builds the ffmpeg argument vector for a directStream/transcode
	// session, given the session scratch dir as the ffmpeg output dir AND a seek
	// offset — RemuxArgs for remux, TranscodeArgs for transcode. The seek offset is
	// the realignment hook (ADR-0004): the zero value is the from-the-top launch, a
	// non-zero offset restarts ffmpeg near a sought timestamp. The Service supplies
	// it (it holds the profile/constraints needed to plan a transcode); the runtime
	// calls it on the first launch and again on each realignment. Nil for a
	// direct-play session (no HLS runtime). Taking the output dir as a parameter
	// resolves the chicken-and-egg of the scratch path depending on the
	// not-yet-minted session id.
	BuildHLSArgs func(outputDir string, seek transcode.SeekOffset) []string
	// BuildHLSArgsCPU, when non-nil, is the CPU (libx264) variant of BuildHLSArgs
	// used for the single per-session hardware→CPU fallback (ADR-0009): if the
	// hardware ffmpeg job fails to launch, the runtime restarts ONCE with these
	// args in the SAME session, scratch dir, and transcode cap slot. The Service
	// sets it ONLY for a transcode whose configured backend is hardware
	// (transcode.IsHardware); remux and an already-CPU transcode leave it nil — they
	// are not fallback-eligible, so a launch failure there surfaces as an honest
	// error rather than a pointless restart on the identical path. It is the exact
	// same builder as BuildHLSArgs with the encode backend forced to AccelCPU, so
	// the fallback reuses every other plan decision (scale/bitrate/audio/seek).
	BuildHLSArgsCPU func(outputDir string, seek transcode.SeekOffset) []string
	// BuildAudioRenditionArgs, when non-nil, builds the ffmpeg args for ONE demuxed
	// audio rendition (audio-streams/03): given an audio Stream id, the shared scratch
	// dir, and a seek offset, it returns the AudioRenditionArgs vector (copy-or-AAC
	// decided inside, closed over the client profile). The Manager stores it and calls
	// it lazily on the first request for a rendition to mint that rendition's runtime.
	// It is set ONLY for a DEMUXED multi-audio HLS session; a single-audio or
	// direct-play session leaves it nil and exposes no audio renditions (the video
	// variant stays muxed). The scratch dir is passed at call time (same reason as
	// BuildHLSArgs) so it can be bound after the session id — hence the scratch path —
	// is known.
	BuildAudioRenditionArgs func(streamID, outputDir string, seek transcode.SeekOffset) []string
	// SegmentBoundaries, when non-empty, is the EXACT segment boundary times (seconds)
	// of a video-COPY session (a remux, or a video-copy transcode), computed from the
	// source's keyframes (transcode.SegmentBoundaries). The video runtime synthesizes
	// its media playlist from these — appearing immediately and matching ffmpeg's
	// irregular copy segments — instead of serving ffmpeg's own VOD playlist, which a
	// copy writes only when the whole (feature-length) input is finished. Nil for a
	// re-encode transcode (uniform segments, synthesized from the duration) and left
	// nil when the keyframe probe failed (the runtime then falls back to ffmpeg's
	// playlist — correct for short files).
	SegmentBoundaries []float64
	// AudioDurationsSec is each audio Stream's OWN length in seconds (audio Stream id →
	// seconds) for a DEMUXED session, probed from the Stream's last packet. A
	// rendition's synthesized playlist is sized from it, not from the container
	// duration: a longer container (a subtitle or video tail) would otherwise list
	// segments ffmpeg never writes, and the player stalls on the 404. A Stream with no
	// entry (probe failed, multi-part Edition) falls back to the session duration.
	AudioDurationsSec map[string]float64
	// ProbeAudioDuration, when non-nil, lazily probes ONE audio Stream's OWN length
	// in seconds on the first EnsureAudioRuntime call for that Stream (when
	// AudioDurationsSec has no entry for it). Returning <= 0 falls back cleanly to
	// the session's container duration. Running it on demand per requested rendition
	// keeps Negotiate free of multi-stream ffprobe I/O and avoids probing tracks the
	// viewer never plays.
	ProbeAudioDuration func(ctx context.Context, streamID string) float64
	// MaxStreams is the User's concurrent-session ceiling for THIS create (ADR-0054
	// §2), taken from their resolved Scope; 0 means uncapped. The Service passes it
	// down rather than the Manager reading a User's ceiling itself, because the
	// Scope is already resolved once per request and the Manager holds no store.
	MaxStreams int
	// ReplacesSessionID, when it names a live session of the SAME User and Device
	// that has not already been replaced, makes this create a swap (ADR-0071 §5): under
	// the lock that checks the stream limit and the transcode cap, that session is
	// counted as already gone. Anything else — unknown, expired, someone else's —
	// is treated as absent, never an error and never a way to free another User's slot.
	ReplacesSessionID string
}

// Create records a new Session for a Decision and returns it (the unmetered
// helper used by the direct-play/remux unit tests). It is governance-free: it
// panics nothing and never rejects, because direct play and remux are never
// metered. For metered creation that can return ErrTranscodeCapFull, the Service
// calls CreateGoverned. Create is a thin wrapper that drops the (always-nil for
// these tiers, and nil whenever no cap is set) error.
func (m *Manager) Create(in CreateInput, d Decision) Session {
	s, _ := m.CreateGoverned(in, d)
	return s
}

// CreateGoverned records a new Session for a Decision, ENFORCING the transcode
// cap (ADR-0009). The session id is a fresh UUID; the caller turns it into the
// session-scoped streamUrl. For a directStream/transcode Decision it allocates
// (but does not yet populate) the session's HLS scratch directory under
// scratchRoot and registers a runtime so the first manifest/segment request can
// lazily start ffmpeg; direct play gets no scratch.
//
// Metering (ADR-0009): only a video-encoding transcode counts against the cap
// (see meteredTranscode). When such a session is requested and the cap is
// already full, it returns
// (zero, ErrTranscodeCapFull) WITHOUT creating a session — reject-don't-queue.
// Direct play and remux are never metered and never rejected. The check and the
// counter increment happen under the same lock as the map insertion, so two
// concurrent transcode requests cannot both slip past a cap of 1.
func (m *Manager) CreateGoverned(in CreateInput, d Decision) (Session, error) {
	now := m.now()
	id := uuid.NewString()
	s := Session{
		ID:            id,
		UserID:        in.UserID,
		DeviceID:      in.DeviceID,
		TitleID:       in.TitleID,
		EditionID:     d.Edition.ID,
		FileID:        d.File.ID,
		FilePath:      d.File.Path,
		DurationMs:    sessionDurationMs(d),
		Parts:         sessionParts(d),
		Tier:          d.Tier,
		VideoCopy:     d.VideoCopy,
		AudioOnly:     d.AudioOnly,
		FMP4:          d.UsesFMP4(),
		Demuxed:       IsDemuxed(d),
		AudioStreamID: d.AudioStream.ID,
		Subtitles:     d.Subtitles,
		UserCeiling:   d.UserCeiling,
		StartPosition: in.StartPosition,
		CreatedAt:     now,
		LastSeen:      now,
	}
	// A relay Decision names the sharing Server's session rather than a local File
	// (ADR-0056 §5). It deliberately falls through the HLS-runtime branch below
	// (there is no ffmpeg here to start) and the transcode metering (the re-encode,
	// if there is one, is running on the other household's host).
	if r := d.Relay; r != nil {
		s.RelayLinkID = r.LinkID
		s.RemoteSessionID = r.RemoteSessionID
		s.RemoteTitleID = r.RemoteTitleID
		s.relayMarkers = r.markers
	}
	var rt *hlsRuntime
	if d.Tier != TierDirectPlay && d.Relay == nil && m.runner != nil && m.scratchRoot != "" {
		s.ScratchDir = filepath.Join(m.scratchRoot, id)
		// Bind the scratch path into the per-seek args builder now that it is known.
		// The runtime calls buildArgs on the first launch (zero seek) and again on
		// each realignment (a non-zero seek), so it can reposition ffmpeg without the
		// Manager knowing ffmpeg specifics. A nil BuildHLSArgs (defensive) yields an
		// empty arg vector.
		build := in.BuildHLSArgs
		buildArgs := func(seek transcode.SeekOffset) []string {
			if build == nil {
				return nil
			}
			return build(s.ScratchDir, seek)
		}
		// The CPU-fallback builder (issue 03) is bound to the same scratch path. It
		// stays nil unless the Service marked this session hardware-encoded, in which
		// case the runtime may restart ONCE on it after a HW launch failure — in the
		// same scratch dir and the same cap slot this session already holds.
		var buildCPUArgs func(transcode.SeekOffset) []string
		if cpu := in.BuildHLSArgsCPU; cpu != nil {
			buildCPUArgs = func(seek transcode.SeekOffset) []string {
				return cpu(s.ScratchDir, seek)
			}
		}
		rt = &hlsRuntime{
			runner:         m.runner,
			buildArgs:      buildArgs,
			buildCPUArgs:   buildCPUArgs,
			scratchDir:     s.ScratchDir,
			segmentSeconds: transcode.SegmentSeconds,
		}
		// fMP4 sessions (a copied HEVC video) name segments .m4s + an init segment; TS
		// sessions use .ts. Derived from the Decision so the synthesized playlist matches
		// what ffmpeg writes.
		segFmt := transcode.SegmentPattern
		initSeg := ""
		if d.UsesFMP4() {
			segFmt = transcode.SegmentPatternFMP4
			initSeg = transcode.InitSegmentName
		}
		// Who owns (synthesizes) the media playlist, and how:
		//   - A video RE-ENCODE forces a keyframe every SegmentSeconds, so its segments
		//     are exactly uniform: own a UNIFORM playlist and REALIGN ffmpeg on a forward
		//     seek (re-encoding is expensive — never re-encode everything before the seek).
		//   - A video COPY / REMUX cannot force keyframes, so its segments fall on the
		//     source's irregular keyframes. Own an EXACT playlist synthesized from the
		//     probed boundaries (transcode.SegmentBoundaries); the TS copy job CUTS AT
		//     those same times (segment muxer -segment_times), so segments match the
		//     playlist BY CONSTRUCTION — including across a seek REALIGNMENT, which
		//     restarts ffmpeg at the target segment's exact boundary (a deep seek must
		//     not wait minutes for a linear copy to catch up). The segment muxer writes
		//     in place, so serving is sequential-gated. An fMP4 (HEVC) copy keeps the
		//     hls muxer (the segment muxer cannot emit CMAF init+m4s) and REALIGNS the
		//     same way — without it a resume/seek beyond the production frontier waits
		//     on a linear ~realtime copy of a huge file and the player times out and
		//     never starts. Its temp_file renames are atomic, so serving needs no
		//     successor gate; and because its post-seek cuts follow the muxer's own
		//     keyframe grid rather than dictated times, EXTINF drift vs the synthesized
		//     playlist is possible but bounded (<~1 segment) and non-compounding, while
		//     timestamps stay exact via -output_ts_offset — which is what MSE/Safari
		//     actually key on. Without probed boundaries (probe failed) the runtime
		//     serves ffmpeg's own playlist — the short-file path, unchanged.
		reencodeVideo := d.Tier == TierTranscode && !d.AudioOnly && !d.VideoCopy
		copyVideo := (d.VideoCopy || d.Tier == TierDirectStream) && !d.AudioOnly
		switch {
		case reencodeVideo:
			rt.ownsPlaylist = true
			rt.realignable = true
			rt.segmentCount = videoSegmentCountFor(sessionDurationMs(d), transcode.SegmentSeconds)
		case copyVideo && len(in.SegmentBoundaries) > 1:
			rt.ownsPlaylist = true
			rt.boundaries = in.SegmentBoundaries
			rt.segmentCount = len(in.SegmentBoundaries) - 1
			rt.segNameFmt = segFmt
			rt.initSegment = initSeg
			rt.realignable = true
			// TS copy only: the segment muxer writes in place → sequential-gated
			// serving. The fMP4 hls muxer renames atomically (temp_file) — no gate.
			rt.gateSequential = !d.UsesFMP4()
		default:
			// Direct-play never reaches here (no runtime); a copy/remux with no probed
			// boundaries serves ffmpeg's own playlist (the short-file path, unchanged).
			rt.ownsPlaylist = false
		}
	}
	m.mu.Lock()
	// A replacesSessionId (ADR-0071 §5) is resolved under this same lock, so the
	// replaced session is counted as gone by both checks below and a refusal leaves it
	// untouched: nothing is marked until both have passed.
	target := m.replaceTargetLocked(in.UserID, in.DeviceID, in.ReplacesSessionID)
	// The User's own concurrent-stream ceiling (ADR-0054 §2), checked before the
	// server-wide transcode cap because it is the narrower, per-User statement: a
	// User at their limit is refused whatever tier they would have played at. It
	// counts every UNENDED session of theirs — direct play included — under the same
	// lock as the insertion, so two simultaneous negotiations cannot both slip past
	// a limit of one. 0 (uncapped) never counts and never refuses.
	if in.MaxStreams > 0 {
		active := m.streamCountLocked(in.UserID, target)
		if active >= in.MaxStreams {
			m.mu.Unlock()
			return Session{}, &StreamLimitError{Active: active, Limit: in.MaxStreams}
		}
	}
	// Cap check + reservation under the lock, so the count cannot change between
	// "is there room?" and "take the slot". Only a VIDEO-ENCODING transcode is
	// metered: a video-copy transcode (ADR-0024) re-encodes only the audio (a few
	// percent of a core, like the in-session audio renditions ADR-0022 exempts), so
	// it is unmetered like remux — the cap exists to bound video encodes saturating
	// the host, which a copy is not.
	// A RELAY transcode is not metered either, and for a stronger reason than a
	// video copy: it is not running here at all. The cap bounds video encodes
	// saturating THIS host (ADR-0009), and the sharer already refused or accepted
	// the job under its own governance — counting it twice would let one friend's
	// library exhaust a budget it never spends (ADR-0056 §5: "this Server pays
	// bandwidth, never CPU").
	// An AUDIO-ONLY transcode is unmetered too (ADR-0071 §6): it has no video to
	// encode, so it costs about what a video copy's audio re-encode does, and a
	// listener stepping down a music ladder must never be refused by a full video cap.
	if meteredTranscode(d.Tier, d.VideoCopy, d.AudioOnly, d.Relay != nil) {
		held := m.activeTranscodes
		if t, ok := m.sessions[target]; ok && meteredTranscode(t.Tier, t.VideoCopy, t.AudioOnly, t.IsRelay()) && !t.slotFreed {
			held--
		}
		if m.transcodeCap > 0 && held >= m.transcodeCap {
			m.mu.Unlock()
			return Session{}, ErrTranscodeCapFull
		}
	}
	// Both checks passed: the swap now happens. The replaced session stops counting
	// and its transcode slot is released exactly once (slotFreed guards End/Reap),
	// before the replacement takes its own, so the load never reads 2.
	if old, ok := m.sessions[target]; ok {
		old.replaced = true
		if ort := m.runtimes[target]; ort != nil {
			ort.superseded.Store(true)
		}
		if meteredTranscode(old.Tier, old.VideoCopy, old.AudioOnly, old.IsRelay()) && !old.slotFreed {
			old.slotFreed = true
			m.releaseTranscodeSlot()
		}
		m.sessions[target] = old
		m.graceTimers[target] = time.AfterFunc(m.replaceGrace, func() { m.End(target) })
	}
	if meteredTranscode(d.Tier, d.VideoCopy, d.AudioOnly, d.Relay != nil) {
		m.activeTranscodes++
	}
	m.sessions[s.ID] = s
	if rt != nil {
		m.runtimes[s.ID] = rt
	}
	// A demuxed multi-audio HLS session carries an audio-rendition builder; register
	// it (plus an empty runtime map) so the first request for any rendition can mint
	// its lazy runtime. Left absent for single-audio / direct-play sessions, which
	// expose no renditions.
	if rt != nil && in.BuildAudioRenditionArgs != nil {
		m.audioBuilders[s.ID] = in.BuildAudioRenditionArgs
		m.audioRuntimes[s.ID] = make(map[string]*hlsRuntime)
		ids := make(map[string]bool)
		for _, st := range d.File.Streams {
			if st.Kind == "audio" {
				ids[st.ID] = true
			}
		}
		m.audioStreams[s.ID] = ids
		if len(in.AudioDurationsSec) > 0 {
			m.audioDurations[s.ID] = in.AudioDurationsSec
		}
		if in.ProbeAudioDuration != nil {
			pctx, pcancel := context.WithCancel(context.Background())
			m.audioProbers[s.ID] = &audioProbeState{
				probe:  in.ProbeAudioDuration,
				ctx:    pctx,
				cancel: pcancel,
			}
		}
	}
	m.mu.Unlock()
	// started fires HERE — the single common create path Create delegates to — so a
	// session is announced exactly once. The cap-rejection path above returned
	// without minting a session, so it correctly does not reach this.
	m.notify(SessionEvent{
		Kind:      SessionStarted,
		SessionID: s.ID,
		UserID:    s.UserID,
		DeviceID:  s.DeviceID,
		TitleID:   s.TitleID,
	})
	return s, nil
}

// videoSegmentTailEpsilonMs is the maximum container/codec priming overhang past
// an exact segment multiple (e.g. MP3/AAC encoder priming ~21–26 ms, MPEG-TS PCR
// overhead ~23 ms per part) that does not warrant synthesizing a trailing video
// segment. Video re-encodes cut on forced keyframes (`expr:gte(t,n_forced*4)`):
// when no video frame lands at/past that boundary, linear encoding stops at
// segment N-1 and seeking libx264 directly to N fails with "Could not open
// encoder before EOF" (0 video frames). Folding sub-150 ms tails into the final
// full segment keeps the synthesized video playlist aligned with ffmpeg's output.
const videoSegmentTailEpsilonMs = 150

// videoSegmentCountFor is segmentCountFor for server-owned video re-encode
// playlists, folding tiny container/codec priming overhangs (<= videoSegmentTailEpsilonMs)
// past a full segment boundary into the final segment.
func videoSegmentCountFor(durationMs int64, segmentSeconds int) int {
	if durationMs <= 0 || segmentSeconds <= 0 {
		return 0
	}
	segMs := int64(segmentSeconds) * 1000
	if durationMs > segMs && durationMs%segMs <= videoSegmentTailEpsilonMs {
		return int(durationMs / segMs)
	}
	return segmentCountFor(durationMs, segmentSeconds)
}

// segmentCountFor computes how many HLS segments cover a File of durationMs at
// segmentSeconds each — ceil(duration / segLen). It is the length of the
// server-owned (transcode) playlist: a stable, complete VOD segment list the
// runtime can hand the player up front, so a seek to any listed segment is well-
// defined and a realignment never changes what the player sees. An unknown
// duration (<= 0) yields 0 segments; the runtime then falls back to serving
// whatever ffmpeg produces without bounding the index.
func segmentCountFor(durationMs int64, segmentSeconds int) int {
	if durationMs <= 0 || segmentSeconds <= 0 {
		return 0
	}
	segMs := int64(segmentSeconds) * 1000
	return int((durationMs + segMs - 1) / segMs)
}

// remuxRuntimeFor returns the HLS runtime for a session, or (nil, false) when the
// id is unknown or the session is direct-play (no runtime). The api layer uses it
// to lazily start the remux and locate the scratch dir for serving segments.
func (m *Manager) remuxRuntimeFor(id string) (*hlsRuntime, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.runtimes[id]
	return rt, ok
}

// ErrNoAudioRendition means the session exposes no demuxed audio rendition for the
// requested Stream — the session is not a demuxed multi-audio HLS session, or the
// id names no audio Stream it carries. The Service maps it to a 404 on the rendition
// routes (hide existence), the same posture as an unknown segment.
var ErrNoAudioRendition = errors.New("playback: no audio rendition for stream")

// EnsureAudioRuntime returns the LAZY per-(session, audio Stream) rendition runtime
// for a demuxed multi-audio session (audio-streams/03), creating and registering it
// on first request. The runtime writes its namespaced audio_<streamID>.m3u8 +
// audio_<streamID>_NNN.ts into the SESSION's shared scratch dir (sharedScratch, so
// its teardown never removes the dir), serving ffmpeg's OWN playlist (ownsPlaylist
// false, no realignment — an audio encode is faster than realtime, so the whole
// rendition is produced up front and a seek reads an already-written segment). It
// returns ErrNoAudioRendition when the session is not a demuxed multi-audio HLS
// session (no builder registered) or streamID names no audio Stream of the played
// File, so an arbitrary id can never spin up an ffmpeg job.
func (m *Manager) EnsureAudioRuntime(sessionID, streamID string) (*hlsRuntime, error) {
	for {
		m.mu.Lock()
		build, ok := m.audioBuilders[sessionID]
		if !ok || build == nil {
			m.mu.Unlock()
			return nil, ErrNoAudioRendition
		}
		if !m.audioStreams[sessionID][streamID] {
			m.mu.Unlock()
			return nil, ErrNoAudioRendition
		}
		if rt, ok := m.audioRuntimes[sessionID][streamID]; ok {
			m.mu.Unlock()
			return rt, nil
		}
		sess, ok := m.sessions[sessionID]
		if !ok || sess.ScratchDir == "" {
			m.mu.Unlock()
			return nil, ErrNoAudioRendition
		}
		if wait := m.audioProbing[sessionID][streamID]; wait != nil {
			m.mu.Unlock()
			<-wait
			continue
		}
		sec, hasDur := m.audioDurations[sessionID][streamID]
		ps := m.audioProbers[sessionID]
		if !hasDur && ps != nil {
			done := make(chan struct{})
			if m.audioProbing[sessionID] == nil {
				m.audioProbing[sessionID] = make(map[string]chan struct{})
			}
			m.audioProbing[sessionID][streamID] = done
			probe, pctx := ps.probe, ps.ctx
			m.mu.Unlock()
			return m.finishAudioProbe(sessionID, streamID, done, probe, pctx)
		}
		rt := m.newAudioRuntimeLocked(sessionID, streamID, sess, build, sec)
		m.mu.Unlock()
		return rt, nil
	}
}

// finishAudioProbe runs a single rendition's lazy length probe outside m.mu,
// caches the result (including 0 on failure so it is not retried), and registers
// the minted runtime if the session is still live. Always closes done after
// releasing m.mu so concurrent callers unblock cleanly.
func (m *Manager) finishAudioProbe(sessionID, streamID string, done chan struct{}, probe func(context.Context, string) float64, pctx context.Context) (*hlsRuntime, error) {
	completed := false
	defer func() {
		if !completed {
			m.mu.Lock()
			if inflight := m.audioProbing[sessionID]; inflight != nil && inflight[streamID] == done {
				delete(inflight, streamID)
				if len(inflight) == 0 {
					delete(m.audioProbing, sessionID)
				}
			}
			m.mu.Unlock()
		}
		close(done)
	}()

	probed := probe(pctx, streamID)

	m.mu.Lock()
	if inflight := m.audioProbing[sessionID]; inflight != nil && inflight[streamID] == done {
		delete(inflight, streamID)
		if len(inflight) == 0 {
			delete(m.audioProbing, sessionID)
		}
	}
	completed = true
	build, ok := m.audioBuilders[sessionID]
	sess, sessOK := m.sessions[sessionID]
	if !ok || build == nil || !sessOK || sess.ScratchDir == "" {
		m.mu.Unlock()
		return nil, ErrNoAudioRendition
	}
	if m.audioDurations[sessionID] == nil {
		m.audioDurations[sessionID] = make(map[string]float64)
	}
	m.audioDurations[sessionID][streamID] = probed
	if rt, ok := m.audioRuntimes[sessionID][streamID]; ok {
		m.mu.Unlock()
		return rt, nil
	}
	rt := m.newAudioRuntimeLocked(sessionID, streamID, sess, build, probed)
	m.mu.Unlock()
	return rt, nil
}

// newAudioRuntimeLocked constructs and registers the per-Stream rendition runtime.
// Caller holds m.mu.
func (m *Manager) newAudioRuntimeLocked(sessionID, streamID string, sess Session, build func(streamID, outputDir string, seek transcode.SeekOffset) []string, audioSec float64) *hlsRuntime {
	scratch := sess.ScratchDir
	// The rendition SYNTHESIZES a uniform playlist (ownsPlaylist) rather than serving
	// ffmpeg's own: an audio transcode's segments are ~uniform SegmentSeconds (AAC
	// frames are tiny, so the muxer cuts within a frame of the target), and — like the
	// video copy — ffmpeg writes its VOD rendition playlist only when it FINISHES
	// transcoding the whole (feature-length) track, minutes away, so serving it would
	// 404 the long file. A synthesized playlist appears immediately; the demuxed player
	// syncs the audio to the video variant by PTS, so a ~frame of EXTINF imprecision is
	// immaterial. It never realigns (the audio track is produced fast, linearly).
	segFmt := transcode.AudioRenditionSegmentPattern(streamID)
	initSeg := ""
	if sess.FMP4 {
		segFmt = transcode.AudioRenditionSegmentPatternFMP4(streamID)
		initSeg = transcode.AudioRenditionInit(streamID)
	}
	rt := &hlsRuntime{
		runner: m.runner,
		buildArgs: func(seek transcode.SeekOffset) []string {
			return build(streamID, scratch, seek)
		},
		scratchDir:    scratch,
		ownsPlaylist:  true,
		sharedScratch: true,
		// REALIGNABLE: a deep seek must not wait for the linear audio job to demux
		// its way there (reading a feature-length source over a slow mount takes
		// minutes). The realigned job seeks to the uniform grid position (4·N), and
		// because the hls muxer anchors its cut grid at the FIRST packet — a grid
		// multiple here — the produced segments keep matching the uniform playlist.
		realignable:    true,
		playlistName:   transcode.AudioRenditionPlaylist(streamID),
		segNameFmt:     segFmt,
		initSegment:    initSeg,
		segmentSeconds: transcode.SegmentSeconds,
		segmentCount:   segmentCountFor(sess.DurationMs, transcode.SegmentSeconds),
	}
	// Size the playlist from the audio Stream's OWN length when it was probed: the
	// container can outlast the audio (a subtitle or video tail), and a listed
	// segment ffmpeg never writes 404s after the segment wait while the player
	// retries it forever. The last EXTINF is the true remainder, as ffmpeg writes it.
	if audioSec > 0 {
		rt.segmentCount = segmentCountFor(int64(math.Round(audioSec*1000)), transcode.SegmentSeconds)
		rt.tailSeconds = audioSec - float64(rt.segmentCount-1)*float64(transcode.SegmentSeconds)
	}
	if m.audioRuntimes[sessionID] == nil {
		m.audioRuntimes[sessionID] = make(map[string]*hlsRuntime)
	}
	m.audioRuntimes[sessionID][streamID] = rt
	return rt
}

// Get returns the Session by id and whether it exists. A session that has been
// ended (or never existed) returns false — the stream endpoint then answers 404,
// hiding existence the same way the browse surface does.
func (m *Manager) Get(id string) (Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

// SessionIDsForDevice lists the live sessions userID's Device deviceID owns. It
// is how a credential keyed only by session id (a stream token) is tied back to
// the Device that is playing.
func (m *Manager) SessionIDsForDevice(userID, deviceID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, s := range m.sessions {
		if s.UserID == userID && s.DeviceID == deviceID {
			ids = append(ids, id)
		}
	}
	return ids
}

// sessionsOf returns a snapshot of the live sessions userID holds.
func (m *Manager) sessionsOf(userID string) []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Session
	for _, s := range m.sessions {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out
}

// Touch refreshes a session's LastSeen timestamp, the keepalive signal. Issue 08
// calls this from progress reporting; exposed now so the seam exists. It is a
// no-op for an unknown id.
func (m *Manager) Touch(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[id]; ok {
		s.LastSeen = m.now()
		m.sessions[id] = s
	}
}

// TouchProgress refreshes LastSeen exactly like Touch AND notifies the observer
// of a nowPlaying transition carrying positionMs. It is the progress-report seam
// (Service.ReportProgress drives it from POST /sessions/{id}/progress), kept
// distinct from plain Touch on purpose: the manifest/segment keepalives call
// Touch and carry no fresh position, so firing nowPlaying there would spam stale
// positions. A no-op (and no event) for an unknown id.
func (m *Manager) TouchProgress(id string, positionMs int64) {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if ok {
		s.LastSeen = m.now()
		m.sessions[id] = s
	}
	m.mu.Unlock()
	if ok {
		m.notify(SessionEvent{
			Kind:       SessionNowPlaying,
			SessionID:  s.ID,
			UserID:     s.UserID,
			DeviceID:   s.DeviceID,
			TitleID:    s.TitleID,
			PositionMs: positionMs,
		})
	}
}

// End removes the session, freeing it (the clean stop). For a directStream/
// transcode session it also kills the running ffmpeg job and deletes the scratch
// directory (kill + delete is the load-bearing cleanup — an abandoned remux must
// not hold a process or disk). It reports whether a session was actually removed
// so the api layer can answer 404 for an unknown or already-ended id rather than
// a misleading success.
func (m *Manager) End(id string) bool {
	m.mu.Lock()
	s, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	delete(m.sessions, id)
	m.stopGraceLocked(id)
	rt := m.runtimes[id]
	delete(m.runtimes, id)
	// Collect the session's demuxed audio rendition runtimes so they are torn down
	// with the session (audio-streams/03): an abandoned rendition encode must die with
	// the stream, exactly like the video job. They share the scratch dir, so their
	// teardown only kills ffmpeg; the video runtime removes the directory.
	audioRts := m.audioRuntimes[id]
	delete(m.audioRuntimes, id)
	delete(m.audioBuilders, id)
	delete(m.audioDurations, id)
	var cancelProbe context.CancelFunc
	if ps := m.audioProbers[id]; ps != nil {
		cancelProbe = ps.cancel
		delete(m.audioProbers, id)
	}
	delete(m.audioProbing, id)
	delete(m.audioStreams, id)
	// Free the transcode slot under the same lock that removed the session, so a
	// previously-rejected transcode can take it immediately (ADR-0009). Only a
	// transcode session ever incremented the counter, so only it decrements — and
	// a relay never did (the encode is the sharer's).
	if meteredTranscode(s.Tier, s.VideoCopy, s.AudioOnly, s.IsRelay()) && !s.slotFreed {
		m.releaseTranscodeSlot()
	}
	m.mu.Unlock()
	if cancelProbe != nil {
		cancelProbe()
	}
	s.relayMarkers.stop()
	// Tear down outside the lock: killing ffmpeg and removing scratch must not
	// block other session operations. Kill the rendition jobs BEFORE the video
	// runtime removes the shared scratch dir.
	for _, art := range audioRts {
		art.teardown()
	}
	if rt != nil {
		rt.teardown()
	}
	// ended fires only when a session was actually removed (the !ok early-return
	// above already left), so a DELETE on an unknown/ended id emits nothing.
	m.notify(endedEvent(s))
	return true
}

// stopGraceLocked cancels a replaced session's pending grace-period end, which a
// DELETE or reap has just made moot. The caller holds m.mu.
func (m *Manager) stopGraceLocked(id string) {
	if t, ok := m.graceTimers[id]; ok {
		t.Stop()
		delete(m.graceTimers, id)
	}
}

// ReserveTranscode takes one slot of the concurrent-transcode cap for a transcode
// that is not a Title session: an Online item's ffmpeg run (ADR-0068). It is the
// same cap, counted in the same place, so a full cap refuses an Online encode and a
// Title encode alike. At the cap it returns ErrTranscodeCapFull and holds nothing.
// The release func frees the slot, at most once.
func (m *Manager) ReserveTranscode() (release func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.transcodeCap > 0 && m.activeTranscodes >= m.transcodeCap {
		return nil, ErrTranscodeCapFull
	}
	m.activeTranscodes++
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.releaseTranscodeSlot()
		})
	}, nil
}

// releaseTranscodeSlot decrements the active-transcode counter, never below
// zero (a defensive floor — paired increment/decrement keep it exact, but a
// guard means a double-free can never wrap the unsigned-style accounting into a
// permanently-full state). The caller holds m.mu.
func (m *Manager) releaseTranscodeSlot() {
	if m.activeTranscodes > 0 {
		m.activeTranscodes--
	}
}

// Count returns the number of active sessions (test/observability helper).
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// ActiveTranscodes returns how many transcode sessions currently hold a cap slot
// (ADR-0009 observability). Direct play and remux are not counted. The Service
// surfaces it so the existing session surface can report transcode load without
// a new admin endpoint.
func (m *Manager) ActiveTranscodes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeTranscodes
}

// LocalTranscodes returns how many live sessions are a Transcode running on this
// host (CONTEXT.md "Transcode": re-encoding video and/or audio) — a video
// encode, a video copy re-encoding only its audio, an audio-only encode, and a
// remux whose ffmpeg is re-encoding audio right now: after a seek realigned it
// (transcode.SeekOffset.mustEncodeCopiedAudio) or in an audio rendition the
// client cannot decode (ADR-0022). Unlike ActiveTranscodes it counts the ones the
// cap exempts, because it answers "is ffmpeg re-encoding here?" rather than "how
// full is the cap?". A pure copy remux and direct play are not counted, nor is a
// relayed session, whose encode runs on the sharer (ADR-0056 §5).
func (m *Manager) LocalTranscodes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, s := range m.sessions {
		if s.IsRelay() {
			continue
		}
		if s.Tier == TierTranscode || m.reencodingLocked(id) {
			n++
		}
	}
	return n
}

// reencodingLocked reports whether any ffmpeg job of the session — its video
// variant or one of its audio renditions — is re-encoding. The caller holds m.mu.
func (m *Manager) reencodingLocked(id string) bool {
	if rt := m.runtimes[id]; rt != nil && rt.isReencoding() {
		return true
	}
	for _, rt := range m.audioRuntimes[id] {
		if rt.isReencoding() {
			return true
		}
	}
	return false
}

// TranscodeLoad is a snapshot of the governance counters (ADR-0009): the live
// full-transcode count and the configured concurrency cap (0 = unlimited). It is
// the read accessor the admin /transcoding surface (ADR-0029) projects, so the api
// layer never reaches into the Manager's private fields.
type TranscodeLoad struct {
	Active int
	Cap    int
}

// TranscodeLoad returns the current transcode load: the number of full transcodes
// holding a cap slot and the cap itself (0 = unlimited). Direct play and remux
// carry no load and are never counted. Read under the lock so the pair is
// consistent with the reservation path.
func (m *Manager) TranscodeLoad() TranscodeLoad {
	m.mu.Lock()
	defer m.mu.Unlock()
	return TranscodeLoad{Active: m.activeTranscodes, Cap: m.transcodeCap}
}

// SetNow overrides the Manager's clock (tests inject a fake to drive reaping
// deterministically without real sleeps). Not used in production.
func (m *Manager) SetNow(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// SetObserver installs the session lifecycle observer (started/nowPlaying/ended),
// mirroring SetNow's post-construction setter style. app.New wires it to the
// realtime Broker after both the Service and Broker exist; a nil observer (the
// default) is a no-op everywhere. Set once at boot before any session exists.
func (m *Manager) SetObserver(obs func(SessionEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.observer = obs
}

// notify hands a lifecycle event to the observer if one is set. Callers invoke it
// OUTSIDE m.mu so a publish never blocks a concurrent session operation; a nil
// observer is a no-op.
func (m *Manager) notify(e SessionEvent) {
	if m.observer != nil {
		m.observer(e)
	}
}

// Reap removes every session whose LastSeen is older than idle ago, returning
// how many it swept. A session's progress reports double as keepalive (they
// Touch it); one that has gone silent for longer than the configured idle
// timeout is ended exactly as a clean DELETE would. For a directStream/transcode
// session that means the same teardown End does — kill ffmpeg + delete scratch —
// so an abandoned remux never leaks a process or disk. A reaped session's
// stream/hls/progress/delete then answer 404, consistent with the clean-stop
// behavior (issue 07).
func (m *Manager) Reap(idle time.Duration) int {
	m.mu.Lock()
	cutoff := m.now().Add(-idle)
	m.mu.Unlock()
	return m.endWhere(func(s Session) bool { return s.LastSeen.Before(cutoff) })
}

// EndAll ends every session exactly as Reap ends an idle one — ffmpeg killed and
// waited for, scratch removed, transcode slots released, `ended` announced — and
// returns how many it ended. It is what a server shutting down owes its sessions:
// an in-flight remux otherwise outlives the App that started it and keeps writing
// into a scratch dir nobody owns any more.
func (m *Manager) EndAll() int {
	return m.endWhere(func(Session) bool { return true })
}

// endWhere is Reap's and EndAll's one teardown path: it ends every session end
// selects, outside the lock for the slow part.
func (m *Manager) endWhere(end func(Session) bool) int {
	m.mu.Lock()
	var dead []*hlsRuntime
	var cancelProbes []context.CancelFunc
	var ended []SessionEvent
	n := 0
	for id, s := range m.sessions {
		if end(s) {
			delete(m.sessions, id)
			m.stopGraceLocked(id)
			// Reap the session's demuxed audio rendition runtimes first (shared-scratch,
			// so they only kill ffmpeg) so an abandoned rendition encode never outlives
			// the session (audio-streams/03) — then the video runtime removes the scratch.
			for _, art := range m.audioRuntimes[id] {
				dead = append(dead, art)
			}
			delete(m.audioRuntimes, id)
			delete(m.audioBuilders, id)
			delete(m.audioDurations, id)
			if ps := m.audioProbers[id]; ps != nil {
				cancelProbes = append(cancelProbes, ps.cancel)
				delete(m.audioProbers, id)
			}
			delete(m.audioProbing, id)
			delete(m.audioStreams, id)
			if rt := m.runtimes[id]; rt != nil {
				dead = append(dead, rt)
				delete(m.runtimes, id)
			}
			// Reaping frees the transcode slot exactly as a clean DELETE does, so an
			// abandoned transcode never permanently holds a cap slot (ADR-0009). A
			// video-copy transcode never took a slot, so it never releases one (ADR-0024),
			// and neither did an audio-only one (ADR-0071) or a relay (the encode is the
			// sharer's, ADR-0056 §5).
			if meteredTranscode(s.Tier, s.VideoCopy, s.AudioOnly, s.IsRelay()) && !s.slotFreed {
				m.releaseTranscodeSlot()
			}
			// A reaped session ends exactly as a clean DELETE does (the headline
			// acceptance criterion): announce it so the Admin's live view drops
			// abandoned streams, not only cleanly-stopped ones.
			ended = append(ended, endedEvent(s))
			s.relayMarkers.stop()
			n++
		}
	}
	m.mu.Unlock()
	for _, cancel := range cancelProbes {
		cancel()
	}
	// Tear down reaped remux jobs outside the lock.
	for _, rt := range dead {
		rt.teardown()
	}
	// Notify outside the lock, after teardown, so a publish never blocks a session op.
	for _, e := range ended {
		m.notify(e)
	}
	return n
}

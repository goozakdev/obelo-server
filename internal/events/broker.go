// Package events is the server→client realtime spine (ADR-0016): a single
// in-process Broker that fans out typed events to every connected subscriber of
// GET /api/v1/events. It is deliberately tiny:
//
//   - publishing is NON-BLOCKING — a slow subscriber drops events rather than
//     stalling the publisher (an Enrichment pass must never wait on a browser);
//   - every event maps to a pollable resource, so SSE is an optimization, not
//     the only path to state (ADR-0016).
//
// The Broker is transport-agnostic: the api package's SSE handler subscribes and
// serializes events onto the wire; producers (the enrich worker / handler) only
// Publish. The first realtime event is enrichProgress
// (external-metadata-enrichment); scan/session events slot in later behind the
// same Broker.
package events

import "sync"

// Event type names (the SSE `event:` line). Clients branch on these, not on a
// version string.
const (
	// TypeEnrichProgress reports an Enrichment pass advancing over a Library. It
	// names the Library and carries that Library's counts, so it is scoped to it
	// (AudienceLibrary) like scanProgress: a subscriber with no grant to the
	// Library must not learn it exists.
	TypeEnrichProgress = "enrichProgress"
	// TypeLibraryUpdated tells connected clients a Library's contents changed (a
	// scan or Enrichment pass altered the catalog) so they should refetch it. It
	// is a "go refetch" nudge — /libraries and /libraries/{id}/titles remain the
	// source of truth. Scoped to the affected Library (AudienceLibrary).
	TypeLibraryUpdated = "libraryUpdated"
	// TypeScanProgress reports a Scanner pass advancing over a Library: counts of
	// Titles/Files found so far, with Complete=true on the terminal event carrying
	// the final counts. It is scoped to the scanned Library (AudienceLibrary), so
	// only subscribers who can see it — and any Admin — receive it.
	TypeScanProgress = "scanProgress"
	// TypeSessionStarted / TypeNowPlaying / TypeSessionEnded are the Admin-only
	// (AudienceAdmin) Playback session lifecycle events powering the Admin's live
	// "now playing" view: a session starting, reporting progress (carrying its
	// current position), and ending (clean stop OR idle-reap). A Member's stream
	// never receives any of them; /sessions/{id}/* resources remain the pollable
	// fallback. They carry the session id so a client correlates started →
	// nowPlaying → ended and updates a row in place.
	TypeSessionStarted = "sessionStarted"
	TypeNowPlaying     = "nowPlaying"
	TypeSessionEnded   = "sessionEnded"
	// TypeTailscaleState tells the Admin UI that the Tailnet node's condition
	// changed (ADR-0043): it connected, it stopped, it is waiting on a login, its
	// login URL arrived, its membership lapsed. It is a "go refetch" nudge in the
	// libraryUpdated idiom and carries NO state — GET /settings/tailscale stays the
	// source of truth — because the alternative is two descriptions of the node's
	// condition that can disagree, and the one on the screen would be the stale one.
	//
	// It exists so the login URL appears WITHOUT the Admin reloading the page,
	// which is the difference between "click Connect, then click the link" and
	// "click Connect, wait, guess, refresh". Admin-only (AudienceAdmin): remote
	// access is the operator's configuration and a Member's stream never receives it.
	TypeTailscaleState = "tailscaleState"
	// TypeLinkState tells the Admin UI that a Link's condition changed
	// (ADR-0056 §6): it connected, the sharing Server stopped answering, or the
	// credential was revoked over there. Like tailscaleState it is a "go refetch"
	// nudge in the libraryUpdated idiom — GET /links stays the source of truth for
	// the state, the origin in use, the last sync and the last error — but it
	// carries the LINK ID, because an operator may have several and only one of
	// them moved.
	//
	// Admin-only (AudienceAdmin): a Link is the household's relationship with
	// another household, which is the operator's configuration and not a Member's
	// business. A Member still sees the consequence — `available` on the linked
	// Library — through the ordinary reads.
	TypeLinkState = "linkState"
)

// AudienceKind is the closed set of "who may receive this Event" forms. It is a
// small enum (not an open predicate function) so an audience survives the
// producer→transport boundary cleanly, serializes in tests, and can't smuggle a
// closure across packages. Future per-User events would add ONE kind here (e.g.
// audienceUser) plus a case in Audience.matches — a localized change, not a
// redesign.
type AudienceKind int

const (
	// AudienceBroadcast reaches every subscriber. It is the zero value, so an
	// Event built without an explicit audience broadcasts. Only events that name
	// no Library and carry nothing a subscriber could be denied use this.
	AudienceBroadcast AudienceKind = iota
	// AudienceAdmin reaches only subscribers whose identity is Admin.
	AudienceAdmin
	// AudienceLibrary reaches only subscribers whose accessible-Library set
	// contains LibraryID (and any Admin, who sees all Libraries). Used by
	// library-scoped events like libraryUpdated.
	AudienceLibrary
)

// Audience describes who may receive an Event: a closed Kind plus an optional
// Library id (set only when Kind is AudienceLibrary). Publish gates every event
// against each subscriber's Identity using matches, BEFORE enqueuing, so a
// subscriber's bounded buffer only ever holds events it is allowed to see.
type Audience struct {
	Kind AudienceKind
	// LibraryID is the scoped Library for an AudienceLibrary audience; ignored
	// for the other kinds.
	LibraryID string
}

// matches reports whether a subscriber with the given Identity may receive an
// event carrying this Audience. This pure predicate is the heart of the gating
// mechanism (unit-tested directly in broker_test.go):
//
//   - AudienceBroadcast  → everyone;
//   - AudienceAdmin      → only Admins;
//   - AudienceLibrary    → an Admin (sees all Libraries) OR a subscriber whose
//     accessible-Library set contains LibraryID.
func (a Audience) matches(id Identity) bool {
	switch a.Kind {
	case AudienceBroadcast:
		return true
	case AudienceAdmin:
		return id.IsAdmin
	case AudienceLibrary:
		if id.IsAdmin {
			return true
		}
		_, ok := id.Libraries[a.LibraryID]
		return ok
	default:
		// An unknown kind reaches no one (fail closed): a misconfigured producer
		// must never accidentally leak an event to subscribers.
		return false
	}
}

// Identity is the authenticated subscriber's access facts the Broker gates on,
// captured ONCE at Subscribe time. UserID and DeviceID bind the subscription to
// the credential that opened it, so CloseUser / CloseDevice can end it when that
// credential is revoked or the User's access changes; IsAdmin gates admin-only events; Libraries is the accessible-Library set the
// /events handler resolves from the subscriber's per-User library grants (the
// same grants the catalog enforces) — empty for an Admin, whose IsAdmin
// short-circuits the library-scoped match to "sees all". A reconnect recomputes
// it. An open stream is not re-scoped in place: access changes end it (CloseUser,
// CloseDevice, or the handler's periodic re-check of the role and Library set) and the
// reconnect is scoped afresh.
type Identity struct {
	UserID    string
	DeviceID  string
	IsAdmin   bool
	Libraries map[string]struct{}
}

// Event is one server→client message. Data is JSON-marshaled into the SSE
// `data:` line by the transport. Audience gates delivery (zero value =
// AudienceBroadcast).
type Event struct {
	Type     string
	Data     any
	Audience Audience
}

// EnrichProgress is the payload of a TypeEnrichProgress event: a snapshot of an
// in-flight (or just-finished) pass over one Library. Complete is true on the
// terminal event so a client can hide its "enriching" indicator and do a final
// refetch.
type EnrichProgress struct {
	LibraryID string `json:"libraryId"`
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	Matched   int    `json:"matched"`
	Unmatched int    `json:"unmatched"`
	Failed    int    `json:"failed"`
	Disabled  int    `json:"disabled"`
	// Retrying counts leaves whose lookup failed transiently and are scheduled to be
	// tried again rather than parked (ADR-0048). Reported apart from Failed so a
	// client can say "will retry" instead of raising an alarm the Admin cannot act on.
	Retrying int  `json:"retrying"`
	Complete bool `json:"complete"`
}

// LibraryUpdated is the payload of a TypeLibraryUpdated event: just the affected
// LibraryID. It is a refetch nudge, not a diff — the client re-reads /libraries
// and /libraries/{id}/titles to pick up whatever changed.
type LibraryUpdated struct {
	LibraryID string `json:"libraryId"`
}

// LinkState is the payload of a TypeLinkState event: which Link moved. It
// deliberately does NOT carry the new state, for the reason PublishTailscaleState
// gives — a second copy of a condition is the one on the screen when they
// disagree — and the id is here because a household can hold several Links and a
// client should refetch without re-rendering the others.
type LinkState struct {
	LinkID string `json:"linkId"`
}

// ScanProgress is the payload of a TypeScanProgress event: a snapshot of an
// in-flight (or just-finished) scan of one Library. It reuses the enrichProgress
// shape conventions so a client handles both indicators with one code path. The
// counts are "found so far" — the Scanner does not pre-count, so there is no
// total mid-walk. Complete is true on the terminal event, which carries the
// authoritative final TitlesFound / FilesFound, so a client hides its "scanning…"
// indicator and does a final refetch.
type ScanProgress struct {
	LibraryID   string `json:"libraryId"`
	TitlesFound int    `json:"titlesFound"`
	FilesFound  int    `json:"filesFound"`
	Complete    bool   `json:"complete"`
	// Scope is the entity label of a Targeted scan (ADR-0030), "" for a full scan —
	// so a client can render "Scanning The Wire…" and match the terminal event to
	// the entity it launched a scan from. Added / Removed carry that scan's
	// "what changed" delta on the terminal (Complete) event; both 0 for a full scan.
	Scope   string `json:"scope,omitempty"`
	Added   int    `json:"added,omitempty"`
	Removed int    `json:"removed,omitempty"`
}

// SessionEvent is the payload of the Admin-only session lifecycle events
// (sessionStarted / nowPlaying / sessionEnded). It carries enough identity to
// correlate started → nowPlaying → ended (SessionID) and render a live row
// (UserID, TitleID) without an extra fetch. PositionMs is meaningful only for
// nowPlaying — it is omitempty so the started/ended events don't carry a stale
// zero position on the wire.
type SessionEvent struct {
	SessionID string `json:"sessionId"`
	UserID    string `json:"userId"`
	// DeviceID is the Device the session is bound to (ADR-0015), omitted when the
	// producer did not carry one. Admin-only like the rest of this payload, and
	// the reason it is here rather than looked up downstream is that an ENDED
	// session no longer exists to be looked up.
	DeviceID   string `json:"deviceId,omitempty"`
	TitleID    string `json:"titleId"`
	PositionMs int64  `json:"positionMs,omitempty"`
}

// Broker fans out events to subscribers. Create one with NewBroker; the zero
// value is not usable.
type Broker struct {
	mu sync.Mutex
	// subs maps each subscriber's channel to the Identity captured at Subscribe
	// time. Publish gates an event against that Identity before enqueuing.
	subs   map[chan Event]Identity
	closed bool
}

// NewBroker returns an empty, ready Broker.
func NewBroker() *Broker {
	return &Broker{subs: make(map[chan Event]Identity)}
}

// Subscribe registers a new subscriber under its authenticated Identity and
// returns its event channel plus an idempotent unsubscribe func. The Identity is
// captured here and used by Publish to gate every event's audience (so the
// channel never even holds an event this subscriber may not see). The channel is
// buffered so a brief consumer stall doesn't immediately drop events; cancel
// removes the subscriber and closes the channel. Subscribing after Close yields
// an already-closed channel.
func (b *Broker) Subscribe(id Identity) (<-chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	b.subs[ch] = id
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.subs[ch]; ok {
				delete(b.subs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}
	return ch, cancel
}

// CloseUser ends every subscription held by userID: the channel is closed, so the
// transport's loop returns and the client reconnects, re-authenticating and
// resolving its access afresh. It is what a revoked, deleted, demoted or
// re-granted User costs an open stream (ADR-0015: revocation is immediate).
func (b *Broker) CloseUser(userID string) {
	b.closeWhere(func(id Identity) bool { return id.UserID != "" && id.UserID == userID })
}

// CloseDevice ends every subscription opened by deviceID's tokens (a logout or a
// deleted Device).
func (b *Broker) CloseDevice(deviceID string) {
	b.closeWhere(func(id Identity) bool { return id.DeviceID != "" && id.DeviceID == deviceID })
}

func (b *Broker) closeWhere(match func(Identity) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch, id := range b.subs {
		if match(id) {
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// Publish delivers e to every subscriber whose Identity its audience matches,
// non-blocking: a subscriber whose buffer is full drops this event. Gating
// happens HERE, before the enqueue, so a subscriber's bounded buffer only ever
// holds events it is allowed to see (an admin-only flood can't fill a Member's
// buffer and force drops of events the Member is entitled to). It never blocks
// the caller. The send happens under the lock so it can't race a concurrent
// Subscribe/cancel closing the same channel.
func (b *Broker) Publish(e Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch, id := range b.subs {
		if !e.Audience.matches(id) {
			continue
		}
		select {
		case ch <- e:
		default:
		}
	}
}

// PublishEnrichProgress is the typed convenience over Publish for the enrich
// producers. It names its Library and that Library's counts, so it is scoped to
// the Library (AudienceLibrary) as PublishScanProgress is.
func (b *Broker) PublishEnrichProgress(p EnrichProgress) {
	b.Publish(Event{
		Type:     TypeEnrichProgress,
		Data:     p,
		Audience: Audience{Kind: AudienceLibrary, LibraryID: p.LibraryID},
	})
}

// PublishLibraryUpdated announces that a Library's contents changed, scoped to
// that Library (AudienceLibrary) so only subscribers who can see it — and any
// Admin — receive the refetch nudge. Mirrors PublishEnrichProgress: producers
// publish through this typed helper so they can't set the wrong audience.
func (b *Broker) PublishLibraryUpdated(libraryID string) {
	b.Publish(Event{
		Type:     TypeLibraryUpdated,
		Data:     LibraryUpdated{LibraryID: libraryID},
		Audience: Audience{Kind: AudienceLibrary, LibraryID: libraryID},
	})
}

// PublishScanProgress reports a scan advancing over a Library, scoped to that
// Library (AudienceLibrary) so only subscribers who can see it — and any Admin —
// receive the progress. Targeted-scan details (Scope label and Added/Removed
// delta) can name a Rating-hidden Title, so only Admins receive them; non-Admin
// subscribers of that Library receive the bare progress/completion event without
// Scope or delta.
func (b *Broker) PublishScanProgress(p ScanProgress) {
	if p.Scope == "" && p.Added == 0 && p.Removed == 0 {
		b.Publish(Event{
			Type:     TypeScanProgress,
			Data:     p,
			Audience: Audience{Kind: AudienceLibrary, LibraryID: p.LibraryID},
		})
		return
	}
	adminEv := Event{
		Type:     TypeScanProgress,
		Data:     p,
		Audience: Audience{Kind: AudienceAdmin},
	}
	memberEv := Event{
		Type: TypeScanProgress,
		Data: ScanProgress{
			LibraryID:   p.LibraryID,
			TitlesFound: p.TitlesFound,
			FilesFound:  p.FilesFound,
			Complete:    p.Complete,
		},
		Audience: Audience{Kind: AudienceLibrary, LibraryID: p.LibraryID},
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch, id := range b.subs {
		var ev Event
		if id.IsAdmin {
			ev = adminEv
		} else if _, ok := id.Libraries[p.LibraryID]; ok {
			ev = memberEv
		} else {
			continue
		}
		select {
		case ch <- ev:
		default:
		}
	}
}

// PublishSessionEvent fans out a Playback session lifecycle event as AudienceAdmin
// — admin-only is non-negotiable, so a Member's stream never receives it. eventType
// must be one of TypeSessionStarted / TypeNowPlaying / TypeSessionEnded (the single
// helper takes the type so the three lifecycle transitions share one audience
// decision; producers can't set the wrong audience). PositionMs on p is meaningful
// only for nowPlaying. Mirrors PublishScanProgress/PublishLibraryUpdated.
func (b *Broker) PublishSessionEvent(eventType string, p SessionEvent) {
	b.Publish(Event{
		Type:     eventType,
		Data:     p,
		Audience: Audience{Kind: AudienceAdmin},
	})
}

// PublishTailscaleState nudges connected Admins to refetch the Tailnet settings
// (ADR-0043). AudienceAdmin is non-negotiable, so a Member's stream never
// receives it; producers publish through this typed helper so they cannot set the
// wrong audience, exactly as with the session events.
//
// It carries an empty payload ON PURPOSE. Everything a client would want — state,
// FQDN, addresses, key expiry, login URL, last error — is on the GET, and the
// node's condition changes are exactly the moments when a second copy of it would
// be wrong. This is the libraryUpdated bargain: the event says "look again", the
// resource says what is true.
func (b *Broker) PublishTailscaleState() {
	b.Publish(Event{
		Type:     TypeTailscaleState,
		Data:     struct{}{},
		Audience: Audience{Kind: AudienceAdmin},
	})
}

// PublishLinkState nudges connected Admins to refetch the linked servers after a
// Link changed state (ADR-0056 §6). AudienceAdmin is non-negotiable, exactly as
// with PublishTailscaleState, and producers publish through this typed helper so
// they cannot set the wrong audience.
func (b *Broker) PublishLinkState(linkID string) {
	b.Publish(Event{
		Type:     TypeLinkState,
		Data:     LinkState{LinkID: linkID},
		Audience: Audience{Kind: AudienceAdmin},
	})
}

// Close drops all subscribers (closing their channels, so their SSE handlers
// return) and marks the Broker closed. Idempotent; called on app shutdown.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for ch := range b.subs {
		delete(b.subs, ch)
		close(ch)
	}
}

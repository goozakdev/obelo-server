package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/audio"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/events"
	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/scanner"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/subtitle"
)

// Wire shapes for the browse/scan surface (docs/api-contract.md): camelCase,
// the single source of truth for what crosses the HTTP boundary. A Title
// summary (list) is deliberately lighter than the detail (get-one) so the list
// stays cheap and the detail carries the full nested Editions → Files → Streams.

// --- Title summary (list) ---------------------------------------------------

type titleSummaryJSON struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Year  int    `json:"year,omitempty"`
	// NeedsReview/Ambiguous are the Admin attention flags (omitted when false so
	// a clean Title stays lean). A client can filter the list on either.
	NeedsReview bool   `json:"needsReview,omitempty"`
	Ambiguous   bool   `json:"ambiguous,omitempty"`
	TMDBID      string `json:"tmdbId,omitempty"`
	IMDBID      string `json:"imdbId,omitempty"`
	AddedAt     string `json:"addedAt,omitempty"`
	// Watch state (issue 08), per calling User: resumePositionMs is where to
	// resume (0 = none); watched is the threshold/manual outcome. Both omitempty
	// so an untouched Title stays lean.
	ResumePositionMs int64 `json:"resumePositionMs,omitempty"`
	Watched          bool  `json:"watched,omitempty"`
	// Enrichment (external-metadata-enrichment): descriptive fields the optional
	// Enrichment step decorates a Title with. All omitempty so an un-enriched Title
	// stays lean. enrichmentStatus is pending|matched|unmatched|failed|disabled.
	Overview         string   `json:"overview,omitempty"`
	ContentRating    string   `json:"contentRating,omitempty"`
	ReleaseDate      string   `json:"releaseDate,omitempty"`
	RuntimeMinutes   int      `json:"runtimeMinutes,omitempty"`
	Studio           string   `json:"studio,omitempty"`
	Genres           []string `json:"genres,omitempty"`
	EnrichmentStatus string   `json:"enrichmentStatus,omitempty"`
	// ArtworkVersion is an opaque per-Title cache-bust token for the poster: it
	// changes exactly when the Title's served artwork could have changed (a
	// re-enrich that re-fetches the image, or a rescan that rewrites a local one),
	// and is stable across reads otherwise. A browse client appends it to the
	// artwork URL so a re-fetched poster reloads in place while a text-only edit
	// leaves it untouched (no flicker). Omitted when the Title has no artwork.
	ArtworkVersion string `json:"artworkVersion,omitempty"`
	// Linked/Available say this Title lives in a mirror of another household's
	// Library (ADR-0056 §1, §6) — the badge a client greys when the friend's Server
	// cannot be reached. Absent on a local Title; see libraryJSON for why
	// `available` is a pointer.
	Linked    bool  `json:"linked,omitempty"`
	Available *bool `json:"available,omitempty"`
	// LinkedServer is the sharing Server's display name (ADR-0056 §6) — the
	// provenance a member-facing surface names. Present only on a linked row.
	LinkedServer string `json:"linkedServer,omitempty"`
}

type titlesResponse struct {
	Titles     []titleSummaryJSON `json:"titles"`
	NextCursor string             `json:"nextCursor,omitempty"`
}

// mergeEnrichment overlays the bulk-read enrichment display fields (overview /
// status / enriched title) onto a lean Title from a reader that didn't load them
// (Home / search). A miss leaves the Title unchanged.
func mergeEnrichment(t store.Title, enr map[string]store.Title) store.Title {
	if e, ok := enr[t.ID]; ok {
		t.Overview = e.Overview
		t.EnrichmentStatus = e.EnrichmentStatus
		t.EnrichedTitle = e.EnrichedTitle
	}
	return t
}

func toTitleSummary(t store.Title, ws store.WatchState, genres []string, linked linkedState) titleSummaryJSON {
	isLinked, available, server := linked.decorate(t.LibraryID)
	return titleSummaryJSON{
		ID:               t.ID,
		Kind:             t.Kind,
		Title:            t.Title,
		Year:             t.Year,
		NeedsReview:      t.NeedsReview,
		Ambiguous:        t.Ambiguous,
		TMDBID:           t.TMDBID,
		IMDBID:           t.IMDBID,
		AddedAt:          formatTimestamp(t.AddedAt),
		ResumePositionMs: ws.ResumePositionMs,
		Watched:          ws.Watched,
		Overview:         t.Overview,
		ContentRating:    t.ContentRating,
		ReleaseDate:      t.ReleaseDate,
		RuntimeMinutes:   t.RuntimeMinutes,
		Studio:           t.Studio,
		Genres:           genres,
		EnrichmentStatus: t.EnrichmentStatus,
		Linked:           isLinked,
		Available:        available,
		LinkedServer:     server,
	}
}

// --- Title detail (get one) -------------------------------------------------

type streamJSON struct {
	Index     int    `json:"index"`
	Kind      string `json:"kind"`
	Codec     string `json:"codec"`
	Language  string `json:"language,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Channels  int    `json:"channels,omitempty"`
	IsDefault bool   `json:"isDefault"`
}

// subtitleTrackJSON is one selectable Subtitle track on a Title detail — the
// union of every source (CONTEXT.md, ADR-0020). id selects the track (a Stream
// id for embedded, a subtitle-row id for sidecar/fetched). source is
// embedded|sidecar|fetched; kind is text|image; language is ISO-639-1 ("" =
// Unknown); label is the ready-made menu string. Delivery (URLs, HLS renditions,
// burn-in) arrives in later slices — this slice is the read path only.
type subtitleTrackJSON struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	Language string `json:"language,omitempty"`
	Forced   bool   `json:"forced"`
	Label    string `json:"label"`
}

// audioStreamJSON is one embedded audio Stream of a File, presented for the
// viewer's Audio menu (audio-streams/01, ADR-0022): id is the stable selector
// later slices pass back as audioStreamId; language is normalized to ISO-639-1
// ("" = Unknown); layout is the familiar surround label ("Stereo"/"5.1"/"7.1");
// label is the ready-made menu string (language + layout, or a title tag like
// "Director's Commentary"). Per CONTEXT.md this is the audio Stream itself, not a
// coined "Audio track". Delivery (renditions, direct-play escalation) arrives in
// later slices — this slice is the read path only.
type audioStreamJSON struct {
	ID         string `json:"id"`
	Index      int    `json:"index"`
	Codec      string `json:"codec"`
	Language   string `json:"language,omitempty"`
	Channels   int    `json:"channels,omitempty"`
	Layout     string `json:"layout,omitempty"`
	IsDefault  bool   `json:"isDefault"`
	Commentary bool   `json:"commentary,omitempty"`
	Label      string `json:"label"`
	// PlayerIndex is set only on an HLS Decision (ADR-0067); nil on the catalog.
	PlayerIndex *int `json:"playerIndex,omitempty"`
}

// videoStreamJSON is one selectable video Stream of a File, presented for the
// viewer's Video menu (selectable-video/01, ADR-0025): id is the stable selector
// (later slices pass it back as videoStreamId); label is the ready menu string (the
// embedded title tag like "Black & White"/"Colour", else a resolution token like
// "1080p"/"4K"); width/height carry the resolution. Per CONTEXT.md this is the video
// Stream itself, not a coined "Video track". Cover-art/thumbnail Streams are excluded.
// No per-Stream bitrate is surfaced: the streams table stores none, and the feature
// deliberately adds no schema change (a multi-bitrate set is distinguished by title
// tag or, failing that, resolution).
type videoStreamJSON struct {
	ID        string `json:"id"`
	Index     int    `json:"index"`
	Codec     string `json:"codec"`
	Language  string `json:"language,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	IsDefault bool   `json:"isDefault"`
	Label     string `json:"label"`
	// PlayerIndex is set only on an HLS Decision (ADR-0067); nil on the catalog.
	PlayerIndex *int `json:"playerIndex,omitempty"`
}

type fileJSON struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Container  string `json:"container"`
	VideoCodec string `json:"videoCodec,omitempty"`
	AudioCodec string `json:"audioCodec,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Bitrate    int64  `json:"bitrate,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	SizeBytes  int64  `json:"sizeBytes,omitempty"`
	// Missing is true when this File is absent from disk (soft-delete, ADR-0008);
	// it remains in the catalog so it (and its Title) can return on a later scan.
	Missing bool         `json:"missing,omitempty"`
	Streams []streamJSON `json:"streams"`
	// AudioStreams is this File's embedded audio Streams, labeled for the Audio
	// menu (audio-streams/01). A separate projection from the FFmpeg-pure Streams
	// list above (which stays raw), mirroring how Subtitle tracks are projected.
	// Non-nil; empty for a File with no audio.
	AudioStreams []audioStreamJSON `json:"audioStreams"`
	// VideoStreams is this File's non-cover-art video Streams, labeled for the Video
	// menu (selectable-video/01). The browse path is capability-agnostic, so the
	// default flag here reflects the container is_default disposition; the playback
	// decision re-flags it with the capability-then-quality pick. Non-nil; a single-
	// video File carries a one-element list.
	VideoStreams []videoStreamJSON `json:"videoStreams"`
}

type editionJSON struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Files []fileJSON `json:"files"`
}

// extraJSON is a clip attached to a Title (trailer/featurette/…). It is never a
// browsable Title; it appears only here under its parent's detail.
type extraJSON struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Path       string `json:"path"`
	Container  string `json:"container,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// artworkJSON points at the artwork-serving endpoint for a role; clients fetch
// the bytes from url. path is included for the Admin (on-disk source). source is
// "local" or "fetched" — local wins over fetched at serve time (CONTEXT.md).
type artworkJSON struct {
	Role   string `json:"role"`
	URL    string `json:"url"`
	Path   string `json:"path"`
	Source string `json:"source,omitempty"`
}

// creditJSON is one enriched cast/crew member on a Title detail. PersonID is the
// provider-namespaced person ref ("tmdb:<id>", omitted when the provider supplied
// none) — the client builds the headshot URL from it (a person with no ref/photo
// simply 404s → placeholder). PhotoVersion is an opaque cache-bust token for the
// headshot (its person artwork added_at), omitted when there's no cached photo —
// analogous to the poster ArtworkVersion. Person/Character/Role/Kind stay
// populated even when there's no photo (cast-photos/01).
type creditJSON struct {
	Person       string `json:"person"`
	Role         string `json:"role,omitempty"`
	Character    string `json:"character,omitempty"`
	Kind         string `json:"kind,omitempty"`
	PersonID     string `json:"personId,omitempty"`
	PhotoVersion string `json:"photoVersion,omitempty"`
}

// toCreditsJSON maps a store cast list (a Title's leaf cast or a browse-parent's
// entity cast) onto the wire creditJSON shape, carrying each member's person ref +
// headshot version so a Movie and a Show detail render the same cast strip
// (cast-photos/01, /02). Returns a non-nil empty slice for an empty cast.
func toCreditsJSON(credits []store.Credit) []creditJSON {
	out := make([]creditJSON, 0, len(credits))
	for _, c := range credits {
		out = append(out, creditJSON{
			Person:       c.Person,
			Role:         c.Role,
			Character:    c.Character,
			Kind:         c.Kind,
			PersonID:     c.PersonRef,
			PhotoVersion: c.PhotoVersion,
		})
	}
	return out
}

type titleDetailJSON struct {
	ID string `json:"id"`
	// LibraryID is the Library this Title belongs to — the client's detail "Back"
	// link returns a Movie to its owning Library (an Episode returns to its Show
	// via the Episode context below). Every Title row has one; never omitted.
	LibraryID   string `json:"libraryId"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Year        int    `json:"year,omitempty"`
	NeedsReview bool   `json:"needsReview,omitempty"`
	Ambiguous   bool   `json:"ambiguous,omitempty"`
	// Hidden is true when every File is Missing — the Title is excluded from the
	// browse list but still fetchable here so its state is recoverable (ADR-0008).
	Hidden bool   `json:"hidden,omitempty"`
	TMDBID string `json:"tmdbId,omitempty"`
	IMDBID string `json:"imdbId,omitempty"`
	// RecordSource is the External-id namespace of the record this item resolves
	// against (`tmdb`, `musicbrainz`, `anidb`, a third party's plugin id), empty when
	// it is unmatched (ADR-0060 decision 5). Additive: tmdbId/imdbId keep their
	// meaning. Detail only.
	RecordSource string `json:"recordSource,omitempty"`
	// Watch state (issue 08), per calling User. A client reads resumePositionMs to
	// pass as startPosition on the next playback negotiation (issue 07 unchanged).
	ResumePositionMs int64         `json:"resumePositionMs,omitempty"`
	Watched          bool          `json:"watched,omitempty"`
	AddedAt          string        `json:"addedAt,omitempty"`
	Editions         []editionJSON `json:"editions"`
	Extras           []extraJSON   `json:"extras"`
	Artwork          []artworkJSON `json:"artwork"`
	// ArtworkVersion is an opaque per-Title cache-bust token (newest artwork
	// added_at, exactly like the browse-list titleSummaryJSON), changing whenever
	// any of the Title's served artwork could have changed. The detail hero
	// appends it to its Logo/Background <img> URLs so a re-fetch/pick/upload
	// reloads them in place — the fetched-artwork cache filename is stable per
	// (Title, role), so the row `path` can't serve as the bust key. Omitted when
	// the Title has no artwork.
	ArtworkVersion string `json:"artworkVersion,omitempty"`
	// Subtitles is every selectable Subtitle track the Title offers, from all
	// sources in one list (ADR-0020). Non-nil; empty when the Title has none.
	Subtitles []subtitleTrackJSON `json:"subtitles"`
	// Enrichment (external-metadata-enrichment): the descriptive fields the
	// optional Enrichment step decorates a Title with. All omitempty so an
	// un-enriched Title's detail is unchanged. enrichmentStatus is
	// pending|matched|unmatched|failed|disabled.
	Overview         string       `json:"overview,omitempty"`
	Tagline          string       `json:"tagline,omitempty"`
	ContentRating    string       `json:"contentRating,omitempty"`
	ReleaseDate      string       `json:"releaseDate,omitempty"`
	RuntimeMinutes   int          `json:"runtimeMinutes,omitempty"`
	Studio           string       `json:"studio,omitempty"`
	Genres           []string     `json:"genres,omitempty"`
	Cast             []creditJSON `json:"cast,omitempty"`
	EnrichmentStatus string       `json:"enrichmentStatus,omitempty"`
	// LockedFields lists the descriptive fields an Admin hand-edited and Locked
	// (CONTEXT.md): re-enrichment skips them. Omitted when nothing is locked. A
	// client shows these as pinned and offers to release a lock back to auto.
	LockedFields []string `json:"lockedFields,omitempty"`
	// IdentityKey is the Title's stable identity key (ADR-0014). Surfaced so a
	// client — and the Wrong-item correction tests — can observe an identity change:
	// a Fix-info/Fix-label edit leaves it untouched, a Wrong-item correction re-keys
	// it to the picked work (item-editing/04).
	IdentityKey string `json:"identityKey,omitempty"`
	// DisplayTitle is the canonical enriched title for an Episode/Track (e.g. a
	// real episode name for a date-based episode) — display only; Title above stays
	// the parsed identity value. Omitted when there is no enriched title.
	DisplayTitle string `json:"displayTitle,omitempty"`
	// Episode is the Show/Season/episode parent context, present only when this
	// Title is an Episode (kind "episode"); nil/omitted for a Movie.
	Episode *episodeContextJSON `json:"episode,omitempty"`
	// Track is the Artist/Album/disc/track parent context, present only when this
	// Title is a Track (kind "track"); nil/omitted otherwise.
	Track *trackContextJSON `json:"track,omitempty"`
}

// withoutPaths blanks every on-disk path in a Title detail — File, extra and
// artwork sources — for a caller who must not learn the sharer's disk layout (the
// remote role). It copies the nested slices, so d's own backing arrays are
// untouched.
func (d titleDetailJSON) withoutPaths() titleDetailJSON {
	editions := make([]editionJSON, len(d.Editions))
	for i, e := range d.Editions {
		files := make([]fileJSON, len(e.Files))
		copy(files, e.Files)
		for j := range files {
			files[j].Path = ""
		}
		e.Files = files
		editions[i] = e
	}
	d.Editions = editions
	extras := make([]extraJSON, len(d.Extras))
	copy(extras, d.Extras)
	for i := range extras {
		extras[i].Path = ""
	}
	d.Extras = extras
	artwork := make([]artworkJSON, len(d.Artwork))
	copy(artwork, d.Artwork)
	for i := range artwork {
		artwork[i].Path = ""
	}
	d.Artwork = artwork
	return d
}

func toTitleDetail(d store.TitleDetail, ws store.WatchState) titleDetailJSON {
	editions := make([]editionJSON, 0, len(d.Editions))
	for _, e := range d.Editions {
		files := make([]fileJSON, 0, len(e.Files))
		for _, f := range e.Files {
			streams := make([]streamJSON, 0, len(f.Streams))
			for _, s := range f.Streams {
				streams = append(streams, streamJSON{
					Index:     s.Index,
					Kind:      s.Kind,
					Codec:     s.Codec,
					Language:  s.Language,
					Width:     s.Width,
					Height:    s.Height,
					Channels:  s.Channels,
					IsDefault: s.IsDefault,
				})
			}
			files = append(files, fileJSON{
				ID:           f.ID,
				Path:         f.Path,
				Container:    f.Container,
				VideoCodec:   f.VideoCodec,
				AudioCodec:   f.AudioCodec,
				Width:        f.Width,
				Height:       f.Height,
				Bitrate:      f.Bitrate,
				DurationMs:   f.DurationMs,
				SizeBytes:    f.SizeBytes,
				Missing:      !f.Present,
				Streams:      streams,
				AudioStreams: toAudioStreams(f.Streams),
				VideoStreams: toVideoStreams(f.Streams, ""),
			})
		}
		editions = append(editions, editionJSON{ID: e.ID, Name: e.Name, Files: files})
	}

	extras := make([]extraJSON, 0, len(d.Extras))
	for _, ex := range d.Extras {
		extras = append(extras, extraJSON{
			ID:         ex.ID,
			Type:       ex.Type,
			Path:       ex.Path,
			Container:  ex.Container,
			DurationMs: ex.DurationMs,
		})
	}

	artwork := make([]artworkJSON, 0, len(d.Artwork))
	// artworkVersion = newest added_at across the resolved rows (same token the
	// browse list computes via ArtworkVersionsForTitles), so the detail hero can
	// cache-bust its Logo/Background <img> on a value that advances on every
	// re-fetch/pick/upload. It travels on every detail response (GET + the
	// correction/pick/upload endpoints all return toTitleDetail), so a hero
	// reloads in place without a page refresh.
	var artworkVersion string
	for _, a := range d.Artwork {
		artwork = append(artwork, artworkJSON{
			Role:   a.Role,
			URL:    APIPrefix + "/titles/" + d.ID + "/artwork/" + a.Role,
			Path:   a.Path,
			Source: a.Source,
		})
		if a.AddedAt > artworkVersion {
			artworkVersion = a.AddedAt
		}
	}

	cast := toCreditsJSON(d.Cast)

	return titleDetailJSON{
		Subtitles:        toSubtitleTracks(d),
		ID:               d.ID,
		LibraryID:        d.LibraryID,
		Kind:             d.Kind,
		Title:            d.Title.Title,
		Year:             d.Year,
		NeedsReview:      d.NeedsReview,
		Ambiguous:        d.Ambiguous,
		Hidden:           d.Hidden,
		TMDBID:           d.TMDBID,
		IMDBID:           d.IMDBID,
		RecordSource:     titleRecordSource(d.Title),
		ResumePositionMs: ws.ResumePositionMs,
		Watched:          ws.Watched,
		AddedAt:          formatTimestamp(d.AddedAt),
		Editions:         editions,
		Extras:           extras,
		Artwork:          artwork,
		ArtworkVersion:   artworkVersion,
		Overview:         d.Overview,
		Tagline:          d.Tagline,
		ContentRating:    d.ContentRating,
		ReleaseDate:      d.ReleaseDate,
		RuntimeMinutes:   d.RuntimeMinutes,
		Studio:           d.Studio,
		Genres:           d.Genres,
		Cast:             cast,
		EnrichmentStatus: d.EnrichmentStatus,
		LockedFields:     d.LockedFields,
		IdentityKey:      d.IdentityKey,
		DisplayTitle:     d.EnrichedTitle,
	}
}

// toSubtitleTracks assembles the Title's full Subtitle-track list from all
// sources in one pass: the embedded subtitle Streams (projected from each File)
// followed by the persisted Sidecar/Fetched tracks. Every entry's language is
// normalized to ISO-639-1 and given a ready-made menu label, so the client
// treats the sources uniformly and doesn't care where a track came from
// (ADR-0020). Delivery details are added in later slices. Always non-nil.
func toSubtitleTracks(d store.TitleDetail) []subtitleTrackJSON {
	out := make([]subtitleTrackJSON, 0)
	// Embedded: one entry per distinct subtitle Stream, in edition/file/stream
	// order. The Stream id selects the track; kind and language are derived from
	// the codec and tag (the streams table stays FFmpeg-pure — no normalized copy
	// stored). Identical streams across a Title's Editions/parts (e.g. an English
	// sub in both a 1080p and a 4K Edition) collapse to one menu entry, keyed by
	// the observable (kind, language, forced) — the client sees one "English",
	// not one per file.
	seenEmbedded := map[string]bool{}
	for _, e := range d.Editions {
		for _, f := range e.Files {
			for _, s := range f.Streams {
				if s.Kind != "subtitle" {
					continue
				}
				kind := subtitle.KindForCodec(s.Codec)
				lang := subtitle.NormalizeLang(s.Language)
				key := kind + "|" + lang + "|" + strconv.FormatBool(s.Forced)
				if seenEmbedded[key] {
					continue
				}
				seenEmbedded[key] = true
				out = append(out, subtitleTrackJSON{
					ID:       s.ID,
					Source:   "embedded",
					Kind:     kind,
					Language: lang,
					Forced:   s.Forced,
					Label:    subtitle.Label(lang, s.Forced),
				})
			}
		}
	}
	// Sidecar + Fetched: already source/kind-tagged; normalize the language
	// defensively (idempotent) so a pre-normalization row still presents cleanly.
	for _, sub := range d.Subtitles {
		lang := subtitle.NormalizeLang(sub.Language)
		out = append(out, subtitleTrackJSON{
			ID:       sub.ID,
			Source:   sub.Source,
			Kind:     sub.Kind,
			Language: lang,
			Forced:   sub.Forced,
			Label:    subtitle.Label(lang, sub.Forced),
		})
	}
	return out
}

// toAudioStreams projects a File's embedded audio Streams onto the labeled
// wire shape the Audio menu consumes (audio-streams/01). It keeps the raw
// Streams list FFmpeg-pure and normalizes here at read time — reusing the ISO-639
// machinery the subtitle work built — exactly as toSubtitleTracks does: the
// language folds to ISO-639-1, the channel count becomes a familiar layout, and
// the label combines language + layout (or a title tag like "Director's
// Commentary"). Only "audio" Streams surface. Always non-nil.
func toAudioStreams(streams []store.Stream) []audioStreamJSON {
	out := make([]audioStreamJSON, 0)
	for _, s := range streams {
		if s.Kind != "audio" {
			continue
		}
		lang := audio.NormalizeLang(s.Language)
		out = append(out, audioStreamJSON{
			ID:         s.ID,
			Index:      s.Index,
			Codec:      s.Codec,
			Language:   lang,
			Channels:   s.Channels,
			Layout:     audio.ChannelLayout(s.Channels),
			IsDefault:  s.IsDefault,
			Commentary: s.Commentary,
			Label:      audio.Label(lang, s.Channels, s.Title, s.Commentary),
		})
	}
	return out
}

// toVideoStreams projects a File's non-cover-art video Streams onto the wire shape the
// Video menu consumes (selectable-video/01, ADR-0025), parallel to toAudioStreams. It
// reuses the negotiation's selectable set (playback.SelectableVideoStreams) so the
// browse list and the playback decision offer EXACTLY the same Streams — embedded
// cover art excluded by the same rule. The default flag marks the resolved default:
// when resolvedID is non-empty (the playback decision knows the capability-then-quality
// pick) the Stream with that id is flagged; otherwise (the capability-agnostic browse
// path) the container is_default disposition is used. Always non-nil; a single-video
// File yields a one-element list.
func toVideoStreams(streams []store.Stream, resolvedID string) []videoStreamJSON {
	selectable := playback.SelectableVideoStreams(store.File{Streams: streams})
	out := make([]videoStreamJSON, 0, len(selectable))
	for _, s := range selectable {
		isDefault := s.IsDefault
		if resolvedID != "" {
			isDefault = s.ID == resolvedID
		}
		out = append(out, videoStreamJSON{
			ID:        s.ID,
			Index:     s.Index,
			Codec:     s.Codec,
			Language:  s.Language,
			Width:     s.Width,
			Height:    s.Height,
			IsDefault: isDefault,
			Label:     videoStreamLabel(s),
		})
	}
	return out
}

// videoStreamLabel is the ready menu string for a video Stream (selectable-video/01):
// the embedded title tag when present (e.g. "Black & White", "Colour"), else a
// resolution token from the height ("4K" for UHD, else "1080p"/"720p"/…), else the
// codec as a last resort. So a titled cut reads by name and an untitled multi-res set
// reads by resolution — the label rule ADR-0025 specifies (title tag → resolution).
func videoStreamLabel(s store.Stream) string {
	if t := strings.TrimSpace(s.Title); t != "" {
		return t
	}
	if s.Height >= 2160 {
		return "4K"
	}
	if s.Height > 0 {
		return strconv.Itoa(s.Height) + "p"
	}
	if c := strings.TrimSpace(s.Codec); c != "" {
		return c
	}
	return "Video"
}

// --- Scan status ------------------------------------------------------------

type scanStatusJSON struct {
	LibraryID string `json:"libraryId"`
	State     string `json:"state"`
	// TitleCount is the Library's top-level browsable entry count (Movies / Shows /
	// Albums by kind) — what the admin surface shows as "N titles". Distinct from
	// TitlesFound, the scanner's leaf count (Episodes for TV, Tracks for music).
	// Populated only on the pollable GET status; omitted (0) on the transient
	// running responses a scan trigger returns.
	TitleCount   int    `json:"titleCount"`
	TitlesFound  int    `json:"titlesFound"`
	FilesFound   int    `json:"filesFound"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	StartedAt    string `json:"startedAt,omitempty"`
	FinishedAt   string `json:"finishedAt,omitempty"`
	// Scope is the entity label of a running Targeted scan (ADR-0030), "" for a full
	// scan; a client shows "Scanning <scope>…" only while State is running.
	Scope string `json:"scope,omitempty"`
}

func toScanStatus(s store.ScanStatus) scanStatusJSON {
	return scanStatusJSON{
		LibraryID:    s.LibraryID,
		State:        s.State,
		TitlesFound:  s.TitlesFound,
		FilesFound:   s.FilesFound,
		ErrorMessage: s.ErrorMessage,
		StartedAt:    formatTimestamp(s.StartedAt),
		FinishedAt:   formatTimestamp(s.FinishedAt),
		Scope:        s.Scope,
	}
}

// --- Handlers ---------------------------------------------------------------

// scanRequest is the optional JSON body of POST /libraries/{id}/scan. mode
// "full" forces a full re-derivation; absent/"incremental" is the default.
type scanRequest struct {
	Mode string `json:"mode"`
}

// scanBodyLimit caps the optional {"mode"} body of a scan or enrich request.
const scanBodyLimit = 4 << 10

// scanModeFromRequest reads the scan mode from ?mode=full or a JSON body
// {"mode":"full"} (either is fine); anything else is an incremental scan. The body
// is read whenever there is one - including a chunked body, whose ContentLength is
// -1 - and is size-capped.
func scanModeFromRequest(w http.ResponseWriter, r *http.Request) scanner.Mode {
	if strings.EqualFold(r.URL.Query().Get("mode"), "full") {
		return scanner.ModeFull
	}
	if r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
		var req scanRequest
		// Best-effort: a malformed body just leaves the default mode.
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, scanBodyLimit)).Decode(&req) == nil && strings.EqualFold(req.Mode, "full") {
			return scanner.ModeFull
		}
	}
	return scanner.ModeIncremental
}

// postScanDone builds the done callback a scan (full or targeted) runs once it
// settles, so the two handlers cannot drift. scopeLabel is the Targeted scan's
// label ("" for a full scan) and rides on the terminal event. On error: a
// terminal scanProgress so the client's "scanning..." indicator clears. On
// success, in order: the auto-after-scan Enrichment pass, marker detection
// (ADR-0065 section 4: after a scan completes and on no other schedule; queued
// behind any Transcode), then a library-scoped libraryUpdated nudge so connected
// clients refetch. broker, enrichTrigger and detectMarkers may each be nil.
func postScanDone(broker *events.Broker, enrichTrigger, detectMarkers func(string), libID, scopeLabel string) func(error) {
	return func(scanErr error) {
		if scanErr != nil {
			if broker != nil {
				broker.PublishScanProgress(events.ScanProgress{LibraryID: libID, Scope: scopeLabel, Complete: true})
			}
			return
		}
		if enrichTrigger != nil {
			enrichTrigger(libID)
		}
		if detectMarkers != nil {
			detectMarkers(libID)
		}
		if broker != nil {
			broker.PublishLibraryUpdated(libID)
		}
	}
}

// handleScan triggers a scan of the Library's roots (Admin) and returns 202
// Accepted immediately — the scan runs in the BACKGROUND, not for the lifetime
// of this request. By default it is incremental (only new/changed/absent files,
// ADR-0008); pass {"mode":"full"} in the body or ?mode=full to force a full
// re-derivation. The 202 body is the scan status (state "running") — the same
// shape the pollable GET returns; the client tracks the scan to completion via
// that pollable GET /scan and the scanProgress SSE stream (ADR-0016), so it need
// not stay connected. A client that navigates away therefore cannot cancel the
// scan, and an unknown Library is still 404 (api-contract.md hide-existence
// posture) because existence is validated before the 202.
//
// The scan runs on a context detached from the request (the request is already
// done by the time the goroutine walks): a client disconnect can't cancel it,
// exactly like the scheduled safety-net scan (app.runScheduledScans).
//
// When the scan settles, the done callback fires the post-scan side-effects off
// the scanner's events-free core: on success it enqueues a background Enrichment
// pass (auto-after-scan; enrichTrigger may be nil) and publishes a library-scoped
// libraryUpdated event (ADR-0016) telling connected clients to refetch; on
// failure it emits a terminal scanProgress (Complete=true) so a client's
// "scanning…" indicator clears instead of hanging. broker may be nil (events
// simply aren't published).
func handleScan(scan *scanner.Service, status ScanStatusReader, enrichTrigger func(string), broker *events.Broker, detectMarkers func(string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/scan")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}

		mode := scanModeFromRequest(w, r)

		// While the scan walks the Library it publishes scanProgress events over the
		// SSE Broker (ADR-0016) so a connected client shows an advancing "scanning…"
		// indicator; the Scanner fires a terminal Complete event with the final
		// counts. broker may be nil (events simply aren't published).
		var onProgress func(scanner.Progress)
		if broker != nil {
			onProgress = func(p scanner.Progress) { broker.PublishScanProgress(toScanEvent(p)) }
		}
		// Post-scan side-effects, run on the background goroutine once the scan
		// settles (see StartScan). Kept here, not in the scanner, so the scanner
		// stays free of any events/enrich import (ADR-0006).
		done := postScanDone(broker, enrichTrigger, detectMarkers, id, "")

		// Dispatch the scan on a request-independent context (context.Background):
		// the request returns 202 immediately, so the scan must outlive it. The
		// Library is validated and marked running before this returns, so the 202
		// status read below reflects "running" and an unknown Library is 404.
		err := scan.StartScan(context.Background(), id, mode, onProgress, done)
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case errors.Is(err, scanner.ErrScanInProgress):
			// A scan is already running for this Library: don't start a second one or
			// reset its counters — just report the in-flight status (idempotent).
			st, sErr := status.ScanStatusByLibrary(id)
			if sErr != nil {
				writeError(w, http.StatusInternalServerError, codeInternal, "scan failed", nil)
				return
			}
			writeJSON(w, http.StatusAccepted, toScanStatus(st))
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "scan failed", nil)
			return
		}
		st, err := status.ScanStatusByLibrary(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "scan failed", nil)
			return
		}
		writeJSON(w, http.StatusAccepted, toScanStatus(st))
	}
}

// toScanEvent maps a scanner.Progress snapshot onto the SSE payload shape,
// shared by the manual handler and (via the app loop) the scheduled scan path.
// The producer (scanner) stays free of any events import;
// the conversion happens here at the transport boundary.
func toScanEvent(p scanner.Progress) events.ScanProgress {
	return events.ScanProgress{
		LibraryID:   p.LibraryID,
		TitlesFound: p.TitlesFound,
		FilesFound:  p.FilesFound,
		Complete:    p.Complete,
		Added:       p.Added,
		Removed:     p.Removed,
	}
}

// handleScanStatus returns the pollable scan status for a Library (authenticated).
// It decorates the status with the Library's top-level title count (Movies / Shows
// / Albums by kind) so the admin surface reports "N titles" in the User's sense
// rather than the scanner's leaf Episode/Track count.
//
// The caller must hold the Library in their access Scope (an ungranted Library is
// 404, the same as an unknown one), exactly as the SSE scanProgress feed is
// library-scoped; the route wraps this in requireScope.
func handleScanStatus(status ScanStatusReader, exists LibraryExister, counts LibraryTitleCounter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/scan")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		scope, ok := mustScope(w, r)
		if !ok {
			return
		}
		if !scope.AllowsLibrary(id) {
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		}
		ok, err := exists.LibraryExists(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to read scan status", nil)
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		}
		st, err := status.ScanStatusByLibrary(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to read scan status", nil)
			return
		}
		js := toScanStatus(st)
		// Targeted-scan scope labels can name a Rating-hidden Title, so only Admins
		// receive them on the status poll too.
		if id, ok := identityFrom(r.Context()); !ok || id.User.Role != auth.RoleAdmin {
			js.Scope = ""
		}
		// Never disclose the sharer's absolute library root paths in errorMessage to
		// a linked Server (remote role).
		if callerIsRemote(r) && js.ErrorMessage != "" {
			js.ErrorMessage = "scan failed"
		}
		// Best-effort: a count failure (or a nil counter in a narrow test) leaves
		// TitleCount at 0 rather than failing the whole status read.
		if counts != nil {
			if n, err := counts.LibraryTitleCount(id); err == nil {
				js.TitleCount = n
			}
		}
		writeJSON(w, http.StatusOK, js)
	}
}

// handleListTitles returns a cursor-paginated, sortable list of a Library's
// Title summaries (authenticated). Each summary is decorated with the calling
// User's watch state (resume + watched) via one bulk read, so a client sees
// resume markers without an extra round-trip per Title.
func handleListTitles(deps Deps) http.HandlerFunc {
	svc := deps.Catalog
	return func(w http.ResponseWriter, r *http.Request) {
		ident, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		scope, ok := mustScope(w, r)
		if !ok {
			return
		}
		id := pathParam(r.URL.Path, "/libraries/", "/titles")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}

		// A TV Library's top-level grid is Shows, not Titles (api-contract.md). The
		// Movie grid is unchanged. Music (later) would branch to Artists here.
		kind, err := svc.LibraryKind(id)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list titles", nil)
			return
		}
		if kind == "tv" {
			handleListShows(deps, id)(w, r)
			return
		}
		// A Music Library's top-level list is Artists, not Titles (api-contract.md).
		if kind == "music" {
			handleListArtists(deps, id)(w, r)
			return
		}

		q := r.URL.Query()
		in := catalog.ListInput{
			LibraryID: id,
			Sort:      parseSort(q.Get("sort")),
			Cursor:    q.Get("cursor"),
			Limit:     parseLimit(q.Get("limit")),
			// filter[genre] narrows the grid to one enriched genre (external-
			// metadata-enrichment). Absent → no filter.
			Genre: q.Get("filter[genre]"),
		}
		if !applyBrowseFilters(w, q, &in) {
			return
		}
		page, err := svc.ListTitles(scope, in)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case errors.Is(err, catalog.ErrBadCursor):
			writeError(w, http.StatusBadRequest, codeBadRequest, "invalid cursor", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list titles", nil)
			return
		}

		ids := make([]string, 0, len(page.Titles))
		for _, t := range page.Titles {
			ids = append(ids, t.ID)
		}
		states, err := svc.WatchStatesForTitles(ident.User.ID, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list titles", nil)
			return
		}
		// Enriched genres for the page in one bulk read (no N+1), so each summary
		// can carry its genres for browse/filter chips.
		genres, err := svc.GenresForTitles(ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list titles", nil)
			return
		}
		// Per-Title artwork cache-bust version (one bulk read), so a browse client
		// reloads only the posters whose artwork actually changed when it live-
		// refreshes during a scan/enrich pass (realtime-events web slice).
		versions, err := svc.ArtworkVersionsForTitles(ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list titles", nil)
			return
		}

		linked := loadLinkedState(deps)
		out := titlesResponse{
			Titles:     make([]titleSummaryJSON, 0, len(page.Titles)),
			NextCursor: page.NextCursor,
		}
		for _, t := range page.Titles {
			js := toTitleSummary(t, states[t.ID], genres[t.ID], linked)
			js.ArtworkVersion = versions[t.ID]
			out.Titles = append(out.Titles, js)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// --- Unmatched (Admin attention surface) ------------------------------------

type unmatchedFileJSON struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	// FolderPath is the anchor a fix-match for this file must be keyed to, derived
	// server-side from the Library's kind (a Movie library anchors to the movie
	// folder, a TV library to the Show folder above the Season folder, a Music
	// library to the album folder). The client cannot derive it: the file's own
	// directory is the right answer only for a Movie.
	FolderPath string `json:"folderPath,omitempty"`
	// Kind is WHY this file produced no Title: "unidentified" (nothing named the
	// work) or "unreadable" (ffprobe refused the bytes). A client must branch on
	// it rather than on `reason`, which is prose: an unreadable file's fix is to
	// replace the file, so offering it the identity search every unidentified row
	// gets is offering a button that cannot work.
	Kind    string `json:"kind,omitempty"`
	Reason  string `json:"reason,omitempty"`
	AddedAt string `json:"addedAt,omitempty"`
}

type unmatchedResponse struct {
	Files []unmatchedFileJSON `json:"files"`
}

// handleListUnmatched returns a Library's Unmatched files — recognized media
// the scanner could not turn into a Title (CONTEXT.md). Admin-only attention
// surface. Unknown Library → 404 (hide-existence).
func handleListUnmatched(svc *catalog.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/unmatched")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		files, err := svc.ListUnmatched(id)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list unmatched", nil)
			return
		}
		out := unmatchedResponse{Files: make([]unmatchedFileJSON, 0, len(files))}
		for _, f := range files {
			out.Files = append(out.Files, unmatchedFileJSON{
				ID:         f.ID,
				Path:       f.Path,
				FolderPath: f.Anchor,
				Kind:       f.KindOrDefault(),
				Reason:     f.Reason,
				AddedAt:    formatTimestamp(f.AddedAt),
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// --- Show problems (the Needs-Fixing queue's collapsed Show row) -------------

// showProblemsJSON is one Show's unsettled Files: the counts one collapsed queue
// row stands for, plus the paths it absorbed.
//
// It is the half of a Show row the client cannot compute. The flagged Episodes it
// already has (needs-review and enrichment-attention both name their Show); what it
// has no way to see is which flat Unmatched paths fall under this Show's folders,
// and which Files the Admin explicitly left unassigned — those produce no Title and
// no Unmatched row at all (ADR-0044's third state), so they appear in none of the
// lists the queue fetches.
type showProblemsJSON struct {
	ShowID string `json:"showId"`
	Title  string `json:"title"`
	Year   int    `json:"year,omitempty"`
	// Path is one of the counted Files, so the row's "which file?" points at the
	// problem rather than merely near it.
	Path         string `json:"path,omitempty"`
	Unassigned   int    `json:"unassigned,omitempty"`
	Unidentified int    `json:"unidentified,omitempty"`
	// UnmatchedPaths are the Library Unmatched rows this Show absorbed, so the queue
	// can drop them from its flat list instead of showing them twice.
	UnmatchedPaths []string `json:"unmatchedPaths,omitempty"`
	Orphaned       int      `json:"orphaned,omitempty"`
	OrphanedPath   string   `json:"orphanedPath,omitempty"`
	// UnreadablePaths are this Show's files ffprobe refused: attributed, never
	// counted (ADR-0047). The queue keeps each as its own flat row — the matcher
	// cannot settle one — and uses this only to say WHICH Show the row belongs to,
	// so it can offer the one gesture that does settle it: ignore it there.
	UnreadablePaths []string `json:"unreadablePaths,omitempty"`
}

type showProblemsResponse struct {
	Shows []showProblemsJSON `json:"shows"`
}

// handleListShowProblems returns the per-Show unsettled counts behind the queue's
// collapsed Show rows (Admin-only). A Library with no Shows answers an empty list,
// not an error: the queue asks every Library the same question and a Movie Library
// simply has nothing to say. Unknown Library -> 404 (hide-existence).
func handleListShowProblems(svc *catalog.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/show-problems")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		problems, err := svc.ShowProblems(id)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list show problems", nil)
			return
		}
		out := showProblemsResponse{Shows: make([]showProblemsJSON, 0, len(problems))}
		for _, p := range problems {
			out.Shows = append(out.Shows, showProblemsJSON{
				ShowID: p.ShowID, Title: p.Title, Year: p.Year, Path: p.Path,
				Unassigned: p.Unassigned, Unidentified: p.Unidentified,
				UnmatchedPaths: p.UnmatchedPaths,
				Orphaned:       p.Orphaned, OrphanedPath: p.OrphanedPath,
				UnreadablePaths: p.UnreadablePaths,
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleReviewShowEpisodes dismisses the needs-review flag on every flagged
// Episode of a Show — the "Looks right" behind a COLLAPSED Show row, which stands
// for the whole set the row counted.
//
// It is deliberately not N calls from the browser: a five-episode Show would then
// be five requests that can half-succeed, leaving a row that says "3 episodes" for
// reasons the Admin cannot see. A Show with nothing flagged is a no-op, not a 404 —
// dismissing an empty set is a success.
func handleReviewShowEpisodes(svc *catalog.Service, showID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch _, err := svc.MarkShowEpisodesReviewed(showID); {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "show not found", nil)
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to mark reviewed", nil)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// --- Enrichment attention (Admin attention surface) -------------------------

// enrichmentAttentionTitleJSON is one Title that Enrichment could not match — a
// lean entry for the Admin's hand-match list. It browses/plays fine; only its
// descriptive metadata is missing, so it is kept distinct from the identity
// Unmatched files (no Title at all) and from needsReview.
type enrichmentAttentionTitleJSON struct {
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Title            string `json:"title"`
	Year             int    `json:"year,omitempty"`
	EnrichmentStatus string `json:"enrichmentStatus"`
	// EnrichmentReason says WHY the match failed, as one of the closed set in
	// store.EnrichmentReason* (ADR-0050) — `album-unmatched`, `not-in-tracklist`,
	// `tag-id-unresolved`, `search-no-match`, `search-rejected`. The status says the
	// row is stuck; only this says what the Admin should DO about it, and after
	// ADR-0050 a Track gets here four genuinely different ways wanting four different
	// actions.
	//
	// The value travels as a KEY, never a sentence: the copy lives in the client with
	// the rest of the copy, and a closed set is what stops a failure path inventing a
	// category nothing renders. Omitted when empty, and a client must render an
	// absent OR unrecognized value as its existing generic sentence, so any value a
	// later server adds degrades to what the screen already said.
	EnrichmentReason string `json:"enrichmentReason,omitempty"`
	fixContextJSON
}

// fixContextJSON is the "which item is this, and where is it on disk" bundle every
// Needs-Fixing row carries, embedded FLAT into both attention rows so the two lists
// present identically. It is what lets a row name `The Wire > Season 1 > Episode 3`
// instead of the bare episode title two different Shows might share.
//
// SeasonNumber's omitempty is lossless rather than lax: season 0 IS Specials, and a
// reader that defaults an absent value to 0 lands on exactly that meaning.
type fixContextJSON struct {
	Path          string `json:"path,omitempty"`
	ShowTitle     string `json:"showTitle,omitempty"`
	SeasonNumber  int    `json:"seasonNumber,omitempty"`
	EpisodeNumber int    `json:"episodeNumber,omitempty"`
	EpisodeLabel  string `json:"episodeLabel,omitempty"`
	ArtistName    string `json:"artistName,omitempty"`
	AlbumTitle    string `json:"albumTitle,omitempty"`
	DiscNumber    int    `json:"discNumber,omitempty"`
	TrackNumber   int    `json:"trackNumber,omitempty"`
	// ShowID / AlbumID name the parent whose ARTWORK represents this row: an
	// Episode has no poster of its own (its Show's is the recognizable image) and a
	// Track's cover belongs to its Album. Sent so a client can address
	// /shows/{id}/artwork and /albums/{id}/artwork without a second lookup.
	ShowID  string `json:"showId,omitempty"`
	AlbumID string `json:"albumId,omitempty"`
	// EnrichedTitle / ReleaseDate are what Enrichment actually matched the item to.
	// They are the evidence a confirm ("looks right") needs: a needs-review item is
	// flagged for an uncertain parse, so its own parsed name cannot say whether the
	// filing is right, and ReleaseDate carries the very year a `no-year` item lacks.
	EnrichedTitle string `json:"enrichedTitle,omitempty"`
	ReleaseDate   string `json:"releaseDate,omitempty"`
}

// toFixContextJSON maps the store bundle onto the wire, dropping the internal ids
// (a row links by the Title/Show id it already has).
func toFixContextJSON(c store.FixContext) fixContextJSON {
	return fixContextJSON{
		Path:          c.Path,
		ShowTitle:     c.ShowTitle,
		SeasonNumber:  c.SeasonNumber,
		EpisodeNumber: c.EpisodeNumber,
		EpisodeLabel:  c.EpisodeLabel,
		ArtistName:    c.ArtistName,
		AlbumTitle:    c.AlbumTitle,
		DiscNumber:    c.DiscNumber,
		TrackNumber:   c.TrackNumber,
		ShowID:        c.ShowID,
		AlbumID:       c.AlbumID,
		EnrichedTitle: c.EnrichedTitle,
		ReleaseDate:   c.ReleaseDate,
	}
}

type enrichmentAttentionResponse struct {
	Titles []enrichmentAttentionTitleJSON `json:"titles"`
}

// handleListEnrichmentAttention returns a Library's Titles whose enrichment
// status is 'unmatched' or 'failed' (CONTEXT.md) — the Admin attention surface
// for correcting a wrong/missing metadata match via PUT
// /titles/{id}/enrichmentOverride. It is a NEW dimension on the attention surface,
// separate from the identity Unmatched files and the needs-review list. Admin-only.
// Unknown Library → 404 (hide-existence).
func handleListEnrichmentAttention(svc *catalog.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/enrichment-attention")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		titles, err := svc.TitlesNeedingMatch(id)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list enrichment attention", nil)
			return
		}
		out := enrichmentAttentionResponse{Titles: make([]enrichmentAttentionTitleJSON, 0, len(titles))}
		for _, t := range titles {
			out.Titles = append(out.Titles, enrichmentAttentionTitleJSON{
				ID:               t.Title.ID,
				Kind:             t.Title.Kind,
				Title:            t.Title.Title,
				Year:             t.Title.Year,
				EnrichmentStatus: t.Title.EnrichmentStatus,
				EnrichmentReason: t.Title.EnrichmentReason,
				fixContextJSON:   toFixContextJSON(t.Context),
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// --- Needs-review attention (Admin attention surface) -----------------------

// needsReviewItemJSON is one entry on the identity attention list: a Title
// (Movie / Episode / Track) or a Show the scanner flagged as an uncertain parse
// (no year, non-SxxExx episode numbering, or a tag-less Track), as AMBIGUOUS (two
// Files claiming one Edition — the collision rule), or as both. FolderPath is the
// path a fix-match override must be keyed to, set for the kinds a folder override
// can fix — a Movie (its folder / the file itself), a Show (its top-level folder),
// and a Track (its album folder) — so the client can offer fix-identity. It is
// omitted for an Episode (a numbering problem only Enrichment maps), which gets
// only "Mark reviewed". This is the identity attention list, distinct from the
// enrichment metadata-match list above.
type needsReviewItemJSON struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"` // "movie" | "episode" | "track" | "show"
	Title      string `json:"title"`
	Year       int    `json:"year,omitempty"`
	FolderPath string `json:"folderPath,omitempty"`
	// NeedsReview and Ambiguous say which flags put this item on the list. Both can
	// be set. NeedsReview is sent even when false — unlike every other flag here it
	// is not `omitempty`, because an item on this list with `needsReview` false is
	// here for Ambiguous alone, and the client must branch on the flag rather than
	// infer it from presence.
	NeedsReview bool `json:"needsReview"`
	Ambiguous   bool `json:"ambiguous,omitempty"`
	// CollidingPaths are the Files that claim one Edition between them, in play
	// order — the evidence behind Ambiguous. The first is the one that actually
	// plays; the rest are the ones the collision rule refuses to guess about
	// (store.Edition.Parts). Absent unless Ambiguous.
	CollidingPaths []string `json:"collidingPaths,omitempty"`
	// Reason names WHY the scanner flagged this item, so the client can state the
	// problem in one sentence instead of the bare word "needs review". Absent on an
	// item flagged only as ambiguous — nothing said its parse was a guess. See
	// needsReviewReason.
	Reason string `json:"reason,omitempty"`
	// EnrichmentStatus says whether there is a matched provider record to show the
	// Admin at all — without it, a row offering "looks right" is asking them to
	// confirm a filing against nothing. Carried here rather than on fixContextJSON
	// so it never shadows the enrichment list's own top-level field.
	EnrichmentStatus string `json:"enrichmentStatus,omitempty"`
	fixContextJSON
}

// needsReviewReason maps a flagged item's kind onto the reason the scanner set the
// flag. It is a lookup, not a guess: `needs_review` is written at exactly four
// sites, and each one is decided by kind —
//
//   - movie: scanner.go sets it from `!id.HasYear()` — the name carried no year
//   - show:  tv_resolve.go, same `!id.HasYear()` rule on the Show folder
//   - episode: tv_resolve.go sets it from `tok.Kind != "sxxexx"` — the episode was
//     numbered by date or absolute number, which only Enrichment can map canonically
//   - track: music_resolve.go sets it from `!id.FromTags` — identity came from the
//     path because the file had no usable embedded tags
//
// The codes are stable and machine-readable; the client owns the wording.
func needsReviewReason(kind string) string {
	switch kind {
	case "episode":
		return "episode-numbering"
	case "track":
		return "untagged"
	default: // movie, show
		return "no-year"
	}
}

type needsReviewResponse struct {
	Items []needsReviewItemJSON `json:"items"`
}

// handleListNeedsReview returns a Library's still-flagged identity-attention items
// — Movies, Episodes, Tracks and Shows whose needs_review is set and which an Admin
// has not yet dismissed, plus the Titles flagged AMBIGUOUS by the collision rule
// (two Files claiming one Edition, docs/naming-convention.md). An ambiguous Title
// is listed whether or not its parse was also uncertain, and stays listed through a
// "looks right" dismissal: confirming a parse says nothing about two files
// colliding. This is the server-side replacement for the old client
// page-walk: it works uniformly across Movie / TV / Music libraries (the walk
// silently returned nothing for TV/Music, whose listings are Shows/Artists, not
// Titles) and hands back the Movie folder so a fix-match can be driven inline.
// Admin-only; unknown Library → 404 (hide-existence).
func handleListNeedsReview(svc *catalog.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := pathParam(r.URL.Path, "/libraries/", "/needs-review")
		if id == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		items, err := svc.NeedsReview(id)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "library not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list needs review", nil)
			return
		}
		out := needsReviewResponse{Items: make([]needsReviewItemJSON, 0, len(items))}
		for _, it := range items {
			// A reason only ever explains the needs_review flag, so an item carrying
			// only `ambiguous` sends none rather than a kind-derived guess about a
			// flag it does not have.
			reason := ""
			if it.NeedsReview {
				reason = needsReviewReason(it.Kind)
			}
			out.Items = append(out.Items, needsReviewItemJSON{
				ID:               it.ID,
				Kind:             it.Kind,
				Title:            it.Title,
				Year:             it.Year,
				FolderPath:       it.Anchor,
				NeedsReview:      it.NeedsReview,
				Ambiguous:        it.Ambiguous,
				CollidingPaths:   it.CollidingPaths,
				Reason:           reason,
				EnrichmentStatus: it.Context.EnrichmentStatus,
				fixContextJSON:   toFixContextJSON(it.Context),
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleReviewTitle dismisses a Title's (Movie / Episode / Track) needs_review
// flag — POST /titles/{id}/review, Admin-only. Idempotent confirmation that the
// uncertain parse is fine; the dismissal sticks across rescans.
// Unknown Title → 404. titleID is parsed by the caller (subtree router).
func handleReviewTitle(svc *catalog.Service, titleID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch err := svc.MarkTitleReviewed(titleID); {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "title not found", nil)
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to mark reviewed", nil)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// handleReviewShow is handleReviewTitle for a Show — POST /shows/{id}/review.
func handleReviewShow(svc *catalog.Service, showID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch err := svc.MarkShowReviewed(showID); {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "show not found", nil)
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to mark reviewed", nil)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// handleGetTitle returns one Title with its nested Editions/Files/Streams,
// Extras, and Artwork (authenticated). Unknown id → 404. It also dispatches the
// artwork sub-resource (/titles/{id}/artwork/{role}).
func handleGetTitle(deps Deps) http.HandlerFunc {
	svc := deps.Catalog
	return func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/titles/")
		if rest == "" {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		scope, ok := mustScope(w, r)
		if !ok {
			return
		}
		// /titles/{id}/artwork/{role}
		if i := strings.Index(rest, "/artwork/"); i > 0 {
			titleID := rest[:i]
			role := rest[i+len("/artwork/"):]
			handleTitleArtwork(deps, scope, titleID, role)(w, r)
			return
		}
		if strings.Contains(rest, "/") {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		ident, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		d, err := svc.GetTitle(scope, rest)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "title not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to get title", nil)
			return
		}
		// Surface the calling User's watch state (resume + watched) on the detail.
		ws, err := svc.WatchStateFor(ident.User.ID, d.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to get title", nil)
			return
		}
		out := toTitleDetail(d, ws)
		if callerIsRemote(r) {
			out = out.withoutPaths()
		}
		// For an Episode, attach its Show/Season/episode parent context (a Movie
		// has none — ErrNotFound — so the field stays omitted).
		if d.Kind == "episode" {
			if c, err := svc.EpisodeContext(d.ID); err == nil {
				out.Episode = toEpisodeContext(c)
			}
		}
		// For a Track, attach its Artist/Album/disc/track parent context.
		if d.Kind == "track" {
			if c, err := svc.TrackContext(d.ID); err == nil {
				versions, _ := svc.EntityArtworkVersions(store.EntityAlbum, []string{c.AlbumID})
				out.Track = toTrackContext(c, versions[c.AlbumID])
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleTitleArtwork serves the local artwork image bytes for a Title+role
// (poster|background). Local-on-disk wins; no external fetch (ADR-0001). A Title
// or role with no artwork → 404.
func handleTitleArtwork(deps Deps, scope access.Scope, titleID, role string) http.HandlerFunc {
	svc := deps.Catalog
	return func(w http.ResponseWriter, r *http.Request) {
		if titleID == "" || role == "" || strings.Contains(role, "/") {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		art, err := svc.Artwork(scope, titleID, role)
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			// A MIRRORED Title has no artwork row here — the sharer's feed carries none
			// (ADR-0056 §5) — so the image is fetched from them on this first request and
			// cached. A local Title with no poster still answers 404.
			if serveRelayArtwork(deps, w, r, scope, relayKindTitle, titleID, role) {
				return
			}
			writeError(w, http.StatusNotFound, codeNotFound, "artwork not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to get artwork", nil)
			return
		}
		serveOpenedArtwork(w, r, func() (*os.File, os.FileInfo, error) {
			return svc.OpenArtworkForTitle(titleID, art.Path)
		})
	}
}

// serveOpenedArtwork streams an artwork file opened through catalog's os.OpenRoot
// containment helper, turning missing or escaping files into a 404 envelope.
func serveOpenedArtwork(w http.ResponseWriter, r *http.Request, open func() (*os.File, os.FileInfo, error)) {
	f, fi, err := open()
	if err != nil {
		writeError(w, http.StatusNotFound, codeNotFound, "artwork not found", nil)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// handleLibrarySubtree dispatches every route under "/libraries/{id}...". It
// runs behind requireAuth (so the identity is attached), then routes by
// sub-resource and applies the right scope per leaf:
//
//   - {id}/titles  GET            → browse (any authenticated User)
//   - {id}/scan    POST           → trigger scan (Admin)
//   - {id}/scan    GET            → scan status (any authenticated User)
//   - {id}         GET            → single Library (scoped)
//   - {id}         PATCH / DELETE → single-Library admin ops (Admin)
//
// Sub-resources are matched first so they aren't shadowed by the single-Library
// handler (which rejects any path containing a "/").
func handleLibrarySubtree(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/libraries/")

		switch {
		case strings.HasSuffix(rest, "/titles"):
			requireMethod(http.MethodGet, requireScope(deps.Access, handleListTitles(deps)))(w, r)
			return
		case strings.HasSuffix(rest, "/export"):
			// The Library Export (ADR-0056 §4): a `remote` User's mirror, or an
			// Admin. requireScope resolves the grant set; the handler does the role
			// check itself, because a Member must get the 404 an unknown route gives
			// rather than the 403 requireAdmin would.
			libID := exportLibraryID(rest)
			if libID == "" {
				notFound(w)
				return
			}
			requireMethod(http.MethodGet,
				requireScope(deps.Access, handleLibraryExport(deps, libID)))(w, r)
			return
		case strings.HasSuffix(rest, "/unmatched"):
			// Admin attention surface: the Unmatched list is Admin-only.
			requireMethod(http.MethodGet, requireAdmin(handleListUnmatched(deps.Catalog)))(w, r)
			return
		case strings.Contains(rest, "/overrides/"):
			// Admin: discard ONE Match override — the action behind an orphaned
			// correction on the Needs-Fixing queue. Matched before the list route
			// below, which is a suffix match and would not see the trailing id.
			_, overrideID, _ := strings.Cut(rest, "/overrides/")
			if overrideID == "" || strings.Contains(overrideID, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodDelete, requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
				handleDeleteOverride(deps.Match, overrideID))))(w, r)
			return
		case strings.HasSuffix(rest, "/overrides"):
			// Admin attention surface: Match overrides (orphans surfaced here).
			requireMethod(http.MethodGet, requireAdmin(handleListOverrides(deps.Match)))(w, r)
			return
		case strings.HasSuffix(rest, "/enrichment-attention"):
			// Admin attention surface: Titles whose Enrichment is unmatched/failed,
			// awaiting a hand-match (distinct from the identity Unmatched bucket).
			requireMethod(http.MethodGet, requireAdmin(handleListEnrichmentAttention(deps.Catalog)))(w, r)
			return
		case strings.HasSuffix(rest, "/show-problems"):
			// Admin: the per-Show unsettled counts behind the queue's collapsed Show
			// rows (file-matcher/07). The client cannot derive these — an explicitly
			// unassigned File is in none of the four lists it already fetches.
			requireMethod(http.MethodGet, requireAdmin(handleListShowProblems(deps.Catalog)))(w, r)
			return
		case strings.HasSuffix(rest, "/needs-review"):
			// Admin attention surface: Movies/Episodes/Tracks/Shows the scanner
			// flagged as an uncertain parse, each resolvable via mark-reviewed (or a
			// Movie fix-match). Server-side so it works for TV/Music too.
			requireMethod(http.MethodGet, requireAdmin(handleListNeedsReview(deps.Catalog)))(w, r)
			return
		case strings.HasSuffix(rest, "/enrichmentCandidates"):
			// Admin: provider search anchored to the LIBRARY, not an item — the only
			// search an Unmatched file (which has no Title) can use.
			requireMethod(http.MethodGet, requireAdmin(
				handleLibraryEnrichmentCandidates(deps.Enrich, deps.providerImages, deps.Catalog)))(w, r)
			return
		case strings.HasSuffix(rest, "/externalPreview"):
			// Admin: the paste-an-id counterpart of the above, same Library anchor.
			requireMethod(http.MethodGet, requireAdmin(
				handleLibraryExternalPreview(deps.Enrich, deps.providerImages, deps.Catalog)))(w, r)
			return
		case strings.HasSuffix(rest, "/fix-match"):
			// Admin identity correction (fix-match), keyed to a folder path. An id-only
			// fix resolves its canonical title/year from the provider (deps.Enrich).
			requireMethod(http.MethodPost, requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
				handleFixMatch(deps.Match, deps.Enrich, deps.Catalog))))(w, r)
			return
		case strings.HasSuffix(rest, "/enrich"):
			// Admin: START a background Enrichment pass over the Library (POST, 202),
			// or read whether one is running (GET). Both Admin-only. The pair mirrors
			// /scan below for the same reason ADR-0051's amendment gives: a pass is
			// started, never awaited, so there has to be somewhere to ask about it.
			switch r.Method {
			case http.MethodPost:
				requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest), handleEnrich(deps)))(w, r)
			case http.MethodGet:
				requireAdmin(handleEnrichStatus(deps))(w, r)
			default:
				w.Header().Set("Allow", "GET, POST")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
			return
		case strings.HasSuffix(rest, "/enrichment-policy"):
			// Admin: read / partially-update the Library's Enrichment policy (ADR-0027).
			switch r.Method {
			case http.MethodGet:
				requireAdmin(handleGetEnrichmentPolicy(deps))(w, r)
			case http.MethodPut:
				requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
					handleUpdateEnrichmentPolicy(deps)))(w, r)
			default:
				w.Header().Set("Allow", "GET, PUT")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
			return
		case strings.HasSuffix(rest, "/marker-detection"):
			// Admin: read / set the Library's Marker detection toggle (ADR-0065 §4),
			// which only a TV Library has.
			switch r.Method {
			case http.MethodGet:
				requireAdmin(handleMarkerDetectionToggle(deps))(w, r)
			case http.MethodPut:
				requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest), handleMarkerDetectionToggle(deps)))(w, r)
			default:
				w.Header().Set("Allow", "GET, PUT")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
			return
		case strings.HasSuffix(rest, "/seek-previews/retry"):
			// Admin: retry the failed Files of the Library's Seek previews (ADR-0070).
			requireMethod(http.MethodPost, requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
				handleRetrySeekPreviews(deps, libraryIDOf(rest)))))(w, r)
			return
		case strings.HasSuffix(rest, "/seek-previews"):
			// Admin: read / set / delete the Library's Seek previews (ADR-0070), which
			// only a local Movie or TV Library has.
			switch r.Method {
			case http.MethodGet, http.MethodPut, http.MethodDelete:
				requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
					handleLibrarySeekPreviews(deps, libraryIDOf(rest))))(w, r)
			default:
				w.Header().Set("Allow", "GET, PUT, DELETE")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
			return
		case strings.HasSuffix(rest, "/scan"):
			switch r.Method {
			case http.MethodPost:
				requireAdmin(requireLocalLibrary(deps, libraryIDOf(rest),
					handleScan(deps.Scanner, deps.ScanStatus, deps.EnrichTrigger, deps.Events, markersAfterScan(deps))))(w, r)
			case http.MethodGet:
				requireScope(deps.Access, handleScanStatus(deps.ScanStatus, deps.Libraries, deps.TitleCounts))(w, r)
			default:
				w.Header().Set("Allow", "GET, POST")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
			return
		default:
			// Single-Library ops: GET /libraries/{id} is any authenticated User,
			// scoped (an ungranted Library is 404); DELETE is Admin-only.
			switch r.Method {
			case http.MethodGet:
				requireScope(deps.Access, handleGetLibrary(deps))(w, r)
			case http.MethodPatch:
				// PATCH is NOT guarded wholesale: a linked Library may still be renamed
				// (ADR-0056 §1). The handler refuses the half of the body that would
				// give a mirror root folders.
				requireAdmin(handleUpdateLibrary(deps))(w, r)
			case http.MethodDelete:
				// DELETE is refused on a mirror: unlinking is the only thing that
				// removes what came over a Link (ADR-0056 §6), and it removes the Link
				// too. Deleting the shelf alone would leave a Link syncing into nothing.
				requireAdmin(requireLocalLibrary(deps, rest, handleDeleteLibrary(deps.Library)))(w, r)
			default:
				w.Header().Set("Allow", "GET, PATCH, DELETE")
				writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
					"method not allowed", nil)
			}
		}
	}
}

// parseSort maps the sort= param to a catalog.Sort, defaulting to by-title.
// Recognized: "title" (default), "dateAdded" / "addedAt".
func parseSort(s string) catalog.Sort {
	switch s {
	case "dateAdded", "addedAt", "-addedAt", "recent":
		return catalog.SortDateAdded
	default:
		return catalog.SortTitle
	}
}

// applyBrowseFilters reads filter[studio|network|decade|person] into in. A
// decade that is not a positive multiple of 10 writes 400 bad_request and
// returns false.
func applyBrowseFilters(w http.ResponseWriter, q url.Values, in *catalog.ListInput) bool {
	in.Studio = q.Get("filter[studio]")
	in.Network = q.Get("filter[network]")
	in.Person = q.Get("filter[person]")
	if d := q.Get("filter[decade]"); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 || n%10 != 0 {
			writeError(w, http.StatusBadRequest, codeBadRequest, "filter[decade] must be a year that is a multiple of 10", nil)
			return false
		}
		in.Decade = n
	}
	return true
}

// parseLimit parses the limit= param; 0 (defaulted/clamped by the service) on
// absence or garbage.
func parseLimit(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// pathParam extracts the {id} from a path of the form prefix + id + suffix,
// returning "" if it doesn't match exactly (no extra segments). Used for the
// nested /libraries/{id}/scan and /libraries/{id}/titles routes.
func pathParam(path, prefix, suffix string) string {
	rest := strings.TrimPrefix(path, prefix)
	id := strings.TrimSuffix(rest, suffix)
	if id == rest || id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

// titleRecordSource is the namespace of the record a Title resolves against: the
// record row its enrichment_id_namespace names, "" when it has none (unmatched).
func titleRecordSource(t store.Title) string {
	if t.RecordNamespace == "" || t.RecordID(t.RecordNamespace) == "" {
		return ""
	}
	return t.RecordNamespace
}

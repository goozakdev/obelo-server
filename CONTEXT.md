# Obelo

A fully self-hosted media server that organizes a household's video and music collection, presents it through a management web app, and streams it to connecting client apps. See [ADR-0001](./docs/adr/0001-fully-self-hosted-no-vendor-dependency.md) for the self-hosting posture.

## Language

**Library**:
A top-level collection of media of a single kind (e.g. a Movie library, a TV library, a Music library). Backed by one or more root folders on disk (multiple roots merge into one logical library); each folder is owned by exactly one Library, and a Library holds exactly one media kind. A server has many libraries.
_Avoid_: Collection (means something else — see Collection), Section.

**Media kind**:
The category a library holds: Movie, TV, or Music in v1. Photos is a planned future kind.
_Avoid_: Type, Format.

### Movie kind
**Movie**: A single film. The playable unit.

### TV kind
**Show** → **Season** → **Episode**. The Episode is the playable unit.
_Avoid_: Series (use Show).

### Music kind
**Artist** → **Album** → **Track**. The Track is the playable unit.
_Avoid_: Song (use Track).

## Organization

**Collection**:
An Admin-curated, unordered grouping of Titles for browsing/discovery (e.g. "A24 Films"), shared across Users subject to their library access and rating ceiling. Its membership is either manual (hand-picked) or a rule (see Smart Collection).
_Avoid_: Playlist (that's ordered + personal), Group, Tag.

**Smart Collection**:
A Collection whose membership is a rule over Titles' metadata rather than a hand-picked list, so it changes as the catalog changes. Admin-owned and shared exactly like a manual Collection. A personal, rule-driven list owned by a User is not one.
_Avoid_: Smart list, Rule-based collection, Dynamic collection, Smart playlist.

**Playlist**:
A User-owned, ordered list of Titles of a single media kind, for sequential playback. Manual in v1. A Playlist can be loaded *into* the Queue (the ephemeral, in-session playback list) — but the two are distinct: a Playlist is the saved, owned, persisted list a Queue can be built from.
_Avoid_: Collection.

**Favorite**:
A User's private mark on a music Album or Track, toggled by a heart. Not a Playlist: it has no order the User sets and is not a queue source — the list is newest-favorited first, Albums and Tracks mixed. Favoriting an Album does not favorite its Tracks. A Favorite is hidden, not deleted, while its Library is outside the User's access.
_Avoid_: Like, Star, Bookmark.

## Physical / logical split

**Title**:
The logical media entity a user browses and selects to play. A Movie, an Episode, and a Track are each a Title. Carries descriptive metadata (name, artwork, cast).
_Avoid_: Item, Media (too vague).

**Edition**:
A specific version of a Title at a given quality or cut (e.g. "1080p", "4K", "Director's Cut"). A Title has one or more Editions; the player picks one to play. Not to be confused with an Album's **Chosen edition** below, which is a MusicBrainz *release* and decorates rather than identifies.
_Avoid_: Version, Media (Plex's term — we don't use it).

**Chosen edition**:
The exact MusicBrainz **release** — one pressing of an Album's release-group: the original, the remaster, the deluxe with three bonus tracks — that an Admin named for that Album ([ADR-0052](./docs/adr/0052-a-chosen-edition-is-part-of-the-record-and-it-licenses-position.md)). It is part of the enrichment RECORD, beside the release-group, and it is **decoration, never identity**: an Album still IS its release-group ([ADR-0038](./docs/adr/0038-album-identity-release-group-wins.md)), so switching editions re-keys nothing and costs no watch state. It selects which track list names the Album's Tracks — chosen release, then the release the files' tags name, then the system's best fit by track count — and, uniquely, a CHOSEN one licenses mapping a Track by its position alone, because the ordering is then a human's assertion rather than our guess about a stranger's numbering. Chosen in the Album's Fix info (or on its Needs-Fixing row) from the release-group's own list of editions, or by pasting a MusicBrainz `/release/` URL; a search hit or a `/release-group/` URL names a less specific thing and clears it.
_Avoid_: calling it the Album's "release" without qualification (an Album has exactly one release-group and many releases), or reading a stored edition as one that APPLIES — a pin outside the Album's current release-group is ignored.

**File**:
One physical file on disk. An Edition has one or more Files (more than one only for multi-part media, e.g. CD1/CD2). Carries technical attributes: container, codecs, resolution, bitrate, duration. An Edition plays its Files back-to-back only when every one of them is NUMBERED — by a part suffix on disk, or by the order an Admin gave them in the file matcher; more than one File without that is Ambiguous, not multi-part.
_Avoid_: Part, Asset.

**Stream**:
An elementary media stream inside a File's container — a video, audio, or subtitle Stream (FFmpeg's sense). A File has one or more. The audio Stream is itself the client-facing selectable unit a viewer picks in the player's Audio menu — deliberately *not* a coined compound like the Subtitle track, because embedded Streams are its only source; coin "Audio track" only if a second source (external dubs, commentary files) ever appears. Selecting a non-default audio Stream, or an image-based subtitle Stream, may escalate the playback tier. Symmetrically, when a File carries **more than one video Stream** (e.g. a black-and-white and a colour cut, or the same picture at two bitrates, sharing one set of audio Streams), the video Stream is likewise a client-facing selectable unit — picked in the player's Video menu, labelled by its embedded track title and falling back to resolution/bitrate. Same rule as audio: no coined "Video track" while embedded Streams are its only source (that noun is reserved for if a second source — e.g. a sibling video File — ever arrives). Unlike audio, a video Stream has no in-band switch: selecting a non-default one restarts the playback session (there is no user-selectable video rendition in HLS). Distinct from the music Track.
_Avoid_: Track (reserved for music), Audio track (no such concept — it's just the audio Stream), Video track (likewise — it's just the video Stream), Channel.

**Sidecar subtitle**:
A subtitle stored as a separate file next to the media, discovered by naming convention (`Movie.en.srt`). One of the three sources of a Subtitle track. Text-based sidecars are delivered as selectable tracks (SRT→WebVTT); image-based subtitles (whether sidecar or embedded Stream) are burned in during transcode.
_Avoid_: External sub.

**Subtitle track**:
The client-facing, selectable subtitle a viewer turns on for a Title — the union of three **sources**: an embedded subtitle Stream, a Sidecar subtitle, and a Fetched subtitle (downloaded from a provider). Always source-tagged, because the source decides delivery ([ADR-0020](./docs/adr/0020-subtitle-delivery-in-band-hls-out-of-band-track-image-burn-in.md)): text tracks (embedded text, text sidecars, fetched) are selectable and switch instantly — served as WebVTT, or in their original format (ASS styling intact) to a client whose Capability profile declares support ([ADR-0033](./docs/adr/0033-original-format-subtitle-delivery-negotiated-by-capability.md)); image tracks (embedded PGS/VOBSUB) burn in on explicit selection and escalate the playback tier. Distinct from the embedded Stream (one possible source) — a Subtitle track may have no Stream at all.
_Avoid_: Track (bare — reserved for the music Track; this concept is always the two-word compound), Caption, Sub.

**Fetched subtitle**:
A Subtitle track sourced by downloading from an external provider (OpenSubtitles in v1) for a Title that lacks one in the wanted language. Matched to the file by content hash (moviehash), then `imdb_id`, then filename; cached identity-keyed on the filesystem like artwork and never written into library folders ([ADR-0021](./docs/adr/0021-external-subtitle-fetching-mirrors-enrichment.md)). The third source of a Subtitle track, alongside the embedded Stream and the Sidecar subtitle; a local source outranks it at serve time.
_Avoid_: Downloaded sub, OpenSubtitles sub (provider-specific).

## Ingestion

**Scanner**:
The process that walks a library's folders and derives Titles, Editions, Files, and Streams from local on-disk information — the path for video, embedded tags for music — which is the authority for identity (see [ADR-0002](./docs/adr/0002-naming-convention-is-identity-authority.md)). Runs incrementally; triggered manually, on a schedule, or by best-effort filesystem watching ([ADR-0008](./docs/adr/0008-incremental-scan-soft-delete-missing-files.md)).
_Avoid_: Indexer, Crawler.

**Targeted scan**:
A Scanner run restricted to the folders of a single browsable entity — triggered from that entity's detail page (Movie, Show, Album, Artist) to reflect local changes to just that entity without re-walking the whole Library ([ADR-0030](./docs/adr/0030-targeted-scan-scope-from-existing-file-folders.md)). Its scope is the set of folders currently holding the entity's Files (a Movie's folder or bare file, a Show's folder, the parent folders of an Album's or Artist's Tracks). Within that scope it behaves exactly like a full scan — same identity derivation ([ADR-0002](./docs/adr/0002-naming-convention-is-identity-authority.md)), Match-override preservation, and soft-delete of Missing Files ([ADR-0008](./docs/adr/0008-incremental-scan-soft-delete-missing-files.md)) — only narrower and per-folder: a File gone from a folder the scan did reach is marked Missing (and a Title whose Files are all Missing is hidden), while a folder it cannot reach is left untouched rather than assumed empty ([ADR-0031](./docs/adr/0031-targeted-scan-per-folder-soft-delete-and-shared-lock.md)). Because the scope names each folder, a shared folder is walked whole, so a Targeted scan launched from one entity can legitimately file media belonging to a sibling entity in the same folder. Does not discover folder renames, moves, or new folders (a full scan's job), and auto-enriches only the Titles it touched.
_Avoid_: Title scan (the scope is a browsable entity, which for a Show or Artist spans many Titles, not one), Rescan, Quick scan, Partial scan.

**Missing**:
The state of a File (or a Title with all Files absent) that is no longer on disk. Soft state, not deletion — it can return, and watch state survives it.
_Avoid_: Deleted, Removed, Orphaned.

**Enrichment**:
The separate, optional step that fetches descriptive metadata (artwork, descriptions, cast) from external Metadata providers to decorate a Title. Never affects identity; degrades gracefully when offline. Provider selection is server-wide by default but overridable per Library through its Enrichment policy ([ADR-0027](./docs/adr/0027-per-library-enrichment-policy-sparse-override.md)). A lookup that **could not be made** — an unreachable host, a 5xx, a rate-limit — is not an answer about the item and does not settle it: the item keeps its metadata and is re-tried on a lengthening backoff, reaching the Admin's attention list only once the trouble has outlived every timescale a blip plausibly lasts ([ADR-0048](./docs/adr/0048-a-transient-enrichment-failure-is-retried-not-parked.md)).
Where a file's tags already name the provider record — a MusicBrainz recording, release-group or artist MBID written by a tagger — Enrichment resolves **by that id** rather than by searching for the name ([ADR-0049](./docs/adr/0049-tagged-music-resolves-by-lookup-not-search.md)): exact, cheaper, and independent of the search service that a text query depends on. The id a file asserts is decoration only, never identity, and an Admin's Enrichment override outranks it.
_Avoid_: reading `enrichment_status = 'failed'` as "needs a human" — that is only true when no retry is scheduled.
_Avoid_: Matching (that's identity), Agent.

**Enrichment pass**:
One run of Enrichment over a Library's items, in a mode that decides which of them it visits (`new`, `full`, `recheck`, `missing`). A pass is **started, never awaited**: whoever asks for one — an Admin's button, the automatic trigger after a scan, the safety-net sweep, a policy change — hands it to the server's background worker and is answered immediately; it then follows the pass on the `enrichProgress` event stream, or by asking whether one is running. Passes over the same Library are serialized, and a second request while one is in flight is told so rather than queueing a duplicate.
This is not an implementation detail. A recheck of a real library is a fifteen-minute job, and while the endpoint held the request open for it the first operator to press the button in a browser reloaded the page, cancelled the request, and killed their own pass — with nothing on any of 724 rows to show it had ever run ([ADR-0051](./docs/adr/0051-a-settled-non-answer-is-re-asked-when-the-question-changes.md)). **A job measured in minutes is never tied to the lifetime of the request that asked for it.** Whether a pass is running is remembered only in memory, and deliberately: a page reload must rejoin a pass, but a restart genuinely killed it and must say so.
_Avoid_: "the enrich request" (it is not one), treating a started pass as a finished one.

**Ambiguous**:
State of a Title whose Files collide: two or more parsed to the same Edition identity and are not parts, so the naming convention refuses to guess which is the real one. Both Files are kept and the Title stays browsable, but only the FIRST of them plays until an Admin settles it — joining unrelated Files would play one work and then another as a single timeline. Surfaced in the Needs-Fixing queue, which names the colliding Files; an ambiguous Episode is settled in the file matcher, a Movie by renaming on disk. Distinct from Needs-review, which is an uncertain parse the Admin can simply confirm — an Ambiguous Title cannot be dismissed, because the conflict is real.
_Avoid_: Duplicate, Conflict.

**Needs-review**:
State of a Title or Show filed from a partial best-effort parse (e.g. a movie with no year, or a TV episode with non-SxxExx numbering). Browsable, but surfaced in the Admin's Needs-Fixing queue for confirmation. The Admin resolves an entry by dismissing it (mark reviewed — confirms the parse is fine; sticky across rescans) or, where a folder override can anchor (Movie, Show, Track), correcting its identity via a folder-keyed fix-match chosen from a provider search.
_Avoid_: Pending, Unconfirmed.

**Unmatched**:
A recognized media File from which no minimal identity could be extracted. Listed for the Admin to match manually; not a browsable Title and never auto-guessed. Distinct from Missing (which is about absence from disk) and from Unreadable (which is about the bytes, not the name). Within a work the Scanner *did* identify — a Show whose folder parsed but one of whose files carries no episode token — an Unmatched File is simply Unassigned, and is matched by giving it a Placement rather than by naming a work.
_Avoid_: Unidentified, Unknown.

**Unreadable**:
A recognized media File whose NAME parsed and whose BYTES ffprobe refused — truncated, corrupt, or not the container its extension claims. It shares the Unmatched list (both end on disk and in no Title) and is a distinct **kind** on it, because the two have opposite fixes: an Unmatched File is resolved by *naming the work*, an Unreadable one only by *replacing the file*. Nothing may offer it an identity correction — the server withholds the fix-match anchor for exactly that reason ([ADR-0047](./docs/adr/0047-an-unreadable-file-is-its-own-attention-kind.md)). Its trap is that everything else about it looks right: the filename numbers it, so the file matcher shows it correctly placed on its Slot while no Title exists behind it, which is why both that screen and the queue name it explicitly. An Admin who does not want to replace it settles it by ignoring it, which is a decision like any other. It is **not counted as seen by a scan** — a File the server cannot serve is soft-deleted like any other it cannot serve, which is what stops it from holding a dead Title, and a whole re-identified Show, visible in the grid forever. Distinct from Missing (absent from disk) and Unmatched (present, readable, unnamed).
_Avoid_: Corrupt (says why, not what), Broken, Bad file.

**Locked field**:
A descriptive field an Admin has edited by hand. Re-enrichment refreshes only unlocked fields and never overwrites a locked one; a lock is releasable back to auto.
_Avoid_: Pinned, Override (override means identity, below).

**Match override**:
An Admin's identity correction — fix-match, merge, or split — that overrules the convention-derived guess and persists across rescans (so the next scan doesn't undo it). Comes with one of two anchors, which decide what it corrects: **folder-anchored** names the work a folder holds (a Movie, a Show, an Album), and **file-anchored** names one File's Placement within a work already identified. Both are replayed by the Scanner at resolve time, and both are surfaced rather than dropped when their anchor disappears from disk (see Orphaned correction).
_Avoid_: Remap, Manual match.

**Enrichment override**:
An Admin's correction of *which external provider record* an entity is enriched from, overruling enrichment's automatic match — without changing identity or watch state. The common "edit item" correction: the item is filed correctly but was decorated from the wrong record (wrong poster, wrong overview), so the Admin re-points it at the right one and it re-enriches. The identity sibling of Match override; the two are distinct operations with different blast radii (see [ADR-0002](./docs/adr/0002-naming-convention-is-identity-authority.md), [ADR-0014](./docs/adr/0014-watch-state-keyed-to-parsed-identity.md)). Operates on one entity's matched record; contrast the per-Library Enrichment policy, which selects *providers*, not records. **Outranks the id local naming asserts** — an embedded `{tmdb-12345}` decides identity, never decoration, so an override survives every later scan and is stored in its own column rather than the identity one ([ADR-0045](./docs/adr/0045-enrichment-record-is-its-own-column.md)). Each override records **whose** choice it is — chosen on the item itself, or cascaded onto it by a parent ([ADR-0046](./docs/adr/0046-a-cascaded-record-is-the-parents-choice.md)) — because only the first outranks a Cascade. An Admin who means the *file* is wrong uses Wrong item instead.
_Avoid_: Match (reserved for identity), enrichment match (the old code name), Enrichment policy (that's the per-Library provider layer).

**Episode pin**:
The Slot-shaped Enrichment override: *which provider episode record* decorates a Slot, chosen by the Admin instead of taken from the Show's own series at that Slot's position. Needed only when the record is somewhere else — the standard case being a run of episodes the provider counts in a re-numbered continuation series, where borrowing the foreign numbering would collide with the Show's own ([ADR-0044](./docs/adr/0044-file-anchored-placement-override-replayed-by-the-scanner.md)). The pin redirects **the lookup only**: the Slot keeps its position, so the Episode keeps its place in the library, its identity_key and every User's watch state ([ADR-0014](./docs/adr/0014-watch-state-keyed-to-parsed-identity.md)); it simply gains the right title, overview and still. Distinct from Placement, which decides *where the file sits*; the pin decides only *what decorates it*.
_Avoid_: Episode remap, Renumber (a pin never moves a file — that's Placement), Episode match override.

**Slot**:
One numbered position within a browsable parent that a File can fill: `S06E05` in a Show, or disc 1 track 4 in an Album. Has two independent halves — its **position**, which is always the local library's own numbering, and its **record**, the provider episode/track that decorates it (by default the parent's own series/release at that position; repointable via an Episode pin). A Slot with no File is real but invisible: it appears in the matcher and never in browse.
_Avoid_: Episode number (that's half of a position), Track number, Placeholder.

**Placement**:
Which Slot(s) a File fills, and in what order when several Files share one. Derived from local information by default (ADR-0002) — the `SxxExx` token, the embedded disc/track tags — and correctable by the Admin as a file-anchored Match override. Placement is the axis every irregular arrangement moves along: several Files on one Slot become a multi-part Edition, one File across several Slots becomes co-File sibling Titles, and a File on no Slot is unassigned. Placement decides *where a File sits*, never what decorates it (that's the Episode pin) and never anything on disk — nothing is renamed, moved or deleted, ever.
_Avoid_: Assignment (overloaded), Mapping, Sort order, Renumbering.

**Unassigned**:
The state of a recognized media File with no Placement — known to the server, listed in the matcher, and part of no Title, so invisible in browse. Reached two ways: the Scanner could not number the File and no one has said where it goes (see Unmatched), or the Admin deliberately took it off its Slot, which is a decision in its own right and is recorded as one — otherwise the next scan would simply re-derive the Placement from the filename. Undecided, not settled: an unassigned File keeps its parent in the Needs-Fixing queue until it is placed or ignored.
_Avoid_: Orphan (that's a correction whose anchor is gone), Unplaced.

**Ignored file**:
A File the Admin has deliberately excluded — a sample, a stray rip, anything that corresponds to no Slot. Invisible in browse, absent from the Needs-Fixing queue, and skipped by every future scan, so ignoring is how an unassigned File becomes settled. Recoverable at any time and never destructive: the file stays exactly where it is on disk.
_Avoid_: Deleted, Excluded file, Hidden (hidden is the derived all-Files-Missing state).

**Orphaned correction**:
A Match override whose anchor no longer exists on disk — the folder was renamed, or the file a Placement was keyed to is gone. Never silently dropped: it is promoted into the Needs-Fixing queue as a problem in its own right, because a correction pointing at nothing is broken rather than done.
_Avoid_: Stale override, Dangling match.

**Edit item**:
The Admin affordance for correcting a browsable item, exposing three separated actions ([ADR-0019](./docs/adr/0019-item-editing-preserves-local-identity.md)): **Fix info** (search a provider for the right record → Enrichment override; the common case), **Wrong item** (the file is a genuinely different work → Match override, Movie/Show only, resets watch state and clears Locked fields), and **Fix label** (hand-edit fields or pick an image → Locked field, per-item). The admin's choice of action, not inference, decides whether identity changes.
_Avoid_: Match editor, Metadata editor (too narrow — it also corrects identity).

**Cascade**:
Applying a Fix-info or Wrong-item correction to a parent's children as well ("apply to children" — opt-in). Album→tracks and Show→episodes map positionally; Artist→albums map by title, then recurse into tracks. Best-effort: a child's own Enrichment override or Locked field wins, and children that don't line up are surfaced in the Needs-Fixing queue, never silently changed. **"Its own" means chosen *on that child*** — a record a Cascade itself wrote is the *parent's* choice held by the child, so it follows the parent and the next Cascade re-applies over it ([ADR-0046](./docs/adr/0046-a-cascaded-record-is-the-parents-choice.md)); it stays durable against enrichment passes and rescans all the same, which is what "durable per-child override" ever meant. Repeatable by design: correcting the same parent twice corrects its children twice.
_Avoid_: Propagate, Recurse.

## Metadata providers

**Metadata provider**:
An external public source of descriptive metadata (artwork, descriptions, cast) used by Enrichment — never identity. Each is registered for one or more media kinds and is either a Full provider or an Artwork-only provider. Enabled and credentialed server-wide.
_Avoid_: Agent (Plex/Kodi's term), Source (reserved for Artwork source), Scraper.

**Full provider**:
A Metadata provider that supplies complete descriptive records — titles, overviews, cast, dates, artwork — and is therefore eligible to lead a Library's Enrichment as its Authoritative provider (TMDB, OMDb, TheTVDB, MusicBrainz, AniDB).
_Avoid_: Full source (collides with Artwork source).

**Artwork-only provider**:
A Metadata provider that supplies only images, so it can never lead — only ever act as a Supplement (fanart.tv, TheAudioDB). Cover Art Archive is not one: it is the cover-art host the MusicBrainz provider reads, not a provider of its own.
_Avoid_: Art source, Image provider.

**External-id namespace**:
The id space an external id belongs to — `tmdb`, `imdb`, `musicbrainz`, `thetvdb`, `anidb`, or a third-party source's own — as distinct from the Plugin that reads it: IMDb ids have no plugin of their own and are read by OMDb; MusicBrainz ids are read by fanart.tv and TheAudioDB too. A record's `Source` names its id's namespace, a source's namespace is its plugin id, and every id the host holds is keyed by one ([ADR-0060](./docs/adr/0060-a-record-id-is-namespaced-and-a-pin-holds-only-a-decision.md)). An entity's record **pins** it to its namespace's provider only when the record is a decision — chosen, cascaded, or asserted by the folder — never merely because a pass once resolved it there.
_Avoid_: Source id (ambiguous with the Plugin id), provider id.

**Authoritative provider**:
The single Full provider that leads a Library's Enrichment, supplying the canonical record the Supplements fill around. A per-Library choice that inherits a global default per media kind (TMDB for video, MusicBrainz for music) and can be repointed through the Library's Enrichment policy. When enrichment is on it always runs — even if that provider is disabled for general use — as long as it is usable (credentialed). Constrained to Full providers of the Library's kind ([ADR-0027](./docs/adr/0027-per-library-enrichment-policy-sparse-override.md)).
_Avoid_: Primary, Master, Agent.

**Supplement**:
A Metadata provider that only fills descriptive fields the Authoritative provider left empty, never overriding it — every enabled provider that isn't the Authoritative provider, Artwork-only providers included. Runs fill-only, in registration order, through one rule shared by the video and music chains; an Overview the Authoritative provider declares synthesized (MusicBrainz's artist blurb) counts as empty. For music it is the providers declaring the supplement role or Artwork-only; an authoritative Full music provider leads or stays out ([ADR-0061](./docs/adr/0061-the-music-chain-composes-every-music-supplement.md)).
_Avoid_: Fallback, Secondary, Scraper.

**Enrichment policy**:
A Library's sparse set of overrides to the server-wide enrichment configuration — whether to enrich at all, the metadata language, the Library's Authoritative provider, and per-provider enable/disable. Empty by default: unset keys inherit the global configuration live, and each override is an independent, surviving delta ([ADR-0027](./docs/adr/0027-per-library-enrichment-policy-sparse-override.md)). Distinct from the per-item Enrichment override, which repoints a single entity's matched record.
_Avoid_: Provider override (too narrow — it also carries language and on/off), Provider profile, Enrichment override (that's the per-item record correction).

**Enrichment reason**:
Why a **settled** Enrichment failure settled, recorded on the item as one of a small closed set — `album-unmatched`, `not-in-tracklist`, `tag-id-unresolved`, `search-no-match`, `search-rejected` ([ADR-0050](./docs/adr/0050-an-album-resolves-its-own-tracks.md)). The status says the item is stuck and the retry schedule says whether the server is coming back for it; only the reason says what the **Admin** should do, and after ADR-0050 a Track reaches the Needs-Fixing queue four genuinely different ways wanting four different actions — fix the Album, fix the Album's *release*, fix the file's tags, or pick a recording by hand. A closed set rather than free text so the copy lives in the client with the rest of the copy and no failure path can invent a category nothing renders; a blank or unrecognized value renders the generic sentence, so an un-rescanned library and any future value both degrade to what the screen said before. Written on **every** settled outcome and cleared on a match — a reason that outlives the failure it described is worse than none, because the row then confidently explains a problem that no longer exists. A transient failure carries none: an outage is in-flight work, not a diagnosis ([ADR-0048](./docs/adr/0048-a-transient-enrichment-failure-is-retried-not-parked.md)).
_Avoid_: Error message (it is a key, not a sentence), Failure code, Enrichment status (that's what happened, not what to do about it).

## Artwork

**Artwork role**:
The slot an image fills for an entity: **Poster**, **Background**, and **Logo** (the transparent title-treatment/wordmark art TMDB serves) for a Movie or Show, **Artist photo** for an Artist, **Album cover** for an Album. An entity has one image per role at a time (the one shown). The role is the axis the Edit-item artwork tabs and the provider candidate lists are keyed on.
_Avoid_: Backdrop (use Background), Fanart, Thumb, Clearlogo (use Logo).

**Artwork source**:
The provenance of the image filling a role — one of three: **Local** (a file in the library folder, discovered by the Scanner), **Fetched** (auto-downloaded during Enrichment, including a provider image an Admin picks — stored Fetched-and-Locked), or **Uploaded** (see below). When a role has images from more than one source, serve precedence is **Uploaded > Local > Fetched** ([ADR-0026](./docs/adr/0026-user-uploaded-artwork-upload-is-select-top-precedence.md)): an Admin's Upload is the deliberate "show exactly this" choice and outranks even Local folder art, while a picked provider image is Fetched and so still loses to Local like any fetched image.
_Avoid_: Origin, Provider (a provider is one supplier of Fetched candidates, not the source axis).

**Artwork candidate**:
One selectable image offered for a role, shown as a thumbnail in an artwork tab. Provider candidates are queried **live** from the metadata providers each time the tab opens (TMDB posters/backdrops, MusicBrainz covers — served from the Cover Art Archive, its second host — fanart.tv/TheAudioDB artist photos) and are never persisted; only the image an Admin selects is stored. Distinct from the resolved Artwork (the single image actually serving the role).
_Avoid_: Option, Variant.

**Uploaded artwork**:
An image an Admin supplies through an artwork tab (drag-drop or Browse) instead of choosing a provider candidate ([ADR-0026](./docs/adr/0026-user-uploaded-artwork-upload-is-select-top-precedence.md)). Uploading **is** selecting — it applies immediately: the image is stored in the identity-keyed artwork cache (never in the library folder), fills the role, and Locks it, winning over every other Artwork source. Releasing the artwork Lock deletes the Uploaded image and reverts the role to auto (Fetched/Local). Admin-only.
_Avoid_: Custom art, Manual image (a picked provider image is also manual).

## Users & access

**User**:
A person — or, since [ADR-0054](./docs/adr/0054-a-linked-server-is-a-user-with-the-remote-role.md), a linked Server — with credentials on this Server (stored locally per [ADR-0001](./docs/adr/0001-fully-self-hosted-no-vendor-dependency.md)). Has one role; a person has their own private watch state, a linked Server has none.
_Avoid_: Account, Profile.

**Admin**:
A User role that can manage libraries, trigger scans, change settings, and create/remove Users.

**Member**:
A User role that can only browse and play, limited to the libraries granted to them and within their content-rating ceiling. May additionally trigger an on-demand subtitle fetch, which spends the shared provider quota ([ADR-0021](./docs/adr/0021-external-subtitle-fetching-mirrors-enrichment.md)) — the one outward, cost-bearing action a Member has.

**Remote**:
The User role a *linked Server* holds on this one ([ADR-0054](./docs/adr/0054-a-linked-server-is-a-user-with-the-remote-role.md)): granted libraries, a Rating ceiling and a Playback ceiling exactly like a Member, and otherwise nothing a person has — no password (its only credential is the token an Invite leaves behind), no place in the roster, no watch state, and no way to become another role. Its username is the label the sharing Admin chose ("Brandon's server"). Created `remote` and dies `remote`: a role change either way is refused, and a password login is refused for the role on the *same* path an unknown username takes, so the role is not enumerable from timing. It is granted **nothing** at creation — "all libraries by default" is a friendly default inside a household and a disclosure of the whole collection to a machine in someone else's. On the Admin Users page it carries its Device's last-seen, which is the one thing that distinguishes a linked Server from one that was never linked. What the sharer sees in a session list is this User, never a person behind it. A Library this Server itself received over a Link can never be granted to it — the grant is refused and the role's resolved Scope subtracts one anyway: sharing does not travel, even past the API.
_Avoid_: Peer (that is any other Server, seen from here), Guest (implies a person), Federated user / Service account (borrowed vocabularies with the wrong shape), Share (a verb, not the thing that holds the grant).

**Local password**:
A password a User holds on this Server itself. A User who has one is exempt from every Group mapping and can sign in with the network and every Sign-in provider down; the Server never lets the last Admin with one disappear ([ADR-0063](./docs/adr/0063-a-sign-in-provider-proves-who-someone-is-and-the-server-decides-what-that-is-worth.md)).
_Avoid_: Local account (the User is the account either way), Break-glass account (one use of it, not what it is).

**External identity**:
A Sign-in provider's own stable id for a person, held by exactly one User and keyed by that Plugin and that id — never by username. A User may hold several, and a Local password besides. One seen for the first time becomes a new Member granted nothing; an existing User gains one only by attaching it while signed in as themselves ([ADR-0063](./docs/adr/0063-a-sign-in-provider-proves-who-someone-is-and-the-server-decides-what-that-is-worth.md)).
_Avoid_: Linked account / Linked identity (a Link is a Server-to-Server thing), SSO account, Subject (the protocol's word).

**Group mapping**:
An Admin's rule from a Sign-in provider's groups to a role and library grants, re-applied whenever the Server re-checks an External identity. It governs only Users without a Local password ([ADR-0063](./docs/adr/0063-a-sign-in-provider-proves-who-someone-is-and-the-server-decides-what-that-is-worth.md)).
_Avoid_: Role sync, Claim mapping.

**Watch state**:
Per-(User, Title) playback data: resume position, watched/unwatched, when the Title was last *played*, personal rating, the Remembered audio, and the Remembered video. Belongs to the User, never to the Title. "Last played" is deliberately distinct from "last touched": a manual mark-watched changes watched/unwatched but does **not** count as playing, so it never moves the played recency the Up Next anchor reads ([ADR-0028](./docs/adr/0028-up-next-anchors-on-most-recently-played.md)).
_Avoid_: Progress, History (history is a future, separate concept).

**Remembered audio**:
A User's explicit audio Stream pick for a Title, stored in Watch state and reapplied on the next play. Keyed to what the pick *means* (language plus distinguishing traits like a commentary label), not to a stream index, so it survives file replacement and Edition switches and degrades gracefully to the default when no match exists ([ADR-0023](./docs/adr/0023-per-user-audio-memory-two-level-language-keyed.md)). Two-level: an Episode's pick also bubbles up as the Show's remembered audio for Episodes without their own pick. Outranks the client-sent preferred audio language. Subtitle choice, by contrast, has no memory in v1.
_Avoid_: Audio preference (that's the client-sent language hint), Last audio.

**Remembered video**:
A User's explicit video Stream pick for a Title, stored in Watch state and reapplied on the next play — the direct mirror of the Remembered audio for the video Stream, applying only to Titles whose File carries more than one selectable video Stream (e.g. Spider Noir's black-and-white vs colour cut). Keyed to what the pick *means* — the video Stream's title tag, falling back to its resolution/bitrate — never to a stream index, so it survives re-rips and remuxes. Two-level like the Remembered audio: an Episode's pick bubbles up as the Show's remembered video for Episodes without their own pick, so a per-Show style choice sticks across a season. It selects *which* video content plays; the Capability profile still governs how it is delivered (a remembered pick never forces the wrong content, only the chosen one). Resolution order: Title's remembered video → Show's remembered video → the default video Stream (capability-then-quality heuristic, as for Editions) → default disposition → first. Unlike the Remembered audio it has no client-sent hint to outrank (there is no preferred-video signal). Subtitle choice still has no memory in v1.
_Avoid_: Video preference (no such client hint exists), Last video, Quality preference.

**Watched threshold**:
Core server constant: crossing ~90% played marks a Title watched (removing it from Continue Watching and advancing TV Up Next); below a ~2% floor it counts as not started. A File whose Credits Marker starts at or past its halfway point is watched at that Marker instead ([ADR-0065](./docs/adr/0065-markers-are-local-detected-or-fetched-and-detection-is-a-core-feature.md)). Not per-User configurable in v1.
_Avoid_: Completed.

**Continue Watching / Up Next / Recently Added**:
Per-User computed views (not stored entities), filtered by the User's library access and rating ceiling. Continue Watching = Titles between the 2% floor and 90% ceiling; Up Next = a Show's **resume point**; Recently Added = Titles with Files added recently. Each is a Home row.
_Avoid_: On Deck (Plex's term).

**Home row**:
One named, ordered list of Titles on a User's Home, filtered by that User's library access and rating ceiling. Continue Watching, Up Next, Recently Added, My List and every Discovery row are Home rows. Home's order is fixed: Continue Watching, Up Next, a Discovery row, My List, a Discovery row, Recently Added, then the remaining Discovery rows; only which Discovery rows fill those places changes day to day. An empty Home row is not shown.
_Avoid_: Shelf, Hub (Plex's term), Online row (that's on an Online source's page, never Home).

**My List**:
The Home row showing a User's Watchlist.
_Avoid_: Watchlist row.

**Discovery row**:
A Home row the Server synthesizes from catalog metadata — one Row source value, one media kind (e.g. "Comedy Movies", "From A24", "80s Shows", "Starring Tom Hanks"). Not stored and not a Collection. Chosen per User per day (the Server's local day), so Home holds still through the day and changes overnight; only values with enough Titles visible to that User qualify, a Home shows a bounded number of them, and two from the same Row source are never adjacent. A TV Discovery row lists Shows, never Episodes. Within it, Titles the User has not watched come first, then watched ones, each group in that day's order. Music has none.
_Avoid_: Genre row (genre is one Row source), Smart Collection (that's stored and Admin-owned), Recommendation.

**Row source**:
The metadata dimension a Discovery row is drawn from: Genre, Studio (Movies), Network (Shows), Decade, or Actor. A Title can carry several Studios or Networks and belongs to each one's row. An Actor counts only where they are among a Title's top five billed cast (a Show's own cast, never an Episode's guests).
_Avoid_: Row type, Category.

**Up Next (resume point)**:
A started Show's next-to-watch Episode, anchored on the Show's most-recently-**played** Episode (see Watch state — a manual mark-watched does not move the anchor): it is that Episode if still in progress, otherwise the next unwatched Episode *after* it in Show order, wrapping to the first unwatched from the start once the end is reached ([ADR-0028](./docs/adr/0028-up-next-anchors-on-most-recently-played.md)). A fully-watched Show has no resume point and drops out. Deliberately **not** the lowest-numbered unwatched Episode: a viewer who skips an Episode or Season is resumed forward from where they last played, not nagged back into the gap (the skipped Episode resurfaces once, at the wrap). The same computation drives both Home's Up Next row (which shows only Shows whose anchor is already watched — an in-progress anchor belongs to Continue Watching, keeping the two rows disjoint) and the Show detail page's next-episode block.
_Avoid_: Next unwatched (that was the old lowest-unwatched rule), On Deck.

**Content rating**:
The age/maturity classification of a Title (e.g. PG-13, TV-MA), sourced from metadata.

**Rating ceiling**:
A per-User cap on Content rating; Titles above the ceiling are hidden from that User.
_Avoid_: Parental control.

**Playback ceiling**:
A per-User cap on *how* a Title may play — a maximum resolution, a maximum bitrate and a maximum number of concurrent streams ([ADR-0054](./docs/adr/0054-a-linked-server-is-a-user-with-the-remote-role.md)). The first two are clamped into the Capability profile's constraints before negotiation — the stricter of what the client asked and what the User is allowed, and unset on either side means the other one — so they change the tier a File plays at and never whether the Title exists: a 4K-only File under a 1080p ceiling transcodes down under the Server's own governance. The **settable** resolutions are exactly three rungs, 720p / 1080p / 2160p, deliberately narrower than the negotiator's own ladder, because this is a sentence an operator types rather than a codec fact. The third is not a clamp but a refusal: at the stream cap a negotiation is turned away and no session is minted, counted under the same lock that inserts one so two simultaneous plays cannot both slip past a limit of one. Applies to any non-Admin role; it exists because a sharer wants to say "1080p, two at a time" about a linked Server, and a household Admin sometimes wants to say it about an iPad. A relayed play spends a stream on **both** Servers — the home User's ceiling here, the `remote` User's there — because each Server is capping its own load.
_Avoid_: Quality limit (too vague to say whose), Bandwidth cap (the bitrate is one of three), Parental control (that is the Rating ceiling).

## Playback

**Capability profile**:
The declaration a client sends when requesting playback: supported containers, codecs, max resolution/bitrate, and current bandwidth. The server uses it to choose a playback tier (see [ADR-0003](./docs/adr/0003-three-tier-playback-with-capability-negotiation.md)).
_Avoid_: Client info, Device profile.

**Direct play**:
Streaming a File's bytes unchanged because the client can play it as-is.

**Direct stream**:
Repackaging a File's container (or swapping a Stream) on the fly without re-encoding.
_Avoid_: Remux (use as a parenthetical only).

**Transcode**:
Re-encoding video and/or audio in real time via FFmpeg so a client can play it. Like Direct stream it needs a usable FFmpeg on the host, which is resolved once at startup and advertised to clients as the handshake's `transcode` feature flag ([ADR-0040](./docs/adr/0040-transcode-tier-advertised-from-startup-resolved-ffmpeg-availability.md)) — a deployment without one still serves Direct play and says so, rather than failing at the first playback. Distinct from the Transcode backend, which is *which* encoder a Transcode runs on and always has an answer (CPU).

**Transcode backend** (bare: _backend_):
The resolved video-encode path a Transcode runs on: **CPU** (libx264 — the always-available software fallback) or a hardware accelerator (**NVENC**, **VAAPI**, **QSV**, **VideoToolbox**). Resolved and validated once at startup from the operator's Requested backend ([ADR-0009](./docs/adr/0009-transcode-governance.md)), and exposed — with its requested-vs-active story — on the admin transcoding surface ([ADR-0029](./docs/adr/0029-transcoding-observability-admin-surface.md)). A single Playback session may fall back from a hardware backend to CPU on its own hardware-init failure, so a session's effective backend can differ from the server's active one.
_Avoid_: Accel, HW accel (the code-level spellings), Encoder (the ffmpeg `-c:v` name — an implementation detail below the backend).

**Requested backend**:
The operator's configured backend preference before validation: `off` (CPU), `auto` (detect the best available), or an explicit backend. Distinct from the (active) Transcode backend, because the two diverge whenever validation or a session's hardware init fails — the divergence the admin surface makes visible.
_Avoid_: Configured accel.

**Degraded**:
The state where the Requested backend was hardware but the active Transcode backend is CPU — validation failed at boot, or a session fell back. The single signal an operator most needs surfaced, because today it lives only in a boot log line.
_Avoid_: Fallback (that's the act; degraded is the resulting state), Warn.

**Transcode load**:
The live count of active Transcodes against the concurrency **cap** ([ADR-0009](./docs/adr/0009-transcode-governance.md) governance). Direct play and Direct stream are cheap and uncounted; only full Transcodes load the host. A cap of 0 means unlimited. The core, backend-agnostic number an operator watches on the transcoding surface.
_Avoid_: Sessions (too broad — direct-play/remux are Playback sessions too but carry no load).

**GPU telemetry**:
Best-effort, backend-specific host GPU metrics on the admin transcoding surface — utilization, VRAM used/total, encoder-session count, driver version. **NVENC-only in v1** (read from `nvidia-smi`); absent for every other backend and when the tool is missing, behind a probe seam that VAAPI/QSV/VideoToolbox can later satisfy ([ADR-0029](./docs/adr/0029-transcoding-observability-admin-surface.md)). Distinct from Transcode load, which is always present.
_Avoid_: GPU stats (informal — telemetry is the noun), Metrics (too generic).

**Playback session**:
A single active stream from server to one client, including the chosen tier and (if transcoding) the running FFmpeg job and its resource cost.
_Avoid_: Stream, Transcode job (those are parts of it).

**Step-down ladder** (one entry: a _rung_):
The ordered list of ways a Title can play for this client, best first by delivered quality, with the rung being played marked, handed to the client with each playback decision so it can drop to a cheaper rung — or climb back — without a round-trip to ask what exists. It is derived from what the Server would actually play for each candidate, not guessed. Each rung is just the choice the client sends back on its next negotiation; the Server holds no ladder state. The client decides when to step and how far — skipping rungs when the drop is steep — because only it sees playback falter. Not an HLS ABR ladder: nothing switches in-band; a step is a new Playback session.
_Avoid_: ABR ladder (in-band adaptive variants, which Obelo does not build), Quality list, Fallback list.

**Decode exclusion**:
A codec — or a codec at a resolution — that a Device has proven it cannot play, learned from a decode failure or from falling behind, and withheld from its Capability profile on every later play ([ADR-0071](./docs/adr/0071-automatic-step-down-is-client-driven-over-a-server-provided-ladder.md)). Held by the client, not the Server: it is a fact about the Device, not a choice about the Title, so it never touches Watch state. Not permanent — it lapses when the app or OS version changes, or when the user resets it, because a driver update can fix a decoder. Bandwidth never produces one: a slow link says nothing about the Device.
_Avoid_: Codec blacklist (implies permanence), Device quirk, Remembered quality (bandwidth is never remembered).

**Queue**:
The ordered, in-session list of Titles the player walks; the entry at the current position is playing now and the rest are up next. Built on the fly from a play context (an Album from a Track forward, a Show from an Episode forward, a Playlist, or a single Title) and mutable in real time (reorder/append/remove) without interrupting the current Title; emptying it stops playback. By default the walk stops cleanly at the last entry (no loop); Shuffle mode and Repeat mode modify it. Walked by the persistent Now Playing player, which survives navigation ([ADR-0018](./docs/adr/0018-persistent-shell-owned-player.md)). Client-side and per playback session — not persisted server-side, not shared across Devices.
_Avoid_: Playlist (the saved, owned, persisted list a Queue can be built from), Up Next (the computed next-unwatched-Episode view).

**Shuffle mode**:
A Queue walk-order modifier, music only. Non-destructive: it randomizes the up-next entries while the now-playing entry keeps playing and remembers the authored order, so turning it off restores that order from the current position. Distinct from a one-time reorder (which mutates the Queue and can't be undone).
_Avoid_: Randomize, Shuffle-play (as a separate mode).

**Repeat mode**:
A Queue walk-order modifier, music only, with three states: off (stop at the end), repeat-all (the last entry's natural end wraps to the first), and repeat-one (the current Title replays on its natural end). The sanctioned exceptions to the Queue's default stop-at-end. Manual next/prev always move normally — repeat-one never traps the skip controls.
_Avoid_: Loop, Repeat-track (use repeat-one).

## Connection

**Device**:
A first-class, named client installation belonging to a User (e.g. "Brandon's iPhone"). Holds a long-lived bearer token issued at login; listed per-User and individually revocable. Revoking a Device invalidates its token. A linked Server is one of these too — it redeems an Invite presenting its own Server identity as the stable client id and its name as the Device name, on platform `server`, so a re-link from the same household upserts the same row instead of leaving a trail of dead ones.
_Avoid_: Client (the app generically), Session (that's playback).

**Device authorization grant**:
Signing a Device in from another, already-signed-in Device instead of typing a password on it — for a TV, where typing is the worst thing we ask of anyone. The signing-in Device shows a User code and polls; a phone approves that code and the Device collects a session ([ADR-0036](./docs/adr/0036-device-authorization-grant-for-tv-sign-in.md)). It issues an ordinary token to an ordinary Device: it changes how you prove who you are, not what you get.
_Avoid_: Pairing (nothing is bound to anything — the flow leaves behind exactly one Device, as a password login would), Device login, QR login (the QR is a convenience over the User code, not the mechanism).

**User code**:
The four characters shown on a signing-in Device and read into a phone to approve it. Deliberately short and drawn from an alphabet with no confusable glyphs, because a human retypes it across a room. **Not a credential**: it names a pending request, and approving one requires a real bearer token. Distinct from the Device code, which never leaves the Device and is the only thing that can collect the session.
_Avoid_: PIN, Pairing code, OTP (it authorizes nothing on its own, which is what those words imply).

**Stream token**:
A short-lived secret authorising the media artifacts of exactly one Playback session and nothing else — no metadata, no mutation, no other session, no other User's session ([ADR-0039](./docs/adr/0039-scoped-expiring-media-credential-for-delegated-fetches.md)). It travels in the URL **path**, which is what makes a media URL self-authenticating, and exists for the player that hands the URL to somebody else and lets *them* fetch it: an AirPlay receiver, a cast target, a smart-TV app. It expires (four hours) and is revoked with its session, so losing one costs one film for one sitting. Distinct from the bearer token, which is the account credential and permanent: a stream token is refused everywhere a bearer is expected, and minting one always requires a bearer.
_Avoid_: Media token / playback token (too broad — it is scoped to one session, not to media generally), Session token (that is the account credential in the `?token=` sense), Signed URL (nothing is signed; the token is opaque and looked up), Share link (it grants no sharing — it dies with the session).

**Tailnet**:
The operator's own private network of machines that can reach each other directly wherever they physically are, joined by an invitation rather than by being on the same wire ([ADR-0043](./docs/adr/0043-tailnet-remote-access-via-embedded-tsnet.md)). Obelo's second remote-access path, and the alternative to a port-forward: there is no address to remember and nothing exposed to the internet, at the price of every client machine having to join it too. Optional and off by default — the Server is fully itself without one.
_Avoid_: VPN (too broad — says nothing about who can reach whom), Tailscale (the company and the product, not the operator's network), Mesh / overlay (mechanism, not the thing), LAN (a Tailnet is emphatically not a local link, which is why discovery cannot see it).

**Tailnet node**:
The Server's membership of a Tailnet — one addressable member, with a name of its own, that comes and goes as the operator connects or disconnects it. Distinct from a **Device** in every way that matters: a Device is a client installation belonging to a User and holds a credential against *this* Server, whereas a Tailnet node is this Server's own presence on the operator's network and grants nothing. Being a member of the Tailnet is not being signed in; a Tailnet node still requires an ordinary login.
_Avoid_: Device (taken, and means almost the opposite), Peer (that's any *other* member, seen from here), Agent / client (implies something separate from the Server, which it is not), Tailscale connection (a node is a membership, not a connection — it persists while disconnected).

**MagicDNS name**:
The stable name a Tailnet gives the Server, unchanged whether the client asking is in the house or on the other side of the world ([ADR-0043](./docs/adr/0043-tailnet-remote-access-via-embedded-tsnet.md)). It is what makes "no IP addresses to remember" true, and it is the address a client keeps for reaching home from away — learned once it is signed in, never advertised openly. Chosen by the operator, and changing it strands every client that stored the old one.
_Avoid_: Hostname (that's one part of it), FQDN (accurate and says nothing about which name), Tailnet address / Tailscale IP (the address is the thing the name exists to replace), External URL (a retired concept — see [ADR-0005](./docs/adr/0005-discovery-and-tls-via-reverse-proxy.md) — and this is not one).

**Node key expiry**:
The date a Tailnet node's membership lapses and the Server silently stops being reachable over the Tailnet until somebody re-authorizes it. Not a fault, not a credential being revoked, and nothing local breaks — remote access simply ends, months after the last time anyone touched the machine. Named here because it is the one scheduled failure this path carries, and the operator can remove it entirely from their Tailnet.
_Avoid_: Certificate expiry (a different clock with a different fix), Token / session expiry (those belong to Users and Devices), Timeout (nothing timed out; a date arrived).

A node whose key has **lapsed** is reported as its own state (`keyExpired`) rather than as the "needs login" a first-run node reports, even though both are fixed by opening the same kind of link. The two are one thing to the machine and two completely different things to the operator — "set this up" against "the thing that has been working has stopped" — and the second is framed as **re-authorization**, never as an error or a fault.

**Server identity**:
A Server's stable self-assigned id and its operator-chosen display name — minted once and persisted with the rest of its state, independent of whatever address it happens to be reachable at ([ADR-0034](./docs/adr/0034-server-identity-and-mdns-advertisement.md)). The id is machine-facing and permanent; the name is human-facing and freely changeable, so renaming never orphans a Device's token. What lets a client recognize the same Server after its address changes, and answer "is this the one I logged into?" — unanswerable before it existed. Advertised over mDNS and reported by the handshake.
_Avoid_: Server ID (bare — the identity is both fields), Instance, Host / address (that's where it is, not which it is), Fingerprint (implies derivation from a key).

## Linking

**Link**:
This Server's standing relationship with another household's Server, held on *this* side: the other Server's identity, the addresses it might be reached at, the token its `remote` User left behind, and a state — connected, unreachable, or revoked ([ADR-0055](./docs/adr/0055-linking-is-a-one-time-invite-redeemed-server-to-server.md), [ADR-0056](./docs/adr/0056-a-linked-library-is-a-read-only-mirror-played-through-a-one-hop-relay.md)). A Link is one direction: the Server that holds it browses and plays, the Server it points at shares. Two households sharing both ways have two Links, one on each side. The state is written by whichever call last spoke to the other household — an Export pull *or* a Relay play — but only a pull stamps how fresh the mirror is, because a play proves reachability and says nothing about the catalog. Every Link starts **unreachable** at boot and stays there until something succeeds: a Server that comes up without a network says so rather than pretending. Re-keying replaces the credential and the addresses in place and never mints a second Link, which is why the Invite carries the sharer's Server identity. Unlinking is the only thing that deletes what came over it, and it deletes this Server's **Device** on the sharer, not merely its token — a revoked token would leave a ghost row on their Users page with the date this household last called.
_Avoid_: Federation (implies a protocol among many and a shared identity; this is two machines and a token), Connection (a Link persists while unreachable), Peer / Peering (symmetry that is not there), Friend server (a person, not a Server, is the friend).

**Invite**:
The one string a sharing Admin sends to link a Server: the sharer's Server identity, the addresses to try, a single-use code and an expiry, encoded so it can be pasted into a chat or shown as a QR ([ADR-0055](./docs/adr/0055-linking-is-a-one-time-invite-redeemed-server-to-server.md)). The code is redeemed once, by a Server, for an ordinary Device-bound token, and is then dead; a lapsed or spent Invite is replaced by minting a new one for the same `remote` User, which kills the outstanding one the moment it succeeds. Safe in a text message for the same reason a User code is: what it carries is not itself a durable credential. The addresses are **typed by the sharing Admin**, in the order they should be tried, because a Server does not know its own public address and deliberately never emits one; an Invite with no address is refused rather than minted, since it could only ever fail on the other household's machine. Expired, spent and unknown are one indistinguishable refusal on redemption — every one of them means "ask for a fresh one".
_Avoid_: Password (there is none on the role), Share link / URL (nothing hosts it and nothing opens it), Pairing code (nothing is bound; one Device results), Token (that is what redeeming it produces).

**Linked Library**:
A Library on this Server whose contents live on another household's Server and arrived over a Link ([ADR-0056](./docs/adr/0056-a-linked-library-is-a-read-only-mirror-played-through-a-one-hop-relay.md)). It has no root folders and the Scanner never sees it; it is a mirror, keyed by the other Server's ids, refreshed by that Server's Export, and read-only here because the other Server is the identity authority for its own files. Every writer skips it: the Scanner and the enrichment pass filter it out of their own queries, every mutating route refuses it, and the attention queues answer *empty* rather than refusing, because "nothing here for you to fix" is the true answer about somebody else's shelf. Renaming is the single exception — what this household calls the shelf is this household's business. In every other respect it is a Library: granted per User, under the Rating ceiling, in Home rows, search, Collections and Playlists, with this household's own watch state. **Nothing about it is ever deleted except by unlinking.** A Title the sharer removed is *hidden*, exactly as the sharer hides it, never dropped — a delete would cascade this household's watch state away. A whole Library the sharer stopped granting is hidden the same way and its checkpoint cleared, so re-granting it later brings the same shelf back with the same local ids and the same resume positions. When its Server cannot be reached it stays, badged unavailable, rather than vanishing.
_Avoid_: Remote library (says where it is, not what it is here — and "Remote" is the role), Shared library (from whose side?), Virtual library, Proxy library (playback relays; the catalog does not).

**Export**:
The one flat, incremental feed a sharing Server offers a `remote` User for each granted Library: every entity beneath it with the sharer's ids, a change cursor, and tombstones for what was removed ([ADR-0056](./docs/adr/0056-a-linked-library-is-a-read-only-mirror-played-through-a-one-hop-relay.md)). The single place the sharer decides what another Server may learn about a Title — no paths, no folder names, none of the bookkeeping by which the sharer reached its own answers — and deliberately not the browse API, which is shaped for screens and carries a viewer's watch state. Pulled in full once, then on the sharer's `libraryUpdated` nudge and on a timer. **Not everything can carry a tombstone**: an Edition or a Stream has no soft delete and is rebuilt with fresh ids by the sharer's own scanner, so its removal is visible only as an *absence*, which is meaningful in a full pull and meaningless in an incremental one. That is why an incremental pull carrying any Edition, File or Stream escalates to a full re-walk, and why a cursor older than the sharer's tombstone retention is refused outright rather than answered with a feed that has quietly lost its deletions.
_Avoid_: Sync (that is what the receiving side does with it), Dump / backup (it is scoped to one User's grants), Feed (fine informally; the endpoint is the Export).

**Relay**:
How a Title in a Linked Library plays: this Server forwards the client's Capability profile to the sharer, the sharer negotiates the tier and does any transcoding under its own governance and the `remote` User's Playback ceiling, and this Server rewrites the resulting media URLs onto itself and streams the bytes through untouched ([ADR-0056](./docs/adr/0056-a-linked-library-is-a-read-only-mirror-played-through-a-one-hop-relay.md)). Exactly one hop, always: bytes never bypass this Server, and a Linked Library is never relayed onward. The rewritten URL **keeps the sharer's own path tail**, so a playlist's bare relative references resolve onto the relay by construction and not one playlist byte has to change; the tail is then checked against the session that owns it, because a tail forwarded as given would be an open proxy into a friend's Server under this household's credential. This Server pays bandwidth and never CPU: a relayed session holds no slot against the local transcode cap, and ending it here ends the sharer's session too. The sharer sees one session under the `remote` User; the person watching is known only here, and so is their watch state.
_Avoid_: Proxy (true of the bytes, but a proxy implies transparency and this side owns the Session), Stream forwarding, Transcode passthrough (the sharer transcodes; nothing here does), Federation (again).

## Plugins

**Plugin**:
A unit of code that implements one or more Extension points and *provides* a Metadata provider, a Subtitle provider, an Event sink, a Sign-in provider, a Web reference provider, a Lyric provider, a Marker provider, or an Online source provider ([ADR-0057](./docs/adr/0057-plugins-implement-a-closed-set-of-extension-points-through-a-wire-shaped-contract.md)). The word names the code, not the source: TMDB is a Metadata provider; the TMDB Plugin is what talks to it. Every Plugin, Built-in or Installed, goes through the same contract, and the host — never the Plugin — decides whether to believe what it returns. A Plugin decorates a Title the Scanner already filed; it never decides what a file *is*.
_Avoid_: Extension (too broad; collides with browser and file extensions), Add-on, Scraper, Agent (Plex/Kodi), Provider (that is what a Plugin provides).

**Extension point**:
One of the closed set of seams a Plugin may implement: Metadata provider, Subtitle provider, Event sink ([ADR-0057](./docs/adr/0057-plugins-implement-a-closed-set-of-extension-points-through-a-wire-shaped-contract.md)), Sign-in provider, Web reference provider, Lyric provider, Marker provider, Online source provider. Identity (what a file *is*) and transcoding are deliberately not among them. The set grows by decision, not by a Plugin asking.
_Avoid_: Hook (the Broker's word), Slot (a transcode slot is something else), Interface (the Go word for the seam, not the domain concept).

**Built-in**:
A Plugin compiled into the server and registered through the same contract an Installed plugin would use. Not sandboxed, because it is the server's own code; the Webhook sink is the only Built-in. The shipped metadata providers and OpenSubtitles were Built-ins first, which is what proved the contract honest, and are now Bundled plugins.
_Avoid_: Core provider, Native plugin, Bundled plugin.

**Installed plugin**:
A Plugin an Admin added to a running server as a Plugin package (a module and a manifest, zipped), without a rebuild. The module is WebAssembly, run in a wazero sandbox that grants it no filesystem, no sockets and no processes, and reached through a hand-rolled JSON ABI ([ADR-0058](./docs/adr/0058-an-installed-plugin-is-a-wasm-guest-called-through-a-hand-rolled-abi-on-wazero.md)). It reaches the network only through what the host grants it, and a failing one is recorded and disabled, never allowed to stop a boot. It lives in its own directory under the data directory, named by its Manifest's id, holding the module and that manifest; the id is also the key its settings row is stored under, so a Plugin may not claim an id another Plugin on this server already has.
_Avoid_: Third-party plugin (the maintainer writes the first one), External plugin (says where it came from, not what it is), Module (the file format).

**Plugin package**:
The single `.zip` an Admin uploads, pastes the URL of, or picks from a catalog to install an Installed plugin: `manifest.json`, the module the manifest names, and optionally `plugin.sig.json` and an `icon.png` the signature then covers, at the root of the archive and nothing else. The server unpacks it in memory, refuses any other layout by naming what it found, caps each member on its decompressed size, and stores only those files in the plugin's directory — never the archive. The signature travels inside it but covers the manifest, the module and `icon.png` when present, not the zip, so a pinned publisher key, when an Admin set one, gates every install (an unsigned package is refused too), and every signed install records the signer's key, which later upgrades must match. The publisher shown for a Plugin stays the pinned one only. Built by `pluginsign pack`.
_Avoid_: Bundle (a Bundled plugin is one the server ships), Archive (the format, not the thing), Plugin file (a plugin is not one file on disk).

**Plugin upgrade**:
Replacing an Installed plugin in place with a Plugin package of the same id and a strictly higher version. Settings with the same key and type are kept, as is the Plugin's own data; the rest are dropped or deleted and listed. The signer's public key is recorded at first install and a later upgrade must verify under it; a Plugin with no recorded key can be upgraded by anything, but confirmation is then always required, with a warning that the author cannot be confirmed. It is shown to the Admin for confirmation whenever it would reach further, lose a setting, remove an Extension point (even one with nothing depending on it) or has no recorded key to check, and it is refused outright if it would remove an Extension point that other records depend on (Sign-in identities and Users, Online source grants). Anything else — the same or a lower version, a different signer — is an uninstall and a fresh install, and the settings go with it. ([ADR-0069](./docs/adr/0069-an-uploaded-plugin-is-upgraded-in-place-under-the-key-it-was-first-installed-with.md))
_Avoid_: Update (the catalog's word for the offer, not the act), Reinstall (that loses the settings), Hot swap (the mechanism, not the thing).

**Bundled plugin**:
An Installed plugin the server shipped with, placed on the server at first boot exactly as if an Admin had uploaded it, and shown to the Admin as having come with the server rather than from them. Otherwise indistinguishable from any other Installed plugin: same sandbox, same contract, same lifecycle. It is re-asserted on every boot, which is what lets an upgrade ship a newer module, and the two ways an operator can have said otherwise both win: a plugin they uploaded under the same id is left alone, and one they **uninstalled stays uninstalled** — the server remembers the refusal rather than reinstating it on the next boot, and offers *"reinstall the shipped version"* as the way back ([ADR-0059](./docs/adr/0059-the-shipped-metadata-providers-are-bundled-plugins.md)). The seven shipped metadata providers — TMDB, OMDb, TheTVDB, AniDB, MusicBrainz, fanart.tv, TheAudioDB — the OpenSubtitles Subtitle provider and the LRCLIB Lyric provider are the Bundled plugins. LRCLIB is keyless; like every Lyric provider it is asked only while Enrichment consent is granted.
_Avoid_: Built-in (that is compiled-in code), Default plugin (says nothing about origin), Pre-installed (a mechanism, not a kind), Read-only plugin (nothing about it is).

**Manifest**:
The JSON document an Installed plugin's author ships beside the module: its id, name, version, the contract major it was built against, what it provides, the hosts it may reach, and what settings it needs. It is the Installed half of the self-description a Built-in writes in Go, and it is a **claim**, never an authority — the host checks the contract major, refuses an id another Plugin holds, and enforces the host allowlist itself, from the file, on every fetch. A manifest the server cannot read, or one naming a contract major it does not speak, is refused with a message naming which side to upgrade, and the server still starts.
_Avoid_: Plugin descriptor (the Go value the host builds *from* a manifest), Metadata (the catalog's word), Config (an Admin edits settings; an author writes a manifest).

**Event sink**:
A Plugin that consumes a small curated set of terminal server events — a scan or enrichment pass completing, a play starting or stopping, a Library changing — and may only *emit* outbound HTTP in response. It sees what an Admin would see, never a viewer's audience-gated stream, and a session relayed over a Link names the Link, not a person. Delivery is best-effort and every event carries a stable id, so a sink is idempotent by construction. A Webhook is one Event sink.
_Avoid_: Webhook (one kind of sink), Listener, Notifier, Subscriber (an SSE client is a subscriber; a sink acts for the operator).

**Sign-in provider**:
A Plugin that proves who someone is on behalf of an operator-controlled source, through one or both **flows**: *password* (it checks a username and password) and *redirect* (the Server sends the browser away and the Plugin turns what comes back into an identity). It answers with an External identity and the groups it belongs to; the Server — never the Plugin — issues the session, and decides what the answer is worth. OIDC is one Sign-in provider ([ADR-0063](./docs/adr/0063-a-sign-in-provider-proves-who-someone-is-and-the-server-decides-what-that-is-worth.md)).
_Avoid_: IdP (that is the operator's server, not the Plugin), SSO (names only the redirect flow), Auth plugin, Authentication provider.

**Web reference provider**:
A Plugin that turns the external ids a Title, Artist or Album already holds into **Web references** — a label and an `https` address where a person can read about it elsewhere ("IMDb", "Trakt"). It needs no network and decides nothing: the Server shows a reference only for an id it holds, and only over `https`. A Plugin that reads a namespace usually provides its references too.
_Avoid_: External link / Link (a Link is between Servers), External ref (the reverse: reading a pasted address *into* an id), Bookmark.

**Lyric provider**:
A Plugin that finds a track's words by artist, title and duration, returning **Synced lyrics** (each line timed, so a player can follow along) or **Plain lyrics** (just the text). Asked only when a track has no Local lyrics or only Plain ones, and only when someone first opens the lyrics for it. The Server judges every answer: one timed for a recording of a different length is kept only as Plain, and one anybody marks wrong is never offered for that track again.
_Avoid_: Lyrics source (says where, not what), Scraper, Karaoke (a use of Synced lyrics, not the thing).

**Marker**:
A timed span of a File of one **kind** — Intro, Recap, Credits or Preview — that a player can offer to skip. Its **source** is **Local** (the File's own chapters or an edit-decision sidecar), **Detected** (found by Marker detection) or **Fetched** (from a Marker provider), and a Local one outranks a Detected one, which outranks a Fetched one, because each is measured on something less like this exact File than the last ([ADR-0065](./docs/adr/0065-markers-are-local-detected-or-fetched-and-detection-is-a-core-feature.md)).
_Avoid_: Segment (an HLS segment is a piece of a stream), Chapter (a Local Marker is read *from* chapters; a chapter is not a Marker), Intro (one kind), Skip (what a player does with one).

**Marker provider**:
A Plugin that supplies Markers someone else measured for an episode, and says how long the recording they measured was. The Server refuses Markers timed for a recording more than a few seconds different in length ([ADR-0065](./docs/adr/0065-markers-are-local-detected-or-fetched-and-detection-is-a-core-feature.md)).
_Avoid_: Intro provider, Segment provider.

**Marker detection**:
The Server's own work of finding Intros and Credits by comparing the sound of a Show's episodes with each other. Runs only when nothing is transcoding, gives way the moment something starts, and never counts against the transcode cap. Not a Plugin: it needs the media itself ([ADR-0065](./docs/adr/0065-markers-are-local-detected-or-fetched-and-detection-is-a-core-feature.md)).
_Avoid_: Fingerprinting (the technique, not the job), Intro detection (it finds Credits too), Analysis.

**Seek preview**:
A small still picture of a File at a point in time. A player shows one above the seek bar while someone scrubs, so they can see where they would land. Belongs to the File, not the Title: two Editions have two independent sets, and a replaced File loses its set. Exists only for video in Movie and TV Libraries — never for music or an Online item. A Linked Library's Seek previews are the origin Server's, passed through the Relay, never made locally. Made ahead of time; a File that has none yet simply shows no picture. Seen only while playing — streamed with the Playback session, or carried inside a download made after they existed.
_Avoid_: Thumbnail (taken by Artwork candidates and Online items), Trickplay, BIF, Sprite, Scrub image, Preview (a Marker kind).

**Seek preview generation**:
The Server's own background work of making a File's Seek previews from its video. Per-library, on by default for Movie and TV Libraries and absent for music.
_Avoid_: Trickplay generation, Thumbnailing.

**Online source**:
Something outside the household a person can browse and watch from without any of it becoming the Server's — YouTube is one. It appears as one tile on the home screen for each User it is granted to, and opening it shows its Online rows and its own search. It is not a Library and touches nothing in the catalog: never in global search, Collections, Playlists or the Home rows, never shared over a Link, and nothing of it is kept — no listing, no watch state, no resume position. A User with a Rating ceiling is never granted one, because nobody in the household chose what is in it. ([ADR-0068](./docs/adr/0068-an-online-source-is-browsed-and-played-live-and-the-server-keeps-none-of-it.md))
_Avoid_: Channel (a YouTube channel is a row here), Remote source (Remote is a role), Streaming service, Virtual library, Section.

**Online source provider**:
A Plugin that provides an Online source: it lists the source's Online rows, searches it, and turns an Online item into something the Server can play. The Server, never the Plugin, decides how it plays and who may see it. Configured once for the whole Server, never per User. ([ADR-0068](./docs/adr/0068-an-online-source-is-browsed-and-played-live-and-the-server-keeps-none-of-it.md))
_Avoid_: Content provider, Channel plugin.

**Online row**:
One named, ordered list of Online items on an Online source's page, chosen by the Plugin ("Trending", one channel's uploads). ([ADR-0068](./docs/adr/0068-an-online-source-is-browsed-and-played-live-and-the-server-keeps-none-of-it.md))
_Avoid_: Home row (those are the catalog's, on Home), Shelf, Feed.

**Online item**:
One playable thing in an Online source — a single video. Never a Title: it has no identity on this Server, and asking for it again is asking the source again. ([ADR-0068](./docs/adr/0068-an-online-source-is-browsed-and-played-live-and-the-server-keeps-none-of-it.md))
_Avoid_: Title, Video (names today's only kind, not the concept), Remote item.

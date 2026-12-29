// Wire types for the /api/v1 surface (docs/api-contract.md). camelCase,
// matching the server's JSON exactly. Only the shapes this slice needs are
// declared; later slices extend this file as endpoints come online.

/** The handshake payload from `GET /api/v1/server`. */
export interface ServerInfo {
  /** The Server identity id (ADR-0034): an opaque, stable UUID, minted on first
   * boot and always present on a running server. `id` keys the per-server
   * remembered-Users roster (appletv-parity/10). */
  id: string;
  /** The operator-chosen display name (ADR-0034). Cosmetic; nothing keys on it. */
  name: string;
  version: string;
  supportedVersions: number[];
  features: Record<string, boolean>;
  setupRequired: boolean;
  /** Whether THIS request must present the claim token to complete setup
   * (ADR-0072): false from the local network. Absent on an older server, which
   * always requires it — treat absent as true. */
  setupClaimRequired?: boolean;
}

/** The first-run Enrichment consent decision (ADR-0032). `unset` means the
 * operator has not answered the prompt yet — the SPA shows the consent gate and
 * the server makes no outbound enrichment calls until a decision is recorded. */
export type EnrichmentConsentState = "unset" | "granted" | "declined";

/** Which layer of ADR-0032's default-credential precedence chain supplies the
 * metadata API key this server would use: `operator` is the key the operator
 * supplied themselves (BYOK), `bootstrap` / `rotation` are default credentials
 * that shipped with an official binary or Docker image, and `none` means this
 * build has no keys at all. The consent prompt branches on it so it can say whose
 * key the operator is being asked to authorize — on a pre-compiled build, that is
 * a key they never registered. */
export type MetadataCredentialSource = "operator" | "rotation" | "bootstrap" | "none";

/** Response of `GET`/`PUT /api/v1/settings/enrichment-consent` (Admin). */
export interface EnrichmentConsent {
  state: EnrichmentConsentState;
  /** RFC3339 timestamp of the decision; absent while `unset`. */
  grantedAt?: string;
  /** Whose API key the decision covers. Absent when the server has no metadata
   * credential wiring at all, in which case the prompt falls back to
   * source-neutral wording. */
  credentialSource?: MetadataCredentialSource;
}

/** A user's role. The backend is single-Admin today (Members deferred), but the
 * client models the role explicitly so the role gate works unchanged when
 * Member support lands (PRD "Role/user reality"). Unknown future roles are
 * tolerated as plain strings.
 *
 * "remote" is a LINKED SERVER, not a person (ADR-0054): it has no password, never
 * signs in here, and is deliberately absent from every roster/switch-user surface
 * — it exists only on the Admin Users page, where the operator manages what the
 * other household may reach. */
export type Role = "admin" | "member" | "remote" | (string & {});

/** A User as the auth + Admin user-management endpoints return it
 * (`{ id, username, role }`). */
export interface User {
  id: string;
  username: string;
  role: Role;
}

/** A User as the Admin roster lists them: the User plus when their Devices were
 * last seen. A SEPARATE type from {@link User} because only `GET /users` carries
 * it — no authentication response has any business reporting somebody's Devices.
 *
 * `lastSeenAt` is the most recent last-seen across ALL of this User's Devices,
 * and is ABSENT when they have none. That absence is the whole signal for a
 * `remote` User: a linked Server has no Device until it redeems its Invite and
 * exactly one afterwards (ADR-0055 §4), so "no lastSeenAt" is "never linked" and
 * a timestamp is "linked, and last heard from then". */
export interface AdminUser extends User {
  lastSeenAt?: string;
  /** True for a User with no Local password whose every Sign-in provider is
   * disabled, gone or failing its re-checks (ADR-0063 decision 9). Their
   * sessions are kept; the Admin is told. Absent when false. */
  noWorkingSignInPath?: boolean;
}

/** Response shape of `GET /api/v1/users` (Admin) — the list is wrapped. */
export interface UsersResponse {
  users: AdminUser[];
}

/** Raw `GET /api/v1/users/{id}` (Admin) — one User's full detail. The server
 * omits an empty `libraryIds` and an absent/`null` `ratingCeiling` (`omitempty`),
 * so both are optional on the wire; the client NORMALIZES the holes
 * ({@link UserDetail}). */
export interface UserDetailRaw {
  id: string;
  username: string;
  role: Role;
  /** The Libraries this Member is granted; absent/empty = no grants (sees no
   * catalog). Meaningless for an Admin (implicitly all-access). */
  libraryIds?: string[] | null;
  /** The Member's Rating ceiling label, or absent/`null` = uncapped. Carried here
   * (issue 02 fetches the detail for `libraryIds`); the ceiling control is issue
   * 03. */
  ratingCeiling?: string | null;
  /** The Playback ceiling (ADR-0054 §2) — how this User's sessions may play, as
   * opposed to what they may see. A rung ("720p" | "1080p" | "2160p"), or
   * absent/`null` = no limit. */
  maxResolution?: string | null;
  /** Playback ceiling: bits/sec, or absent/`null`/0 = no limit. */
  maxBitrate?: number | null;
  /** Playback ceiling: concurrent Playback sessions, or absent/`null`/0 = no
   * limit. */
  maxStreams?: number | null;
  /** The Online sources granted to this Member (ids); absent/empty = none. */
  onlineSourceIds?: string[] | null;
}

/** A User's full detail with its `omitempty` holes filled (`libraryIds` → [],
 * `ratingCeiling` → ""): the shape the per-User row consumes. `GET /users/{id}`
 * carries BOTH access dimensions — the granted Libraries (issue 02) and the
 * Rating ceiling (issue 03) — so the type holds both now even though this slice
 * only renders grants. An empty `libraryIds` means the Member sees no catalog; an
 * empty `ratingCeiling` means uncapped. */
export interface UserDetail {
  id: string;
  username: string;
  role: Role;
  libraryIds: string[];
  ratingCeiling: string;
  /** Playback ceiling (ADR-0054 §2), holes filled: "" / 0 mean "no limit". These
   * cap HOW a Title plays for this User (resolution, bitrate, concurrent
   * streams); they never hide a Title, which is the Rating ceiling's job. */
  maxResolution: string;
  maxBitrate: number;
  maxStreams: number;
  /** The Online sources granted to this Member, holes filled to []. */
  onlineSourceIds: string[];
}

/** Request body for `PUT /api/v1/users/{id}/playbackCeiling` (Admin). It is the
 * WHOLE ceiling, not a patch: an omitted (or zero/empty) dimension clears that
 * cap to "no limit", so the dialog always sends what it means. */
export interface PlaybackCeilingInput {
  maxResolution: string;
  maxBitrate: number;
  maxStreams: number;
}

/** Response of `POST /api/v1/users/{id}/invite` (Admin) — the one-time invite a
 * sharing Admin sends to link a Server (ADR-0055 §1, §2).
 *
 * `invite` is the WHOLE `obelo-link:<base64url(JSON)>` string: the sharer's
 * server identity, the origins the Admin typed, a single-use code and its
 * expiry, in one field so there is one thing to copy and one thing to paste.
 * The raw code exists ONLY in this response — it is never stored unhashed and
 * cannot be re-read — so a lost string is replaced by minting again, which also
 * kills the one it replaced.
 *
 * `expiresAt` is the same instant the payload carries, hoisted out so a dialog
 * can say when it lapses without decoding what it was just handed. */
export interface LinkInvite {
  invite: string;
  expiresAt: string;
}

// --- Linked servers, the HOME side (ADR-0055, ADR-0056; issues 06-10) -------

/** A Link's condition (ADR-0056 §6). A closed set, never free text: the Linked
 * servers page branches on it and each value is a different next move —
 * `connected` nothing, `unreachable` wait or Sync now, `revoked` paste a fresh
 * invite. */
export type LinkState = "connected" | "unreachable" | "revoked";

/** One linked Library a Link brought over, as `GET /links` lists it. Deliberately
 * thinner than `Library`: a mirror has no root folders to show, and the page only
 * needs to name the shelves and hand them to the grant dialog. */
export interface LinkedLibrary {
  id: string;
  name: string;
  kind: string;
}

/** One Link as `GET /links` returns it (Admin).
 *
 * THERE IS NO TOKEN FIELD AND THERE MUST NEVER BE ONE — the server does not
 * emit one (it is an outbound credential, the same posture as a provider key),
 * and `state` is what an operator actually wants to know. */
export interface Link {
  id: string;
  serverId: string;
  serverName: string;
  state: LinkState;
  /** The address that answered. Shown so an operator can see WHICH path is
   * carrying their films — the tailnet one or the public one. */
  activeOrigin: string;
  /** Every address the invite carried, in the order it carried them. */
  origins: string[];
  /** RFC3339, or null until the mirror has pulled once. Null is the server
   * saying "never", which is a statement — not an absence. */
  lastSyncedAt: string | null;
  /** The reason for the most recent failure, verbatim. Empty when the last call
   * succeeded. */
  lastError: string;
  /** The linked Libraries this Link provides — empty until the first pull
   * finishes, and empty forever for a sharer who granted this Server nothing. */
  libraries: LinkedLibrary[];
}

/** Request body for `POST /api/v1/users` (Admin): create a User. `role` is
 * optional and defaults to "member" server-side; pass "admin" to deliberately
 * mint another Admin. A blank username is rejected (400 BAD_REQUEST); a duplicate
 * username is rejected (409 USERNAME_TAKEN).
 *
 * `password` is optional because the rule is per-role and goes both ways
 * (ADR-0054): admin and member REQUIRE one, and "remote" — a linked Server, whose
 * only credential is the token an Invite leaves behind — must NOT carry one. A
 * password sent with `role: "remote"` is a 400, not a silently ignored field. */
export interface CreateUserInput {
  username: string;
  password?: string;
  role?: Role;
}

/** A Device as login returns it. The client persists a stable `clientId` (UUID)
 * so re-login reuses the same Device (docs/api-contract.md, ADR-0015). */
export interface Device {
  id: string;
  name: string;
  platform: string;
  clientId: string;
  createdAt?: string;
  lastSeenAt?: string;
}

/** The client-supplied Device descriptor on `POST /auth/login`. */
export interface DeviceInput {
  name: string;
  platform: string;
  clientId: string;
}

/** Request body for `POST /api/v1/setup` (first-Admin bootstrap). */
export interface SetupRequest {
  /** Omitted when the server says setupClaimRequired is false (ADR-0072). */
  claimToken?: string;
  username: string;
  password: string;
}

/** Response from `POST /api/v1/setup` — the created first Admin. */
export interface SetupResult {
  user: User;
}

/** Request body for `POST /api/v1/auth/login`. */
export interface LoginRequest {
  username: string;
  password: string;
  device: DeviceInput;
}

/** Response from `POST /api/v1/auth/login` — the bearer token + identity. */
export interface LoginResult {
  token: string;
  user: User;
  device: Device;
}

/** The standard error envelope: `{ "error": { code, message, details } }`. */
export interface ErrorEnvelope {
  error: {
    code: string;
    message: string;
    details?: Record<string, unknown>;
  };
}

/** Response shape of `GET /devices` (the caller's Devices; list wrapped). */
export interface DevicesResponse {
  devices: Device[];
}

/** Response from `POST /api/v1/auth/device/approve` (ADR-0036) — the Device that
 * was just signed in. Only the descriptive half of a Device: at approve time no
 * Device row exists yet (it is minted when the TV polls and collects), so there
 * is no id or timestamp to report. */
export interface DeviceApprovalResponse {
  device: {
    name: string;
    platform: string;
  };
}

// --- Admin: attention surfaces & devices (issue 07) ------------------------
//
// These mirror the server's JSON exactly (catalog_handlers.go Unmatched,
// match_handlers.go overrides/fix-match). The server omits empty strings and a
// false `orphaned` (`omitempty`), so the client NORMALIZES those holes: a string
// that may be absent becomes "" and `orphaned` becomes a present boolean (absent
// → false). The `Normalized*` shapes below are what components actually receive.

/** Raw `GET /libraries/{id}/unmatched` entry. `reason`/`addedAt` are absent when
 * empty (server `omitempty`). */
export interface UnmatchedFileRaw {
  id: string;
  path: string;
  folderPath?: string;
  kind?: string;
  reason?: string;
  addedAt?: string;
}

/** An Unmatched file with its `omitempty` holes filled (reason → ""). A
 * recognized media file the scanner could not turn into a Title — Admin-visible,
 * manually matchable, never a browsable Title (CONTEXT.md). */
export interface UnmatchedFile {
  id: string;
  path: string;
  /** The folder a fix-match for this file must be keyed to, derived server-side
   * from the Library's kind — the file's own directory is the right answer only in
   * a Movie library (a TV file's directory is a Season folder, not the Show). ""
   * for the `unreadable` kind, for which the server withholds it (ADR-0047, see
   * {@link kind} below). */
  folderPath: string;
  /** WHY no Title came out of this file, and the only thing that decides what the queue may
   * offer to do about it:
   *
   *  - `"unidentified"`: nothing named the work. The Admin says what it is.
   *  - `"unreadable"`: the name was fine and ffprobe refused the bytes — corrupt, truncated,
   *    unreadable mount. No identity correction can ever clear it, so the row must not offer
   *    one (the server withholds `folderPath` for these). See ADR-0047. */
  kind: "unidentified" | "unreadable";
  reason: string;
  /** RFC3339, or undefined when the server omitted it. */
  addedAt?: string;
}

/** Raw `GET /libraries/{id}/show-problems` entry: one Show's unsettled Files, the
 * half of a collapsed Show row the client cannot compute for itself. */
export interface ShowProblemsRaw {
  showId: string;
  title: string;
  year?: number;
  path?: string;
  unassigned?: number;
  unidentified?: number;
  unmatchedPaths?: string[];
  orphaned?: number;
  orphanedPath?: string;
  unreadablePaths?: string[];
}

/** {@link ShowProblemsRaw} with its `omitempty` holes filled.
 *
 * The queue collapses a Show's episode-level problems into ONE row (ADR-0044,
 * file-matcher/07), and it can count two of the three sources itself: the flagged
 * Episodes are in the needs-review and enrichment-attention lists, and both name
 * their Show. The other two it cannot see at all — which flat Unmatched paths fall
 * under this Show's folders (only the Show's folders decide that), and Files the
 * Admin explicitly left unassigned, which by design produce neither a Title nor an
 * Unmatched row. Those come from here. */
export interface ShowProblems {
  showId: string;
  title: string;
  /** 0 when the Show has no year. */
  year: number;
  /** A representative UNSETTLED file — one of the counted ones, so the row's
   * "which file?" points at the problem rather than near it. "" when the Show's
   * only problem is an orphaned Placement. */
  path: string;
  /** Files the Admin deliberately took off a Slot. Undecided is not settled
   * (CONTEXT.md "Unassigned"), so these keep the Show in the queue. */
  unassigned: number;
  /** Files nothing could number and nobody has decided about. */
  unidentified: number;
  /** The Library Unmatched rows this Show absorbed. The queue drops them from its
   * own flat list so a file is never both a count and a row of its own. */
  unmatchedPaths: string[];
  /** Placements whose anchor file is gone — a broken correction, not an undecided
   * file, so the queue gives it its own row. */
  orphaned: number;
  /** One of the gone files, named so the row can say which correction is broken. */
  orphanedPath: string;
  /** This Show's files ffprobe refused: ATTRIBUTED, never counted (ADR-0047). Each stays a
   * flat `unmatched` row — the matcher cannot settle one, it shows them as correctly placed —
   * and this only says which Show a row belongs to, so it can offer the gesture that does
   * settle it: ignore it in the matcher. */
  unreadablePaths: string[];
}

/** One season of a picked series, for the episode chooser's season list. */
export interface SeasonSummary {
  season: number;
  episodeCount: number;
}

/** One episode an Admin can pin a file to. This is the second step of correcting a
 * TV episode: picking the series alone never sufficed, because the lookup uses the
 * season/episode parsed from the FILENAME, so a file the provider counts in a
 * different season stayed unmatchable however often the series was re-picked. */
export interface EpisodeCandidate {
  season: number;
  episode: number;
  name: string;
  overview?: string;
  airDate?: string;
  /** A same-origin `/providerImage` URL, never the provider's host. */
  stillUrl?: string;
}

/** `GET /titles/{id}/episodeCandidates` — a season's episodes, plus (on the first
 * request only) the series' season list, so a client fetches that list once. */
export interface EpisodeCandidatesResult {
  seasons?: SeasonSummary[];
  season: number;
  episodes: EpisodeCandidate[];
}

/** Raw `GET /libraries/{id}/overrides` entry / the `POST .../fix-match` result.
 * `year`/`tmdbId`/`imdbId`/`orphaned`/`createdAt` are absent when zero/empty/
 * false (server `omitempty`). */
export interface MatchOverrideRaw {
  id: string;
  folderPath: string;
  title: string;
  year?: number;
  tmdbId?: string;
  imdbId?: string;
  identityKey: string;
  orphaned?: boolean;
  createdAt?: string;
}

/** A Match override with its `omitempty` holes filled (year → 0, `orphaned` →
 * present boolean): a persisted Admin identity correction for a folder. An
 * `orphaned` override is one whose anchor folder was renamed/moved — surfaced,
 * never lost (ADR-0002/0014). The list view highlights these. */
export interface MatchOverride {
  id: string;
  folderPath: string;
  title: string;
  /** 0 when the override carries no year. */
  year: number;
  tmdbId?: string;
  imdbId?: string;
  identityKey: string;
  /** True when the anchor folder no longer exists on disk. */
  orphaned: boolean;
  /** RFC3339, or undefined when the server omitted it. */
  createdAt?: string;
}

/** Request body for `POST /api/v1/libraries/{id}/fix-match`: the folder the
 * override anchors to plus at least one corrected identity signal (title+year or
 * an embedded external id). */
export interface FixMatchInput {
  folderPath: string;
  title?: string;
  year?: number;
  tmdbId?: string;
  imdbId?: string;
}

/** Raw `GET /libraries/{id}/enrichment-attention` entry: one Title whose
 * Enrichment could not settle on a record (status unmatched/failed), awaiting a
 * hand-match. `year` is absent when 0 (server `omitempty`). */
export interface EnrichmentAttentionTitleRaw extends FixContextRaw {
  id: string;
  kind: string;
  title: string;
  year?: number;
  enrichmentStatus: EnrichmentStatus;
  /** Why the match failed, as a key (never a sentence) — see
   * {@link EnrichmentReason}. Absent on a row settled before the server recorded
   * one, and on every outcome with no diagnosis to give. */
  enrichmentReason?: string;
}

/** Why a settled Enrichment failure settled, as one of the server's closed set
 * (ADR-0050). Each names a DIFFERENT next action, which is the entire reason the
 * field exists: a Track reaches this queue four genuinely different ways, and
 * without this they all render one sentence that tells the Admin nothing the row's
 * existence did not already tell them.
 *
 *  - `album-unmatched` — the Album has no record, so it could name none of its
 *    tracks. Fix the ALBUM. In a real library this is half the queue.
 *  - `not-in-tracklist` — the Album matched but its release's tracklist has no room
 *    for this track, so the Album is probably pinned to the wrong release.
 *  - `tag-id-unresolved` — an exact recording id resolved to nothing; the id is
 *    what is wrong.
 *  - `search-no-match` — the fallback search found nothing.
 *  - `search-rejected` — the search found something and it failed the title check.
 *
 * `""` is a real member, not a hole: it is what every outcome with no diagnosis
 * writes, and what a library not re-passed since the column shipped carries. It
 * and any UNRECOGNIZED value both render the generic sentence — the string is
 * deliberately not narrowed to a union, so a value a newer server adds arrives as
 * data rather than as a type error a client cannot resolve at runtime anyway. */
export type EnrichmentReason = string;

/** The "which item is this, and where is it on disk" fields both Admin attention
 * lists carry, flat on the wire. They are what lets a row read
 * `The Wire > Season 1 > Episode 3` rather than the bare episode name two Shows
 * could share. Every field is `omitempty`; `seasonNumber` absent means 0, which IS
 * the Specials season, so the default is the meaning rather than a fallback. */
export interface FixContextRaw {
  path?: string;
  showTitle?: string;
  seasonNumber?: number;
  episodeNumber?: number;
  episodeLabel?: string;
  artistName?: string;
  albumTitle?: string;
  discNumber?: number;
  trackNumber?: number;
  showId?: string;
  albumId?: string;
  enrichedTitle?: string;
  releaseDate?: string;
}

/** {@link FixContextRaw} with its holes filled (strings → "", numbers → 0). */
export interface FixContext {
  /** A representative PRESENT file, or "" when every File of the item is Missing. */
  path: string;
  showTitle: string;
  /** 0 is Specials, not "absent". */
  seasonNumber: number;
  episodeNumber: number;
  episodeLabel: string;
  artistName: string;
  albumTitle: string;
  discNumber: number;
  trackNumber: number;
  /** The parent whose artwork represents this row — an Episode has no poster of
   * its own, and a Track's cover belongs to its Album. "" when not that kind. */
  showId: string;
  albumId: string;
  /** What Enrichment matched the item to: the canonical display title and the
   * release date it came with. The release date supplies the year a `no-year` item
   * is missing, which is what makes confirming the filing possible at all. */
  enrichedTitle: string;
  releaseDate: string;
}

/** An enrichment-attention Title with its `omitempty` holes filled (year → 0):
 * a browsable Title missing its descriptive metadata, listed for the Admin to
 * correct via {@link ApiClient.applyEnrichmentOverride}. Distinct from the
 * identity Unmatched files and needs-review Titles. */
export interface EnrichmentAttentionTitle extends FixContext {
  id: string;
  kind: string;
  title: string;
  /** 0 when the Title has no year. */
  year: number;
  enrichmentStatus: EnrichmentStatus;
  /** Why the match failed — the field that decides which sentence the queue row
   * prints and which action it names. "" when the server gave none. */
  enrichmentReason: EnrichmentReason;
}

/** Raw entry from `GET /api/v1/libraries/{id}/needs-review`: a Movie / Episode /
 * Track / Show the scanner flagged as an uncertain identity parse (no year, or
 * non-SxxExx episode numbering). `folderPath` is present only for a Movie (so a
 * folder-keyed fix-match can be offered); `year` is absent when 0. */
export interface NeedsReviewItemRaw extends FixContextRaw {
  id: string;
  kind: string;
  title: string;
  year?: number;
  folderPath?: string;
  reason?: NeedsReviewReason;
  enrichmentStatus?: EnrichmentStatus;
  /** Always sent, even when false — it is the flag itself, not a marker of
   * absence. */
  needsReview: boolean;
  ambiguous?: boolean;
  collidingPaths?: string[];
}

/** Why the scanner flagged an item, as a stable code the client turns into a
 * sentence: `no-year` (a Movie/Show whose name carried no year), `episode-numbering`
 * (an Episode numbered by date or absolute number rather than SxxExx), `untagged`
 * (a Track whose identity came from its path because it had no usable tags). */
export type NeedsReviewReason = "no-year" | "episode-numbering" | "untagged";

/** An identity-attention item with its `omitempty` holes filled (year → 0,
 * folderPath → ""): a Title/Show whose parse was a guess, whose Files collide, or
 * both. The Admin resolves an uncertain parse by dismissing it (mark reviewed) or,
 * for a Movie, correcting the identity via a folder-keyed fix-match; a collision is
 * resolved by arranging the files (a Show) or changing what is on disk. Distinct
 * from the enrichment metadata-match list. */
export interface NeedsReviewItem extends FixContext {
  id: string;
  /** "movie" | "episode" | "track" | "show". */
  kind: string;
  title: string;
  /** 0 when the item has no year. */
  year: number;
  /** The Movie folder a fix-match targets, or "" when fix-match does not apply. */
  folderPath: string;
  /** Why the PARSE was flagged; defaults to the kind's rule when the server omits
   * it. Only meaningful when {@link needsReview} — an item on this list purely for
   * a file collision has no uncertain parse to explain. */
  reason: NeedsReviewReason;
  /** Whether the scanner flagged the parse itself as a guess. An item can be on
   * this list for {@link ambiguous} alone, so this is what says whether there is an
   * uncertain parse to state — and to dismiss. */
  needsReview: boolean;
  /** Whether two or more Files claim ONE Edition of this item — the naming
   * convention's collision rule, which refuses to guess which is the real one
   * (docs/naming-convention.md). Only the first of them plays until it is settled.
   * Not dismissible: the files really do collide. */
  ambiguous: boolean;
  /** The colliding Files, in play order — the first is the one that plays. Empty
   * unless {@link ambiguous}. */
  collidingPaths: string[];
  /** Whether there is a matched provider record to confirm the filing against.
   * "pending" when the item has not been through Enrichment. */
  enrichmentStatus: EnrichmentStatus;
}

/** One provider search result in the Edit-item "Fix info" picker (CONTEXT.md
 * "Enrichment override", ADR-0019): enough for an Admin to disambiguate two
 * same-named works before applying — the authoritative externalId to pin, the
 * source title + year, a thumbnail, and a disambiguation hint. Wire shape of
 * `GET /titles/{id}/enrichmentCandidates`. */
export interface EnrichmentCandidate {
  externalId: string;
  title: string;
  year?: number;
  thumbnailUrl?: string;
  disambiguation?: string;
  kind: string;
  /** A short record-type badge ("Album · Soundtrack", "Group") that disambiguates
   * same-titled hits (item-editing/search-improvements). Absent when none. */
  typeLabel?: string;
  /** An ALBUM candidate's ordered track preview (disc/position/title), so an Admin
   * can confirm the positional map before applying (ADR-0019). Absent otherwise. */
  tracklist?: CandidateTrack[];
  /** The exact EDITION a pasted MusicBrainz `/release/` URL named (ADR-0052). The
   * preview resolves that release to its parent release-group — `externalId`, which
   * is what an album IS — and returns the release here so the apply can keep both.
   * Send it straight back as the override's `releaseId`; absent means the Admin named
   * no edition, which CLEARS any edition the album had. Album previews only. */
  releaseId?: string;
  /** The External-id namespace `externalId` belongs to (`tmdb`, `musicbrainz`,
   * `anidb`, a third party's plugin id), stamped by the server from the provider that
   * answered (ADR-0060 decision 5) — every registered lead's slug is non-empty, so a
   * search hit or paste preview always carries one. Send it straight back as the
   * override's `source`, which the apply now requires. */
  source: string;
}

/** One track in an album candidate's tracklist preview. */
export interface CandidateTrack {
  disc?: number;
  position: number;
  title: string;
}

/** Optional narrowing + paging for an Edit-item provider search (item-editing/
 * search-improvements): `artist` AND-narrows a music album/track search to a
 * specific artist (pre-filled from the item's parsed artist); `release` likewise
 * narrows a TRACK search to the album the recording sits on, which is what makes a
 * common recording title answerable at all (needs-fixing/06); `page` (0-based)
 * offsets a broad common-title query by whole pages so "show more" works.
 *
 * Every field is optional and a blank one is omitted from the URL, so the search a
 * video item sends is byte-for-byte the one it always sent. */
export interface EnrichmentSearchOptions {
  artist?: string;
  release?: string;
  page?: number;
}

/** Response of `GET /api/v1/titles/{id}/enrichmentCandidates?q=…`. */
export interface EnrichmentCandidatesResult {
  candidates: EnrichmentCandidate[];
  /** Another page likely exists (a full page came back), so the picker can offer
   * "show more" for a broad common-title query (item-editing/search-improvements). */
  hasMore?: boolean;
  /** The query was a pasted id-or-URL that the Library's lead read and resolved
   * (.scratch/bundled-plugins issue 12): `candidates` holds that one record and the
   * picker selects it. The client never decides what a reference looks like — only
   * the lead knows its own ids. */
  resolvedRef?: boolean;
}

/** One image the provider offers for a role in the Edit-item image picker (Fix
 * label, ADR-0019): the URL to preview + pick and the source dimensions (0 when
 * unreported). */
export interface ArtworkCandidate {
  /** The provider's own image URL — this candidate's IDENTITY. It is what a pick
   * sends back in `PUT /artwork` (the server downloads it) and what "Applied" is
   * compared against. Never render it: see thumbnailUrl. */
  url: string;
  /** Same-origin URL to PREVIEW this candidate with, proxied through the server so
   * the grid never makes the browser contact TMDB / the Cover Art Archive itself
   * (ADR-0001; the CSP is `img-src 'self'`). Absent only when the server could not
   * sign a proxy URL (no proxy wired, or the provider's URL was relative/
   * malformed), in which case the raw `url` is the fallback and the CSP will
   * block it. */
  thumbnailUrl?: string;
  width?: number;
  height?: number;
  source?: string;
}

/** Response of `GET /api/v1/{titles|shows|artists|albums}/{id}/artworkCandidates?role=…`. */
export interface ArtworkCandidatesResult {
  role: string;
  candidates: ArtworkCandidate[];
}

/** Body of `PUT /api/v1/{shows|artists|albums}/{id}/metadata` — a parent hand-edit.
 * Each present field is written AND Locked (a rename via `title` never touches
 * identity). Fields absent from the parent schema (tagline/cast/etc.) aren't here. */
export interface EntityMetadataEditInput {
  overview?: string;
  contentRating?: string;
  network?: string;
  genres?: string[];
  title?: string;
  lockArtwork?: string[];
}

/** The active durable Enrichment override on a browse parent (Show/Artist/Album),
 * so a client can show/undo it. Present only when an Admin has pinned a record. */
export interface EntityEnrichmentOverride {
  externalId: string;
  source?: string;
  status?: string;
  /** The exact EDITION an Admin chose for an Album (ADR-0052) — a MusicBrainz
   * release under the pinned release-group — or absent when nobody chose one. The
   * edition picker reads it to mark which row is the human's own choice rather than
   * the system's guess. Always absent for a Show/Artist. */
  releaseId?: string;
}

/** One edition of an album — a MusicBrainz release under its release-group
 * (`GET /albums/{id}/editions`, ADR-0052). `trackCount` is the field that decides
 * it: the edition whose count equals the local album's is nearly always the one
 * these files are. */
export interface AlbumEdition {
  releaseId: string;
  date?: string;
  country?: string;
  format?: string;
  trackCount: number;
  disambiguation?: string;
}

/** Why the edition in use is the one in use — ADR-0052's precedence, which is what
 * the picker's "in use" marker says out loud:
 *  • `chosen` — an Admin named it, which also licenses position-alone mapping;
 *  • `tagged` — nobody chose; the files' own tags name it;
 *  • `fit`    — nobody chose and no usable tag, so the system guessed by track count.
 * That last one is the state the operator was stuck in: *"It shows the best guess,
 * but I cant choose a specific edition out of that release-group."* */
export type EditionSource = "chosen" | "tagged" | "fit";

/** The album edition picker's payload (`GET /albums/{id}/editions`, Admin-only).
 *
 * `localTrackCount` is the album's OWN track count, sent by the server rather than
 * counted by the client — a queue row knows how many tracks are flagged, not how
 * many the album holds, and comparing editions against the wrong number points at
 * the wrong pressing. An album with no matched release-group comes back with an
 * empty `editions` list and no `releaseGroupId`. */
export interface AlbumEditions {
  albumId: string;
  releaseGroupId?: string;
  /** The External-id namespace `releaseGroupId` belongs to (ADR-0060 decision 5).
   * Sent back as the apply's `source` so choosing an edition keeps the album's
   * record where it is. Absent when the album has no matched release-group. */
  source?: string;
  chosenReleaseId?: string;
  inUseReleaseId?: string;
  inUseSource?: EditionSource;
  localTrackCount: number;
  editions: AlbumEdition[];
}

/** The "also apply to children" cascade summary (item-editing/05): how many child
 * items received a durable Enrichment override, and how many were routed to the
 * Admin attention list. Present on a parent apply that ran the cascade. */
export interface CascadeSummary {
  updated: number;
  attention: number;
}

/** Compact parent-enrichment detail returned by the parent Edit-item endpoints
 * (`PUT /shows|artists|albums/{id}/enrichmentOverride` and `.../metadata`,
 * item-editing/02): the descriptive fields plus which fields are Locked and which
 * Enrichment override is in effect. A Fix-info / Wrong-item apply that cascaded also
 * carries the cascade summary (item-editing/05). */
export interface EntityEnrichmentDetail {
  entityType: string;
  entityId: string;
  overview?: string;
  genres?: string[];
  contentRating?: string;
  network?: string;
  enrichmentStatus?: EnrichmentStatus;
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
  cascade?: CascadeSummary;
}

// --- Browse surface (issue 03) ---------------------------------------------
//
// These mirror the server's JSON exactly (catalog_handlers.go /
// library_handlers.go). The server omits false booleans and zero numbers
// (`omitempty`) and absent timestamps; the typed client NORMALIZES those holes
// so components see consistent shapes (see client.ts normalize* helpers). The
// `Normalized*` types below are what components actually receive — every
// boolean is present, every list is an array, timestamps stay as the RFC3339
// strings the server sent (parsed to local time at render, not here).

/** A Library's root folder on disk (`{ id, path }`). */
export interface LibraryRoot {
  id: string;
  path: string;
}

/** The mirror pair EVERY browse row carries (docs/api-contract.md §3.4/§3.5), so
 * a client never has to infer the mark from the screen the viewer arrived
 * through. Both fields are `omitempty` on the wire: absent means the row is
 * LOCAL, and `available` is meaningful only while `linked` is true.
 *
 * Carried by `Library`, `TitleSummary` (and with it Home rows, Collection and
 * Playlist members and the Watchlist), `ShowSummary`, `ArtistSummary`, `Album`,
 * `TrackSummary` and `EpisodeSummary`. NOT carried by `TitleDetail`, which is
 * always reached from a row that says so (issue 14 deviation 2) — the detail
 * screens derive it from the Title's Library instead. */
export interface LinkedMarks {
  /** True when this row lives in a MIRROR of another household's Library
   * (ADR-0056 §1). ABSENT on an ordinary local row — the server omits it — so a
   * server that has never linked sends exactly the wire it always did. */
  linked?: boolean;
  /** Whether the Server that provides the mirror can be reached right now
   * (ADR-0056 §6). Absent on a local row: `false` is a statement about a
   * friend's Server being down and must not be confused with a local row's
   * silence, which is why this is optional rather than defaulted to `true`. */
  available?: boolean;
  /** The sharing Server's display name (ADR-0056 §6) — the provenance a
   * surface names beside the link icon. Present only on a linked row, and it
   * rides the row itself rather than an Admin-only `/links` join, so a Member
   * sees whose shelf this is too. Absent on a local row. */
  linkedServer?: string;
}

/** A Library as `GET /libraries` / `GET /libraries/{id}` return it. */
export interface Library extends LinkedMarks {
  id: string;
  name: string;
  kind: string;
  /** RFC3339; may be absent (server `omitempty`). */
  createdAt?: string;
  rootFolders: LibraryRoot[];
}

/** Response shape of `GET /libraries` (the list is wrapped). */
export interface LibrariesResponse {
  libraries: Library[];
}

// --- Admin: libraries & scanning (issue 06) --------------------------------

/** Request body for `POST /api/v1/libraries` (Admin). `kind` is "movie" today
 * (the only media kind the server builds); `rootFolders` is one or more absolute
 * paths on the server's filesystem, each owned by exactly one Library — a root
 * overlapping another Library's root is rejected with a 409 FOLDER_OVERLAP. */
export interface CreateLibraryInput {
  name: string;
  kind: string;
  rootFolders: string[];
}

/** Request body for `PATCH /api/v1/libraries/{id}` (Admin) — a partial edit. An
 * absent `name` leaves the name unchanged; `addRootFolders` (absent/empty)
 * appends nothing. The kind is fixed at creation and cannot be changed. An added
 * folder overlapping any existing root is rejected with a 409 FOLDER_OVERLAP. */
export interface UpdateLibraryInput {
  name?: string;
  addRootFolders?: string[];
}

/** Options for {@link ApiClient.scanLibrary}: `mode` "full" forces a full
 * re-derivation; absent/"incremental" is the server default (ADR-0008). */
export type ScanMode = "incremental" | "full";

/** Which population an Enrichment pass re-asks (`POST /libraries/{id}/enrich`):
 *
 * - `"new"` — the default. Titles never successfully enriched (`pending`), plus
 *   any whose transient failure has come due for a retry (ADR-0048). This is what
 *   a scan fires automatically, and it deliberately cannot see a settled row.
 * - `"recheck"` — `new` PLUS the SETTLED NON-ANSWERS: `unmatched`, and `failed`
 *   with no retry scheduled ([ADR-0051]). The mode for "the question changed" —
 *   a matching improvement shipped and the rows it was written for will otherwise
 *   never be asked again. A matched item is untouched, so a recheck over a
 *   healthy Library costs nothing.
 * - `"missing"` — `new` PLUS every `unmatched`/`failed` item regardless of
 *   `retryAt`, including one whose scheduled backoff retry is still in the
 *   future — asked now instead of waited out (ADR-0062). A matched item is
 *   untouched.
 * - `"full"` — re-resolve every visible Title. Correct, and on a real library 16x
 *   the requests of a recheck, against a provider that sheds load (ADR-0049).
 */
export type EnrichMode = "new" | "recheck" | "missing" | "full";

/** The summary of a FINISHED enrichment pass. The counts are LEAVES (Movies /
 * Episodes / Tracks); browse parents are enriched as a side effect and not
 * counted. `retrying` is separated from `failed` on purpose (ADR-0048): "8 failed"
 * asks the operator to go and fix eight things, "8 will be retried" tells them to
 * wait. The server omits zero counts (`omitempty`), so every field is optional on
 * the wire.
 *
 * It no longer comes back from the POST. A pass is STARTED, not awaited
 * (ADR-0051's amendment), so the summary arrives on the terminal `enrichProgress`
 * SSE event, or as the `lastPass` of a status read. */
export interface EnrichPassSummaryRaw {
  libraryId?: string;
  total?: number;
  matched?: number;
  unmatched?: number;
  failed?: number;
  disabled?: number;
  retrying?: number;
  /** Which mode that pass ran in, and when it finished. Present on a `lastPass`. */
  mode?: EnrichMode;
  finishedAt?: string;
}

/** An enrichment pass summary with the `omitempty` holes filled (counts → 0). */
export interface EnrichPassSummary {
  libraryId: string;
  total: number;
  matched: number;
  unmatched: number;
  failed: number;
  disabled: number;
  retrying: number;
  mode?: EnrichMode;
  finishedAt?: string;
}

/** How far a running pass has got — the same counters the `enrichProgress` SSE
 * stream carries, so a page that arrives mid-pass can catch up with one read. */
export interface EnrichPassProgressRaw {
  total?: number;
  done?: number;
  matched?: number;
  unmatched?: number;
  failed?: number;
  disabled?: number;
  retrying?: number;
}

/** A library's enrichment-pass state, from `POST` (202) and `GET
 * /libraries/{id}/enrich` — one shape for both, exactly as the scan surface uses
 * one scan status for both.
 *
 * `state` is "running" while a pass is queued or executing and "idle" otherwise.
 * `started` is true only on the POST that actually started the pass — false means
 * one was ALREADY running and this press changed nothing. `lastPass` is the most
 * recent finished pass, held in memory on the server and therefore absent after a
 * restart (a status that outlived the process would be claiming a pass had). */
export interface EnrichPassStateRaw {
  libraryId?: string;
  state?: string;
  mode?: EnrichMode;
  startedAt?: string;
  started?: boolean;
  progress?: EnrichPassProgressRaw;
  lastPass?: EnrichPassSummaryRaw;
}

/** An enrichment-pass state with its `omitempty` holes filled. */
export interface EnrichPassState {
  libraryId: string;
  running: boolean;
  mode?: EnrichMode;
  startedAt?: string;
  started: boolean;
  progress?: EnrichPassProgress;
  lastPass?: EnrichPassSummary;
}

/** A running pass's progress with the `omitempty` holes filled (counts → 0). */
export interface EnrichPassProgress {
  total: number;
  done: number;
  matched: number;
  unmatched: number;
  failed: number;
  disabled: number;
  retrying: number;
}

/** The browsable entity a Targeted scan (ADR-0030) is launched from — the API
 * path segment its `/scan` route hangs off: a Movie Title, a Show, an Album, or
 * an Artist. */
export type TargetedScanEntity = "titles" | "shows" | "albums" | "artists";

/** A library's scan state, from the pollable `GET /libraries/{id}/scan`. */
export type ScanState = "idle" | "running" | "error" | (string & {});

/** The raw `GET|POST /libraries/{id}/scan` response. The server omits the zero
 * counts and absent timestamps/error (`omitempty`); the client normalizes the
 * counts to 0 so the UI can render them unconditionally. */
export interface ScanStatusRaw {
  libraryId: string;
  state: ScanState;
  /** The Library's top-level browsable entry count (Movies / Shows / Albums by
   * kind) — the admin "N titles" summary, distinct from the scanner's leaf
   * `titlesFound`. Present only on the pollable GET status; absent (0) on the
   * transient running responses a scan trigger returns. */
  titleCount?: number;
  titlesFound?: number;
  filesFound?: number;
  errorMessage?: string;
  startedAt?: string;
  finishedAt?: string;
  /** The entity label of a running Targeted scan (ADR-0030), absent for a full
   * Library scan; the admin surface shows "Scanning <scope>…" only while running. */
  scope?: string;
}

/** A scan status with the `omitempty` holes filled (counts → 0): the shape the
 * admin hub and its polling hook consume. */
export interface ScanStatus {
  libraryId: string;
  state: ScanState;
  /** The Library's top-level browsable entry count (Movies / Shows / Albums by
   * kind) — what the admin row shows as "N titles". Distinct from the scanner's
   * leaf `titlesFound` (Episodes for TV, Tracks for music). 0 on a running/never-
   * populated status. */
  titleCount: number;
  titlesFound: number;
  filesFound: number;
  /** Present only when `state === "error"`. */
  errorMessage?: string;
  /** RFC3339 strings, or undefined when the server omitted them. */
  startedAt?: string;
  finishedAt?: string;
  /** The entity label of a running Targeted scan (ADR-0030), absent for a full
   * Library scan; shown as "Scanning <scope>…" only while `state === "running"`. */
  scope?: string;
}

/** A Title summary as it appears in a library grid (`/libraries/{id}/titles`).
 * The RAW server shape: booleans/numbers/timestamps are `omitempty` and may be
 * absent. Components consume {@link TitleSummary} (normalized) instead. */
export interface TitleSummaryRaw extends LinkedMarks {
  id: string;
  kind: string;
  title: string;
  year?: number;
  needsReview?: boolean;
  ambiguous?: boolean;
  tmdbId?: string;
  imdbId?: string;
  /** RFC3339, may be absent. */
  addedAt?: string;
  resumePositionMs?: number;
  watched?: boolean;
  // Enrichment (external-metadata-enrichment): a lean subset on the summary.
  genres?: string[];
  contentRating?: string;
  enrichmentStatus?: EnrichmentStatus;
  /** Opaque per-Title artwork cache-bust token (newest artwork timestamp);
   * absent when the Title has no artwork. Changes only when the served poster
   * could have (a re-fetched image / rescanned local file). */
  artworkVersion?: string;
  /** Present only for an Episode in a Home row (Continue Watching / Up Next /
   * Recently Added): the Show/Season/episode parent context so the card reads as
   * "The Bear · S01E03" rather than a bare episode title. Absent for a Movie. */
  episode?: EpisodeContext;
  /** Present only for a Track in a Home row: the Artist/Album parent context so
   * the card reads as "Radiohead · OK Computer". Absent for a Movie/Episode. */
  track?: TrackContext;
}

/** A Title summary with the `omitempty` holes filled (booleans → false, numbers
 * → 0): the shape components rely on. Note: the summary carries NO artwork flag
 * — whether a poster exists is discovered by the `<img>` load result, so the
 * grid uses an onError placeholder fallback (issue 03 poster strategy). */
export interface TitleSummary extends LinkedMarks {
  id: string;
  kind: string;
  title: string;
  /** 0 when the Title has no year (a needs-review condition). */
  year: number;
  needsReview: boolean;
  ambiguous: boolean;
  tmdbId?: string;
  imdbId?: string;
  /** RFC3339 string, or undefined when the server omitted it. */
  addedAt?: string;
  resumePositionMs: number;
  watched: boolean;
  /** Enriched genres (empty when un-enriched) — drives browse/filter chips. */
  genres: string[];
  contentRating?: string;
  enrichmentStatus?: EnrichmentStatus;
  /** Opaque per-Title artwork cache-bust token (newest artwork timestamp), or
   * undefined when the Title has no artwork — the poster's `<img>` version, so a
   * re-fetched image reloads while a text-only edit leaves the poster untouched. */
  artworkVersion?: string;
  /** Show/Season/episode parent context for an Episode in a Home row (Continue
   * Watching / Up Next / Recently Added); undefined for a Movie or a plain grid
   * entry. Lets the card render "The Bear · S01E03". */
  episode?: EpisodeContext;
  /** Artist/Album parent context for a Track in a Home row; undefined otherwise.
   * Lets the card render "Radiohead · OK Computer". */
  track?: TrackContext;
}

/** Raw `GET /libraries/{id}/titles` response. `nextCursor` is absent on the
 * last page (server `omitempty`). */
export interface TitlesResponseRaw {
  titles: TitleSummaryRaw[];
  nextCursor?: string;
}

/** Normalized titles page: `titles` always an array, `nextCursor` null when
 * there are no more pages (so callers branch on `=== null`, not `undefined`). */
export interface TitlesPage {
  titles: TitleSummary[];
  nextCursor: string | null;
}

// --- Home surface (issue 05) -----------------------------------------------
//
// `GET /home` returns two per-User computed rows: Continue Watching (in-progress
// titles, most-recent first) and Recently Added (newest-added first). Each entry
// is a Title summary in the same shape the grid uses (the server's homeTitleJSON
// is a subset of the summary fields — it carries no watched flag, so Continue
// Watching entries normalize to watched:false and render their resume marker).

/** Raw `GET /home` response: each row is an array of Title summaries (the
 * server omits `watched`/zero `resumePositionMs`; the client normalizes).
 * `upNext` is the TV-only row (the next unwatched Episode in Show order for each
 * Show the User has started); it is empty when no Show is in progress. */
export interface HomeResponseRaw {
  continueWatching?: TitleSummaryRaw[];
  upNext?: TitleSummaryRaw[];
  recentlyAdded?: TitleSummaryRaw[];
  /** The same surface as one ordered list (`features.homeRows`); absent from an
   * older Server. */
  rows?: HomeRowRaw[];
}

export type HomeRowKind =
  | "continueWatching"
  | "upNext"
  | "myList"
  | "recentlyAdded"
  | "discovery";

/** A Discovery row's source: `type` is the Library-browse filter name. */
export interface HomeRowSource {
  type: string;
  value: string;
  displayValue?: string;
  libraryIds: string[];
}

/** Raw Home row: `items` are Show summaries on a TV Discovery row, Title
 * summaries otherwise. */
export interface HomeRowRaw {
  kind: HomeRowKind;
  title: string;
  mediaKind?: "movie" | "tv";
  items?: (TitleSummaryRaw | ShowSummaryRaw)[];
  source?: HomeRowSource;
  total?: number;
}

/** A normalized Home row: exactly one of `titles` / `shows` is populated (`shows`
 * only for a TV Discovery row). */
export interface HomeRow {
  kind: HomeRowKind;
  title: string;
  mediaKind?: "movie" | "tv";
  titles: TitleSummary[];
  shows: ShowSummary[];
  source?: HomeRowSource;
  total?: number;
}

/** Normalized Home rows: each always an array of normalized {@link TitleSummary}.
 * `upNext` is the TV-only computed row (next unwatched Episode per started Show). */
export interface HomeRows {
  continueWatching: TitleSummary[];
  upNext: TitleSummary[];
  recentlyAdded: TitleSummary[];
  /** The server's ordered rows; undefined from a Server without `homeRows`, in
   * which case the three arrays above are rendered. */
  rows?: HomeRow[];
}

/** How a grid is ordered. Maps to the API's `sort=` param (catalog parseSort):
 * `title` → by title (default), `dateAdded` → newest-added first. */
export type TitleSort = "title" | "dateAdded";

/** Options for {@link ApiClient.listTitles}. */
export interface ListTitlesOptions {
  limit?: number;
  cursor?: string | null;
  sort?: TitleSort;
  /** A Library-browse filter, sent as `filter[type]=value`. */
  filter?: BrowseFilter;
}

/** An applied Library-browse filter (`filter[genre|studio|network|decade|person]`). */
export interface BrowseFilter {
  type: string;
  value: string;
}

/** An elementary Stream inside a File (video/audio/subtitle; FFmpeg's sense). */
export interface Stream {
  index: number;
  kind: string;
  codec: string;
  language?: string;
  width: number;
  height: number;
  channels: number;
  isDefault: boolean;
}

/** One embedded audio Stream of a File, labeled for the player's Audio menu
 * (audio-streams/01). `id` is the stable selector later slices pass back as
 * `audioStreamId`; `language` is ISO-639-1 ("" = Unknown); `layout` is the
 * familiar surround label ("Stereo"/"5.1"/"7.1"); `label` is the ready menu
 * string (language + layout, or a title tag like "Director's Commentary"). Per
 * CONTEXT.md this is the audio Stream itself, not a coined "Audio track". */
export interface AudioStream {
  id: string;
  index: number;
  codec: string;
  language?: string;
  channels?: number;
  layout?: string;
  isDefault: boolean;
  commentary?: boolean;
  label: string;
}

/** One selectable video Stream of a File, labeled for the player's Video menu
 * (selectable-video/01, ADR-0025) — the video parallel of {@link AudioStream}.
 * `id` is the stable selector a switch passes back as `videoStreamId`; `label` is
 * the ready menu string (the embedded title tag like "Black & White"/"Colour",
 * else a resolution token like "1080p"/"4K"); `width`/`height` carry the
 * resolution. `isDefault` on the playback Decision is the capability-then-quality
 * pick the server resolved (not the container disposition). Per CONTEXT.md this is
 * the video Stream itself, not a coined "Video track"; cover-art Streams excluded. */
export interface VideoStream {
  id: string;
  index: number;
  codec: string;
  language?: string;
  width?: number;
  height?: number;
  isDefault: boolean;
  label: string;
}

/** One physical File on disk (raw server shape; numbers/`missing` omitempty). */
export interface FileRaw {
  id: string;
  path: string;
  container: string;
  videoCodec?: string;
  audioCodec?: string;
  width?: number;
  height?: number;
  bitrate?: number;
  durationMs?: number;
  sizeBytes?: number;
  missing?: boolean;
  streams?: Stream[];
  audioStreams?: AudioStream[];
  videoStreams?: VideoStream[];
}

/** A File with holes normalized (numbers → 0, `missing` → false, streams → []). */
export interface MediaFile {
  id: string;
  path: string;
  container: string;
  videoCodec?: string;
  audioCodec?: string;
  width: number;
  height: number;
  bitrate: number;
  durationMs: number;
  sizeBytes: number;
  missing: boolean;
  streams: Stream[];
  /** The File's embedded audio Streams, labeled for the Audio menu. */
  audioStreams: AudioStream[];
  /** The File's non-cover-art video Streams, labeled for the Video menu
   * (selectable-video/01). `isDefault` reflects the container disposition at
   * browse time (the catalog projection passes no capability-resolved pick). */
  videoStreams: VideoStream[];
}

/** An Edition (a quality/cut of a Title) with its Files. */
export interface EditionRaw {
  id: string;
  name: string;
  files?: FileRaw[];
}

export interface Edition {
  id: string;
  name: string;
  files: MediaFile[];
}

/** Where to fetch a Title's artwork bytes for a role (poster|background). The
 * `url` is same-origin and authenticated by the media cookie — used directly as
 * an `<img src>` (no JS header). `source` is "local" or "fetched"; local wins
 * over fetched at serve time (external-metadata-enrichment). */
export interface Artwork {
  role: string;
  url: string;
  path: string;
  source?: string;
}

/** One enriched cast/crew member on a Title detail. `kind` is "cast" | "crew";
 * `character` is the role played (cast only). `personId` is the provider-
 * namespaced person ref ("tmdb:<id>", absent when the provider supplied none) —
 * the client builds the headshot URL from it (a member with no ref/photo shows a
 * placeholder). `photoVersion` is an opaque cache-bust token for the headshot
 * (absent when there's no cached photo), analogous to a poster's version
 * (cast-photos/01). */
export interface Credit {
  person: string;
  role?: string;
  character?: string;
  kind?: string;
  personId?: string;
  photoVersion?: string;
}

/** A Title's enrichment status (external-metadata-enrichment): pending (scanned,
 * not yet enriched), matched, unmatched (no external record), failed (provider
 * errored), disabled (no provider configured). Absent on an un-enriched server.
 *
 * `failed` does NOT mean the item needs a human. A transient provider failure is
 * recorded `failed` with a retry scheduled, and the server keeps only the parked
 * and the escalated ones on the attention list (ADR-0048) — so read the list, not
 * this field, to decide whether something is waiting on the Admin. */
export type EnrichmentStatus =
  | "pending"
  | "matched"
  | "unmatched"
  | "failed"
  | "disabled"
  | (string & {});

/** Raw `GET /titles/{id}` response (nested Editions → Files → Streams). The
 * enrichment fields are absent (`omitempty`) on an un-enriched Title. */
export interface TitleDetailRaw {
  id: string;
  /** The Library this Title belongs to; drives the detail's parent "Back" link
   * for a Movie. */
  libraryId: string;
  kind: string;
  title: string;
  year?: number;
  needsReview?: boolean;
  ambiguous?: boolean;
  hidden?: boolean;
  tmdbId?: string;
  imdbId?: string;
  resumePositionMs?: number;
  watched?: boolean;
  addedAt?: string;
  editions?: EditionRaw[];
  extras?: unknown[];
  artwork?: Artwork[];
  /** Opaque per-Title artwork cache-bust token (newest artwork timestamp); absent
   * when the Title has no artwork. Appended to the hero's Logo/Background URLs
   * so a re-fetched/picked image reloads in place. */
  artworkVersion?: string;
  /** Every selectable Subtitle track the Title offers, from all sources (embedded
   * Streams + sidecar/fetched rows), deduped and labeled by the server (ADR-0020).
   * Non-nil; empty when the Title has none. */
  subtitles: SubtitleTrack[];
  // Enrichment (external-metadata-enrichment): descriptive decoration.
  overview?: string;
  tagline?: string;
  contentRating?: string;
  releaseDate?: string;
  runtimeMinutes?: number;
  studio?: string;
  genres?: string[];
  cast?: Credit[];
  enrichmentStatus?: EnrichmentStatus;
  /** Descriptive fields an Admin hand-edited and Locked (CONTEXT.md): re-enrich
   * skips them. Absent (server `omitempty`) when nothing is locked. */
  lockedFields?: string[];
  /** Canonical enriched display title (Episode/Track); display only — `title`
   * stays the parsed identity value. Absent when there is no enriched title. */
  displayTitle?: string;
  /** Present only for an Episode (kind "episode"): Show/Season/episode context. */
  episode?: EpisodeContext;
  /** Present only for a Track (kind "track"): Artist/Album/disc/track context. */
  track?: TrackContext;
}

/** Body of PUT /titles/{id}/metadata: a hand-edit that writes + Locks each
 * supplied field. Every field is optional — only the ones sent are written and
 * locked. `lockArtwork` pins artwork roles ("poster"/"background"). */
export interface MetadataEditInput {
  overview?: string;
  tagline?: string;
  title?: string;
  contentRating?: string;
  releaseDate?: string;
  runtimeMinutes?: number;
  studio?: string;
  genres?: string[];
  cast?: Credit[];
  lockArtwork?: string[];
}

// --- TV browse surface (issue tv-music/01) ---------------------------------
//
// A TV Library's GET /libraries/{id}/titles returns SHOWS (not Titles); the
// client branches on `library.kind` to render the Show grid → Seasons/Episodes.
// These mirror the server's JSON (tv_handlers.go); `omitempty` holes are filled
// by the normalize layer so components see consistent shapes.

/** Raw Show summary from a TV Library's `/libraries/{id}/titles`. */
export interface ShowSummaryRaw extends LinkedMarks {
  id: string;
  /** The Library this Show belongs to; drives the Show detail's parent "Back"
   * link. */
  libraryId: string;
  kind: string; // "show"
  title: string;
  year?: number;
  needsReview?: boolean;
  tmdbId?: string;
  imdbId?: string;
  addedAt?: string;
  /** Per-User count of unwatched Episodes; absent (server `omitempty`) when 0. */
  unwatchedEpisodeCount?: number;
  // Enrichment (issue 03): descriptive fields + fetched artwork URLs, all absent
  // (server `omitempty`) on an un-enriched Show.
  overview?: string;
  genres?: string[];
  contentRating?: string;
  network?: string;
  enrichmentStatus?: EnrichmentStatus;
  posterUrl?: string;
  backgroundUrl?: string;
  logoUrl?: string;
  // Edit-item surface (item-editing/02): on the Show DETAIL only — which fields are
  // Locked and which Enrichment override is in effect (absent on the lean grid).
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
  /** The Show's series main cast (cast-photos/02) — same shape a Title's cast has,
   * so the Show detail renders the same headshot strip. Absent on the grid / when
   * no cast was captured. */
  cast?: Credit[];
}

/** A Show summary with holes filled — the TV grid entry. */
export interface ShowSummary extends LinkedMarks {
  id: string;
  /** The Library this Show belongs to — the Show detail's parent "Back" link
   * returns to its owning Library. */
  libraryId: string;
  kind: string;
  title: string;
  year: number;
  needsReview: boolean;
  tmdbId?: string;
  imdbId?: string;
  addedAt?: string;
  /** Per-User unwatched-Episode count (0 when fully watched / none) — the
   * Show-poster watched affordance, analogous to a Movie's resume marker. */
  unwatchedEpisodeCount: number;
  /** Enriched synopsis (issue 03), "" when un-enriched. */
  overview: string;
  /** Enriched genres, [] when un-enriched. */
  genres: string[];
  contentRating?: string;
  network?: string;
  enrichmentStatus?: EnrichmentStatus;
  /** Fetched poster/backdrop/logo URLs (same-origin, media-cookie authed),
   * undefined when Enrichment fetched none. */
  posterUrl?: string;
  backgroundUrl?: string;
  logoUrl?: string;
  /** Locked fields + active Enrichment override (item-editing/02), on the detail. */
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
  /** The Show's series main cast (cast-photos/02), [] when un-enriched / none. On
   * the Show detail only; drives the same cast strip the Movie detail uses. */
  cast: Credit[];
}

/** Raw `GET /libraries/{id}/titles` for a TV Library. */
export interface ShowsResponseRaw {
  shows?: ShowSummaryRaw[];
  nextCursor?: string;
}

/** Normalized Shows page: `shows` always an array; `nextCursor` null on the last
 * page (callers stop paginating on null). */
export interface ShowsPage {
  shows: ShowSummary[];
  nextCursor: string | null;
}

/** Raw Season from `GET /shows/{id}/seasons`. */
export interface SeasonRaw {
  id: string;
  showId: string;
  seasonNumber: number;
  specials?: boolean;
  episodeCount?: number;
  /** Fetched Season poster URL (issue 03), absent when none. */
  posterUrl?: string;
}

/** A Season with holes filled. seasonNumber 0 / `specials` true = Specials. */
export interface Season {
  id: string;
  showId: string;
  seasonNumber: number;
  specials: boolean;
  episodeCount: number;
  /** Fetched Season poster URL, undefined when Enrichment fetched none. */
  posterUrl?: string;
}

/** The resume-point mode (ADR-0028): `inProgress` = the anchor Episode is still
 * mid-play, so the detail page offers Continue + Restart; `next` = a fresh next
 * Episode, so a single Play (from 0). */
export type ResumePointMode = "inProgress" | "next";

/** Raw resume-point Episode on `GET /shows/{id}/seasons` — present only for a
 * STARTED, not-fully-watched Show. */
export interface ResumePointRaw {
  id: string;
  kind: string; // "episode"
  seasonId: string;
  seasonNumber: number;
  episodeNumber?: number;
  episodeLabel?: string;
  title: string;
  overview?: string;
  resumePositionMs?: number;
  durationMs?: number;
  mode: ResumePointMode;
  enrichmentStatus?: EnrichmentStatus;
  stillUrl?: string;
}

/** The Show's resume point (ADR-0028): the Episode the detail page surfaces as its
 * next-episode block, with the `mode` that selects the controls (Continue+Restart
 * vs. a single Play). `seasonId` is enough to build the cross-season show-from-here
 * Queue with this Episode as the head. Null for a not-started or fully-watched Show. */
export interface ResumePoint {
  id: string;
  kind: string;
  seasonId: string;
  seasonNumber: number;
  episodeNumber: number;
  /** A date / "Episode N" for a degraded-offline episode, else "". */
  episodeLabel: string;
  title: string;
  /** Episode synopsis, "" when un-enriched. */
  overview: string;
  /** Where Continue seeks (the in-progress anchor's stored resume); 0 for `next`. */
  resumePositionMs: number;
  /** The Episode's playable duration (ms); with resumePositionMs it drives the
   * in-progress Continue progress bar + minutes-remaining label. 0 when unknown. */
  durationMs: number;
  mode: ResumePointMode;
  enrichmentStatus?: EnrichmentStatus;
  stillUrl?: string;
}

/** Raw `GET /shows/{id}/seasons` response: the Show plus its Seasons. */
export interface ShowSeasonsResponseRaw {
  show: ShowSummaryRaw;
  seasons?: SeasonRaw[];
  resumePoint?: ResumePointRaw | null;
}

/** Normalized Show + Seasons. `resumePoint` is null for a not-started or
 * fully-watched Show (told apart by `show.unwatchedEpisodeCount`). */
export interface ShowSeasons {
  show: ShowSummary;
  seasons: Season[];
  resumePoint: ResumePoint | null;
}

/** Raw Episode summary from `GET /seasons/{id}/episodes`. */
export interface EpisodeSummaryRaw extends LinkedMarks {
  id: string;
  kind: string; // "episode"
  title: string;
  seasonNumber: number;
  episodeNumber?: number;
  episodeLabel?: string;
  needsReview?: boolean;
  resumePositionMs?: number;
  watched?: boolean;
  addedAt?: string;
  // Enrichment (issue 03): title above already prefers the canonical name.
  overview?: string;
  enrichmentStatus?: EnrichmentStatus;
  stillUrl?: string;
}

/** An Episode summary with holes filled — one row in a Season's episode list.
 * `title` is the display title (the canonical enriched name when present). */
export interface EpisodeSummary extends LinkedMarks {
  id: string;
  kind: string;
  title: string;
  seasonNumber: number;
  episodeNumber: number;
  /** A date / "Episode N" for a degraded-offline episode, else "". */
  episodeLabel: string;
  needsReview: boolean;
  resumePositionMs: number;
  watched: boolean;
  addedAt?: string;
  /** Enriched synopsis, "" when un-enriched. */
  overview: string;
  enrichmentStatus?: EnrichmentStatus;
  /** Episode still image URL, undefined when none was fetched. */
  stillUrl?: string;
}

/** Raw `GET /seasons/{id}/episodes` response: the Season plus its Episodes. */
export interface SeasonEpisodesResponseRaw {
  season: SeasonRaw;
  episodes?: EpisodeSummaryRaw[];
}

/** Normalized Season + Episodes. */
export interface SeasonEpisodes {
  season: Season;
  episodes: EpisodeSummary[];
}

/** An Episode's Show/Season/episode parent context, attached to its
 * {@link TitleDetail} (present only for an Episode; undefined for a Movie). */
export interface EpisodeContext {
  showId: string;
  showTitle: string;
  showYear?: number;
  seasonId: string;
  seasonNumber: number;
  episodeNumber?: number;
  episodeLabel?: string;
}

// --- Music browse surface (issue tv-music/03) ------------------------------
//
// A Music Library's GET /libraries/{id}/titles returns ARTISTS (not Titles); the
// client branches on `library.kind` to render the Artist list → Albums → Tracks.
// These mirror the server's JSON (music_handlers.go); `omitempty` holes are
// filled by the normalize layer so components see consistent shapes.

/** Raw Artist summary from a Music Library's `/libraries/{id}/titles`. */
export interface ArtistSummaryRaw extends LinkedMarks {
  id: string;
  /** The Music Library this Artist belongs to; drives the Artist detail's parent
   * "Back" link. */
  libraryId: string;
  kind: string; // "artist"
  name: string;
  // Enrichment (issue 03): bio (overview) + genres + a fetched image URL, all
  // absent on an un-enriched Artist. Set on the Artist detail, not the lean list.
  overview?: string;
  genres?: string[];
  enrichmentStatus?: EnrichmentStatus;
  artworkUrl?: string;
  /** fanart.tv Background + ClearLOGO (like a Show/Movie), absent when not fetched.
   * Set on the Artist detail; the lean list carries only artworkUrl. */
  backgroundUrl?: string;
  logoUrl?: string;
  // Edit-item surface (item-editing/02): on the Artist DETAIL only.
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
}

/** An Artist summary — the Music list entry (and the Artist detail header). */
export interface ArtistSummary extends LinkedMarks {
  id: string;
  /** The Music Library this Artist belongs to — the Artist detail's parent
   * "Back" link returns to its owning Library. */
  libraryId: string;
  kind: string;
  name: string;
  /** Enriched bio, "" when un-enriched. */
  overview: string;
  /** Enriched genres, [] when un-enriched. */
  genres: string[];
  enrichmentStatus?: EnrichmentStatus;
  /** Fetched artist image URL, undefined when none. */
  artworkUrl?: string;
  /** fanart.tv Background + ClearLOGO, undefined when not fetched. The detail pins
   * backgroundUrl behind the screen and leads the hero with logoUrl. */
  backgroundUrl?: string;
  logoUrl?: string;
  /** Locked fields + active Enrichment override (item-editing/02), on the detail. */
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
}

/** Raw `GET /libraries/{id}/titles` for a Music Library. */
export interface ArtistsResponseRaw {
  artists?: ArtistSummaryRaw[];
  nextCursor?: string;
}

/** Normalized Artists page: `artists` always an array; `nextCursor` null on the
 * last page (callers stop paginating on null). */
export interface ArtistsPage {
  artists: ArtistSummary[];
  nextCursor: string | null;
}

/** Raw Album from `GET /artists/{id}/albums`. */
export interface AlbumRaw extends LinkedMarks {
  id: string;
  artistId: string;
  /** Parent Artist's display name, for the album header's artist link. Absent
   * (omitempty) when the server couldn't resolve the Artist row. */
  artistName?: string;
  title: string;
  year?: number;
  hasArtwork?: boolean;
  /** Cover cache-bust token (newest fetched-cover timestamp); absent for a
   * local-only cover. Appended to the cover URL so a re-enriched cover reloads. */
  artworkVersion?: string;
  /** Normalized release type from tags ("album", "single", "ep", …); absent
   * (omitempty) when untagged. Non-album types render a badge so a Single that
   * shares its title with an LP is tellable apart (ADR-0038). */
  releaseType?: string;
  trackCount?: number;
  // Enrichment (issue 03): genres + status. hasArtwork above is true for a local
  // OR a fetched cover (local wins at serve time).
  genres?: string[];
  enrichmentStatus?: EnrichmentStatus;
  // Edit-item surface (item-editing/02): on the Album DETAIL only.
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
  /** The caller has favorited this Album — on the Album DETAIL only. */
  isFavorite?: boolean;
}

/** An Album with holes filled. */
export interface Album extends LinkedMarks {
  id: string;
  artistId: string;
  /** Parent Artist's display name, "" when the server couldn't resolve it. */
  artistName: string;
  title: string;
  year: number;
  hasArtwork: boolean;
  /** Cover cache-bust token (newest fetched-cover timestamp), or undefined for a
   * local-only cover — appended to the cover URL so a re-enriched cover reloads. */
  artworkVersion?: string;
  /** Normalized release type from tags ("album", "single", "ep", …), "" when
   * untagged. Non-album types render a badge (ADR-0038). */
  releaseType: string;
  trackCount: number;
  /** Enriched genres, [] when un-enriched. */
  genres: string[];
  enrichmentStatus?: EnrichmentStatus;
  /** Locked fields + active Enrichment override (item-editing/02), on the detail. */
  lockedFields?: string[];
  enrichmentOverride?: EntityEnrichmentOverride;
  /** The caller has favorited this Album (detail only; false elsewhere). */
  isFavorite?: boolean;
}

/** Raw `GET /artists/{id}/albums` response: the Artist plus its Albums. */
export interface ArtistAlbumsResponseRaw {
  artist: ArtistSummaryRaw;
  albums?: AlbumRaw[];
}

/** Normalized Artist + Albums. */
export interface ArtistAlbums {
  artist: ArtistSummary;
  albums: Album[];
}

/** Raw Track summary from `GET /albums/{id}/tracks`. */
export interface TrackSummaryRaw extends LinkedMarks {
  id: string;
  kind: string; // "track"
  title: string;
  discNumber?: number;
  trackNumber?: number;
  /** Playable length in ms (the Track's file duration); absent/0 when no file is
   * indexed yet. */
  durationMs?: number;
  needsReview?: boolean;
  resumePositionMs?: number;
  watched?: boolean;
  // Enrichment (issue 03): title above already prefers a canonical name where the
  // tag title was sparse; overview is the track synopsis.
  overview?: string;
  enrichmentStatus?: EnrichmentStatus;
  /** The caller has favorited this Track. */
  isFavorite?: boolean;
}

/** A Track summary with holes filled — one row in an Album's track list. */
export interface TrackSummary extends LinkedMarks {
  id: string;
  kind: string;
  title: string;
  discNumber: number;
  trackNumber: number;
  /** Playable length in ms (the Track's file duration), 0 when not yet indexed. */
  durationMs: number;
  needsReview: boolean;
  resumePositionMs: number;
  watched: boolean;
  /** Enriched synopsis, "" when un-enriched. */
  overview: string;
  enrichmentStatus?: EnrichmentStatus;
  /** The caller has favorited this Track. Optional so fixtures predating
   * Favorites still type-check; the normalizer always fills it. */
  isFavorite?: boolean;
}

/** One entry of `GET /favorites`: a favorited Album or Track, with enough context
 * for the music rail to render and link it. Cover art is the (parent) Album's. */
export interface Favorite {
  kind: "album" | "track";
  /** The Album id or the Track's Title id. */
  id: string;
  title: string;
  artistId: string;
  artistName: string;
  albumId: string;
  albumTitle: string;
  hasArtwork: boolean;
  artworkVersion?: string;
}

/** Raw `GET /favorites` response. */
export interface FavoritesResponseRaw {
  favorites?: Favorite[];
}

/** Raw `GET /albums/{id}/tracks` response: the Album plus its Tracks. */
export interface AlbumTracksResponseRaw {
  album: AlbumRaw;
  tracks?: TrackSummaryRaw[];
}

/** Normalized Album + Tracks (in disc/track order). */
export interface AlbumTracks {
  album: Album;
  tracks: TrackSummary[];
}

/** A Track's Artist/Album/disc/track parent context, attached to its
 * {@link TitleDetail} (present only for a Track; undefined otherwise). */
export interface TrackContext {
  artistId: string;
  artistName: string;
  albumId: string;
  albumTitle: string;
  albumYear?: number;
  discNumber?: number;
  trackNumber?: number;
  /** The album cover's cache-bust token; absent for a local-only cover. */
  albumArtworkVersion?: string;
}

// --- Collections surface (collections-playlists-ui issue 01) ----------------
//
// An Admin-curated, shared grouping of Titles, read-only here (curation is issue
// 02). Reads are any authenticated User and are access-filtered per viewer: a
// Collection with zero VISIBLE members is hidden from a non-Admin (absent from
// the list, 404 on detail). The detail's members come back in the EXACT same
// `titleSummaryJSON` shape a browse grid uses (the backend's decoration-parity
// guarantee), so the client REUSES {@link TitleSummary} and the existing title
// normalization — member cards drop into PosterTile unchanged. These mirror the
// server's JSON (collection_handlers.go); `omitempty` holes (description, the
// timestamps, posterUrl) are filled by the normalize layer.

/** Raw `GET /collections` card: the Collection plus its per-viewer list
 * metadata. `description`/`posterUrl`/timestamps are absent when empty (server
 * `omitempty`); `memberCount` is always present. */
export interface CollectionSummaryRaw {
  id: string;
  name: string;
  description?: string;
  createdAt?: string;
  updatedAt?: string;
  memberCount: number;
  /** The representative member's poster-artwork URL (same-origin, media-cookie
   * authed), absent when the Collection has no visible members. */
  posterUrl?: string;
}

/** A Collection card with its `omitempty` holes filled (description → ""): one
 * entry in the Collections list. `memberCount` and `posterUrl` are computed for
 * the calling viewer (a restricted member never contributes). */
export interface CollectionSummary {
  id: string;
  name: string;
  /** Optional blurb, "" when the Collection has none. */
  description: string;
  /** Number of members VISIBLE to the calling viewer. */
  memberCount: number;
  /** The representative member's poster URL, or undefined when the Collection
   * has no visible member to draw a poster from. */
  posterUrl?: string;
}

/** Raw `GET /collections` response (the list is wrapped). */
export interface CollectionsResponseRaw {
  collections?: CollectionSummaryRaw[];
}

/** Raw `GET /collections/{id}` response: the Collection plus its resolved member
 * Titles, each decorated identically to a browse-list summary. */
export interface CollectionDetailRaw {
  id: string;
  name: string;
  description?: string;
  createdAt?: string;
  updatedAt?: string;
  memberCount: number;
  members?: TitleSummaryRaw[];
}

/** A Collection's detail with holes filled (description → "", members → an array
 * of normalized {@link TitleSummary}). The members reuse the browse summary
 * shape, so the detail renders them with PosterTile/the grid unchanged. */
export interface CollectionDetail {
  id: string;
  name: string;
  /** Optional blurb, "" when the Collection has none. */
  description: string;
  memberCount: number;
  /** The visible member Titles (access/Missing-filtered server-side), in the
   * server's stable order. */
  members: TitleSummary[];
}

// --- Collection curation (collections-playlists-ui issue 02) -----------------
//
// The Admin-scope write surface for Collections (server-enforced; the UI gate on
// `useAuth().isAdmin` is convenience). The create/update endpoints return the bare
// Collection (collectionJSON) — id/name/description + timestamps, WITHOUT the
// per-viewer member count/poster the list and detail GETs carry — so they map to a
// lean {@link Collection}, distinct from {@link CollectionSummary}/{@link
// CollectionDetail}. add/remove-items and delete are 204 → void.

/** Request body for `POST /api/v1/collections` (Admin): create a Collection. A
 * blank `name` is rejected (400 BAD_REQUEST). `description` is optional. */
export interface CreateCollectionInput {
  name: string;
  description?: string;
}

/** Request body for `PUT /api/v1/collections/{id}` (Admin): rename and/or
 * re-describe a Collection. A blank `name` is rejected (400 BAD_REQUEST). */
export interface UpdateCollectionInput {
  name: string;
  description?: string;
}

/** Raw `POST`/`PUT /api/v1/collections[/{id}]` result — the bare Collection.
 * `description` and the timestamps are absent when empty (server `omitempty`).
 * Carries NO member count/poster (the list/detail GETs compute those per-viewer). */
export interface CollectionRaw {
  id: string;
  name: string;
  description?: string;
  createdAt?: string;
  updatedAt?: string;
}

/** A bare Collection (id/name/description) with its `omitempty` holes filled
 * (description → ""), as create/update return it. Distinct from {@link
 * CollectionSummary} (which adds the per-viewer member count + poster) and {@link
 * CollectionDetail} (which adds the member Titles). */
export interface Collection {
  id: string;
  name: string;
  /** Optional blurb, "" when the Collection has none. */
  description: string;
}

// --- Playlists surface (collections-playlists-ui issue 03) ------------------
//
// User-owned, PRIVATE, ORDERED, single-media-kind queues. Every /playlists route
// is owner == caller (no Admin override); a non-owner — including an Admin — is
// hidden a 404, exactly like another User's playback session. A Playlist member
// carries the EXACT same titleSummary fields a browse grid shows (decoration
// parity) PLUS an `itemId` (the playlist-item id) so duplicate entries are
// distinguishable and removable by position. A Playlist is created untyped; the
// FIRST appended Title fixes its `kind` (movie/tv/music) — until then `kind` is
// "" (the server omits it). These mirror the server's JSON
// (playlist_handlers.go); the normalize layer fills the `omitempty` holes.

/** Raw `GET /playlists` card: the Playlist plus its raw item count. `kind` is
 * absent while the Playlist is still untyped (server `omitempty`); the
 * timestamps are likewise absent when empty. */
export interface PlaylistSummaryRaw {
  id: string;
  kind?: string;
  name: string;
  createdAt?: string;
  updatedAt?: string;
  itemCount: number;
}

/** A Playlist card with its `omitempty` holes filled (kind → "" while untyped):
 * one entry in the caller's Playlists list. `itemCount` is the entry count. */
export interface PlaylistSummary {
  id: string;
  name: string;
  /** "movie" | "tv" | "music", or "" while the Playlist is still untyped (empty
   * until its first item fixes the kind). */
  kind: string;
  itemCount: number;
}

/** Raw `GET /playlists` response (the list is wrapped). */
export interface PlaylistsResponseRaw {
  playlists?: PlaylistSummaryRaw[];
}

/** Raw `POST`/`PUT /playlists[/{id}]` result — the bare Playlist (no item
 * count/members). `kind` is absent while untyped; timestamps absent when empty. */
export interface PlaylistRaw {
  id: string;
  kind?: string;
  name: string;
  createdAt?: string;
  updatedAt?: string;
}

/** A bare Playlist (id/name/kind), as create/rename return it. Distinct from
 * {@link PlaylistSummary} (which adds the item count) and {@link PlaylistDetail}
 * (which adds the ordered members). */
export interface Playlist {
  id: string;
  name: string;
  /** "movie" | "tv" | "music", or "" while the Playlist is still untyped. */
  kind: string;
}

/** Raw `GET /playlists/{id}` member: a browse-grid titleSummary PLUS the
 * playlist-item id (so duplicates are distinguishable / removable). */
export interface PlaylistMemberRaw extends TitleSummaryRaw {
  itemId: string;
}

/** A resolved, ordered Playlist member: the existing {@link TitleSummary} (so the
 * card drops into PosterTile unchanged) PLUS the `itemId` — the playlist-item id
 * by which a single entry is removed (so removing one duplicate leaves the
 * other). */
export type PlaylistMember = TitleSummary & { itemId: string };

/** Raw `GET /playlists/{id}` response: the Playlist plus its resolved member
 * Titles in POSITION order, each decorated identically to a browse-list summary
 * and tagged with its item id. */
export interface PlaylistDetailRaw {
  id: string;
  kind?: string;
  name: string;
  createdAt?: string;
  updatedAt?: string;
  memberCount: number;
  members?: PlaylistMemberRaw[];
}

/** A Playlist's detail with holes filled (kind → "" while untyped, members → an
 * array of normalized {@link PlaylistMember}). The members are in the server's
 * POSITION order; the screen renders them in that order with PosterTile/the grid
 * unchanged. */
export interface PlaylistDetail {
  id: string;
  name: string;
  kind: string;
  memberCount: number;
  /** The visible member Titles (access/Missing-filtered server-side) in position
   * order, each tagged with its playlist-item id. */
  members: PlaylistMember[];
}

// --- Playback surface (issue 04) -------------------------------------------
//
// The Capability profile is split into a static device profile (what the
// browser can demux/decode, derived from canPlayType/MediaSource at runtime)
// and per-request constraints (a bitrate/resolution cap). The server merges the
// two to pick a tier: `directPlay` (progressive <video>), `directStream`/
// `transcode` (HLS via hls.js / native HLS), a 503 SERVER_BUSY when the
// transcode cap is full (details.suggestedMaxBitrate), or a 501
// TRANSCODE_REQUIRED only for a genuinely unplayable Title.

/** A video codec the browser can decode, with its per-codec ceilings. Mirrors
 * the server's `videoCodecs[]` entry (docs/api-contract.md "Device profile"). */
export interface VideoCodecSupport {
  codec: string;
  maxLevel?: string;
  maxResolution?: string;
  hdr?: string[];
}

/** The static device profile sent on a playback request: the containers/codecs
 * the browser actually supports. Derived from the browser at call time
 * (see ../player/capabilities.ts), not hand-written. */
export interface DeviceProfile {
  containers: string[];
  videoCodecs: VideoCodecSupport[];
  audioCodecs: string[];
  maxAudioChannels: number;
  textSubtitleFormats: string[];
  /** This client plays a copied HEVC video inside MPEG-TS HLS segments. True on
   * the hls.js (MSE) path — hls.js ≥ 1.6 demuxes HEVC-in-TS itself, and the TS
   * pipeline's dictated cuts give the exact playlists strict MSE playback needs.
   * False/absent on the native-HLS path (Apple requires HEVC in fMP4). */
  hevcInMpegts?: boolean;
}

/** Per-request session constraints (network/quality caps). */
export interface PlaybackConstraints {
  maxBitrate?: number;
  maxResolution?: string;
  preferredAudioLang?: string;
  preferredSubtitleLang?: string;
}

/** Options for {@link ApiClient.startPlayback}: the capability profile plus an
 * optional resume start position (ms) and a forced editionId. */
export interface StartPlaybackOptions {
  deviceProfile: DeviceProfile;
  constraints: PlaybackConstraints;
  /** Resume offset in ms the server records on the session; the player still
   * seeks the <video> itself (the stream is a full progressive file). */
  startPosition?: number;
  editionId?: string;
  /** Selects an IMAGE Subtitle track to burn into the video frames (ADR-0020,
   * subtitles/04). Setting it escalates negotiation to the transcode tier (which
   * is governed — it can return SERVER_BUSY) with the sub burned in. The player
   * sends it when the viewer picks an image track from the captions menu (a fresh
   * negotiation that restarts the session). Omit for text/no subtitle. */
  burnSubtitleId?: string;
  /** Selects the audio Stream to deliver (audio-streams/02, ADR-0022), exactly
   * parallel to {@link burnSubtitleId}: a fresh negotiation, never a session-mutate.
   * A non-default pick escalates a direct-play File to the remux tier (direct play
   * carries only the default audio); a codec the browser can't decode escalates to a
   * governed transcode (SERVER_BUSY at the cap). The player sends it when the viewer
   * picks a non-default track from the Audio menu on a direct-play session (the one
   * escalating switch — on the HLS tiers switching is in-band, no re-negotiation).
   * Omit to take the server-resolved default audio. */
  audioStreamId?: string;
  /** Selects the video Stream to deliver (selectable-video/02, ADR-0025). Unlike
   * audio, there is no in-band video rendition in HLS, so EVERY non-default pick is
   * a fresh negotiation that restarts the session (the image-subtitle model): a
   * non-default pick escalates a direct-play File to HLS remux (mapped `-map 0:v:N`),
   * and a Stream the browser can't decode escalates to a governed transcode
   * (SERVER_BUSY at the cap). The player sends it when the viewer picks a track from
   * the Video menu. Omit to take the server-resolved capability-then-quality default. */
  videoStreamId?: string;
  /** Force Remux (appletv-web-parity §10, playback-remux-selected): asks the server
   * to trim a File that would otherwise directPlay down to a lean, copy-only
   * directStream carrying just the selected video + audio Stream (bandwidth saving
   * without a transcode — it never consumes a transcode cap slot). A no-op when the
   * session already remuxes/transcodes for another reason. Send ONLY when the server
   * advertises `features.remuxSelectedOnly` (a server without the route rejects the
   * unknown field); omit for today's behaviour. */
  remuxSelectedOnly?: boolean;
}

/** A selected elementary stream in a playback decision (raw server shape;
 * numbers are `omitempty`). */
export interface DecisionStream {
  index: number;
  codec: string;
  language?: string;
  width?: number;
  height?: number;
  channels?: number;
}

/** A playback decision from `POST /titles/{id}/playback`. `tier` selects how the
 * player consumes `streamUrl`:
 *   - `directPlay` → progressive byte-range URL → straight into `<video src>`;
 *   - `directStream` / `transcode` → HLS media-playlist URL → loaded via hls.js
 *     (MSE) on Chrome/Firefox/Edge, or set as `<video src>` on Safari (native
 *     HLS).
 * Either way `streamUrl` is same-origin and the media cookie authenticates it
 * (and, for HLS, its segments), so no JS Authorization header is needed. */
export type PlaybackTier = "directPlay" | "directStream" | "transcode" | (string & {});

/** One selectable Subtitle track on a playback decision (ADR-0020), the union of
 * every source a viewer can turn on for the played File. `id` selects the track;
 * `source` is embedded|sidecar|fetched; `kind` is text|image; `language` is
 * ISO-639-1 ("" = Unknown); `label` is the ready menu string. `url` is the
 * out-of-band WebVTT endpoint for a deliverable TEXT track — the player drops it
 * into a <track>; image tracks (burn-in, a later slice) and unconvertible text
 * carry no url. */
export interface SubtitleTrack {
  id: string;
  source: string;
  kind: "text" | "image" | (string & {});
  language?: string;
  forced: boolean;
  label: string;
  url?: string;
}

/** One external-provider subtitle candidate returned by "search online"
 * (ADR-0021). `id` is the opaque provider handle echoed back to fetch it; `label`
 * is the ready menu string (language + forced/SDH + release + an [exact] marker for
 * a release-exact moviehash match). The whole candidate is echoed back to
 * `fetchSubtitle` verbatim (the fetch is stateless). */
export interface SubtitleCandidate {
  id: string;
  language: string;
  format: string;
  release?: string;
  forced: boolean;
  hearingImpaired: boolean;
  matchedBy?: string;
  label: string;
}

/** One Web reference (`GET /titles/{id}/webReferences`): a label and an https
 * address where a person can read about the Title elsewhere. The server has
 * already kept only https addresses keyed to ids it holds for the Title. */
export interface WebReference {
  label: string;
  url: string;
}

/** The Seek preview manifest (docs/api-contract.md "Seek previews — frozen
 * contract", ADR-0070): JPEG tile sheets a client crops locally. Read every value
 * from here, never assume the fixed v1 numbers. */
export interface SeekPreviews {
  /** Time between frames, ms. */
  intervalMs: number;
  /** One frame, pixels. */
  frameWidth: number;
  frameHeight: number;
  /** The grid of one sheet (every sheet is columns×frameWidth by rows×frameHeight). */
  columns: number;
  rows: number;
  /** Frames in the whole set. */
  frameCount: number;
  /** Ordered sheet URLs; sheet n is `sheets[n]`. */
  sheets: string[];
}

export interface PlaybackDecision {
  sessionId: string;
  tier: PlaybackTier;
  streamUrl: string;
  edition: { id: string; name: string };
  /** The resolved video Stream — **absent for an audio-only Decision** (a music
   * Track, or a File whose only video is cover art; ADR-0017). `videoStream !==
   * undefined` is therefore the honest "does this session have video" test. */
  videoStream?: DecisionStream;
  /** Every selectable video Stream the played File offers, labeled for the Video
   * menu (selectable-video/01, ADR-0025) — the same projection the catalog exposes,
   * but with `isDefault` re-marked to the capability-then-quality pick the decision
   * resolved ({@link videoStream} above), not the container disposition. Unlike
   * audio there is no in-band video rendition, so a switch is always a fresh
   * negotiation via {@link StartPlaybackOptions.videoStreamId}. Non-nil; a single-
   * video File carries a one-element list, so the player shows the Video menu only
   * at ≥2. */
  videoStreams: VideoStream[];
  /** The RESOLVED audio Stream the delivery actually carries (audio-streams/02) —
   * what negotiation picked (Title/Show memory → preferredAudioLang → default
   * disposition → first). The player marks the matching {@link audioStreams} entry
   * active in the Audio menu. Absent only for a silent File. */
  audioStream?: DecisionStream;
  /** Every selectable audio Stream the played File offers, labeled for the Audio
   * menu (audio-streams/02, ADR-0022) — the same projection the catalog exposes per
   * File. On the HLS tiers a multi-audio File is demuxed, so each entry rides in-band
   * as an audio rendition (index-aligned with this list) and switching is instant;
   * on direct play a non-default pick escalates via {@link StartPlaybackOptions.audioStreamId}.
   * Non-nil; empty for a silent File. */
  audioStreams: AudioStream[];
  /** Every selectable Subtitle track for the played File (ADR-0020). Non-nil;
   * empty when the File offers none. Text-track selection is entirely client-side
   * (enable the <track>); no server round-trip. */
  subtitles: SubtitleTrack[];
  estimatedBitrate: number;
  /** Seek preview manifest — **omitted entirely** when the File has none (music,
   * Online, not generated yet). Absent means no preview, today's behaviour. */
  seekPreviews?: SeekPreviews;
}

/** Play state reported with a progress ping (`POST /sessions/{id}/progress`). */
export type PlaybackState = "playing" | "paused" | "buffering";

/** The server-resolved watch state echoed by progress / watchState calls. The
 * server owns the Watched threshold; this is the authoritative result. */
export interface WatchStateResult {
  titleId: string;
  resumePositionMs: number;
  watched: boolean;
}

/** A Title's full detail with every `omitempty` hole filled. */
export interface TitleDetail {
  id: string;
  /** The Library this Title belongs to, "" when absent — the detail's parent
   * "Back" link returns a Movie to its owning Library. */
  libraryId: string;
  kind: string;
  title: string;
  year: number;
  needsReview: boolean;
  ambiguous: boolean;
  hidden: boolean;
  tmdbId?: string;
  imdbId?: string;
  resumePositionMs: number;
  watched: boolean;
  addedAt?: string;
  editions: Edition[];
  artwork: Artwork[];
  /** Opaque per-Title artwork cache-bust token (newest artwork timestamp), or
   * undefined when the Title has no artwork. The detail hero appends it to its
   * Logo/Background `<img>` URLs so a re-fetch/pick/upload reloads them — the
   * artwork row `path` is a stable per-(Title,role) cache filename and can't
   * serve as the bust key. */
  artworkVersion?: string;
  /** Every selectable Subtitle track the Title offers (embedded + sidecar +
   * fetched), deduped and labeled by the server (ADR-0020). Normalized to []. */
  subtitles: SubtitleTrack[];
  // Enrichment (external-metadata-enrichment): descriptive fields, holes filled
  // (strings → "", numbers → 0, lists → []). enrichmentStatus is "" when the
  // server sent none (un-enriched server).
  overview: string;
  tagline: string;
  contentRating: string;
  releaseDate: string;
  runtimeMinutes: number;
  studio: string;
  genres: string[];
  cast: Credit[];
  enrichmentStatus: EnrichmentStatus | "";
  /** Descriptive fields an Admin hand-edited and Locked (CONTEXT.md), [] when
   * none — re-enrichment skips these; the Admin can release a lock back to auto. */
  lockedFields: string[];
  /** Canonical enriched display title (Episode/Track), "" when none — display
   * only; `title` stays the parsed identity value. */
  displayTitle: string;
  /** Present only for an Episode: its Show/Season/episode parent context. */
  episode?: EpisodeContext;
  /** Present only for a Track: its Artist/Album/disc/track parent context. */
  track?: TrackContext;
}

// --- Metadata-provider settings (metadata-providers 02) --------------------

/** One external metadata source in the settings view (`GET/PUT
 * /settings/metadata-providers`): the static registry facts joined with the
 * current DB settings. `hasKey` reports whether a key is on file WITHOUT ever
 * exposing it; `baseURL` is the effective host (override or registry default). */
export interface MetadataProvider {
  slug: string;
  name: string;
  /** Coarse media-kind groups the source serves ("video" / "music"); the UI
   * groups providers by these. */
  kinds: string[];
  /** "authoritative" (drives the kind) vs. "supplement" (fill-only). */
  role: "authoritative" | "supplement" | (string & {});
  requiresKey: boolean;
  enabled: boolean;
  /** Whether a key is configured — the ONLY thing the UI knows about the secret
   * (the value is never sent to the client). */
  hasKey: boolean;
  baseURL: string;
  /** Effective artwork host for sources whose images come from a host distinct
   * from their API (today only TMDB). Absent for providers with no image host —
   * the UI shows the extra override only where it applies. */
  imageBaseURL?: string;
  description: string;
  docsURL: string;
}

/** The full settings view: the provider list, the server-wide language, and the
 * derived per-kind enablement summary (what the running server will enrich). */
export interface MetadataProvidersView {
  providers: MetadataProvider[];
  metadataLanguage: string;
  /** What the server will ACTUALLY enrich — the configured enablement with the
   * ADR-0032 consent gate applied. This is the only field that may be rendered as
   * a statement about behaviour ("Enrichment on"). */
  enablement: { video: boolean; music: boolean };
  /** The same enablement WITHOUT the consent gate: what `enablement` becomes the
   * moment consent is granted. Rendering this as behaviour is the bug the pair
   * exists to prevent; it is here so the screen can distinguish "nothing
   * configured" from "configured, waiting on consent". */
  configuredEnablement: { video: boolean; music: boolean };
  /** The ADR-0032 consent decision in force — it explains a configured-but-not-
   * effective view. "unset" is a fresh install that has never been asked, and is
   * NOT a grant. */
  consentState: EnrichmentConsentState;
  /** Whether a completed scan enqueues a background Enrichment pass. */
  autoEnrichAfterScan: boolean;
  /** The scheduled safety-net enrich cadence, in seconds (0 disables the sweep).
   * The UI presents this in minutes. */
  enrichIntervalSeconds: number;
  /** The MusicBrainz throttle, in milliseconds (0 = no throttle). */
  musicBrainzRateLimitMs: number;
}

/** One provider's partial update in the PUT body. Every field is optional:
 * `apiKey` omitted = unchanged, "" = clear, non-empty = set; `enabled`/`baseURL`
 * omitted = unchanged (`baseURL` "" resets to the registry default). */
export interface ProviderUpdate {
  slug: string;
  enabled?: boolean;
  apiKey?: string;
  baseURL?: string;
  /** Image-host override (TMDB only); omitted = unchanged, "" = reset to default. */
  imageBaseURL?: string;
}

/** The PUT body: a set of per-provider partial updates plus an optional global
 * metadata language (omitted = unchanged; "" is rejected). */
export interface UpdateMetadataProvidersInput {
  providers?: ProviderUpdate[];
  metadataLanguage?: string;
  /** Behavior knobs (enrichment-runtime-settings): each optional (omitted =
   * unchanged). enrichIntervalSeconds / musicBrainzRateLimitMs must be >= 0. */
  autoEnrichAfterScan?: boolean;
  enrichIntervalSeconds?: number;
  musicBrainzRateLimitMs?: number;
}

/** The result of `POST /settings/metadata-providers/{slug}/test` — a best-effort
 * connectivity/credential probe. */
export interface TestProviderResult {
  ok: boolean;
  detail: string;
}

/** A Library's Enrichment policy view (ADR-0027): the SPARSE overrides plus the
 * derived enablement for display. This slice carries the enrich-on/off key.
 * `enrichEnabled` is the STORED override — `null` means inherit (the key tracks
 * the global config live), so `null`-vs-value reads as inherited-vs-overridden.
 * `inheritedEnrichEnabled` is what "inherit" currently resolves to (the server
 * enriches at least one kind), for labeling the inherit option. `effective` is the
 * per-kind enablement the Library will actually enrich under this policy. */
/** A provider's stable slug + display name (the authoritative dropdown entries). */
export interface ProviderRef {
  slug: string;
  name: string;
}

/** One per-Supplement tri-state control (issue 05): the provider, its STORED
 * override (`null` = inherit; `true`/`false` = forced on/off), and the global
 * enabled state inheriting resolves to (for the "Inherit (currently On/Off)" label). */
export interface SupplementControl {
  slug: string;
  name: string;
  override: boolean | null;
  inheritedEnabled: boolean;
}

export interface EnrichmentPolicy {
  enrichEnabled: boolean | null;
  /** What "inherit" currently resolves to — CONSENT-GATED, so it reads Off while
   * consent is withheld however the global providers are configured. */
  inheritedEnrichEnabled: boolean;
  /** What this Library will ACTUALLY enrich: its policy resolved over the global
   * config, with the ADR-0032 consent gate applied. */
  effective: { video: boolean; music: boolean };
  /** The same resolution WITHOUT the consent gate — what `effective` becomes once
   * consent is granted, so the panel can say "configured, waiting on consent"
   * instead of a bare "will not enrich". */
  configured: { video: boolean; music: boolean };
  /** The ADR-0032 consent decision in force; explains an effective/configured gap. */
  consentState: EnrichmentConsentState;
  /** The STORED metadata-language override — `null` means inherit (the key tracks
   * the global language live), so `null`-vs-value reads as inherited-vs-overridden. */
  metadataLanguage: string | null;
  /** The global metadata language the unset key tracks live (for labeling the
   * inherit option and prefilling the field). "" when the server has none set. */
  inheritedMetadataLanguage: string;
  /** The STORED Authoritative-provider override slug — `null` means inherit the
   * kind's global default. */
  authoritativeProvider: string | null;
  /** The kind's global default authoritative (what "inherit" resolves to). */
  inheritedAuthoritative: ProviderRef;
  /** The provider actually LEADING under this policy (the stored override, or the
   * default when inheriting, or the fallback when the chosen one is unreachable). */
  effectiveAuthoritative: ProviderRef;
  /** Set (to the chosen-but-unreachable slug) when the pointer fell back to the
   * default because its provider lost its key / was disabled; `null` otherwise. */
  authoritativeUnreachable: string | null;
  /** The dropdown candidates: usable Full providers of the Library's kind (keyed). */
  authoritativeCandidates: ProviderRef[];
  /** The per-Supplement tri-state controls: one per togglable Supplement of the
   * Library's kind (the current authoritative excluded). */
  supplements: SupplementControl[];
}

/** The `PUT /libraries/{id}/enrichment-policy` body: a partial update. Each key is
 * OPTIONAL — omitted = unchanged. Sending a key as `null` clears it back to
 * inherit; a value sets a deliberate override. */
export interface UpdateEnrichmentPolicyInput {
  enrichEnabled?: boolean | null;
  metadataLanguage?: string | null;
  authoritativeProvider?: string | null;
  /** Per-Supplement tri-state partial update: a slug → true/false forces on/off,
   * → null clears to inherit; a slug ABSENT from the object is unchanged. */
  providerOverrides?: Record<string, boolean | null>;
}

/** One subtitle provider in the settings view (subtitles/05, ADR-0021): registry
 * facts joined with current settings. The key is never returned — only `hasKey`. */
export interface SubtitleProvider {
  slug: string;
  name: string;
  requiresKey: boolean;
  enabled: boolean;
  hasKey: boolean;
  baseURL: string;
  description: string;
  docsURL: string;
}

/** The `GET/PUT /settings/subtitle-providers` view: the provider list plus the
 * auto-fetch-after-scan language ("" = off). */
export interface SubtitleProvidersView {
  providers: SubtitleProvider[];
  autoFetchLang: string;
}

/** One subtitle provider's partial update (apiKey omitted = unchanged, "" = clear,
 * non-empty = set; enabled/baseURL follow the same omit=unchanged rule). */
export interface SubtitleProviderUpdate {
  slug: string;
  enabled?: boolean;
  apiKey?: string;
  baseURL?: string;
}

/** The `PUT /settings/subtitle-providers` body: per-provider partial updates plus
 * an optional auto-fetch language (omitted = unchanged; "" turns auto-fetch off). */
export interface UpdateSubtitleProvidersInput {
  providers?: SubtitleProviderUpdate[];
  autoFetchLang?: string;
}

/** One Event sink in the settings view (ADR-0057 decision 6, plugin-system/05):
 * the sink Plugin's registration facts joined with current settings. The signing
 * secret is never returned — only `hasSecret`. */
export interface EventSink {
  slug: string;
  name: string;
  /** Whether a signing secret is required to enable it (true for the Webhook: an
   * unsigned POST is one a receiver has no way to trust). */
  requiresSecret: boolean;
  enabled: boolean;
  hasSecret: boolean;
  /** The target to POST to. "" = nowhere, which is why such a sink cannot be
   * enabled. */
  url: string;
  /** The event types this sink subscribes to. */
  events: string[];
  description: string;
  docsURL: string;
  /** This sink's delivery tally since the server booted. */
  counters: EventSinkCounters;
}

/** One Event sink's delivery tally since boot (ADR-0057 decision 6). It is the
 * answer to "is my receiver getting these?", and it takes the place of the Test
 * button a sink cannot have — its secret is the server's own signing key, so there
 * is nobody to ask whether it works.
 *
 * `delivered` climbing is a working receiver; `failed` climbing is a target that
 * refuses or cannot be reached; `dropped` climbing is a target too slow to keep up
 * (the queue is bounded and discards its oldest event). All three flat means the
 * server has had nothing to say. None of them survive a restart — delivery is
 * in-memory and best-effort on purpose. */
export interface EventSinkCounters {
  delivered: number;
  dropped: number;
  failed: number;
}

/** The `GET/PUT /settings/event-sinks` view: the sink list plus the event types
 * THIS server can actually derive. `availableEvents` is what the events control
 * offers — it grows as translations land, so a client must never hard-code it. */
export interface EventSinksView {
  sinks: EventSink[];
  availableEvents: string[];
}

/** One sink's partial update (secret omitted = unchanged, "" = clear, non-empty =
 * set; enabled/url follow the same omit=unchanged rule; events omitted =
 * unchanged, [] = subscribe to nothing). */
export interface EventSinkUpdate {
  slug: string;
  enabled?: boolean;
  secret?: string;
  url?: string;
  events?: string[];
}

/** The `PUT /settings/event-sinks` body: per-sink partial updates. */
export interface UpdateEventSinksInput {
  sinks?: EventSinkUpdate[];
}

// --- Installed plugins (ADR-0058, plugin-system/10) --------------------------

/** One Installed plugin: a WebAssembly module an Admin put on this server, rather
 * than code compiled into the binary.
 *
 * `enabled` and `disabledByFailure` are NOT the same switch and the screen must
 * not merge them. `enabled` is the Admin's own decision, kept in the database and
 * durable across a restart. `disabledByFailure` is this server refusing to call
 * the plugin any more — because it would not load at all, or because it failed
 * enough times in a row to be stopped — and `lastError` is the sentence that says
 * why. A plugin can be enabled and disabled by failure at once, which is exactly
 * the state that needs explaining.
 *
 * `provides` is the Extension points the manifest declared, in the contract's own
 * tokens (`event-sink`, `metadata-provider`, `subtitle-provider`). `source` is
 * where the bytes came from: `upload`, a URL, or `placed by hand` for a plugin an
 * operator copied into the data directory themselves. */
export interface InstalledPlugin {
  id: string;
  name: string;
  version?: string;
  apiVersion?: number;
  provides: string[];
  enabled: boolean;
  disabledByFailure: boolean;
  lastError?: string;
  source?: string;
  installedAt?: string;
  /** Who SIGNED this plugin, recorded at install time and only when the signature
   * verified against a key an Admin had pinned (plugin-system/15).
   *
   * EMPTY IS NOT "UNSIGNED". It means no verification happened — either nothing
   * was pinned when this arrived, or nothing was signed — and the screen must not
   * claim otherwise, because the server does not know. `keyId` is a short
   * fingerprint of the key that signed, for a human comparing it against what a
   * publisher advertises; nothing is verified against it. */
  publisher?: string;
  keyId?: string;
  /** Where this plugin came from (ADR-0059): `"bundled"` for one the server
   * shipped and installed itself, `"admin"` for one a person uploaded, pasted a
   * URL for, or placed in the data directory by hand.
   *
   * It is what the screen shows INSTEAD of an upload name or URL — "Shipped with
   * Obelo" — and it is the one visible difference between a bundled plugin and any
   * other. Everything else about it is identical: same sandbox, same allowlist,
   * same lifecycle, same controls. */
  origin?: "bundled" | "admin";
  /** The row's lifecycle state when it is not simply installed. Today there is
   * exactly one value — `"declined"`, a bundled plugin the Admin uninstalled — and
   * its row carries no files, no version and no status: it exists so the screen can
   * offer "Reinstall the shipped version", which is the only way back. */
  state?: "declined";
  settingsSchema?: PluginSettingsField[];
  settings?: PluginSettingsValues;
}

/** The type of one manifest-declared settings field, which decides both the
 * control the form renders and the JSON of the value behind it:
 *
 *   string | secret | url | enum   a JSON string
 *   bool                           a JSON boolean
 *   integer                        a JSON number with no fractional part
 *   multi-select                   a JSON array of strings
 *
 * The union is left open because a server one version ahead of this bundle may
 * name a type this form cannot draw; the form says so rather than rendering the
 * wrong control. */
export type PluginSettingsFieldType =
  | "string"
  | "secret"
  | "url"
  | "bool"
  | "enum"
  | "multi-select"
  | "integer"
  | (string & {});

/** One setting an Installed plugin's MANIFEST declares for itself — the second
 * variant of the settings field, beside the fixed shape every plugin at every
 * Extension point has.
 *
 * Every constraint here is also enforced by the server, from the manifest on
 * disk, and the server's answer is the one that decides: the form uses `required`,
 * `options`, `min` and `max` to draw a control an operator can get right, never to
 * decide whether a save is allowed. A refused save comes back with a message per
 * field, and that is what is shown. */
export interface PluginSettingsField {
  key: string;
  type: PluginSettingsFieldType;
  label?: string;
  help?: string;
  /** Shown beside a `bool` control while it is on: a switch that weakens
   * something, such as a Sign-in provider's "allow unencrypted connection". */
  warning?: string;
  required?: boolean;
  /** The value used when nothing is filled in, as JSON of this field's own type. */
  default?: unknown;
  /** The closed set of values for an `enum` or a `multi-select`. */
  options?: string[];
  min?: number;
  max?: number;
}

/** What is currently saved against a plugin's declared schema.
 *
 * `values` never carries a secret field — the server does not return one, ever —
 * and `secrets` says, per secret field, whether there is one on file. That is the
 * same contract `hasApiKey` has on a metadata provider, and the form shows the
 * same thing: "Configured", with a box that replaces it. */
export interface PluginSettingsValues {
  values: Record<string, unknown>;
  secrets: Record<string, boolean>;
}

/** The `PUT /settings/plugins/{id}/settings` body. One value per declared field
 * key, in that field's own JSON shape.
 *
 * A key the form OMITS means "leave what is stored alone", which is the only way
 * a secret the server never returned survives a save; an explicit `null` clears
 * it. */
export interface PluginSettingsInput {
  values: Record<string, unknown>;
}

/** The `GET /settings/plugins` view, and what every lifecycle verb answers with —
 * so a screen that just installed or uninstalled something re-renders from one
 * response and never has to ask again. */
export interface InstalledPluginsView {
  plugins: InstalledPlugin[];
}

/** What an install answers when it was an in-place upgrade (ADR-0069): the one
 * plugin, plus a summary, with status 200 instead of the list a fresh install
 * answers with. */
export interface PluginUpgradeAnswer extends InstalledPlugin {
  upgrade: {
    from: string;
    to: string;
    /** Set only when a pinned key (or the Obelo key) verified the package. */
    publisher?: string;
    /** An unpinned signer's self-declared name: a claim, beside its keyId. */
    claimedPublisher?: string;
    keyId?: string;
    /** What the upgrade did to the stored settings. Keys and reasons only. */
    settings?: {
      kept: string[];
      added: string[];
      dropped: { key: string; reason: string }[];
      deleted: string[];
      needsValue: string[];
    };
    stagedBy?: string;
    confirmedBy?: string;
  };
}

/** What an install answers (202) when the upgrade waits for an Admin to confirm it
 * (ADR-0069): nothing has changed yet, and `staged` is the token that confirms or
 * cancels it before `expiresAt`. */
export interface PluginUpgradeStaged {
  /** The plugin the upgrade is for; the confirm and cancel routes are per id. */
  id: string;
  /** Its manifest display name. */
  name: string;
  staged: string;
  expiresAt: string;
  preview: {
    from: string;
    to: string;
    publisher?: string;
    claimedPublisher?: string;
    keyId?: string;
    /** True whenever the author cannot be confirmed; the screen must say so. */
    authorUnconfirmed: boolean;
    hostsAdded: string[];
    hostsRemoved: string[];
    extensionPointsAdded: string[];
    extensionPointsRemoved: string[];
    socketGrantAdded: boolean;
    /** Widened trust, one line each: a capability added, idToken removed, a raised limit. */
    trustChanges: string[];
    settingsDropped: { key: string; reason: string }[];
    settingsDeleted: string[];
  };
}

/** The answer to an install: the full list (fresh install), an upgrade summary, or a
 * staged upgrade waiting for confirmation. */
export type InstallPluginAnswer = InstalledPluginsView | PluginUpgradeAnswer | PluginUpgradeStaged;

/** One User an uninstall of a Sign-in provider would delete. */
export interface PluginUninstallUser {
  id: string;
  username: string;
}

/** The `GET /settings/plugins/{id}/uninstall` view: what uninstalling a plugin
 * would do to Users. Uninstalling a Sign-in provider deletes every User it leaves
 * with no other way to sign in (ADR-0063 decision 10); `usersToDelete` is them, by
 * name. Any other plugin deletes nobody. */
export interface PluginUninstallPreview {
  signInProvider: boolean;
  usersToDelete: PluginUninstallUser[];
}

/** The `POST /settings/plugins/from-url` body: the URL of a plugin package, a
 * .zip holding `manifest.json`, the module, and optionally `plugin.sig.json`. */
export interface InstallPluginFromURLInput {
  url: string;
}

/** One plugin an operator's chosen catalog offers (plugin-system/15).
 *
 * `packageUrl` IS the entry: installing it is the ordinary URL install, through
 * the same endpoint and the same policy as an address pasted by hand — including
 * the refusal of one that resolves inside the server's own network. Everything
 * else here is the index author's CLAIM, shown so an operator can choose and
 * believed by nothing: the manifest inside the package fetched from `packageUrl`
 * decides the id, the name, the version and what it provides, and only a
 * signature makes `publisher` more than a word in a file. */
export interface PluginCatalogEntry {
  id: string;
  name: string;
  version?: string;
  publisher?: string;
  provides?: string[];
  packageUrl: string;
  description?: string;
  docsUrl?: string;
  /** Set only when the entry offers a strictly higher version of a plugin that is
   * installed (ADR-0069). A hint: installing it re-checks everything. */
  updateAvailable?: boolean;
  installedVersion?: string;
}

/** The `GET /settings/plugins/catalog` view.
 *
 * `error` BESIDE A 200 IS NORMAL and is a note, not a failed request. An index
 * that is down, moved or malformed must not take away the upload and paste-URL
 * paths, so the server answers `entries: []` with a sentence and the screen shows
 * it while everything else keeps working.
 *
 * The Browse tab keys off `url`, never off `entries`: a catalog that is
 * configured and unreachable still has a tab, and the tab is where the note
 * belongs. `url` is `""` when no catalog is configured, which is the default. */
export interface PluginCatalogView {
  url: string;
  entries: PluginCatalogEntry[];
  error: string;
}

/** The `PUT /settings/plugins/catalog` body. An empty `url` CLEARS the catalog. */
export interface SetPluginCatalogInput {
  url: string;
}

/** One publisher key an Admin has pinned (plugin-system/15).
 *
 * `publicKey` is returned IN FULL and deliberately unmasked, unlike every other
 * credential-shaped field in this API: it is public, and an operator has to be
 * able to compare what they pinned against what a publisher advertises. */
export interface PluginPublisher {
  publisher: string;
  publicKey: string;
  keyId?: string;
  addedAt?: string;
}

/** The `GET /settings/plugins/publishers` view.
 *
 * AN EMPTY LIST IS THE DEFAULT POLICY, not an absence of data: with nothing
 * pinned no install is signature-checked at all. A screen says that in words,
 * because a bare empty table invites the opposite conclusion. */
export interface PluginPublishersView {
  publishers: PluginPublisher[];
}

/** The `PUT /settings/plugins/publishers` body: a publisher name and a base64
 * ed25519 public key. The name is the LOOKUP — a signature naming this publisher
 * is checked under this key and no other — so a typo in it is a publisher nobody
 * pinned, not a label that reads oddly. */
export interface PinPluginPublisherInput {
  publisher: string;
  publicKey: string;
}

// --- Transcoding observability (ADR-0029) -----------------------------------

/** The resolved Transcode backend block of the /transcoding snapshot (ADR-0009):
 * the operator's `requested` backend, the validated `active` one in force,
 * `degraded` (requested hardware but running on CPU — the silent-fallback signal),
 * and a human-readable `reason`. `active` is always concrete (`cpu`/`nvenc`/`vaapi`
 * /`qsv`/`videotoolbox`), never `auto`/`off`. The open union tolerates a future
 * backend the server might report. */
export interface TranscodingBackend {
  requested: string;
  active: "cpu" | "nvenc" | "vaapi" | "qsv" | "videotoolbox" | (string & {});
  degraded: boolean;
  reason: string;
}

/** Live Transcode load (ADR-0009 governance counters): the number of full
 * transcodes running (`active` — direct play and direct stream carry no load), the
 * concurrency `cap` (0 = unlimited), and whether the server is at capacity and thus
 * rejecting new transcodes (always false under an unlimited cap). */
export interface TranscodingLoad {
  active: number;
  cap: number;
  atCapacity: boolean;
}

/** Best-effort GPU telemetry (ADR-0029), NVENC-only in v1. Numeric fields are
 * nullable only in the rare case nvidia-smi reports some columns but not others;
 * `sampledAt` is the RFC3339 capture time of the (possibly cached) sample, so a
 * frozen probe shows as an aging "as of Ns ago" stamp. The whole block is `null`
 * (see TranscodingSnapshot) in every unavailable case. */
export interface TranscodingGpu {
  utilizationPct: number | null;
  vramUsedMb: number | null;
  vramTotalMb: number | null;
  encoderSessions: number | null;
  driverVersion: string | null;
  sampledAt: string;
}

/** The `GET /api/v1/transcoding` snapshot (Admin, read-only): a single view of the
 * transcode subsystem — the resolved backend, live load, and best-effort GPU
 * telemetry. `gpu` is `null` for every non-NVENC backend, when `nvidia-smi` is
 * absent, and when the probe errors — one uniform unavailable state. */
export interface TranscodingSnapshot {
  backend: TranscodingBackend;
  load: TranscodingLoad;
  gpu: TranscodingGpu | null;
  /** Live plays of Online items (ADR-0068), each labelled "{source} — {item
   * title}" by the server. `mode` is "relay" (bytes passed through) or "ffmpeg"
   * (encoded, counted in `load`). Empty when none is playing. */
  onlineSessions: TranscodingOnlineSession[];
}

export interface TranscodingOnlineSession {
  sessionId: string;
  source: string;
  title: string;
  label: string;
  mode: "relay" | "ffmpeg";
  startedAt: string;
}

// --- Tailnet remote access (ADR-0043) ---------------------------------------

/** The closed set of states a Tailnet node can be in (`internal/tailnet.State`).
 * The admin screen BRANCHES on this, so the spellings are the server's exactly:
 * `stopped` (resting — the feature is off), `starting` (asked to come up, has
 * settled with nobody yet), `needsLogin` (the interactive join is waiting on a
 * human — `loginURL` carries the link), `running` (up and reachable), `error`
 * (tried and failed — `lastError` says why, in words for a person). The open
 * union tolerates a state a future server might report. */
export type TailnetState =
  | "stopped"
  | "starting"
  | "needsLogin"
  /** The node was joined, it worked, and its key has since LAPSED. Distinct from
   * `needsLogin` on purpose: both want a fresh login link, but one is "finish
   * setting this up" and the other is "the thing that was working stopped six
   * months later", which ADR-0043 frames as re-authorization rather than an
   * error. The server asserts this on positive evidence and checks it BEFORE the
   * ordinary state mapping, so a lapsed key never arrives as `needsLogin`. */
  | "keyExpired"
  | "running"
  | "error"
  | (string & {});

/** The live condition of the Tailnet node — never persisted, always read from
 * the running state machine (`GET /settings/tailscale` → `status`). */
export interface TailnetStatus {
  state: TailnetState;
  /** The MagicDNS name clients reach this Server at, absent until it is running.
   * Authenticated responses only — the handshake never carries it (ADR-0043). */
  fqdn?: string;
  /** The node's own Tailnet IPs, so an operator whose MagicDNS is off still has
   * something to type. Absent until the node is running. */
  addresses?: string[];
  /** When this node's membership lapses, RFC3339 — or `null` for "never
   * expires" (a node joined with a tagged auth key), which is a genuinely
   * different and better state than "expires soon". Explicitly nullable rather
   * than omitted, so an absent field can never be mistaken for no expiry. */
  keyExpiry: string | null;
  /** The interactive-join link, present while the node waits on a human (and
   * again once a key has lapsed). It is the CONTENT of the waiting state. */
  loginURL?: string;
  /** Why the node is in `error`, in the server's own words. Rendered verbatim:
   * it names console settings and addresses a paraphrase would lose. */
  lastError?: string;
  /** Whether tailnet `:443` is ACCEPTING CONNECTIONS RIGHT NOW.
   *
   * This is not `httpsEnabled`. That one is the operator's REQUEST — a saved
   * setting, which saves successfully whether or not it can work. This one is
   * what the server ACHIEVED, and the two come apart in exactly the case this
   * feature is most likely to be misconfigured in: tailnet HTTPS additionally
   * needs MagicDNS and HTTPS certificates enabled in the Tailscale console, which
   * the server can neither set nor detect ahead of time.
   *
   * **The scheme of the address shown to an operator comes from this field and
   * never from the setting.** Reading the request as though it were the outcome
   * is what sent people to an `https://` address that refuses connections while
   * `:80` served perfectly — a worse failure than a plain error, because it sends
   * them to debug their client, their browser or their tailnet.
   *
   * Never omitted by the server: `false` is the case that matters. */
  httpsBound: boolean;
  /** Why it is not bound, in the server's own words — the same paragraph the
   * server log carries, naming BOTH console settings. Rendered verbatim, like
   * `lastError`: it is the only actionable part. Absent while HTTPS is off and
   * once it is bound. */
  httpsError?: string;
}

/** The `GET/PUT /settings/tailscale` view and the body every verb answers with:
 * the persisted settings joined with the live status, so a client that has just
 * connected needs no second request to learn what happened. */
export interface TailnetSettingsView {
  enabled: boolean;
  hostname: string;
  /** Empty = Tailscale's own coordination server; a URL = the operator's own
   * Headscale (ADR-0001's escape hatch). */
  controlURL: string;
  /** Tailnet `:443` with a MagicDNS certificate — opt-in, because it needs
   * MagicDNS + HTTPS certificates enabled in the Tailscale console.
   *
   * THE REQUEST, NOT THE OUTCOME. Whether it is actually serving is
   * `status.httpsBound`; this field only says the operator asked. */
  httpsEnabled: boolean;
  status: TailnetStatus;
}

/** The `PUT /settings/tailscale` body: a PARTIAL update. Every field is optional
 * and omitted = unchanged, so a hostname can be saved without also restating
 * whether the node should be up. */
export interface UpdateTailnetInput {
  enabled?: boolean;
  hostname?: string;
  controlURL?: string;
  httpsEnabled?: boolean;
}

// --- The file matcher (ADR-0044) -----------------------------------------
//
// Everything here is KIND-NEUTRAL on purpose: `groups`, `slots`, `files`,
// addressed by container id, positions as `{ group, slot }`. The Album matcher is
// meant to be the same contract at `/albums/{id}/matcher` and the same component
// with different labels, so nothing in these types may be named after a season or
// an episode — the TV wording lives in the adapter (ShowMatcherScreen), never here.

/** Why a Slot has no record. Each reason is a DIFFERENT thing to go fix, so the
 * screen states which one rather than saying "no titles available". */
export type SlotsUnavailableReason =
  | "no-series-match"
  | "enrichment-disabled"
  | "provider-cannot-list"
  | "provider-unreachable";

/** The Admin's decision about one File: on a Slot, deliberately off one, or
 * excluded entirely. Absence of a decision is the meaningful fourth answer
 * ("follow the filename") and is expressed by omitting the File from an Apply. */
export type MatcherFileState = "placed" | "unassigned" | "ignored";

/** One Slot's position, always in the local library's own numbering. */
export interface SlotPosition {
  group: number;
  slot: number;
}

/** The provider record decorating a Slot when it is NOT the container's own record
 * at that position — the Episode pin. Present even for a same-series pin, which is
 * the motivating case (a run the provider counts in the next season).
 *
 * `group`/`slot` are the record's position IN ITS OWN series — provenance, never a
 * position the Slot takes on. The words come with it so the screen can show the
 * borrowed title while still printing the Slot's own local code, and so clearing
 * the pin falls back to the Slot's own `name` with no second fetch. They arrive
 * only for the group that was expanded. */
export interface MatcherSlotRecord {
  externalId?: string;
  group: number;
  slot: number;
  name?: string;
  overview?: string;
  airDate?: string;
  /** A same-origin `/providerImage` URL, never the provider's host. */
  stillUrl?: string;
}

export interface MatcherSlot {
  group: number;
  slot: number;
  titleId?: string;
  name?: string;
  overview?: string;
  airDate?: string;
  /** A same-origin `/providerImage` URL, never the provider's host. */
  stillUrl?: string;
  record?: MatcherSlotRecord;
}

/** One Slot a File fills, with its order among the Files sharing that Slot
 * (1-based; several Files on one Slot is a multi-part Edition). */
export interface MatcherPlacement {
  group: number;
  slot: number;
  ordinal: number;
}

export interface MatcherGroup {
  number: number;
  /** `provider` = the provider knows this group; `local` = its Slots are only the
   * positions local Files claim. */
  source: string;
  /** The provider's own Slot count — what a COLLAPSED group renders. */
  slotCount: number;
  /** Whether this group's provider records have been fetched (`?group=N`). */
  slotsLoaded: boolean;
  slotsUnavailable?: SlotsUnavailableReason;
  fileCount: number;
  placedCount: number;
  unassignedCount: number;
  ignoredCount: number;
  slots: MatcherSlot[];
}

export interface MatcherFile {
  path: string;
  state: MatcherFileState;
  titleId?: string;
  /** What the FILENAME claims, with every decision ignored. */
  parsed: SlotPosition[];
  /** Where the File sits NOW. */
  placements: MatcherPlacement[];
  /** True when a stored decision put the File here, false when the parse did.
   * This is what Revert and a sparse Apply both need. */
  decided: boolean;
  /** A Placement whose anchor file is gone (an Orphaned correction). */
  orphaned?: boolean;
  /** ffprobe refused this file's bytes. It arrives even on a PLACED file, where every other
   * reason is suppressed, because the placement is real and the Episode still does not exist:
   * the filename numbered it, so the screen would otherwise show the library's one broken
   * file as its most correct one (ADR-0047). */
  unreadable?: boolean;
  reason?: string;
}

/** What the server made of a submitted arrangement.
 *
 * `deferred` is not a detail: a Placement onto a File the catalog has never probed
 * is stored but cannot become an Episode until the next scan builds it, so a screen
 * that ignored this would look like it had silently dropped the correction. */
export interface MatcherApplied {
  rearranged: number;
  displaced: string[];
  deferred: string[];
}

/** One container's whole working set. */
export interface MatcherDocument {
  containerId: string;
  containerType: string;
  libraryId: string;
  title: string;
  year?: number;
  seriesExternalId?: string;
  slotsUnavailable?: SlotsUnavailableReason;
  groups: MatcherGroup[];
  files: MatcherFile[];
  applied?: MatcherApplied;
}

/** The Apply body: the WHOLE arrangement, not a delta. A File absent from `files`
 * carries no decision at all. */
export interface MatcherApplyFile {
  path: string;
  state: MatcherFileState;
  placements?: MatcherPlacement[];
}

/** One Slot's record in an Apply. `record: null` CLEARS the pin, returning the
 * Slot to its default record — this series, this position.
 *
 * Unlike `files`, `slots` is SPARSE: a Slot the Admin did not touch is absent and
 * keeps whatever record it has. Absence has no second meaning to spend here (no
 * record is ever derived from a filename), which is why omitting the list entirely
 * cannot disturb a pin. */
export interface MatcherApplySlot {
  group: number;
  slot: number;
  record: MatcherSlotRecord | null;
}

export interface MatcherApplyInput {
  files: MatcherApplyFile[];
  slots?: MatcherApplySlot[];
}

/** `409 SLOT_COLLISION` details: the contested Slot and every File claiming it. */
export interface SlotCollisionDetails {
  slot: SlotPosition;
  paths: string[];
}

/** Another series' groups, and one group's Slots on request — the record side
 * only, for the case where the right record lives in a different series. */
export interface SeriesSlots {
  externalId: string;
  groups: { number: number; slotCount: number }[];
  group?: { number: number };
  slots: MatcherSlot[];
}

export interface MatcherSlotRaw {
  group?: number;
  slot?: number;
  titleId?: string;
  name?: string;
  overview?: string;
  airDate?: string;
  stillUrl?: string;
  record?: {
    externalId?: string;
    group?: number;
    slot?: number;
    name?: string;
    overview?: string;
    airDate?: string;
    stillUrl?: string;
  };
}

export interface MatcherGroupRaw {
  number?: number;
  source?: string;
  slotCount?: number;
  slotsLoaded?: boolean;
  slotsUnavailable?: string;
  fileCount?: number;
  placedCount?: number;
  unassignedCount?: number;
  ignoredCount?: number;
  slots?: MatcherSlotRaw[];
}

export interface MatcherFileRaw {
  path?: string;
  state?: string;
  titleId?: string;
  parsed?: { group?: number; slot?: number }[];
  placements?: { group?: number; slot?: number; ordinal?: number }[];
  decided?: boolean;
  orphaned?: boolean;
  unreadable?: boolean;
  reason?: string;
}

export interface MatcherDocumentRaw {
  containerId?: string;
  containerType?: string;
  libraryId?: string;
  title?: string;
  year?: number;
  seriesExternalId?: string;
  slotsUnavailable?: string;
  groups?: MatcherGroupRaw[];
  files?: MatcherFileRaw[];
  applied?: { rearranged?: number; displaced?: string[]; deferred?: string[] };
}

export interface SeriesSlotsRaw {
  externalId?: string;
  groups?: { number?: number; slotCount?: number }[];
  group?: { number?: number };
  slots?: MatcherSlotRaw[];
}

/** The phases of a session's startup (`GET /api/v1/sessions/{id}/startup`). */
export type StartupState = "pending" | "starting" | "encoding" | "ready" | "failed";

/** A session's startup progress, polled until the first frame (ADR-0073).
 * `progress` is 0..1; `encodedSeconds`/`targetSeconds` say how much of the first
 * segments exist; `speed` is the encode rate relative to real time. */
export interface StartupStatus {
  state: StartupState;
  progress: number;
  encodedSeconds: number;
  targetSeconds: number;
  speed: number;
}

/** A Marker (ADR-0065): a timed span of the playing File a player can offer to
 * skip. `kind` is one of the four the server stores today (intro | recap |
 * credits | preview), typed as a plain string so a kind a later server adds is
 * carried rather than rejected — the player shows Skip only for kinds it
 * recognizes. Times are ms on the session File's own timeline. */
export interface Marker {
  kind: string;
  source: string;
  startMs: number;
  endMs: number;
  /** The viewer's own auto-skip setting for this kind (ADR-0065 §6): the player
   * skips the Marker by itself instead of offering Skip. Absent from an older
   * server, where every Marker is offered. */
  autoSkip?: boolean;
  /** Set on the Credits Marker whose crossing marks the Title watched (the
   * server's half-the-File rule); only it offers "Next episode". */
  watchedPoint?: boolean;
}

/** A User's auto-skip setting (ADR-0065 §6), one switch per Marker kind: an on
 * kind is skipped by the player without a click. Kept on the server, so it
 * follows the User from client to client. */
export interface MarkerAutoSkip {
  intro: boolean;
  recap: boolean;
  credits: boolean;
  preview: boolean;
}

/** One timed line of Synced lyrics: `text` is shown from `startMs` until the next
 * line begins. An empty `text` is a deliberate gap (an instrumental break). */
export interface LyricLine {
  startMs: number;
  text: string;
}

/** A Track's lyrics (`GET /titles/{id}/lyrics`). Synced lyrics carry `lines` in
 * time order (and an empty `text`); Plain lyrics carry `text` (and no `lines`).
 * `source` is where they came from — `local` is what the Scanner read from the
 * file or the `.lrc` beside it, `fetched` what a Lyric provider plugin answered
 * when the lyrics view was first opened. A `fetched` answer carries `id`, which
 * names it for "wrong lyrics". */
export interface Lyrics {
  kind: "synced" | "plain";
  source: "local" | "fetched";
  id?: string;
  lines: LyricLine[];
  text: string;
}

/** One Lyric provider as `GET /settings/lyric-providers` lists it. */
export interface LyricProvider {
  slug: string;
  name: string;
  description: string;
  docsURL: string;
}

/** The Lyric providers this server will ask, in the order it asks them — the
 * Admin's order first, then any the Admin has not placed. */
export interface LyricProvidersView {
  providers: LyricProvider[];
}

/** One password-flow Sign-in provider (`GET /settings/sign-in-providers`). */
export interface SignInProvider {
  id: string;
  name: string;
}

/** The password-flow Sign-in providers in the order a login asks them, after the
 * Local password — the Admin's order first, then any the Admin has not placed. */
export interface SignInProvidersView {
  providers: SignInProvider[];
  /** Every redirect-flow Sign-in provider, with whether its identity is verified
   * (ADR-0063 decision 2). Absent from a server older than the redirect flow. */
  redirect?: RedirectSignInProvider[];
}

/** A redirect-flow Sign-in provider as the Admin screen lists it (ADR-0063
 * decision 2). `verified` is false for a plain OAuth2 provider whose identity the
 * server accepts on state and PKCE alone — "identity not independently
 * verified". `configured` is false until a verifying provider's issuer and
 * client id are typed. */
export interface RedirectSignInProvider {
  id: string;
  name: string;
  verified: boolean;
  configured: boolean;
}

/** One rule of a Sign-in provider's Group mapping (ADR-0063 decision 4): a
 * provider group, the role it gives and the Libraries it grants. */
export interface GroupMappingRule {
  group: string;
  role: "admin" | "member";
  libraryIds: string[];
}

/** `GET/PUT /api/v1/settings/sign-in-providers/{id}/group-mapping` (Admin).
 * `recheck` is whether the provider can be asked between sign-ins (it declared
 * lookup or refresh); `failing` is present from its first failed re-check until
 * it next answers. */
export interface GroupMappingView {
  rules: GroupMappingRule[];
  recheck: boolean;
  intervalHours: number;
  defaultInterval: boolean;
  failing?: { since: string; reason: string };
}

/** `POST /api/v1/settings/sign-in-providers/{id}/resync` (Admin) — what "re-sync
 * now" did. */
export interface ResyncResult {
  checked: number;
  remapped: number;
  failed: number;
  revoked: number;
}

/** `GET /api/v1/auth/sign-in-providers` — the redirect-flow Sign-in providers a
 * person can use now, for the login screen's buttons. */
export interface RedirectSignInProvidersView {
  providers: SignInProvider[];
}

/** `POST /api/v1/auth/redirect/callback` — what the provider sent the browser
 * back with, and the device signing in. Answers a LoginResult. */
export interface RedirectSignInCallbackRequest {
  state: string;
  code: string;
  device: DeviceInput;
}

/** One External identity the signed-in User holds (ADR-0063 decision 3): which
 * Sign-in provider vouches for it, and the name that provider last knew them by. */
export interface ExternalIdentity {
  provider: string;
  providerName: string;
  username: string;
}

/** `GET /api/v1/auth/external-identities` — the caller's own External
 * identities, and the providers of each flow they can attach one from. */
export interface ExternalIdentitiesView {
  identities: ExternalIdentity[];
  /** Whether the caller has a Local password — then it is what an attach
   * carries as proof; without one, a re-auth grant is. */
  hasPassword: boolean;
  password: SignInProvider[];
  redirect: SignInProvider[];
}

/** The proof an attach carries that the caller is the User: their Local
 * password, or — for a User without one — a re-auth grant. */
export interface AttachProof {
  currentPassword?: string;
  reauthGrant?: string;
}

/** A re-auth grant: good once, from this session, for `expiresIn` seconds. */
export interface ReauthGrant {
  grant: string;
  expiresIn: number;
}

/** A TV Library's Marker detection toggle (ADR-0065 §4): whether the server
 * listens to its Seasons after a scan to find Intros and Credits. Only a TV
 * Library has one; any other kind answers 404 — absent, not off. */
export interface MarkerDetection {
  enabled: boolean;
  /** False on a host with no usable ffmpeg: detection does not run at all,
   * whatever `enabled` says. */
  available: boolean;
}

/** One File whose Seek preview generation failed (ADR-0070). `reason` is the
 * server's own words, e.g. why an HDR File could not be tone-mapped. */
export interface SeekPreviewFailure {
  fileId: string;
  titleId: string;
  /** "Title (Year)" for a Movie, "Show — S01E02 · Episode title" for an Episode. */
  label: string;
  path: string;
  reason: string;
}

/** A Movie or TV Library's Seek preview status (ADR-0070): the generation
 * toggle plus how much of the Library is covered. Music has none (404). */
export interface SeekPreviewStatus {
  enabled: boolean;
  /** False on a host with no usable ffmpeg: generation does not run at all. */
  available: boolean;
  /** Present, eligible video Files of the Library. */
  eligible: number;
  /** Of those, Files with a fresh, ready set. */
  ready: number;
  failed: SeekPreviewFailure[];
}

/** One tile on Home: an enabled Online source (ADR-0068), by the name its Plugin
 * gave it. `iconUrl` is the Server's own path to the tile image, or null when the
 * package carried no icon (the client draws a generic tile with the name). */
export interface OnlineSource {
  id: string;
  name: string;
  iconUrl: string | null;
}

/** One playable video in an Online row. `thumbnailUrl` is the Server's own proxy
 * (same-origin, media-cookie authenticated), never the source's address. */
export interface OnlineItem {
  id: string;
  title: string;
  thumbnailUrl: string;
  durationMs: number;
  description?: string;
  publishedAt?: string;
}

/** One labelled shelf of an Online source's page. */
export interface OnlineRow {
  id: string;
  label: string;
  items: OnlineItem[];
  /** The opaque token that asks for the row's next page; null when it has no more. */
  nextCursor: string | null;
}

/** One more page of an Online row (`GET /onlineSources/{id}/rows/{rowId}?cursor=`).
 * `nextCursor` is absent on the last page. */
export interface OnlineRowPage {
  items: OnlineItem[];
  nextCursor?: string | null;
}

/** What starting an Online item answers: a session and a stream-token URL (the
 * token is the credential, so the `<video>` needs no header or cookie). */
export interface OnlinePlayback {
  sessionId: string;
  streamUrl: string;
  /** "progressive" is a file a `<video>` plays directly; "hls" is a playlist the
   * server's ffmpeg encodes (absent reads as progressive). */
  format?: "progressive" | "hls";
}

// --- Admin: server filesystem browser --------------------------------------

/** One quick-navigation shortcut returned by `GET /api/v1/filesystem/directories`
 * (e.g. Home, `/`, or a Windows drive root like `C:\`). */
export interface DirectoryRoot {
  label: string;
  path: string;
}

/** One child directory entry returned by `GET /api/v1/filesystem/directories`. */
export interface DirectoryEntry {
  name: string;
  path: string;
  readable: boolean;
}

/** Raw response shape of `GET /api/v1/filesystem/directories` (Admin). */
export interface DirectoryListingRaw {
  path?: string;
  parent?: string;
  roots?: DirectoryRoot[] | null;
  directories?: DirectoryEntry[] | null;
}

/** Normalized response of `GET /api/v1/filesystem/directories` (Admin).
 * - `path` is `""` at the Windows virtual drives-list level.
 * - `parent` is `undefined` at POSIX `/` or the Windows drives-list level, and
 *   `""` at a Windows drive root (e.g. `C:\`) so navigating up returns to the
 *   drives list via `?path=`. */
export interface DirectoryListing {
  path: string;
  parent?: string;
  roots: DirectoryRoot[];
  directories: DirectoryEntry[];
}

/** Query options for `GET /api/v1/filesystem/directories`. */
export interface BrowseDirectoriesOptions {
  /** Absolute path to browse. Omit (`undefined`) to let the server pick its
   * default starting directory (Home, falling back to `/` or Windows drives);
   * pass `""` explicitly (`?path=`) to browse the Windows virtual drives list. */
  path?: string;
  /** Include dot-prefixed / OS-hidden directories when true. Defaults to false. */
  showHidden?: boolean;
}

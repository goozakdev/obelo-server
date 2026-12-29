import { ApiError, NetworkError, isAbort, parseErrorEnvelope } from "./errors";
import { webTokenStore, supportsRetention, type TokenStore } from "./token";
import {
  normalizeAlbumTracks,
  normalizeArtistAlbums,
  normalizeArtistsPage,
  normalizeCollection,
  normalizeCollectionDetail,
  normalizeCollectionSummary,
  normalizeDirectoryListing,
  normalizeEnrichmentAttentionTitle,
  normalizeNeedsReviewItem,
  normalizeHome,
  normalizeLibrary,
  normalizeMatchOverride,
  normalizeMatcher,
  normalizeSeriesSlots,
  normalizePlaylist,
  normalizePlaylistDetail,
  normalizePlaylistSummary,
  normalizeEnrichPassState,
  normalizeScanStatus,
  normalizeSeasonEpisodes,
  normalizeShowSeasons,
  normalizeShowsPage,
  normalizeTitleDetail,
  normalizeTitlesPage,
  normalizeShowProblems,
  normalizeUnmatchedFile,
  normalizeUserDetail,
  normalizeWatchState,
} from "./normalize";
import type {
  AlbumEditions,
  AlbumTracks,
  AlbumTracksResponseRaw,
  Favorite,
  FavoritesResponseRaw,
  ArtistAlbums,
  ArtistAlbumsResponseRaw,
  ArtistsPage,
  ArtistsResponseRaw,
  AdminUser,
  DeviceApprovalResponse,
  ArtworkCandidate,
  ArtworkCandidatesResult,
  EntityMetadataEditInput,
  Collection,
  CollectionDetail,
  CollectionDetailRaw,
  CollectionRaw,
  CollectionSummary,
  CollectionsResponseRaw,
  CreateCollectionInput,
  CreateLibraryInput,
  UpdateLibraryInput,
  UpdateCollectionInput,
  CreateUserInput,
  Device,
  DevicesResponse,
  BrowseDirectoriesOptions,
  DirectoryListing,
  DirectoryListingRaw,
  EnrichmentAttentionTitle,
  EnrichmentAttentionTitleRaw,
  EnrichmentCandidatesResult,
  EpisodeCandidatesResult,
  EnrichmentSearchOptions,
  EntityEnrichmentDetail,
  FixMatchInput,
  NeedsReviewItem,
  NeedsReviewItemRaw,
  HomeResponseRaw,
  HomeRows,
  LibrariesResponse,
  Library,
  Link,
  LinkInvite,
  ListTitlesOptions,
  LoginRequest,
  LoginResult,
  MatchOverride,
  MatchOverrideRaw,
  MatcherApplyInput,
  MatcherDocument,
  MatcherDocumentRaw,
  SeriesSlots,
  SeriesSlotsRaw,
  MetadataEditInput,
  MetadataProvidersView,
  UpdateMetadataProvidersInput,
  UpdateSubtitleProvidersInput,
  EventSinksView,
  UpdateEventSinksInput,
  InstalledPluginsView,
  InstallPluginAnswer,
  PluginUpgradeAnswer,
  PluginUninstallPreview,
  InstallPluginFromURLInput,
  PluginCatalogView,
  SetPluginCatalogInput,
  PluginPublishersView,
  PinPluginPublisherInput,
  PluginSettingsInput,
  TestProviderResult,
  EnrichmentPolicy,
  EnrichMode,
  EnrichPassState,
  EnrichPassStateRaw,
  UpdateEnrichmentPolicyInput,
  EnrichmentConsent,
  Playlist,
  PlaylistDetail,
  PlaylistDetailRaw,
  PlaylistRaw,
  PlaylistSummary,
  PlaylistsResponseRaw,
  PlaybackDecision,
  PlaybackCeilingInput,
  PlaybackState,
  ScanMode,
  ScanStatus,
  ScanStatusRaw,
  TargetedScanEntity,
  SeasonEpisodes,
  SeasonEpisodesResponseRaw,
  ServerInfo,
  SetupRequest,
  SetupResult,
  ShowProblems,
  ShowProblemsRaw,
  ShowSeasons,
  ShowSeasonsResponseRaw,
  ShowsPage,
  ShowsResponseRaw,
  StartPlaybackOptions,
  SubtitleCandidate,
  SubtitleProvidersView,
  SubtitleTrack,
  TailnetSettingsView,
  UpdateTailnetInput,
  TitleDetail,
  TitleDetailRaw,
  TitlesPage,
  TitlesResponseRaw,
  TranscodingSnapshot,
  UnmatchedFile,
  UnmatchedFileRaw,
  User,
  UserDetail,
  UserDetailRaw,
  UsersResponse,
  WatchStateResult,
  WebReference,
  Marker,
  StartupStatus,
  SignInProvidersView,
  LyricProvidersView,
  GroupMappingRule,
  GroupMappingView,
  ResyncResult,
  MarkerDetection,
  SeekPreviewStatus,
  RedirectSignInProvidersView,
  RedirectSignInCallbackRequest,
  MarkerAutoSkip,
  ExternalIdentity,
  ExternalIdentitiesView,
  AttachProof,
  ReauthGrant,
} from "./types";
import type {
  DeviceProfile,
  Lyrics,
  OnlinePlayback,
  OnlineItem,
  OnlineRow,
  OnlineRowPage,
  OnlineSource,
  PlaybackConstraints,
} from "./types";

// ApiClient is the SINGLE place in the app that talks HTTP to /api/v1
// (PRD: "the one seam"). Components and hooks call its typed methods; they must
// never call `fetch` directly. It:
//   - prefixes every path with /api/v1 (same-origin in production — the
//     monolith serves the SPA, so paths are relative; ADR-0006),
//   - attaches `Authorization: Bearer <token>` when the token store has one,
//   - parses the standard error envelope into a typed ApiError, and
//   - maps a failed fetch (unreachable server) into a typed NetworkError.
//
// New endpoints are added as methods here (getServerInfo today; login, browse,
// playback, … in later slices), keeping all request/response/error mapping in
// one tested module.

/** Version prefix every route lives under (docs/api-contract.md). */
export const API_PREFIX = "/api/v1";

/** Backoff for reopening a failed events stream: base doubles per failure up to the cap. */
const EVENTS_RETRY_BASE_MS = 1000;
const EVENTS_RETRY_MAX_MS = 30000;

/** The named SSE event types the server publishes over GET /events (ADR-0016,
 * docs/api-contract.md §"Real-time updates"). EventSource only delivers events
 * whose name has a registered listener, so a server event type only reaches the
 * app once it appears here. `enrichProgress` is broadcast; `scanProgress` /
 * `libraryUpdated` are library-scoped; the session events are Admin-only. */
export const EVENT_TYPES = [
  "enrichProgress",
  "scanProgress",
  "libraryUpdated",
  "sessionStarted",
  "nowPlaying",
  "sessionEnded",
  // The Tailnet node's condition changed (ADR-0043) — Admin-only, and a bare
  // nudge: it carries no payload because the settings GET is the truth. It is
  // what makes the login link appear without a reload.
  "tailscaleState",
  // A Link moved between connected / unreachable / revoked (ADR-0056 §6) —
  // Admin-only. It carries `{ linkId }` and nothing else, on the same principle:
  // GET /links is the truth. It is what turns a friend's server going dark into
  // a badge on the Linked servers page with nobody pressing reload.
  "linkState",
] as const;

export interface ApiClientOptions {
  /** Override the base URL. Defaults to "" (same-origin). Tests may point this
   * at a mock server. */
  baseUrl?: string;
  /** Where the bearer token lives. Defaults to localStorage-backed storage. */
  tokenStore?: TokenStore;
  /** Injectable fetch for tests; defaults to the global fetch. */
  fetchImpl?: typeof fetch;
  /** Called once whenever any request comes back unauthorized (401). The auth
   * layer wires this to "clear the session and route to login" (PRD: a global
   * 401 path). Kept as a single callback so there is exactly one place that
   * reacts to a dead session, no matter which call surfaced it. */
  onUnauthorized?: () => void;
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  signal?: AbortSignal;
  /** When true, a 401 from this request does NOT fire the global unauthorized
   * handler — the caller handles it. Used by login/setup, where a 401 means
   * "bad credentials" to show on the form, not "session expired, go to login"
   * (we are already there). */
  skipUnauthorizedHandler?: boolean;
  /** Let the request outlive the page (fetch `keepalive`) — for a final report sent
   * while the tab unloads. */
  keepalive?: boolean;
}

/** enrichmentSearchParams builds the Edit-item search query string from the query
 * plus optional artist/release narrowing + paging (item-editing/search-improvements,
 * needs-fixing/06). A blank artist or release / page 0 are omitted so the URL stays
 * clean for the common case — which includes every video search, where neither
 * narrowing axis exists. */
function enrichmentSearchParams(
  query: string,
  opts: EnrichmentSearchOptions,
): URLSearchParams {
  const params = new URLSearchParams({ q: query });
  const artist = opts.artist?.trim();
  if (artist) params.set("artist", artist);
  const release = opts.release?.trim();
  if (release) params.set("release", release);
  if (opts.page && opts.page > 0) params.set("page", String(opts.page));
  return params;
}

export class ApiClient {
  private readonly baseUrl: string;
  private readonly tokenStore: TokenStore;
  private readonly fetchImpl: typeof fetch;
  private onUnauthorized?: () => void;

  constructor(opts: ApiClientOptions = {}) {
    this.baseUrl = opts.baseUrl ?? "";
    this.tokenStore = opts.tokenStore ?? webTokenStore();
    this.fetchImpl = opts.fetchImpl ?? globalThis.fetch.bind(globalThis);
    this.onUnauthorized = opts.onUnauthorized;
  }

  /** Register (or replace) the single 401 handler. The auth provider sets this
   * on mount so a stale/revoked token anywhere clears the session and routes to
   * login. Returning the prior handler is unnecessary; one owner at a time. */
  setUnauthorizedHandler(fn: (() => void) | undefined): void {
    this.onUnauthorized = fn;
  }

  /** The bearer token currently attached to requests, if any. */
  get token(): string | null {
    return this.tokenStore.get();
  }

  /** Replace (or clear, with null) the stored bearer token. Login sets it;
   * a 401 or logout clears it (issue 02 wires the call sites). */
  setToken(token: string | null): void {
    this.tokenStore.set(token);
  }

  /** Choose token retention for subsequently-stored tokens — the "Remember me"
   * seam (appletv-parity/10). `true` → durable (localStorage, survives a tab
   * close); `false` → session-only (sessionStorage, gone on tab close). A no-op
   * when the token store doesn't support retention (e.g. a memory store in tests).
   * NO password is ever stored either way — only the opaque bearer token. */
  setTokenDurable(durable: boolean): void {
    if (supportsRetention(this.tokenStore)) this.tokenStore.setDurable(durable);
  }

  // --- Endpoints ---------------------------------------------------------

  /** `GET /api/v1/server` — the handshake. Reports version, supported API
   * versions, the feature-flags map, and whether first-run setup is required. */
  getServerInfo(signal?: AbortSignal): Promise<ServerInfo> {
    return this.request<ServerInfo>("/server", { signal });
  }

  /** `POST /api/v1/setup` — create the first Admin (claim token only when the
   * handshake's setupClaimRequired says so, ADR-0072). A 401
   * is handled by the caller (invalid claim shows on the form), not the global
   * handler. Does NOT log in or store a token; the caller proceeds to login. */
  setup(req: SetupRequest, signal?: AbortSignal): Promise<SetupResult> {
    return this.request<SetupResult>("/setup", {
      method: "POST",
      body: req,
      signal,
      skipUnauthorizedHandler: true,
    });
  }

  /** `POST /api/v1/auth/login` — exchange credentials for a bearer token, then
   * STORE the token so every subsequent request is authenticated. A 401 here is
   * "invalid credentials" for the form, not a session-expiry redirect, so the
   * global handler is skipped. The server also sets the media cookie on this
   * call (for browser <video>/<img>); the client need not touch it. */
  async login(req: LoginRequest, signal?: AbortSignal): Promise<LoginResult> {
    const res = await this.request<LoginResult>("/auth/login", {
      method: "POST",
      body: req,
      signal,
      skipUnauthorizedHandler: true,
    });
    this.setToken(res.token);
    return res;
  }

  /** `POST /api/v1/auth/logout` — revoke the current token server-side (and
   * clear the media cookie), then drop the local token regardless of the
   * outcome (a network failure must not strand a "still logged in" UI). */
  async logout(signal?: AbortSignal): Promise<void> {
    try {
      await this.request<void>("/auth/logout", {
        method: "POST",
        signal,
        // A 401 here means the token was already dead; either way we are logging
        // out, so don't fire the global redirect — the caller clears the session.
        skipUnauthorizedHandler: true,
      });
    } finally {
      this.setToken(null);
    }
  }

  /** `POST /api/v1/auth/media-cookie` — re-issue the HttpOnly media cookie so
   * it carries the CURRENT bearer's session token (appletv-parity/12). The instant
   * user switch swaps the bearer from JS, but the media cookie (which authenticates
   * browser `<video>`/`<img>`/HLS GETs, since they cannot send an Authorization
   * header) is HttpOnly and unreachable from JS — so after a switch it still carries
   * the PREVIOUS user's token until the server rewrites it. This is that rewrite.
   *
   * Bearer-only server-side: a lone media cookie cannot authorize its own
   * re-issue. Callers gate this on the `mediaCookieRefresh` feature flag — a server
   * that does not advertise the flag simply doesn't get the refresh (media falls
   * back to today's behaviour), so this is never called blind. 204 No Content on
   * success. */
  async refreshMediaCookie(signal?: AbortSignal): Promise<void> {
    await this.request<void>("/auth/media-cookie", { method: "POST", signal });
  }

  /** `GET /api/v1/devices` — the caller's registered Devices. Used here as a
   * lightweight authenticated probe to confirm a restored token is still valid:
   * a revoked/garbage token returns 401, which fires the global unauthorized
   * handler (clear session → route to login). Later issues add the devices UI. */
  verifySession(signal?: AbortSignal): Promise<unknown> {
    return this.request<unknown>("/devices", { signal });
  }

  // --- Browse surface (issue 03) -----------------------------------------

  /** `GET /api/v1/libraries` — the caller's Libraries. Today this is an
   * Admin-only endpoint (the backend is single-Admin); a non-Admin would get a
   * 403 the UI surfaces as a readable error. Returns the unwrapped array. */
  async listLibraries(signal?: AbortSignal): Promise<Library[]> {
    const res = await this.request<LibrariesResponse>("/libraries", { signal });
    return (res?.libraries ?? []).map(normalizeLibrary);
  }

  /** `GET /api/v1/libraries/{id}` — one Library (name/kind/roots). */
  async getLibrary(id: string, signal?: AbortSignal): Promise<Library> {
    const res = await this.request<Library>(
      `/libraries/${encodeURIComponent(id)}`,
      { signal },
    );
    return normalizeLibrary(res);
  }

  // --- Admin: libraries & scanning (issue 06) ----------------------------

  /** `POST /api/v1/libraries` (Admin) — create a Movie library at one or more
   * root folders. A root that overlaps another Library's root is rejected with
   * a 409 `FOLDER_OVERLAP` ApiError, which we deliberately do NOT swallow: the
   * create form branches on `code === "FOLDER_OVERLAP"` to render a clear inline
   * error (the only conflict a careful Admin still hits — see ADR-0002). Returns
   * the created Library (normalized). */
  async createLibrary(
    input: CreateLibraryInput,
    signal?: AbortSignal,
  ): Promise<Library> {
    const res = await this.request<Library>("/libraries", {
      method: "POST",
      body: input,
      signal,
    });
    return normalizeLibrary(res);
  }

  /** `PATCH /api/v1/libraries/{id}` (Admin) — a partial edit: rename the Library
   * and/or append root folders. An absent `name` leaves the name unchanged; an
   * added folder overlapping any existing root is rejected with a 409
   * `FOLDER_OVERLAP` ApiError (deliberately NOT swallowed, exactly as
   * createLibrary). Returns the updated Library (normalized, with its merged
   * roots). */
  async updateLibrary(
    id: string,
    input: UpdateLibraryInput,
    signal?: AbortSignal,
  ): Promise<Library> {
    const res = await this.request<Library>(
      `/libraries/${encodeURIComponent(id)}`,
      { method: "PATCH", body: input, signal },
    );
    return normalizeLibrary(res);
  }

  /** `DELETE /api/v1/libraries/{id}` (Admin) — remove a Library (and its catalog
   * rows). 204 No Content on success; a missing Library is 404. */
  deleteLibrary(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/libraries/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `GET /api/v1/filesystem/directories` (Admin) — list subdirectories on the
   * server host for the folder browser modal.
   *
   * Distinguishes `options.path === undefined` (omitted from the query string so
   * the server defaults to Home) from `options.path === ""` (sends `?path=` so
   * Windows lists its virtual drives-list level when navigating up from `C:\`). */
  async browseDirectories(
    options: BrowseDirectoriesOptions = {},
    signal?: AbortSignal,
  ): Promise<DirectoryListing> {
    const params = new URLSearchParams();
    if (options.path !== undefined) {
      params.set("path", options.path);
    }
    if (options.showHidden) {
      params.set("showHidden", "true");
    }
    const qs = params.toString();
    const res = await this.request<DirectoryListingRaw>(
      `/filesystem/directories${qs ? `?${qs}` : ""}`,
      { signal },
    );
    return normalizeDirectoryListing(res);
  }

  /** `POST /api/v1/libraries/{id}/scan` (Admin) — trigger a scan. Incremental by
   * default (ADR-0008: only new/changed/absent files); `mode: "full"` forces a
   * full re-derivation. The trigger is asynchronous: the server accepts it (202)
   * and runs the scan in the background, returning a `running` status right away.
   * The scan continues server-side regardless of this client, so navigating away
   * does not cancel it; track it to completion via {@link getScanStatus} polling
   * (or the scanProgress SSE stream). */
  async scanLibrary(
    id: string,
    opts: { mode?: ScanMode } = {},
    signal?: AbortSignal,
  ): Promise<ScanStatus> {
    const qs = opts.mode === "full" ? "?mode=full" : "";
    const res = await this.request<ScanStatusRaw>(
      `/libraries/${encodeURIComponent(id)}/scan${qs}`,
      { method: "POST", signal },
    );
    return normalizeScanStatus(res);
  }

  /** `POST /api/v1/libraries/{id}/enrich` (Admin) — START an Enrichment pass.
   * Resolves with the started-ack (202) as soon as the pass is queued; it does
   * NOT wait for the pass, exactly like {@link scanLibrary}.
   *
   * It used to be synchronous, and that is the bug this signature exists to make
   * impossible (ADR-0051's amendment). A recheck of a real library is fifteen
   * minutes of provider calls: the fetch simply hung, the operator reloaded the
   * page, and the reload aborted the request — killing the pass with it. Track a
   * pass through the `enrichProgress` SSE stream (ADR-0016), whose terminal
   * `complete` event carries the summary, and {@link getEnrichPassState} for the
   * "what is running right now?" read a freshly-loaded page needs.
   *
   * `started: false` in the ack means a pass was ALREADY running for that library
   * and this press started nothing — which is a normal outcome, not an error. A
   * server running no background passes at all answers 503 `ENRICH_UNAVAILABLE`,
   * and a full queue 503 `ENRICH_BUSY`; both surface as readable ApiErrors,
   * deliberately, because both used to be silence.
   *
   * `mode: "recheck"` is the one an operator reaches for after a matching
   * improvement ships (ADR-0051): it re-asks the settled non-answers — `unmatched`
   * items and parked failures — on top of the never-enriched ones, and leaves
   * everything already matched alone. `"full"` re-resolves the whole Library. */
  async enrichLibrary(
    id: string,
    opts: { mode?: EnrichMode } = {},
    signal?: AbortSignal,
  ): Promise<EnrichPassState> {
    const qs = opts.mode && opts.mode !== "new" ? `?mode=${encodeURIComponent(opts.mode)}` : "";
    const res = await this.request<EnrichPassStateRaw>(
      `/libraries/${encodeURIComponent(id)}/enrich${qs}`,
      { method: "POST", signal },
    );
    return normalizeEnrichPassState(res);
  }

  /** `GET /api/v1/libraries/{id}/enrich` (Admin) — is an Enrichment pass running
   * over this library, how far along, and what came of the last one.
   *
   * This is what lets a RELOADED page rejoin a pass in flight instead of showing
   * an idle button, which is the whole reason the operator killed theirs: they saw
   * nothing happening and reloaded. The status is in memory on the server, so a
   * library reads idle with no `lastPass` after a restart — honest, because a
   * status that survived the process would be claiming a pass had. */
  async getEnrichPassState(id: string, signal?: AbortSignal): Promise<EnrichPassState> {
    const res = await this.request<EnrichPassStateRaw>(
      `/libraries/${encodeURIComponent(id)}/enrich`,
      { signal },
    );
    return normalizeEnrichPassState(res);
  }

  /** `POST /api/v1/{titles|shows|albums|artists}/{id}/scan` (Admin) — a Targeted
   * scan (ADR-0030): re-walk just this browsable entity's on-disk folders, rather
   * than its whole Library. Asynchronous like {@link scanLibrary} (202 with the
   * scope-tagged, running status) and reusing the same per-Library lock + status
   * row, so completion is tracked via the same scanProgress SSE / status polling.
   * An entity whose Files are all Missing is a 409 `NO_FILES` ApiError, which we
   * deliberately do NOT swallow so the caller can report "nothing to scan". */
  async scanEntity(
    entityType: TargetedScanEntity,
    id: string,
    signal?: AbortSignal,
  ): Promise<ScanStatus> {
    const res = await this.request<ScanStatusRaw>(
      `/${entityType}/${encodeURIComponent(id)}/scan`,
      { method: "POST", signal },
    );
    return normalizeScanStatus(res);
  }

  /** `GET /api/v1/libraries/{id}/scan` — the pollable scan status (state +
   * counts). The admin hub polls this on an interval while a scan is running and
   * stops when it reaches idle/error (no SSE in v1). */
  async getScanStatus(id: string, signal?: AbortSignal): Promise<ScanStatus> {
    const res = await this.request<ScanStatusRaw>(
      `/libraries/${encodeURIComponent(id)}/scan`,
      { signal },
    );
    return normalizeScanStatus(res);
  }

  /** `GET /api/v1/libraries/{id}/titles` — one cursor-paginated, sortable page
   * of a Library's Title summaries. Returns the normalized page: `titles` is
   * always an array (each summary's `omitempty` holes filled), and `nextCursor`
   * is null on the last page so callers stop paginating. `sort` maps to the
   * API's `sort=` param: "title" (default) or "dateAdded". */
  async listTitles(
    libraryId: string,
    opts: ListTitlesOptions = {},
    signal?: AbortSignal,
  ): Promise<TitlesPage> {
    const params = new URLSearchParams();
    if (opts.limit != null) params.set("limit", String(opts.limit));
    if (opts.cursor) params.set("cursor", opts.cursor);
    if (opts.sort) params.set("sort", opts.sort);
    if (opts.filter) params.set(`filter[${opts.filter.type}]`, opts.filter.value);
    const qs = params.toString();
    const path = `/libraries/${encodeURIComponent(libraryId)}/titles${
      qs ? `?${qs}` : ""
    }`;
    const res = await this.request<TitlesResponseRaw>(path, { signal });
    return normalizeTitlesPage(res);
  }

  /** `GET /api/v1/titles/{id}` — one Title with its nested Editions → Files →
   * Streams, artwork links, and the calling User's watch state. Normalized so
   * `omitempty` booleans/numbers are present and lists are arrays. */
  async getTitle(id: string, signal?: AbortSignal): Promise<TitleDetail> {
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(id)}`,
      { signal },
    );
    return normalizeTitleDetail(res);
  }

  // --- TV browse surface (issue tv-music/01) -----------------------------

  /** `GET /api/v1/libraries/{id}/titles` for a TV Library — one cursor-paginated
   * page of SHOWS (the top-level grid). The server returns `{ shows, nextCursor }`
   * for a TV Library (vs `{ titles, ... }` for a Movie Library); callers pick this
   * after branching on `library.kind`. Normalized like the Movie titles page. */
  async listShows(
    libraryId: string,
    opts: ListTitlesOptions = {},
    signal?: AbortSignal,
  ): Promise<ShowsPage> {
    const params = new URLSearchParams();
    if (opts.limit != null) params.set("limit", String(opts.limit));
    if (opts.cursor) params.set("cursor", opts.cursor);
    if (opts.filter) params.set(`filter[${opts.filter.type}]`, opts.filter.value);
    const qs = params.toString();
    const path = `/libraries/${encodeURIComponent(libraryId)}/titles${
      qs ? `?${qs}` : ""
    }`;
    const res = await this.request<ShowsResponseRaw>(path, { signal });
    return normalizeShowsPage(res);
  }

  /** `GET /api/v1/shows/{id}/seasons` — a Show plus its Seasons (ordered, hidden
   * excluded), each with its visible-Episode count. An unknown/inaccessible Show
   * is 404 (hide-existence). */
  async getShowSeasons(
    showId: string,
    signal?: AbortSignal,
  ): Promise<ShowSeasons> {
    const res = await this.request<ShowSeasonsResponseRaw>(
      `/shows/${encodeURIComponent(showId)}/seasons`,
      { signal },
    );
    return normalizeShowSeasons(res);
  }

  /** `GET /api/v1/seasons/{id}/episodes` — a Season plus its Episodes (Titles) in
   * order, each decorated with the calling User's watch state (resume/watched).
   * An unknown/inaccessible Season is 404. */
  async getSeasonEpisodes(
    seasonId: string,
    signal?: AbortSignal,
  ): Promise<SeasonEpisodes> {
    const res = await this.request<SeasonEpisodesResponseRaw>(
      `/seasons/${encodeURIComponent(seasonId)}/episodes`,
      { signal },
    );
    return normalizeSeasonEpisodes(res);
  }

  // --- Music browse surface (issue tv-music/03) --------------------------

  /** `GET /api/v1/libraries/{id}/titles` for a Music Library — one cursor-
   * paginated page of ARTISTS (the top-level list). The server returns
   * `{ artists, nextCursor }` for a Music Library (vs `{ titles }` / `{ shows }`);
   * callers pick this after branching on `library.kind`. */
  async listArtists(
    libraryId: string,
    opts: ListTitlesOptions = {},
    signal?: AbortSignal,
  ): Promise<ArtistsPage> {
    const params = new URLSearchParams();
    if (opts.limit != null) params.set("limit", String(opts.limit));
    if (opts.cursor) params.set("cursor", opts.cursor);
    const qs = params.toString();
    const path = `/libraries/${encodeURIComponent(libraryId)}/titles${
      qs ? `?${qs}` : ""
    }`;
    const res = await this.request<ArtistsResponseRaw>(path, { signal });
    return normalizeArtistsPage(res);
  }

  /** `GET /api/v1/artists/{id}/albums` — an Artist plus its Albums (ordered,
   * hidden excluded), each with its visible-Track count. An unknown/inaccessible
   * Artist is 404 (hide-existence). */
  async getArtistAlbums(
    artistId: string,
    signal?: AbortSignal,
  ): Promise<ArtistAlbums> {
    const res = await this.request<ArtistAlbumsResponseRaw>(
      `/artists/${encodeURIComponent(artistId)}/albums`,
      { signal },
    );
    return normalizeArtistAlbums(res);
  }

  /** `GET /api/v1/albums/{id}/tracks` — an Album plus its Tracks (Titles) in
   * disc/track order, each decorated with the calling User's watch state. An
   * unknown/inaccessible Album is 404. */
  async getAlbumTracks(
    albumId: string,
    signal?: AbortSignal,
  ): Promise<AlbumTracks> {
    const res = await this.request<AlbumTracksResponseRaw>(
      `/albums/${encodeURIComponent(albumId)}/tracks`,
      { signal },
    );
    return normalizeAlbumTracks(res);
  }

  /** `GET /api/v1/favorites` — the caller's favorited Albums and Tracks, newest
   * first, mixed. Items outside the caller's Library access are omitted. */
  async listFavorites(signal?: AbortSignal): Promise<Favorite[]> {
    const res = await this.request<FavoritesResponseRaw>("/favorites", { signal });
    return res?.favorites ?? [];
  }

  /** `PUT /api/v1/favorites/{id}` — favorite an Album (its id) or a Track (its
   * Title id). Idempotent; 204 No Content. Another kind of Title is a 422
   * `KIND_MISMATCH`; an unknown/inaccessible id is 404. */
  addFavorite(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/favorites/${encodeURIComponent(id)}`, {
      method: "PUT",
      signal,
    });
  }

  /** `DELETE /api/v1/favorites/{id}` — clear a favorite. Idempotent; 204. */
  removeFavorite(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/favorites/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `GET /api/v1/home` — the calling User's two computed rows: Continue
   * Watching (in-progress Titles, 2%–90% band, most-recent first) and Recently
   * Added (newest-added first). The server computes both (never stored); the
   * client just renders them. Each entry is normalized to the same summary shape
   * the grid uses, so Home cards reuse the grid's PosterTile unchanged. A
   * brand-new/empty server yields two empty arrays. */
  async getHome(signal?: AbortSignal): Promise<HomeRows> {
    const res = await this.request<HomeResponseRaw>("/home", { signal });
    return normalizeHome(res);
  }

  // --- Online sources (ADR-0068) -------------------------------------------

  /** `GET /api/v1/onlineSources` — the tile list: one entry per enabled source.
   * Served from the registry, so it never calls a Plugin; a caller who may not see
   * sources gets an empty list. Its own endpoint, never part of {@link getHome}. */
  async getOnlineSources(signal?: AbortSignal): Promise<OnlineSource[]> {
    const res = await this.request<{ sources?: OnlineSource[] }>("/onlineSources", { signal });
    return res.sources ?? [];
  }

  /** `GET /api/v1/onlineSources/{id}/rows` — a source's page. The only call that
   * runs the Plugin, so it can fail with a 502 `SOURCE_UNAVAILABLE` the page turns
   * into "{source} isn't responding" and a retry. */
  async getOnlineRows(sourceId: string, signal?: AbortSignal): Promise<OnlineRow[]> {
    const res = await this.request<{ rows?: OnlineRow[] }>(
      `/onlineSources/${encodeURIComponent(sourceId)}/rows`,
      { signal },
    );
    return res.rows ?? [];
  }

  /** `GET /api/v1/onlineSources/{id}/rows/{rowId}?cursor=` — the next page of one
   * row, by the opaque cursor an earlier answer named. `nextCursor` comes back
   * null on the last page (the server omits it). */
  async getOnlineRowPage(
    sourceId: string,
    rowId: string,
    cursor: string,
    signal?: AbortSignal,
  ): Promise<{ items: OnlineItem[]; nextCursor: string | null }> {
    const res = await this.request<OnlineRowPage>(
      `/onlineSources/${encodeURIComponent(sourceId)}/rows/${encodeURIComponent(rowId)}?cursor=${encodeURIComponent(cursor)}`,
      { signal },
    );
    return { items: res.items ?? [], nextCursor: res.nextCursor ?? null };
  }

  /** `GET /api/v1/onlineSources/{id}/search?q=` — the items the source finds for a
   * query, for the source page only (never global search). Every call runs the
   * Plugin; nothing is cached. Fails with a 502 `SOURCE_UNAVAILABLE` the page turns
   * into "{source} isn't responding". */
  async searchOnlineItems(sourceId: string, query: string, signal?: AbortSignal): Promise<OnlineItem[]> {
    const res = await this.request<{ items?: OnlineItem[] }>(
      `/onlineSources/${encodeURIComponent(sourceId)}/search?q=${encodeURIComponent(query)}`,
      { signal },
    );
    return res.items ?? [];
  }

  /** `POST /api/v1/onlineSources/{id}/items/{itemId}/playback` — resolve the item
   * once and open an Online session. Errors surface as the typed ApiError the
   * player branches on (501 `TRANSCODE_REQUIRED` when no variant plays as-is). */
  startOnlinePlayback(
    sourceId: string,
    itemId: string,
    opts: { deviceProfile: DeviceProfile; constraints: PlaybackConstraints },
    signal?: AbortSignal,
  ): Promise<OnlinePlayback> {
    return this.request<OnlinePlayback>(
      `/onlineSources/${encodeURIComponent(sourceId)}/items/${encodeURIComponent(itemId)}/playback`,
      { method: "POST", body: { deviceProfile: opts.deviceProfile, constraints: opts.constraints }, signal },
    );
  }

  // --- Collections surface (collections-playlists-ui issue 01) -----------

  /** `GET /api/v1/collections` (any authenticated User) — the Collections the
   * caller can see, each a card with a per-viewer member count and a
   * representative poster. The list is ALREADY access-filtered server-side (a
   * Member's restricted Collections — including any with zero visible members —
   * simply aren't returned), so the screen renders exactly what comes back.
   * Returns the unwrapped, normalized array. */
  async listCollections(signal?: AbortSignal): Promise<CollectionSummary[]> {
    const res = await this.request<CollectionsResponseRaw>("/collections", {
      signal,
    });
    return (res?.collections ?? []).map(normalizeCollectionSummary);
  }

  /** `GET /api/v1/collections/{id}` (any authenticated User) — one Collection
   * plus its visible member Titles. Members come back in the SAME summary shape
   * a browse grid uses (decoration parity), so they reuse PosterTile/the grid
   * unchanged. A Member with zero visible members gets a 404 (hide-existence)
   * the caller surfaces as a readable "not found" state. Returns the normalized
   * detail. */
  async getCollection(
    id: string,
    signal?: AbortSignal,
  ): Promise<CollectionDetail> {
    const res = await this.request<CollectionDetailRaw>(
      `/collections/${encodeURIComponent(id)}`,
      { signal },
    );
    return normalizeCollectionDetail(res);
  }

  // --- Collection curation (collections-playlists-ui issue 02) -----------
  //
  // The Admin-scope write surface (server-enforced; the UI gate on isAdmin is
  // convenience). A blank name is a 400 BAD_REQUEST and an unknown title id on
  // add is a 422 UNKNOWN_TITLE; neither is swallowed, so the curation screens
  // branch on the readable ApiError (exactly as createLibrary lets FOLDER_OVERLAP
  // through). add-items is IDEMPOTENT — re-adding an existing member is a no-op.

  /** `POST /api/v1/collections` (Admin) — create a Collection. A blank `name` is
   * a 400 `BAD_REQUEST` (surfaced as a readable ApiError). Returns the created,
   * normalized Collection (id/name/description; no member count yet). */
  async createCollection(
    input: CreateCollectionInput,
    signal?: AbortSignal,
  ): Promise<Collection> {
    const body: Record<string, unknown> = { name: input.name };
    if (input.description !== undefined) body.description = input.description;
    const res = await this.request<CollectionRaw>("/collections", {
      method: "POST",
      body,
      signal,
    });
    return normalizeCollection(res);
  }

  /** `PUT /api/v1/collections/{id}` (Admin) — rename and/or re-describe a
   * Collection. A blank `name` is a 400 `BAD_REQUEST`; an unknown id is 404.
   * Returns the updated, normalized Collection. */
  async updateCollection(
    id: string,
    input: UpdateCollectionInput,
    signal?: AbortSignal,
  ): Promise<Collection> {
    const body: Record<string, unknown> = { name: input.name };
    if (input.description !== undefined) body.description = input.description;
    const res = await this.request<CollectionRaw>(
      `/collections/${encodeURIComponent(id)}`,
      { method: "PUT", body, signal },
    );
    return normalizeCollection(res);
  }

  /** `DELETE /api/v1/collections/{id}` (Admin) — remove a Collection. 204 No
   * Content on success; an unknown id is 404. */
  deleteCollection(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/collections/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `POST /api/v1/collections/{id}/items` (Admin) — add one or more Titles to a
   * Collection. IDEMPOTENT: re-adding an existing member is a harmless no-op
   * (204). A title id that doesn't exist is a 422 `UNKNOWN_TITLE`, left to
   * surface as a readable ApiError; an unknown Collection is 404. */
  addCollectionItems(
    id: string,
    titleIds: string[],
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/collections/${encodeURIComponent(id)}/items`,
      { method: "POST", body: { titleIds }, signal },
    );
  }

  /** `DELETE /api/v1/collections/{id}/items/{titleId}` (Admin) — remove one
   * member Title from a Collection. 204 No Content on success; an unknown
   * Collection is 404. */
  removeCollectionItem(
    id: string,
    titleId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/collections/${encodeURIComponent(id)}/items/${encodeURIComponent(titleId)}`,
      { method: "DELETE", signal },
    );
  }

  // --- Playlists surface (collections-playlists-ui issue 03) -------------
  //
  // User-owned, PRIVATE, ordered, single-media-kind queues. Every route is
  // owner == caller — there is NO Admin override; a non-owner (Member OR Admin)
  // gets a 404 (hide-existence), which the screens surface as a readable "not
  // found" state. Members come back in the SAME titleSummary shape a browse grid
  // uses PLUS an `itemId`. The append refusals (422 KIND_MISMATCH — the Title's
  // kind doesn't fit a typed Playlist; 422 UNKNOWN_TITLE) are NOT swallowed, so
  // the "Add to playlist" affordance branches on the readable ApiError (exactly
  // as createLibrary lets FOLDER_OVERLAP through).

  /** `GET /api/v1/playlists` — the caller's OWN playlists only (each a card with
   * its name, kind, and item count). Another User's playlists never appear.
   * Returns the unwrapped, normalized array. */
  async listPlaylists(signal?: AbortSignal): Promise<PlaylistSummary[]> {
    const res = await this.request<PlaylistsResponseRaw>("/playlists", {
      signal,
    });
    return (res?.playlists ?? []).map(normalizePlaylistSummary);
  }

  /** `GET /api/v1/playlists/{id}` — one playlist the caller OWNS plus its members
   * in POSITION order (and its kind). Members reuse the browse summary shape PLUS
   * an `itemId`, so they drop into PosterTile/the grid unchanged. A non-owner
   * (incl. an Admin) gets a 404 (hide-existence) the caller surfaces as "not
   * found". Returns the normalized detail. */
  async getPlaylist(id: string, signal?: AbortSignal): Promise<PlaylistDetail> {
    const res = await this.request<PlaylistDetailRaw>(
      `/playlists/${encodeURIComponent(id)}`,
      { signal },
    );
    return normalizePlaylistDetail(res);
  }

  /** `POST /api/v1/playlists` `{ name }` — create an empty, untyped playlist owned
   * by the caller. A blank `name` is a 400 `BAD_REQUEST` (surfaced as a readable
   * ApiError). Returns the created, normalized Playlist (kind "" until its first
   * item fixes it). */
  async createPlaylist(name: string, signal?: AbortSignal): Promise<Playlist> {
    const res = await this.request<PlaylistRaw>("/playlists", {
      method: "POST",
      body: { name },
      signal,
    });
    return normalizePlaylist(res);
  }

  /** `PUT /api/v1/playlists/{id}` `{ name }` — rename a playlist the caller owns. A
   * blank `name` is a 400 `BAD_REQUEST`; a non-owned/unknown id is 404. Returns
   * the updated, normalized Playlist. */
  async renamePlaylist(
    id: string,
    name: string,
    signal?: AbortSignal,
  ): Promise<Playlist> {
    const res = await this.request<PlaylistRaw>(
      `/playlists/${encodeURIComponent(id)}`,
      { method: "PUT", body: { name }, signal },
    );
    return normalizePlaylist(res);
  }

  /** `DELETE /api/v1/playlists/{id}` — delete a playlist the caller owns. 204 No
   * Content on success; a non-owned/unknown id is 404. */
  deletePlaylist(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/playlists/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `POST /api/v1/playlists/{id}/items` `{ titleId }` — append a Title at the END
   * of a playlist the caller owns. The first append fixes the playlist's kind; a
   * later append whose kind doesn't fit is a 422 `KIND_MISMATCH` (left to surface
   * as a readable ApiError), and an unknown title id is a 422 `UNKNOWN_TITLE`.
   * Adding the same Title twice is allowed (two distinct entries). 204 No Content
   * on success; a non-owned playlist is 404. */
  appendPlaylistItem(
    id: string,
    titleId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(`/playlists/${encodeURIComponent(id)}/items`, {
      method: "POST",
      body: { titleId },
      signal,
    });
  }

  /** `PUT /api/v1/playlists/{id}/items` `{ itemIds }` — REPLACE the playlist's
   * whole order with `itemIds`: the FULL desired permutation of the playlist's
   * current item ids (a replace, not a delta). The client computes `itemIds` from
   * the live member list, so it shouldn't produce a mismatched set — but a body
   * that isn't EXACTLY the current item ids is a 422 `ITEM_SET_MISMATCH` no-op,
   * left to surface as a readable ApiError (exactly as createLibrary lets
   * FOLDER_OVERLAP through); a non-owned playlist is 404. 204 No Content on
   * success. */
  reorderPlaylistItems(
    id: string,
    itemIds: string[],
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(`/playlists/${encodeURIComponent(id)}/items`, {
      method: "PUT",
      body: { itemIds },
      signal,
    });
  }

  /** `DELETE /api/v1/playlists/{id}/items/{itemId}` — remove exactly ONE entry by
   * its playlist-item id (so removing one duplicate leaves the other). 204 No
   * Content on success; an itemId that isn't a row of this playlist (or a
   * non-owned playlist) is 404. */
  removePlaylistItem(
    id: string,
    itemId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/playlists/${encodeURIComponent(id)}/items/${encodeURIComponent(itemId)}`,
      { method: "DELETE", signal },
    );
  }

  // --- Watchlist (watchlist 01) ------------------------------------------
  //
  // The per-User system Playlist, addressed by NAME (not id): the server resolves
  // — and lazily seeds — "the caller's Watchlist" on every call, so it is always
  // present. It is an ordinary owner-private Playlist in every other respect (it
  // also shows up in listPlaylists), with the single difference that it can't be
  // renamed or deleted. An append reuses the single-kind Playlist rule (the first
  // movie fixes it to "movie"; a later cross-kind add is a 422 KIND_MISMATCH).

  /** `GET /api/v1/watchlist` — the caller's Watchlist (created on first access)
   * plus its members in position order, decorated exactly like a browse grid.
   * Returns the normalized {@link PlaylistDetail}. */
  async getWatchlist(signal?: AbortSignal): Promise<PlaylistDetail> {
    const res = await this.request<PlaylistDetailRaw>("/watchlist", { signal });
    return normalizePlaylistDetail(res);
  }

  /** `POST /api/v1/watchlist/items` `{ titleId }` — add a Title to the END of the
   * caller's Watchlist (ensuring the Watchlist exists first). A cross-kind add is a
   * 422 `KIND_MISMATCH` and an unknown id a 422 `UNKNOWN_TITLE` (both left to
   * surface as a readable ApiError); adding the same Title twice is allowed. 204 No
   * Content on success. */
  addToWatchlist(titleId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>("/watchlist/items", {
      method: "POST",
      body: { titleId },
      signal,
    });
  }

  /** `DELETE /api/v1/watchlist/items/{itemId}` — remove one entry from the caller's
   * Watchlist by its playlist-item id. 204 on success; an unknown item id is 404. */
  removeFromWatchlist(itemId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(
      `/watchlist/items/${encodeURIComponent(itemId)}`,
      { method: "DELETE", signal },
    );
  }

  // --- Admin: attention surfaces & devices (issue 07) --------------------

  /** `GET /api/v1/libraries/{id}/unmatched` (Admin) — the Library's Unmatched
   * files: recognized media the scanner could not turn into a Title (no
   * extractable identity). Admin-visible, manually matchable, never browsable.
   * Returns the unwrapped, normalized array (each file's `reason` filled). */
  async listUnmatched(
    libraryId: string,
    signal?: AbortSignal,
  ): Promise<UnmatchedFile[]> {
    const res = await this.request<{ files?: UnmatchedFileRaw[] }>(
      `/libraries/${encodeURIComponent(libraryId)}/unmatched`,
      { signal },
    );
    return (res?.files ?? []).map(normalizeUnmatchedFile);
  }

  /** `GET /api/v1/libraries/{id}/overrides` (Admin) — the Library's Match
   * overrides, INCLUDING orphaned ones (the anchor folder was renamed/moved).
   * Returns the unwrapped, normalized array; each override's `orphaned` is a
   * present boolean so the list can highlight orphans unconditionally. */
  async listOverrides(
    libraryId: string,
    signal?: AbortSignal,
  ): Promise<MatchOverride[]> {
    const res = await this.request<{ overrides?: MatchOverrideRaw[] }>(
      `/libraries/${encodeURIComponent(libraryId)}/overrides`,
      { signal },
    );
    return (res?.overrides ?? []).map(normalizeMatchOverride);
  }

  /** `POST /api/v1/libraries/{id}/fix-match` (Admin) — record an identity
   * correction for a folder (the override persists across rescans and, once its
   * folder is renamed, is surfaced as orphaned). The body anchors to a
   * `folderPath` (the directory of the Unmatched file / the needs-review Title's
   * folder) and supplies at least one identity signal: title (+year) or an
   * embedded tmdb/imdb id. A 400 `BAD_REQUEST` (missing identity, etc.) is left
   * to surface as a readable ApiError on the form. Returns the created override
   * (normalized). */
  async fixMatch(
    libraryId: string,
    input: FixMatchInput,
    signal?: AbortSignal,
  ): Promise<MatchOverride> {
    const res = await this.request<MatchOverrideRaw>(
      `/libraries/${encodeURIComponent(libraryId)}/fix-match`,
      { method: "POST", body: input, signal },
    );
    return normalizeMatchOverride(res);
  }

  /** `DELETE /api/v1/libraries/{id}/overrides/{overrideId}` (Admin) — discard one
   * Match override. Offered on an ORPHANED correction, whose anchor folder was
   * renamed or deleted so it can never match anything again. Removing it restores
   * that folder's convention-derived parse and touches no Title and no watch state
   * (ADR-0002/0014). 204 on success; unknown override is 404. */
  deleteOverride(
    libraryId: string,
    overrideId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/libraries/${encodeURIComponent(libraryId)}/overrides/${encodeURIComponent(overrideId)}`,
      { method: "DELETE", signal },
    );
  }

  /** `GET /api/v1/libraries/{id}/enrichmentCandidates?q=…` (Admin) — the same
   * provider search the Edit-item picker uses, anchored to the LIBRARY instead of
   * an item. It exists for the Unmatched file, which by definition has no Title to
   * anchor the per-item route to — the row that most needs a search was the one
   * row that could not have one. The searched kind comes from the Library's media
   * kind (movie → movie, tv → show, music → album). Read-only. */
  async searchLibraryEnrichmentCandidates(
    libraryId: string,
    query: string,
    opts: EnrichmentSearchOptions = {},
    signal?: AbortSignal,
  ): Promise<EnrichmentCandidatesResult> {
    const params = enrichmentSearchParams(query, opts);
    const res = await this.request<EnrichmentCandidatesResult>(
      `/libraries/${encodeURIComponent(libraryId)}/enrichmentCandidates?${params.toString()}`,
      { signal },
    );
    return {
      candidates: res.candidates ?? [],
      hasMore: res.hasMore ?? false,
      resolvedRef: res.resolvedRef ?? false,
    };
  }

  /** `GET /api/v1/libraries/{id}/enrichment-attention` (Admin) — the Library's
   * Titles whose Enrichment could not settle on a record (status unmatched/
   * failed), awaiting a hand-match. A NEW attention dimension, distinct from the
   * identity Unmatched files and needs-review Titles. Returns the unwrapped,
   * normalized array (each entry's `year` filled). */
  async listEnrichmentAttention(
    libraryId: string,
    signal?: AbortSignal,
  ): Promise<EnrichmentAttentionTitle[]> {
    const res = await this.request<{ titles?: EnrichmentAttentionTitleRaw[] }>(
      `/libraries/${encodeURIComponent(libraryId)}/enrichment-attention`,
      { signal },
    );
    return (res?.titles ?? []).map(normalizeEnrichmentAttentionTitle);
  }

  /** `GET /api/v1/libraries/{id}/needs-review` (Admin) — the Library's Movies,
   * Episodes, Tracks, and Shows the scanner flagged as an uncertain identity parse
   * (no year, or non-SxxExx episode numbering), still awaiting resolution. Works
   * for every Library kind (the server descends into TV/Music for us), replacing
   * the old client-side page-walk. Returns the unwrapped, normalized array. */
  async listNeedsReview(
    libraryId: string,
    signal?: AbortSignal,
  ): Promise<NeedsReviewItem[]> {
    const res = await this.request<{ items?: NeedsReviewItemRaw[] }>(
      `/libraries/${encodeURIComponent(libraryId)}/needs-review`,
      { signal },
    );
    return (res?.items ?? []).map(normalizeNeedsReviewItem);
  }

  /** `POST /api/v1/titles/{id}/review` (Admin) — dismiss a Movie / Episode /
   * Track's needs_review flag (the Admin confirms the uncertain parse is fine).
   * The dismissal sticks across rescans. 204 on success; unknown Title is 404. */
  reviewTitle(titleId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(
      `/titles/${encodeURIComponent(titleId)}/review`,
      { method: "POST", signal },
    );
  }

  /** `GET /api/v1/libraries/{id}/show-problems` (Admin) — the per-Show unsettled
   * File counts behind the Needs-Fixing queue's one-row-per-Show collapse. A
   * Library with no Shows answers an empty list, never an error: the queue asks
   * every Library the same question. */
  async listShowProblems(
    libraryId: string,
    signal?: AbortSignal,
  ): Promise<ShowProblems[]> {
    const res = await this.request<{ shows?: ShowProblemsRaw[] }>(
      `/libraries/${encodeURIComponent(libraryId)}/show-problems`,
      { signal },
    );
    return (res?.shows ?? []).map(normalizeShowProblems);
  }

  /** `POST /api/v1/shows/{id}/reviewEpisodes` (Admin) — dismiss the needs_review
   * flag on EVERY flagged Episode of a Show: the "Looks right" behind one
   * collapsed Show row, which stands for the whole set the row counted. One call
   * rather than N, so it cannot half-succeed and leave a row whose remaining count
   * the Admin cannot explain. 204 on success; unknown Show is 404. */
  reviewShowEpisodes(showId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(
      `/shows/${encodeURIComponent(showId)}/reviewEpisodes`,
      { method: "POST", signal },
    );
  }

  /** `POST /api/v1/shows/{id}/review` (Admin) — dismiss a Show's needs_review
   * flag. 204 on success; unknown Show is 404. */
  reviewShow(showId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(
      `/shows/${encodeURIComponent(showId)}/review`,
      { method: "POST", signal },
    );
  }

  /** `GET /api/v1/titles/{id}/enrichmentCandidates?q=…` (Admin) — search the
   * authoritative metadata provider for the records that could decorate this leaf
   * Title, so the Admin can pick the right one and apply it as an Enrichment
   * override (Edit-item "Fix info", ADR-0019). The searched kind is the Title's
   * own kind (server-derived). A blank query returns an empty list; an
   * unconfigured/unreachable provider throws an ApiError (SEARCH_UNAVAILABLE) the
   * box reports. Read-only — identity/watch state untouched. */
  async searchEnrichmentCandidates(
    titleId: string,
    query: string,
    opts: EnrichmentSearchOptions = {},
    signal?: AbortSignal,
  ): Promise<EnrichmentCandidatesResult> {
    const params = enrichmentSearchParams(query, opts);
    const res = await this.request<EnrichmentCandidatesResult>(
      `/titles/${encodeURIComponent(titleId)}/enrichmentCandidates?${params.toString()}`,
      { signal },
    );
    return {
      candidates: res.candidates ?? [],
      hasMore: res.hasMore ?? false,
      resolvedRef: res.resolvedRef ?? false,
    };
  }

  /** `GET /api/v1/titles/{id}/episodeCandidates?externalId=&season=` (Admin) —
   * list a picked series' episodes so the Admin can choose which one decorates this
   * file. Omit `season` to get the series' season list plus the episodes of the
   * season the file is already filed under (the one they most likely want).
   * Read-only; the pin is written by {@link applyEnrichmentOverride}. */
  async listEpisodeCandidates(
    titleId: string,
    externalId: string,
    season?: number,
    signal?: AbortSignal,
  ): Promise<EpisodeCandidatesResult> {
    const params = new URLSearchParams({ externalId });
    if (season !== undefined) params.set("season", String(season));
    const res = await this.request<EpisodeCandidatesResult>(
      `/titles/${encodeURIComponent(titleId)}/episodeCandidates?${params.toString()}`,
      { signal },
    );
    return { seasons: res.seasons, season: res.season, episodes: res.episodes ?? [] };
  }

  /** `GET /api/v1/shows/{id}/matcher[?group=N]` (Admin) — one Show's whole working
   * set for the file matcher (ADR-0044): every File under it and every Slot, so an
   * Admin can lay one against the other.
   *
   * `group` names the ONE group whose provider records are fetched; omit it for
   * the cheap first load. The LOCAL half — every File, every decision, every group
   * with its counts — is complete in EVERY response, so the screen renders before
   * any provider call returns, and renders at all when none can.
   *
   * A provider that cannot answer is a STATE, not an error: the response is still
   * 200 with bare numbered Slots and a `slotsUnavailable` reason. */
  async getShowMatcher(
    showId: string,
    group?: number,
    signal?: AbortSignal,
  ): Promise<MatcherDocument> {
    const params = new URLSearchParams();
    if (group !== undefined) params.set("group", String(group));
    const query = params.toString();
    const res = await this.request<MatcherDocumentRaw>(
      `/shows/${encodeURIComponent(showId)}/matcher${query ? `?${query}` : ""}`,
      { signal },
    );
    return normalizeMatcher(res);
  }

  /** `PUT /api/v1/shows/{id}/matcher` (Admin) — commit a rearrangement.
   *
   * The body is the WHOLE arrangement, not a delta: a File absent from `files`
   * carries no decision at all, which is the meaningful third answer ("follow the
   * filename"). Storage is sparse (ADR-0027's precedent), so taking a File off its
   * Slot can only be said by sending it `unassigned`, and taking a correction BACK
   * can only be said by omitting it.
   *
   * Answers with the RE-READ document plus `applied`, so the screen never has to
   * guess what the server made of its payload. `409 SCAN_RUNNING` (nothing was
   * written — retry), `409 SLOT_COLLISION` (details name the Slot and every path)
   * and `422 OUTSIDE_SHOW` all surface as typed ApiErrors. */
  async applyShowMatcher(
    showId: string,
    input: MatcherApplyInput,
    signal?: AbortSignal,
  ): Promise<MatcherDocument> {
    const res = await this.request<MatcherDocumentRaw>(
      `/shows/${encodeURIComponent(showId)}/matcher`,
      { method: "PUT", body: input, signal },
    );
    return normalizeMatcher(res);
  }

  /** `GET /api/v1/shows/{id}/seriesSeasons?externalId=[&group=N]` (Admin) — another
   * series' groups, and one group's Slots on request, so a group can be filled from
   * a foreign record (the Batman → New Batman Adventures case). The Slot's POSITION
   * stays local; only its RECORD changes. `503 SEARCH_UNAVAILABLE` when the provider
   * cannot list — unlike the matcher, this route has nothing else to return. */
  async listSeriesSlots(
    showId: string,
    externalId: string,
    group?: number,
    signal?: AbortSignal,
  ): Promise<SeriesSlots> {
    const params = new URLSearchParams({ externalId });
    if (group !== undefined) params.set("group", String(group));
    const res = await this.request<SeriesSlotsRaw>(
      `/shows/${encodeURIComponent(showId)}/seriesSeasons?${params.toString()}`,
      { signal },
    );
    return normalizeSeriesSlots(res);
  }

  /** `GET /api/v1/titles/{id}/webReferences` — where a person can read about this
   * Title elsewhere, from the Web reference provider plugins. Any User (Members
   * included). An empty list is the normal "nothing to link to". */
  async getWebReferences(titleId: string, signal?: AbortSignal): Promise<WebReference[]> {
    const res = await this.request<{ references?: WebReference[] }>(
      `/titles/${encodeURIComponent(titleId)}/webReferences`,
      { signal },
    );
    return res.references ?? [];
  }

  /** `POST /api/v1/titles/{id}/subtitles/search` — "search online" for a subtitle
   * in a language the Title lacks (ADR-0021). Available to any User (Members
   * included). Returns the provider candidates (empty when the provider is
   * disabled/offline — a normal, non-error outcome). */
  async searchSubtitles(
    titleId: string,
    language: string,
    signal?: AbortSignal,
  ): Promise<SubtitleCandidate[]> {
    const res = await this.request<{ candidates: SubtitleCandidate[] }>(
      `/titles/${encodeURIComponent(titleId)}/subtitles/search`,
      { method: "POST", body: { language }, signal },
    );
    return res.candidates ?? [];
  }

  /** `POST /api/v1/titles/{id}/subtitles/fetch` — download + persist a chosen
   * candidate as a fetched track (ADR-0021). The candidate is echoed verbatim from
   * searchSubtitles. Returns the new track as a decision-style SubtitleTrack (with
   * its .vtt url for a text track) so the caller can add it to the captions menu and
   * enable it immediately. */
  async fetchSubtitle(
    titleId: string,
    language: string,
    candidate: SubtitleCandidate,
    signal?: AbortSignal,
  ): Promise<SubtitleTrack> {
    const res = await this.request<{ subtitle: SubtitleTrack }>(
      `/titles/${encodeURIComponent(titleId)}/subtitles/fetch`,
      { method: "POST", body: { language, candidate }, signal },
    );
    return res.subtitle;
  }

  /** `PUT /api/v1/titles/{id}/enrichmentOverride` (Admin) — apply a picked
   * candidate as a durable Enrichment override on this leaf and re-enrich just it
   * (Edit-item "Fix info", ADR-0019). The server pins the authoritative externalId
   * (mapping it to the right id column for the Title's kind) and refreshes the
   * unlocked fields/artwork from that record; identity_key and watch state are
   * NEVER touched, Locked fields are honored. Returns the updated Title detail. */
  async applyEnrichmentOverride(
    titleId: string,
    externalId: string,
    /** The picked candidate's `source` — the namespace `externalId` belongs to
     * (ADR-0060 decision 5). Required. */
    source: string,
    signal?: AbortSignal,
    /** Pin WHICH provider episode decorates this file, for the lookup only. Pass
     * both when the Admin picked a specific episode after picking the series;
     * identity, the file's place in the library, and watch state are untouched. */
    episode?: { season: number; episode: number },
  ): Promise<TitleDetail> {
    const body = {
      externalId,
      source,
      ...(episode ? { season: episode.season, episode: episode.episode } : {}),
    };
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/enrichmentOverride`,
      { method: "PUT", body, signal },
    );
    return normalizeTitleDetail(res);
  }

  /** `GET /api/v1/{shows|artists|albums}/{id}/enrichmentCandidates?q=…` (Admin) —
   * search the authoritative provider for the records that could decorate a browse
   * PARENT (Show → TMDB tv, Artist/Album → MusicBrainz), so the Admin can Fix-info
   * it (item-editing/02, ADR-0019). An album candidate carries its tracklist. Same
   * SEARCH_UNAVAILABLE semantics as the leaf search. `entityType` is the URL
   * segment ("shows" | "artists" | "albums"). */
  async searchEntityEnrichmentCandidates(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    query: string,
    opts: EnrichmentSearchOptions = {},
    signal?: AbortSignal,
  ): Promise<EnrichmentCandidatesResult> {
    const params = enrichmentSearchParams(query, opts);
    const res = await this.request<EnrichmentCandidatesResult>(
      `/${entityType}/${encodeURIComponent(entityId)}/enrichmentCandidates?${params.toString()}`,
      { signal },
    );
    return {
      candidates: res.candidates ?? [],
      hasMore: res.hasMore ?? false,
      resolvedRef: res.resolvedRef ?? false,
    };
  }

  /** `GET /api/v1/albums/{id}/editions` (Admin) — the editions of an Album's matched
   * release-group, so an Admin can choose the exact one their files are WITHOUT
   * leaving Obelo (ADR-0052). Reads only: choosing one is
   * `applyEntityEnrichmentOverride("albums", id, releaseGroupId, source, true, releaseId)`,
   * the album's existing apply carrying the edition — there is no second apply path.
   *
   * An album with no matched release-group answers an empty list rather than an
   * error, and a provider that cannot list answers 503 SEARCH_UNAVAILABLE, which the
   * picker degrades to the paste-a-URL escape hatch on. */
  async listAlbumEditions(albumId: string, signal?: AbortSignal): Promise<AlbumEditions> {
    const res = await this.request<AlbumEditions>(
      `/albums/${encodeURIComponent(albumId)}/editions`,
      { signal },
    );
    return {
      ...res,
      localTrackCount: res.localTrackCount ?? 0,
      editions: res.editions ?? [],
    };
  }

  /** `PUT /api/v1/{shows|artists|albums}/{id}/enrichmentOverride` (Admin) — apply a
   * picked candidate as a durable Enrichment override on a browse PARENT and
   * re-enrich just it (item-editing/02, ADR-0019). Identity/watch state untouched;
   * Locked fields honored. Returns the updated parent enrichment detail.
   *
   * `releaseId` pins WHICH EDITION of an Album decorates its tracks (ADR-0052) —
   * pass the previewed candidate's `releaseId` straight through. Omitting it CLEARS
   * any edition the album had, which is what a picked search candidate and a pasted
   * `/release-group/` URL both mean: the Admin named a less specific thing. */
  async applyEntityEnrichmentOverride(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    externalId: string,
    /** The picked candidate's `source` — the namespace `externalId` belongs to
     * (ADR-0060 decision 5). Required. */
    source: string,
    cascade = false,
    releaseId?: string,
    signal?: AbortSignal,
  ): Promise<EntityEnrichmentDetail> {
    return this.request<EntityEnrichmentDetail>(
      `/${entityType}/${encodeURIComponent(entityId)}/enrichmentOverride`,
      {
        method: "PUT",
        body: { externalId, source, cascade, releaseId: releaseId ?? "" },
        signal,
      },
    );
  }

  /** `PUT /api/v1/titles/{id}/identityCorrection` (Admin) — the "Wrong item"
   * DESTRUCTIVE correction (item-editing/04, ADR-0019/0014): the file is genuinely a
   * different work. The server writes a folder-keyed Match override (re-keying
   * identity so it survives a rescan), RESETS this Title's watch state, CLEARS its
   * Locked fields, and re-enriches to the picked record. Movie only — an Episode /
   * Track is rejected (WRONG_KIND). Returns the updated (re-identified) Title detail. */
  async applyTitleIdentityCorrection(
    titleId: string,
    candidate: { externalId: string; title?: string; year?: number },
    signal?: AbortSignal,
  ): Promise<TitleDetail> {
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/identityCorrection`,
      { method: "PUT", body: candidate, signal },
    );
    return normalizeTitleDetail(res);
  }

  /** `PUT /api/v1/shows/{id}/identityCorrection` (Admin) — the Show "Wrong item"
   * correction (item-editing/04): re-key the Show, reset every Episode's watch
   * state, clear the Show's Locked fields, and re-enrich to the picked record.
   * Returns the updated parent enrichment detail. */
  async applyShowIdentityCorrection(
    showId: string,
    candidate: { externalId: string; title?: string; year?: number; cascade?: boolean },
    signal?: AbortSignal,
  ): Promise<EntityEnrichmentDetail> {
    return this.request<EntityEnrichmentDetail>(
      `/shows/${encodeURIComponent(showId)}/identityCorrection`,
      { method: "PUT", body: candidate, signal },
    );
  }

  // --- Edit-item "Fix label": image picker + parent hand-edit (item-editing/03)

  /** `GET /api/v1/titles/{id}/artworkCandidates?role=…` (Admin) — list the provider
   * images offered for a leaf Title's role (poster/background), so the Admin can
   * pick a specific one (Fix label, ADR-0019). Same SEARCH_UNAVAILABLE semantics as
   * the record search. */
  async searchTitleArtworkCandidates(
    titleId: string,
    role: string,
    signal?: AbortSignal,
  ): Promise<ArtworkCandidate[]> {
    const params = new URLSearchParams({ role });
    const res = await this.request<ArtworkCandidatesResult>(
      `/titles/${encodeURIComponent(titleId)}/artworkCandidates?${params.toString()}`,
      { signal },
    );
    return res.candidates ?? [];
  }

  /** `PUT /api/v1/titles/{id}/artwork` `{ role, url, typed? }` (Admin) — apply a
   * picked provider image to a leaf Title's role and Lock the role (Fix label). Local
   * artwork still wins. Pass `typed` true ONLY for a URL the Admin typed by hand: the
   * server then fetches it even on the local network; absent, the URL is guarded.
   * Returns the updated Title detail. */
  async pickTitleArtwork(
    titleId: string,
    role: string,
    url: string,
    signal?: AbortSignal,
    typed?: boolean,
  ): Promise<TitleDetail> {
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/artwork`,
      { method: "PUT", body: typed ? { role, url, typed: true } : { role, url }, signal },
    );
    return normalizeTitleDetail(res);
  }

  /** `POST /api/v1/titles/{id}/artworkUpload?role=…` (Admin, multipart) — upload
   * your own image for a leaf Title's role; uploading IS selecting: the bytes fill
   * the role and Lock it, and an Uploaded image outranks Local + Fetched at serve
   * time (ADR-0026). Server-validated JPEG/PNG/WebP ≤ 16 MiB. Returns the updated
   * Title detail (its poster/background URL version changes so the `<img>` reloads). */
  async uploadTitleArtwork(
    titleId: string,
    role: string,
    file: File | Blob,
    signal?: AbortSignal,
  ): Promise<TitleDetail> {
    const form = new FormData();
    form.append("image", file);
    const params = new URLSearchParams({ role });
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/artworkUpload?${params.toString()}`,
      { method: "POST", body: form, signal },
    );
    return normalizeTitleDetail(res);
  }

  /** `PUT /api/v1/{shows|artists|albums}/{id}/metadata` (Admin) — hand-edit a browse
   * parent's descriptive fields; each present field is written AND Locked (a rename
   * via `title` never touches identity/watch state, ADR-0002). Returns the updated
   * parent enrichment detail. */
  editEntityMetadata(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    edit: EntityMetadataEditInput,
    signal?: AbortSignal,
  ): Promise<EntityEnrichmentDetail> {
    return this.request<EntityEnrichmentDetail>(
      `/${entityType}/${encodeURIComponent(entityId)}/metadata`,
      { method: "PUT", body: edit, signal },
    );
  }

  /** `DELETE /api/v1/{shows|artists|albums}/{id}/metadata/locks/{field}` (Admin) —
   * release a browse parent's Locked field back to auto. Returns the updated parent
   * detail. */
  releaseEntityLock(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    field: string,
    signal?: AbortSignal,
  ): Promise<EntityEnrichmentDetail> {
    return this.request<EntityEnrichmentDetail>(
      `/${entityType}/${encodeURIComponent(entityId)}/metadata/locks/${encodeURIComponent(field)}`,
      { method: "DELETE", signal },
    );
  }

  /** `GET /api/v1/{shows|artists|albums}/{id}/artworkCandidates?role=…` (Admin) —
   * list the provider images offered for a browse parent's role (Fix label). */
  async searchEntityArtworkCandidates(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    role: string,
    signal?: AbortSignal,
  ): Promise<ArtworkCandidate[]> {
    const params = new URLSearchParams({ role });
    const res = await this.request<ArtworkCandidatesResult>(
      `/${entityType}/${encodeURIComponent(entityId)}/artworkCandidates?${params.toString()}`,
      { signal },
    );
    return res.candidates ?? [];
  }

  /** `PUT /api/v1/{shows|artists|albums}/{id}/artwork` `{ role, url, typed? }`
   * (Admin) — apply a picked provider image to a browse parent's role and Lock the
   * role. Local artwork still wins. `typed` is as for pickTitleArtwork. Returns the
   * updated parent detail. */
  pickEntityArtwork(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    role: string,
    url: string,
    signal?: AbortSignal,
    typed?: boolean,
  ): Promise<EntityEnrichmentDetail> {
    return this.request<EntityEnrichmentDetail>(
      `/${entityType}/${encodeURIComponent(entityId)}/artwork`,
      { method: "PUT", body: typed ? { role, url, typed: true } : { role, url }, signal },
    );
  }

  /** `POST /api/v1/{shows|artists|albums}/{id}/artworkUpload?role=…` (Admin,
   * multipart) — upload your own image for a browse parent's role; uploading IS
   * selecting (sets + Locks the role) and an Uploaded image outranks Local +
   * Fetched (ADR-0026). Returns the updated parent detail. */
  uploadEntityArtwork(
    entityType: "shows" | "artists" | "albums",
    entityId: string,
    role: string,
    file: File | Blob,
    signal?: AbortSignal,
  ): Promise<EntityEnrichmentDetail> {
    const form = new FormData();
    form.append("image", file);
    const params = new URLSearchParams({ role });
    return this.request<EntityEnrichmentDetail>(
      `/${entityType}/${encodeURIComponent(entityId)}/artworkUpload?${params.toString()}`,
      { method: "POST", body: form, signal },
    );
  }

  /** `GET /api/v1/devices` (authenticated) — the signed-in User's registered
   * Devices (name / platform / last-seen). Returns the unwrapped array; the
   * Device shape's timestamps stay as RFC3339 strings (formatted at render). */
  async listDevices(signal?: AbortSignal): Promise<Device[]> {
    const res = await this.request<DevicesResponse>("/devices", { signal });
    return res?.devices ?? [];
  }

  /** `DELETE /api/v1/devices/{id}` (self or Admin) — revoke a Device, which
   * invalidates its token immediately (a subsequent call with it is rejected).
   * 204 No Content on success; a missing Device is 404. */
  deleteDevice(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/devices/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `POST /api/v1/auth/device/preview` (authenticated) — name the Device behind
   * `userCode` (declared name and platform only) WITHOUT approving it, so the
   * confirm screen can show what is about to be signed in. Same 404
   * INVALID_USER_CODE / 429 TOO_MANY_ATTEMPTS discipline as approve. */
  previewDeviceCode(
    userCode: string,
    signal?: AbortSignal,
  ): Promise<DeviceApprovalResponse> {
    return this.request<DeviceApprovalResponse>("/auth/device/preview", {
      method: "POST",
      body: { userCode },
      signal,
    });
  }

  /** `POST /api/v1/auth/device/approve` (authenticated) — authorize a TV that is
   * showing `userCode`, signing it into the calling User's account (ADR-0036).
   * Returns the Device it just authorized, so the screen can name it.
   *
   * This browser is the *approving* side of the grant, never the polling side:
   * the other two endpoints (`/auth/device/code`, `/auth/device/token`) belong to
   * the device being signed in and have no caller here.
   *
   * A code that is unknown, expired, or already used is a single 404
   * INVALID_USER_CODE — deliberately indistinguishable. Too many wrong codes is
   * 429 TOO_MANY_ATTEMPTS. */
  approveDeviceCode(
    userCode: string,
    signal?: AbortSignal,
  ): Promise<DeviceApprovalResponse> {
    return this.request<DeviceApprovalResponse>("/auth/device/approve", {
      method: "POST",
      body: { userCode },
      signal,
    });
  }

  // --- Admin: users (access-control-admin-ui issue 01) -------------------

  /** `GET /api/v1/users` (Admin) — every User on the server (`{ id, username,
   * role }` each, plus a `lastSeenAt` when they have a Device). Returns the
   * unwrapped array. Admin scope: a Member gets a 403 the UI surfaces as a
   * readable error (the tab is also role-gated).
   *
   * `lastSeenAt` is the newest last-seen across the User's Devices, absent when
   * they have none — which is what tells a `remote` User that has redeemed its
   * Invite from one that never has (ADR-0055 §4). */
  async listUsers(signal?: AbortSignal): Promise<AdminUser[]> {
    const res = await this.request<UsersResponse>("/users", { signal });
    return res?.users ?? [];
  }

  /** `POST /api/v1/users` (Admin) — create a User. `role` defaults to "member"
   * server-side when omitted. A blank username/password is a 400 `BAD_REQUEST`;
   * a duplicate username is a 409 `USERNAME_TAKEN` — neither is swallowed, so the
   * create form branches on `code === "USERNAME_TAKEN"` for a readable inline
   * error (exactly as createLibrary lets FOLDER_OVERLAP through). Returns the
   * created User. */
  createUser(input: CreateUserInput, signal?: AbortSignal): Promise<User> {
    return this.request<User>("/users", {
      method: "POST",
      body: input,
      signal,
    });
  }

  /** `GET /api/v1/users/{id}` (Admin) — one User's full detail, carrying BOTH
   * access dimensions: the granted `libraryIds` (issue 02) and the `ratingCeiling`
   * (issue 03). Read to show a Member's current grants (and, later, their cap).
   * Normalized so a missing/`null` `libraryIds`/`ratingCeiling` becomes `[]`/`""`.
   * An unknown id is 404 (surfaced as a readable ApiError). */
  async getUser(id: string, signal?: AbortSignal): Promise<UserDetail> {
    const res = await this.request<UserDetailRaw>(
      `/users/${encodeURIComponent(id)}`,
      { signal },
    );
    return normalizeUserDetail(res);
  }

  /** `PUT /api/v1/users/{id}/libraryAccess` (Admin) — REPLACE a Member's whole
   * Library grant set with `libraryIds` (the full desired set, not a delta). An
   * empty array clears every grant (the Member sees no catalog). 204 No Content on
   * success. The refusals are NOT swallowed, so the row branches on them for a
   * readable inline message: 422 `ADMIN_GRANT` (the target is an Admin — implicitly
   * all-access, so grants are meaningless) and 422 `UNKNOWN_LIBRARY` (an id doesn't
   * exist); an unknown user is 404. */
  setLibraryAccess(
    id: string,
    libraryIds: string[],
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/users/${encodeURIComponent(id)}/libraryAccess`,
      { method: "PUT", body: { libraryIds }, signal },
    );
  }

  /** `DELETE /api/v1/users/{id}` (Admin) — remove a User (and their access,
   * Devices, and watch history). 204 No Content on success; deleting the final
   * Admin is a 409 `LAST_ADMIN` (left to surface as a readable ApiError so the
   * row's delete control shows it and the User stays); an unknown id is 404. */
  deleteUser(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/users/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `PUT /api/v1/users/{id}/onlineSourceAccess` (Admin) — REPLACE a Member's whole
   * Online source grant set with `sourceIds` (the full desired set, not a delta).
   * 204 No Content on success. Refused with 422: `RATING_CEILING_SET` (the User
   * holds a Rating ceiling), `ADMIN_GRANT`, `REMOTE_GRANT`, `UNKNOWN_SOURCE`; an
   * unknown user is 404. */
  setOnlineSourceAccess(
    id: string,
    sourceIds: string[],
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/users/${encodeURIComponent(id)}/onlineSourceAccess`,
      { method: "PUT", body: { sourceIds }, signal },
    );
  }

  /** `PUT /api/v1/users/{id}/ratingCeiling` (Admin) — set or clear a Member's
   * Rating ceiling (access-control-admin-ui issue 03). A maturity-rung label
   * (e.g. "PG-13") caps the Member at or below it (across both movie and TV
   * ratings, by the server's shared rank); `null` clears the cap (uncapped). 204
   * No Content on success (200 when setting it removed the Member's Online source
   * grants, which the dialog has already named before the save). The refusals are NOT swallowed, so the row branches on
   * them for a readable inline message: 422 `ADMIN_CEILING` (the target is an
   * Admin — implicitly all-access, so a cap is meaningless) and 422
   * `UNKNOWN_RATING` (the label isn't a known rung); an unknown user is 404. */
  setRatingCeiling(
    id: string,
    rating: string | null,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/users/${encodeURIComponent(id)}/ratingCeiling`,
      { method: "PUT", body: { rating }, signal },
    );
  }

  /** `PUT /api/v1/users/{id}/playbackCeiling` (Admin) — set a non-Admin User's
   * Playback ceiling (ADR-0054 §2): how their sessions may play, never what they
   * may see. The body is the WHOLE ceiling, not a patch — a dimension sent as ""
   * or 0 is cleared to "no limit" — so the caller always sends the ceiling it
   * means and a repeat send is idempotent. 204 No Content on success. The refusals
   * are NOT swallowed, so the dialog surfaces them: 422 `ADMIN_CEILING` (an Admin
   * is uncapped by definition), 422 `UNKNOWN_RESOLUTION` (a rung that is not
   * settable), 400 (a negative bitrate/stream count); an unknown user is 404. */
  setPlaybackCeiling(
    id: string,
    ceiling: PlaybackCeilingInput,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(
      `/users/${encodeURIComponent(id)}/playbackCeiling`,
      { method: "PUT", body: ceiling, signal },
    );
  }

  /** `POST /api/v1/users/{id}/invite` (Admin) — mint the one-time invite that
   * links another household's Server to this `remote` User (ADR-0055 §1–§2).
   * `origins` are the addresses the Admin typed, tried in the order given by the
   * Server that redeems; each must be a bare absolute http(s) origin with no path.
   *
   * 201 with the whole `obelo-link:` string, whose code is single-use and lapses
   * in 24 hours. MINTING AGAIN INVALIDATES THE PREVIOUS INVITE — that is how a
   * mis-sent or lapsed one is taken back, and why the caller must treat the
   * returned string as the only live one. The refusals are NOT swallowed: 422
   * `NOT_REMOTE_USER` (the target is not a linked Server — no other role has any
   * use for an invite) and 422 `INVALID_ORIGIN` (an origin is not a bare absolute
   * http(s) address, or none was given); an unknown user is 404. */
  createLinkInvite(
    id: string,
    origins: string[],
    signal?: AbortSignal,
  ): Promise<LinkInvite> {
    return this.request<LinkInvite>(
      `/users/${encodeURIComponent(id)}/invite`,
      { method: "POST", body: { origins }, signal },
    );
  }

  /** `PUT /api/v1/users/{id}/password` (Admin) — set a new password for ANY User
   * (account recovery without deleting it; not access-restricted, so it applies
   * to an Admin too). 204 No Content on success; an unknown id is 404. */
  setPassword(
    id: string,
    password: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.request<void>(`/users/${encodeURIComponent(id)}/password`, {
      method: "PUT",
      body: { password },
      signal,
    });
  }

  // --- Admin: metadata-provider settings (metadata-providers 02) ---------
  //
  // The Admin-scope Enrichment-provider surface (server-enforced; the UI gate on
  // isAdmin is convenience). Secrets are NEVER returned — a provider reports only
  // `hasKey`. A save takes effect at runtime with no restart (the server rebuilds
  // + hot-swaps the active provider). The validation refusals are NOT swallowed,
  // so the screen branches on the readable ApiError code: 422 PROVIDER_KEY_REQUIRED
  // / PROVIDER_INVALID_BASE_URL / PROVIDER_INVALID_LANGUAGE / PROVIDER_UNKNOWN.

  /** `GET /api/v1/settings/metadata-providers` (Admin) — the provider registry
   * joined with current settings: per provider `{ enabled, hasKey, baseURL, … }`
   * (never the key), the global `metadataLanguage`, and the derived per-kind
   * enablement summary. A Member gets a 403. */
  getMetadataProviders(signal?: AbortSignal): Promise<MetadataProvidersView> {
    return this.request<MetadataProvidersView>("/settings/metadata-providers", {
      signal,
    });
  }

  /** `GET /api/v1/transcoding` (Admin) — the read-only transcode-observability
   * snapshot (ADR-0029): the resolved backend (with its degraded story), and — in
   * later slices — live transcode load and best-effort GPU telemetry. The
   * Transcoding tab polls this while mounted. A Member gets a 403. */
  getTranscoding(signal?: AbortSignal): Promise<TranscodingSnapshot> {
    return this.request<TranscodingSnapshot>("/transcoding", { signal });
  }

  /** `PUT /api/v1/settings/metadata-providers` (Admin) — a PARTIAL update. Per
   * provider `apiKey` omitted = unchanged, "" = clear, non-empty = set;
   * `enabled`/`baseURL` follow the same omit=unchanged rule. On success the server
   * persists, rebuilds + hot-swaps the running provider, and returns the same
   * masked view GET returns. */
  updateMetadataProviders(
    input: UpdateMetadataProvidersInput,
    signal?: AbortSignal,
  ): Promise<MetadataProvidersView> {
    return this.request<MetadataProvidersView>("/settings/metadata-providers", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  /** `POST /api/v1/settings/metadata-providers/{slug}/test` (Admin) — a
   * best-effort connectivity/credential probe for one provider using the supplied
   * (edited-but-unsaved) credentials or, when omitted, what is on file. This is
   * the one endpoint that makes a real outbound call, and only on explicit Admin
   * action. Returns `{ ok, detail }` (never throws for a failed probe). */
  testMetadataProvider(
    slug: string,
    creds: { apiKey?: string; baseURL?: string; imageBaseURL?: string } = {},
    signal?: AbortSignal,
  ): Promise<TestProviderResult> {
    return this.request<TestProviderResult>(
      `/settings/metadata-providers/${encodeURIComponent(slug)}/test`,
      { method: "POST", body: creds, signal },
    );
  }

  // --- Admin: per-Library Enrichment policy (ADR-0027) -------------------

  /** `GET /api/v1/libraries/{id}/enrichment-policy` (Admin) — the Library's sparse
   * Enrichment-policy overrides plus the derived effective/inherited enablement.
   * `enrichEnabled` null = inherit (tracks the global config live). A Member gets a
   * 403; an unknown Library is 404. */
  getEnrichmentPolicy(libraryId: string, signal?: AbortSignal): Promise<EnrichmentPolicy> {
    return this.request<EnrichmentPolicy>(
      `/libraries/${encodeURIComponent(libraryId)}/enrichment-policy`,
      { signal },
    );
  }

  /** `PUT /api/v1/libraries/{id}/enrichment-policy` (Admin) — a PARTIAL update.
   * `enrichEnabled` omitted = unchanged, `null` = clear back to inherit, boolean =
   * a deliberate override. The server persists the change and re-enriches the
   * Library immediately, then returns the fresh view. */
  updateEnrichmentPolicy(
    libraryId: string,
    input: UpdateEnrichmentPolicyInput,
    signal?: AbortSignal,
  ): Promise<EnrichmentPolicy> {
    return this.request<EnrichmentPolicy>(
      `/libraries/${encodeURIComponent(libraryId)}/enrichment-policy`,
      { method: "PUT", body: input, signal },
    );
  }

  // --- Admin: first-run Enrichment consent (ADR-0032) --------------------

  /** `GET /api/v1/settings/enrichment-consent` (Admin) — the first-run consent
   * decision. `state: "unset"` means the operator has not answered yet, so the
   * SPA shows the consent gate and the server makes no outbound enrichment calls. */
  getEnrichmentConsent(signal?: AbortSignal): Promise<EnrichmentConsent> {
    return this.request<EnrichmentConsent>(`/settings/enrichment-consent`, { signal });
  }

  /** `PUT /api/v1/settings/enrichment-consent` (Admin) — record the decision.
   * Granting turns configured providers on; declining/revoking forces them off
   * (the server re-gates the running provider with no restart). Returns the fresh
   * state. */
  setEnrichmentConsent(granted: boolean, signal?: AbortSignal): Promise<EnrichmentConsent> {
    return this.request<EnrichmentConsent>(`/settings/enrichment-consent`, {
      method: "PUT",
      body: { granted },
      signal,
    });
  }

  // --- Admin: subtitle-provider settings (subtitles/05, ADR-0021) --------
  //
  // The exact shape of the metadata-provider surface above: Admin-scope, the key
  // is never returned (only `hasKey`), and a save rebuilds + hot-swaps the running
  // provider with no restart.

  /** `GET /api/v1/settings/subtitle-providers` (Admin) — the subtitle-provider
   * registry joined with current settings plus the `autoFetchLang` knob. A Member
   * gets a 403. */
  getSubtitleProviders(signal?: AbortSignal): Promise<SubtitleProvidersView> {
    return this.request<SubtitleProvidersView>("/settings/subtitle-providers", {
      signal,
    });
  }

  /** `PUT /api/v1/settings/subtitle-providers` (Admin) — a PARTIAL update (apiKey
   * omitted = unchanged, "" = clear, non-empty = set; enabled/baseURL follow the
   * same rule; autoFetchLang "" turns auto-fetch off). Returns the masked view. */
  updateSubtitleProviders(
    input: UpdateSubtitleProvidersInput,
    signal?: AbortSignal,
  ): Promise<SubtitleProvidersView> {
    return this.request<SubtitleProvidersView>("/settings/subtitle-providers", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  /** `POST /api/v1/settings/subtitle-providers/{slug}/test` (Admin) — a
   * best-effort connectivity/credential probe. Returns `{ ok, detail }`. */
  testSubtitleProvider(
    slug: string,
    creds: { apiKey?: string; baseURL?: string; imageBaseURL?: string } = {},
    signal?: AbortSignal,
  ): Promise<TestProviderResult> {
    return this.request<TestProviderResult>(
      `/settings/subtitle-providers/${encodeURIComponent(slug)}/test`,
      { method: "POST", body: creds, signal },
    );
  }

  // --- Admin: Event sink settings (ADR-0057, plugin-system/05) -----------
  //
  // The same shape again, for the Extension point with no external source to
  // probe: Admin-scope, the signing secret is never returned (only `hasSecret`),
  // and a save rebuilds + hot-swaps the live sinks with no restart. There is no
  // /test leaf — a provider probe asks a third party whether a credential works,
  // while a sink's secret is this server's own signing key.

  /** `GET /api/v1/settings/event-sinks` (Admin) — the registered Event sink
   * Plugins joined with current settings, plus the event types this server can
   * derive. A Member gets a 403. */
  getEventSinks(signal?: AbortSignal): Promise<EventSinksView> {
    return this.request<EventSinksView>("/settings/event-sinks", { signal });
  }

  /** `PUT /api/v1/settings/event-sinks` (Admin) — a PARTIAL update (secret
   * omitted = unchanged, "" = clear, non-empty = set; enabled/url follow the same
   * rule; events omitted = unchanged, [] = subscribe to nothing). Returns the
   * masked view. */
  updateEventSinks(
    input: UpdateEventSinksInput,
    signal?: AbortSignal,
  ): Promise<EventSinksView> {
    return this.request<EventSinksView>("/settings/event-sinks", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  // --- Admin: Installed plugins (ADR-0058, plugin-system/10) -------------
  //
  // Getting CODE onto a running server, and nothing else. What a plugin DOES —
  // the URL a sink posts to, the events it hears, the key it signs with — is
  // configured on the screen for its Extension point, through the same endpoint
  // as the Built-in beside it. That sameness is the design, and this client must
  // not grow a second way to do it.
  //
  // Every verb answers with the WHOLE list, so a caller re-renders from one
  // response rather than following each action with a GET.

  /** `GET /api/v1/settings/plugins` (Admin) — what is installed, with the Admin's
   * enable switch, whether this server has stopped calling it, and why. A Member
   * gets a 403. */
  getPlugins(signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>("/settings/plugins", { signal });
  }

  /** `POST /api/v1/settings/plugins` (Admin, multipart) — install from one plugin
   * package: a .zip holding `manifest.json`, the module, and optionally
   * `plugin.sig.json`. It travels as the single part `package`; the server
   * unpacks it in memory and keeps only the three files. Returns the full list.
   *
   * Omitting the signature is not an error and is the usual case: most plugins
   * are unsigned, and whether this server requires one is decided by the
   * publisher keys its Admin pinned, server-side, with a refusal that names the
   * publisher the plugin claimed. */
  installPlugin(pkg: File | Blob, signal?: AbortSignal): Promise<InstallPluginAnswer> {
    const form = new FormData();
    form.append("package", pkg);
    return this.request<InstallPluginAnswer>("/settings/plugins", {
      method: "POST",
      body: form,
      signal,
    });
  }

  /** `POST /api/v1/settings/plugins/from-url` (Admin) — install from the URL of a
   * plugin package (.zip). Fetched under
   * the safe fetcher, and — unlike every other outbound fetch in this server — a
   * URL resolving into this server's own network is refused, because what comes
   * back is executed. Returns the full list. */
  installPluginFromURL(
    input: InstallPluginFromURLInput,
    signal?: AbortSignal,
  ): Promise<InstallPluginAnswer> {
    return this.request<InstallPluginAnswer>("/settings/plugins/from-url", {
      method: "POST",
      body: input,
      signal,
    });
  }

  /** `POST /api/v1/settings/plugins/{id}/enable` (Admin) — the Admin's switch,
   * on. Returns the full list. */
  enablePlugin(id: string, signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.pluginVerb(id, "enable", signal);
  }

  /** `POST /api/v1/settings/plugins/{id}/disable` (Admin) — the Admin's switch,
   * off. The plugin stops being registered at all, so delivery stops immediately;
   * it stays on this screen, named, so it can be switched back on. */
  disablePlugin(id: string, signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.pluginVerb(id, "disable", signal);
  }

  /** `POST /api/v1/settings/plugins/{id}/reenable` (Admin) — forgive a recorded
   * failure: clears the error and reloads the plugin from disk, so a plugin whose
   * manifest or module was fixed gets a genuine second try. It does NOT touch the
   * Admin's enable switch. */
  reenablePlugin(id: string, signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.pluginVerb(id, "reenable", signal);
  }

  /** `POST /api/v1/settings/plugins/{id}/reinstall-shipped` (Admin) — put back a
   * plugin this server SHIPS that the Admin uninstalled (ADR-0059).
   *
   * Uninstalling a bundled plugin records that the Admin declined it, precisely so
   * the next boot does not put it back; this is the only way to clear that mark,
   * which is why it is a verb rather than a note in a changelog. The plugin comes
   * back as `bundled`, so server upgrades keep maintaining it. */
  reinstallShippedPlugin(id: string, signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.pluginVerb(id, "reinstall-shipped", signal);
  }

  /** `DELETE /api/v1/settings/plugins/{id}` (Admin) — unload the module, delete
   * its files and its settings. Artwork and subtitles it produced stay in the
   * ordinary caches: they are the library's now. */
  uninstallPlugin(id: string, signal?: AbortSignal): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>(
      `/settings/plugins/${encodeURIComponent(id)}`,
      { method: "DELETE", signal },
    );
  }

  /** `GET /api/v1/settings/plugins/{id}/uninstall` (Admin) — who uninstalling
   * the plugin would delete. A Sign-in provider's uninstall deletes every User it
   * leaves with no other way to sign in; nothing is changed by asking. */
  getPluginUninstallPreview(id: string, signal?: AbortSignal): Promise<PluginUninstallPreview> {
    return this.request<PluginUninstallPreview>(
      `/settings/plugins/${encodeURIComponent(id)}/uninstall`,
      { signal },
    );
  }

  /** `DELETE /api/v1/settings/plugins/{id}` (Admin) with the ids of the Users the
   * preview listed. A 409 `UNINSTALL_NOT_CONFIRMED` means the list changed and
   * nothing was done; its details carry the list as it is now. */
  uninstallSignInProvider(
    id: string,
    deleteUsers: string[],
    signal?: AbortSignal,
  ): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>(
      `/settings/plugins/${encodeURIComponent(id)}`,
      { method: "DELETE", body: { deleteUsers }, signal },
    );
  }

  /** `POST /api/v1/settings/plugins/{id}/upgrade` (Admin) — apply the upgrade an
   * upload staged. Only the token travels: what applies is what was staged. A 409
   * `PLUGIN_UPGRADE_*` means it is gone (expired, cancelled) or no longer allowed. */
  confirmPluginUpgrade(
    id: string,
    staged: string,
    signal?: AbortSignal,
  ): Promise<PluginUpgradeAnswer> {
    return this.request<PluginUpgradeAnswer>(
      `/settings/plugins/${encodeURIComponent(id)}/upgrade`,
      { method: "POST", body: { staged }, signal },
    );
  }

  /** `DELETE /api/v1/settings/plugins/{id}/upgrade?staged=` (Admin) — discard a
   * staged upgrade. Returns the full list. */
  cancelPluginUpgrade(
    id: string,
    staged: string,
    signal?: AbortSignal,
  ): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>(
      `/settings/plugins/${encodeURIComponent(id)}/upgrade?staged=${encodeURIComponent(staged)}`,
      { method: "DELETE", signal },
    );
  }

  /** `PUT /api/v1/settings/plugins/{id}/settings` (Admin) — the values of the
   * settings the plugin's OWN manifest declared. Validated server-side against
   * that manifest; a refusal comes back as a 400 whose details carry one message
   * per field. Returns the full list, like every other verb here. */
  savePluginSettings(
    id: string,
    input: PluginSettingsInput,
    signal?: AbortSignal,
  ): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>(
      `/settings/plugins/${encodeURIComponent(id)}/settings`,
      { method: "PUT", body: JSON.stringify(input), signal },
    );
  }

  // --- Admin: the optional catalog and pinned publishers (plugin-system/15) ---
  //
  // Both are OFF by default and both are the operator's own decision: this
  // project runs no catalog and vouches for no publisher (ADR-0001). A server
  // that has used neither browses nothing, verifies nothing, and behaves exactly
  // as it did before these routes existed.
  //
  // There is deliberately NO "install this catalog entry" call. An entry is a
  // package URL, so installing one is installPluginFromURL with that URL —
  // the same endpoint, the same safe-fetch policy, the same refusals. A second
  // path would have been a second place for that policy to be got wrong.

  /** `GET /api/v1/settings/plugins/catalog` (Admin) — the configured index and
   * what it currently offers.
   *
   * IT ANSWERS 200 WHEN THE CATALOG IS BROKEN. An index that is down, moved or
   * malformed comes back as `entries: []` with a sentence in `error`, because the
   * upload and paste-URL paths have nothing to do with the catalog and must not be
   * taken away by somebody else's outage. Render `error` as a note rather than as
   * a failed request, and key the Browse tab off `url` rather than off `entries`. */
  getPluginCatalog(signal?: AbortSignal): Promise<PluginCatalogView> {
    return this.request<PluginCatalogView>("/settings/plugins/catalog", { signal });
  }

  /** `PUT /api/v1/settings/plugins/catalog` (Admin) — point this server at an
   * index, or clear it with `""`. The address is validated but NOT fetched, so
   * saving the address of a catalog that happens to be down is not an error; the
   * response carries a freshly fetched view, note and all. */
  setPluginCatalog(
    input: SetPluginCatalogInput,
    signal?: AbortSignal,
  ): Promise<PluginCatalogView> {
    return this.request<PluginCatalogView>("/settings/plugins/catalog", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  /** `GET /api/v1/settings/plugins/publishers` (Admin) — the pinned publisher
   * keys. An EMPTY list is the default policy (nothing is verified), not missing
   * data. */
  getPluginPublishers(signal?: AbortSignal): Promise<PluginPublishersView> {
    return this.request<PluginPublishersView>("/settings/plugins/publishers", { signal });
  }

  /** `PUT /api/v1/settings/plugins/publishers` (Admin) — pin a publisher's base64
   * ed25519 public key, replacing whatever that publisher had, which is what a key
   * rotation needs. Pinning the FIRST key makes every later install require a
   * signature. `422 PLUGIN_SIGNATURE` for something that is not an ed25519 key. */
  pinPluginPublisher(
    input: PinPluginPublisherInput,
    signal?: AbortSignal,
  ): Promise<PluginPublishersView> {
    return this.request<PluginPublishersView>("/settings/plugins/publishers", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  /** `DELETE /api/v1/settings/plugins/publishers/{publisher}` (Admin) — unpin a
   * key. Removing the LAST one returns this server to installing unsigned plugins.
   * `404 PLUGIN_UNKNOWN` for a publisher nobody pinned. */
  unpinPluginPublisher(
    publisher: string,
    signal?: AbortSignal,
  ): Promise<PluginPublishersView> {
    return this.request<PluginPublishersView>(
      `/settings/plugins/publishers/${encodeURIComponent(publisher)}`,
      { method: "DELETE", signal },
    );
  }

  private pluginVerb(
    id: string,
    verb: string,
    signal?: AbortSignal,
  ): Promise<InstalledPluginsView> {
    return this.request<InstalledPluginsView>(
      `/settings/plugins/${encodeURIComponent(id)}/${verb}`,
      { method: "POST", signal },
    );
  }

  // --- Admin: Tailnet remote access (ADR-0043, tailscale/01) -------------
  //
  // Admin scope, server-enforced. One response shape for all five routes — the
  // persisted settings joined with the live node status — so a verb's answer
  // already says what happened and no second request is needed. A node that
  // fails to come up is a 200 whose status is `error` with the reason in
  // `lastError`, NOT an HTTP error: an unreachable coordination server is the
  // world being unavailable, not a request that failed. The refusals that ARE
  // errors are the ones the operator can act on — 422 TAILNET_INVALID_HOSTNAME /
  // TAILNET_INVALID_CONTROL_URL, and 503 SERVICE_UNAVAILABLE on a build with no
  // Tailnet support linked in.

  /** `GET /api/v1/settings/tailscale` (Admin) — the Tailnet settings joined with
   * the live node status (state, MagicDNS name, addresses, key expiry, login
   * URL, last error). This is the truth the `tailscaleState` SSE nudge sends the
   * screen back to. A Member gets a 403. */
  getTailnet(signal?: AbortSignal): Promise<TailnetSettingsView> {
    return this.request<TailnetSettingsView>("/settings/tailscale", { signal });
  }

  /** `PUT /api/v1/settings/tailscale` (Admin) — a PARTIAL update (omitted =
   * unchanged). Applied with no restart: a changed hostname re-joins under the
   * new name. Returns the fresh view. */
  updateTailnet(
    input: UpdateTailnetInput,
    signal?: AbortSignal,
  ): Promise<TailnetSettingsView> {
    return this.request<TailnetSettingsView>("/settings/tailscale", {
      method: "PUT",
      body: input,
      signal,
    });
  }

  /** `POST /api/v1/settings/tailscale/connect` (Admin) — bring the node up (and
   * remember that it should be up, so a restart puts it back). The interactive
   * join settles in `needsLogin` with a link seconds later, which arrives over
   * SSE rather than in this response. */
  connectTailnet(signal?: AbortSignal): Promise<TailnetSettingsView> {
    return this.request<TailnetSettingsView>("/settings/tailscale/connect", {
      method: "POST",
      signal,
    });
  }

  /** `POST /api/v1/settings/tailscale/disconnect` (Admin) — stop the node but
   * KEEP its identity, so reconnecting is instant and needs no re-authorization.
   * Reversible, which is why the UI asks for no confirmation. */
  disconnectTailnet(signal?: AbortSignal): Promise<TailnetSettingsView> {
    return this.request<TailnetSettingsView>("/settings/tailscale/disconnect", {
      method: "POST",
      signal,
    });
  }

  /** `POST /api/v1/settings/tailscale/forget` (Admin) — stop the node AND wipe
   * its identity, so the next connect is a fresh join. Not reversible from here,
   * and it cannot finish the job: the now-dead node row stays in the operator's
   * Tailscale console for them to delete. */
  forgetTailnet(signal?: AbortSignal): Promise<TailnetSettingsView> {
    return this.request<TailnetSettingsView>("/settings/tailscale/forget", {
      method: "POST",
      signal,
    });
  }

  // --- Admin: linked servers, the HOME half (ADR-0055/0056, issues 06-10) ---
  //
  // Every route here is Admin scope, server-enforced. A Link is the household's
  // relationship with another household — not a per-User thing — so the page
  // that drives these is a Settings screen, and the Libraries a Link brings are
  // granted to Users afterwards like any other.
  //
  // The refusals are NOT swallowed; they are the whole product here, and
  // `linkErrorMessage` (admin/linkErrors.ts) turns each code into the one
  // sentence that names the operator's next move.

  /** `GET /api/v1/links` (Admin) — every Link this Server holds, each with its
   * state, the origin in use, the last sync and the Libraries it provides. The
   * truth the `linkState` SSE nudge sends the Linked servers page back to. */
  listLinks(signal?: AbortSignal): Promise<Link[]> {
    return this.request<Link[]>("/links", { signal });
  }

  /** `POST /api/v1/links` (Admin) — redeem a pasted `obelo-link:` string. The
   * body is the WHOLE string, one field: not a hostname and a code, which is two
   * fields, two mistakes and no room for a second address.
   *
   * 201 for a new Link and 200 when the invite re-keys one already on file (the
   * same sharer's server id), which this method deliberately does not
   * distinguish — either way the answer is the Link as it now stands. The
   * refusals: 400 `BAD_INVITE`, 410 `INVITE_EXPIRED`, 409 `LINK_PROTOCOL`
   * (`details: { theirs, ours, upgrade }`), 409 `LINK_SERVER_MISMATCH`,
   * 409 `LINK_REVOKED` and 503 `LINK_UNREACHABLE`. */
  createLink(invite: string, signal?: AbortSignal): Promise<Link> {
    return this.request<Link>("/links", {
      method: "POST",
      body: { invite },
      signal,
    });
  }

  /** `POST /api/v1/links/{id}/rekey` (Admin) — replace a Link's dead credential
   * with a fresh invite from the SAME sharer, keeping the Link, its Libraries
   * and this household's watch state. An invite from a different server is
   * refused with 409 `LINK_SERVER_MISMATCH` rather than silently re-pointing. */
  rekeyLink(id: string, invite: string, signal?: AbortSignal): Promise<Link> {
    return this.request<Link>(`/links/${encodeURIComponent(id)}/rekey`, {
      method: "POST",
      body: { invite },
      signal,
    });
  }

  /** `POST /api/v1/links/{id}/sync` (Admin) — one sweep, now, synchronously,
   * answering with the Link as it stands afterwards. It is the "try again" beside
   * an unreachable Link, and the ONE sweep a `revoked` Link gets: the background
   * loop never retries one, but a human asking is not a retry. A failed sweep is
   * reported as the failure it was. */
  syncLink(id: string, signal?: AbortSignal): Promise<Link> {
    return this.request<Link>(`/links/${encodeURIComponent(id)}/sync`, {
      method: "POST",
      signal,
    });
  }

  /** `DELETE /api/v1/links/{id}` (Admin) — unlink. THE ONLY THING THAT DELETES
   * what came over a Link: the mirrored Libraries, their catalog rows and this
   * household's watch state for them. 204 whether or not the sharer could be
   * reached, so a friend's server being off cannot keep this household linked. */
  deleteLink(id: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/links/${encodeURIComponent(id)}`, {
      method: "DELETE",
      signal,
    });
  }

  // --- Playback surface (issue 04) ---------------------------------------

  /** `POST /api/v1/titles/{id}/playback` — negotiate playback. The body carries
   * a capability profile derived from the browser (containers/codecs it can
   * actually play) plus per-request constraints; the server merges them and
   * returns a decision whose `tier` is one of:
   *   - `directPlay` → a same-origin progressive byte-range `streamUrl`;
   *   - `directStream` / `transcode` → a same-origin HLS media-playlist
   *     `streamUrl` the player loads via hls.js (native HLS on Safari).
   * The media cookie authenticates `streamUrl` (and, for HLS, its segments), so
   * it drops straight into the player with no JS header. Errors are surfaced (not
   * swallowed) as a typed ApiError the player branches on:
   *   - 503 `SERVER_BUSY` (`details: { retryable, suggestedMaxBitrate }`) → the
   *     transcode cap is full; the player shows a busy state and retries at the
   *     suggested lower bitrate;
   *   - 501 `TRANSCODE_REQUIRED` → a genuinely unplayable Title (the server can
   *     neither remux nor transcode it). */
  startPlayback(
    titleId: string,
    opts: StartPlaybackOptions,
    signal?: AbortSignal,
  ): Promise<PlaybackDecision> {
    const body: Record<string, unknown> = {
      deviceProfile: opts.deviceProfile,
      constraints: opts.constraints,
    };
    if (opts.startPosition != null) body.startPosition = opts.startPosition;
    if (opts.editionId) body.editionId = opts.editionId;
    if (opts.burnSubtitleId) body.burnSubtitleId = opts.burnSubtitleId;
    if (opts.audioStreamId) body.audioStreamId = opts.audioStreamId;
    if (opts.videoStreamId) body.videoStreamId = opts.videoStreamId;
    // Conditional like the ids above: only ever `true` on the wire, never `false`
    // (the server defaults the absent field to false; send it only when
    // features.remuxSelectedOnly says this server negotiates it).
    if (opts.remuxSelectedOnly) body.remuxSelectedOnly = true;
    return this.request<PlaybackDecision>(
      `/titles/${encodeURIComponent(titleId)}/playback`,
      { method: "POST", body, signal },
    );
  }

  /** Absolute URL for the sessionless direct-file download
   * (`GET /api/v1/files/{id}/download`) behind the "Open in VLC" affordance.
   *
   * It must be ABSOLUTE (scheme + host) and self-authenticating, because the URL
   * is handed to an EXTERNAL player (VLC) that shares neither this page's origin
   * resolution nor its credentials: the bearer token rides as `?token=` (the one
   * endpoint that accepts it) and the host comes from `window.location.origin`
   * (same-origin deployment, ADR-0010). Returns null when there is no token to
   * embed (logged out) — the caller hides the affordance. */
  directFileDownloadUrl(fileId: string): string | null {
    const token = this.tokenStore.get();
    if (!token) return null;
    const origin =
      typeof window !== "undefined" && window.location
        ? window.location.origin
        : "";
    return (
      `${origin}${this.baseUrl}${API_PREFIX}` +
      `/files/${encodeURIComponent(fileId)}/download` +
      `?token=${encodeURIComponent(token)}`
    );
  }

  /** `POST /api/v1/sessions/{id}/progress` — report a raw position + play state.
   * Doubles as the session keepalive. The client reports position only; the
   * SERVER applies the Watched threshold and returns the resolved watch state,
   * so the caller can update its UI without inventing "watched" semantics.
   *
   * `audioStreamId`, when set, records an in-band audio pick as Remembered audio
   * (audio-streams/05, ADR-0023) — an in-band HLS audio switch never re-negotiates,
   * so the player reports it here, on the same watch-state surface as progress. It
   * does not affect the Watched threshold; the server resolves it to the picked
   * Stream's meaning and remembers it for the next play. */
  async reportProgress(
    sessionId: string,
    report: { positionMs: number; state: PlaybackState; audioStreamId?: string },
    signal?: AbortSignal,
    options?: { keepalive?: boolean },
  ): Promise<WatchStateResult> {
    const res = await this.request<WatchStateResult>(
      `/sessions/${encodeURIComponent(sessionId)}/progress`,
      { method: "POST", body: report, signal, keepalive: options?.keepalive },
    );
    return normalizeWatchState(res);
  }

  /** `DELETE /api/v1/sessions/{id}` — the clean stop. Ends the session
   * server-side (frees its slot / stops keepalive). 204 No Content. */
  endSession(sessionId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/sessions/${encodeURIComponent(sessionId)}`, {
      method: "DELETE",
      signal,
    });
  }

  /** `GET /api/v1/sessions/{id}/markers` — the Markers of the File a session is
   * playing (ADR-0065), for the player's Skip button. Owner-only like progress;
   * a File with none answers an empty list. */
  async getSessionMarkers(sessionId: string, signal?: AbortSignal): Promise<Marker[]> {
    const res = await this.request<{ markers?: Marker[] }>(
      `/sessions/${encodeURIComponent(sessionId)}/markers`,
      { signal },
    );
    return res.markers ?? [];
  }

  /** `GET /api/v1/sessions/{id}/startup` — how far a session's transcode/remux is
   * from serving its first segments (ADR-0073), polled by the player until the
   * first frame. A 404 (session gone) is an ApiError; the poller treats any failure
   * as "stop polling", never as a playback error. */
  getStartupStatus(sessionId: string, signal?: AbortSignal): Promise<StartupStatus> {
    return this.request<StartupStatus>(
      `/sessions/${encodeURIComponent(sessionId)}/startup`,
      { signal },
    );
  }

  /** `GET /api/v1/libraries/{id}/marker-detection` (Admin) — whether Marker
   * detection runs after a scan of this TV Library (ADR-0065 §4). 404 for any
   * other Library: it has no toggle at all. */
  getMarkerDetection(libraryId: string, signal?: AbortSignal): Promise<MarkerDetection> {
    return this.request<MarkerDetection>(
      `/libraries/${encodeURIComponent(libraryId)}/marker-detection`,
      { signal },
    );
  }

  /** `PUT /api/v1/libraries/{id}/marker-detection` (Admin) — turn Marker
   * detection on or off for a TV Library; answers the saved state. */
  setMarkerDetection(
    libraryId: string,
    enabled: boolean,
    signal?: AbortSignal,
  ): Promise<MarkerDetection> {
    return this.request<MarkerDetection>(
      `/libraries/${encodeURIComponent(libraryId)}/marker-detection`,
      { method: "PUT", body: { enabled }, signal },
    );
  }

  /** `GET /api/v1/libraries/{id}/seek-previews` (Admin) — the Seek preview
   * toggle and coverage of a Movie or TV Library (ADR-0070). 404 for any other
   * Library: it has no toggle at all. */
  getSeekPreviews(libraryId: string, signal?: AbortSignal): Promise<SeekPreviewStatus> {
    return this.request<SeekPreviewStatus>(
      `/libraries/${encodeURIComponent(libraryId)}/seek-previews`,
      { signal },
    );
  }

  /** `PUT /api/v1/libraries/{id}/seek-previews` (Admin) — turn Seek preview
   * generation on or off; answers the saved status. Off keeps existing sets. */
  setSeekPreviews(
    libraryId: string,
    enabled: boolean,
    signal?: AbortSignal,
  ): Promise<SeekPreviewStatus> {
    return this.request<SeekPreviewStatus>(
      `/libraries/${encodeURIComponent(libraryId)}/seek-previews`,
      { method: "PUT", body: { enabled }, signal },
    );
  }

  /** `DELETE /api/v1/libraries/{id}/seek-previews` (Admin) — delete every Seek
   * preview of the Library AND turn generation off; answers the new status. */
  deleteSeekPreviews(libraryId: string, signal?: AbortSignal): Promise<SeekPreviewStatus> {
    return this.request<SeekPreviewStatus>(
      `/libraries/${encodeURIComponent(libraryId)}/seek-previews`,
      { method: "DELETE", signal },
    );
  }

  /** `POST /api/v1/libraries/{id}/seek-previews/retry` (Admin) — queue one
   * failed File again, or every failed File of the Library when no id is given.
   * 202 as soon as it is queued. */
  retrySeekPreviews(libraryId: string, fileId?: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(
      `/libraries/${encodeURIComponent(libraryId)}/seek-previews/retry`,
      { method: "POST", body: fileId ? { fileId } : {}, signal },
    );
  }

  /** `POST /api/v1/titles/{id}/generate-seek-previews` (Admin) — "generate seek
   * previews now" for a Movie or Episode; 202 as soon as it is queued. */
  generateTitleSeekPreviews(titleId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/titles/${encodeURIComponent(titleId)}/generate-seek-previews`, {
      method: "POST",
      signal,
    });
  }

  /** `POST /api/v1/shows/{id}/generate-seek-previews` (Admin) — the same for
   * every Episode of one Show. */
  generateShowSeekPreviews(showId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/shows/${encodeURIComponent(showId)}/generate-seek-previews`, {
      method: "POST",
      signal,
    });
  }

  /** `GET /api/v1/me/marker-auto-skip` — the caller's own auto-skip setting per
   * Marker kind (ADR-0065 §6). Every kind is off until the User turns it on. */
  getMarkerAutoSkip(signal?: AbortSignal): Promise<MarkerAutoSkip> {
    return this.request<MarkerAutoSkip>("/me/marker-auto-skip", { signal });
  }

  /** `PUT /api/v1/me/marker-auto-skip` — replace the caller's whole auto-skip
   * setting (an omitted kind is off); answers the saved setting. */
  setMarkerAutoSkip(setting: MarkerAutoSkip, signal?: AbortSignal): Promise<MarkerAutoSkip> {
    return this.request<MarkerAutoSkip>("/me/marker-auto-skip", {
      method: "PUT",
      body: setting,
      signal,
    });
  }

  /** `POST /api/v1/shows/{id}/detect-markers` (Admin) — "detect markers now"
   * for one Show (ADR-0065 §4). 202 as soon as it is queued; the listening
   * happens in the background and waits for any transcode to finish. */
  detectShowMarkers(showId: string, signal?: AbortSignal): Promise<void> {
    return this.request<void>(`/shows/${encodeURIComponent(showId)}/detect-markers`, {
      method: "POST",
      signal,
    });
  }

  /** `PUT /api/v1/titles/{id}/watchState` — manually mark watched/unwatched,
   * bypassing the threshold. Returns the resolved watch state for the UI. */
  async setWatchState(
    titleId: string,
    watched: boolean,
    signal?: AbortSignal,
  ): Promise<WatchStateResult> {
    const res = await this.request<WatchStateResult>(
      `/titles/${encodeURIComponent(titleId)}/watchState`,
      { method: "PUT", body: { watched }, signal },
    );
    return normalizeWatchState(res);
  }

  /** `PUT /api/v1/titles/{id}/metadata` — Admin hand-edit: write + Lock each
   * supplied descriptive field (CONTEXT.md "Locked field"), so re-enrichment
   * never overwrites it. Returns the updated, normalized Title detail (now
   * listing the edits in `lockedFields`). Admin-only (403 for a Member). */
  async editMetadata(
    titleId: string,
    edit: MetadataEditInput,
    signal?: AbortSignal,
  ): Promise<TitleDetail> {
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/metadata`,
      { method: "PUT", body: edit, signal },
    );
    return normalizeTitleDetail(res);
  }

  /** `DELETE /api/v1/titles/{id}/metadata/locks/{field}` — release a Locked
   * field back to auto so the next enrich pass refreshes it. Returns the updated
   * Title detail. Admin-only. */
  async releaseLock(
    titleId: string,
    field: string,
    signal?: AbortSignal,
  ): Promise<TitleDetail> {
    const res = await this.request<TitleDetailRaw>(
      `/titles/${encodeURIComponent(titleId)}/metadata/locks/${encodeURIComponent(field)}`,
      { method: "DELETE", signal },
    );
    return normalizeTitleDetail(res);
  }

  // --- Realtime (SSE, ADR-0016) ------------------------------------------

  /** Subscribe to the server→client SSE stream (`GET /api/v1/events`). Returns
   * an unsubscribe fn that closes the connection. The browser EventSource
   * carries the media cookie (set at login) automatically — no Authorization
   * header is possible on an EventSource, which is exactly why the endpoint is
   * cookie-capable. Same-origin only. In a non-browser/test environment without
   * EventSource this is a no-op (returns a no-op unsubscribe), so callers can
   * mount it unconditionally. onEvent receives the event name and parsed data.
   *
   * Every named event type the server publishes (ADR-0016) must be registered
   * here — EventSource only delivers events whose name has a listener — so a new
   * server event type is opt-in on the client by adding it to EVENT_TYPES. */
  subscribeEvents(onEvent: (type: string, data: unknown) => void): () => void {
    if (typeof EventSource === "undefined") return () => {};
    const handle = (type: string) => (ev: MessageEvent) => {
      let data: unknown;
      try {
        data = ev.data ? JSON.parse(ev.data) : undefined;
      } catch {
        data = undefined;
      }
      onEvent(type, data);
    };
    let es: EventSource | null = null;
    let retry: ReturnType<typeof setTimeout> | null = null;
    let failures = 0;
    let stopped = false;
    const open = () => {
      const source = new EventSource(`${this.baseUrl}${API_PREFIX}/events`, {
        withCredentials: true,
      });
      es = source;
      for (const type of EVENT_TYPES) {
        source.addEventListener(type, handle(type));
      }
      source.onopen = () => {
        failures = 0;
      };
      // A browser retries a dropped connection itself, but after an HTTP error
      // response (a proxy 502 during a restart, a 401 once the media cookie
      // lapses) it fails the stream for good (readyState CLOSED, 2). Reopen it
      // here with a capped backoff so live updates resume.
      source.onerror = () => {
        if (stopped || source.readyState !== 2) return;
        source.close();
        const delay = Math.min(EVENTS_RETRY_BASE_MS * 2 ** failures, EVENTS_RETRY_MAX_MS);
        failures++;
        retry = setTimeout(open, delay);
      };
    };
    open();
    return () => {
      stopped = true;
      if (retry) clearTimeout(retry);
      es?.close();
    };
  }

  /** `GET /api/v1/settings/lyric-providers` (Admin) — the Lyric providers in the
   * order the lyrics view asks them. */
  getLyricProviders(signal?: AbortSignal): Promise<LyricProvidersView> {
    return this.request<LyricProvidersView>("/settings/lyric-providers", { signal });
  }

  /** `PUT /api/v1/settings/lyric-providers` (Admin) — save the order, first-asked
   * first. Returns the list in its new order. */
  setLyricProviderOrder(order: string[], signal?: AbortSignal): Promise<LyricProvidersView> {
    return this.request<LyricProvidersView>("/settings/lyric-providers", {
      method: "PUT",
      body: { order },
      signal,
    });
  }

  /** `GET /api/v1/settings/sign-in-providers` (Admin) — the password-flow Sign-in
   * providers in the order the login form asks them after the Local password. */
  getSignInProviders(signal?: AbortSignal): Promise<SignInProvidersView> {
    return this.request<SignInProvidersView>("/settings/sign-in-providers", { signal });
  }

  /** `PUT /api/v1/settings/sign-in-providers` (Admin) — save the order, first-asked
   * first. Returns the list in its new order. */
  setSignInProviderOrder(order: string[], signal?: AbortSignal): Promise<SignInProvidersView> {
    return this.request<SignInProvidersView>("/settings/sign-in-providers", {
      method: "PUT",
      body: { order },
      signal,
    });
  }

  /** `GET /api/v1/settings/sign-in-providers/{id}/group-mapping` (Admin) — the
   * provider's Group mapping and re-check interval. */
  getGroupMapping(id: string, signal?: AbortSignal): Promise<GroupMappingView> {
    return this.request<GroupMappingView>(
      `/settings/sign-in-providers/${encodeURIComponent(id)}/group-mapping`,
      { signal },
    );
  }

  /** `PUT /api/v1/settings/sign-in-providers/{id}/group-mapping` (Admin) — save
   * the whole mapping and the interval in hours (0: the 24-hour default). */
  setGroupMapping(
    id: string,
    rules: GroupMappingRule[],
    intervalHours: number,
    signal?: AbortSignal,
  ): Promise<GroupMappingView> {
    return this.request<GroupMappingView>(
      `/settings/sign-in-providers/${encodeURIComponent(id)}/group-mapping`,
      { method: "PUT", body: { rules, intervalHours }, signal },
    );
  }

  /** `POST /api/v1/settings/sign-in-providers/{id}/resync` (Admin) — re-check
   * every identity the provider vouched for now. */
  resyncSignInProvider(id: string, signal?: AbortSignal): Promise<ResyncResult> {
    return this.request<ResyncResult>(
      `/settings/sign-in-providers/${encodeURIComponent(id)}/resync`,
      { method: "POST", signal },
    );
  }

  /** `GET /api/v1/auth/sign-in-providers` (public) — the redirect-flow Sign-in
   * providers the login screen offers a button for (ADR-0063 decision 2). */
  listRedirectSignInProviders(signal?: AbortSignal): Promise<RedirectSignInProvidersView> {
    return this.request<RedirectSignInProvidersView>("/auth/sign-in-providers", {
      signal,
      skipUnauthorizedHandler: true,
    });
  }

  /** `POST /api/v1/auth/redirect/start` (public) — start a redirect sign-in and
   * answer the provider URL to send the browser to. The server also sets the
   * HttpOnly cookie that binds the callback to this browser. */
  async startRedirectSignIn(provider: string, signal?: AbortSignal): Promise<string> {
    const res = await this.request<{ url: string }>("/auth/redirect/start", {
      method: "POST",
      body: { provider },
      signal,
      skipUnauthorizedHandler: true,
    });
    return res.url;
  }

  /** `POST /api/v1/auth/redirect/callback` (public) — finish a redirect sign-in
   * with what the provider sent the browser back with. Like login, it STORES the
   * token; a 401 is a refused sign-in for the screen, not a session expiry. */
  async completeRedirectSignIn(
    req: RedirectSignInCallbackRequest,
    signal?: AbortSignal,
  ): Promise<LoginResult> {
    const res = await this.request<LoginResult>("/auth/redirect/callback", {
      method: "POST",
      body: req,
      signal,
      skipUnauthorizedHandler: true,
    });
    this.setToken(res.token);
    return res;
  }

  /** `GET /api/v1/auth/external-identities` — the caller's own External
   * identities, and the Sign-in providers they can attach one from. */
  listExternalIdentities(signal?: AbortSignal): Promise<ExternalIdentitiesView> {
    return this.request<ExternalIdentitiesView>("/auth/external-identities", { signal });
  }

  /** `POST /api/v1/auth/external-identities/password` — attach the identity a
   * password-flow provider vouches for to the caller, with `proof` that the
   * caller is the User. A 401 is the provider refusing those credentials, not a
   * session expiry. */
  async attachPasswordIdentity(
    provider: string,
    username: string,
    password: string,
    proof: AttachProof,
    signal?: AbortSignal,
  ): Promise<ExternalIdentity> {
    const res = await this.request<{ identity: ExternalIdentity }>("/auth/external-identities/password", {
      method: "POST",
      body: { provider, username, password, ...proof },
      signal,
      skipUnauthorizedHandler: true,
    });
    return res.identity;
  }

  /** `POST /api/v1/auth/redirect/attach/start` — start a round trip that attaches
   * the identity it comes back with to the caller, with `proof` that the caller
   * is the User; answers the provider URL. */
  async startAttachRedirect(provider: string, proof: AttachProof, signal?: AbortSignal): Promise<string> {
    const res = await this.request<{ url: string }>("/auth/redirect/attach/start", {
      method: "POST",
      body: { provider, ...proof },
      signal,
    });
    return res.url;
  }

  /** `POST /api/v1/auth/redirect/attach/callback` — finish an attach with what
   * the provider sent the browser back with. A 401 is a refused round trip. */
  async completeAttachRedirect(state: string, code: string, signal?: AbortSignal): Promise<ExternalIdentity> {
    const res = await this.request<{ identity: ExternalIdentity }>("/auth/redirect/attach/callback", {
      method: "POST",
      body: { state, code },
      signal,
      skipUnauthorizedHandler: true,
    });
    return res.identity;
  }

  /** `POST /api/v1/auth/reauth/password` — confirm it is the caller through a
   * password-flow sign-in they already hold; answers a re-auth grant. A 401 is
   * the provider refusing those credentials, not a session expiry. */
  reauthPassword(provider: string, username: string, password: string, signal?: AbortSignal): Promise<ReauthGrant> {
    return this.request<ReauthGrant>("/auth/reauth/password", {
      method: "POST",
      body: { provider, username, password },
      signal,
      skipUnauthorizedHandler: true,
    });
  }

  /** `POST /api/v1/me/password` — change the caller's own Local password. The
   * current password is the proof (a wrong one is 403 `REAUTH_REQUIRED`); every
   * other session of the User ends, this one stays. 204 No Content on success. */
  async changeOwnPassword(currentPassword: string, newPassword: string, signal?: AbortSignal): Promise<void> {
    await this.request<void>("/me/password", {
      method: "POST",
      body: { currentPassword, newPassword },
      signal,
    });
  }

  /** `POST /api/v1/auth/redirect/reauth/start` — start a round trip that confirms
   * it is the caller through a redirect sign-in they already hold. */
  async startReauthRedirect(provider: string, signal?: AbortSignal): Promise<string> {
    const res = await this.request<{ url: string }>("/auth/redirect/reauth/start", {
      method: "POST",
      body: { provider },
      signal,
    });
    return res.url;
  }

  /** `POST /api/v1/auth/redirect/reauth/callback` — finish a re-auth with what
   * the provider sent the browser back with; answers a re-auth grant. A 401 is a
   * refused round trip. */
  completeReauthRedirect(state: string, code: string, signal?: AbortSignal): Promise<ReauthGrant> {
    return this.request<ReauthGrant>("/auth/redirect/reauth/callback", {
      method: "POST",
      body: { state, code },
      signal,
      skipUnauthorizedHandler: true,
    });
  }

  // --- Core request --------------------------------------------------------

  private async request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
    const headers = new Headers();
    const token = this.tokenStore.get();
    if (token) {
      headers.set("Authorization", `Bearer ${token}`);
    }

    let body: BodyInit | undefined;
    if (opts.body instanceof FormData) {
      // A multipart upload (artwork upload, ADR-0026): pass the FormData through
      // untouched — the browser sets Content-Type with the multipart boundary, and
      // JSON-stringifying it would corrupt the body.
      body = opts.body;
    } else if (opts.body !== undefined) {
      headers.set("Content-Type", "application/json");
      body = JSON.stringify(opts.body);
    }

    let res: Response;
    try {
      res = await this.fetchImpl(`${this.baseUrl}${API_PREFIX}${path}`, {
        method: opts.method ?? "GET",
        headers,
        body,
        signal: opts.signal,
        keepalive: opts.keepalive,
      });
    } catch (cause) {
      // fetch only rejects on network-level failures (server down, DNS,
      // aborted). HTTP error statuses still resolve and are handled below.
      if (isAbort(cause)) {
        throw cause;
      }
      throw new NetworkError("could not reach the server", { cause });
    }

    if (!res.ok) {
      const err = await parseErrorEnvelope(res);
      // Global 401 path (PRD auth model): any unauthorized response clears the
      // session and routes to login. The login/setup callers opt out so their
      // own error (bad credentials / bad claim token) surfaces on the form.
      // Only while the token that was rejected is still the current one: a late
      // 401 for a token the session has since replaced (a quick user switch, a
      // re-login) must not log the new session out.
      if (err.isUnauthorized && !opts.skipUnauthorizedHandler && this.tokenStore.get() === token) {
        this.onUnauthorized?.();
      }
      throw err;
    }

    // 204 No Content (and other empty bodies) → undefined. Callers expecting a
    // body type for such endpoints simply won't read it.
    if (res.status === 204) {
      return undefined as T;
    }
    try {
      return (await res.json()) as T;
    } catch (cause) {
      // A 2xx whose body is not JSON (a proxy or the SPA fallback answering with
      // index.html) or whose read failed: surface a typed error, not a raw
      // SyntaxError/TypeError that callers branching on ApiError/NetworkError miss.
      if (isAbort(cause)) throw cause;
      if (cause instanceof SyntaxError) {
        throw new ApiError(res.status, "BAD_RESPONSE", "the server sent a response that is not JSON");
      }
      throw new NetworkError("could not read the server's response", { cause });
    }
  }

  /** `GET /api/v1/titles/{id}/lyrics` — the Track's Local lyrics for the lyrics
   * view, Synced or Plain. Any User (Members included). `null` is the normal "no
   * lyrics for this track", never an error. */
  async getLyrics(titleId: string, signal?: AbortSignal): Promise<Lyrics | null> {
    const res = await this.request<{ lyrics?: Lyrics | null }>(
      `/titles/${encodeURIComponent(titleId)}/lyrics`,
      { signal },
    );
    return res.lyrics ?? null;
  }

  /** `POST /api/v1/titles/{id}/lyrics/wrong` — "wrong lyrics": reject the Lyric
   * provider answer named `answerId` (the `id` it was shown with), for every
   * User, and get what the Track shows now (`null` when no other acceptable
   * answer is left). Any person (Members included; not a linked Server). A `409`
   * — the Track shows Local lyrics, none, or another answer than `answerId` —
   * rejected nothing and carries what the Track shows now, which is returned the
   * same way. */
  async markLyricsWrong(titleId: string, answerId: string, signal?: AbortSignal): Promise<Lyrics | null> {
    try {
      const res = await this.request<{ lyrics?: Lyrics | null }>(
        `/titles/${encodeURIComponent(titleId)}/lyrics/wrong`,
        { method: "POST", body: { id: answerId }, signal },
      );
      return res.lyrics ?? null;
    } catch (err) {
      if (err instanceof ApiError && err.status === 409 && err.details && "lyrics" in err.details) {
        return (err.details.lyrics as Lyrics | null) ?? null;
      }
      throw err;
    }
  }
}

export { ApiError, NetworkError };
export type {
  AdminUser,
  Album,
  AlbumTracks,
  ArtistAlbums,
  ArtistsPage,
  ArtistSummary,
  Artwork,
  Collection,
  CollectionDetail,
  CollectionSummary,
  CreateCollectionInput,
  CreateLibraryInput,
  UpdateLibraryInput,
  CreateUserInput,
  UpdateCollectionInput,
  DecisionStream,
  Device,
  DeviceProfile,
  BrowseDirectoriesOptions,
  DirectoryEntry,
  DirectoryListing,
  DirectoryRoot,
  Edition,
  EnrichmentAttentionTitle,
  EpisodeContext,
  EpisodeSummary,
  FixMatchInput,
  HomeRows,
  InstalledPlugin,
  InstalledPluginsView,
  InstallPluginFromURLInput,
  PluginCatalogEntry,
  PluginCatalogView,
  SetPluginCatalogInput,
  PluginPublisher,
  PluginPublishersView,
  PinPluginPublisherInput,
  PluginSettingsField,
  PluginSettingsFieldType,
  PluginSettingsValues,
  PluginSettingsInput,
  Library,
  LibraryRoot,
  Link,
  LinkedLibrary,
  LinkState,
  ListTitlesOptions,
  LoginRequest,
  LoginResult,
  MatchOverride,
  MatcherApplied,
  MatcherApplyFile,
  MatcherApplyInput,
  MatcherDocument,
  MatcherFile,
  MatcherFileState,
  MatcherGroup,
  MatcherPlacement,
  MatcherSlot,
  SeriesSlots,
  SlotCollisionDetails,
  SlotPosition,
  SlotsUnavailableReason,
  MediaFile,
  MetadataProvider,
  MetadataProvidersView,
  ProviderUpdate,
  UpdateMetadataProvidersInput,
  TestProviderResult,
  NeedsReviewItem,
  Playlist,
  PlaylistDetail,
  PlaylistMember,
  PlaylistSummary,
  PlaybackConstraints,
  PlaybackDecision,
  PlaybackState,
  PlaybackTier,
  Role,
  EnrichMode,
  EnrichPassProgress,
  EnrichPassState,
  EnrichPassSummary,
  ScanMode,
  ScanState,
  ScanStatus,
  TailnetSettingsView,
  TailnetState,
  TailnetStatus,
  UpdateTailnetInput,
  TargetedScanEntity,
  Season,
  SeasonEpisodes,
  ServerInfo,
  SetupRequest,
  SetupResult,
  ShowSeasons,
  ShowSummary,
  ShowsPage,
  StartPlaybackOptions,
  Stream,
  TitleDetail,
  TitleSort,
  TitleSummary,
  TitlesPage,
  TrackContext,
  TrackSummary,
  TranscodingSnapshot,
  UnmatchedFile,
  User,
  UserDetail,
  VideoCodecSupport,
  WatchStateResult,
} from "./types";

/** The app-wide singleton. Components import this; tests construct their own
 * ApiClient with a fake fetch/token store. */
export const apiClient = new ApiClient();

import { useCallback, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { apiClient } from "../api/client";
import type { TrackSummary } from "../api/types";
import { useQueue } from "../player/queue/useQueue";
import { albumTrackContext, trackToSummary } from "../player/queue/buildQueue";
import { entriesFromTitles, entryFromTitle } from "../player/queue/model";
import { usePlaybackTransport } from "../player/transport";
import { useAsync } from "../browse/useAsync";
import { useTargetedScan } from "../browse/useTargetedScan";
import EntityScanMenu from "../browse/EntityScanMenu";
import { EditIcon } from "../browse/ActionIcons";
import BackLink from "../browse/BackLink";
import LinkedMark, { linkedRowClass } from "../browse/LinkedMark";
import EntityEnrichmentOverridePicker from "../admin/EntityEnrichmentOverridePicker";
import EntityMetadataEditor, { entityArtworkTabs } from "../admin/EntityMetadataEditor";
import EditItemDialog from "../admin/EditItemDialog";
import { useAuth } from "../auth/session";
import { formatTimecode } from "../time";
import { ReleaseTypeBadge } from "./ReleaseTypeBadge";
import TrackActionsMenu from "./TrackActionsMenu";
import AlbumCover from "./AlbumCover";
import FavoriteHeart from "./FavoriteHeart";
import { useMusicFavoritesVersion } from "./MusicLayoutContext";
import { useTrackPlaylists, type TrackPlaylists } from "./useTrackPlaylists";

// The Album detail screen (tv-music issue 03 / PRD user story 27): GET
// /albums/{id}/tracks rendered as the Album header + its Tracks in disc/track
// order. Each Track row is four columns: a track-number cell that becomes a
// play/pause control (play on hover; pause when THIS track is the now-playing one,
// via the shared playback transport), the title + artist (both links), the track
// length (mm:ss), and a "three dots" actions menu (add to playlist / play next /
// add to queue / edit).
//
// Playing a Track builds the album-from-here Queue (queue/02) — the chosen Track
// and the rest of the Album in disc/track order, sliced from the tracks this screen
// already holds (no second fetch) — and starts the persistent Now Playing bar. Play next / add
// to queue drive the shared Queue directly. Lives in the music module and links
// into /music/...; playback uses the media-agnostic shared player.

// Stable empty list so `play` keeps its identity before the album has loaded.
const NO_TRACKS: TrackSummary[] = [];

const FAVORITE_ERROR = "Couldn’t update favorites. Try again.";

export default function AlbumDetailScreen() {
  const { albumId = "" } = useParams();
  // Keyed on the id so a new album starts from a clean slate (loading state, no
  // carried-over notice or scan message) rather than keeping the old one on screen.
  return <AlbumDetail key={albumId} albumId={albumId} />;
}

function AlbumDetail({ albumId }: { albumId: string }) {
  const queue = useQueue();
  const transport = usePlaybackTransport();
  const { isAdmin } = useAuth();
  // A transient confirmation for the row actions (added to playlist / queue / play
  // next), shown above the list; replaced by the next action.
  const [notice, setNotice] = useState<string | null>(null);
  // Why the last queue add was refused (Online items and Titles never share a Queue).
  const [refusal, setRefusal] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);
  const playlistChoices = useTrackPlaylists();
  // Bumped when a heart is toggled anywhere (e.g. the rail), so ours follow.
  const favoritesVersion = useMusicFavoritesVersion();
  const state = useAsync(
    (signal) => apiClient.getAlbumTracks(albumId, signal),
    [albumId, reloadKey, favoritesVersion],
    // Keep the detail mounted through a post-edit reload so the Fix-info picker's
    // cascade summary survives (item-editing/05).
    // A failed refetch caused only by a favorites bump keeps the page; the initial
    // load and the edit/scan reload (reloadKey) still surface the error.
    {
      keepPreviousData: true,
      keepOnError: (last, next) => last[0] === next[0] && last[1] === next[1],
    },
  );

  // An Album returns to its Artist; until the detail loads, fall back to Home.
  const album = state.status === "ready" ? state.data.album : undefined;
  // Targeted scan of this Album's folder(s) (ADR-0030), Admin-only. On completion
  // it bumps reloadKey → the detail refetches in place with the new Track set.
  const {
    scanning,
    message: scanMessage,
    scan: runScan,
  } = useTargetedScan(() => setReloadKey((k) => k + 1));
  const parent = album
    ? { to: `/music/artists/${album.artistId}`, label: album.artistName || "Artist" }
    : { to: "/", label: "Home" };

  // Build the album-from-here Queue from the tracks already on screen; playback
  // begins in the persistent Now Playing bar (now-playing-bar/01), NO navigation.
  const tracks = state.status === "ready" ? state.data.tracks : NO_TRACKS;
  const play = useCallback(
    (track: TrackSummary) => {
      const i = tracks.findIndex((t) => t.id === track.id);
      const fromHere = i < 0 ? [track] : tracks.slice(i);
      const ctx = album ? albumTrackContext(album) : undefined;
      queue.playNow(entriesFromTitles(fromHere.map((t) => trackToSummary(t, ctx))));
    },
    [tracks, queue, album],
  );

  // The big Play button: start the album from its first track, or toggle the shared
  // element when a track of this album is already the now-playing one.
  const totalMs = tracks.reduce((sum, t) => sum + (t.durationMs > 0 ? t.durationMs : 0), 0);
  const albumCurrent = tracks.some((t) => t.id === queue.current?.title.id);
  const albumPlaying = albumCurrent && transport.playing;
  const playAlbum = () => {
    if (albumCurrent) transport.toggle();
    else if (tracks.length > 0) play(tracks[0]);
  };

  // Insert this Track right after the now-playing entry.
  const playNext = useCallback(
    (track: TrackSummary) => {
      const refused = queue.playNext([entryFromTitle(trackToSummary(track, album && albumTrackContext(album)))]);
      setRefusal(refused);
      setNotice(refused ? null : `“${track.title}” will play next.`);
    },
    [queue, album],
  );

  // Append this Track at the end of the Queue.
  const addToQueue = useCallback(
    (track: TrackSummary) => {
      const refused = queue.enqueue([entryFromTitle(trackToSummary(track, album && albumTrackContext(album)))]);
      setRefusal(refused);
      setNotice(refused ? null : `Added “${track.title}” to the queue.`);
    },
    [queue, album],
  );

  return (
    <div className="album-page" data-testid="album-detail-screen">
      <BackLink to={parent.to} label={parent.label} />

      {state.status === "loading" && (
        <p className="status status-loading" data-testid="album-loading">
          Loading album&hellip;
        </p>
      )}

      {state.status === "error" && (
        <p className="status status-error" data-testid="album-error" role="alert">
          <span className="dot dot-error" aria-hidden="true" />
          {state.message}
        </p>
      )}

      {state.status === "ready" && (
        <article className="detail" data-testid="album-detail">
          <div className="detail-hero">
            <div className="detail-poster">
              <AlbumCover album={state.data.album} lazy={false} />
              {/* Pill on the cover itself, mirroring the Show poster's
                  episode-count badge (top-right, accent). */}
              <ReleaseTypeBadge releaseType={state.data.album.releaseType} />
            </div>
            <div className="detail-info">
              <h1 className="detail-title album-title" data-testid="album-title">
                {state.data.album.title}
              </h1>
              {state.data.album.artistName && (
                <p className="detail-context" data-testid="album-artist">
                  <Link
                    className="nav-link"
                    to={`/music/artists/${encodeURIComponent(state.data.album.artistId)}`}
                  >
                    {state.data.album.artistName}
                  </Link>
                </p>
              )}
              {/* The Album's own row carries the mirror pair (issue 14), so the
                  header reads it directly rather than climbing to the Library. */}
              <LinkedMark entity={state.data.album} testId="album-linked-badge" />
              {(state.data.album.year > 0 || state.data.tracks.length > 0) && (
                <div className="detail-meta album-meta">
                  {state.data.album.year > 0 && (
                    <span data-testid="album-year">{state.data.album.year}</span>
                  )}
                  {state.data.tracks.length > 0 && (
                    <span data-testid="album-track-count">
                      {state.data.tracks.length === 1 ? "1 track" : `${state.data.tracks.length} tracks`}
                    </span>
                  )}
                  {totalMs > 0 && (
                    <span data-testid="album-duration">{formatTimecode(totalMs)}</span>
                  )}
                </div>
              )}
              {(state.data.album.genres ?? []).length > 0 && (
                <div className="detail-genres" data-testid="album-genres">
                  {(state.data.album.genres ?? []).join(" · ")}
                </div>
              )}
            </div>
          </div>

          {/* Action toolbar (ADR-0019), Admin-only — mirrors the Movie/Show hero
              toolbar: the Edit icon opens the "Edit item" dialog and the ⋯ kebab
              holds the Targeted scan. The Album's two correction actions live in
              the dialog, one per tab:
              • "Search" (item-editing/unified-search) — correct WHICH release
                decorates the Album: search or paste a provider URL/id, pick the
                right release, and Update it (an Enrichment override). An Album has
                no per-item identity anchor, so there is no Replace (no onReplace).
              • "Fix label" (item-editing/03) — rename the Album or pick a cover;
                each edit is Locked and NEVER cascades to the tracks. */}
          <div className="album-controls" data-testid="album-controls">
          {state.data.tracks.length > 0 && (
            <button
              type="button"
              className="album-play-button"
              data-testid="album-play"
              aria-label={
                albumPlaying ? "Pause album" : `Play album “${state.data.album.title}”`
              }
              onClick={playAlbum}
            >
              {albumPlaying ? "❚❚" : "▶"}
            </button>
          )}
          <FavoriteHeart
            itemId={state.data.album.id}
            initial={state.data.album.isFavorite ?? false}
            testId="album-favorite"
            onError={() => setRefusal(FAVORITE_ERROR)}
          />
          {isAdmin && (
            <div className="detail-actions" data-testid="detail-actions">
              <EditItemDialog
                renderTrigger={(open) => (
                  <button
                    className="icon-button edit-item-button"
                    type="button"
                    data-testid="edit-item-button"
                    title="Edit"
                    aria-label="Edit"
                    onClick={open}
                  >
                    <EditIcon />
                  </button>
                )}
                tabs={[
                  {
                    key: "fix-label",
                    label: "Details",
                    node: (
                      <EntityMetadataEditor
                        entityType="albums"
                        entityId={state.data.album.id}
                        displayName={state.data.album.title}
                        genres={state.data.album.genres}
                        lockedFields={state.data.album.lockedFields}
                        onChanged={() => setReloadKey((k) => k + 1)}
                      />
                    ),
                  },
                  {
                    key: "search",
                    label: "Search",
                    node: (
                      <EntityEnrichmentOverridePicker
                        entityType="albums"
                        entityId={state.data.album.id}
                        currentExternalId={state.data.album.enrichmentOverride?.externalId}
                        artistScope={state.data.album.artistName ?? ""}
                        initialQuery={state.data.album.title}
                        onApplied={() => setReloadKey((k) => k + 1)}
                      />
                    ),
                  },
                  // Album Cover artwork tab (artwork-management/01): auto-search on
                  // open, apply + Lock on click.
                  ...entityArtworkTabs("albums", state.data.album.id, state.data.album.lockedFields, () =>
                    setReloadKey((k) => k + 1),
                  ),
                ]}
              />
              <EntityScanMenu
                onScan={() => runScan("albums", state.data.album.id)}
                scanning={scanning}
                label="album"
              />
            </div>
          )}
          </div>

          {scanMessage && (
            <p className="status status-ok" data-testid="scan-notice" role="status">
              {scanMessage}
            </p>
          )}

          {state.data.tracks.length === 0 ? (
            <p className="status status-loading" data-testid="no-tracks">
              No tracks indexed for this album yet.
            </p>
          ) : (
            <section className="track-listing">
              {refusal && (
                <p className="status status-error" data-testid="queue-refusal" role="alert">
                  {refusal}
                </p>
              )}
              {notice && (
                <p className="track-notice" role="status" data-testid="track-notice">
                  {notice}
                </p>
              )}
              <div className="track-head" data-testid="track-head" aria-hidden="true">
                <span className="track-head-num">#</span>
                <span>Title</span>
                <span className="track-head-length">Duration</span>
                <span />
              </div>
              <ul className="track-list" data-testid="track-list">
                {state.data.tracks.map((track) => (
                  <TrackRow
                    key={track.id}
                    track={track}
                    artistId={state.data.album.artistId}
                    artistName={state.data.album.artistName}
                    playlistChoices={playlistChoices}
                    isCurrent={queue.current?.title.id === track.id}
                    playing={transport.playing}
                    onPlay={() => play(track)}
                    onToggle={transport.toggle}
                    onPlayNext={() => playNext(track)}
                    onAddToQueue={() => addToQueue(track)}
                    onNotice={setNotice}
                    onFavoriteError={() => setRefusal(FAVORITE_ERROR)}
                  />
                ))}
              </ul>
            </section>
          )}
        </article>
      )}
    </div>
  );
}

function TrackRow({
  track,
  artistId,
  artistName,
  playlistChoices,
  isCurrent,
  playing,
  onPlay,
  onToggle,
  onPlayNext,
  onAddToQueue,
  onNotice,
  onFavoriteError,
}: {
  track: TrackSummary;
  artistId: string;
  artistName: string;
  playlistChoices: TrackPlaylists;
  isCurrent: boolean;
  playing: boolean;
  onPlay: () => void;
  onToggle: () => void;
  onPlayNext: () => void;
  onAddToQueue: () => void;
  onNotice: (message: string) => void;
  onFavoriteError: () => void;
}) {
  const navigate = useNavigate();
  const isPlaying = isCurrent && playing;
  const trackNo = track.trackNumber > 0 ? track.trackNumber : "—";
  const length = track.durationMs > 0 ? formatTimecode(track.durationMs) : "";

  // The row's play control: toggle the shared element when THIS track is the
  // now-playing one, otherwise start it (album-from-here).
  const onActivate = () => (isCurrent ? onToggle() : onPlay());

  return (
    <li
      className={linkedRowClass(
        `track-row${isCurrent ? " is-current" : ""}`,
        track,
      )}
      data-testid="track-row"
      data-track-id={track.id}
      data-track-number={track.trackNumber}
    >
      {/* Col 1: track number, which becomes a play/pause control on hover (or
          always, when this is the now-playing track). */}
      <div className="track-num-cell">
        <span className="track-number" data-testid="track-number" aria-hidden={isCurrent}>
          {trackNo}
        </span>
        <button
          type="button"
          className="track-toggle"
          data-testid="track-play"
          data-track-id={track.id}
          aria-label={isPlaying ? `Pause ${track.title}` : `Play ${track.title}`}
          onClick={onActivate}
        >
          {isPlaying ? "❚❚" : "▶"}
        </button>
      </div>

      {/* Col 2: title (→ track view) over artist (→ artist view); takes the slack. */}
      <div className="track-main">
        <Link
          className="track-title"
          data-testid="track-open"
          to={`/music/tracks/${track.id}`}
        >
          <span data-testid="track-title">{track.title}</span>
        </Link>
        {/* A Track is a playable leaf and a queue built from this list outlives
            the screen, so the row says for itself that it is a mirror. */}
        <LinkedMark entity={track} testId="track-linked-badge" />
        {artistName && (
          <Link
            className="track-artist"
            data-testid="track-artist"
            to={`/music/artists/${encodeURIComponent(artistId)}`}
          >
            {artistName}
          </Link>
        )}
      </div>

      {/* Col 3: length. */}
      <div className="track-length" data-testid="track-length">
        {length}
      </div>

      {/* Col 4: the favorite heart, then the actions menu. */}
      <div className="track-actions">
        <FavoriteHeart
          itemId={track.id}
          initial={track.isFavorite ?? false}
          testId="track-favorite"
          onError={onFavoriteError}
        />
        <TrackActionsMenu
          trackId={track.id}
          trackTitle={track.title}
          playlistChoices={playlistChoices}
          onPlayNext={onPlayNext}
          onAddToQueue={onAddToQueue}
          onEdit={() => navigate(`/music/tracks/${track.id}`)}
          onNotice={onNotice}
        />
      </div>
    </li>
  );
}

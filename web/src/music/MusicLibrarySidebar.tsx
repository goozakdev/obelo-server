import { useEffect, useId, useState, type KeyboardEvent } from "react";
import { Link } from "react-router-dom";
import { apiClient } from "../api/client";
import { albumArtworkUrl } from "../browse/albumArt";
import { useAsync } from "../browse/useAsync";
import QueuePanel from "../player/QueuePanel";
import type { QueueStore } from "../player/queue/useQueue";
import { FAVORITE_TRACKS_PATH, playFavoriteTracksFrom } from "./favoriteTracks";
import { useMusicFavoritesRefresh } from "./MusicLayoutContext";

// The music layout's left column: a tabbed rail of Queue | Playlists | Favorites.
// Queue is the shared QueuePanel; Playlists lists the caller's music playlists
// (GET /playlists, filtered client-side to kind "music" — an untyped "" playlist is
// not music yet), each linking to its detail page; Favorites lists the caller's
// favorited tracks then albums (GET /favorites, each group in its added order,
// newest first, under its own label), refetched when a heart is toggled. The
// Playlists fetch happens the first time its tab is
// opened and every panel stays mounted (hidden when inactive) so each tab's aria-controls target
// exists and switching back does not refetch.

type TabKey = "queue" | "playlists" | "favorites";

const TABS: { key: TabKey; label: string }[] = [
  { key: "queue", label: "Queue" },
  { key: "playlists", label: "Playlists" },
  { key: "favorites", label: "Favorites" },
];

export default function MusicLibrarySidebar({
  queue,
  playlistsVersion = 0,
  favoritesVersion = 0,
}: {
  queue: QueueStore;
  /** Bump to refetch the Playlists tab (e.g. after a track was added to a playlist). */
  playlistsVersion?: number;
  /** Bump to refetch the Favorites tab (a heart was toggled). */
  favoritesVersion?: number;
}) {
  const [active, setActive] = useState<TabKey>("favorites");
  const [playlistsOpened, setPlaylistsOpened] = useState(false);
  const idBase = useId();

  const select = (key: TabKey) => {
    setActive(key);
    if (key === "playlists") setPlaylistsOpened(true);
  };

  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>, i: number) => {
    let next = -1;
    if (e.key === "ArrowRight") next = (i + 1) % TABS.length;
    else if (e.key === "ArrowLeft") next = (i - 1 + TABS.length) % TABS.length;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = TABS.length - 1;
    if (next < 0) return;
    e.preventDefault();
    select(TABS[next].key);
    document.getElementById(`${idBase}-tab-${TABS[next].key}`)?.focus();
  };

  return (
    <aside className="music-sidebar" data-testid="album-left-column" aria-label="Library">
      <div className="music-tabs" role="tablist" aria-label="Library">
        {TABS.map((t, i) => (
          <button
            key={t.key}
            id={`${idBase}-tab-${t.key}`}
            type="button"
            role="tab"
            className={`music-tab${active === t.key ? " is-active" : ""}`}
            data-testid={`album-tab-${t.key}`}
            aria-selected={active === t.key}
            aria-controls={`${idBase}-panel-${t.key}`}
            tabIndex={active === t.key ? 0 : -1}
            onClick={() => select(t.key)}
            onKeyDown={(e) => onKeyDown(e, i)}
          >
            {t.label}
          </button>
        ))}
      </div>

      <div
        id={`${idBase}-panel-queue`}
        role="tabpanel"
        className="music-tabpanel"
        data-testid="album-panel-queue"
        aria-labelledby={`${idBase}-tab-queue`}
        hidden={active !== "queue"}
      >
        <QueuePanel queue={queue} />
      </div>

      <div
        id={`${idBase}-panel-playlists`}
        role="tabpanel"
        className="music-tabpanel"
        data-testid="album-panel-playlists"
        aria-labelledby={`${idBase}-tab-playlists`}
        hidden={active !== "playlists"}
      >
        {playlistsOpened && <MusicPlaylists version={playlistsVersion} />}
      </div>

      <div
        id={`${idBase}-panel-favorites`}
        role="tabpanel"
        className="music-tabpanel"
        data-testid="album-panel-favorites"
        aria-labelledby={`${idBase}-tab-favorites`}
        hidden={active !== "favorites"}
      >
        <MusicFavorites queue={queue} version={favoritesVersion} />
      </div>
    </aside>
  );
}

function MusicFavorites({
  queue,
  version,
}: {
  queue: QueueStore;
  version: number;
}) {
  const [reloadKey, setReloadKey] = useState(0);
  // Ids unfavorited from this list and not yet gone from the server's answer.
  const [removed, setRemoved] = useState<ReadonlySet<string>>(new Set());
  const refreshFavorites = useMusicFavoritesRefresh();
  // A refetch after a toggle keeps the list on screen rather than flashing "Loading".
  const state = useAsync(
    (signal) => apiClient.listFavorites(signal),
    [reloadKey, version],
    {
      keepPreviousData: true,
    },
  );

  const data = state.status === "ready" ? state.data : null;
  useEffect(() => setRemoved(new Set()), [data]);

  const unfavorite = (id: string) => {
    setRemoved((r) => new Set(r).add(id));
    apiClient.removeFavorite(id).then(refreshFavorites, () =>
      setRemoved((r) => {
        const next = new Set(r);
        next.delete(id);
        return next;
      }),
    );
  };

  if (state.status === "loading") {
    return (
      <p className="status status-loading" data-testid="favorites-loading">
        Loading favorites&hellip;
      </p>
    );
  }
  if (state.status === "error") {
    return (
      <div
        className="status status-error"
        data-testid="favorites-error"
        role="alert"
      >
        <span className="dot dot-error" aria-hidden="true" />
        {state.message}{" "}
        <button
          type="button"
          className="nav-link"
          data-testid="favorites-retry"
          onClick={() => setReloadKey((k) => k + 1)}
        >
          Retry
        </button>
      </div>
    );
  }
  const items = state.data.filter((f) => !removed.has(f.id));
  if (items.length === 0) {
    return (
      <p className="status status-loading" data-testid="favorites-empty">
        No favorites yet
      </p>
    );
  }
  const tracks = items.filter((f) => f.kind === "track");
  const albums = items.filter((f) => f.kind === "album");
  const groups = [
    { kind: "track" as const, label: "Tracks", items: tracks },
    { kind: "album" as const, label: "Albums", items: albums },
  ].filter((g) => g.items.length > 0);

  return (
    <div className="music-favorites-groups" data-testid="favorites-list">
      {groups.map((group) => (
        <section
          key={group.kind}
          className="music-favorites-group"
          data-testid={`favorites-group-${group.kind}s`}
          aria-label={group.label}
        >
          <h3
            className="music-favorites-group-label"
            data-testid={`favorites-label-${group.kind}s`}
          >
            {group.label}
          </h3>
          <ul className="music-playlists">
            {group.items.map((f) => (
              <li key={`${f.kind}:${f.id}`} className="music-favorite-item">
                <Link
                  className="music-playlist-link music-favorite-link"
                  data-testid="favorite-link"
                  data-kind={f.kind}
                  to={
                    f.kind === "album"
                      ? `/music/albums/${encodeURIComponent(f.id)}`
                      : FAVORITE_TRACKS_PATH
                  }
                  onClick={
                    f.kind === "track"
                      ? (e) => {
                          // Modified / non-primary clicks (new tab etc.) are the browser's.
                          if (
                            e.button !== 0 ||
                            e.metaKey ||
                            e.ctrlKey ||
                            e.shiftKey ||
                            e.altKey
                          )
                            return;
                          playFavoriteTracksFrom(queue, items, f.id);
                        }
                      : undefined
                  }
                >
                  {f.hasArtwork ? (
                    <img
                      className="music-favorite-art"
                      data-testid="favorite-art"
                      src={albumArtworkUrl(f.albumId, f.artworkVersion)}
                      alt=""
                    />
                  ) : (
                    <span
                      className="music-favorite-art music-favorite-art-empty"
                      data-testid="favorite-art"
                      aria-hidden="true"
                    />
                  )}
                  <span className="music-playlist-name">
                    {f.title}
                    <span className="music-favorite-sub" data-testid="favorite-sub">
                      {f.kind === "album" ? "Album" : "Track"} · {f.artistName}
                    </span>
                  </span>
                </Link>
                <button
                  type="button"
                  className="favorite-heart is-favorited music-favorite-remove"
                  data-testid="favorite-remove"
                  aria-label={`Remove ${f.title} from favorites`}
                  onClick={() => unfavorite(f.id)}
                >
                  <svg
                    viewBox="0 0 24 24"
                    width="18"
                    height="18"
                    aria-hidden="true"
                    focusable="false"
                  >
                    <path
                      d="M12 21s-7.5-4.6-9.6-9.2C.9 8.4 2.7 4.8 6.2 4.8c2.1 0 3.9 1.2 5.8 3.3 1.9-2.1 3.7-3.3 5.8-3.3 3.5 0 5.3 3.6 3.8 7C19.5 16.4 12 21 12 21z"
                      fill="currentColor"
                      stroke="currentColor"
                      strokeWidth="2"
                      strokeLinejoin="round"
                    />
                  </svg>
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

function MusicPlaylists({ version }: { version: number }) {
  const [reloadKey, setReloadKey] = useState(0);
  const state = useAsync((signal) => apiClient.listPlaylists(signal), [reloadKey, version]);

  if (state.status === "loading") {
    return (
      <p className="status status-loading" data-testid="playlists-loading">
        Loading playlists&hellip;
      </p>
    );
  }
  if (state.status === "error") {
    return (
      <div className="status status-error" data-testid="playlists-error" role="alert">
        <span className="dot dot-error" aria-hidden="true" />
        {state.message}{" "}
        <button
          type="button"
          className="nav-link"
          data-testid="playlists-retry"
          onClick={() => setReloadKey((k) => k + 1)}
        >
          Retry
        </button>
      </div>
    );
  }
  const music = state.data.filter((p) => p.kind === "music");
  if (music.length === 0) {
    return (
      <p className="status status-loading" data-testid="playlists-empty">
        No music playlists yet
      </p>
    );
  }
  return (
    <ul className="music-playlists" data-testid="playlists-list">
      {music.map((p) => (
        <li key={p.id}>
          <Link
            className="music-playlist-link"
            data-testid="playlist-link"
            to={`/playlists/${encodeURIComponent(p.id)}`}
          >
            <span className="music-playlist-name">{p.name}</span>
            <span className="music-playlist-count">{p.itemCount}</span>
          </Link>
        </li>
      ))}
    </ul>
  );
}

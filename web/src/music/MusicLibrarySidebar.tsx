import { useId, useState, type KeyboardEvent } from "react";
import { Link } from "react-router-dom";
import { apiClient } from "../api/client";
import { useAsync } from "../browse/useAsync";
import QueuePanel from "../player/QueuePanel";
import type { QueueStore } from "../player/queue/useQueue";

// The music layout's left column: a tabbed rail of Queue | Playlists | Favorites.
// Queue is the shared QueuePanel; Playlists lists the caller's music playlists
// (GET /playlists, filtered client-side to kind "music" — an untyped "" playlist is
// not music yet), each linking to its detail page; Favorites is a placeholder until
// a favorites feature exists. The Playlists fetch happens the first time its tab is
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
}: {
  queue: QueueStore;
  /** Bump to refetch the Playlists tab (e.g. after a track was added to a playlist). */
  playlistsVersion?: number;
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
        <p className="status status-loading" data-testid="favorites-placeholder">
          Favorites are coming soon.
        </p>
      </div>
    </aside>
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

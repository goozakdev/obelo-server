import { apiClient } from "../api/client";
import { albumArtworkUrl } from "../browse/albumArt";
import BackLink from "../browse/BackLink";
import { useLibraries } from "../browse/librariesContext";
import { useAsync } from "../browse/useAsync";
import { useQueue } from "../player/queue/useQueue";
import FavoriteHeart from "./FavoriteHeart";
import { favoriteTracks, playFavoriteTracksFrom } from "./favoriteTracks";
import { useMusicFavoritesVersion } from "./MusicLayoutContext";

// The Favorite Tracks list (centre column of /music/favorites): the caller's
// favorited Tracks in the rail's order. Clicking a row queues the favorite Tracks
// from that one to the end and starts playing (no navigation).

export default function FavoriteTracksScreen() {
  const queue = useQueue();
  const version = useMusicFavoritesVersion();
  // Back to the first Music Library (named from the app-wide Libraries list);
  // Home while the list loads or when there is none, as the Artist screen does.
  const libraries = useLibraries();
  const music =
    libraries.status === "ready"
      ? libraries.data.find((l) => l.kind === "music")
      : undefined;
  const parent = music
    ? { to: `/music/libraries/${music.id}`, label: music.name }
    : { to: "/", label: "Home" };
  const state = useAsync(
    (signal) => apiClient.listFavorites(signal),
    [version],
    {
      keepPreviousData: true,
    },
  );

  return (
    <div className="album-page" data-testid="favorite-tracks-screen">
      <BackLink to={parent.to} label={parent.label} />
      <h1 className="music-favorites-heading">Favorite Tracks</h1>
      {state.status === "loading" && (
        <p
          className="status status-loading"
          data-testid="favorite-tracks-loading"
        >
          Loading&hellip;
        </p>
      )}
      {state.status === "error" && (
        <p
          className="status status-error"
          data-testid="favorite-tracks-error"
          role="alert"
        >
          {state.message}
        </p>
      )}
      {state.status === "ready" &&
        (favoriteTracks(state.data).length === 0 ? (
          <p
            className="status status-loading"
            data-testid="favorite-tracks-empty"
          >
            No favorite tracks yet
          </p>
        ) : (
          <ul className="track-list" data-testid="favorite-tracks-list">
            {favoriteTracks(state.data).map((f) => {
              const play = () =>
                playFavoriteTracksFrom(queue, state.data, f.id);
              return (
                <li
                  key={f.id}
                  className={`track-row favorite-track-row${
                    queue.current?.title.id === f.id ? " is-current" : ""
                  }`}
                  data-testid="favorite-track-row"
                  data-track-id={f.id}
                >
                  <div className="track-num-cell">
                    {f.hasArtwork ? (
                      <img
                        className="music-favorite-art"
                        src={albumArtworkUrl(f.albumId, f.artworkVersion)}
                        alt=""
                      />
                    ) : (
                      <span
                        className="music-favorite-art music-favorite-art-empty"
                        aria-hidden="true"
                      />
                    )}
                  </div>
                  <div className="track-main">
                    <button
                      type="button"
                      className="track-title"
                      data-testid="favorite-track-play"
                      onClick={play}
                    >
                      {f.title}
                    </button>
                    <span className="track-artist">
                      {f.artistName} · {f.albumTitle}
                    </span>
                  </div>
                  <div className="track-length" />
                  <div className="track-actions">
                    <FavoriteHeart
                      itemId={f.id}
                      initial
                      testId="track-favorite"
                    />
                  </div>
                </li>
              );
            })}
          </ul>
        ))}
    </div>
  );
}

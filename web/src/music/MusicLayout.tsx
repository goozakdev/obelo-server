import { Suspense, useCallback, useState } from "react";
import { Outlet } from "react-router-dom";
import AppHeader from "../browse/AppHeader";
import { useQueue } from "../player/queue/useQueue";
import MusicLibrarySidebar from "./MusicLibrarySidebar";
import {
  MusicFavoritesRefreshContext,
  MusicFavoritesVersionContext,
  MusicPlaylistsRefreshContext,
} from "./MusicLayoutContext";
import NowPlayingPanel from "./NowPlayingPanel";
import "./music.css";

// MusicLayout is the music section's persistent frame, mounted as a react-router
// layout route around every /music screen: the SHARED AppHeader (intentionally
// common across TV/Movies and Music) + a `music-theme` root that scopes every music
// style, then three columns — the Queue | Playlists | Favorites rail, the routed
// screen, and the now-playing panel. Because it is the parent route it does NOT
// remount when navigating between music screens, so the rail's tab, queue scroll
// and loaded playlists survive. The screen is lazy, so it has its own Suspense: a
// loading screen never blanks the side columns. The `music-theme` class is the single
// CSS seam — rules in music.css are written under `.music-theme`, so restyling the
// music body can never leak into the TV/Movie side.

export default function MusicLayout() {
  const queue = useQueue();
  // Bumped when a track is added to a playlist, so the rail's list refetches.
  const [playlistsVersion, setPlaylistsVersion] = useState(0);
  const refreshPlaylists = useCallback(() => setPlaylistsVersion((v) => v + 1), []);
  // Bumped when a heart is toggled, so the rail's Favorites tab refetches.
  const [favoritesVersion, setFavoritesVersion] = useState(0);
  const refreshFavorites = useCallback(
    () => setFavoritesVersion((v) => v + 1),
    [],
  );

  return (
    <div className="app-shell music-theme" data-testid="music-layout">
      <AppHeader />
      <main className="app-main app-main-full music-main-flush">
        <MusicPlaylistsRefreshContext.Provider value={refreshPlaylists}>
          <MusicFavoritesRefreshContext.Provider value={refreshFavorites}>
            <MusicFavoritesVersionContext.Provider value={favoritesVersion}>
              <div className="music-layout">
                <MusicLibrarySidebar
                  queue={queue}
                  playlistsVersion={playlistsVersion}
                  favoritesVersion={favoritesVersion}
                />
                <div className="music-center" data-testid="music-center-column">
                  <Suspense
                    fallback={
                      <p
                        className="status status-loading"
                        data-testid="music-screen-loading"
                      >
                        Loading&hellip;
                      </p>
                    }
                  >
                    <Outlet />
                  </Suspense>
                </div>
                <NowPlayingPanel queue={queue} />
              </div>
            </MusicFavoritesVersionContext.Provider>
          </MusicFavoritesRefreshContext.Provider>
        </MusicPlaylistsRefreshContext.Provider>
      </main>
    </div>
  );
}

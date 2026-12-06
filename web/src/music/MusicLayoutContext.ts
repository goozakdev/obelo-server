import { createContext, useContext } from "react";

// Lets a screen deep in the music section (a track row's actions menu) tell the
// persistent sidebar that the caller's playlists changed. MusicLayout provides the
// real refresh; outside it the call is a no-op.
export const MusicPlaylistsRefreshContext = createContext<() => void>(() => {});

export function useMusicPlaylistsRefresh(): () => void {
  return useContext(MusicPlaylistsRefreshContext);
}

// Same idea for Favorites: a heart toggled on a screen tells the persistent rail's
// Favorites tab to refetch. Outside MusicLayout the call is a no-op.
export const MusicFavoritesRefreshContext = createContext<() => void>(() => {});

export function useMusicFavoritesRefresh(): () => void {
  return useContext(MusicFavoritesRefreshContext);
}

// The rail's Favorites version (bumped on every toggle), so the centre-column
// Favorite Tracks list refetches along with the rail.
export const MusicFavoritesVersionContext = createContext<number>(0);

export function useMusicFavoritesVersion(): number {
  return useContext(MusicFavoritesVersionContext);
}

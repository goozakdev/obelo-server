import { createContext, useContext } from "react";

// Lets a screen deep in the music section (a track row's actions menu) tell the
// persistent sidebar that the caller's playlists changed. MusicLayout provides the
// real refresh; outside it the call is a no-op.
export const MusicPlaylistsRefreshContext = createContext<() => void>(() => {});

export function useMusicPlaylistsRefresh(): () => void {
  return useContext(MusicPlaylistsRefreshContext);
}

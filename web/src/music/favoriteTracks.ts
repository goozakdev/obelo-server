import type { Favorite, TrackContext, TrackSummary } from "../api/types";
import { trackToSummary } from "../player/queue/buildQueue";
import { entriesFromTitles } from "../player/queue/model";
import type { QueueStore } from "../player/queue/useQueue";

/** The route of the centre-column Favorite Tracks list. */
export const FAVORITE_TRACKS_PATH = "/music/favorites";

/** A favorite Track as the lean row/queue shape (a Favorite carries no
 * disc/track number, length or watch state). */
export function favoriteToTrack(f: Favorite): TrackSummary {
  return {
    id: f.id,
    kind: "track",
    title: f.title,
    discNumber: 0,
    trackNumber: 0,
    durationMs: 0,
    needsReview: false,
    resumePositionMs: 0,
    watched: false,
    overview: "",
  };
}

/** A favorite Track's album context, as the Favorite reports it (its cover is the
 * parent Album's). Absent artwork version stays absent. */
export function favoriteTrackContext(f: Favorite): TrackContext {
  return {
    artistId: f.artistId,
    artistName: f.artistName,
    albumId: f.albumId,
    albumTitle: f.albumTitle,
    albumArtworkVersion: f.artworkVersion,
  };
}

/** The favorite Tracks, in list (newest-first) order. */
export function favoriteTracks(favorites: Favorite[]): Favorite[] {
  return favorites.filter((f) => f.kind === "track");
}

/** Replace the Queue with the favorite Tracks from `id` to the end, playing at once. */
export function playFavoriteTracksFrom(
  queue: QueueStore,
  favorites: Favorite[],
  id: string,
): void {
  const tracks = favoriteTracks(favorites);
  const i = tracks.findIndex((t) => t.id === id);
  const fromHere = i < 0 ? tracks.slice(0, 0) : tracks.slice(i);
  if (fromHere.length === 0) return;
  queue.playNow(
    entriesFromTitles(fromHere.map((f) => trackToSummary(favoriteToTrack(f), favoriteTrackContext(f)))),
  );
}

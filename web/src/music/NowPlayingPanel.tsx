import { useState } from "react";
import { apiClient } from "../api/client";
import { useAsync } from "../browse/useAsync";
import { posterUrl } from "../browse/Poster";
import { albumArtworkUrl } from "../browse/albumArt";
import type { QueueEntry } from "../player/queue/model";
import { useCoverRefresh } from "../player/useCoverRefresh";
import type { QueueStore } from "../player/queue/useQueue";
import LyricsView from "./LyricsView";
import { useMediaQuery } from "./useMediaQuery";

// The music layout's right column: the now-playing item, independent of the routed
// screen. Album art on top, the track title and artist beneath, then the track's
// lyrics. The column itself never scrolls; only the lyrics box does. Nothing playing (or an Online item, which has no lyrics or album) leaves the
// column blank: still there, grey, with no text. Art is the playing track's album cover when it has an album,
// else the title poster. When the image fails to load the art block is omitted
// entirely: no initials placeholder, no empty box.

// Art URLs that errored (the server 404s a coverless album). Module-level so a
// revisit to such a track neither re-requests the image nor flashes it again.
const failedArtUrls = new Set<string>();

// The art block, or nothing. The <img> mounts inside a hidden box so it can load, and
// the box is only revealed on `load`: no broken-image icon or alt text ever shows. On
// `error` the URL is remembered and the block is omitted. `loadedSrc` is keyed by URL,
// so a new track/artwork URL starts hidden again without an effect to reset state.
function NowPlayingArt({ src, alt }: { src: string | null; alt: string }) {
  const [loadedSrc, setLoadedSrc] = useState<string | null>(null);
  const [, setFailedCount] = useState(0);
  if (src === null || failedArtUrls.has(src)) return null;
  return (
    <div className="music-now-art" data-testid="now-playing-art" hidden={loadedSrc !== src}>
      <img
        className="poster poster-img"
        data-testid="now-playing-art-img"
        src={src}
        alt={alt}
        onLoad={() => setLoadedSrc(src)}
        onError={() => {
          failedArtUrls.add(src);
          setFailedCount((n) => n + 1);
        }}
      />
    </div>
  );
}

// The playing item. Queue entries built from album rows carry no `track` context, so
// the album/artist come from the title detail (as the now-playing bar does); an entry
// that already has `track` shows it at once. No art is requested until the album is
// known, so a Track never tries its (404) title poster first.
function NowPlayingItem({ entry }: { entry: QueueEntry }) {
  const { title } = entry;
  const detailState = useAsync((signal) => apiClient.getTitle(title.id, signal), [title.id]);
  const detail = detailState.status === "ready" ? detailState.data : null;
  const isTrack = detail?.kind === "track" && detail.track != null;
  const freshArt = useCoverRefresh(title.id, detail?.libraryId ?? "", isTrack);

  const artist = detail?.track?.artistName ?? title.track?.artistName ?? "";
  let artSrc: string | null = null;
  if (detail?.kind === "track" && detail.track) {
    artSrc = albumArtworkUrl(
      freshArt?.albumId ?? detail.track.albumId,
      freshArt ? freshArt.version : detail.track.albumArtworkVersion,
    );
  } else if (title.track?.albumId) {
    artSrc = albumArtworkUrl(title.track.albumId, title.track.albumArtworkVersion);
  } else if (detail) {
    artSrc = posterUrl(title.id, "poster", title.artworkVersion);
  }

  return (
    <aside className="music-now" data-testid="album-right-column" aria-label="Now playing">
      <NowPlayingArt src={artSrc} alt={`${title.title} cover`} />
      <h2 className="music-now-title" data-testid="now-playing-title">
        {title.title}
      </h2>
      {artist && (
        <p className="music-now-artist" data-testid="now-playing-artist">
          {artist}
        </p>
      )}
      <div className="music-now-lyrics" data-testid="now-playing-lyrics">
        <LyricsView key={title.id} titleId={title.id} />
      </div>
    </aside>
  );
}

export default function NowPlayingPanel({ queue }: { queue: QueueStore }) {
  // Below 1100px the column is hidden by CSS; don't mount it (and fetch lyrics) then.
  const wide = useMediaQuery("(min-width: 1100px)", true);
  const current = queue.index >= 0 ? queue.entries[queue.index] : null;

  if (!wide) return null;

  if (!current || current.online) {
    return <aside className="music-now" data-testid="album-right-column" aria-label="Now playing" />;
  }

  return <NowPlayingItem key={current.title.id} entry={current} />;
}

import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import type { TitleDetail } from "../api/types";

// Layout cleanups: the right column's art never flashes a broken image, the track
// page's Add to playlist refreshes the sidebar, the rail opens on Favorites, and an
// idle right column is blank.

const { listPlaylists, getTitle, getAlbumTracks, appendPlaylistItem, queueState } = vi.hoisted(() => ({
  listPlaylists: vi.fn(),
  getTitle: vi.fn(),
  getAlbumTracks: vi.fn(),
  appendPlaylistItem: vi.fn(),
  queueState: { entries: [] as unknown[], index: -1 },
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      listPlaylists: (...a: unknown[]) => listPlaylists(...a),
      getTitle: (...a: unknown[]) => getTitle(...a),
      getAlbumTracks: (...a: unknown[]) => getAlbumTracks(...a),
      appendPlaylistItem: (...a: unknown[]) => appendPlaylistItem(...a),
      getLyrics: () => Promise.resolve(null),
    },
  };
});

vi.mock("../player/queue/useQueue", () => ({
  useQueue: () => ({
    entries: queueState.entries,
    index: queueState.index,
    current: queueState.index >= 0 ? queueState.entries[queueState.index] : null,
    upNext: [],
    length: queueState.entries.length,
    playNow: () => 0,
    enqueue: () => null,
    playNext: () => null,
    clear: () => {},
    reorder: () => {},
    removeEntry: () => {},
  }),
}));
vi.mock("../player/QueuePanel", () => ({ default: () => <div data-testid="queue-panel-stub" /> }));
vi.mock("../browse/AppHeader", () => ({ default: () => <header /> }));
vi.mock("../browse/librariesContext", () => ({
  useLibraryMarks: () => undefined,
  useLibraryProvider: () => undefined,
}));
vi.mock("../auth/session", () => ({ useAuth: () => ({ isAdmin: false }) }));

import MusicLayout from "./MusicLayout";
import TrackDetailScreen from "./TrackDetailScreen";
import AddToPlaylist from "../browse/AddToPlaylist";

function playing(albumId: string) {
  return {
    entryId: `e-${albumId}`,
    title: {
      id: `t-${albumId}`, kind: "track", title: "Song", year: 0, needsReview: false,
      ambiguous: false, resumePositionMs: 0, watched: false, genres: [],
      track: { artistName: "Artist", albumId },
    },
  };
}

function renderLayout(path = "/music/tracks/t2", child = <div data-testid="screen" />) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={<MusicLayout />}>
          <Route path="/music/tracks/:titleId" element={child} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

const trackDetail = {
  id: "t2", libraryId: "lib1", kind: "track", title: "Paranoid Android", year: 0,
  needsReview: false, ambiguous: false, hidden: false, resumePositionMs: 0, watched: false,
  subtitles: [], editions: [], artwork: [], overview: "", tagline: "", contentRating: "",
  releaseDate: "", runtimeMinutes: 0, studio: "", genres: [], cast: [], enrichmentStatus: "",
  lockedFields: [], displayTitle: "",
  track: { artistId: "ar1", artistName: "Radiohead", albumId: "al1", albumTitle: "OK Computer", albumYear: 1997, discNumber: 1, trackNumber: 2 },
} as unknown as TitleDetail;

beforeEach(() => {
  window.sessionStorage.clear();
  listPlaylists.mockReset().mockResolvedValue([]);
  getTitle.mockReset().mockResolvedValue(trackDetail);
  getAlbumTracks.mockReset().mockResolvedValue({
    album: { id: "al1", artistId: "ar1", artistName: "Radiohead", title: "OK Computer", year: 1997, hasArtwork: false, trackCount: 1, releaseType: "album", genres: [] },
    tracks: [],
  });
  appendPlaylistItem.mockReset().mockResolvedValue(undefined);
  queueState.entries = [];
  queueState.index = -1;
});

describe("right column art", () => {
  function setPlaying(albumId: string) {
    queueState.entries = [playing(albumId)];
    queueState.index = 0;
  }

  it("is hidden until the image loads, then shown", () => {
    setPlaying("art-load");
    renderLayout();
    const img = screen.getByTestId("now-playing-art-img");
    expect(screen.getByTestId("now-playing-art")).not.toBeVisible();
    expect(img).not.toBeVisible();
    fireEvent.load(img);
    expect(screen.getByTestId("now-playing-art")).toBeVisible();
    expect(screen.getByTestId("now-playing-art-img")).toBeVisible();
  });

  it("is removed on error, and a second visit to the failed URL renders no img", () => {
    setPlaying("art-fail");
    const first = renderLayout();
    fireEvent.error(screen.getByTestId("now-playing-art-img"));
    expect(screen.queryByTestId("now-playing-art")).not.toBeInTheDocument();
    expect(screen.queryByTestId("now-playing-art-img")).not.toBeInTheDocument();
    first.unmount();

    renderLayout();
    expect(screen.getByTestId("now-playing-title")).toBeInTheDocument();
    expect(screen.queryByTestId("now-playing-art-img")).not.toBeInTheDocument();
    expect(screen.queryByTestId("now-playing-art")).not.toBeInTheDocument();
  });

  it("starts hidden again when the URL changes", () => {
    setPlaying("art-a");
    const { rerender } = renderLayout();
    fireEvent.load(screen.getByTestId("now-playing-art-img"));
    expect(screen.getByTestId("now-playing-art")).toBeVisible();
    setPlaying("art-b");
    rerender(
      <MemoryRouter initialEntries={["/music/tracks/t2"]}>
        <Routes>
          <Route element={<MusicLayout />}>
            <Route path="/music/tracks/:titleId" element={<div data-testid="screen" />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByTestId("now-playing-art")).not.toBeVisible();
  });
});

describe("blank right column", () => {
  it("is present with no content when the queue is empty", () => {
    renderLayout();
    const right = screen.getByTestId("album-right-column");
    expect(right).toBeInTheDocument();
    expect(right).toBeEmptyDOMElement();
    expect(right.textContent).toBe("");
  });
});

describe("left rail default tab", () => {
  it("opens on Favorites without fetching playlists", () => {
    renderLayout();
    expect(screen.getByTestId("album-tab-favorites")).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("album-tab-queue")).toHaveAttribute("aria-selected", "false");
    expect(listPlaylists).not.toHaveBeenCalled();
  });
});

describe("track page Add to playlist", () => {
  it("refetches the sidebar playlists after a successful add", async () => {
    const pl = { id: "p1", name: "Road trip", kind: "music", itemCount: 3 };
    listPlaylists.mockResolvedValue([pl]);
    renderLayout("/music/tracks/t2", <TrackDetailScreen />);
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(await screen.findByTestId("playlist-link")).toHaveTextContent("3");

    listPlaylists.mockResolvedValue([{ ...pl, itemCount: 4 }]);
    fireEvent.click(await screen.findByTestId("add-to-playlist-button"));
    fireEvent.click(await screen.findByTestId("playlist-option"));

    await waitFor(() => expect(appendPlaylistItem).toHaveBeenCalledWith("p1", "t2"));
    await waitFor(() => expect(screen.getByTestId("playlist-link")).toHaveTextContent("4"));
  });

  it("works without onAdded, and does not call it when the add fails", async () => {
    listPlaylists.mockResolvedValue([{ id: "p1", name: "Road trip", kind: "music", itemCount: 3 }]);
    const { unmount } = render(<AddToPlaylist titleId="t2" titleKind="track" />);
    fireEvent.click(screen.getByTestId("add-to-playlist-button"));
    fireEvent.click(await screen.findByTestId("playlist-option"));
    expect(await screen.findByTestId("add-to-playlist-success")).toHaveTextContent("Added to Road trip.");
    unmount();

    const onAdded = vi.fn();
    appendPlaylistItem.mockRejectedValue(new Error("nope"));
    render(<AddToPlaylist titleId="t2" titleKind="track" onAdded={onAdded} />);
    fireEvent.click(screen.getByTestId("add-to-playlist-button"));
    fireEvent.click(await screen.findByTestId("playlist-option"));
    expect(await screen.findByTestId("add-to-playlist-error")).toBeInTheDocument();
    expect(onAdded).not.toHaveBeenCalled();
  });
});

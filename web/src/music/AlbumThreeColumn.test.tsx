import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import type { AlbumTracks, PlaylistSummary } from "../api/types";

// The Album page's three columns: the Queue | Playlists | Favorites rail, the album
// itself, and the now-playing panel (art, title, lyrics). Driven against a faked
// apiClient and a faked Queue.

const { getTitle, getAlbumTracks, listPlaylists, listFavorites, getLyrics, appendPlaylistItem, queueState } = vi.hoisted(() => ({
  listFavorites: vi.fn(),
  appendPlaylistItem: vi.fn(),
  getTitle: vi.fn(),
  getAlbumTracks: vi.fn(),
  listPlaylists: vi.fn(),
  getLyrics: vi.fn(),
  queueState: { entries: [] as unknown[], index: -1 },
}));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      getTitle: (...a: unknown[]) => getTitle(...a),
      getAlbumTracks: (...a: unknown[]) => getAlbumTracks(...a),
      listPlaylists: (...a: unknown[]) => listPlaylists(...a),
      listFavorites: (...a: unknown[]) => listFavorites(...a),
      getLyrics: (...a: unknown[]) => getLyrics(...a),
      appendPlaylistItem: (...a: unknown[]) => appendPlaylistItem(...a),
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

vi.mock("../player/transport", () => ({
  usePlaybackTransport: () => ({
    playing: false,
    toggle: () => {},
    publishPlaying: () => {},
    registerToggle: () => {},
    positionMs: () => 0,
    registerPosition: () => {},
  }),
}));

vi.mock("../player/QueuePanel", () => ({
  default: () => <div data-testid="queue-panel-stub" />,
}));

vi.mock("../auth/session", () => ({ useAuth: () => ({ isAdmin: false }) }));
vi.mock("../browse/AppHeader", () => ({ default: () => <header /> }));

import AlbumDetailScreen from "./AlbumDetailScreen";
import MusicLayout from "./MusicLayout";

const album = {
  id: "al1", artistId: "ar1", artistName: "Radiohead", title: "OK Computer", year: 1997,
  hasArtwork: false, trackCount: 2, releaseType: "album", genres: [],
};
const tracks: AlbumTracks = {
  album,
  tracks: [
    { id: "t1", kind: "track", title: "Airbag", discNumber: 1, trackNumber: 1, durationMs: 284000, needsReview: false, resumePositionMs: 0, watched: false, overview: "" },
    { id: "t2", kind: "track", title: "Paranoid Android", discNumber: 1, trackNumber: 2, durationMs: 383000, needsReview: false, resumePositionMs: 0, watched: false, overview: "" },
  ],
};

function entry(id: string, title: string, extra: object = {}) {
  return {
    entryId: `e-${id}`,
    title: { id, kind: "track", title, year: 0, needsReview: false, ambiguous: false, resumePositionMs: 0, watched: false, genres: [] },
    ...extra,
  };
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/music/albums/al1"]}>
      <Routes>
        <Route element={<MusicLayout />}>
          <Route path="/music/albums/:albumId" element={<AlbumDetailScreen />} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  // The panel reads the album/artist from the title detail (entries carry no track context).
  getTitle.mockReset().mockResolvedValue({
    id: "t2", kind: "track", libraryId: "lib1", title: "Paranoid Android",
    track: { artistName: "Radiohead", albumId: "al1" },
  });
  getAlbumTracks.mockReset().mockResolvedValue(tracks);
  listPlaylists.mockReset().mockResolvedValue([]);
  listFavorites.mockReset().mockResolvedValue([]);
  getLyrics.mockReset().mockResolvedValue(null);
  appendPlaylistItem.mockReset().mockResolvedValue(undefined);
  queueState.entries = [];
  queueState.index = -1;
});

describe("Album page three-column layout", () => {
  it("renders left, center and right columns", async () => {
    renderPage();
    expect(screen.getByTestId("album-left-column")).toBeInTheDocument();
    expect(screen.getByTestId("music-center-column")).toBeInTheDocument();
    expect(screen.getByTestId("album-right-column")).toBeInTheDocument();
    expect(await screen.findByTestId("album-title")).toHaveTextContent("OK Computer");
    expect(screen.getByTestId("album-track-count")).toHaveTextContent("2 tracks");
    expect(screen.getByTestId("album-duration")).toHaveTextContent("11:07");
    expect(screen.getByTestId("album-play")).toBeInTheDocument();
  });

  it("switches between Queue, Playlists and Favorites tabs", async () => {
    renderPage();
    const favoritesTab = screen.getByTestId("album-tab-favorites");
    expect(favoritesTab).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByTestId("favorites-empty")).toBeInTheDocument();
    expect(screen.getByTestId("album-panel-queue")).toHaveAttribute("hidden");
    expect(listPlaylists).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId("album-tab-queue"));
    expect(screen.getByTestId("album-tab-queue")).toHaveAttribute("aria-selected", "true");
    expect(favoritesTab).toHaveAttribute("aria-selected", "false");
    expect(screen.getByTestId("album-panel-queue")).not.toHaveAttribute("hidden");

    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(screen.getByTestId("album-panel-playlists")).not.toHaveAttribute("hidden");
    await waitFor(() => expect(listPlaylists).toHaveBeenCalledTimes(1));

    fireEvent.click(screen.getByTestId("album-tab-queue"));
    expect(screen.getByTestId("album-panel-playlists")).toHaveAttribute("hidden");
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(listPlaylists).toHaveBeenCalledTimes(1);
  });

  it("lists only music playlists as links to /playlists/:id", async () => {
    const lists: PlaylistSummary[] = [
      { id: "p1", name: "Road trip", kind: "music", itemCount: 3 },
      { id: "p2", name: "Movie night", kind: "movie", itemCount: 1 },
      { id: "p3", name: "Untyped", kind: "", itemCount: 0 },
    ];
    listPlaylists.mockResolvedValue(lists);
    renderPage();
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    const links = await screen.findAllByTestId("playlist-link");
    expect(links).toHaveLength(1);
    expect(links[0]).toHaveTextContent("Road trip");
    expect(links[0]).toHaveAttribute("href", "/playlists/p1");
  });

  it("shows the empty state when there are no music playlists", async () => {
    listPlaylists.mockResolvedValue([{ id: "p2", name: "Movie night", kind: "movie", itemCount: 1 }]);
    renderPage();
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(await screen.findByTestId("playlists-empty")).toHaveTextContent("No music playlists yet");
  });

  it("shows an error with retry when playlists fail to load", async () => {
    listPlaylists.mockRejectedValueOnce(new Error("boom"));
    renderPage();
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(await screen.findByTestId("playlists-error")).toBeInTheDocument();
    listPlaylists.mockResolvedValue([{ id: "p1", name: "Road trip", kind: "music", itemCount: 3 }]);
    fireEvent.click(screen.getByTestId("playlists-retry"));
    expect(await screen.findByTestId("playlist-link")).toHaveTextContent("Road trip");
  });

  it("right panel shows the now-playing track and mounts its lyrics", async () => {
    queueState.entries = [entry("t2", "Paranoid Android")];
    queueState.index = 0;
    getLyrics.mockResolvedValue({ source: "local", kind: "plain", text: "Please could you stop the noise" });
    renderPage();
    const right = screen.getByTestId("album-right-column");
    expect(within(right).getByTestId("now-playing-title")).toHaveTextContent("Paranoid Android");
    await waitFor(() => expect(getLyrics).toHaveBeenCalledWith("t2", expect.anything()));
    expect(screen.queryByTestId("now-playing-empty")).not.toBeInTheDocument();
  });

  it("right panel is blank when nothing is playing or the item is Online", async () => {
    const { unmount } = renderPage();
    expect(screen.getByTestId("album-right-column")).toBeEmptyDOMElement();
    expect(getLyrics).not.toHaveBeenCalled();
    unmount();

    queueState.entries = [entry("o1", "Stream", { online: { id: "o1" } })];
    queueState.index = 0;
    renderPage();
    expect(screen.getByTestId("album-right-column")).toBeEmptyDOMElement();
    expect(getLyrics).not.toHaveBeenCalled();
  });

  it("fetches lyrics for the new track when the current queue entry changes", async () => {
    queueState.entries = [entry("t1", "Airbag"), entry("t2", "Paranoid Android")];
    queueState.index = 0;
    const { rerender } = renderPage();
    await waitFor(() => expect(getLyrics).toHaveBeenCalledWith("t1", expect.anything()));
    queueState.index = 1;
    rerender(
      <MemoryRouter initialEntries={["/music/albums/al1"]}>
        <Routes>
          <Route element={<MusicLayout />}>
          <Route path="/music/albums/:albumId" element={<AlbumDetailScreen />} />
        </Route>
        </Routes>
      </MemoryRouter>,
    );
    await waitFor(() => expect(getLyrics).toHaveBeenCalledWith("t2", expect.anything()));
    expect(screen.getByTestId("now-playing-title")).toHaveTextContent("Paranoid Android");
  });

  it("moves tab selection and focus with arrow, Home and End keys", () => {
    renderPage();
    const tab = (k: string) => screen.getByTestId(`album-tab-${k}`);
    tab("queue").focus();
    fireEvent.keyDown(tab("queue"), { key: "ArrowRight" });
    expect(tab("playlists")).toHaveAttribute("aria-selected", "true");
    expect(tab("playlists")).toHaveFocus();
    fireEvent.keyDown(tab("playlists"), { key: "End" });
    expect(tab("favorites")).toHaveAttribute("aria-selected", "true");
    expect(tab("favorites")).toHaveFocus();
    fireEvent.keyDown(tab("favorites"), { key: "ArrowRight" });
    expect(tab("queue")).toHaveAttribute("aria-selected", "true");
    fireEvent.keyDown(tab("queue"), { key: "ArrowLeft" });
    expect(tab("favorites")).toHaveFocus();
    fireEvent.keyDown(tab("favorites"), { key: "Home" });
    expect(tab("queue")).toHaveAttribute("aria-selected", "true");
    expect(tab("queue")).toHaveFocus();
  });

  it("every tab's aria-controls target exists in the DOM", () => {
    renderPage();
    for (const k of ["queue", "playlists", "favorites"]) {
      const id = screen.getByTestId(`album-tab-${k}`).getAttribute("aria-controls")!;
      expect(document.getElementById(id)).not.toBeNull();
    }
    expect(listPlaylists).not.toHaveBeenCalled();
  });

  it("does not mount the now-playing panel (or fetch lyrics) when the viewport is narrow", () => {
    const original = window.matchMedia;
    window.matchMedia = ((q: string) => ({
      matches: false,
      media: q,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia;
    try {
      queueState.entries = [entry("t2", "Paranoid Android")];
      queueState.index = 0;
      renderPage();
      expect(screen.queryByTestId("album-right-column")).not.toBeInTheDocument();
      expect(getLyrics).not.toHaveBeenCalled();
    } finally {
      window.matchMedia = original;
    }
  });

  it("the big play button has a distinct accessible name", async () => {
    renderPage();
    expect(await screen.findByRole("button", { name: "Play album “OK Computer”" })).toBe(
      screen.getByTestId("album-play"),
    );
  });

  it("refreshes the sidebar playlists after a track is added to a playlist", async () => {
    const pl = { id: "p1", name: "Road trip", kind: "music", itemCount: 3 };
    listPlaylists.mockResolvedValue([pl]);
    renderPage();
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    expect(await screen.findByTestId("playlist-link")).toHaveTextContent("3");
    const callsBefore = listPlaylists.mock.calls.length;
    listPlaylists.mockResolvedValue([{ ...pl, itemCount: 4 }]);

    fireEvent.click((await screen.findAllByTestId("track-menu-toggle"))[0]);
    fireEvent.click(screen.getByTestId("track-menu-add-playlist"));
    fireEvent.click(await screen.findByTestId("track-menu-playlist-option"));

    await waitFor(() => expect(appendPlaylistItem).toHaveBeenCalledWith("p1", "t1"));
    await waitFor(() => expect(screen.getByTestId("playlist-link")).toHaveTextContent("4"));
    expect(listPlaylists.mock.calls.length).toBeGreaterThan(callsBefore);
  });

  it("puts the action row on its own row after the hero, outside the info block", async () => {
    renderPage();
    const controls = await screen.findByTestId("album-controls");
    const hero = document.querySelector(".detail-hero")!;
    expect(controls.closest(".detail-info")).toBeNull();
    expect(hero.contains(controls)).toBe(false);
    expect(hero.compareDocumentPosition(controls) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(hero.nextElementSibling).toBe(controls);
  });

  it("right column art comes from the playing track's own album, not the page", async () => {
    const base = entry("t2", "Paranoid Android");
    queueState.entries = [
      { ...base, title: { ...base.title, track: { albumId: "other", artistName: "Elsewhere" } } },
    ];
    queueState.index = 0;
    renderPage();
    const right = screen.getByTestId("album-right-column");
    expect(within(right).getByTestId("now-playing-art-img")).toHaveAttribute(
      "src",
      expect.stringContaining("/albums/other/artwork"),
    );
    expect(within(right).getByTestId("now-playing-artist")).toHaveTextContent("Elsewhere");
  });

  it("drops the right-column art (no box, no initials) when the image fails to load", async () => {
    queueState.entries = [entry("t2", "Paranoid Android")];
    queueState.index = 0;
    renderPage();
    await screen.findByTestId("album-title");
    const right = screen.getByTestId("album-right-column");
    const img = await within(right).findByTestId("now-playing-art-img");
    fireEvent.error(img);
    expect(within(right).getByTestId("now-playing-title")).toBeInTheDocument();
    expect(within(right).queryByTestId("now-playing-art")).not.toBeInTheDocument();
    expect(right.querySelector(".poster-initials")).toBeNull();
    expect(right.querySelector("img")).toBeNull();
  });
});

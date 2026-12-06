import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { Link, MemoryRouter, Route, Routes } from "react-router-dom";

// The shared music layout route: one persistent sidebar | center | now-playing
// frame around every music screen, not remounted when navigating between them.

const { listPlaylists } = vi.hoisted(() => ({ listPlaylists: vi.fn() }));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      listPlaylists: (...a: unknown[]) => listPlaylists(...a),
      getLyrics: () => Promise.resolve(null),
    },
  };
});

vi.mock("../player/queue/useQueue", () => ({
  useQueue: () => ({
    entries: [],
    index: -1,
    current: null,
    upNext: [],
    length: 0,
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

import MusicLayout from "./MusicLayout";

function Nav() {
  return (
    <>
      <Link to="/music/artists/ar1" data-testid="go-artist">artist</Link>
      <Link to="/music/albums/al1" data-testid="go-album">album</Link>
    </>
  );
}

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={<MusicLayout />}>
          <Route path="/music/libraries/:id" element={<div data-testid="music-library-screen"><Nav /></div>} />
          <Route path="/music/artists/:id" element={<div data-testid="artist-detail-screen"><Nav /></div>} />
          <Route path="/music/albums/:id" element={<div data-testid="album-detail-screen"><Nav /></div>} />
          <Route path="/music/tracks/:id" element={<div data-testid="track-detail-screen"><Nav /></div>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  listPlaylists.mockReset().mockResolvedValue([]);
});

describe("MusicLayout", () => {
  it.each([
    ["/music/libraries/l1", "music-library-screen"],
    ["/music/artists/ar1", "artist-detail-screen"],
    ["/music/albums/al1", "album-detail-screen"],
    ["/music/tracks/t1", "track-detail-screen"],
  ])("%s renders left, center and right columns around the screen", async (path, screenId) => {
    renderAt(path);
    expect(screen.getByTestId("album-left-column")).toBeInTheDocument();
    expect(screen.getByTestId("music-center-column")).toBeInTheDocument();
    expect(screen.getByTestId("album-right-column")).toBeInTheDocument();
    expect(screen.getByTestId("music-center-column")).toContainElement(await screen.findByTestId(screenId));
  });

  it("does not remount the side columns when navigating between music routes", async () => {
    renderAt("/music/albums/al1");
    fireEvent.click(screen.getByTestId("album-tab-playlists"));
    await waitFor(() => expect(listPlaylists).toHaveBeenCalledTimes(1));
    const left = screen.getByTestId("album-left-column");

    fireEvent.click(await screen.findByTestId("go-artist"));
    expect(await screen.findByTestId("artist-detail-screen")).toBeInTheDocument();
    expect(screen.queryByTestId("album-detail-screen")).not.toBeInTheDocument();

    expect(screen.getByTestId("album-left-column")).toBe(left);
    expect(screen.getByTestId("album-tab-playlists")).toHaveAttribute("aria-selected", "true");
    expect(listPlaylists).toHaveBeenCalledTimes(1);
  });
});

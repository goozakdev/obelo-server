import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { readFileSync } from "node:fs";
import { entriesFromTitles } from "../player/queue/model";
import { trackToSummary } from "../player/queue/buildQueue";
import { favoriteToTrack } from "./favoriteTracks";
import type { AlbumTracks, Favorite } from "../api/types";

// Favorites: the heart toggles on the Album screen (album toolbar + each track row)
// and the rail's Favorites tab. Driven against a faked apiClient and Queue.

const playNow = vi.hoisted(() => vi.fn());
const currentId = vi.hoisted(() => ({ value: null as string | null }));
const libs = vi.hoisted(() => ({ value: { status: "loading" } as unknown }));
const { getTitle, getAlbumTracks, listPlaylists, listFavorites, addFavorite, removeFavorite, getLyrics } =
  vi.hoisted(() => ({
    getTitle: vi.fn(),
    getAlbumTracks: vi.fn(),
    listPlaylists: vi.fn(),
    listFavorites: vi.fn(),
    addFavorite: vi.fn(),
    removeFavorite: vi.fn(),
    getLyrics: vi.fn(),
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
      addFavorite: (...a: unknown[]) => addFavorite(...a),
      removeFavorite: (...a: unknown[]) => removeFavorite(...a),
      getLyrics: (...a: unknown[]) => getLyrics(...a),
    },
  };
});

vi.mock("../player/queue/useQueue", () => ({
  useQueue: () => ({
    entries: [], index: -1, current: currentId.value ? { title: { id: currentId.value } } : null, upNext: [], length: 0,
    playNow: (...a: unknown[]) => playNow(...a), enqueue: () => null, playNext: () => null,
    clear: () => {}, reorder: () => {}, removeEntry: () => {},
  }),
}));
vi.mock("../player/transport", () => ({
  usePlaybackTransport: () => ({
    playing: false, toggle: () => {}, publishPlaying: () => {}, registerToggle: () => {},
    positionMs: () => 0, registerPosition: () => {},
  }),
}));
vi.mock("../player/QueuePanel", () => ({ default: () => <div data-testid="queue-panel-stub" /> }));
vi.mock("../browse/librariesContext", () => ({ useLibraries: () => libs.value }));
vi.mock("../auth/session", () => ({ useAuth: () => ({ isAdmin: false }) }));
vi.mock("../browse/AppHeader", () => ({ default: () => <header /> }));

import AlbumDetailScreen from "./AlbumDetailScreen";
import MusicLayout from "./MusicLayout";
import FavoriteTracksScreen from "./FavoriteTracksScreen";

const baseAlbum = {
  id: "al1", artistId: "ar1", artistName: "Radiohead", title: "OK Computer", year: 1997,
  hasArtwork: false, trackCount: 2, releaseType: "album", genres: [],
};
function detail(albumFav: boolean, t1Fav: boolean): AlbumTracks {
  return {
    album: { ...baseAlbum, isFavorite: albumFav },
    tracks: [
      { id: "t1", kind: "track", title: "Airbag", discNumber: 1, trackNumber: 1, durationMs: 284000, needsReview: false, resumePositionMs: 0, watched: false, overview: "", isFavorite: t1Fav },
      { id: "t2", kind: "track", title: "Paranoid Android", discNumber: 1, trackNumber: 2, durationMs: 383000, needsReview: false, resumePositionMs: 0, watched: false, overview: "", isFavorite: false },
    ],
  };
}
const fav = (kind: "album" | "track", id: string, title: string): Favorite => ({
  kind, id, title, artistId: "ar1", artistName: "Radiohead", albumId: "al1", albumTitle: "OK Computer", hasArtwork: false,
});

function Where() {
  return <div data-testid="where">{useLocation().pathname}</div>;
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={["/music/albums/al1"]}>
      <Routes>
        <Route element={<MusicLayout />}>
          <Route path="/music/albums/:albumId" element={<AlbumDetailScreen />} />
          <Route path="/music/favorites" element={<FavoriteTracksScreen />} />
        </Route>
      </Routes>
      <Where />
    </MemoryRouter>,
  );
}

beforeEach(() => {
  getTitle.mockReset().mockResolvedValue({ id: "t1", kind: "track", libraryId: "lib1", title: "Airbag", track: { artistName: "Radiohead", albumId: "al1" } });
  getAlbumTracks.mockReset().mockResolvedValue(detail(false, false));
  listPlaylists.mockReset().mockResolvedValue([]);
  listFavorites.mockReset().mockResolvedValue([]);
  addFavorite.mockReset().mockResolvedValue(undefined);
  removeFavorite.mockReset().mockResolvedValue(undefined);
  getLyrics.mockReset().mockResolvedValue(null);
  playNow.mockReset();
  currentId.value = null;
  libs.value = { status: "loading" };
});

describe("favorite hearts", () => {
  it("renders outline vs filled from the server state, with aria-pressed + labels", async () => {
    getAlbumTracks.mockResolvedValue(detail(true, false));
    renderPage();
    const albumHeart = await screen.findByTestId("album-favorite");
    expect(albumHeart).toHaveAttribute("aria-pressed", "true");
    expect(albumHeart).toHaveAttribute("aria-label", "Remove from favorites");
    expect(albumHeart.querySelector("path")).toHaveAttribute("fill", "currentColor");

    const [row1, row2] = screen.getAllByTestId("track-favorite");
    expect(row1).toHaveAttribute("aria-pressed", "false");
    expect(row1).toHaveAttribute("aria-label", "Add to favorites");
    expect(row1.querySelector("path")).toHaveAttribute("fill", "none");
    expect(row2).toHaveAttribute("aria-pressed", "false");
  });

  it("puts the track heart next to the kebab and the album heart in the toolbar", async () => {
    renderPage();
    const heart = (await screen.findAllByTestId("track-favorite"))[0];
    expect(within(heart.parentElement as HTMLElement).getByTestId("track-menu-toggle")).toBeInTheDocument();
    expect(within(screen.getByTestId("album-controls")).getByTestId("album-favorite")).toBeInTheDocument();
  });

  it("toggles on click: PUT to favorite, DELETE to unfavorite", async () => {
    renderPage();
    const heart = (await screen.findAllByTestId("track-favorite"))[0];
    fireEvent.click(heart);
    expect(heart).toHaveAttribute("aria-pressed", "true"); // optimistic
    await waitFor(() => expect(addFavorite).toHaveBeenCalledWith("t1"));
    fireEvent.click(heart);
    expect(heart).toHaveAttribute("aria-pressed", "false");
    await waitFor(() => expect(removeFavorite).toHaveBeenCalledWith("t1"));
  });

  it("rolls back and reports when the request fails", async () => {
    addFavorite.mockRejectedValue(new Error("boom"));
    renderPage();
    const heart = await screen.findByTestId("album-favorite");
    fireEvent.click(heart);
    expect(heart).toHaveAttribute("aria-pressed", "true");
    await waitFor(() => expect(heart).toHaveAttribute("aria-pressed", "false"));
    expect(await screen.findByTestId("queue-refusal")).toHaveTextContent(/couldn.t update favorites/i);
  });
});

describe("robustness", () => {
  it("a resync during a pending toggle does not overwrite the heart", async () => {
    // The PUT succeeds but its refetch is held; the DELETE is held too.
    let releaseRefetch: (v: AlbumTracks) => void = () => {};
    let resolveDelete: () => void = () => {};
    renderPage();
    const heart = (await screen.findAllByTestId("track-favorite"))[0];
    getAlbumTracks.mockReturnValueOnce(new Promise<AlbumTracks>((r) => (releaseRefetch = r)));
    fireEvent.click(heart); // PUT
    await waitFor(() => expect(addFavorite).toHaveBeenCalledWith("t1"));
    await waitFor(() => expect(getAlbumTracks).toHaveBeenCalledTimes(2));
    removeFavorite.mockReturnValue(new Promise<void>((r) => (resolveDelete = r)));
    fireEvent.click(heart); // DELETE, held
    expect(heart).toHaveAttribute("aria-pressed", "false");
    releaseRefetch(detail(false, true)); // stale: says favorited
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getAllByTestId("track-favorite")[0]).toHaveAttribute("aria-pressed", "false");
    getAlbumTracks.mockResolvedValue(detail(false, false));
    resolveDelete();
    await waitFor(() => expect(screen.getAllByTestId("track-favorite")[0]).toHaveAttribute("aria-pressed", "false"));
  });

  it("adopts a value that arrived during a failed toggle", async () => {
    // t1 starts favorited; unfavoriting it is held while an album-heart PUT triggers a
    // refetch that reports t1 as NOT favorited. The DELETE then fails: the heart must adopt
    // the arrived value (false), not roll back to the pre-click value (true).
    getAlbumTracks.mockResolvedValue(detail(false, true));
    let rejectDelete: (e: Error) => void = () => {};
    renderPage();
    const heart = (await screen.findAllByTestId("track-favorite"))[0];
    expect(heart).toHaveAttribute("aria-pressed", "true");
    removeFavorite.mockReturnValue(new Promise<void>((_, r) => (rejectDelete = r)));
    fireEvent.click(heart); // DELETE, held
    expect(heart).toHaveAttribute("aria-pressed", "false");
    getAlbumTracks.mockResolvedValue(detail(true, false));
    fireEvent.click(screen.getByTestId("album-favorite")); // PUT resolves, refetch arrives
    await waitFor(() => expect(getAlbumTracks).toHaveBeenCalledTimes(2));
    await new Promise((r) => setTimeout(r, 20));
    rejectDelete(new Error("boom"));
    await waitFor(() => expect(removeFavorite).toHaveBeenCalledTimes(1));
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getAllByTestId("track-favorite")[0]).toHaveAttribute("aria-pressed", "false");
  });

  it("keeps the album page when a favorites-triggered refetch fails", async () => {
    renderPage();
    const heart = (await screen.findAllByTestId("track-favorite"))[0];
    getAlbumTracks.mockRejectedValue(new Error("down"));
    fireEvent.click(heart);
    await waitFor(() => expect(getAlbumTracks).toHaveBeenCalledTimes(2));
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByTestId("album-error")).not.toBeInTheDocument();
    expect(screen.getByTestId("album-title")).toHaveTextContent("OK Computer");
    expect(screen.getAllByTestId("track-favorite")).toHaveLength(2);
  });

  it("still shows album-error when the initial load fails", async () => {
    getAlbumTracks.mockRejectedValue(new Error("down"));
    renderPage();
    expect(await screen.findByTestId("album-error")).toBeInTheDocument();
  });
});

describe("rail Favorites tab", () => {
  it("lists favorited albums and tracks, linking to their pages", async () => {
    listFavorites.mockResolvedValue([fav("track", "t2", "Paranoid Android"), fav("album", "al1", "OK Computer")]);
    renderPage();
    const links = await screen.findAllByTestId("favorite-link");
    expect(links).toHaveLength(2);
    expect(links[0]).toHaveTextContent("Paranoid Android");
    expect(links[0]).toHaveAttribute("href", "/music/favorites");
    expect(links[1]).toHaveTextContent("OK Computer");
    expect(links[1]).toHaveAttribute("href", "/music/albums/al1");
  });

  it("refetches after a heart toggle so the new favorite appears without a reload", async () => {
    listFavorites.mockResolvedValueOnce([]);
    renderPage();
    expect(await screen.findByTestId("favorites-empty")).toBeInTheDocument();

    listFavorites.mockResolvedValue([fav("track", "t1", "Airbag")]);
    fireEvent.click((await screen.findAllByTestId("track-favorite"))[0]);

    const link = await screen.findByTestId("favorite-link");
    expect(link).toHaveTextContent("Airbag");
    expect(listFavorites).toHaveBeenCalledTimes(2);
  });

  it("drops an item from the rail after it is unfavorited", async () => {
    getAlbumTracks.mockResolvedValue(detail(true, false));
    listFavorites.mockResolvedValueOnce([fav("album", "al1", "OK Computer")]);
    renderPage();
    await screen.findByTestId("favorite-link");

    listFavorites.mockResolvedValue([]);
    fireEvent.click(await screen.findByTestId("album-favorite"));
    expect(await screen.findByTestId("favorites-empty")).toBeInTheDocument();
    expect(removeFavorite).toHaveBeenCalledWith("al1");
  });
});

const favArt = (kind: "album" | "track", id: string, title: string): Favorite => ({
  ...fav(kind, id, title), hasArtwork: true, artworkVersion: "v9",
});

describe("track heart reveal", () => {
  it("hides an unfavorited track heart until hover/focus; a favorited one stays visible", async () => {
    getAlbumTracks.mockResolvedValue(detail(false, true));
    renderPage();
    const [fav1, unfav] = await screen.findAllByTestId("track-favorite");
    expect(fav1).toHaveClass("is-favorited");
    expect(unfav).not.toHaveClass("is-favorited");
    // jsdom has no hover: assert the stylesheet rules that drive it.
    const css = readFileSync(`${process.cwd()}/src/music/music.css`, "utf8");
    expect(css).toMatch(/\.track-row \.favorite-heart:not\(\.is-favorited\)\s*\{\s*opacity: 0;/);
    expect(css).toMatch(/\.track-row:has\(:focus-visible\) \.favorite-heart/);
    expect(unfav).not.toHaveAttribute("tabindex", "-1");
  });
});

describe("rail favorite rows", () => {
  it("shows artwork, 'Kind · Artist' and no right-side kind label", async () => {
    listFavorites.mockResolvedValue([favArt("album", "al1", "OK Computer"), fav("track", "t2", "Paranoid Android")]);
    renderPage();
    const links = await screen.findAllByTestId("favorite-link");
    // Tracks render first, then Albums.
    expect(within(links[0]).getByTestId("favorite-sub")).toHaveTextContent("Track · Radiohead");
    expect(within(links[0]).getByTestId("favorite-art").tagName).toBe("SPAN"); // placeholder
    const art = within(links[1]).getByTestId("favorite-art");
    expect(art).toHaveAttribute("src", expect.stringContaining("/albums/al1/artwork?v=v9"));
    expect(within(links[1]).getByTestId("favorite-sub")).toHaveTextContent("Album · Radiohead");
    expect(document.querySelector(".music-playlist-count")).toBeNull();
  });

  it("groups tracks first then albums, each in added order, under separate labels", async () => {
    listFavorites.mockResolvedValue([
      fav("album", "al2", "Kid A"),
      fav("track", "t2", "Paranoid Android"),
      fav("album", "al1", "OK Computer"),
      fav("track", "t1", "Airbag"),
    ]);
    renderPage();
    const list = await screen.findByTestId("favorites-list");
    const sections = list.querySelectorAll("section");
    expect(sections).toHaveLength(2);
    expect(sections[0]).toHaveAttribute("data-testid", "favorites-group-tracks");
    expect(sections[1]).toHaveAttribute("data-testid", "favorites-group-albums");

    expect(within(sections[0]).getByTestId("favorites-label-tracks")).toHaveTextContent("Tracks");
    expect(within(sections[1]).getByTestId("favorites-label-albums")).toHaveTextContent("Albums");

    const trackLinks = within(sections[0]).getAllByTestId("favorite-link");
    expect(trackLinks.map((l) => l.textContent)).toEqual([
      expect.stringContaining("Paranoid Android"),
      expect.stringContaining("Airbag"),
    ]);
    const albumLinks = within(sections[1]).getAllByTestId("favorite-link");
    expect(albumLinks.map((l) => l.textContent)).toEqual([
      expect.stringContaining("Kid A"),
      expect.stringContaining("OK Computer"),
    ]);
  });

  it("shows only the Tracks section when there are no favorite albums", async () => {
    listFavorites.mockResolvedValue([fav("track", "t1", "Airbag")]);
    renderPage();
    expect(await screen.findByTestId("favorites-label-tracks")).toHaveTextContent("Tracks");
    expect(screen.queryByTestId("favorites-group-albums")).toBeNull();
    expect(screen.queryByTestId("favorites-label-albums")).toBeNull();
  });

  it("shows only the Albums section when there are no favorite tracks", async () => {
    listFavorites.mockResolvedValue([fav("album", "al1", "OK Computer")]);
    renderPage();
    expect(await screen.findByTestId("favorites-label-albums")).toHaveTextContent("Albums");
    expect(screen.queryByTestId("favorites-group-tracks")).toBeNull();
    expect(screen.queryByTestId("favorites-label-tracks")).toBeNull();
  });

  it("the row heart unfavorites, removes the row and refreshes", async () => {
    listFavorites.mockResolvedValueOnce([fav("album", "al1", "OK Computer"), fav("track", "t2", "Paranoid Android")]);
    renderPage();
    await screen.findAllByTestId("favorite-link");
    listFavorites.mockResolvedValue([fav("track", "t2", "Paranoid Android")]);
    fireEvent.click(within(screen.getByTestId("favorites-group-albums")).getByTestId("favorite-remove"));
    await waitFor(() => expect(screen.getAllByTestId("favorite-link")).toHaveLength(1));
    expect(screen.queryByTestId("favorites-group-albums")).toBeNull();
    expect(removeFavorite).toHaveBeenCalledWith("al1");
    await waitFor(() => expect(listFavorites).toHaveBeenCalledTimes(2));
  });

  it("rolls the row back when the unfavorite fails", async () => {
    let reject!: (e: Error) => void;
    removeFavorite.mockReturnValue(new Promise((_, r) => (reject = r)));
    listFavorites.mockResolvedValue([fav("album", "al1", "OK Computer")]);
    renderPage();
    await screen.findByTestId("favorite-link");
    fireEvent.click(screen.getByTestId("favorite-remove"));
    // Gone at once, while the DELETE is still pending.
    expect(screen.queryByTestId("favorite-link")).toBeNull();
    expect(screen.getByTestId("favorites-empty")).toBeInTheDocument();
    reject(new Error("boom"));
    expect(await screen.findByTestId("favorite-link")).toHaveTextContent("OK Computer");
  });

  it("album page hearts follow an unfavorite made from the rail", async () => {
    getAlbumTracks.mockResolvedValue(detail(true, false));
    listFavorites.mockResolvedValueOnce([fav("album", "al1", "OK Computer")]);
    renderPage();
    const heart = await screen.findByTestId("album-favorite");
    expect(heart).toHaveAttribute("aria-pressed", "true");
    getAlbumTracks.mockResolvedValue(detail(false, false));
    listFavorites.mockResolvedValue([]);
    fireEvent.click(await screen.findByTestId("favorite-remove"));
    await waitFor(() => expect(screen.getByTestId("album-favorite")).toHaveAttribute("aria-pressed", "false"));
  });
});

// Entry ids are generated per call, so compare the queued Titles in order.
function expectQueued(expected: ReturnType<typeof entriesFromTitles>) {
  expect(playNow).toHaveBeenCalledTimes(1);
  const got = playNow.mock.calls[0][0] as typeof expected;
  expect(got.map((e) => e.title.id)).toEqual(expected.map((e) => e.title.id));
}

describe("album play", () => {
  it("queues the album's tracks with their album context", async () => {
    getAlbumTracks.mockResolvedValue({
      ...detail(false, false),
      album: { ...baseAlbum, isFavorite: false, artworkVersion: "av2" },
    });
    renderPage();
    fireEvent.click((await screen.findAllByTestId("track-play"))[0]);
    const got = playNow.mock.calls[0][0] as ReturnType<typeof entriesFromTitles>;
    expect(got.map((e) => e.title.track?.albumId)).toEqual(["al1", "al1"]);
    expect(got[0].title.track).toMatchObject({
      artistId: "ar1", artistName: "Radiohead", albumTitle: "OK Computer", albumArtworkVersion: "av2",
    });
  });
});

describe("favorite clicks", () => {
  const three = [fav("track", "t1", "Airbag"), fav("album", "al1", "OK Computer"),
    fav("track", "t2", "Paranoid Android"), fav("track", "t3", "Lucky")];

  it("a track click opens Favorite Tracks and plays from it onward", async () => {
    listFavorites.mockResolvedValue(three);
    renderPage();
    const links = await screen.findAllByTestId("favorite-link");
    fireEvent.click(links[1]); // t2 (tracks come first: t1, t2, t3, then al1)
    expect(screen.getByTestId("where")).toHaveTextContent("/music/favorites");
    const tracks = [three[2], three[3]].map(favoriteToTrack);
    expectQueued(entriesFromTitles(tracks.map((t) => trackToSummary(t))));
    expect(await screen.findByTestId("favorite-tracks-screen")).toBeInTheDocument();
    const rows = await screen.findAllByTestId("favorite-track-row");
    expect(rows.map((r) => r.getAttribute("data-track-id"))).toEqual(["t1", "t2", "t3"]);
  });

  it("queues favorite tracks with their album context", async () => {
    listFavorites.mockResolvedValue(three);
    renderPage();
    fireEvent.click((await screen.findAllByTestId("favorite-link"))[1]); // t2
    const got = playNow.mock.calls[0][0] as ReturnType<typeof entriesFromTitles>;
    expect(got.map((e) => e.title.track?.albumId)).toEqual(["al1", "al1"]);
    expect(got[0].title.track).toMatchObject({ artistId: "ar1", artistName: "Radiohead", albumTitle: "OK Computer" });
  });

  it("a row click inside Favorite Tracks plays from that row", async () => {
    listFavorites.mockResolvedValue(three);
    renderPage();
    fireEvent.click((await screen.findAllByTestId("favorite-link"))[0]);
    playNow.mockClear();
    fireEvent.click((await screen.findAllByTestId("favorite-track-play"))[1]);
    expectQueued(entriesFromTitles([three[2], three[3]].map((f) => trackToSummary(favoriteToTrack(f)))));
  });

  it("an album click still goes to the album page without queueing", async () => {
    listFavorites.mockResolvedValue(three);
    renderPage();
    const links = await screen.findAllByTestId("favorite-link");
    expect(links[3]).toHaveAttribute("href", "/music/albums/al1");
    fireEvent.click(links[3]);
    expect(screen.getByTestId("where")).toHaveTextContent("/music/albums/al1");
    expect(playNow).not.toHaveBeenCalled();
  });

  it("skips rows pending removal when queueing from a rail track click", async () => {
    listFavorites.mockResolvedValue(three);
    removeFavorite.mockReturnValue(new Promise(() => {})); // never settles
    renderPage();
    await screen.findAllByTestId("favorite-link");
    fireEvent.click(screen.getAllByTestId("favorite-remove")[1]); // t2
    fireEvent.click(screen.getAllByTestId("favorite-link")[0]); // t1
    expectQueued(entriesFromTitles([three[0], three[3]].map((f) => trackToSummary(favoriteToTrack(f)))));
  });

  it("leaves modified and non-primary clicks on a rail track to the browser", async () => {
    listFavorites.mockResolvedValue(three);
    renderPage();
    const link = (await screen.findAllByTestId("favorite-link"))[0];
    for (const init of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }]) {
      fireEvent.click(link, init);
    }
    expect(playNow).not.toHaveBeenCalled();
  });
});

describe("Favorite Tracks page (round 3)", () => {
  const two = [fav("track", "t1", "Airbag"), fav("track", "t2", "Paranoid Android")];
  const css = () => readFileSync(`${process.cwd()}/src/music/music.css`, "utf8");

  it("links back to the first music library by name", async () => {
    libs.value = { status: "ready", data: [
      { id: "lm", name: "Movies", kind: "movie", rootFolders: [] },
      { id: "lib9", name: "My Music", kind: "music", rootFolders: [] },
    ] };
    listFavorites.mockResolvedValue(two);
    renderPage();
    fireEvent.click((await screen.findAllByTestId("favorite-link"))[0]);
    const back = await screen.findByTestId("back-link");
    expect(back).toHaveTextContent("My Music");
    expect(back).toHaveAttribute("href", "/music/libraries/lib9");
  });

  it("falls back to Home while libraries load or when none is music", async () => {
    listFavorites.mockResolvedValue(two);
    renderPage();
    fireEvent.click((await screen.findAllByTestId("favorite-link"))[0]);
    const back = await screen.findByTestId("back-link");
    expect(back).toHaveTextContent("Home");
    expect(back).toHaveAttribute("href", "/");
  });

  it("marks only the now-playing row is-current", async () => {
    currentId.value = "t2";
    listFavorites.mockResolvedValue(two);
    renderPage();
    fireEvent.click((await screen.findAllByTestId("favorite-link"))[0]);
    const rows = await screen.findAllByTestId("favorite-track-row");
    expect(rows[0]).not.toHaveClass("is-current");
    expect(rows[1]).toHaveClass("is-current");
  });

  it("hides Favorite Tracks hearts until hover or keyboard focus", () => {
    expect(css()).toMatch(/\.favorite-track-row \.favorite-heart\s*\{\s*opacity: 0;/);
    expect(css()).toMatch(/\.favorite-track-row:hover \.favorite-heart/);
    expect(css()).toMatch(/\.favorite-track-row:has\(:focus-visible\) \.favorite-heart/);
  });

  it("reveals the rail heart on :hover / :focus-visible, not :focus-within", () => {
    expect(css()).toMatch(/\.music-favorite-item:has\(:focus-visible\) \.music-favorite-remove/);
    expect(css()).not.toMatch(/\.music-favorite-item:focus-within/);
  });
});

describe("Album track rows reveal controls without sticky mouse focus (round 3b)", () => {
  const css = () => readFileSync(`${process.cwd()}/src/music/music.css`, "utf8");

  it("has no .track-row:focus-within rule", () => {
    expect(css()).not.toMatch(/\.track-row:focus-within/);
  });

  it.each(["track-toggle", "favorite-heart", "track-menu-toggle"])(
    "reveals .%s on keyboard focus and on an open menu",
    (cls) => {
      expect(css()).toMatch(new RegExp(`\\.track-row:has\\(:focus-visible\\) \\.${cls}`));
      expect(css()).toMatch(new RegExp(`\\.track-row:has\\(\\[aria-expanded="true"\\]\\) \\.${cls}`));
    },
  );

  it("swaps the track number on keyboard focus and on an open menu", () => {
    expect(css()).toMatch(/\.track-row:has\(:focus-visible\) \.track-number/);
    expect(css()).toMatch(/\.track-row:has\(\[aria-expanded="true"\]\) \.track-number/);
  });
});

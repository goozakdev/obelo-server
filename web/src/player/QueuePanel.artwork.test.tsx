import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, act, waitFor } from "@testing-library/react";
import { renderWithAuth } from "../test/renderWithAuth";
import type { TitleDetail, TitleSummary, TrackSummary } from "../api/types";
import { entriesFromTitles, entryFromTitle } from "./queue/model";
import { trackToSummary } from "./queue/buildQueue";
import { useQueue, type QueueStore } from "./queue/useQueue";

// A track's queue row shows its ALBUM's cover (a Track has no title poster, so the
// poster would 404 into a monogram). Entries built with album context render it at
// once; legacy entries without it resolve the album through one getTitle per track.

const { getTitle } = vi.hoisted(() => ({ getTitle: vi.fn() }));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return { ...actual, apiClient: { ...actual.apiClient, getTitle: (...a: unknown[]) => getTitle(...a) } };
});

import QueuePanel from "./QueuePanel";

function row(id: string): TrackSummary {
  return {
    id, kind: "track", title: `Song ${id}`, discNumber: 1, trackNumber: 1, durationMs: 1000,
    needsReview: false, resumePositionMs: 0, watched: false, overview: "",
  };
}

const ctx = { artistId: "ar1", artistName: "Radiohead", albumId: "al-q", albumTitle: "OK", albumArtworkVersion: "v3" };

function movie(id: string): TitleSummary {
  return {
    id, kind: "movie", title: id, year: 0, needsReview: false, ambiguous: false,
    resumePositionMs: 0, watched: false, genres: [], artworkVersion: "m1",
  };
}

let store: QueueStore;
function Panel() {
  store = useQueue();
  return <QueuePanel queue={store} />;
}

function srcOf(titleId: string): string | null | undefined {
  return screen
    .getAllByTestId("queue-entry")
    .find((li) => li.getAttribute("data-title-id") === titleId)!
    .querySelector("img")
    ?.getAttribute("src");
}

beforeEach(() => {
  window.sessionStorage.clear();
  getTitle.mockReset();
  renderWithAuth(<Panel />, { initialEntries: ["/"] });
});

describe("QueuePanel album artwork", () => {
  it("renders the album cover for a track entry built with album context, never fetching", () => {
    act(() => {
      store.playNow(entriesFromTitles([trackToSummary(row("t-ctx"), ctx)]));
    });
    expect(srcOf("t-ctx")).toBe("/api/v1/albums/al-q/artwork?v=v3");
    expect(getTitle).not.toHaveBeenCalled();
  });

  it("resolves a legacy track entry (no track context) once via getTitle, then shows the cover", async () => {
    let resolve!: (d: TitleDetail) => void;
    getTitle.mockReturnValue(new Promise<TitleDetail>((r) => (resolve = r)));
    act(() => {
      store.playNow(entriesFromTitles([trackToSummary(row("t-legacy"))]));
    });
    // Resolving: monogram placeholder, and the title poster is never requested.
    expect(srcOf("t-legacy")).toBeUndefined();
    expect(screen.getByTestId("poster-placeholder")).toBeInTheDocument();
    await act(async () => {
      resolve({ id: "t-legacy", kind: "track", track: ctx } as unknown as TitleDetail);
    });
    await waitFor(() => expect(srcOf("t-legacy")).toBe("/api/v1/albums/al-q/artwork?v=v3"));
    expect(getTitle).toHaveBeenCalledTimes(1);
    expect(getTitle.mock.calls[0][0]).toBe("t-legacy");
  });

  it("keeps the monogram when the album cannot be resolved", async () => {
    getTitle.mockRejectedValue(new Error("boom"));
    act(() => {
      store.playNow(entriesFromTitles([trackToSummary(row("t-fail"))]));
    });
    await waitFor(() => expect(getTitle).toHaveBeenCalled());
    expect(srcOf("t-fail")).toBeUndefined();
    expect(screen.getByTestId("poster-placeholder")).toBeInTheDocument();
  });

  it("still renders the Poster for a movie entry", () => {
    act(() => {
      store.playNow([entryFromTitle(movie("mov1"))]);
    });
    expect(srcOf("mov1")).toBe("/api/v1/titles/mov1/artwork/poster?v=m1");
    expect(getTitle).not.toHaveBeenCalled();
  });

  describe("when the queue advances", () => {
    const trackA = (id: string) =>
      Promise.resolve({
        id, kind: "track",
        track: { artistId: "x", artistName: "X", albumId: "album-X", albumTitle: "X", albumArtworkVersion: "1" },
      } as unknown as TitleDetail);

    it("does not carry the previous track's album art onto a legacy track whose lookup fails", async () => {
      getTitle.mockImplementation((id: string) => (id === "pA" ? trackA(id) : Promise.reject(new Error("boom"))));
      act(() => {
        store.playNow(entriesFromTitles([trackToSummary(row("pA")), trackToSummary(row("pB"))]));
      });
      await waitFor(() => expect(srcOf("pA")).toBe("/api/v1/albums/album-X/artwork?v=1"));
      act(() => {
        store.next();
      });
      await waitFor(() => expect(getTitle).toHaveBeenCalledWith("pB"));
      await act(async () => {
        await new Promise((r) => setTimeout(r, 20));
      });
      expect(store.current!.title.id).toBe("pB");
      expect(srcOf("pB")).toBeUndefined();
      expect(screen.getAllByTestId("poster-placeholder").length).toBeGreaterThan(0);
    });

    it("shows the new track's own album, never the previous one", async () => {
      getTitle.mockImplementation((id: string) =>
        id === "pA"
          ? trackA(id)
          : Promise.resolve({
              id, kind: "track",
              track: { artistId: "y", artistName: "Y", albumId: "album-Y", albumTitle: "Y", albumArtworkVersion: "2" },
            } as unknown as TitleDetail),
      );
      act(() => {
        store.playNow(entriesFromTitles([trackToSummary(row("pA")), trackToSummary(row("pB"))]));
      });
      await waitFor(() => expect(srcOf("pA")).toBe("/api/v1/albums/album-X/artwork?v=1"));
      act(() => {
        store.next();
      });
      await waitFor(() => expect(srcOf("pB")).toBe("/api/v1/albums/album-Y/artwork?v=2"));
      expect(store.current!.title.id).toBe("pB");
    });
  });
});

import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import type { QueueStore } from "../player/queue/useQueue";
import type { TitleDetail, TrackSummary } from "../api/types";
import { entriesFromTitles } from "../player/queue/model";
import { trackToSummary } from "../player/queue/buildQueue";

// The right column's art/artist for a queue entry built from an album row
// (trackToSummary sets no `track` context): they come from the title detail.

const { getTitle } = vi.hoisted(() => ({ getTitle: vi.fn() }));

vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      getTitle: (...a: unknown[]) => getTitle(...a),
      getLyrics: () => Promise.resolve(null),
    },
  };
});
vi.mock("../player/useCoverRefresh", () => ({ useCoverRefresh: () => undefined }));

import NowPlayingPanel from "./NowPlayingPanel";

const row: TrackSummary = {
  id: "trk-nopanel", kind: "track", title: "Karma Police", discNumber: 1, trackNumber: 6,
  durationMs: 1000, needsReview: false, resumePositionMs: 0, watched: false, overview: "",
};

function queueOf(): QueueStore {
  const entries = entriesFromTitles([trackToSummary(row)]);
  return { entries, index: 0 } as unknown as QueueStore;
}

const detail = {
  id: "trk-nopanel", libraryId: "lib1", kind: "track", title: "Karma Police",
  track: { artistId: "ar1", artistName: "Radiohead", albumId: "al-np", albumArtworkVersion: "v7" },
} as unknown as TitleDetail;

function imgSrcs(): string[] {
  return Array.from(document.querySelectorAll("img")).map((i) => i.getAttribute("src") ?? "");
}

beforeEach(() => {
  getTitle.mockReset();
});

describe("NowPlayingPanel art from title detail", () => {
  it("shows the album art and artist for an entry with no track context, never the poster", async () => {
    let resolve!: (d: TitleDetail) => void;
    getTitle.mockReturnValue(new Promise<TitleDetail>((r) => (resolve = r)));
    const seen = new Set<string>();
    const obs = new MutationObserver(() => imgSrcs().forEach((s) => seen.add(s)));
    obs.observe(document.body, { subtree: true, childList: true, attributes: true });

    render(<NowPlayingPanel queue={queueOf()} />);
    expect(screen.getByTestId("now-playing-title")).toHaveTextContent("Karma Police");
    expect(screen.queryByTestId("now-playing-art")).toBeNull();
    imgSrcs().forEach((s) => seen.add(s));

    resolve(detail);
    const img = await screen.findByTestId("now-playing-art-img");
    expect(img.getAttribute("src")).toMatch(/\/albums\/al-np\/artwork\?v=v7$/);
    expect(await screen.findByTestId("now-playing-artist")).toHaveTextContent("Radiohead");
    imgSrcs().forEach((s) => seen.add(s));
    obs.disconnect();
    expect([...seen].filter((s) => s.includes("trk-nopanel"))).toEqual([]);
  });

  it("renders no art and does not crash when getTitle fails", async () => {
    getTitle.mockRejectedValue(new Error("boom"));
    render(<NowPlayingPanel queue={queueOf()} />);
    await waitFor(() => expect(getTitle).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.getByTestId("now-playing-title")).toHaveTextContent("Karma Police");
    expect(screen.queryByTestId("now-playing-art")).toBeNull();
    expect(document.querySelector("img")).toBeNull();
  });
});

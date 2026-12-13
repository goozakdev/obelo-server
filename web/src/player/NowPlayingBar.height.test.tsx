import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, act } from "@testing-library/react";
import { renderWithAuth } from "../test/renderWithAuth";
import type { PlaybackDecision, TitleDetail, TitleSummary } from "../api/types";
import { entryFromTitle } from "./queue/model";
import { saveQueue } from "./queue/persist";
import type { QueueState } from "./queue/model";

const { getTitle, startPlayback, reportProgress, endSession, getSessionMarkers } = vi.hoisted(
  () => ({
    getTitle: vi.fn(),
    startPlayback: vi.fn(),
    reportProgress: vi.fn(),
    endSession: vi.fn(),
    getSessionMarkers: vi.fn(),
  }),
);

vi.mock("./hls", () => ({ attachHls: vi.fn() }));
vi.mock("../api/client", async () => {
  const actual = await vi.importActual<typeof import("../api/client")>("../api/client");
  return {
    ...actual,
    apiClient: {
      getTitle: (...a: unknown[]) => getTitle(...a),
      startPlayback: (...a: unknown[]) => startPlayback(...a),
      reportProgress: (...a: unknown[]) => reportProgress(...a),
      endSession: (...a: unknown[]) => endSession(...a),
      getSessionMarkers: (...a: unknown[]) => getSessionMarkers(...a),
    },
  };
});

import NowPlayingBar from "./NowPlayingBar";

const VAR = "--now-playing-bar-height";
const root = document.documentElement;

let fire: () => void;
let barHeight: number;

const decision: PlaybackDecision = {
  sessionId: "sess-1",
  tier: "directPlay",
  streamUrl: "/api/v1/sessions/sess-1/stream",
  edition: { id: "e1", name: "1080p" },
  videoStream: { index: 0, codec: "h264", width: 1920, height: 1080 },
  videoStreams: [],
  audioStream: { index: 1, codec: "aac", channels: 2 },
  audioStreams: [],
  subtitles: [],
  estimatedBitrate: 6_000_000,
};

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  root.style.removeProperty(VAR);
  getTitle.mockReset().mockResolvedValue({ id: "t1", kind: "movie", title: "t1" } as Partial<TitleDetail>);
  startPlayback.mockReset().mockResolvedValue(decision);
  reportProgress.mockReset().mockResolvedValue({ titleId: "t1", resumePositionMs: 0, watched: false });
  endSession.mockReset().mockResolvedValue(undefined);
  getSessionMarkers.mockReset().mockResolvedValue([]);
  vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("probably");
  vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});

  barHeight = 69.14;
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    const h = this.classList.contains("now-playing-bar") ? barHeight : 0;
    return { height: h, width: 0, top: 0, left: 0, right: 0, bottom: h, x: 0, y: 0, toJSON() {} };
  });
  class RO {
    constructor(cb: () => void) {
      fire = cb;
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("ResizeObserver", RO);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.classList.remove("np-immersive");
  root.style.removeProperty(VAR);
  window.sessionStorage.clear();
});

function seed() {
  const t: TitleSummary = {
    id: "t1", kind: "movie", title: "t1", year: 0, needsReview: false,
    ambiguous: false, resumePositionMs: 0, watched: false, genres: [],
  };
  const state: QueueState = {
    entries: [entryFromTitle(t)], currentIndex: 0, repeat: "off", authoredOrder: null,
  };
  saveQueue(window.sessionStorage, "u1", state);
}

describe("--now-playing-bar-height tracks the rendered bar", () => {
  it("writes the measured height, skips immersive mode, re-measures after it, and clears on unmount", async () => {
    seed();
    const { unmount } = renderWithAuth(<NowPlayingBar />, { initialEntries: ["/"] });
    await screen.findByTestId("now-playing-bar");

    act(() => fire());
    expect(root.style.getPropertyValue(VAR)).toBe("69.14px");

    document.body.classList.add("np-immersive");
    barHeight = 300;
    act(() => fire());
    expect(root.style.getPropertyValue(VAR)).toBe("69.14px");

    document.body.classList.remove("np-immersive");
    await act(async () => {});
    expect(root.style.getPropertyValue(VAR)).toBe("300px");

    unmount();
    expect(root.style.getPropertyValue(VAR)).toBe("");
  });
});

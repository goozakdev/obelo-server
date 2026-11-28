import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { screen, fireEvent, act, waitFor } from "@testing-library/react";
import { renderWithAuth } from "../test/renderWithAuth";
import { ApiError } from "../api/errors";
import type { PlaybackDecision, StartupStatus, TitleSummary } from "../api/types";
import { entryFromTitle } from "./queue/model";
import { useQueue } from "./queue/useQueue";
import { STARTUP_REQUEST_TIMEOUT_MS } from "./useStartupStatus";

// The startup overlay (ADR-0073): from session-ready until the first frame, an HLS
// session polls GET /sessions/{id}/startup every 500 ms and shows "Preparing…" /
// "Transcoding NN%" / "Buffering…" over the video. The first frame (`playing`),
// a frame loaded while paused (`loadeddata`), a video `error`, a 404 / any poll failure, `failed`, a 30 s stall, or unmount stops the polling,
// and a failed poll is never an error of its own.

const { getTitle, startPlayback, reportProgress, endSession, getSessionMarkers, getStartupStatus } =
  vi.hoisted(() => ({
    getTitle: vi.fn(),
    startPlayback: vi.fn(),
    reportProgress: vi.fn(),
    endSession: vi.fn(),
    getSessionMarkers: vi.fn(),
    getStartupStatus: vi.fn(),
  }));

const { attachHls } = vi.hoisted(() => ({ attachHls: vi.fn() }));
vi.mock("./hls", () => ({ attachHls: (...a: unknown[]) => attachHls(...a) }));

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
      getStartupStatus: (...a: unknown[]) => getStartupStatus(...a),
    },
  };
});

import NowPlayingBar from "./NowPlayingBar";

const movie: TitleSummary = {
  id: "t1",
  kind: "movie",
  title: "Heat",
  year: 1995,
  needsReview: false,
  ambiguous: false,
  resumePositionMs: 0,
  watched: false,
  genres: [],
};

const decision: PlaybackDecision = {
  sessionId: "sess-1",
  tier: "transcode",
  streamUrl: "/api/v1/sessions/sess-1/index.m3u8",
  edition: { id: "e1", name: "1080p" },
  videoStream: { index: 0, codec: "h264", width: 1920, height: 1080 },
  videoStreams: [],
  audioStream: { index: 1, codec: "aac", channels: 2 },
  audioStreams: [],
  subtitles: [],
  estimatedBitrate: 6_000_000,
};

function status(state: StartupStatus["state"], progress = 0): StartupStatus {
  return { state, progress, encodedSeconds: progress * 8, targetSeconds: 8, speed: 1.5 };
}

function Harness() {
  const queue = useQueue();
  return (
    <>
      <button data-testid="do-play" onClick={() => queue.playNow([entryFromTitle(movie)])}>
        play
      </button>
      <NowPlayingBar />
    </>
  );
}

function AudioHarness({ track }: { track: TitleSummary }) {
  const queue = useQueue();
  return (
    <>
      <button data-testid="do-play-audio" onClick={() => queue.playNow([entryFromTitle(track)])}>
        play
      </button>
      <NowPlayingBar />
    </>
  );
}

async function start() {
  const view = renderWithAuth(<Harness />, { initialEntries: ["/"] });
  fireEvent.click(screen.getByTestId("do-play"));
  const video = (await screen.findByTestId("player-video")) as HTMLVideoElement;
  return { video, view };
}

/** Let the in-flight poll resolve, then advance the fake clock by `ms`. */
async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"], shouldAdvanceTime: true });
  getTitle.mockReset().mockResolvedValue({ id: "t1", kind: "movie", title: "Heat" });
  startPlayback.mockReset().mockResolvedValue(decision);
  reportProgress.mockReset().mockResolvedValue({ titleId: "t1", resumePositionMs: 0, watched: false });
  endSession.mockReset().mockResolvedValue(undefined);
  getSessionMarkers.mockReset().mockResolvedValue([]);
  getStartupStatus.mockReset().mockResolvedValue(status("pending"));
  attachHls.mockReset().mockResolvedValue({ mode: "hls.js", detach: vi.fn(), setTextTrack: vi.fn() });
  vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockImplementation((mime: string) =>
    /mp4|avc1|mp4a/.test(mime) ? "probably" : "",
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  window.sessionStorage.clear();
  window.localStorage.clear();
});

describe("NowPlayingBar — startup overlay", () => {
  it("shows an indeterminate 'Preparing…' for pending and starting", async () => {
    await start();
    const overlay = await screen.findByTestId("startup-overlay");
    expect(overlay).toHaveTextContent("Preparing…");
    expect(screen.queryByRole("progressbar")).toBeNull();

    getStartupStatus.mockResolvedValue(status("starting"));
    await advance(500);
    expect(screen.getByTestId("startup-overlay")).toHaveTextContent("Preparing…");
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("shows a determinate 'Transcoding NN%' bar for encoding", async () => {
    getStartupStatus.mockResolvedValue(status("encoding", 0.42));
    await start();
    const bar = await screen.findByRole("progressbar");
    expect(bar).toHaveAttribute("aria-valuenow", "42");
    expect(screen.getByTestId("startup-overlay")).toHaveTextContent("Transcoding 42%");
    expect(screen.getByTestId("startup-overlay-fill")).toHaveStyle({ width: "42%" });

    getStartupStatus.mockResolvedValue(status("encoding", 0.9));
    await advance(500);
    expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "90");
  });

  it("shows an indeterminate 'Buffering…' once ready but before the first frame", async () => {
    getStartupStatus.mockResolvedValue(status("ready", 1));
    await start();
    expect(await screen.findByTestId("startup-overlay")).toHaveTextContent("Buffering…");
    expect(screen.queryByRole("progressbar")).toBeNull();
  });

  it("hides the overlay on the first frame and stops polling", async () => {
    const { video } = await start();
    await screen.findByTestId("startup-overlay");
    const before = getStartupStatus.mock.calls.length;
    expect(before).toBeGreaterThan(0);

    act(() => {
      fireEvent.playing(video);
    });
    expect(screen.queryByTestId("startup-overlay")).toBeNull();

    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(before);
  });

  it("polls every 500 ms while starting", async () => {
    await start();
    await screen.findByTestId("startup-overlay");
    const before = getStartupStatus.mock.calls.length;
    await advance(1_500);
    expect(getStartupStatus).toHaveBeenCalledTimes(before + 3);
    expect(getStartupStatus).toHaveBeenLastCalledWith("sess-1", expect.any(AbortSignal));
  });

  it("stops polling on a 404 and shows no error", async () => {
    await start();
    await screen.findByTestId("startup-overlay");
    getStartupStatus.mockRejectedValue(new ApiError(404, "NOT_FOUND", "no such session"));
    await advance(500);
    const after404 = getStartupStatus.mock.calls.length;
    expect(screen.queryByTestId("startup-overlay")).toBeNull();

    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(after404);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("surfaces no error UI of its own when a poll fails", async () => {
    getStartupStatus.mockRejectedValue(new Error("network down"));
    await start();
    await advance(1_000);
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    expect(screen.queryByTestId("player-hls-error")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    // The player itself is untouched.
    expect(screen.getByTestId("player-video")).toBeInTheDocument();
  });

  it("hides the overlay and stops polling on `failed`", async () => {
    await start();
    await screen.findByTestId("startup-overlay");
    getStartupStatus.mockResolvedValue(status("failed"));
    await advance(500);
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    const n = getStartupStatus.mock.calls.length;
    await advance(3_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("stops polling after 30 s with no change in state or progress", async () => {
    await start();
    await screen.findByTestId("startup-overlay");
    await advance(29_000);
    expect(screen.getByTestId("startup-overlay")).toBeInTheDocument();
    await advance(2_000);
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    const n = getStartupStatus.mock.calls.length;
    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
  });

  it("keeps polling past 30 s while progress keeps changing", async () => {
    let p = 0;
    getStartupStatus.mockImplementation(async () => status("encoding", (p += 0.001)));
    await start();
    await screen.findByTestId("startup-overlay");
    await advance(40_000);
    expect(screen.getByTestId("startup-overlay")).toBeInTheDocument();
  });

  it("stops polling and aborts the in-flight request on unmount", async () => {
    const signals: AbortSignal[] = [];
    getStartupStatus.mockImplementation((_id: string, signal: AbortSignal) => {
      signals.push(signal);
      return new Promise(() => {}); // never resolves: a request in flight
    });
    const { view } = await start();
    await waitFor(() => expect(signals.length).toBe(1));
    expect(signals[0].aborted).toBe(false);

    view.unmount();
    expect(signals[0].aborted).toBe(true);
    const n = getStartupStatus.mock.calls.length;
    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
  });

  it("stops polling on a player error", async () => {
    attachHls.mockImplementation(
      (_v: unknown, _u: unknown, h: { onFatal: (r: string) => void }) => {
        h.onFatal("boom");
        return Promise.resolve({ mode: "hls.js", detach: vi.fn(), setTextTrack: vi.fn() });
      },
    );
    await start();
    await screen.findByTestId("player-hls-error");
    await advance(100);
    const n = getStartupStatus.mock.calls.length;
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    await advance(3_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
  });

  it("does not poll for a direct-play session (ready by definition)", async () => {
    startPlayback.mockResolvedValue({ ...decision, tier: "directPlay" });
    await start();
    await advance(2_000);
    expect(getStartupStatus).not.toHaveBeenCalled();
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
  });

  it("hides the overlay when a frame loads while paused (autoplay blocked)", async () => {
    const { video } = await start();
    await screen.findByTestId("startup-overlay");
    const before = getStartupStatus.mock.calls.length;
    Object.defineProperty(video, "paused", { configurable: true, value: true });

    act(() => {
      fireEvent.loadedData(video);
    });
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(before);
  });

  it("keeps the overlay on loadeddata while not paused, until `playing`", async () => {
    const { video } = await start();
    await screen.findByTestId("startup-overlay");
    Object.defineProperty(video, "paused", { configurable: true, value: false });

    act(() => {
      fireEvent.loadedData(video);
    });
    await advance(1_000);
    expect(screen.getByTestId("startup-overlay")).toBeInTheDocument();

    act(() => {
      fireEvent.playing(video);
    });
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
  });

  it("aborts a hung poll request after 5 s and stops polling", async () => {
    const signals: AbortSignal[] = [];
    getStartupStatus.mockImplementation((_id: string, signal: AbortSignal) => {
      signals.push(signal);
      return new Promise((_res, rej) => {
        signal.addEventListener("abort", () => rej(new DOMException("aborted", "AbortError")));
      });
    });
    await start();
    await waitFor(() => expect(signals.length).toBe(1));
    await advance(STARTUP_REQUEST_TIMEOUT_MS - 500);
    expect(signals[0].aborted).toBe(false);

    await advance(1_000);
    expect(signals[0].aborted).toBe(true);
    const n = getStartupStatus.mock.calls.length;
    await advance(5_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("stops polling on a video `error` event", async () => {
    const { video } = await start();
    await screen.findByTestId("startup-overlay");
    act(() => {
      fireEvent.error(video);
    });
    await advance(100);
    const n = getStartupStatus.mock.calls.length;
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    await advance(3_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(n);
  });

  it("does not poll for an audio session", async () => {
    const track: TitleSummary = { ...movie, id: "a1", kind: "track", title: "Song" };
    getTitle.mockResolvedValue({ id: "a1", kind: "track", title: "Song" });
    startPlayback.mockResolvedValue({ ...decision, videoStream: undefined });
    renderWithAuth(<AudioHarness track={track} />, { initialEntries: ["/"] });
    fireEvent.click(screen.getByTestId("do-play-audio"));
    await waitFor(() => expect(startPlayback).toHaveBeenCalled());
    await advance(2_000);
    expect(getStartupStatus).not.toHaveBeenCalled();
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
  });

  it("restarts polling for a re-negotiated session while the old one stays stopped", async () => {
    let lost: (() => boolean) | undefined;
    attachHls.mockImplementation(
      (_v: unknown, _u: unknown, h: { onSessionLost: () => boolean }) => {
        lost = h.onSessionLost;
        return Promise.resolve({ mode: "hls.js", detach: vi.fn(), setTextTrack: vi.fn() });
      },
    );
    const { video } = await start();
    await screen.findByTestId("startup-overlay");
    act(() => {
      fireEvent.playing(video); // sess-1 is done
    });
    expect(screen.queryByTestId("startup-overlay")).toBeNull();
    const calls1 = getStartupStatus.mock.calls.length;
    await advance(1_000);
    expect(getStartupStatus).toHaveBeenCalledTimes(calls1);

    startPlayback.mockResolvedValue({
      ...decision,
      sessionId: "sess-2",
      streamUrl: "/api/v1/sessions/sess-2/index.m3u8",
    });
    await act(async () => {
      lost?.();
    });
    await waitFor(() =>
      expect(getStartupStatus).toHaveBeenCalledWith("sess-2", expect.any(AbortSignal)),
    );
    expect(await screen.findByTestId("startup-overlay")).toBeInTheDocument();
    const sess1Calls = getStartupStatus.mock.calls.filter((c) => c[0] === "sess-1").length;
    await advance(2_000);
    expect(getStartupStatus.mock.calls.filter((c) => c[0] === "sess-1").length).toBe(sess1Calls);
    expect(getStartupStatus.mock.calls.filter((c) => c[0] === "sess-2").length).toBeGreaterThan(2);
  });
});

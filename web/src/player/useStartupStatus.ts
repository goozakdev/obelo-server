import { useEffect, useState } from "react";
import { apiClient } from "../api/client";
import type { StartupStatus } from "../api/types";

/** How often the startup endpoint is polled while a session is starting. */
export const STARTUP_POLL_MS = 500;
/** No change in state/progress for this long: stop polling and leave the outcome
 * to the player's own error handling. */
export const STARTUP_STALL_MS = 30_000;
/** Each poll request is aborted after this long, so a hung request cannot keep the
 * stall check from ever running. */
export const STARTUP_REQUEST_TIMEOUT_MS = 5_000;

/**
 * Polls `GET /api/v1/sessions/{id}/startup` (ADR-0073) every STARTUP_POLL_MS while
 * `active` (a session is negotiated and the first frame has not played). Returns the
 * latest status, or null when there is nothing to show.
 *
 * Polling stops — and the status is dropped — on: `active` going false (first frame,
 * player error, unmount), a `failed` state, any poll failure (a 404 included), or
 * a request timeout (STARTUP_REQUEST_TIMEOUT_MS), or
 * STARTUP_STALL_MS with no change. A failed poll is never a user-facing error: the
 * player owns playback errors. In-flight requests are aborted on stop.
 */
export function useStartupStatus(
  sessionId: string | null,
  active: boolean,
): StartupStatus | null {
  const [status, setStatus] = useState<StartupStatus | null>(null);

  useEffect(() => {
    if (!sessionId || !active) {
      setStatus(null);
      return;
    }
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const ctrl = new AbortController();
    let last: StartupStatus | null = null;
    let lastChangeAt = Date.now();

    const stop = () => {
      stopped = true;
      clearTimeout(timer);
      ctrl.abort();
      setStatus(null);
    };

    const poll = async () => {
      let next: StartupStatus;
      // Per-request controller: aborts on the 5s timeout or the unmount/stop abort.
      const req = new AbortController();
      const onStop = () => req.abort();
      ctrl.signal.addEventListener("abort", onStop);
      const timeout = setTimeout(() => req.abort(), STARTUP_REQUEST_TIMEOUT_MS);
      try {
        next = await apiClient.getStartupStatus(sessionId, req.signal);
      } catch {
        if (!stopped) stop();
        return;
      } finally {
        clearTimeout(timeout);
        ctrl.signal.removeEventListener("abort", onStop);
      }
      if (stopped) return;
      if (next.state === "failed") {
        stop();
        return;
      }
      if (!last || last.state !== next.state || last.progress !== next.progress) {
        lastChangeAt = Date.now();
      }
      last = next;
      setStatus(next);
      if (Date.now() - lastChangeAt >= STARTUP_STALL_MS) {
        stop();
        return;
      }
      timer = setTimeout(() => void poll(), STARTUP_POLL_MS);
    };
    void poll();

    return () => {
      stopped = true;
      clearTimeout(timer);
      ctrl.abort();
    };
  }, [sessionId, active]);

  return status;
}

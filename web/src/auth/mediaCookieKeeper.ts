// Keeps the HttpOnly media cookie alive for the lifetime of a session.
//
// Browser <img>/<video> requests authenticate only via that cookie (30-day
// MaxAge) while JSON calls use the durable bearer, so a long-lived session can
// outlive its cookie: browsing works, every image 401s. Two defences, both
// best-effort:
//   - proactive: re-issue the cookie when the last success is over a day old
//     (checked at start, hourly, and when the tab becomes visible again);
//   - reactive: an <img> under /api/v1/ that fails to load triggers one
//     refresh and a single retry of that element.

const DAY_MS = 24 * 60 * 60 * 1000;
const CHECK_INTERVAL_MS = 60 * 60 * 1000;
const ERROR_REFRESH_THROTTLE_MS = 60 * 1000;
const RETRIED_ATTR = "data-media-cookie-retried";
const API_PREFIX = "/api/v1/";

function storageKey(serverId: string | null, userId: string): string {
  return `obelo.mediaCookie.refreshedAt.${serverId ?? "unknown"}.${userId}`;
}

export function recordMediaCookieRefresh(
  storage: Storage,
  serverId: string | null,
  userId: string,
  now: number = Date.now(),
): void {
  try {
    storage.setItem(storageKey(serverId, userId), String(now));
  } catch {
    /* storage unavailable — the next check just refreshes again */
  }
}

function lastRefresh(storage: Storage, serverId: string | null, userId: string): number {
  try {
    const n = Number(storage.getItem(storageKey(serverId, userId)));
    return Number.isFinite(n) ? n : 0;
  } catch {
    return 0;
  }
}

export interface MediaCookieKeeperOptions {
  refresh: () => Promise<void>;
  serverId: string | null;
  userId: string;
  storage?: Storage;
  /** True when this session just set or refreshed the cookie itself (login,
   * instant switch): skip the immediate staleness check. */
  skipInitialCheck?: boolean;
}

function isApiImage(target: EventTarget | null): target is HTMLImageElement {
  if (!(target instanceof HTMLImageElement)) return false;
  try {
    const url = new URL(target.currentSrc || target.src, window.location.href);
    return url.origin === window.location.origin && url.pathname.startsWith(API_PREFIX);
  } catch {
    return false;
  }
}

/** Starts the keeper; returns a stop function that removes every listener/timer. */
export function startMediaCookieKeeper(opts: MediaCookieKeeperOptions): () => void {
  const storage = opts.storage ?? window.localStorage;
  let inFlight: Promise<void> | null = null;
  let lastAttempt = 0;
  let stopped = false;

  // One shared in-flight refresh; a failure is swallowed (the client's global
  // 401 handler has already run by then).
  const runRefresh = (): Promise<void> => {
    if (inFlight) return inFlight;
    lastAttempt = Date.now();
    inFlight = opts
      .refresh()
      .then(() => {
        recordMediaCookieRefresh(storage, opts.serverId, opts.userId);
      })
      .catch(() => {
        /* best-effort */
      })
      .finally(() => {
        inFlight = null;
      });
    return inFlight;
  };

  const checkStale = () => {
    if (Date.now() - lastRefresh(storage, opts.serverId, opts.userId) >= DAY_MS) {
      void runRefresh();
    }
  };

  const onImageError = (ev: Event) => {
    const img = ev.target;
    // Keyed by src: React reuses <img> elements, so a boolean would block every
    // later src; the same src failing again is a genuine failure, not retried.
    if (!isApiImage(img) || img.getAttribute(RETRIED_ATTR) === img.getAttribute("src")) return;
    img.setAttribute(RETRIED_ATTR, img.getAttribute("src") ?? "");
    const throttled = !inFlight && Date.now() - lastAttempt < ERROR_REFRESH_THROTTLE_MS;
    const ready = throttled ? Promise.resolve() : runRefresh();
    void ready.then(() => {
      if (stopped) return;
      const src = img.getAttribute("src");
      if (src) img.setAttribute("src", src);
    });
  };

  const onVisibility = () => {
    if (document.visibilityState === "visible") checkStale();
  };

  if (!opts.skipInitialCheck) checkStale();
  const timer = window.setInterval(checkStale, CHECK_INTERVAL_MS);
  document.addEventListener("visibilitychange", onVisibility);
  document.addEventListener("error", onImageError, true);

  return () => {
    stopped = true;
    window.clearInterval(timer);
    document.removeEventListener("visibilitychange", onVisibility);
    document.removeEventListener("error", onImageError, true);
  };
}

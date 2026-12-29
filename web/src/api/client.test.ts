import { describe, it, expect } from "vitest";
import { ApiClient, EVENT_TYPES } from "./client";
import { memoryTokenStore } from "./token";

describe("ApiClient.directFileDownloadUrl", () => {
  it("returns an absolute, token-bearing URL for the direct-file route", () => {
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-123") });
    const url = client.directFileDownloadUrl("file-1");
    // Absolute (so an external player can resolve it) + self-authenticating.
    expect(url).toBe(
      `${window.location.origin}/api/v1/files/file-1/download?token=tok-123`,
    );
  });

  it("URL-encodes the file id and token", () => {
    const client = new ApiClient({ tokenStore: memoryTokenStore("a b/c") });
    const url = client.directFileDownloadUrl("id/with space");
    expect(url).toContain("/files/id%2Fwith%20space/download");
    expect(url).toContain("token=a%20b%2Fc");
  });

  it("returns null when there is no token (logged out)", () => {
    const client = new ApiClient({ tokenStore: memoryTokenStore(null) });
    expect(client.directFileDownloadUrl("file-1")).toBeNull();
  });
});

describe("ApiClient.startPlayback (conditional body fields)", () => {
  const profile = {
    containers: [],
    videoCodecs: [],
    audioCodecs: [],
    maxAudioChannels: 2,
    textSubtitleFormats: [],
  };
  const constraints = { maxBitrate: 100_000_000 };

  async function captureBody(opts: Parameters<ApiClient["startPlayback"]>[1]) {
    let body: Record<string, unknown> | null = null;
    const fetchImpl = (async (_url: string, init: RequestInit) => {
      body = JSON.parse(init.body as string) as Record<string, unknown>;
      return new Response(JSON.stringify({ sessionId: "s1" }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });
    await client.startPlayback("t1", opts);
    return body!;
  }

  it("sends remuxSelectedOnly: true when set (appletv-web-parity §10)", async () => {
    const body = await captureBody({
      deviceProfile: profile,
      constraints,
      remuxSelectedOnly: true,
    });
    expect(body.remuxSelectedOnly).toBe(true);
  });

  it("omits the field when absent or false — never `false` on the wire", async () => {
    // Absent: a server without the route rejects the unknown field, so off must
    // be OMISSION.
    let body = await captureBody({ deviceProfile: profile, constraints });
    expect("remuxSelectedOnly" in body).toBe(false);
    // Explicit false: same — the server defaults the absent field to false.
    body = await captureBody({
      deviceProfile: profile,
      constraints,
      remuxSelectedOnly: false,
    });
    expect("remuxSelectedOnly" in body).toBe(false);
  });
});

describe("ApiClient.scanEntity (Targeted scan)", () => {
  it("POSTs to the entity's /scan route and normalizes the scope-tagged status", async () => {
    let captured: { url: string; method?: string } | null = null;
    const fetchImpl = (async (url: string, init: RequestInit) => {
      captured = { url, method: init.method };
      return new Response(
        JSON.stringify({ libraryId: "lib1", state: "running", scope: "The Wire" }),
        { status: 202, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });

    const status = await client.scanEntity("shows", "show/1");

    expect(captured).not.toBeNull();
    // Hits POST /{entityType}/{id}/scan with the id URL-encoded.
    expect(captured!.url).toContain("/api/v1/shows/show%2F1/scan");
    expect(captured!.method).toBe("POST");
    // The running, scope-tagged status is normalized (counts filled, scope kept).
    expect(status).toMatchObject({ state: "running", scope: "The Wire", titlesFound: 0 });
  });
});

describe("ApiClient artwork upload (multipart)", () => {
  it("POSTs a FormData image part to the role's upload route, without a JSON content-type", async () => {
    let captured: { url: string; init: RequestInit } | null = null;
    const fetchImpl = (async (url: string, init: RequestInit) => {
      captured = { url, init };
      return new Response(JSON.stringify({ id: "t1", overview: "", artwork: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });

    const file = new File([new Uint8Array([0xff, 0xd8, 0xff])], "poster.jpg", { type: "image/jpeg" });
    await client.uploadTitleArtwork("title-1", "poster", file);

    expect(captured).not.toBeNull();
    const { url, init } = captured!;
    // Hits the multipart upload route with the role in the query.
    expect(url).toContain("/api/v1/titles/title-1/artworkUpload?role=poster");
    expect(init.method).toBe("POST");
    // The body is passed through as FormData carrying the image part — NOT JSON.
    expect(init.body).toBeInstanceOf(FormData);
    expect((init.body as FormData).get("image")).toBe(file);
    const headers = new Headers(init.headers);
    // The browser sets the multipart Content-Type/boundary; we must not force JSON.
    expect(headers.get("Content-Type")).not.toBe("application/json");
    expect(headers.get("Authorization")).toBe("Bearer tok-1");
  });
});

describe("ApiClient plugin package install", () => {
  it("POSTs exactly one `package` multipart part", async () => {
    let captured: { url: string; init: RequestInit } | null = null;
    const fetchImpl = (async (url: string, init: RequestInit) => {
      captured = { url, init };
      return new Response(JSON.stringify({ plugins: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });

    const pkg = new File([new Uint8Array([80, 75, 3, 4])], "p-1.0.0.zip", { type: "application/zip" });
    await client.installPlugin(pkg);

    const { url, init } = captured!;
    expect(url).toContain("/api/v1/settings/plugins");
    expect(init.method).toBe("POST");
    const form = init.body as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect([...form.keys()]).toEqual(["package"]);
    expect(form.get("package")).toBe(pkg);
  });

  it("POSTs only the url for an install from a URL", async () => {
    let body: unknown = null;
    const fetchImpl = (async (_url: string, init: RequestInit) => {
      body = JSON.parse(init.body as string);
      return new Response(JSON.stringify({ plugins: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });

    await client.installPluginFromURL({ url: "https://example.com/p-1.0.0.zip" });

    expect(body).toEqual({ url: "https://example.com/p-1.0.0.zip" });
  });
});

describe("ApiClient Tailnet remote access (ADR-0043)", () => {
  // One response shape for all five routes, so the only thing worth pinning here
  // is that each verb is the right method on the right path — a screen that
  // POSTed disconnect at the forget route would wipe an identity the operator
  // meant to keep, and nothing in the payload would show it.
  function capturing() {
    const calls: { url: string; method?: string; body?: string }[] = [];
    const fetchImpl = (async (url: string, init: RequestInit) => {
      calls.push({ url, method: init.method, body: init.body as string });
      return new Response(
        JSON.stringify({
          enabled: true,
          hostname: "obelo",
          controlURL: "",
          httpsEnabled: false,
          status: { state: "needsLogin", keyExpiry: null, loginURL: "https://login.test/a/1" },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;
    return {
      calls,
      client: new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl }),
    };
  }

  it("GETs the settings and carries the live status through", async () => {
    const { calls, client } = capturing();
    const v = await client.getTailnet();
    expect(calls[0].url).toContain("/api/v1/settings/tailscale");
    expect(calls[0].method).toBe("GET");
    // keyExpiry null is "no expiry", not a missing field — it must survive.
    expect(v.status).toMatchObject({ state: "needsLogin", keyExpiry: null });
    expect(v.status.loginURL).toBe("https://login.test/a/1");
  });

  it("PUTs a partial settings update (omitted = unchanged)", async () => {
    const { calls, client } = capturing();
    await client.updateTailnet({ hostname: "cinema" });
    expect(calls[0].url).toContain("/api/v1/settings/tailscale");
    expect(calls[0].method).toBe("PUT");
    expect(JSON.parse(calls[0].body!)).toEqual({ hostname: "cinema" });
  });

  it("POSTs each verb at its own route", async () => {
    const { calls, client } = capturing();
    await client.connectTailnet();
    await client.disconnectTailnet();
    await client.forgetTailnet();
    expect(calls.map((c) => c.method)).toEqual(["POST", "POST", "POST"]);
    expect(calls[0].url).toContain("/api/v1/settings/tailscale/connect");
    expect(calls[1].url).toContain("/api/v1/settings/tailscale/disconnect");
    expect(calls[2].url).toContain("/api/v1/settings/tailscale/forget");
  });
});

describe("EVENT_TYPES", () => {
  it("registers tailscaleState, or the Tailnet nudge never reaches the browser", () => {
    // EventSource only delivers events whose NAME has a registered listener, so
    // an unregistered type is not a missing feature — it is a silent one: the
    // admin screen would sit on a stale state forever and the login link would
    // only ever appear on a manual reload.
    expect(EVENT_TYPES).toContain("tailscaleState");
  });
});

describe("ApiClient file matcher (ADR-0044)", () => {
  function stub(payload: unknown) {
    const calls: { url: string; init: RequestInit }[] = [];
    const fetchImpl = (async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      return new Response(JSON.stringify(payload), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    return { calls, client: new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl }) };
  }

  it("omits ?group entirely on the cheap first load", async () => {
    // Opening a ten-season Show must cost ONE round-trip, not ten: the group
    // parameter names the single group whose provider records are fetched.
    const { calls, client } = stub({ containerId: "s1" });
    await client.getShowMatcher("s1");
    expect(calls[0].url).toBe("/api/v1/shows/s1/matcher");
  });

  it("names one group on expand", async () => {
    const { calls, client } = stub({ containerId: "s1" });
    await client.getShowMatcher("s1", 4);
    expect(calls[0].url).toBe("/api/v1/shows/s1/matcher?group=4");
  });

  it("sends the whole arrangement as a PUT body", async () => {
    const { calls, client } = stub({ containerId: "s1", applied: { rearranged: 1 } });
    const doc = await client.applyShowMatcher("s1", {
      files: [{ path: "/tv/a.mkv", state: "placed", placements: [{ group: 4, slot: 1, ordinal: 1 }] }],
    });
    expect(calls[0].init.method).toBe("PUT");
    expect(JSON.parse(calls[0].init.body as string)).toEqual({
      files: [{ path: "/tv/a.mkv", state: "placed", placements: [{ group: 4, slot: 1, ordinal: 1 }] }],
    });
    // The answer is the RE-READ document plus `applied`, normalized.
    expect(doc.applied).toEqual({ rearranged: 1, displaced: [], deferred: [] });
  });

  it("asks another series for its slots by external id", async () => {
    const { calls, client } = stub({ externalId: "tmdb:5", groups: [{ number: 1, slotCount: 5 }] });
    const res = await client.listSeriesSlots("s1", "tmdb:5", 1);
    expect(calls[0].url).toBe("/api/v1/shows/s1/seriesSeasons?externalId=tmdb%3A5&group=1");
    expect(res.groups).toEqual([{ number: 1, slotCount: 5 }]);
    expect(res.slots).toEqual([]);
  });
});

describe("ApiClient Needs-Fixing show rows (file-matcher/07)", () => {
  function stub(payload: unknown) {
    const calls: { url: string; init: RequestInit }[] = [];
    const fetchImpl = (async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      return new Response(JSON.stringify(payload), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    return { calls, client: new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl }) };
  }

  it("fills a show-problems entry's holes so a row can add its counts", async () => {
    // Absent means ZERO here, not "unknown": a Show with nothing unsettled is simply
    // not in the list, so every field the server omitted is a real zero.
    const { calls, client } = stub({ shows: [{ showId: "sh1", title: "Batman", unassigned: 3 }] });
    const shows = await client.listShowProblems("lib1");
    expect(calls[0].url).toBe("/api/v1/libraries/lib1/show-problems");
    expect(shows).toEqual([
      {
        showId: "sh1",
        title: "Batman",
        year: 0,
        path: "",
        unassigned: 3,
        unidentified: 0,
        unmatchedPaths: [],
        orphaned: 0,
        orphanedPath: "",
        unreadablePaths: [],
      },
    ]);
  });

  it("answers an empty list for a Library with no Shows", async () => {
    const { client } = stub({});
    expect(await client.listShowProblems("lib1")).toEqual([]);
  });

  it("dismisses a Show's flagged Episodes in ONE call", async () => {
    // A collapsed row stands for the whole set it counted; N calls could
    // half-succeed and leave a count the Admin has no way to explain.
    const { calls, client } = stub({});
    await client.reviewShowEpisodes("sh 1");
    expect(calls[0].url).toBe("/api/v1/shows/sh%201/reviewEpisodes");
    expect(calls[0].init.method).toBe("POST");
  });
});

describe("ApiClient enrichment search narrowing (needs-fixing/06)", () => {
  function stub() {
    const urls: string[] = [];
    const fetchImpl = (async (url: string) => {
      urls.push(url);
      return new Response(JSON.stringify({ candidates: [] }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    return { urls, client: new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl }) };
  }

  it("sends artist and release as narrowing params for a music search", async () => {
    const { urls, client } = stub();
    await client.searchEnrichmentCandidates("t1", "(I Could Only) Whisper Your Name", {
      artist: "Harry Connick, Jr.",
      release: "She",
      page: 0,
    });
    const url = new URL(urls[0], "http://x");
    expect(url.pathname).toBe("/api/v1/titles/t1/enrichmentCandidates");
    expect(url.searchParams.get("q")).toBe("(I Could Only) Whisper Your Name");
    expect(url.searchParams.get("artist")).toBe("Harry Connick, Jr.");
    expect(url.searchParams.get("release")).toBe("She");
    // Page 0 is the default, so it stays out of the URL.
    expect(url.searchParams.has("page")).toBe(false);
  });

  it("omits a blank artist/release, so the common URL is byte-for-byte unchanged", async () => {
    // A video search sends neither, and a music search the Admin widened by clearing
    // a box must send neither too — otherwise "blank widens" would narrow to "".
    const { urls, client } = stub();
    await client.searchEnrichmentCandidates("t1", "Arrival", { artist: "  ", release: "", page: 0 });
    expect(urls[0]).toBe("/api/v1/titles/t1/enrichmentCandidates?q=Arrival");
  });
});

// ADR-0051's client method — the app's FIRST call to POST /libraries/{id}/enrich.
// Until this shipped, nothing in web/src invoked the endpoint at all, so the only
// way an Admin could cause an enrichment pass was to scan, which fires the one
// mode that cannot see a settled row.
describe("ApiClient.enrichLibrary", () => {
  async function captureRequest(
    opts: Parameters<ApiClient["enrichLibrary"]>[1],
    body: Record<string, unknown> = {},
  ) {
    let url = "";
    let method = "";
    const fetchImpl = (async (u: string, init: RequestInit) => {
      url = u;
      method = init.method ?? "GET";
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });
    const res = await client.enrichLibrary("lib 1", opts);
    return { url, method, res };
  }

  it("POSTs ?mode=recheck for the recheck pass", async () => {
    const { url, method } = await captureRequest({ mode: "recheck" });
    expect(method).toBe("POST");
    expect(url).toContain("/libraries/lib%201/enrich?mode=recheck");
  });

  it("sends no mode for the default only-new pass", async () => {
    expect((await captureRequest({})).url).toMatch(/\/libraries\/lib%201\/enrich$/);
    expect((await captureRequest({ mode: "new" })).url).toMatch(/\/enrich$/);
  });

  it("passes 'full' through, since the endpoint still has three modes", async () => {
    expect((await captureRequest({ mode: "full" })).url).toContain("?mode=full");
  });

  it("resolves with the started-ack, not a summary — a pass is started, never awaited", async () => {
    // ADR-0051's amendment. The POST returns 202 as soon as the pass is queued; the
    // counts arrive later, on the SSE stream. A client that waited here is what let
    // a page reload kill a fifteen-minute pass.
    const { res } = await captureRequest(
      { mode: "recheck" },
      { libraryId: "lib1", state: "running", mode: "recheck", startedAt: "2026-09-01T12:00:00Z", started: true },
    );
    expect(res).toEqual({
      libraryId: "lib1",
      running: true,
      mode: "recheck",
      startedAt: "2026-09-01T12:00:00Z",
      started: true,
      progress: undefined,
      lastPass: undefined,
    });
  });

  it("reports started=false when a pass was ALREADY running, which is not an error", async () => {
    const { res } = await captureRequest(
      { mode: "recheck" },
      { libraryId: "lib1", state: "running", mode: "recheck" },
    );
    expect(res.running).toBe(true);
    expect(res.started).toBe(false);
  });
});

describe("ApiClient.getEnrichPassState", () => {
  async function readStatus(body: Record<string, unknown>) {
    let url = "";
    let method = "";
    const fetchImpl = (async (u: string, init: RequestInit) => {
      url = u;
      method = init.method ?? "GET";
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl });
    return { get: () => ({ url, method }), res: await client.getEnrichPassState("lib 1") };
  }

  it("GETs the same path the POST starts a pass on", async () => {
    const { get } = await readStatus({ libraryId: "lib1", state: "idle" });
    expect(get().method).toBe("GET");
    expect(get().url).toMatch(/\/libraries\/lib%201\/enrich$/);
  });

  it("reads an idle library as not running", async () => {
    const { res } = await readStatus({ libraryId: "lib1", state: "idle" });
    expect(res.running).toBe(false);
    expect(res.lastPass).toBeUndefined();
  });

  it("carries a running pass's progress, so a reloaded page can rejoin it", async () => {
    const { res } = await readStatus({
      libraryId: "lib1",
      state: "running",
      mode: "recheck",
      progress: { total: 722, done: 13 },
    });
    expect(res.running).toBe(true);
    expect(res.mode).toBe("recheck");
    // The omitted counts fill in, exactly as they do for a summary.
    expect(res.progress).toEqual({
      total: 722,
      done: 13,
      matched: 0,
      unmatched: 0,
      failed: 0,
      disabled: 0,
      retrying: 0,
    });
  });

  it("normalizes lastPass's omitted counts to 0, never undefined", async () => {
    // "0 now matched" is the most important sentence the button can print
    // (ADR-0051) — it must never render as "undefined now matched".
    const { res } = await readStatus({
      libraryId: "lib1",
      state: "idle",
      lastPass: { libraryId: "lib1", total: 3, mode: "recheck", finishedAt: "2026-09-01T12:05:00Z" },
    });
    expect(res.lastPass).toEqual({
      libraryId: "lib1",
      total: 3,
      matched: 0,
      unmatched: 0,
      failed: 0,
      disabled: 0,
      retrying: 0,
      mode: "recheck",
      finishedAt: "2026-09-01T12:05:00Z",
    });
  });
});

describe("ApiClient.markLyricsWrong", () => {
  const shown = { kind: "plain", source: "fetched", id: "answer-2", lines: [], text: "Now shown" };

  function clientAnswering(status: number, payload: unknown) {
    const calls: { url: string; method?: string; body: unknown }[] = [];
    const fetchImpl = (async (url: string, init: RequestInit) => {
      calls.push({ url, method: init.method, body: JSON.parse(init.body as string) });
      return new Response(JSON.stringify(payload), {
        status,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    return { client: new ApiClient({ tokenStore: memoryTokenStore("tok-1"), fetchImpl }), calls };
  }

  it("names the answer it was pressed on and returns what the Track shows after", async () => {
    const { client, calls } = clientAnswering(200, { lyrics: shown });
    await expect(client.markLyricsWrong("t1", "answer-1")).resolves.toEqual(shown);
    expect(calls).toEqual([
      { url: "/api/v1/titles/t1/lyrics/wrong", method: "POST", body: { id: "answer-1" } },
    ]);
  });

  it("returns what the Track shows now when the server rejected nothing (409)", async () => {
    const { client } = clientAnswering(409, {
      error: { code: "LYRICS_CHANGED", message: "changed", details: { lyrics: shown } },
    });
    await expect(client.markLyricsWrong("t1", "answer-1")).resolves.toEqual(shown);

    const none = clientAnswering(409, {
      error: { code: "NO_FETCHED_LYRICS", message: "local", details: { lyrics: null } },
    });
    await expect(none.client.markLyricsWrong("t1", "answer-1")).resolves.toBeNull();
  });

  it("still throws any other refusal", async () => {
    const { client } = clientAnswering(403, { error: { code: "FORBIDDEN", message: "no" } });
    await expect(client.markLyricsWrong("t1", "answer-1")).rejects.toMatchObject({ status: 403 });
  });
});

describe("ApiClient.getStartupStatus", () => {
  it("GETs the session's startup endpoint with the id encoded", async () => {
    const seen: string[] = [];
    const body = { state: "encoding", progress: 0.5, encodedSeconds: 4, targetSeconds: 8, speed: 2 };
    const fetchImpl = (async (url: string, init: RequestInit) => {
      seen.push(`${(init.method ?? "GET").toUpperCase()} ${url}`);
      return new Response(JSON.stringify(body), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ fetchImpl, tokenStore: memoryTokenStore("tok") });
    await expect(client.getStartupStatus("s/1")).resolves.toEqual(body);
    expect(seen).toEqual(["GET /api/v1/sessions/s%2F1/startup"]);
  });

  it("rejects with the 404 ApiError for an unknown session", async () => {
    const fetchImpl = (async () =>
      new Response(JSON.stringify({ error: { code: "NOT_FOUND", message: "gone" } }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      })) as unknown as typeof fetch;
    const client = new ApiClient({ fetchImpl, tokenStore: memoryTokenStore("tok") });
    await expect(client.getStartupStatus("s1")).rejects.toMatchObject({ status: 404 });
  });
});

describe("ApiClient artwork pick (the typed flag)", () => {
  async function captureBody(
    call: (client: ApiClient) => Promise<unknown>,
  ): Promise<Record<string, unknown>> {
    let body: Record<string, unknown> = {};
    const fetchImpl = (async (_url: string, init: RequestInit) => {
      body = JSON.parse(init.body as string);
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    }) as unknown as typeof fetch;
    const client = new ApiClient({ tokenStore: memoryTokenStore("t"), fetchImpl });
    await call(client).catch(() => undefined);
    return body;
  }

  it("sends no typed flag for a picked candidate", async () => {
    const t = await captureBody((c) => c.pickTitleArtwork("t1", "poster", "https://p/a.jpg"));
    expect(t).toEqual({ role: "poster", url: "https://p/a.jpg" });
    const e = await captureBody((c) => c.pickEntityArtwork("shows", "s1", "poster", "https://p/a.jpg"));
    expect(e).toEqual({ role: "poster", url: "https://p/a.jpg" });
  });

  it("sends typed: true only when the caller declares a hand-typed URL", async () => {
    const t = await captureBody((c) =>
      c.pickTitleArtwork("t1", "poster", "http://nas/a.jpg", undefined, true),
    );
    expect(t).toEqual({ role: "poster", url: "http://nas/a.jpg", typed: true });
    const e = await captureBody((c) =>
      c.pickEntityArtwork("shows", "s1", "poster", "http://nas/a.jpg", undefined, true),
    );
    expect(e).toEqual({ role: "poster", url: "http://nas/a.jpg", typed: true });
  });
});

describe("ApiClient.browseDirectories", () => {
  it("omits query params when options are absent so the server defaults to Home", async () => {
    let capturedUrl = "";
    const fetchImpl = (async (url: string) => {
      capturedUrl = url;
      return new Response(
        JSON.stringify({
          path: "/home/operator",
          parent: "/home",
          roots: [
            { label: "Home", path: "/home/operator" },
            { label: "/", path: "/" },
          ],
          directories: [{ name: "Media", path: "/home/operator/Media", readable: true }],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const client = new ApiClient({ tokenStore: memoryTokenStore("tok"), fetchImpl });
    const res = await client.browseDirectories();

    expect(capturedUrl).toBe("/api/v1/filesystem/directories");
    expect(res).toEqual({
      path: "/home/operator",
      parent: "/home",
      roots: [
        { label: "Home", path: "/home/operator" },
        { label: "/", path: "/" },
      ],
      directories: [{ name: "Media", path: "/home/operator/Media", readable: true }],
    });
  });

  it("sends ?path= when path is empty string (Windows virtual drives list)", async () => {
    let capturedUrl = "";
    const fetchImpl = (async (url: string) => {
      capturedUrl = url;
      return new Response(
        JSON.stringify({
          path: "",
          roots: [{ label: "C:\\", path: "C:\\" }],
          directories: [{ name: "C:\\", path: "C:\\", readable: true }],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const client = new ApiClient({ tokenStore: memoryTokenStore("tok"), fetchImpl });
    const res = await client.browseDirectories({ path: "" });

    expect(capturedUrl).toBe("/api/v1/filesystem/directories?path=");
    expect(res.path).toBe("");
    expect(res.parent).toBeUndefined();
  });

  it("encodes path and showHidden=true and preserves empty-string parent on Windows drive roots", async () => {
    let capturedUrl = "";
    const fetchImpl = (async (url: string) => {
      capturedUrl = url;
      return new Response(
        JSON.stringify({
          path: "C:\\",
          parent: "",
          roots: [{ label: "C:\\", path: "C:\\" }],
          directories: null,
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const client = new ApiClient({ tokenStore: memoryTokenStore("tok"), fetchImpl });
    const res = await client.browseDirectories({ path: "C:\\", showHidden: true });

    expect(capturedUrl).toBe("/api/v1/filesystem/directories?path=C%3A%5C&showHidden=true");
    expect(res.parent).toBe("");
    expect(res.directories).toEqual([]);
  });
});

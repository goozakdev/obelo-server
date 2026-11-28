# Transcode startup status is a polled session read, not an SSE event

`GET /api/v1/sessions/{id}/startup` reports how far a session's ffmpeg job is from having something playable, so a player can show a status and a progress bar instead of a blank screen while a transcode starts. It returns `{ "state": "pending|starting|encoding|ready|failed", "progress": 0..1, "encodedSeconds", "targetSeconds", "speed" }`. It lives on the authenticated session subtree (bearer or media cookie), owner-only, with the same 404 as `/sessions/{id}/markers`. It is not reachable with a stream token, and it never creates a runtime or launches ffmpeg.

- **pending** — the HLS runtime exists but ffmpeg has not launched (it launches on the first playlist or segment request).
- **starting** — launched, no `-progress` line yet.
- **encoding** — progress lines are arriving. `progress` is the job's output time ÷ `targetSeconds`, clamped to 0..1.
- **ready** — the first 2 segments from the job's current start index exist on disk (and, for fMP4, the init segment). `targetSeconds` is the media time of those segments: 8 s at 4 s segments, less near the end of the file. Direct play has no runtime and is always ready.
- **failed** — the job exited before ready.

A seek-realign relaunch replaces the job and start index, so the status returns to **starting** with new targets. Remux runtimes report the same states.

Progress comes from ffmpeg itself: every job is launched with `-progress pipe:1 -nostats`, and stdout (unused, since every output is a file) is parsed live for `out_time_us` and `speed`. The stderr tail is unchanged.

Clients poll about every 500 ms from negotiate until the first frame (web `playing`, mpv `playback-restart`), then stop.

## Why
The blank screen is the segment-0 GET blocking for up to 15 s while ffmpeg warms up; the client has nothing to show because the playlist itself is served instantly. The signal needed is small, per session and only wanted for a few seconds.

## Considered and rejected
- **An SSE event** — the event stream has no per-user audience to address a single viewer's session, a dropped connection loses exactly the startup window, and [ADR-0016](./0016-sse-for-realtime-updates.md) already requires every state to be pollable; a poll is the contract anyway.
- **A route under the stream-token subtree** — a stream token is a media credential for a television; the status is an account-level read and needs no such reach.
- **Speeding up the start** — a separate problem; this only makes the wait visible.

# The Playback ceiling governs negotiated streaming only; file downloads are exempt

A User's Playback ceiling (`MaxResolution`, `MaxBitrate`, `MaxStreams`; [ADR-0054](./0054-a-linked-server-is-a-user-with-the-remote-role.md) §2) is applied in exactly one place: playback negotiation, which clamps it into the session's Constraints so a too-large File is transcoded down instead of refused. `GET /files/{id}/download` does not read it. A download serves the File's original bytes, whatever their resolution or bitrate, and a Playback ceiling neither hides nor degrades it.

A download still obeys everything that decides whether a Title is *visible*: the Library grant and the Rating ceiling (an Episode's effective rating being the stricter of its own and its Show's). A File the caller may not see is the same hide-existence 404 as an unknown id.

## Why
The Playback ceiling is a governor on what this Server spends and streams in real time: transcode CPU, bandwidth on a live session, concurrent sessions. A download is none of those. It is a single sequential read of a file on disk, with no session, no encoder and no slot, so there is nothing for the ceiling to protect. Clamping it would mean refusing the original, and an original that cannot be downloaded cannot be offered at a lower quality either, since a download never transcodes.

The ceiling has never been a visibility control ([ADR-0054](./0054-a-linked-server-is-a-user-with-the-remote-role.md): it never hides a Title). Whoever may see a File may fetch its bytes; the Admin controls who may see it with Library grants and the Rating ceiling, not with a bitrate figure.

## Considered and rejected
- **A hide-existence 404 for a File above the ceiling** — it would make the Playback ceiling a second, resolution-shaped visibility rule beside the Library and Rating ones, and a Title would 404 on download while playing fine one tier down.
- **Transcoding the download down** — a download has no encoder; adding one is a new feature, not an enforcement gap.

## Consequences
A `remote` User whose Playback ceiling is 1080p can download the original 4K File of a Title it may see. An Admin who does not want a linked Server to hold originals withholds the Library grant, or does not share the Library.

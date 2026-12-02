# Releasing

Push a tag starting with `v`:

```
git tag v0.2.0 && git push origin v0.2.0
```

`.github/workflows/release.yml` then builds `linux/amd64`, `linux/arm64` and
`darwin/arm64` archives (`obelo_<version>_<os>_<arch>.tar.gz`, holding `obelo`,
`LICENSE`, `README.md`) and a `windows/amd64` zip (see below), writes `SHA256SUMS`
over all of them, and creates a GitHub Release with generated notes. The version is
the tag without the leading `v`, stamped into `internal/server.Version` (so
`GET /server` and the User-Agent report it). ffmpeg is not bundled in the Linux and
macOS archives. Binaries carry the `tailscale` build tag.

The release job `needs` the `check` job, which calls `.github/workflows/check.yml`
(`workflow_call`): if the test gate fails, nothing is built or published.

A manual run (Actions, "release", Run workflow) builds the archives as a workflow
artifact, versioned `0.0.0-dev`, and publishes nothing.

Locally: `scripts/package-release.sh 0.2.0 linux amd64 dist` (needs Go, Node and `npm ci`
in `web/`).

## Windows zip and bundled ffmpeg

`obelo_<version>_windows_amd64.zip` holds one top folder with `obelo.exe`, `LICENSE`,
`README.md`, `ffmpeg.exe`, `ffprobe.exe`, `FFMPEG-LICENSE.txt` and `FFMPEG-SOURCE.txt`.
At startup on Windows `obelo.exe` prepends its own directory to `PATH` when `ffmpeg.exe`
sits beside it (`cmd/obelo/bundledtools_windows.go`), so the bundled copy is used.

The ffmpeg is the unmodified BtbN win64 GPL build (n9.0.2), so the zip ships FFmpeg's GPL
text and `FFMPEG-SOURCE.txt`, which points at the FFmpeg and BtbN build-script commits. The
workflow downloads it from the project release `ci-ffmpeg-n9.0.2-win64` (pinned by URL and
sha256 in `release.yml`; `windows.yml` uses the same mirror), which also carries the
FFmpeg and BtbN source tarballs. To bump ffmpeg, publish a new mirror release with the new
binary zip plus both source tarballs, then update the URL and sha256 in both workflows and
the version, commits and mirror tag written into `FFMPEG-SOURCE.txt` by `scripts/package-release.sh`. Locally, set `PACKAGE_FFMPEG_ZIP` to the zip:
`PACKAGE_FFMPEG_ZIP=ffmpeg.zip scripts/package-release.sh 0.2.0 windows amd64 dist`.

The Windows binary is not Authenticode-signed, so SmartScreen warns on first run.

## Secrets (repository Actions secrets)

All optional; the build succeeds with none of them set. Their effect is described in
the header of the `Makefile`.

| Secret | If unset |
|---|---|
| `OBELO_RELEASE_SIGNING_KEY` | Bundled plugins ship unsigned |
| `OBELO_RELEASE_PUBLIC_KEY` | No signing public key compiled in; signature guard is a no-op |
| `OBELO_BOOTSTRAP_TMDB_KEY`, `OBELO_BOOTSTRAP_FANART_KEY` | No default metadata keys (users bring their own) |
| `OBELO_BOOTSTRAP_ENVELOPE_URL` | No envelope fetched (cannot be combined with the two keys above) |
| `OBELO_APP_ENC_KEY` | No rotation key compiled in |
| `OBELO_ROTATION_URL` | No default rotation endpoint |

Unset secrets arrive as empty strings, which the Makefile treats as unset.

These values are not passed with `-ldflags -X` (Go records that string in the binary, so
`go version -m` would print it). `make go-build` writes them through
`internal/buildvalues/cmd/genbuildvalues` into gitignored `zz_buildvalues_gen.go` files as
XOR-masked bytes, builds, and deletes the files whether or not the build succeeded. Only
`server.Version` is still a `-X` value.

`OBELO_RELEASE_SIGNING_KEY` and `OBELO_RELEASE_PUBLIC_KEY` must be set together. A
public key without the private key fails the build (the signature guard finds unsigned
plugins); the private key alone signs plugins but compiles no key in.

## macOS signing and notarization

`scripts/sign-darwin.sh` signs the `darwin/arm64` binary with rcodesign (hardened
runtime, secure timestamp) and notarizes it. rcodesign 0.29.0 is downloaded in the
workflow, pinned by URL and sha256. The five secrets are all-or-none: none set means an
unsigned darwin build (still succeeds); some set fails the build and names the missing
ones.

| Secret | How to produce it |
|---|---|
| `OBELO_APPLE_P12_BASE64` | Export your "Developer ID Application" certificate and key from Keychain Access as a `.p12`, then `base64 -i cert.p12 \| pbcopy` |
| `OBELO_APPLE_P12_PASSWORD` | The password you chose at export |
| `OBELO_APPLE_API_KEY_P8_BASE64` | App Store Connect, Users and Access, Integrations, create an API key; download the `.p8` once, then `base64 -i AuthKey_XXXX.p8 \| pbcopy` |
| `OBELO_APPLE_API_KEY_ID` | The key's ID shown beside it |
| `OBELO_APPLE_API_ISSUER_ID` | The issuer ID at the top of that page |

A bare binary cannot be stapled, so a notarized build needs internet access the first
time it is launched. Users of an unsigned darwin build must clear the quarantine flag:
`xattr -d com.apple.quarantine obelo`.

Test-only: `OBELO_APPLE_SKIP_NOTARIZE=1` signs but skips the Apple submission.

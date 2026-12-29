# Releasing

Push a tag starting with `v`:

```sh
git tag v0.2.0 && git push origin v0.2.0
```

`.github/workflows/release.yml` runs the CI gate, builds the cross-platform
archives, packages native installers on their target runners in parallel,
computes a unified `SHA256SUMS`, creates a GitHub Release with generated notes,
updates `goozakdev/homebrew-tap`, and builds, verifies, and pushes the
multi-arch (`linux/amd64` + `linux/arm64`) Docker image to
`ghcr.io/goozakdev/obelo-server`.

The version is the tag without the leading `v`, stamped into
`internal/server.Version` (so `GET /api/v1/server` and the User-Agent report
it). All release binaries carry the `tailscale` build tag.

## Workflow pipeline (`release.yml`)

```text
check (workflow_call: check.yml)
  └─▶ build-archives (ubuntu-latest)
        ├─▶ package-linux   (ubuntu-latest)   ──┐
        ├─▶ package-windows (windows-latest)  ──┼─▶ publish (ubuntu-latest)
        └─▶ package-macos   (macos-15)        ──┘     ├─▶ update-homebrew-tap (ubuntu-latest, tags only)
                                                      └─▶ build-docker (ubuntu-latest + ubuntu-24.04-arm)
                                                            └─▶ publish-docker (ubuntu-latest, tags only)
```

Workflow permissions default to `contents: read`; only `publish` requests
`contents: write` and only `build-docker` / `publish-docker` request
`packages: write`.

- **`check`** — calls `.github/workflows/check.yml` (`workflow_call`). If the
  test gate fails, nothing is built or published.
- **`build-archives`** (`ubuntu-latest`) — builds the web bundle and bundled
  plugins once, then runs `scripts/package-release.sh` for `linux/amd64`,
  `linux/arm64`, `darwin/arm64`, `darwin/amd64`, `windows/amd64`, and
  `windows/arm64`. Downloads pinned `rcodesign` 0.29.0 and the mirrored
  Windows (`win64` + `winarm64`) and macOS (`arm64` + `amd64`) FFmpeg bundles,
  verifies every download's SHA-256, and uploads the 6 archives as the
  `archives` artifact.
- **`package-linux`** (`ubuntu-latest`) — downloads the Linux archives and
  pinned `nfpm` v2.49.2 (`NFPM_URL` / `NFPM_SHA256`), builds `.deb` and `.rpm`
  packages for `amd64` and `arm64` via `scripts/package-linux-pkgs.sh`, lints
  shell packaging scripts with `shellcheck -s sh`, runs
  `scripts/test-install-sh.sh` and `scripts/test-homebrew-formula.sh`, inspects
  generated packages with `dpkg-deb` (and `rpm` when present), and uploads
  `linux-packages`.
- **`package-windows`** (`windows-latest`) — checks out with LF line endings
  (`core.autocrlf=false`), ensures Inno Setup 6 (`ISCC.exe`) is available, runs
  `scripts/package-windows-installer.ps1` for both `amd64` and `arm64` to
  compile `obelo-tray.exe` and `packaging/windows/obelo.iss`, and uploads
  `windows-installer`.
- **`package-macos`** (`macos-15`) — runs `swift test` in
  `packaging/macos/ObeloServerApp`, installs `create-dmg`, runs
  `scripts/package-macos-dmg.sh` (with `OBELO_CREATE_DMG_SKIP_JENKINS=1` for
  headless runners) for both `arm64` and `amd64` (`--arch arm64` / `--arch x86_64`)
  to build, optionally sign/notarize/staple `Obelo Server.app` and its `.dmg`,
  and uploads `macos-installer`.
- **`publish`** (`ubuntu-latest`) — downloads all four artifact bundles, verifies
  all 14 expected release files are non-empty, writes and checks a sorted
  unified `SHA256SUMS`, and either:
  - **Tag push (`v*`)**: publishes all 14 files plus `SHA256SUMS` via
    `gh release create "$GITHUB_REF_NAME" ... --generate-notes --verify-tag`.
  - **Manual dry-run (`workflow_dispatch`)**: versions everything `0.0.0-dev`,
    uploads all 15 files as the `release-artifacts` workflow artifact, and
    publishes nothing.
- **`update-homebrew-tap`** (`ubuntu-latest`, tag pushes only) — renders
  `packaging/homebrew/obelo.rb.tmpl` with `scripts/render-homebrew-formula.sh`
  using the release version and both `darwin_arm64.tar.gz` and
  `darwin_amd64.tar.gz` SHA-256s from `SHA256SUMS`, checks syntax with
  `ruby -wc`, and commits and pushes `Formula/obelo.rb` to
  `goozakdev/homebrew-tap` when `HOMEBREW_TAP_TOKEN` is set.
- **`build-docker`** (`ubuntu-latest` for `linux/amd64`, `ubuntu-24.04-arm` for
  `linux/arm64`) — builds `docker/Dockerfile` natively on each architecture
  with BuildKit secrets (reusing the same release signing and metadata secrets
  as `build-archives`), stamps `VERSION` into `internal/server.Version`,
  verifies each loaded image natively (platform check, real SPA bundle,
  `/api/v1/server` version + `features.tailscale`, and all bundled plugins
  installing at boot), and on `v*` tag pushes uploads each arch image by digest
  to `ghcr.io/goozakdev/obelo-server`. On `workflow_dispatch`, both arches are
  built and verified without pushing.
- **`publish-docker`** (`ubuntu-latest`, tag pushes only) — downloads the two
  arch digests from `build-docker`, merges them with
  `docker buildx imagetools create` into a multi-arch manifest list for
  `ghcr.io/goozakdev/obelo-server:<version>` and `:latest` (skipping `:latest`
  for prerelease versions containing `-`), and verifies both `linux/amd64` and
  `linux/arm64` appear in `imagetools inspect`. Make sure the `obelo-server`
  GHCR package grants Actions **Write** access to `goozakdev/obelo-server` in
  package settings.

### Published artifacts

Every `v*` release attaches 15 files (14 artifacts plus `SHA256SUMS`):

| Artifact | Platform | Contents |
| --- | --- | --- |
| `obelo_<version>_linux_amd64.tar.gz` | Linux x86-64 | `obelo`, `LICENSE`, `README.md` (no FFmpeg) |
| `obelo_<version>_linux_arm64.tar.gz` | Linux arm64 | `obelo`, `LICENSE`, `README.md` (no FFmpeg) |
| `obelo_<version>_linux_amd64.deb` | Debian/Ubuntu x86-64 | `/usr/bin/obelo`, systemd unit, `/etc/obelo/obelo.env`, `Depends: ffmpeg` |
| `obelo_<version>_linux_arm64.deb` | Debian/Ubuntu arm64 | `/usr/bin/obelo`, systemd unit, `/etc/obelo/obelo.env`, `Depends: ffmpeg` |
| `obelo_<version>_linux_amd64.rpm` | Fedora/RHEL x86-64 | `/usr/bin/obelo`, systemd unit, `/etc/obelo/obelo.env`, `Requires: (ffmpeg or ffmpeg-free)` |
| `obelo_<version>_linux_arm64.rpm` | Fedora/RHEL arm64 | `/usr/bin/obelo`, systemd unit, `/etc/obelo/obelo.env`, `Requires: (ffmpeg or ffmpeg-free)` |
| `obelo_<version>_windows_amd64.zip` | Windows x86-64 | `obelo.exe`, `ffmpeg.exe`, `ffprobe.exe`, license/source files |
| `obelo_<version>_windows_amd64_setup.exe` | Windows x86-64 | Inno Setup 6 installer (Basic tray app + Advanced Windows Service + bundled FFmpeg) |
| `obelo_<version>_windows_arm64.zip` | Windows ARM64 | `obelo.exe`, `ffmpeg.exe`, `ffprobe.exe`, license/source files |
| `obelo_<version>_windows_arm64_setup.exe` | Windows ARM64 | Inno Setup 6 installer (Basic tray app + Advanced Windows Service + bundled FFmpeg) |
| `obelo_<version>_darwin_arm64.tar.gz` | macOS Apple Silicon | `obelo`, `ffmpeg`, `ffprobe`, license/version/source files (also consumed by Homebrew) |
| `obelo_<version>_darwin_arm64.dmg` | macOS Apple Silicon | `Obelo Server.app` menu bar wrapper + `obelo` + bundled FFmpeg (signed, notarized, stapled) |
| `obelo_<version>_darwin_amd64.tar.gz` | macOS Intel | `obelo`, `ffmpeg`, `ffprobe`, license/version/source files (also consumed by Homebrew) |
| `obelo_<version>_darwin_amd64.dmg` | macOS Intel | `Obelo Server.app` menu bar wrapper + `obelo` + bundled FFmpeg (signed, notarized, stapled) |
| `SHA256SUMS` | All | Unified SHA-256 list over all 14 files above (verified by `scripts/install.sh`) |

## Windows zip, installer, and bundled FFmpeg

`obelo_<version>_windows_amd64.zip` holds one top folder with `obelo.exe`,
`LICENSE`, `README.md`, `ffmpeg.exe`, `ffprobe.exe`, `FFMPEG-LICENSE.txt`, and
`FFMPEG-SOURCE.txt`. At startup on Windows `obelo.exe` prepends its own
directory to `PATH` when `ffmpeg.exe` sits beside it
(`cmd/obelo/bundledtools_bundle.go`), so the bundled copy is used.

The FFmpeg binary is the unmodified BtbN win64 GPL build (`n9.0.2`), so the zip
and installer ship FFmpeg's GPL text and `FFMPEG-SOURCE.txt`, which points at
the FFmpeg and BtbN build-script commits. The workflow downloads it from the
project release `ci-ffmpeg-n9.0.2-win64` (pinned by URL and SHA-256 in
`release.yml`; `windows.yml` uses the same mirror), which also carries the
FFmpeg and BtbN source tarballs. To bump FFmpeg, publish a new mirror release
with the new binary zip plus both source tarballs, then update the URL and
SHA-256 in both workflows and the version, commits, and mirror tag written into
`FFMPEG-SOURCE.txt` by `scripts/package-release.sh`.

`package-windows` wraps that zip with `obelo-tray.exe` (compiled with
version-stamped `.syso` resources) and `packaging/windows/obelo.iss` into
`obelo_<version>_windows_amd64_setup.exe`. See
[`packaging/windows/README.md`](../packaging/windows/README.md).

Windows binaries and the setup `.exe` are not Authenticode-signed, so
SmartScreen warns on first run.

## macOS archive, `.dmg`, and bundled FFmpeg

`obelo_<version>_darwin_arm64.tar.gz` holds one top folder with `obelo`,
`LICENSE`, `README.md`, `ffmpeg`, `ffprobe`, `FFMPEG-LICENSE.txt` (FFmpeg's
`COPYING.GPLv3`), `FFMPEG-VERSIONS.txt` (the libraries and versions in the
build), and `FFMPEG-SOURCE.txt`. At startup on macOS `obelo` prepends its own
directory to `PATH` when `ffmpeg` sits beside it, resolving a symlinked `obelo`
first (`cmd/obelo/bundledtools_bundle.go`), so the bundled copy is used.

The FFmpeg binary is Martin Riedl's unmodified static macOS arm64 build of
FFmpeg `9.0.2` (`--enable-gpl --enable-version3`, build `1789931890_9.0.2`,
minimum macOS 12). `FFMPEG-SOURCE.txt` points at the build page, the FFmpeg
9.0.2 source, and the build-script commit
(`6a611e19870e197bc37c6e4c7fccddebd3715466`, Apache-2.0). The workflow downloads
the inputs from the project release `ci-ffmpeg-9.0.2-macos-arm64`, pinned by URL
and SHA-256 in `release.yml`. That release holds
`martin-riedl-9.0.2-macos-arm64-ffmpeg.zip`, `...-ffprobe.zip`,
`...-versions.txt`, `ffmpeg-9.0.2.tar.xz` and its `.asc`, and a snapshot of the
build script. To bump FFmpeg, publish a new mirror release with the same set,
then update the URLs and SHA-256s in `release.yml` and the version, build, and
commit written into `scripts/package-release.sh`.

`package-macos` builds the Swift menu bar wrapper
(`packaging/macos/ObeloServerApp`), places `obelo`, `ffmpeg`, and `ffprobe`
alongside `Obelo Server` in `Obelo Server.app/Contents/MacOS/`, and packages
`obelo_<version>_darwin_arm64.dmg` with `create-dmg`. See
[`packaging/macos/README.md`](../packaging/macos/README.md).

Homebrew (`goozakdev/homebrew-tap`) consumes `obelo_<version>_darwin_arm64.tar.gz`
directly, installs only `obelo`, and declares `depends_on "ffmpeg"` so it never
collides with Homebrew's `ffmpeg` formula. See
[`packaging/homebrew/README.md`](../packaging/homebrew/README.md).

## Linux `.deb` and `.rpm` packages

`package-linux` downloads `nfpm` **v2.49.2** (`nfpm_2.49.2_Linux_x86_64.tar.gz`),
pinned by `NFPM_URL` and `NFPM_SHA256` in `.github/workflows/release.yml`, and
runs `scripts/package-linux-pkgs.sh` against
[`packaging/linux/nfpm.yaml`](../packaging/linux/nfpm.yaml) for `amd64` and
`arm64`. FFmpeg is not bundled in the Linux archives or packages; `.deb`
declares `Depends: ffmpeg` and `.rpm` declares `Requires: (ffmpeg or ffmpeg-free)`.

## Secrets (repository Actions secrets)

All secrets are optional; the pipeline succeeds with none of them set
(producing credential-free, unsigned binaries/DMG and skipping the Homebrew tap
update). Build-time secret effects are described in the header of the `Makefile`.

| Secret | If unset |
| --- | --- |
| `OBELO_RELEASE_SIGNING_KEY` | Bundled plugins ship unsigned |
| `OBELO_RELEASE_PUBLIC_KEY` | No signing public key compiled in; signature guard is a no-op |
| `OBELO_BOOTSTRAP_TMDB_KEY`, `OBELO_BOOTSTRAP_FANART_KEY` | No default metadata keys (users bring their own) |
| `OBELO_BOOTSTRAP_ENVELOPE_URL` | No envelope fetched (cannot be combined with the two keys above) |
| `OBELO_APP_ENC_KEY` | No rotation key compiled in |
| `OBELO_ROTATION_URL` | No default rotation endpoint |
| `HOMEBREW_TAP_TOKEN` | `update-homebrew-tap` logs a notice and skips updating `goozakdev/homebrew-tap` cleanly |

For `HOMEBREW_TAP_TOKEN`, create a fine-grained PAT scoped to
`goozakdev/homebrew-tap` with **Contents: Read and write** only (see
[`packaging/homebrew/README.md`](../packaging/homebrew/README.md#github-actions-secret-homebrew_tap_token)).

Unset secrets arrive as empty strings, which the Makefile treats as unset.
Build values are not passed with `-ldflags -X` (Go records that string in the
binary, so `go version -m` would print it). `make go-build` writes them through
`internal/buildvalues/cmd/genbuildvalues` into gitignored `zz_buildvalues_gen.go`
files as XOR-masked bytes, builds, and deletes the files whether or not the
build succeeded. Only `server.Version` is still a `-X` value.

`OBELO_RELEASE_SIGNING_KEY` and `OBELO_RELEASE_PUBLIC_KEY` must be set together.
A public key without the private key fails the build (the signature guard finds
unsigned plugins); the private key alone signs plugins but compiles no key in.

## macOS signing, notarization, and stapling

Both macOS targets share the same five Apple Developer ID secrets, enforced
**all-or-none**: none set produces an unsigned build and succeeds; 1–4 set fails
the job and names the missing secrets.

| Secret | How to produce it |
| --- | --- |
| `OBELO_APPLE_P12_BASE64` | Export your "Developer ID Application" certificate and key from Keychain Access as a `.p12`, then `base64 -i cert.p12 \| pbcopy` |
| `OBELO_APPLE_P12_PASSWORD` | The password you chose at export |
| `OBELO_APPLE_API_KEY_P8_BASE64` | App Store Connect → Users and Access → Integrations → create an API key; download the `.p8` once, then `base64 -i AuthKey_XXXX.p8 \| pbcopy` |
| `OBELO_APPLE_API_KEY_ID` | The key's ID shown beside it |
| `OBELO_APPLE_API_ISSUER_ID` | The issuer ID at the top of that page |

How each macOS deliverable is signed:

- **Bare `.tar.gz` binaries (`obelo`, `ffmpeg`, `ffprobe`)** — signed and
  notarized in one submission on Linux during `build-archives` via
  `scripts/sign-darwin.sh` and pinned `rcodesign` 0.29.0 (hardened runtime,
  secure timestamp). This ensures bare-archive and Homebrew users receive
  Developer ID–signed, notarized binaries. Because a bare Mach-O binary cannot
  carry a stapled ticket, direct tarball/Homebrew users need internet access on
  first launch. (Without the secrets, `ffmpeg` and `ffprobe` keep their
  builder's signature and `obelo` is unsigned; clear quarantine with
  `xattr -dr com.apple.quarantine obelo_<version>_darwin_arm64`.)
- **Menu bar `.app` and `.dmg` (`Obelo Server.app`, `obelo_<version>_darwin_arm64.dmg`)** —
  built and signed on `macos-15` during `package-macos` by
  `scripts/package-macos-dmg.sh`. When all five secrets are set, the script
  imports the `.p12` into an ephemeral keychain, signs `Obelo Server.app`
  inside-out with `codesign --force --options runtime --timestamp`, packages
  the `.dmg` via `create-dmg`, signs the `.dmg`, notarizes it via
  `xcrun notarytool submit --wait`, staples and validates the notarization
  ticket via `xcrun stapler staple` / `xcrun stapler validate`, verifies
  Gatekeeper acceptance with `spctl -a -t open --context context:primary-signature -v`,
  and deletes the ephemeral keychain on exit. Because the ticket is stapled into
  the `.dmg`, offline first launch works without contacting Apple.

Test-only: `OBELO_APPLE_SKIP_NOTARIZE=1` signs with an imported (including
self-signed) certificate while skipping Apple timestamping, notarization, and
stapling in both `scripts/sign-darwin.sh` and `scripts/package-macos-dmg.sh`.

## Local dry-runs and validation scripts

### Packaging dry-runs

```sh
# 1. Release archives (needs Go, Node, and `npm ci` in web/):
scripts/package-release.sh 0.2.0 linux amd64 dist
PACKAGE_FFMPEG_ZIP=ffmpeg.zip scripts/package-release.sh 0.2.0 windows amd64 dist
PACKAGE_FFMPEG_DARWIN_DIR=inputs scripts/package-release.sh 0.2.0 darwin arm64 dist

# 2. Linux .deb and .rpm packages (requires nfpm on PATH or NFPM=/path/to/nfpm):
scripts/package-linux-pkgs.sh 0.2.0 amd64 dist/obelo_0.2.0_linux_amd64/obelo dist

# 3. macOS .dmg (on macOS; add OBELO_ALLOW_HDIUTIL_FALLBACK=1 if create-dmg is not installed):
scripts/package-macos-dmg.sh 0.2.0 dist/obelo_0.2.0_darwin_arm64.tar.gz dist

# 4. Homebrew formula render (arm64 + amd64 SHA-256s):
scripts/render-homebrew-formula.sh 0.2.0 <arm64-64-char-sha256> <amd64-64-char-sha256> /tmp/obelo.rb
```

On Windows (requires Go and Inno Setup 6 `ISCC.exe`):

```powershell
pwsh -File scripts/package-windows-installer.ps1 `
  -Version 0.2.0 `
  -ArchivePath dist\obelo_0.2.0_windows_amd64.zip `
  -OutDir dist
```

### Validation & self-test scripts

```sh
scripts/test-release-workflow.sh   # YAML, job DAG, secrets, pinned SHA-256s, script wiring
scripts/test-install-sh.sh         # POSIX sh installer (systemd, OpenRC, SHA256, uninstall)
scripts/test-homebrew-formula.sh   # Formula template rendering, ruby -wc, arg validation
scripts/test-windows-installer.sh  # obelo.iss invariants, starter env, PowerShell AST check
scripts/test-package-macos-dmg.sh  # macOS only: .app assembly, .dmg packaging, ephemeral keychain signing
```

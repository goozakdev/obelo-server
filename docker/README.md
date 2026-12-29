# Docker build

Multi-stage, multi-arch image that builds the media server for **`linux/amd64`**
and **`linux/arm64`** from source: the React/Vite SPA is bundled first, embedded
into the Go binary (`go:embed`, ADR-0012), and the result runs on a slim Debian
glibc image with `ffmpeg` and GPU userspace support
([ADR-0042](../docs/adr/0042-glibc-runtime-base-for-hardware-transcoding.md)).

Official GHCR images (`ghcr.io/goozakdev/obelo-server:latest` and `:<version>`)
are published as multi-arch manifest lists covering both `linux/amd64` and
`linux/arm64`, built and verified natively on both architectures by
`.github/workflows/release.yml`.

## Build

The build context is the **repository root**, not this directory:

```sh
docker build -f docker/Dockerfile -t obelo .
```

This builds **natively for your host's architecture** (e.g. `linux/arm64` on
Apple Silicon or ARM Linux, `linux/amd64` on x86-64). The JS bundle and WASM
plugins build on `$BUILDPLATFORM`, Go cross-compiles to `GOARCH=$TARGETARCH`
(pure Go, no CGO), and BuildKit selects the matching `debian:trixie-slim`
runtime base and manifest descriptor automatically.

To cross-build for a specific architecture, pass `--platform`:

```sh
docker build --platform linux/amd64 -f docker/Dockerfile -t obelo .
docker build --platform linux/arm64 -f docker/Dockerfile -t obelo .
```

To build a multi-arch manifest list covering both architectures with buildx:

```sh
docker buildx build --platform linux/amd64,linux/arm64 -f docker/Dockerfile -t obelo . --push
```

Verify the resulting image platform(s) with:

```sh
docker image ls --tree obelo
# obelo   <id>   ...
# └─ linux/amd64   (or linux/arm64, or both for a multi-arch index)
```

These commands produce a **credential-free** image: no default TMDB/fanart.tv keys
are bundled, and the server uses BYOK (bring-your-own-key) exactly as a
`make build` binary does. That is the correct result for everyone who is not the
maintainer cutting an official image.

**Nothing has to be built first.** The Dockerfile has a `plugins` stage that
compiles the seven Bundled metadata providers to WebAssembly inside the image
([ADR-0059](../docs/adr/0059-the-shipped-metadata-providers-are-bundled-plugins.md)),
running `scripts/build-bundled-plugins.sh` — the same file `make plugins` runs, so
there is one definition of that build command and not two. It matters because
`internal/bundled/modules/` is **gitignored build output**: an image built without
that stage compiles, boots, scans and then silently enriches nothing, which is the
failure this repository has already paid for twice (see CLAUDE.md). The stage
copies only `go.mod`/`go.sum`/`go.work`, `pluginapi/`, `pluginsdk/` and
`plugins/`, so an ordinary edit under `cmd/` or `internal/` reuses its layer and
costs nothing.

A finished image installs seven plugins on its first boot, and says so. The
quickest check needs no login and no volume that outlives it:

```sh
docker run -d --name obelo-verify obelo >/dev/null
sleep 5
docker logs obelo-verify 2>&1 | grep 'shipped with this server and was installed'
docker rm -f obelo-verify >/dev/null
# obelo: the plugin tmdb (TMDB 1.0.0) shipped with this server and was installed
# …and six more: omdb, thetvdb, anidb, musicbrainz, fanarttv, theaudiodb
```

Seven lines is right. **Zero lines is the failure this stage exists to prevent**,
and the server starts and serves perfectly well without them.

### Before you build: `make check-amd64`

```sh
make check-amd64      # needs a running Docker daemon
```

Official releases ship for both **`linux/amd64`** and **`linux/arm64`**, while
`make check` — the everyday gate — runs the Go suite on your host's architecture
only. For everything except plugins that is the same code: pure Go, no CGO, one
compiler.

An **Installed plugin** is the exception, and it is not a small one. It is a
WebAssembly module compiled *at run time* by wazero, which selects a **different
optimizing-compiler backend for amd64 than for arm64**
([ADR-0058](../docs/adr/0058-an-installed-plugin-is-a-wasm-guest-called-through-a-hand-rolled-abi-on-wazero.md)
decision 1). So the backend that executes every plugin in production is one an
arm64 laptop never runs, and `CGO_ENABLED=0 GOARCH=amd64 go build ./...` — which
is all the plugin work could do for seven issues — proves only that the tree
compiles for it.

`make check-amd64` runs the plugin-facing packages inside a `--platform
linux/amd64` `golang:1.26` container, with and without `-tags tailscale`. It
compiles the wasm test guest from source with the same command a plugin author
uses and calls into it, so a green run means a guest really executed under the
amd64 backend rather than merely compiled for it.

**It now builds and runs the seven modules the server ships**, not only a test
guest: the container runs `scripts/build-bundled-plugins.sh` before any test, and
`./internal/bundled/...`, `./plugins/<id>/...` and `./internal/api/` are in the
package list, so every bundled provider is compiled and *called* under the amd64
backend. Until that landed, the guests this gate executed were fixtures and the
providers an operator actually depends on ran on exactly one architecture — the
maintainer's laptop. The container writes into the mounted tree, so a run leaves
your `internal/bundled/modules/` holding container-built modules; they are
gitignored build output and valid either way, and `make plugins` puts yours back.

**Budget about forty minutes the first time**: measured on an arm64 Mac under
Docker 29, **37 min 51 s for both halves together** with the seven Bundled plugins
in the package list (2026-09-18; it was 14 min 47 s + 15 min 56 s before them).
`internal/api` alone is 1054 s in the container against 462 s natively, so
emulation costs about 2.3x — which is why `AMD64_TIMEOUT` is 60m. A re-run with no source change is ~47 s, because Go's test
cache answers — the build and module caches live in named Docker volumes
(`obelo-go-mod-amd64`, `obelo-go-build-amd64`) so they never mix with the host's
arm64 ones. The container installs `ffmpeg` on the way in (~40 s): `internal/api`
synthesises its media fixtures with it, and without it those tests fail rather
than skip. Knobs are in the Makefile (`AMD64_PKGS`, `AMD64_IMAGE`,
`AMD64_TIMEOUT`).

### Official builds (maintainer only)

Official images bundle default metadata credentials (ADR-0032). They are passed as
**BuildKit secrets**, never `--build-arg`:

```sh
export OBELO_BOOTSTRAP_TMDB_KEY=<tmdb v3 api key>
export OBELO_BOOTSTRAP_FANART_KEY=<fanart.tv project key>
export OBELO_APP_ENC_KEY=<base64 AES-256-GCM key>

docker buildx build --platform linux/amd64,linux/arm64 -f docker/Dockerfile \
  --secret id=tmdb_key,env=OBELO_BOOTSTRAP_TMDB_KEY \
  --secret id=fanart_key,env=OBELO_BOOTSTRAP_FANART_KEY \
  --secret id=app_enc_key,env=OBELO_APP_ENC_KEY \
  --build-arg OBELO_ROTATION_URL=https://<rotation-host>/v1/keys \
  --build-arg CACHE_EPOCH=$(date +%Y-%m-%d) \
  -t ghcr.io/goozakdev/obelo-server:latest --push .
```

**Recommended: fetch the envelope at build time.** Instead of the two provider-key
secrets, pass the published rotation URL and only the encryption-key secret:

```sh
export OBELO_APP_ENC_KEY=<base64 AES-256-GCM key>

docker buildx build --platform linux/amd64,linux/arm64 -f docker/Dockerfile \
  --secret id=app_enc_key,env=OBELO_APP_ENC_KEY \
  --build-arg OBELO_ROTATION_URL=https://<rotation-host>/v1/keys \
  --build-arg OBELO_BOOTSTRAP_ENVELOPE_URL=https://<rotation-host>/v1/keys \
  --build-arg CACHE_EPOCH=$(date +%Y-%m-%d) \
  -t ghcr.io/goozakdev/obelo-server:latest --push .
```

The build downloads the envelope, fails if the fetch errors or the payload does not
decrypt under `app_enc_key`, and embeds only the **ciphertext**; the binary decrypts it
at runtime. Combining this with `tmdb_key`/`fanart_key` fails the build. The fetched
envelope is not part of BuildKit's cache key, so bump `CACHE_EPOCH` whenever the
published envelope changes. The secrets form above remains supported.

A `--mount=type=secret` file exists only while that one `RUN` executes: it never
becomes a layer, never lands in image metadata, and never enters the build cache.
`--build-arg` does none of that — the value is written into the build stage's
metadata (`docker history` on the build stage shows it) and would be **pushed** by
any `--cache-to type=registry`, besides sitting in `ps` output and your shell
history at invocation time. Secrets are optional, which is why an ordinary build
just works and produces the credential-free image above.

`OBELO_ROTATION_URL` stays a plain build arg on purpose: it is not a secret (the
envelope it serves is ciphertext-only and the URL is readable in the binary), it is
injected only to keep the maintainer host out of the open-source repo. Operators
override it at runtime with `OBELO_KEY_ROTATION_URL`.

> **`CACHE_EPOCH` is not optional when a key changes.** Secret values are excluded
> from BuildKit's cache key by design, so rotating a key and rebuilding with no
> other source change reuses the cached `go build` layer and ships the **old** key
> while reporting success. Bump `CACHE_EPOCH` (any changed string; a date is fine)
> whenever an injected credential changes, or pass `--no-cache-filter build`. See
> [the rotation runbook](../docs/runbooks/metadata-key-rotation.md).

What lands in the binary is unchanged by any of this: the two provider keys are
base64-obfuscated so `strings` yields no bare key, and `kAppEncKey` is verbatim.
That is a speed bump, not secrecy — anyone holding an official image can decode
them back out, which is precisely why the rotation Worker exists. The secret mounts
protect the **build host and its cache**, not the shipped artifact.

#### The Obelo release signing key (Bundled plugins)

Official images also sign every **Bundled** plugin with an Obelo release key
([ADR-0069](../docs/adr/0069-an-uploaded-plugin-is-upgraded-in-place-under-the-key-it-was-first-installed-with.md)),
so that an Admin's upload can upgrade a shipped plugin only when it is signed by the
same key. Two more BuildKit secrets, added to the command above:

```sh
export OBELO_RELEASE_SIGNING_KEY=<base64 ed25519 PRIVATE key>   # CI secret only
export OBELO_RELEASE_PUBLIC_KEY=<the matching base64 PUBLIC key>

  --secret id=release_sign_key,env=OBELO_RELEASE_SIGNING_KEY \
  --secret id=release_pub_key,env=OBELO_RELEASE_PUBLIC_KEY \
```

- `release_sign_key` is mounted in the `sign-plugins` stage only. It writes
  `modules/<id>.sig.json` beside each Bundled module (publisher `Obelo`). The private
  key is never in the tree, a build value, the binary or a layer.
- `release_pub_key` is compiled into the binary (a generated, masked `internal/bundled` file)
  and **is what makes the build a release build**: boot installs a Bundled module only if
  it verifies under that key, and records the key as the signer.
- **The guard.** `go run ./internal/bundled/cmd/checksigned` (also
  `make check-bundled-signatures`, run by `make plugins`, `make build-release`,
  `make check-release` and the Dockerfile's `build` stage) **fails the build** when a
  public key is being compiled in and any embedded Bundled module has no signature that
  verifies under it. It passes when no public key is set.
- With **both unset** (an ordinary `docker build` or `make build`) the Bundled plugins
  ship unsigned with no recorded key and no error; an upload over one is then an ordinary
  no-key upgrade, with the preview.
- **Do not set the public key without the private one**: the guard fails the build, which
  is the point. A changed key also needs a bumped `CACHE_EPOCH`, like every other
  injected secret. Rotating the Obelo key itself is not designed in this version.

### Publishing an official image

Official release images are built, verified natively on both `linux/amd64` and
`linux/arm64`, and published automatically by `.github/workflows/release.yml`
whenever a `v*` tag is pushed — publishing multi-arch manifest lists at
`ghcr.io/goozakdev/obelo-server:<version>` and `:latest` (with `VERSION` stamped
into `internal/server.Version` via `--build-arg VERSION=...`). Ensure the GHCR
package grants Actions **Write** access to `goozakdev/obelo-server` under
`https://github.com/users/goozakdev/packages/container/obelo-server/settings`.

If you need to build and verify a single-arch image locally before pushing, run
these five checks **before** pushing. Each one covers a failure that looks like
success locally.

```sh
# 0. ARCHITECTURE — the suite has to have RUN on amd64 as well as arm64.
make check-amd64                     # see "Before you build" above; needs Docker
# `make check` is green on an arm64 laptop whether or not wazero's amd64 backend
# works, because it never runs it. This is the check that does.

TAG=ghcr.io/goozakdev/obelo-server:latest

# 1. PLATFORM — confirm the manifest descriptor matches the target platform(s).
docker image ls --tree "$TAG"        # read the `└─` line(s): linux/amd64 and/or linux/arm64

# 2. CREDENTIALS — the key you think you shipped is the key in the binary.
docker create --name obelo-verify "$TAG" >/dev/null
docker cp obelo-verify:/usr/local/bin/obelo ./obelo-check >/dev/null
docker rm obelo-verify >/dev/null
strings ./obelo-check | grep -c "$(printf %s "$OBELO_BOOTSTRAP_TMDB_KEY" | base64)"   # >= 1
strings ./obelo-check | grep -c "$OBELO_BOOTSTRAP_TMDB_KEY"                            # 0 — no BARE key
# A stale cached layer ships the OLD key silently; see CACHE_EPOCH above.

# 3. BUNDLE — the image must embed a REAL SPA build, not the placeholder.
strings ./obelo-check | grep -c 'obelo-spa-placeholder'    # must be 0
# Check the IMAGE, not the repo: `go run ./internal/webui/cmd/checkbundle` inspects
# your working tree, where the placeholder is the CORRECT committed state (CLAUDE.md),
# so it exits 1 on a clean checkout and tells you nothing about what you are pushing.
# The Docker build produces its own bundle in stage 1; this is the only check that
# sees it.

# 4. PROVIDERS — the image must carry the Bundled plugins, and install them.
docker run -d --name obelo-verify "$TAG" >/dev/null
sleep 5
docker logs obelo-verify 2>&1 | grep -c 'shipped with this server and was installed'
docker rm -f obelo-verify >/dev/null
# internal/bundled/modules/ is gitignored BUILD OUTPUT. A Dockerfile that lost its
# `plugins` stage still builds, still boots, still scans — and enriches nothing,
# for ever, in silence, while every check above stays green. This is the only one
# that would notice.

rm ./obelo-check
```

Then push (or push both architectures as a multi-arch manifest list via
`docker buildx build --platform linux/amd64,linux/arm64 ... --push` or
`docker buildx imagetools create`):

```sh
docker push "$TAG"
```

`Mounted from <other-repo>` lines in the push output are normal and harmless —
that is cross-repository blob mounting, a registry-side dedup for layers GHCR
already holds in another repo you can read. The blobs are re-referenced under the
new repo and served from it; there is no dependency on the source repo, and it
only means the push was faster.

Finally, confirm the package is actually reachable. **GHCR packages are private on
first push**, and visibility does *not* carry over when you push to a new
namespace — so a repo rename silently un-publishes your image:

```sh
TOK=$(curl -s "https://ghcr.io/token?scope=repository:goozakdev/obelo-server:pull&service=ghcr.io" \
      | python3 -c 'import sys,json; print(json.load(sys.stdin)["token"])')
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOK" \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json' \
  https://ghcr.io/v2/goozakdev/obelo-server/manifests/latest
# 200 = public. 403 = private: flip it at
#   https://github.com/users/goozakdev/packages/container/obelo-server/settings
```

## Run

```sh
docker run --rm -p 8080:8080 \
  -v "$PWD/data:/data" \
  -v /path/to/your/media:/media:ro \
  obelo
```

- `:8080` — HTTP API + web UI (same origin).
- `/data` — the single writable data dir (SQLite DB, artwork cache); mount a
  volume so it survives container restarts.
- Mount your media libraries read-only (any path); point libraries at those
  paths from the web UI.

## Configuration

All config is via `OBELO_*` environment variables (see
`internal/config/config.go`). The image sets sensible defaults:

| Variable                   | Default   | Purpose                          |
| -------------------------- | --------- | -------------------------------- |
| `OBELO_LISTEN_ADDR` | `:8080`   | host:port to bind                |
| `OBELO_DATA_DIR`    | `/data`   | writable data directory          |

Pass others (e.g. `OBELO_TMDB_API_KEY`, `OBELO_HARDWARE_ACCEL`,
`OBELO_SCAN_INTERVAL`) with `-e` as needed.

## LAN discovery (Bonjour / `_obelo._tcp`)

Native clients can find the server without anyone typing an IP
([ADR-0034](../docs/adr/0034-server-identity-and-mdns-advertisement.md)). In
Docker that needs one thing you do not need for anything else:

```sh
docker run --rm --network host \
  -e OBELO_LISTEN_ADDR=:8088 \
  -v "$PWD/data:/data" \
  -v /path/to/your/media:/media:ro \
  obelo
```

**`--network host` is required.** mDNS is link-local multicast; it does not cross
a Docker bridge, so a published port (`-p 8080:8080`) gives you a perfectly
reachable server that no client will ever *discover*. Manual address entry still
works in that setup — discovery is a convenience, never the only path.

The boot log says what was advertised:

```
obelo: advertising "Living Room" as nuc.local. on _obelo._tcp port 8088 at 192.168.1.50 (id: …)
```

If a client finds nothing, read that line first — it is the only visible symptom
discovery has. Two things it can tell you:

- **The line is missing, replaced by `mDNS advertisement unavailable (…)`.** The
  server could not work out an address to publish. Set
  `OBELO_ADVERTISE_IP=192.168.1.50` (this host's LAN address; comma-separate
  several).
- **The line is there but the address is wrong** — a `172.17.x.x` or other bridge
  address instead of your LAN address. Same fix.

If the address is right and clients still find nothing, the responder is probably
listening on the wrong interface: the kernel picks the "default multicast
interface" from the routing table, and on a Docker host that is often `docker0`
rather than your NIC, so the query never reaches the server. Pin it:

```sh
-e OBELO_MDNS_INTERFACE=eth0
```

Verify from a Mac on the same LAN with `dns-sd -B _obelo._tcp local`. Note that
this does **not** work against a server on the *same* Mac — macOS's own
`mDNSResponder` owns port 5353 and a second responder on that host is invisible to
it. That is a same-host artifact, not a server fault.

## Hardware transcoding

Hardware transcoding userspace varies by architecture:

- **`linux/amd64`**: ships userspace for all three Linux backends ADR-0009 names
  — **NVENC** (via NVIDIA Container Toolkit), **VAAPI** (`mesa-va-drivers` and
  `intel-media-va-driver`), and **Intel QSV** (`libvpl2` and `libmfx-gen1.2`),
  plus CPU (`libx264`) fallback.
- **`linux/arm64`**: ships CPU (`libx264`) plus `mesa-va-drivers` and glibc
  `ffmpeg` for compatible GPU passthrough (e.g. VAAPI or NVIDIA where supported
  by the host). Intel QSV/iHD packages (`intel-media-va-driver`, `libvpl2`,
  `libmfx-gen1.2`) are x86-only in Debian and are omitted from the `linux/arm64`
  image.

Installing userspace is only half the job: the container also has to be able to
reach the card, and that differs per vendor.

Whatever you pass, `OBELO_HARDWARE_ACCEL` is only a *preference* (and defaults
to `auto`, which probes NVENC → VAAPI → QSV and falls back to CPU when none
validate). At startup the
server validates it against the host in two steps (the encoder must be compiled
into ffmpeg **and** a one-frame test-encode must succeed) and then logs the
outcome. Read that line first when a GPU seems idle:

```
obelo: hardware acceleration: using configured hardware backend nvenc (h264_nvenc validated)
obelo: hardware acceleration: WARNING — configured backend nvenc did not validate
       (encoder missing or no working device); falling back to CPU libx264
```

The warning is never fatal — playback keeps working on CPU libx264.

### NVIDIA (NVENC)

Requires the [NVIDIA Container
Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html)
on the host. Nothing else: the toolkit injects the driver libraries, and the
image already requests the `video` capability that carries `libnvidia-encode`.

```sh
docker run --rm --gpus all -p 8080:8080 \
  -e OBELO_HARDWARE_ACCEL=nvenc \
  -v "$PWD/data:/data" \
  -v /path/to/your/media:/media:ro \
  obelo
```

### Intel / AMD (VAAPI, QSV)

Pass the DRM render node through and add the **host's** `render` GID. The image
puts its runtime user in a `render` group, but GIDs are host-specific, so the
in-image group alone will usually not match the device's owner:

```sh
docker run --rm -p 8080:8080 \
  --device /dev/dri:/dev/dri \
  --group-add "$(getent group render | cut -d: -f3)" \
  -e OBELO_HARDWARE_ACCEL=vaapi \
  -v "$PWD/data:/data" \
  -v /path/to/your/media:/media:ro \
  obelo
```

Swap `vaapi` for `qsv` on Intel if you want Quick Sync specifically, omit
`OBELO_HARDWARE_ACCEL` to use the default `auto` probe (NVENC → VAAPI → QSV),
or set `OBELO_HARDWARE_ACCEL=off` to force CPU.

A backend that validates when run as root but not as the normal user is the
group-permission problem above, not a driver problem — check `--group-add`
before anything else.

Intel's `intel-media-va-driver-non-free` decodes a few extra formats, but it
lives in Debian's non-free component and is deliberately not baked in; add it
yourself in a derived image if you need it.

## GPU telemetry (NVENC)

The admin **Transcoding** tab shows best-effort GPU telemetry (utilization, VRAM,
encoder sessions, driver version) when NVENC is the active backend (via the
default `auto` probe or explicit `OBELO_HARDWARE_ACCEL=nvenc`). It shells out to
`nvidia-smi`, which the container toolkit injects along with the driver.

Without `--gpus all` (or on any non-NVENC backend), the GPU block reads
"unavailable" — that is expected, not a defect. The rest of the Transcoding tab
(resolved backend + live load) works regardless.

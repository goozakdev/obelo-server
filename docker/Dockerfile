# syntax=docker/dockerfile:1
# check=skip=FromPlatformFlagConstDisallowed
#
# The skip above is for the runtime stage's `FROM --platform=linux/amd64`, which is
# a deliberate pin (see stage 4). The OTHER check this file used to trip —
# SecretsUsedInArgOrEnv — is NOT skipped: the credential ARGs became `--mount=type=secret`
# in the build stage, so the warning is fixed rather than silenced. If it ever fires again,
# something regressed; do not add it here.

# Multi-stage build for the self-hosted media server, targeting linux/amd64.
#
# Build context is the REPO ROOT (not this directory):
#     docker build -f docker/Dockerfile -t obelo .
#
# Critical build order (ADR-0012): the Vite/React SPA bundle must be produced
# BEFORE `go build`, because the Go binary embeds internal/webui/dist via
# `go:embed`. The stages below enforce that: `web` builds the bundle, `build`
# copies it in and then compiles the binary that embeds it.
#
# The server is pure Go (modernc.org/sqlite — no CGO), so it cross-compiles to a
# static amd64 binary from any build host and runs on a minimal Alpine runtime.
# ffmpeg/ffprobe are shelled out at runtime (ADR-0002) and are installed into
# the final image.

# ---------------------------------------------------------------------------
# Stage 1 — web: build the SPA bundle into internal/webui/dist.
# Runs on the native build platform (JS output is architecture-independent).
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web

# Install deps first (cached until the lockfile changes).
COPY web/package.json web/package-lock.json ./
RUN npm ci

# Build the bundle. Vite's outDir is ../internal/webui/dist (see web/vite.config.ts),
# so this emits into /src/internal/webui/dist, the go:embed target.
COPY web/ ./
RUN npm run build

# ---------------------------------------------------------------------------
# Stage 2 — plugins: compile the nine Bundled plugins to WebAssembly
# (ADR-0059, .scratch/bundled-plugins).
#
# WITHOUT THIS STAGE THE IMAGE SHIPS NO METADATA PROVIDERS AT ALL — a server that
# starts, serves, scans, and silently never enriches anything. internal/bundled
# embeds internal/bundled/modules/, that directory is gitignored build output, and
# it therefore arrives EMPTY in the build stage's COPY. A `go build` over it
# succeeds. That is the exact shape CLAUDE.md records twice, which is why this is a
# build stage rather than a line in a runbook.
#
# IT RUNS THE SAME SCRIPT `make plugins` RUNS. There is one definition of the build
# command — scripts/build-bundled-plugins.sh — and both callers pass it a directory
# to write into. It used to be a five-line loop copied into this file with a
# comment asking whoever came next to keep the two in step; issue 08 is where they
# became one file. Read that script for why the command is spelled the way it is.
#
# A WASM MODULE IS ARCHITECTURE-INDEPENDENT, so this runs on $BUILDPLATFORM like
# the web and build stages: the .wasm is the same bytes whatever compiles it, and
# wazero picks its backend from the machine the SERVER runs on (ADR-0058 decision
# 1), not from the one that built the module. `make check-amd64` is what proves the
# amd64 backend runs these modules.
#
# ITS CACHE KEY IS ITS INPUTS, which is the point of it being its own stage: it
# copies only the module files, the contract, the SDK and plugins/, so an ordinary
# edit under cmd/ or internal/ reuses this layer and costs nothing, while a change
# to a plugin rebuilds exactly these modules. go.mod/go.sum/go.work come along
# because the root module is a workspace member and each plugins/<id>/go.mod
# `replace`s the two local modules by directory path.
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS plugins
WORKDIR /src

COPY go.mod go.sum go.work* ./
COPY pluginapi/ ./pluginapi/
COPY pluginsdk/ ./pluginsdk/
COPY plugins/ ./plugins/
COPY scripts/build-bundled-plugins.sh ./scripts/

RUN set -eux; \
    sh ./scripts/build-bundled-plugins.sh /out/modules /tmp/plugins; \
    ls -l /out/modules/

# ---------------------------------------------------------------------------
# Stage 2b — sign-plugins: sign the Bundled modules with the Obelo release key
# (ADR-0069 Q8, .scratch/plugin-inplace-upgrade issue 02).
#
# A stage of its own so the `plugins` stage keeps its narrow cache key (it copies no
# cmd/ or internal/, and pluginsign needs both): only an image build that signs pays
# for this one.
#
# THE PRIVATE KEY IS A BUILDKIT SECRET AND NOTHING ELSE. No ARG, no ENV: the mount
# exists only while this one RUN executes, so it is never a layer, never image
# metadata, never the build cache, and never in `ps` or `docker history`. It is
# required=false: without it the modules pass through unsigned, which is the dev
# build. The secret VALUE is excluded from the cache key, so a rotated key reuses a
# cached signing layer unless CACHE_EPOCH changes — bump it with the others.
#
#   docker build -f docker/Dockerfile \
#     --secret id=release_sign_key,env=OBELO_RELEASE_SIGNING_KEY \
#     --secret id=release_pub_key,env=OBELO_RELEASE_PUBLIC_KEY ...
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS sign-plugins
WORKDIR /src

COPY go.mod go.sum go.work* ./
COPY pluginapi/ ./pluginapi/
COPY pluginsdk/ ./pluginsdk/
COPY plugins/ ./plugins/
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY scripts/sign-bundled-plugins.sh ./scripts/
COPY --from=plugins /out/modules/ /out/modules/

ARG CACHE_EPOCH=""
RUN --mount=type=secret,id=release_sign_key \
    set -eu; \
    : "cache-epoch ${CACHE_EPOCH}"; \
    OBELO_RELEASE_SIGNING_KEY_FILE=/run/secrets/release_sign_key \
      sh ./scripts/sign-bundled-plugins.sh /out/modules; \
    ls -l /out/modules/

# ---------------------------------------------------------------------------
# Stage 3 — build: compile the Go binary for linux/amd64 with the embedded SPA
# and the embedded plugin modules.
# Runs on the native build platform and cross-compiles (pure Go, CGO disabled).
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src

# Module deps first (cached until go.mod/go.sum change).
#
# THIS REPOSITORY IS THREE GO MODULES (ADR-0059 decision 9): the server, the
# contract at ./pluginapi and the plugin SDK at ./pluginsdk, joined by go.work.
# The server's go.mod `replace`s the two at those directory paths, so they must be
# in the image BEFORE `go mod download` — a directory replace is resolved from the
# filesystem, and a missing directory is a module resolution error rather than a
# missing package one.
#
# This also fixes the image that could not be built from `main` at all: `internal`
# imports pluginapi and this stage never copied it (the PRD's problem statement,
# last bullet). Both are small and change rarely, so they sit with the module
# files rather than with the source tree, and the cached layer survives an
# ordinary edit under cmd/ or internal/.
#
# `go.work*` is a glob so go.work.sum comes along when it exists and the COPY
# still succeeds when it does not — go.work itself is committed, so the pattern
# always matches at least one file.
COPY go.mod go.sum go.work* ./
COPY pluginapi/ ./pluginapi/
COPY pluginsdk/ ./pluginsdk/
COPY plugins/ ./plugins/
RUN go mod download

# Source tree. `internal` carries the committed placeholder dist/index.html,
# which the next COPY overwrites with the real bundle from the web stage.
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web /src/internal/webui/dist/ ./internal/webui/dist/

# The Bundled plugins (ADR-0059), BEFORE the Go build, because internal/bundled
# embeds this directory with go:embed. It is gitignored, so the COPY above brought
# only its committed .keep marker; these are the modules the plugins stage
# compiled. See that stage for what happens without them, which is worse than a
# build failure.
COPY --from=sign-plugins /out/modules/ ./internal/bundled/modules/

# Default metadata credentials (ADR-0032), injected only for OFFICIAL image builds
# from CI secrets — ABSENT by default so a plain `docker build` bundles no keys and
# stays credential-free.
#
# The three CREDENTIALS are BuildKit secrets, not build args, and that distinction is
# load-bearing. As `ARG`s they tripped SecretsUsedInArgOrEnv, and while the leak that
# check warns about did not actually reach the final image (these live in the `build`
# stage; `runtime` only copies the binary out, so `docker history`/`docker inspect` on
# the shipped image showed nothing), two real exposures remained: the resolved values
# were written into BuildKit's build cache in plaintext — and would have been PUSHED by
# any `--cache-to type=registry` — and `--build-arg KEY=<plaintext>` puts the key in
# `ps` output, shell history, and one `set -x` away from a CI log.
#
# A `--mount=type=secret` file exists only for the duration of the RUN below: never a
# layer, never image metadata, never the cache. Secrets are `required=false` by default,
# so an unset one yields an absent file and an empty key — the credential-free default.
#
#   docker build -f docker/Dockerfile \
#     --secret id=tmdb_key,env=OBELO_BOOTSTRAP_TMDB_KEY \
#     --secret id=fanart_key,env=OBELO_BOOTSTRAP_FANART_KEY \
#     --secret id=app_enc_key,env=OBELO_APP_ENC_KEY \
#     --build-arg OBELO_ROTATION_URL=<https://host/v1/keys> \
#     -t obelo .
#
# The rotation URL stays an ARG on purpose: it is not a secret (the envelope it serves
# is ciphertext-only and the URL is public in the binary), it is injected only to keep
# the maintainer host out of the open-source repo. The RUNTIME override is the separate
# OBELO_KEY_ROTATION_URL env var.
ARG OBELO_ROTATION_URL=""

# RECOMMENDED alternative to the tmdb_key/fanart_key secrets: with this set, the build
# FETCHES the sealed rotation envelope from the URL (internal/rotation/cmd/fetchpayload),
# checks it decrypts under the app_enc_key secret (required), and embeds only the
# CIPHERTEXT payload. Only app_enc_key + this URL are needed. Setting it together with
# tmdb_key or fanart_key fails the build. Not a secret (a public, ciphertext-only URL).
# THE FETCHED ENVELOPE IS NOT PART OF THE CACHE KEY: a changed published envelope reuses
# the cached layer, so bump CACHE_EPOCH whenever the published envelope changes.
ARG OBELO_BOOTSTRAP_ENVELOPE_URL=""

# WHAT BUSTS THIS LAYER'S CACHE — read before a key rotation.
#
# Secret VALUES are deliberately excluded from BuildKit's cache key (that is the point
# of a secret). So rotating a key and rebuilding with no other change REUSES the cached
# `go build` layer and silently ships the OLD key, reporting success throughout. That is
# the same shape as the two failures CLAUDE.md records: a guard that passes because it
# did not run.
#
# CACHE_EPOCH is the fix and is referenced in the RUN body purely so it participates in
# the cache key. Bump it whenever an injected credential changes (a date is fine:
# --build-arg CACHE_EPOCH=2026-08-22). It is named for the MECHANISM, not for keys, and
# deliberately so: as `KEY_EPOCH` it tripped SecretsUsedInArgOrEnv on the substring
# "KEY" alone — a false positive, but one that would have re-taught everyone to ignore
# this file's warnings, which is how the real one hid. docs/runbooks/metadata-key-rotation.md instructs
# this at the point of rotation; `--no-cache-filter build` is the belt-and-suspenders
# alternative if you would rather not think about it.
ARG CACHE_EPOCH=""

# Release version stamped into internal/server.Version (matching Makefile's
# VERSION=<v>). Empty by default so dev builds keep server.Version's default.
ARG VERSION=""

# Static amd64 binary. -trimpath + -ldflags "-s -w" shrink it; no CGO needed. The
# resolved default credentials (empty unless the secrets are set) are NOT passed with
# -X: Go records the whole -ldflags string in the binary's build info, so `go version -m`
# would print them. internal/buildvalues/cmd/genbuildvalues (the same generator the
# Makefile runs) writes gitignored zz_buildvalues_gen.go files that rebuild each value
# at start-up from XOR-masked bytes and a random pad, and the trap below deletes them
# before this RUN ends, so they are in no layer. The provider keys keep their base64
# form; kAppEncKey and the rotation URL are stored verbatim.
#
# The masking is a SPEED BUMP, not secrecy: anyone running the image can read these
# back out of memory. That is ADR-0032's accepted tradeoff and the reason the key-
# rotation Worker exists at all. Nothing in this file changes that — the secret mounts
# above protect the BUILD HOST and the build cache, not the shipped artifact.
#
# `-tags tailscale` (ADR-0043) links the embedded Tailnet node, so the SHIPPED
# image can join the operator's Tailnet; a plain `go build` cannot, and that is
# deliberate. Nothing else about this image changes for it, and that is the point
# of choosing `tsnet` over an external daemon:
#
#   NO new capabilities. NO /dev/net/tun. NO NET_ADMIN. `USER obelo` stays.
#
# The node runs userspace WireGuard over a gVisor network stack inside the server
# process, which needs none of those. If a future change appears to need any of
# them, the approach is wrong — not this Dockerfile.
#
# THE OBELO RELEASE PUBLIC KEY (secret `release_pub_key`, ADR-0069) is injected the same
# way (generated, not -X). It is not confidential, but a mount keeps it out of ARG/ENV
# and `docker history` like its neighbours. When present this is a RELEASE build, and the guard below fails the
# build unless every embedded Bundled module verifies under it.
RUN --mount=type=secret,id=tmdb_key \
    --mount=type=secret,id=fanart_key \
    --mount=type=secret,id=app_enc_key \
    --mount=type=secret,id=release_pub_key \
    set -eu; \
    : "cache-epoch ${CACHE_EPOCH}"; \
    read_secret() { if [ -f "$1" ]; then cat "$1"; fi; }; \
    TMDB_KEY=$(read_secret /run/secrets/tmdb_key); \
    FANART_KEY=$(read_secret /run/secrets/fanart_key); \
    APP_ENC_KEY=$(read_secret /run/secrets/app_enc_key); \
    RELEASE_PUB=$(read_secret /run/secrets/release_pub_key); \
    ENVELOPE=""; \
    trap 'go run ./internal/buildvalues/cmd/genbuildvalues -clean' EXIT; \
    if [ -n "${OBELO_BOOTSTRAP_ENVELOPE_URL}" ]; then \
      if [ -n "${TMDB_KEY}${FANART_KEY}" ]; then \
        echo "ERROR: OBELO_BOOTSTRAP_ENVELOPE_URL cannot be combined with the tmdb_key/fanart_key secrets" >&2; exit 1; fi; \
      ENVELOPE=$(OBELO_BOOTSTRAP_ENVELOPE_URL="${OBELO_BOOTSTRAP_ENVELOPE_URL}" OBELO_APP_ENC_KEY="${APP_ENC_KEY}" go run ./internal/rotation/cmd/fetchpayload); \
    fi; \
    OBELO_RELEASE_PUBLIC_KEY="${RELEASE_PUB}" go run ./internal/bundled/cmd/checksigned; \
    OBELO_BOOTSTRAP_TMDB_KEY="${TMDB_KEY}" OBELO_BOOTSTRAP_FANART_KEY="${FANART_KEY}" \
    OBELO_APP_ENC_KEY="${APP_ENC_KEY}" OBELO_BOOTSTRAP_ENVELOPE="${ENVELOPE}" \
    OBELO_ROTATION_URL="${OBELO_ROTATION_URL}" OBELO_RELEASE_PUBLIC_KEY="${RELEASE_PUB}" \
    go run ./internal/buildvalues/cmd/genbuildvalues; \
    LDFLAGS="-s -w"; \
    if [ -n "${VERSION}" ]; then \
      LDFLAGS="${LDFLAGS} -X github.com/goozakdev/obelo-server/internal/server.Version=${VERSION}"; \
    fi; \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -tags tailscale -ldflags="${LDFLAGS}" \
      -o /out/obelo ./cmd/obelo

# ---------------------------------------------------------------------------
# Stage 4 — runtime: amd64 image with ffmpeg + the GPU userspace + the binary.
# The platform is pinned to a constant on purpose: it guarantees amd64 CONTENT —
# an amd64 Debian base to match the amd64 binary compiled above — even when built
# on an arm64 host. BuildKit's FromPlatformFlagConstDisallowed check flags this;
# the `# check=skip=` directive at the top of the file silences that ONE check,
# since the pin is the intended behaviour.
#
# THE PIN DOES NOT LABEL THE OUTPUT, AND YOU MUST STILL PASS `--platform` TO BUILD.
#
# `FROM --platform=` chooses this stage's BASE IMAGE. It does not set the platform
# BuildKit stamps on the resulting manifest DESCRIPTOR — that comes from the build
# request, which defaults to the build host. So on an arm64 machine:
#
#   docker build                          -> descriptor linux/arm64, config amd64
#   docker build --platform linux/amd64   -> descriptor linux/amd64, config amd64
#
# Both produce the IDENTICAL manifest; only the label differs. That split is why
# this hid for so long: `docker run` reads the CONFIG (amd64, so it works locally
# and even warns that the image is amd64), while `docker push` and `docker pull`
# select on the DESCRIPTOR (arm64, so the registry serves an "arm image" that is
# really amd64 bytes). Every local test passes while the published artifact is
# wrong — the same shape as the two failures in CLAUDE.md, for the third time.
#
# There is no Dockerfile-side fix; the output platform belongs to the build
# request. Release builds MUST pass `--platform linux/amd64`, and the check that
# catches a regression is `docker image ls --tree <tag>` — read the `└─` line, not
# `docker inspect .Architecture`, which is the field that lies. See docker/README.md.
#
# WHY DEBIAN AND NOT ALPINE (ADR-0042): the runtime base is glibc because NVENC
# requires it. Alpine's ffmpeg is built with NO h264_nvenc at all, so ADR-0009's
# setup-time detection could never validate step 1 (encoder compiled in) and
# OBELO_HARDWARE_ACCEL=nvenc always warned and fell back to CPU. Rebuilding
# ffmpeg would not have been enough: the NVIDIA Container Toolkit injects the
# HOST's glibc-linked driver libraries (libnvidia-encode.so, libcuda.so,
# nvidia-smi) into the container, and those cannot load into a musl process. A
# glibc base is the only way an NVIDIA card works here.
# ---------------------------------------------------------------------------
FROM --platform=linux/amd64 debian:trixie-slim AS runtime

ARG VERSION=""
ARG VCS_REF=""
LABEL org.opencontainers.image.title="Obelo" \
      org.opencontainers.image.description="Self-hosted media server for movies, TV, and music" \
      org.opencontainers.image.url="https://obelo.tv" \
      org.opencontainers.image.source="https://github.com/goozakdev/obelo-server" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${VCS_REF}"

# ffmpeg bundles ffprobe; ca-certificates for outbound HTTPS (TMDB/MusicBrainz);
# tzdata so scheduled scans honor the configured timezone.
#
# The rest is the GPU userspace for the backends ADR-0009 names. NVENC needs
# nothing installed — Debian's ffmpeg carries h264_nvenc and dlopen()s the
# driver the container toolkit injects at run time. VAAPI and QSV do: libva
# finds nothing without a VA DRIVER, and the previous Alpine image shipped
# libva with an EMPTY /usr/lib/dri, so those two backends failed their
# test-encode on every host regardless of the card fitted.
#   mesa-va-drivers       — AMD (radeonsi) + the Intel gallium fallback
#   intel-media-va-driver — Intel iHD, Gen8+ (the QSV/VAAPI path on modern Intel)
#   libvpl2               — the oneVPL dispatcher ffmpeg 7's h264_qsv links
#   libmfx-gen1.2         — the oneVPL GPU runtime the dispatcher then loads
#
# Pre-Gen8 Intel (the legacy i965 driver) is deliberately NOT installed: those
# parts are old enough that CPU libx264 is the realistic path, and iHD dropped
# them. Such a host validates nothing and falls back to CPU, as designed.
RUN set -eux; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      ffmpeg \
      ca-certificates \
      tzdata \
      mesa-va-drivers \
      intel-media-va-driver \
      libvpl2 \
      libmfx-gen1.2 \
      procps \
    ; \
    rm -rf /var/lib/apt/lists/*

# /dev/dri/renderD* is root:render 0660, so the unprivileged runtime user needs
# both groups to open a VAAPI/QSV device. `render` is not guaranteed to exist in
# a slim base, hence the create-if-missing. This only fixes the CONTAINER side:
# the host's render GID often differs, so the run docs still tell operators to
# pass --group-add with the host value.
RUN set -eux; \
    useradd --system --no-create-home --shell /usr/sbin/nologin --uid 10001 obelo; \
    getent group render >/dev/null || groupadd --system render; \
    usermod -aG video,render obelo

# NVIDIA Container Toolkit capability request (NVENC + nvidia-smi telemetry).
# `--gpus all` selects which DEVICES are visible but does NOT widen the driver
# capabilities, and the default set omits `video` — without which
# libnvidia-encode is never injected and h264_nvenc fails its test-encode even
# on a correctly configured host. `utility` is what puts nvidia-smi on PATH for
# the ADR-0029 GPU telemetry block. Harmless on non-NVIDIA hosts: with no NVIDIA
# runtime in play these are inert environment variables.
ENV NVIDIA_DRIVER_CAPABILITIES=compute,video,utility

COPY --from=build /out/obelo /usr/local/bin/obelo

# The single writable data dir (SQLite DB, artwork cache). Mount a volume here.
ENV OBELO_DATA_DIR=/data \
    OBELO_LISTEN_ADDR=:8080
RUN mkdir -p /data && chown obelo:obelo /data
VOLUME /data

USER obelo
EXPOSE 8080

ENTRYPOINT ["obelo"]

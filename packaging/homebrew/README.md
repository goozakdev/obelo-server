# Homebrew Packaging (`goozakdev/homebrew-tap`)

Obelo is distributed for both Apple Silicon (`arm64`) and Intel (`amd64`) Macs
via the Homebrew tap repository `goozakdev/homebrew-tap` (tapped as
`goozakdev/tap`).

This directory holds the formula template (`obelo.rb.tmpl`). Release automation
renders it with `scripts/render-homebrew-formula.sh` using the version and
SHA-256 digests of `obelo_<version>_darwin_arm64.tar.gz` and
`obelo_<version>_darwin_amd64.tar.gz`, and commits the rendered formula to
`Formula/obelo.rb` in `goozakdev/homebrew-tap`.

## Design Notes

- **Why the formula omits bundled `ffmpeg`/`ffprobe`:** The standalone
  `obelo_<version>_darwin_arm64.tar.gz` and
  `obelo_<version>_darwin_amd64.tar.gz` archives bundle static `ffmpeg` and
  `ffprobe` binaries for direct tarball users. The Homebrew formula intentionally
  installs only `bin.install "obelo"` and declares `depends_on "ffmpeg"` instead:
  installing the archive's `ffmpeg`/`ffprobe` into `bin/` would collide with
  Homebrew's own `ffmpeg` formula during `brew link`. Because `service` passes
  `PATH: std_service_path_env`, `launchd` resolves Homebrew's `ffmpeg` and
  `ffprobe` automatically.
- **Paths & upgrade safety:** `post_install` creates `$(brew --prefix)/var/obelo`
  (data directory) and `$(brew --prefix)/etc/obelo`, and writes a commented
  starter `$(brew --prefix)/etc/obelo/obelo.env` **only if it does not already
  exist**, so upgrades never overwrite user configuration.

## Tap Repository Layout (`goozakdev/homebrew-tap`)

Create a public GitHub repository named `goozakdev/homebrew-tap` with this
layout:

```text
goozakdev/homebrew-tap/
├── Formula/
│   └── obelo.rb
└── README.md
```

### Starter `README.md` for `goozakdev/homebrew-tap`

````markdown
# Obelo Homebrew Tap

Homebrew formula for [Obelo](https://github.com/goozakdev/obelo-server), a
self-hosted media server for movies, TV, and music (macOS Apple Silicon and Intel).

## Install

```sh
brew tap goozakdev/tap
brew install obelo
```

Or in one command:

```sh
brew install goozakdev/tap/obelo
```

## Run as a background service

```sh
brew services start obelo
```

Obelo listens on <http://localhost:8080> by default.

- Configuration: `$(brew --prefix)/etc/obelo/obelo.env`
- Data directory: `$(brew --prefix)/var/obelo`
- Logs: `$(brew --prefix)/var/log/obelo.log`

After editing `obelo.env`, restart the service:

```sh
brew services restart obelo
```

## Upgrade

```sh
brew update
brew upgrade obelo
brew services restart obelo
```
````

## GitHub Actions Secret (`HOMEBREW_TAP_TOKEN`)

For `.github/workflows/release.yml` in `goozakdev/obelo-server` to update
`Formula/obelo.rb` in `goozakdev/homebrew-tap` automatically on every `v*` tag:

1. In GitHub, open **Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token**.
2. Set:
   - **Resource owner:** `goozakdev`
   - **Repository access:** *Only select repositories* → `goozakdev/homebrew-tap`
   - **Repository permissions:** **Contents → Read and write** (leave all other permissions at *No access*)
3. Copy the generated token.
4. In `goozakdev/obelo-server`, open **Settings → Secrets and variables → Actions → New repository secret**, name it `HOMEBREW_TAP_TOKEN`, and paste the token.

## Rendering & Local Testing

### 1. Render the formula locally

```sh
scripts/render-homebrew-formula.sh 0.2.0 <arm64-sha256> <amd64-sha256> /tmp/obelo.rb
```

Omit the 4th argument (`[out-path]`) to write the rendered formula to stdout.
A leading `v` on the version (for example, `v0.2.0`) is accepted and stripped
automatically.

### 2. Validate syntax, style, and audit

```sh
ruby -wc /tmp/obelo.rb
HOMEBREW_NO_AUTO_UPDATE=1 brew style /tmp/obelo.rb
HOMEBREW_NO_AUTO_UPDATE=1 brew audit --formula /tmp/obelo.rb
```

You can also run the repository's self-test script (checks template rendering,
Ruby syntax, and argument validation):

```sh
scripts/test-homebrew-formula.sh
```

### 3. Test installation and `brew services` locally

Because the formula installs the prebuilt `darwin_arm64` (Apple Silicon) or
`darwin_amd64` (Intel) release archive, point a rendered formula at a published
release (or a local `file://` URL while testing an unreleased tarball) and
install it through a local tap or directly:

```sh
# Install from a rendered formula file (use --build-from-source when testing
# formula changes against a local/unbottled tarball):
HOMEBREW_NO_AUTO_UPDATE=1 brew install --build-from-source /tmp/obelo.rb

# Run the formula's smoke test (boots obelo on an ephemeral port and queries
# GET /api/v1/server):
HOMEBREW_NO_AUTO_UPDATE=1 brew test obelo

# Exercise the launchd service:
brew services start obelo
curl -fsS http://127.0.0.1:8080/api/v1/server
brew services stop obelo
```

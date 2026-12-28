# macOS Native Menu Bar App (`Obelo Server.app`)

Native Swift/AppKit menu bar wrapper for Obelo Server on macOS 13.0+ (Apple Silicon `arm64`).

## Layout

- `Info.plist.tmpl` — Bundle metadata template stamped at packaging time:
  - `__VERSION__` → `CFBundleShortVersionString` (e.g. `0.2.0`)
  - `__BUILD_VERSION__` → `CFBundleVersion` (e.g. `0.2.0`)
- `ObeloServerApp/` — Zero-dependency SwiftPM package:
  - `ObeloServerCore` — Pure Foundation/Darwin library (`obelo.env` parser matching `internal/config/envfile.go`, `LocalBrowserURL` resolver matching `internal/config/browser_url.go`, standardized macOS paths, first-run starter `obelo.env` creation, log rotation, and `obelo` process supervision).
  - `ObeloServerApp` — AppKit `LSUIElement` menu bar executable (`NSStatusBar`, single-instance enforcement, `SMAppService.mainApp` Start at Login, graceful shutdown).
  - `ObeloServerCoreTests` — Unit tests for `ObeloServerCore`.

## Expected `.app` Bundle Structure

```text
Obelo Server.app/
└── Contents/
    ├── Info.plist                      (from packaging/macos/Info.plist.tmpl)
    ├── MacOS/
    │   ├── Obelo Server                (built from ObeloServerApp)
    │   ├── obelo                       (Go server binary)
    │   ├── ffmpeg                      (bundled static arm64 ffmpeg)
    │   └── ffprobe                     (bundled static arm64 ffprobe)
    └── Resources/
        ├── AppIcon.icns                (from packaging/assets/AppIcon.icns)
        ├── MenuBarIconTemplate.png     (from packaging/assets/)
        ├── MenuBarIconTemplate@2x.png  (from packaging/assets/)
        ├── MenuBarIconTemplate@3x.png  (from packaging/assets/)
        ├── LICENSE                     (from darwin release payload)
        ├── README.md                   (from darwin release payload)
        ├── FFMPEG-LICENSE.txt          (from darwin release payload)
        ├── FFMPEG-VERSIONS.txt         (from darwin release payload)
        └── FFMPEG-SOURCE.txt           (from darwin release payload)
```

Placing `obelo`, `ffmpeg`, and `ffprobe` side-by-side inside `Contents/MacOS/` allows `obelo` (`cmd/obelo/bundledtools_bundle.go`) to automatically prepend `Contents/MacOS` to `PATH`.

## Standardized macOS Paths

- **Support / Config Directory**: `~/Library/Application Support/Obelo`
- **Data Directory**: `~/Library/Application Support/Obelo/data`
- **Env File**: `~/Library/Application Support/Obelo/obelo.env` (created with commented defaults on first launch if absent; never overwritten)
- **Logs Directory**: `~/Library/Logs/Obelo`
- **Log File**: `~/Library/Logs/Obelo/obelo.log` (rotated to `obelo.log.1` on launch when larger than 10 MiB)

## Building & Testing

```sh
cd packaging/macos/ObeloServerApp
swift test
swift build -c release --arch arm64
```

Locate the built release executable portably across SwiftPM versions via:

```sh
"$(swift build -c release --arch arm64 --show-bin-path)/ObeloServerApp"
```

(copied to `Obelo Server.app/Contents/MacOS/Obelo Server` during bundle assembly).

## Packaging a `.dmg`

`scripts/package-macos-dmg.sh` builds `ObeloServerApp`, assembles `Obelo Server.app`,
optionally signs inside-out with an ephemeral keychain, creates
`obelo_<version>_darwin_arm64.dmg` (via `create-dmg`, or `hdiutil` locally when
`OBELO_ALLOW_HDIUTIL_FALLBACK=1`), and signs, notarizes, staples, and verifies the `.dmg`
when all five `OBELO_APPLE_*` secrets are set:

```sh
# From a darwin release tarball produced by scripts/package-release.sh:
scripts/package-macos-dmg.sh 0.2.0 dist/obelo_0.2.0_darwin_arm64.tar.gz dist

# Local dry-run without create-dmg installed:
OBELO_ALLOW_HDIUTIL_FALLBACK=1 \
  scripts/package-macos-dmg.sh 0.2.0 dist/obelo_0.2.0_darwin_arm64.tar.gz dist

# Run the packaging self-test:
scripts/test-package-macos-dmg.sh
```

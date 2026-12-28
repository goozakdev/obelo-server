# Obelo Packaging Visual Assets

Canonical desktop packaging icons for Obelo Server, derived from the brand mark
in [`web/public/favicon.svg`](../../web/public/favicon.svg) (`#c0d94a` lime disc
with `#2A2724` play triangle, 9.4:1 contrast).

## Asset Manifest

### Source SVGs

| File | Canvas | Purpose |
| --- | --- | --- |
| `obelo-icon.svg` | `100x100` viewBox (full-bleed) | Source for Windows `obelo.ico` (executable resource, system tray, installer). |
| `obelo-macos-icon.svg` | `1024x1024` (~10% HIG margin) | Source for macOS `AppIcon.icns` (`824px` circular optical body centered in a `1024x1024` canvas with a soft drop shadow matching macOS Big Sur+ icon sizing). |
| `menubar-template.svg` | `18x18` (`16pt` disc, `1pt` margin) | Source for macOS `NSStatusBar` menu bar template PNGs. Single `#000000` compound `<path>` with `fill-rule="evenodd"` transparent play-triangle cutout. |

### Generated Binary Assets

| File | Format / Dimensions | Consumers |
| --- | --- | --- |
| `obelo.ico` | Multi-resolution Windows ICO: `16`, `24`, `32`, `48`, `64`, `128` px (32-bit BGRA DIB + 1bpp AND mask) and `256` px (8-bit RGBA PNG) | Windows `.syso` binary resource (`obelo.exe`), Windows system tray icon, Inno Setup installer/uninstaller |
| `AppIcon.icns` | macOS ICNS generated via `iconutil -c icns` with all 10 standard `.iconset` slots (`16x16`, `16x16@2x`, `32x32`, `32x32@2x`, `128x128`, `128x128@2x`, `256x256`, `256x256@2x`, `512x512`, `512x512@2x`) | `Obelo Server.app/Contents/Resources/AppIcon.icns`, Finder/Dock/Spotlight icon, DMG volume icon |
| `MenuBarIconTemplate.png` | `18x18` 8-bit RGBA PNG (`#000000` RGB + anti-aliased alpha, transparent cutout & corners) | macOS menu bar extra `@1x` (`NSStatusBar` template image) |
| `MenuBarIconTemplate@2x.png` | `36x36` 8-bit RGBA PNG (`#000000` RGB + anti-aliased alpha) | macOS menu bar extra `@2x` Retina |
| `MenuBarIconTemplate@3x.png` | `54x54` 8-bit RGBA PNG (`#000000` RGB + anti-aliased alpha) | macOS menu bar extra `@3x` Retina |

> **AppKit note:** The `*Template.png` naming convention tells macOS AppKit
> (`NSImage(named: "MenuBarIconTemplate")`) to automatically select `@1x`/`@2x`/`@3x`
> and treat the image as a template (`isTemplate = true`), tinting opaque pixels
> dark on light menu bars and light on dark menu bars while leaving the play
> triangle cleanly cut out.

## Regenerating Assets

Run the POSIX generation script from the repository root (or inside `packaging/assets/`):

```sh
./packaging/assets/generate-icons.sh
```

### Prerequisites & Overrides

- **`python3`** (required, standard library only): packs `obelo.ico`, normalizes
  template PNG channels, and provides a built-in supersampled analytical SVG
  rasterizer when no external SVG CLI is installed.
- **SVG rasterizer** (optional): automatically uses `rsvg-convert`
  (`brew install librsvg` / `apt install librsvg2-bin`), `resvg`, `inkscape`,
  or `magick` if available on `PATH`, otherwise falls back to `python3`. Override
  explicitly with `OBELO_SVG_RENDERER=rsvg-convert|resvg|inkscape|magick|python`.
- **`iconutil`** (macOS built-in): used on macOS to assemble `AppIcon.icns` from
  a standard `.iconset` directory. On non-macOS hosts, the script falls back to a
  pure-Python `.icns` container packer; run on macOS with `iconutil` before
  committing release assets.

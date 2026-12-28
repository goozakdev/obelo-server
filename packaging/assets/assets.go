// Package assets embeds canonical visual assets used by desktop packaging
// targets (for example the Windows tray icon and .syso executable resources).
package assets

import _ "embed"

// WindowsICO holds the canonical multi-resolution Windows .ico file
// (16..128 px BGRA DIBs + 256 px RGBA PNG) embedded directly from obelo.ico.
//
//go:embed obelo.ico
var WindowsICO []byte

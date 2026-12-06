//go:build wasm

// Command lrclib is the Obelo LRCLIB Bundled plugin's WebAssembly module.
//
// It is built by `make plugins` with the reference plugin's own command:
//
//	GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 GOFLAGS= go build -buildmode=c-shared
//
// Serving happens in init() and not main(): a -buildmode=c-shared wasip1 module is
// a WASI reactor, and main.main is never called.
//
// The Host is a bare Sandbox, as OpenSubtitles': a lyrics ask is one request, or
// two, made because someone opened a track's lyrics. No pass walks a library
// through it, so there is nothing for a PacedHost to pace.
package main

import (
	"github.com/goozakdev/obelo-server/plugins/lrclib/lrclib"
	"github.com/goozakdev/obelo-server/pluginsdk"
	"github.com/goozakdev/obelo-server/pluginsdk/lyric"
)

// main is never called. It exists because a Go program needs one.
func main() {}

func init() {
	lyric.Serve(lrclib.New(pluginsdk.Sandbox()))
}

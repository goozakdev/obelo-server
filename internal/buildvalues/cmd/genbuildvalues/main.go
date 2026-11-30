// Command genbuildvalues writes (or, with -clean, removes) the generated files that
// carry an official build's values (see internal/buildvalues). It reads the values from
// the environment, never from argv:
//
//	OBELO_BOOTSTRAP_TMDB_KEY, OBELO_BOOTSTRAP_FANART_KEY, OBELO_APP_ENC_KEY,
//	OBELO_BOOTSTRAP_ENVELOPE (the already-fetched ciphertext payload),
//	OBELO_ROTATION_URL, OBELO_RELEASE_PUBLIC_KEY
//
// It must run from the repository root (the Makefile and the Dockerfile do).
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/goozakdev/obelo-server/internal/buildvalues"
)

func main() {
	clean := flag.Bool("clean", false, "remove the generated files instead of writing them")
	flag.Parse()
	var err error
	if *clean {
		err = buildvalues.Clean(".")
	} else {
		err = buildvalues.Generate(".", os.Getenv, buildvalues.Random)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: genbuildvalues: %v\n", err)
		os.Exit(1)
	}
}

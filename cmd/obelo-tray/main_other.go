//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	_, _ = fmt.Fprintln(os.Stderr, "obelo-tray is the Windows system tray wrapper for Obelo Media Server and only runs on Windows.")
	os.Exit(1)
}

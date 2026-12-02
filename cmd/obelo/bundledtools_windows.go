package main

import (
	"os"
	"path/filepath"
)

// useBundledTools puts the directory holding obelo.exe on PATH when the Windows
// release zip's ffmpeg.exe sits beside it. The ffmpeg and ffprobe call sites look the
// bare names up on PATH, so this is the whole integration. A failure to locate the
// executable leaves PATH untouched and the server falls back to whatever is installed.
func useBundledTools() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	exists := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	if path, changed := bundledToolsPATH(filepath.Dir(exe), os.Getenv("PATH"), filepath.ListSeparator, string(filepath.Separator), exists); changed {
		os.Setenv("PATH", path)
	}
}

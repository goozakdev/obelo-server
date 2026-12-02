//go:build windows || darwin

package main

import (
	"os"
	"path/filepath"
	"runtime"
)

// useBundledTools puts the directory holding the server binary on PATH when the
// release archive's ffmpeg (ffmpeg.exe on Windows, ffmpeg on darwin) sits beside it.
// The ffmpeg and ffprobe call sites look the bare names up on PATH, so this is the
// whole integration. A symlinked binary is resolved first, so the ffmpeg beside the
// real file is found. A failure to locate the executable leaves PATH untouched and the
// server falls back to whatever is installed.
func useBundledTools() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	tool := "ffmpeg"
	if runtime.GOOS == "windows" {
		tool = "ffmpeg.exe"
	}
	exists := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	if path, changed := bundledToolsPATH(filepath.Dir(exe), os.Getenv("PATH"), tool, filepath.ListSeparator, string(filepath.Separator), exists); changed {
		os.Setenv("PATH", path)
	}
}

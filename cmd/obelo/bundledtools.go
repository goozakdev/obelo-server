package main

import "strings"

// bundledToolsPATH decides whether exeDir (the directory holding the server binary)
// belongs at the front of PATH so the ffmpeg and ffprobe shipped beside it are found
// by the bare-name lookups. It returns the new PATH and true only when the tool file
// (ffmpeg.exe on Windows, ffmpeg on darwin) exists in exeDir and exeDir is not already
// the first entry. listSep and pathSep are the PATH-list and path-element separators,
// passed in so the logic is testable on any OS.
func bundledToolsPATH(exeDir, currentPATH, tool string, listSep rune, pathSep string, exists func(string) bool) (string, bool) {
	if !exists(strings.TrimSuffix(exeDir, pathSep) + pathSep + tool) {
		return currentPATH, false
	}
	sep := string(listSep)
	if currentPATH == "" {
		return exeDir, true
	}
	if first, _, _ := strings.Cut(currentPATH, sep); first == exeDir {
		return currentPATH, false
	}
	return exeDir + sep + currentPATH, true
}

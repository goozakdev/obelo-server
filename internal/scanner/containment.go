package scanner

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/goozakdev/obelo-server/internal/store"
)

func libraryRootPaths(lib store.Library) []string {
	out := make([]string, 0, len(lib.Roots))
	for _, r := range lib.Roots {
		if r.Path != "" {
			out = append(out, r.Path)
		}
	}
	return out
}

// isContainedRegularFile reports whether path resolves (after following any
// symlinks) to a regular file strictly inside at least one of roots. A symlink
// pointing outside every library root, or to a non-regular file (FIFO, socket,
// directory), returns false so the scanner never records it as local artwork or
// a sidecar subtitle.
func isContainedRegularFile(roots []string, path string) bool {
	if len(roots) == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		rroot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if isStrictlyUnder(rroot, resolved) {
			return true
		}
	}
	return false
}

func isStrictlyUnder(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

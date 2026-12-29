//go:build unix

package api

import (
	"errors"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func isHiddenDir(_, name string) bool {
	return strings.HasPrefix(name, ".")
}

func isVirtualRootRequest(_ bool, _ string) bool {
	return false
}

func listVirtualRoot() filesystemDirectoriesResponse {
	// Unused on POSIX: there is no virtual root above "/".
	return filesystemDirectoriesResponse{
		Roots:       filesystemRoots(),
		Directories: []filesystemDirEntryJSON{},
	}
}

func defaultBrowsePath() string {
	if home, ok := resolveHomeDir(); ok {
		return home
	}
	return "/"
}

func parentDir(cleanPath string) *string {
	p := filepath.Dir(cleanPath)
	if p == cleanPath {
		return nil
	}
	return &p
}

func filesystemRoots() []filesystemRootJSON {
	roots := make([]filesystemRootJSON, 0, 2)
	hasRoot := false
	if home, ok := resolveHomeDir(); ok {
		roots = append(roots, filesystemRootJSON{
			Label: "Home",
			Path:  home,
		})
		if home == "/" {
			hasRoot = true
		}
	}
	if !hasRoot {
		roots = append(roots, filesystemRootJSON{
			Label: "/",
			Path:  "/",
		})
	}
	return roots
}

// isDirReadable checks whether the current OS user has read and traverse
// permission on dirPath without opening it (avoiding blocking autofs mounts
// such as /home on macOS or triggering TCC prompts for sibling folders).
func isDirReadable(dirPath string) bool {
	return unix.Access(dirPath, unix.R_OK|unix.X_OK) == nil
}

func isNotDirErr(err error) bool {
	return errors.Is(err, syscall.ENOTDIR)
}

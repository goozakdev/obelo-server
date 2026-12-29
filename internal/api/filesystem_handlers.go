package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// filesystemDirectoriesResponse is the camelCase JSON shape of
// GET /api/v1/filesystem/directories.
type filesystemDirectoriesResponse struct {
	Path        string                   `json:"path"`
	Parent      *string                  `json:"parent,omitempty"`
	Roots       []filesystemRootJSON     `json:"roots"`
	Directories []filesystemDirEntryJSON `json:"directories"`
}

// filesystemRootJSON is a quick-navigation shortcut (e.g. Home, "/", or a
// Windows drive root).
type filesystemRootJSON struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// filesystemDirEntryJSON describes one child directory of the browsed path.
type filesystemDirEntryJSON struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Readable bool   `json:"readable"`
}

// handleFilesystemDirectories serves GET /api/v1/filesystem/directories. It
// lists subdirectories on the server host strictly under the OS permissions of
// the user running obelo-server.
func handleFilesystemDirectories() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		showHidden, ok := parseShowHidden(q.Get("showHidden"))
		if !ok {
			writeError(w, http.StatusBadRequest, codeBadRequest,
				"showHidden must be true, false, 1, or 0", nil)
			return
		}

		hasPath := q.Has("path")
		rawPath := q.Get("path")

		if strings.ContainsRune(rawPath, 0) {
			writeError(w, http.StatusBadRequest, codeBadRequest, "invalid path", nil)
			return
		}

		var target string
		if rawPath == "" {
			if isVirtualRootRequest(hasPath, rawPath) {
				writeJSON(w, http.StatusOK, listVirtualRoot())
				return
			}
			target = defaultBrowsePath()
			if target == "" {
				writeJSON(w, http.StatusOK, listVirtualRoot())
				return
			}
		} else {
			if !filepath.IsAbs(rawPath) {
				writeError(w, http.StatusBadRequest, codeBadRequest,
					"path must be an absolute path", nil)
				return
			}
			target = filepath.Clean(rawPath)
		}

		resp, status, code, msg := listDirectory(target, showHidden)
		if status != http.StatusOK {
			writeError(w, status, code, msg, nil)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func parseShowHidden(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "false", "0":
		return false, true
	case "true", "1":
		return true, true
	default:
		return false, false
	}
}

func listDirectory(cleanPath string, showHidden bool) (filesystemDirectoriesResponse, int, string, string) {
	info, err := os.Stat(cleanPath)
	if err != nil {
		status, code, msg := mapFilesystemError(err)
		return filesystemDirectoriesResponse{}, status, code, msg
	}
	if !info.IsDir() {
		return filesystemDirectoriesResponse{}, http.StatusBadRequest, codeBadRequest, "path is not a directory"
	}

	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		status, code, msg := mapFilesystemError(err)
		return filesystemDirectoriesResponse{}, status, code, msg
	}

	dirs := make([]filesystemDirEntryJSON, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(cleanPath, name)

		isDir := entry.IsDir()
		if !isDir {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			targetInfo, statErr := os.Stat(fullPath)
			if statErr != nil || !targetInfo.IsDir() {
				continue
			}
		}

		if !showHidden && isHiddenDir(fullPath, name) {
			continue
		}

		dirs = append(dirs, filesystemDirEntryJSON{
			Name:     name,
			Path:     fullPath,
			Readable: isDirReadable(fullPath),
		})
	}

	slices.SortFunc(dirs, func(a, b filesystemDirEntryJSON) int {
		if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Name, b.Name)
	})

	return filesystemDirectoriesResponse{
		Path:        cleanPath,
		Parent:      parentDir(cleanPath),
		Roots:       filesystemRoots(),
		Directories: dirs,
	}, http.StatusOK, "", ""
}

func mapFilesystemError(err error) (int, string, string) {
	switch {
	case errors.Is(err, os.ErrPermission):
		return http.StatusForbidden, codeForbidden, "permission denied"
	case errors.Is(err, os.ErrNotExist), isNotDirErr(err):
		return http.StatusNotFound, codeNotFound, "directory not found"
	default:
		return http.StatusInternalServerError, codeInternal, "failed to read directory"
	}
}

// resolveHomeDir returns the server user's normalized home directory if it can
// be resolved, exists as a directory, and is readable by the current OS user.
func resolveHomeDir() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	home = filepath.Clean(home)
	if !filepath.IsAbs(home) {
		return "", false
	}
	info, err := os.Stat(home)
	if err != nil || !info.IsDir() {
		return "", false
	}
	if !isDirReadable(home) {
		return "", false
	}
	return home, true
}

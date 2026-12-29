//go:build windows

package api

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	kernel32DLL         = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrive = kernel32DLL.NewProc("GetLogicalDrives")
)

func isHiddenDir(fullPath, name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	p, err := syscall.UTF16PtrFromString(fullPath)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(p)
	if err != nil {
		return false
	}
	return attrs&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}

// isVirtualRootRequest returns true when the caller explicitly passed ?path=
// (empty) on Windows, which addresses the virtual drives-list level above drive
// roots like C:\.
func isVirtualRootRequest(hasPath bool, rawPath string) bool {
	return hasPath && rawPath == ""
}

func listVirtualRoot() filesystemDirectoriesResponse {
	drives := windowsDriveRoots()
	dirs := make([]filesystemDirEntryJSON, 0, len(drives))
	for _, drive := range drives {
		dirs = append(dirs, filesystemDirEntryJSON{
			Name:     drive,
			Path:     drive,
			Readable: isDirReadable(drive),
		})
	}
	return filesystemDirectoriesResponse{
		Path:        "",
		Parent:      nil,
		Roots:       filesystemRoots(),
		Directories: dirs,
	}
}

func defaultBrowsePath() string {
	if home, ok := resolveHomeDir(); ok {
		return home
	}
	return ""
}

func parentDir(cleanPath string) *string {
	if cleanPath == "" {
		return nil
	}
	p := filepath.Dir(cleanPath)
	if p == cleanPath {
		if isWindowsDriveRoot(cleanPath) {
			empty := ""
			return &empty
		}
		return nil
	}
	return &p
}

func isWindowsDriveRoot(cleanPath string) bool {
	if len(cleanPath) != 3 {
		return false
	}
	c := cleanPath[0]
	isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	return isLetter && cleanPath[1] == ':' && (cleanPath[2] == '\\' || cleanPath[2] == '/')
}

func filesystemRoots() []filesystemRootJSON {
	roots := make([]filesystemRootJSON, 0, 4)
	seen := make(map[string]bool)
	if home, ok := resolveHomeDir(); ok {
		roots = append(roots, filesystemRootJSON{
			Label: "Home",
			Path:  home,
		})
		seen[strings.ToLower(home)] = true
	}
	for _, drive := range windowsDriveRoots() {
		key := strings.ToLower(drive)
		if seen[key] {
			continue
		}
		seen[key] = true
		roots = append(roots, filesystemRootJSON{
			Label: drive,
			Path:  drive,
		})
	}
	return roots
}

func windowsDriveRoots() []string {
	drives := make([]string, 0, 4)
	r1, _, _ := procGetLogicalDrive.Call()
	mask := uint32(r1)
	if mask != 0 {
		for i := 0; i < 26; i++ {
			if mask&(1<<uint(i)) != 0 {
				drives = append(drives, string(rune('A'+i))+":\\")
			}
		}
		return drives
	}
	for c := 'A'; c <= 'Z'; c++ {
		drive := string(c) + ":\\"
		if _, err := os.Stat(drive); err == nil {
			drives = append(drives, drive)
		}
	}
	return drives
}

func isDirReadable(dirPath string) bool {
	f, err := os.Open(dirPath)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}

func isNotDirErr(err error) bool {
	// ERROR_PATH_NOT_FOUND (3) or ERROR_DIRECTORY (267) on Windows.
	const errorDirectory syscall.Errno = 267
	return errors.Is(err, syscall.ERROR_PATH_NOT_FOUND) || errors.Is(err, errorDirectory)
}

package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

const filesystemDirsPath = "/api/v1/filesystem/directories"

type filesystemDirsView struct {
	Path        string                   `json:"path"`
	Parent      *string                  `json:"parent"`
	Roots       []filesystemRootView     `json:"roots"`
	Directories []filesystemDirEntryView `json:"directories"`
}

type filesystemRootView struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type filesystemDirEntryView struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Readable bool   `json:"readable"`
}

func filesystemURL(pathVal string, extra ...string) string {
	q := url.Values{}
	if pathVal != "" {
		q.Set("path", pathVal)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	if len(q) == 0 {
		return filesystemDirsPath
	}
	return filesystemDirsPath + "?" + q.Encode()
}

func TestFilesystemDirectoriesAuthAndRoles(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	srv.CreateMember("alice", "pw12345678")
	member := srv.LoginAs("alice", "pw12345678")

	var remoteUser struct {
		ID string `json:"id"`
	}
	if status, body := srv.JSON(http.MethodPost, "/api/v1/users", admin,
		map[string]any{"username": "peer-server", "role": "remote"}, &remoteUser); status != http.StatusCreated {
		t.Fatalf("create remote user = %d, want 201; body: %s", status, body)
	}
	remote := srv.IssueTokenForUser(remoteUser.ID, "peer-client-id")

	dir := t.TempDir()
	target := filesystemURL(dir)

	t.Run("unauthenticated returns 401", func(t *testing.T) {
		resp := srv.Do(http.MethodGet, target, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
		if got := resp.Header.Get("WWW-Authenticate"); got != "Bearer" {
			t.Errorf("WWW-Authenticate = %q, want Bearer", got)
		}
		var env errorEnvelope
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			t.Fatalf("decode error envelope: %v", err)
		}
		if env.Error.Code != "UNAUTHORIZED" {
			t.Errorf("error.code = %q, want UNAUTHORIZED", env.Error.Code)
		}
	})

	t.Run("member returns 403", func(t *testing.T) {
		var env errorEnvelope
		status, body := srv.AuthGET(target, member, &env)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body: %s", status, body)
		}
		if env.Error.Code != "FORBIDDEN" {
			t.Errorf("error.code = %q, want FORBIDDEN", env.Error.Code)
		}
	})

	t.Run("remote returns 403", func(t *testing.T) {
		var env errorEnvelope
		status, body := srv.AuthGET(target, remote, &env)
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body: %s", status, body)
		}
		if env.Error.Code != "FORBIDDEN" {
			t.Errorf("error.code = %q, want FORBIDDEN", env.Error.Code)
		}
	})

	t.Run("admin returns 200", func(t *testing.T) {
		var got filesystemDirsView
		status, body := srv.AuthGET(target, admin, &got)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", status, body)
		}
		if got.Path != filepath.Clean(dir) {
			t.Errorf("path = %q, want %q", got.Path, filepath.Clean(dir))
		}
	})
}

func TestFilesystemDirectoriesMethodNotAllowed(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			req, err := http.NewRequest(method, srv.URL(filesystemDirsPath), nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+admin)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("do request: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s status = %d, want 405", method, resp.StatusCode)
			}
			if allow := resp.Header.Get("Allow"); allow != http.MethodGet {
				t.Errorf("%s Allow = %q, want GET", method, allow)
			}
			var env errorEnvelope
			if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
				t.Fatalf("decode error envelope: %v", err)
			}
			if env.Error.Code != "METHOD_NOT_ALLOWED" {
				t.Errorf("error.code = %q, want METHOD_NOT_ALLOWED", env.Error.Code)
			}
		})
	}
}

func TestFilesystemDirectoriesDefaultPathAndRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX HOME env semantics")
	}

	t.Run("omitted path resolves to readable HOME with roots", func(t *testing.T) {
		fakeHome := t.TempDir()
		if err := os.Mkdir(filepath.Join(fakeHome, "Media"), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		t.Setenv("HOME", fakeHome)

		srv := testharness.New(t)
		admin := adminToken(t, srv)

		var got filesystemDirsView
		status, body := srv.AuthGET(filesystemDirsPath, admin, &got)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", status, body)
		}
		if got.Path != filepath.Clean(fakeHome) {
			t.Errorf("path = %q, want %q", got.Path, filepath.Clean(fakeHome))
		}
		if len(got.Roots) != 2 {
			t.Fatalf("roots = %+v, want 2 entries (Home and /)", got.Roots)
		}
		if got.Roots[0] != (filesystemRootView{Label: "Home", Path: filepath.Clean(fakeHome)}) {
			t.Errorf("roots[0] = %+v, want Home=%s", got.Roots[0], filepath.Clean(fakeHome))
		}
		if got.Roots[1] != (filesystemRootView{Label: "/", Path: "/"}) {
			t.Errorf("roots[1] = %+v, want /", got.Roots[1])
		}
		if len(got.Directories) != 1 || got.Directories[0].Name != "Media" {
			t.Errorf("directories = %+v, want [Media]", got.Directories)
		}

		// Empty ?path= also defaults to Home on POSIX.
		var gotEmpty filesystemDirsView
		status, body = srv.AuthGET(filesystemDirsPath+"?path=", admin, &gotEmpty)
		if status != http.StatusOK {
			t.Fatalf("empty path status = %d, want 200; body: %s", status, body)
		}
		if gotEmpty.Path != filepath.Clean(fakeHome) {
			t.Errorf("empty path resolved to %q, want %q", gotEmpty.Path, filepath.Clean(fakeHome))
		}
	})

	t.Run("falls back to root when HOME is missing", func(t *testing.T) {
		t.Setenv("HOME", filepath.Join(t.TempDir(), "does-not-exist"))

		srv := testharness.New(t)
		admin := adminToken(t, srv)

		var got filesystemDirsView
		status, body := srv.AuthGET(filesystemDirsPath, admin, &got)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", status, body)
		}
		if got.Path != "/" {
			t.Errorf("path = %q, want /", got.Path)
		}
		if got.Parent != nil {
			t.Errorf("parent = %q, want nil at /", *got.Parent)
		}
		if len(got.Roots) != 1 || got.Roots[0] != (filesystemRootView{Label: "/", Path: "/"}) {
			t.Errorf("roots = %+v, want single / root", got.Roots)
		}
	})

	t.Run("deduplicates roots when HOME is /", func(t *testing.T) {
		t.Setenv("HOME", "/")

		srv := testharness.New(t)
		admin := adminToken(t, srv)

		var got filesystemDirsView
		status, body := srv.AuthGET(filesystemDirsPath, admin, &got)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200; body: %s", status, body)
		}
		if got.Path != "/" {
			t.Errorf("path = %q, want /", got.Path)
		}
		if len(got.Roots) != 1 || got.Roots[0].Path != "/" {
			t.Errorf("roots = %+v, want deduplicated single / entry", got.Roots)
		}
	})
}

func TestFilesystemDirectoriesListingSortingAndSymlinks(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	root := t.TempDir()
	targetDir := t.TempDir()

	// Create subdirectories with mixed case to verify case-insensitive sort.
	for _, name := range []string{"zeta", "Beta", "alpha", "Delta"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}
	// Regular files must never appear.
	regularFile := filepath.Join(root, "movie.mkv")
	if err := os.WriteFile(regularFile, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	// Symlink to directory -> included.
	if err := os.Symlink(targetDir, filepath.Join(root, "charlie-link")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	// Symlink to regular file -> excluded.
	if err := os.Symlink(regularFile, filepath.Join(root, "file-link")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	// Broken symlink -> excluded.
	if err := os.Symlink(filepath.Join(root, "no-such-target"), filepath.Join(root, "broken-link")); err != nil {
		t.Fatalf("broken symlink: %v", err)
	}
	// Symlink loop -> excluded without error.
	if err := os.Symlink(filepath.Join(root, "loop-b"), filepath.Join(root, "loop-a")); err != nil {
		t.Fatalf("loop-a: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "loop-a"), filepath.Join(root, "loop-b")); err != nil {
		t.Fatalf("loop-b: %v", err)
	}

	// Pass an uncleaned path with trailing slash and redundant ".." to verify normalization.
	uncleaned := filepath.Join(root, "alpha", "..") + string(os.PathSeparator)
	var got filesystemDirsView
	status, body := srv.AuthGET(filesystemURL(uncleaned), admin, &got)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", status, body)
	}

	if got.Path != filepath.Clean(root) {
		t.Errorf("path = %q, want %q", got.Path, filepath.Clean(root))
	}
	wantNames := []string{"alpha", "Beta", "charlie-link", "Delta", "zeta"}
	if len(got.Directories) != len(wantNames) {
		t.Fatalf("directories = %+v, want names %v", got.Directories, wantNames)
	}
	for i, wantName := range wantNames {
		d := got.Directories[i]
		if d.Name != wantName {
			t.Errorf("directories[%d].name = %q, want %q", i, d.Name, wantName)
		}
		wantPath := filepath.Join(filepath.Clean(root), wantName)
		if d.Path != wantPath {
			t.Errorf("directories[%d].path = %q, want %q", i, d.Path, wantPath)
		}
		if !d.Readable {
			t.Errorf("directories[%d].readable = false, want true", i)
		}
	}

	// Exact-case tie-break when the underlying filesystem is case-sensitive.
	caseDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(caseDir, "media"), 0o755); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	if err := os.Mkdir(filepath.Join(caseDir, "Media"), 0o755); err == nil {
		var caseGot filesystemDirsView
		status, body = srv.AuthGET(filesystemURL(caseDir), admin, &caseGot)
		if status != http.StatusOK {
			t.Fatalf("case-sensitive status = %d; body: %s", status, body)
		}
		if len(caseGot.Directories) != 2 || caseGot.Directories[0].Name != "Media" || caseGot.Directories[1].Name != "media" {
			t.Errorf("exact-case tie-break = %+v, want [Media, media]", caseGot.Directories)
		}
	}

	// Empty directory emits [] rather than null.
	emptyDir := t.TempDir()
	status, rawBody := srv.AuthGET(filesystemURL(emptyDir), admin, nil)
	if status != http.StatusOK {
		t.Fatalf("empty dir status = %d; body: %s", status, rawBody)
	}
	if !bytes.Contains(rawBody, []byte(`"directories":[]`)) {
		t.Errorf("empty dir response should contain \"directories\":[], got: %s", rawBody)
	}
}

func TestFilesystemDirectoriesShowHidden(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	dir := t.TempDir()
	for _, name := range []string{"Movies", ".config", ".cache"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}

	cases := []struct {
		name      string
		extra     []string
		wantNames []string
	}{
		{name: "default omits hidden", extra: nil, wantNames: []string{"Movies"}},
		{name: "showHidden=false omits hidden", extra: []string{"showHidden", "false"}, wantNames: []string{"Movies"}},
		{name: "showHidden=0 omits hidden", extra: []string{"showHidden", "0"}, wantNames: []string{"Movies"}},
		{name: "showHidden=true includes hidden", extra: []string{"showHidden", "true"}, wantNames: []string{".cache", ".config", "Movies"}},
		{name: "showHidden=1 includes hidden", extra: []string{"showHidden", "1"}, wantNames: []string{".cache", ".config", "Movies"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got filesystemDirsView
			status, body := srv.AuthGET(filesystemURL(dir, tc.extra...), admin, &got)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", status, body)
			}
			if len(got.Directories) != len(tc.wantNames) {
				t.Fatalf("directories = %+v, want %v", got.Directories, tc.wantNames)
			}
			for i, want := range tc.wantNames {
				if got.Directories[i].Name != want {
					t.Errorf("directories[%d].name = %q, want %q", i, got.Directories[i].Name, want)
				}
			}
		})
	}

	t.Run("invalid showHidden returns 400", func(t *testing.T) {
		var env errorEnvelope
		status, body := srv.AuthGET(filesystemURL(dir, "showHidden", "maybe"), admin, &env)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body: %s", status, body)
		}
		if env.Error.Code != "BAD_REQUEST" {
			t.Errorf("error.code = %q, want BAD_REQUEST", env.Error.Code)
		}
	})
}

func TestFilesystemDirectoriesParentCalculation(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	parent := t.TempDir()
	child := filepath.Join(parent, "sub")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	var got filesystemDirsView
	status, body := srv.AuthGET(filesystemURL(child), admin, &got)
	if status != http.StatusOK {
		t.Fatalf("child status = %d, want 200; body: %s", status, body)
	}
	if got.Parent == nil || *got.Parent != filepath.Clean(parent) {
		t.Errorf("child parent = %v, want %q", got.Parent, filepath.Clean(parent))
	}

	if runtime.GOOS != "windows" {
		var rootGot filesystemDirsView
		status, rawBody := srv.AuthGET(filesystemURL("/"), admin, &rootGot)
		if status != http.StatusOK {
			t.Fatalf("root status = %d, want 200; body: %s", status, rawBody)
		}
		if rootGot.Parent != nil {
			t.Errorf("root parent = %q, want nil", *rootGot.Parent)
		}
		if bytes.Contains(rawBody, []byte(`"parent"`)) {
			t.Errorf("root response should omit parent field, got: %s", rawBody)
		}
	}
}

func TestFilesystemDirectoriesErrors(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	dir := t.TempDir()
	filePath := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	t.Run("relative paths return 400", func(t *testing.T) {
		for _, rel := range []string{"relative", "./sub", "../up", "."} {
			var env errorEnvelope
			status, body := srv.AuthGET(filesystemURL(rel), admin, &env)
			if status != http.StatusBadRequest {
				t.Errorf("path=%q status = %d, want 400; body: %s", rel, status, body)
			}
			if env.Error.Code != "BAD_REQUEST" {
				t.Errorf("path=%q error.code = %q, want BAD_REQUEST", rel, env.Error.Code)
			}
		}
	})

	t.Run("regular file returns 400", func(t *testing.T) {
		var env errorEnvelope
		status, body := srv.AuthGET(filesystemURL(filePath), admin, &env)
		if status != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body: %s", status, body)
		}
		if env.Error.Code != "BAD_REQUEST" {
			t.Errorf("error.code = %q, want BAD_REQUEST", env.Error.Code)
		}
	})

	t.Run("non-existent path returns 404", func(t *testing.T) {
		var env errorEnvelope
		missing := filepath.Join(dir, "does-not-exist")
		status, body := srv.AuthGET(filesystemURL(missing), admin, &env)
		if status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body: %s", status, body)
		}
		if env.Error.Code != "NOT_FOUND" {
			t.Errorf("error.code = %q, want NOT_FOUND", env.Error.Code)
		}
	})

	t.Run("path under a regular file returns 404", func(t *testing.T) {
		var env errorEnvelope
		underFile := filepath.Join(filePath, "child")
		status, body := srv.AuthGET(filesystemURL(underFile), admin, &env)
		if status != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body: %s", status, body)
		}
		if env.Error.Code != "NOT_FOUND" {
			t.Errorf("error.code = %q, want NOT_FOUND", env.Error.Code)
		}
	})
}

func TestFilesystemDirectoriesPermissions(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod permissions test")
	}
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses POSIX directory permission checks")
	}

	srv := testharness.New(t)
	admin := adminToken(t, srv)

	parent := t.TempDir()
	readableChild := filepath.Join(parent, "allowed")
	lockedChild := filepath.Join(parent, "locked")
	if err := os.Mkdir(readableChild, 0o755); err != nil {
		t.Fatalf("mkdir allowed: %v", err)
	}
	if err := os.Mkdir(lockedChild, 0o755); err != nil {
		t.Fatalf("mkdir locked: %v", err)
	}
	if err := os.Chmod(lockedChild, 0o000); err != nil {
		t.Fatalf("chmod 000: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(lockedChild, 0o755)
	})

	// Listing the parent succeeds and reports readable=false for the locked child.
	var got filesystemDirsView
	status, body := srv.AuthGET(filesystemURL(parent), admin, &got)
	if status != http.StatusOK {
		t.Fatalf("parent status = %d, want 200; body: %s", status, body)
	}
	if len(got.Directories) != 2 {
		t.Fatalf("directories = %+v, want 2 entries", got.Directories)
	}
	if got.Directories[0].Name != "allowed" || !got.Directories[0].Readable {
		t.Errorf("directories[0] = %+v, want allowed readable=true", got.Directories[0])
	}
	if got.Directories[1].Name != "locked" || got.Directories[1].Readable {
		t.Errorf("directories[1] = %+v, want locked readable=false", got.Directories[1])
	}

	// Navigating directly into the locked directory returns 403 FORBIDDEN (not 500).
	var env errorEnvelope
	status, body = srv.AuthGET(filesystemURL(lockedChild), admin, &env)
	if status != http.StatusForbidden {
		t.Fatalf("locked dir status = %d, want 403; body: %s", status, body)
	}
	if env.Error.Code != "FORBIDDEN" {
		t.Errorf("error.code = %q, want FORBIDDEN", env.Error.Code)
	}
}

package api_test

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

// TestRemoteBrowseCarriesNoFilesystemPaths: the Library Export strips every path
// so a linked peer never learns the sharer's disk layout (ADR-0056 §4), and the
// remote role's bearer must not read them back through the browse and detail
// routes. An Admin and a Member (calibration) still get the paths.
func TestRemoteBrowseCarriesNoFilesystemPaths(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	dir := t.TempDir()
	root := dir + "/bob-nas/Movies"

	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('mvP','Films','movie')`)
	srv.Exec(`INSERT INTO library_roots (id, library_id, path) VALUES ('rP','mvP',?)`, root)
	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tvP','Shows','tv')`)
	srv.Exec(`INSERT INTO library_roots (id, library_id, path) VALUES ('rT','tvP',?)`, dir+"/bob-nas/Shows")
	filePath := seedPlayableTitle(t, srv, dir, "mP1", "mvP", "movie", "", "")
	srv.Exec(`INSERT INTO extras (id, title_id, extra_type, path, container) VALUES ('xP1','mP1','trailer',?, 'mp4')`, dir+"/bob-nas/Movies/Calm/trailer.mp4")
	srv.Exec(`INSERT INTO artwork (id, title_id, role, path, source) VALUES ('aP1','mP1','poster',?, 'local')`, dir+"/bob-nas/Movies/Calm/poster.jpg")
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shP','tvP','Quokkanoir','quokkanoir','quokkanoir',2020)`)
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shP-s1','shP',1,'quokkanoir|s01')`)
	seedPlayableTitle(t, srv, dir, "epP1", "tvP", "episode", "", "shP-s1")

	remoteID := createRemoteUser(t, srv, admin, "Peer Paths")
	grantLibraries(t, srv, admin, remoteID, "mvP", "tvP")
	peer := srv.IssueTokenForUser(remoteID, "peer-paths")
	memID := srv.CreateUser(admin, "mempaths", "memberpass123", "member")
	grantLibraries(t, srv, admin, memID, "mvP", "tvP")
	mem := srv.LoginAs("mempaths", "memberpass123")

	routes := []string{
		"/api/v1/libraries",
		"/api/v1/libraries/mvP",
		"/api/v1/libraries/mvP/titles",
		"/api/v1/libraries/tvP/titles",
		"/api/v1/titles/mP1",
		"/api/v1/titles/epP1",
		"/api/v1/shows/shP/seasons",
		"/api/v1/seasons/shP-s1/episodes",
		"/api/v1/home",
		"/api/v1/search?q=Seeded",
	}

	// rooted collects every string value that names a place on the sharer's disk.
	// An API URL ("/api/v1/...") is /-rooted but is not a filesystem path.
	var rooted func(where string, v any, out *[]string)
	rooted = func(where string, v any, out *[]string) {
		switch t2 := v.(type) {
		case map[string]any:
			for k, val := range t2 {
				rooted(where+"."+k, val, out)
			}
		case []any:
			for _, val := range t2 {
				rooted(where+"[]", val, out)
			}
		case string:
			if (filepath.IsAbs(t2) || strings.HasPrefix(t2, "/")) && !strings.HasPrefix(t2, "/api/v1/") {
				*out = append(*out, where+" = "+t2)
			}
		}
	}
	paths := func(token, route string) []string {
		t.Helper()
		st, body := srv.AuthGET(route, token, nil)
		if st != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200; body: %s", route, st, body)
		}
		var tree any
		if err := json.Unmarshal(body, &tree); err != nil {
			t.Fatalf("GET %s: not JSON: %v", route, err)
		}
		var out []string
		rooted("$", tree, &out)
		return out
	}

	for _, route := range routes {
		for _, leak := range paths(peer, route) {
			t.Errorf("remote GET %s leaks a filesystem path: %s", route, leak)
		}
	}

	// Calibration: the same routes DO carry paths for a Member and an Admin, so
	// the loop above asserts a real difference and not an empty one.
	for _, tok := range []string{mem, admin} {
		if len(paths(tok, "/api/v1/libraries/mvP")) == 0 || len(paths(tok, "/api/v1/titles/mP1")) == 0 {
			t.Fatalf("a non-remote caller no longer sees paths (file %s); this test proves nothing", filePath)
		}
	}
}

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/store"
)

// TestScanStatusRedactsErrorForRemoteAndScopeForNonAdmin verifies Findings #5 & #17.
func TestScanStatusRedactsErrorForRemoteAndScopeForNonAdmin(t *testing.T) {
	t.Parallel()
	db, err := store.Open(filepath.Join(t.TempDir(), "scan-status.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	lib, err := db.CreateLibrary("lib-1", "Films", "movie", []store.LibraryRootInput{{ID: "r1", Path: t.TempDir()}})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO scan_status (library_id, state, titles_found, files_found, error_message, scope)
		VALUES (?, 'error', 0, 0, 'scanner: one or more library roots are unavailable: [/secret/nas/Films]', 'Secret R Movie')`, lib.ID); err != nil {
		t.Fatalf("seed scan_status: %v", err)
	}

	h := handleScanStatus(db, db, db)

	run := func(role string, scope access.Scope) scanStatusJSON {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/libraries/"+lib.ID+"/scan", nil)
		ctx := withIdentity(req.Context(), identity{
			User: store.User{ID: "u-" + role, Role: role},
		})
		ctx = withScope(ctx, scope)
		h(rec, req.WithContext(ctx))
		if rec.Code != http.StatusOK {
			t.Fatalf("role=%s status=%d body=%s", role, rec.Code, rec.Body.String())
		}
		var out scanStatusJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	adminOut := run(auth.RoleAdmin, access.AllAccess())
	if adminOut.Scope != "Secret R Movie" || !strings.Contains(adminOut.ErrorMessage, "/secret/nas/Films") {
		t.Errorf("admin scan status = %+v, want full scope and errorMessage", adminOut)
	}

	memberOut := run(auth.RoleMember, access.Scope{LibraryIDs: []string{lib.ID}, RatingCeiling: 2})
	if memberOut.Scope != "" {
		t.Errorf("member scan status leaked scope = %q", memberOut.Scope)
	}

	remoteOut := run(auth.RoleRemote, access.Scope{LibraryIDs: []string{lib.ID}})
	if remoteOut.Scope != "" {
		t.Errorf("remote scan status leaked scope = %q", remoteOut.Scope)
	}
	if strings.Contains(remoteOut.ErrorMessage, "/secret/nas/Films") {
		t.Errorf("remote scan status leaked absolute path: %q", remoteOut.ErrorMessage)
	}
	if remoteOut.ErrorMessage == "" {
		t.Errorf("remote scan status cleared errorMessage completely, want generic message")
	}
}

// TestRemoteRoleRefusedOnSubtitleSearchAndFetch verifies Finding #18.
func TestRemoteRoleRefusedOnSubtitleSearchAndFetch(t *testing.T) {
	t.Parallel()
	deps := Deps{}

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		path    string
		body    string
	}{
		{"search", handleSubtitleSearch(deps, "t1"), "/titles/t1/subtitles/search", `{"language":"en"}`},
		{"fetch", handleSubtitleFetch(deps, "t1"), "/titles/t1/subtitles/fetch", `{"language":"en","candidate":{"id":"1","format":"srt"}}`},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		ctx := withIdentity(req.Context(), identity{
			User: store.User{ID: "u-remote", Role: auth.RoleRemote},
		})
		ctx = withScope(ctx, access.Scope{LibraryIDs: []string{"lib-1"}})
		tc.handler(rec, req.WithContext(ctx))
		if rec.Code != http.StatusForbidden {
			t.Errorf("remote %s = %d %s, want 403", tc.name, rec.Code, rec.Body.String())
		}
	}
}

// TestRelayDropsForeignAbsoluteAndProtocolRelativeURIs verifies NEEDS-VAL #2.
func TestRelayDropsForeignAbsoluteAndProtocolRelativeURIs(t *testing.T) {
	t.Parallel()

	dec := playback.Decision{Relay: &playback.Relayed{
		RemoteSessionID: "rem-1",
		Decision: map[string]any{
			"sessionId": "rem-1",
			"tier":      "directStream",
			"streamUrl": "https://lab-attacker.invalid/x.m3u8",
			"subtitles": []any{
				map[string]any{"id": "s1", "url": "//lab-attacker.invalid/a.vtt"},
				map[string]any{"id": "s2", "url": "http://169.254.169.254/b.vtt"},
				map[string]any{"id": "s3", "url": "/api/v1/titles/t1/subtitles/s3.vtt"},
			},
		},
	}}
	out := relayDecisionResponse(dec, "local-1")
	if _, exists := out["streamUrl"]; exists {
		t.Errorf("attacker absolute streamUrl was not dropped: %v", out["streamUrl"])
	}
	subs := out["subtitles"].([]any)
	if _, exists := subs[0].(map[string]any)["url"]; exists {
		t.Errorf("protocol-relative subtitle url survived: %v", subs[0])
	}
	if _, exists := subs[1].(map[string]any)["url"]; exists {
		t.Errorf("metadata-IP subtitle url survived: %v", subs[1])
	}
	if got := subs[2].(map[string]any)["url"]; got != "/api/v1/relay/local-1/titles/t1/subtitles/s3.vtt" {
		t.Errorf("legitimate subtitle url = %v, want relay path", got)
	}

	pl := strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-MAP:URI="https://lab-attacker.invalid/init.mp4"`,
		`#EXT-X-KEY:METHOD=AES-128,URI="http://169.254.169.254/key.bin"`,
		`#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="En",URI="//lab-attacker.invalid/a.m3u8"`,
		`#EXT-X-MAP:URI="init.mp4"`,
		"#EXTINF:4.000,",
		"000.ts",
		"https://lab-attacker.invalid/seg.ts",
		"//lab-attacker.invalid/seg2.ts",
		"file:///etc/passwd",
		"/other/root/path.ts",
		"../escape.ts",
		"#EXT-X-ENDLIST",
		"",
	}, "\n")
	rewritten := string(rewriteRelayPlaylist([]byte(pl), relayURIMapper("local-1")))
	for _, forbidden := range []string{
		"lab-attacker.invalid",
		"169.254.169.254",
		"file://",
		"/other/root/path.ts",
		"../escape.ts",
	} {
		if strings.Contains(rewritten, forbidden) {
			t.Errorf("rewritten playlist retained forbidden URI %q:\n%s", forbidden, rewritten)
		}
	}
	for _, kept := range []string{`#EXT-X-MAP:URI="init.mp4"`, "\n000.ts\n"} {
		if !strings.Contains(rewritten, kept) {
			t.Errorf("rewritten playlist dropped legitimate entry %q:\n%s", kept, rewritten)
		}
	}
}

// TestServeRelayArtworkEnforcesRatingCeiling verifies Finding #15.
func TestServeRelayArtworkEnforcesRatingCeiling(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "relay-art.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO links (id, server_id, server_name, origins, token, link_protocol_version, state, created_at) VALUES ('lnk-1','srv-1','Friend','["http://127.0.0.1:1"]','tok',1,'connected','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertLinkedLibrary("lib-lk", "Friend Films", "movie", "lnk-1", "rem-lib"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key, content_rating) VALUES
		('mr-r', 'lib-lk', 'movie', 'Mirrored R', 'mirrored r', 'mr-r', 'R')`); err != nil {
		t.Fatal(err)
	}

	cat := catalog.NewService(db, filepath.Join(dir, "artwork"))
	kidScope := access.Scope{
		LibraryIDs:    []string{"lib-lk"},
		RatingCeiling: 3, // PG-13
	}
	if cat.AllowsEntity(kidScope, relayKindTitle, "mr-r") {
		t.Fatal("AllowsEntity allowed mirrored R title under PG-13 ceiling")
	}
	if !cat.AllowsEntity(access.AllAccess(), relayKindTitle, "mr-r") {
		t.Fatal("AllowsEntity refused mirrored R title under AllAccess")
	}
}

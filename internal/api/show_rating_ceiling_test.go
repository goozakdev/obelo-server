package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

// seedPlayableTitle inserts one Title with an Edition, a File on disk (dummy
// bytes) and Streams, straight into the database. seasonID "" makes it a
// standalone Title (a Movie); otherwise it is an Episode of that Season. It
// returns the File's path.
func seedPlayableTitle(t *testing.T, srv *testharness.Server, dir, titleID, libID, kind, rating, seasonID string) string {
	t.Helper()
	media := filepath.Join(dir, titleID+".mp4")
	if err := os.WriteFile(media, []byte("DUMMY-"+titleID), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var season any
	if seasonID != "" {
		season = seasonID
	}
	srv.Exec(`INSERT INTO titles (id, library_id, kind, title, year, identity_key, sort_title, added_at, content_rating, season_id, season_number, episode_number)
	          VALUES (?,?,?,?,2001,?,?,?,?,?,1,1)`, titleID, libID, kind, "Seeded "+titleID, "seed:"+titleID, "seeded "+titleID, now, rating, season)
	srv.Exec(`INSERT INTO editions (id, title_id, name) VALUES (?,?, '')`, "e-"+titleID, titleID)
	srv.Exec(`INSERT INTO files (id, edition_id, path, container, video_codec, audio_codec, width, height,
	          bitrate, duration_ms, size_bytes, present, part_ordinal)
	          VALUES (?,?,?,'mp4','h264','aac',1280,720,1000000,60000,?,1,1)`, "f-"+titleID, "e-"+titleID, media, len("DUMMY-"+titleID))
	srv.Exec(`INSERT INTO streams (id, file_id, stream_index, kind, codec, width, height, is_default)
	          VALUES (?,?,0,'video','h264',1280,720,1)`, "sv-"+titleID, "f-"+titleID)
	srv.Exec(`INSERT INTO streams (id, file_id, stream_index, kind, codec, channels, is_default)
	          VALUES (?,?,1,'audio','aac',2,1)`, "sa-"+titleID, "f-"+titleID)
	return media
}

// TestEpisodeOfCappedShowIsHiddenEverywhere: an Episode's effective rating is the
// stricter of its own and its Show's enriched rating, so a Member capped below
// the Show never reaches an unrated Episode of it by id, Home, search, playback
// or download — the same 404 the Show and its Seasons already give. A visible
// Show's Episode stays reachable (the control).
func TestEpisodeOfCappedShowIsHiddenEverywhere(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	dir := t.TempDir()
	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tvX','Shows','tv')`)
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shX','tvX','Quokkanoir','quokkanoir','quokkanoir',2020)`)
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shOK','tvX','Wombatwatch','wombatwatch','wombatwatch',2020)`)
	srv.SetShowContentRating("shX", "TV-MA")
	srv.SetShowContentRating("shOK", "TV-PG")
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shX-s1','shX',1,'quokkanoir|s01')`)
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shOK-s1','shOK',1,'wombatwatch|s01')`)
	// Unrated Episodes: the provider never rates an Episode, so only the Show's
	// rating can hide them.
	seedPlayableTitle(t, srv, dir, "epHidden", "tvX", "episode", "", "shX-s1")
	seedPlayableTitle(t, srv, dir, "epSeen", "tvX", "episode", "", "shOK-s1")

	kidID := srv.CreateUser(admin, "kidshow", "memberpass123", "member")
	grantLibraries(t, srv, admin, kidID, "tvX")
	setRatingCeiling(t, srv, admin, kidID, "PG-13")
	kid := srv.LoginAs("kidshow", "memberpass123")

	// An earlier watched Episode of the hidden Show, so Up Next would name it.
	srv.Exec(`INSERT INTO titles (id, library_id, kind, title, identity_key, sort_title, season_id, season_number, episode_number)
	          VALUES ('epWatched','tvX','episode','Quokkanoir Zero','seed:epWatched','quokkanoir zero','shX-s1',1,0)`)
	srv.Exec(`INSERT INTO watch_state (id, user_id, title_id, watched, played_at) VALUES ('ws1',?, 'epWatched', 1, ?)`,
		kidID, time.Now().UTC().Format(time.RFC3339))

	st, body := srv.AuthGET("/api/v1/home", kid, nil)
	if st != http.StatusOK {
		t.Fatalf("home: %d; body: %s", st, body)
	}
	if strings.Contains(string(body), "epHidden") || strings.Contains(string(body), "Quokkanoir") {
		t.Errorf("home lists the capped Show's Episode: %s", body)
	}
	if !strings.Contains(string(body), "epSeen") {
		t.Errorf("control: home dropped the visible Show's Episode: %s", body)
	}

	st, body = srv.AuthGET("/api/v1/search?q=Seeded", kid, nil)
	if st != http.StatusOK {
		t.Fatalf("search: %d; body: %s", st, body)
	}
	if strings.Contains(string(body), "epHidden") {
		t.Errorf("search lists the capped Show's Episode: %s", body)
	}
	if !strings.Contains(string(body), "epSeen") {
		t.Errorf("control: search dropped the visible Show's Episode: %s", body)
	}

	if st, _ = srv.AuthGET("/api/v1/titles/epHidden", kid, nil); st != http.StatusNotFound {
		t.Errorf("GET /titles/epHidden = %d, want 404", st)
	}
	if st, _ = srv.AuthGET("/api/v1/titles/epSeen", kid, nil); st != http.StatusOK {
		t.Errorf("control: GET /titles/epSeen = %d, want 200", st)
	}
	if st, _ = srv.JSON(http.MethodPost, "/api/v1/titles/epHidden/playback", kid, mp4Profile(), nil); st != http.StatusNotFound {
		t.Errorf("POST /titles/epHidden/playback = %d, want 404", st)
	}
	if st, _ = srv.JSON(http.MethodPost, "/api/v1/titles/epSeen/playback", kid, mp4Profile(), nil); st != http.StatusOK {
		t.Errorf("control: POST /titles/epSeen/playback = %d, want 200", st)
	}
	if st, _ = srv.AuthGET("/api/v1/files/f-epHidden/download", kid, nil); st != http.StatusNotFound {
		t.Errorf("GET /files/f-epHidden/download = %d, want 404", st)
	}
	if st, _ = srv.AuthGET("/api/v1/files/f-epSeen/download", kid, nil); st != http.StatusOK {
		t.Errorf("control: GET /files/f-epSeen/download = %d, want 200", st)
	}

	// The Admin is never capped.
	if st, _ = srv.AuthGET("/api/v1/titles/epHidden", admin, nil); st != http.StatusOK {
		t.Errorf("admin GET /titles/epHidden = %d, want 200", st)
	}
}

// TestExportOmitsAboveCeilingRowsForARemoteUser: the Library Export applies the
// remote User's Rating ceiling, so a peer's mirror never receives an above-ceiling
// Title or Episode (own rating, or its Show's) nor their Editions, Files and
// Streams, nor a hidden Show and its Seasons.
func TestExportOmitsAboveCeilingRowsForARemoteUser(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	dir := t.TempDir()
	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('mvE','Films','movie')`)
	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tvE','Shows','tv')`)
	seedPlayableTitle(t, srv, dir, "mvR", "mvE", "movie", "R", "")
	seedPlayableTitle(t, srv, dir, "mvPG", "mvE", "movie", "PG", "")
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shE','tvE','Quokkanoir','quokkanoir','quokkanoir',2020)`)
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shEOK','tvE','Wombatwatch','wombatwatch','wombatwatch',2020)`)
	srv.SetShowContentRating("shE", "TV-MA")
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shE-s1','shE',1,'quokkanoir|s01')`)
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shEOK-s1','shEOK',1,'wombatwatch|s01')`)
	seedPlayableTitle(t, srv, dir, "epE", "tvE", "episode", "", "shE-s1")
	seedPlayableTitle(t, srv, dir, "epEOK", "tvE", "episode", "", "shEOK-s1")

	remoteID := createRemoteUser(t, srv, admin, "Peer Export")
	grantLibraries(t, srv, admin, remoteID, "mvE", "tvE")
	setRatingCeiling(t, srv, admin, remoteID, "PG-13")
	peer := srv.IssueTokenForUser(remoteID, "peer-export")

	seen := map[string]bool{}
	for _, lib := range []string{"mvE", "tvE"} {
		entities, _, body := fullExport(t, srv, peer, lib, "")
		if len(entities) == 0 {
			t.Fatalf("export of %s is empty; body: %s", lib, body)
		}
		for _, e := range entities {
			seen[e.Type+":"+e.ID] = true
		}
	}
	for _, gone := range []string{
		"title:mvR", "edition:e-mvR", "file:f-mvR", "stream:sv-mvR", "stream:sa-mvR",
		"episode:epE", "edition:e-epE", "file:f-epE", "stream:sv-epE",
		"show:shE", "season:shE-s1",
	} {
		if seen[gone] {
			t.Errorf("export still carries %s above the remote User's ceiling", gone)
		}
	}
	for _, kept := range []string{
		"title:mvPG", "edition:e-mvPG", "file:f-mvPG", "stream:sv-mvPG",
		"episode:epEOK", "file:f-epEOK", "show:shEOK", "season:shEOK-s1",
	} {
		if !seen[kept] {
			t.Errorf("export dropped %s, which is within the ceiling", kept)
		}
	}
}

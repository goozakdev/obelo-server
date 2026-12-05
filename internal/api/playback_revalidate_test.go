package api_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

// anonStatus GETs path with no credentials and returns the status and body.
func anonStatus(t *testing.T, srv *testharness.Server, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL(path))
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestLiveTitleSessionsEndWhenAccessIsLost: a Playback session outlasts neither the
// Library grant that opened it nor the Rating ceiling it was opened under. Both the
// session-id stream and the stream-token stream stop serving, as the Online-source
// sessions already do (ADR-0068 Q19).
func TestLiveTitleSessionsEndWhenAccessIsLost(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	seedRevocationTitle(t, srv, root, "tS", libID, "R")

	cases := []struct {
		name   string
		revoke func(userID string)
	}{
		{"grantcut", func(uid string) { grantLibraries(t, srv, admin, uid) }},
		{"ceilcut", func(uid string) { setRatingCeiling(t, srv, admin, uid, "PG-13") }},
	}
	for _, tc := range cases {
		uid := srv.CreateUser(admin, tc.name, "memberpass123", "member")
		grantLibraries(t, srv, admin, uid, libID)
		tok := srv.LoginAs(tc.name, "memberpass123")
		var dec decisionResp
		if st, b := srv.JSON(http.MethodPost, "/api/v1/titles/tS/playback", tok, mp4Profile(), &dec); st != http.StatusOK || dec.SessionID == "" || dec.StreamToken == "" {
			t.Fatalf("%s: playback = %d %s", tc.name, st, b)
		}
		sessionPath := "/api/v1/sessions/" + dec.SessionID + "/stream"
		tokenPath := "/api/v1/stream/" + dec.StreamToken + "/stream"
		if st, _ := srv.AuthGET(sessionPath, tok, nil); st != http.StatusOK {
			t.Fatalf("%s: control session stream = %d, want 200", tc.name, st)
		}
		if st, _ := anonStatus(t, srv, tokenPath); st != http.StatusOK {
			t.Fatalf("%s: control token stream = %d, want 200", tc.name, st)
		}

		tc.revoke(uid)

		if st, _ := srv.AuthGET(sessionPath, tok, nil); st != http.StatusNotFound {
			t.Errorf("%s: session stream = %d, want 404", tc.name, st)
		}
		if st, body := anonStatus(t, srv, tokenPath); st != http.StatusNotFound {
			t.Errorf("%s: token stream = %d (%q), want 404", tc.name, st, body)
		}
		if n := srv.CountStreamTokensForSession(dec.SessionID); n != 0 {
			t.Errorf("%s: stream tokens left for the ended session = %d, want 0", tc.name, n)
		}
	}
}

// TestRevalidationEndsOnlyTheSessionsThatLostAccess: losing access ends only the
// affected User's sessions, and only those on Titles they can no longer see.
func TestRevalidationEndsOnlyTheSessionsThatLostAccess(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	seedRevocationTitle(t, srv, root, "tA", libID, "PG")

	aID := srv.CreateUser(admin, "viewera", "memberpass123", "member")
	bID := srv.CreateUser(admin, "viewerb", "memberpass123", "member")
	grantLibraries(t, srv, admin, aID, libID)
	grantLibraries(t, srv, admin, bID, libID)
	a := srv.LoginAs("viewera", "memberpass123")
	b := srv.LoginAs("viewerb", "memberpass123")
	var da, db decisionResp
	srv.JSON(http.MethodPost, "/api/v1/titles/tA/playback", a, mp4Profile(), &da)
	srv.JSON(http.MethodPost, "/api/v1/titles/tA/playback", b, mp4Profile(), &db)

	// A ceiling that still allows the Title ends nothing; the other User's grant going
	// away ends only their own session.
	setRatingCeiling(t, srv, admin, aID, "PG-13")
	grantLibraries(t, srv, admin, bID)
	if st, _ := srv.AuthGET("/api/v1/sessions/"+da.SessionID+"/stream", a, nil); st != http.StatusOK {
		t.Errorf("viewer a (title still visible) session stream = %d, want 200", st)
	}
	if st, _ := srv.AuthGET("/api/v1/sessions/"+db.SessionID+"/stream", b, nil); st != http.StatusNotFound {
		t.Errorf("viewer b (grant removed) session stream = %d, want 404", st)
	}
}

// TestLiveEpisodeSessionEndsWhenItsShowRatingRises: an Episode's effective rating is
// the stricter of its own and its Show's, the rule Negotiate opened the session under,
// so a Show enriched above the Member's ceiling after the session began ends it on the
// next revalidation. The unrated Episode carries no rating of its own to trip on.
func TestLiveEpisodeSessionEndsWhenItsShowRatingRises(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	dir := t.TempDir()
	srv.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tvV','Shows','tv')`)
	srv.Exec(`INSERT INTO shows (id, library_id, title, identity_key, sort_title, year) VALUES ('shV','tvV','Quokkanoir','quokkanoir','quokkanoir',2020)`)
	srv.SetShowContentRating("shV", "TV-PG")
	srv.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('shV-s1','shV',1,'quokkanoir|s01')`)
	seedPlayableTitle(t, srv, dir, "epV", "tvV", "episode", "", "shV-s1")

	uid := srv.CreateUser(admin, "viewer", "memberpass123", "member")
	grantLibraries(t, srv, admin, uid, "tvV")
	setRatingCeiling(t, srv, admin, uid, "PG-13")
	tok := srv.LoginAs("viewer", "memberpass123")
	var dec decisionResp
	if st, b := srv.JSON(http.MethodPost, "/api/v1/titles/epV/playback", tok, mp4Profile(), &dec); st != http.StatusOK || dec.SessionID == "" {
		t.Fatalf("playback = %d %s", st, b)
	}
	path := "/api/v1/sessions/" + dec.SessionID + "/stream"
	if st, _ := srv.AuthGET(path, tok, nil); st != http.StatusOK {
		t.Fatalf("control session stream = %d, want 200", st)
	}

	// The Show is re-enriched above the ceiling; any access change revalidates the User.
	srv.SetShowContentRating("shV", "TV-MA")
	setRatingCeiling(t, srv, admin, uid, "PG-13")
	if st, _ := srv.AuthGET(path, tok, nil); st != http.StatusNotFound {
		t.Errorf("session stream after its Show rose above the ceiling = %d, want 404", st)
	}
}

// TestAdminPasswordResetEndsTheUsersLivePlaybackSession: a reset is how a lost or stolen
// credential is cut off, so a Playback session the old credential opened ends with it,
// even though the User can still see the Title. Another User's session is untouched.
func TestAdminPasswordResetEndsTheUsersLivePlaybackSession(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	seedRevocationTitle(t, srv, root, "tP", libID, "PG")

	aID := srv.CreateUser(admin, "resetme", "memberpass123", "member")
	bID := srv.CreateUser(admin, "bystander", "memberpass123", "member")
	grantLibraries(t, srv, admin, aID, libID)
	grantLibraries(t, srv, admin, bID, libID)
	a := srv.LoginAs("resetme", "memberpass123")
	b := srv.LoginAs("bystander", "memberpass123")
	var da, db decisionResp
	srv.JSON(http.MethodPost, "/api/v1/titles/tP/playback", a, mp4Profile(), &da)
	srv.JSON(http.MethodPost, "/api/v1/titles/tP/playback", b, mp4Profile(), &db)
	if st, _ := srv.AuthGET("/api/v1/sessions/"+da.SessionID+"/stream", a, nil); st != http.StatusOK {
		t.Fatalf("control: session stream = %d, want 200", st)
	}

	if st, body := srv.JSON(http.MethodPut, "/api/v1/users/"+aID+"/password", admin,
		map[string]any{"password": "freshpassword123"}, nil); st != http.StatusNoContent {
		t.Fatalf("reset = %d; body: %s", st, body)
	}

	tok := srv.LoginAs("resetme", "freshpassword123")
	if st, _ := srv.AuthGET("/api/v1/sessions/"+da.SessionID+"/stream", tok, nil); st != http.StatusNotFound {
		t.Errorf("reset user's session stream = %d, want 404", st)
	}
	if n := srv.CountStreamTokensForSession(da.SessionID); n != 0 {
		t.Errorf("stream tokens left for the ended session = %d, want 0", n)
	}
	if st, _ := srv.AuthGET("/api/v1/sessions/"+db.SessionID+"/stream", b, nil); st != http.StatusOK {
		t.Errorf("bystander's session stream = %d, want 200", st)
	}
}

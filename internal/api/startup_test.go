package api_test

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

type startupResp struct {
	State          string  `json:"state"`
	Progress       float64 `json:"progress"`
	EncodedSeconds float64 `json:"encodedSeconds"`
	TargetSeconds  float64 `json:"targetSeconds"`
	Speed          float64 `json:"speed"`
}

// TestStartupStatusAuthAndShape (ADR-0073): unknown, foreign and ended sessions
// get the same 404 status and body as /markers; a direct-play session is ready;
// a transcode session that nobody has requested yet is pending (the read launches
// nothing); an unauthenticated read is 401.
func TestStartupStatusAuthAndShape(t *testing.T) {
	t.Parallel()
	requireFixtures(t)
	srv := testharness.New(t)
	token := adminToken(t, srv)
	list := scanFixtureLibrary(t, srv, token)
	duneID := findTitle(t, list, "Dune")
	direct := negotiateDune(t, srv, token, duneID)

	var got startupResp
	if status, body := srv.AuthGET("/api/v1/sessions/"+direct.SessionID+"/startup", token, &got); status != http.StatusOK {
		t.Fatalf("direct play startup status = %d; body: %s", status, body)
	}
	if got.State != "ready" || got.Progress != 1 {
		t.Errorf("direct play = %+v, want ready with progress 1", got)
	}

	// 404 parity with /markers for an unknown session.
	ms, mb := srv.AuthGET("/api/v1/sessions/no-such-session/markers", token, nil)
	ss, sb := srv.AuthGET("/api/v1/sessions/no-such-session/startup", token, nil)
	if ss != http.StatusNotFound || ss != ms || !bytes.Equal(sb, mb) {
		t.Errorf("unknown session: startup = %d %s, markers = %d %s; want identical 404s", ss, sb, ms, mb)
	}

	// A foreign user's read of a live session is the same 404.
	srv.CreateMember("member", "memberpass123")
	other := login(t, srv, "member", "memberpass123", "Phone", "ios", "member-client").Token
	fs, fb := srv.AuthGET("/api/v1/sessions/"+direct.SessionID+"/startup", other, nil)
	if fs != http.StatusNotFound || !bytes.Equal(fb, mb) {
		t.Errorf("foreign session: startup = %d %s, want the markers 404 %s", fs, fb, mb)
	}

	if us, _ := srv.AuthGET("/api/v1/sessions/"+direct.SessionID+"/startup", "", nil); us != http.StatusUnauthorized {
		t.Errorf("unauthenticated startup = %d, want 401", us)
	}

	// A browser holding only the media cookie (no bearer header) can poll too.
	_, cookie := loginWithCookie(t, srv, "brandon", adminPassword, "web-startup")
	cresp := cookieGET(t, srv, "/api/v1/sessions/"+direct.SessionID+"/startup", cookie, "")
	cbody, _ := io.ReadAll(cresp.Body)
	cresp.Body.Close()
	if cresp.StatusCode != http.StatusOK || !bytes.Contains(cbody, []byte(`"ready"`)) {
		t.Errorf("cookie startup = %d %s, want 200 ready", cresp.StatusCode, cbody)
	}

	endSession(t, srv, token, direct.SessionID)
	if es, eb := srv.AuthGET("/api/v1/sessions/"+direct.SessionID+"/startup", token, nil); es != http.StatusNotFound || !bytes.Equal(eb, mb) {
		t.Errorf("ended session: startup = %d %s, want the markers 404", es, eb)
	}
}

// TestStartupStatusOfAnUntouchedTranscodeIsPending: the HLS runtime exists from
// negotiate but ffmpeg launches on the first playlist/segment request, so the
// status reads pending with a target — and polling it must not launch ffmpeg.
func TestStartupStatusOfAnUntouchedTranscodeIsPending(t *testing.T) {
	t.Parallel()
	requireFixtures(t)
	requireFFmpeg(t)
	srv := testharness.New(t)
	token := adminToken(t, srv)
	list := scanFixtureLibrary(t, srv, token)
	bladeID := findTitle(t, list, "Blade Runner")
	dec := negotiateTranscodeDecision(t, srv, token, bladeID, transcodeProfile())

	for i := 0; i < 3; i++ {
		var got startupResp
		if status, body := srv.AuthGET("/api/v1/sessions/"+dec.SessionID+"/startup", token, &got); status != http.StatusOK {
			t.Fatalf("startup status = %d; body: %s", status, body)
		}
		if got.State != "pending" || got.TargetSeconds <= 0 || got.Progress != 0 {
			t.Fatalf("poll %d = %+v, want pending with a positive target and 0 progress", i, got)
		}
	}
}

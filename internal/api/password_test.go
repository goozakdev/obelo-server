package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins/plugintest"
	"github.com/goozakdev/obelo-server/internal/testharness"
)

func changePassword(srv *testharness.Server, token, current, next string) (int, []byte) {
	return srv.JSON(http.MethodPost, "/api/v1/me/password", token,
		map[string]any{"currentPassword": current, "newPassword": next}, nil)
}

// TestChangeOwnPasswordKeepsTheCallerAndEndsTheRest: the new password signs in,
// the old no longer does, the session that changed it survives, and another
// session of the same User is gone.
func TestChangeOwnPasswordKeepsTheCallerAndEndsTheRest(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	other := login(t, srv, "brandon", brandonPassword, "Phone", "ios", "phone-client").Token

	if status, body := changePassword(srv, admin, brandonPassword, "a-new-password"); status != http.StatusNoContent {
		t.Fatalf("change = %d %s, want 204", status, body)
	}
	if status, body := srv.AuthGET("/api/v1/devices", admin, nil); status != http.StatusOK {
		t.Fatalf("the caller's session = %d %s, want 200", status, body)
	}
	if status, _ := srv.AuthGET("/api/v1/devices", other, nil); status != http.StatusUnauthorized {
		t.Fatalf("the other session = %d, want 401", status)
	}
	login(t, srv, "brandon", "a-new-password", "Again", "test", "again-client")
	status, _ := srv.JSON(http.MethodPost, "/api/v1/auth/login", "", map[string]any{
		"username": "brandon", "password": brandonPassword,
		"device": map[string]any{"name": "x", "platform": "test", "clientId": "x"},
	}, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("login with the old password = %d, want 401", status)
	}
}

func TestChangeOwnPasswordWithAWrongCurrentPasswordChangesNothing(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	other := login(t, srv, "brandon", brandonPassword, "Phone", "ios", "phone-client").Token

	for _, current := range []string{"wrong", ""} {
		status, body := changePassword(srv, admin, current, "a-new-password")
		wantReauthRequired(t, "change with current "+current, status, body)
	}
	if status, _ := srv.AuthGET("/api/v1/devices", other, nil); status != http.StatusOK {
		t.Fatalf("the other session after a refused change = %d, want 200", status)
	}
	login(t, srv, "brandon", brandonPassword, "Again", "test", "again-client")
}

func TestChangeOwnPasswordRefusesAnEmptyNewPassword(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	status, body := changePassword(srv, admin, brandonPassword, "")
	if status != http.StatusBadRequest {
		t.Fatalf("empty new password = %d %s, want 400", status, body)
	}
	login(t, srv, "brandon", brandonPassword, "Again", "test", "again-client")
}

func TestChangeOwnPasswordNeedsASession(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	if status, body := changePassword(srv, "", "a", "b"); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d %s, want 401", status, body)
	}
}

// TestChangeOwnPasswordRefusesAUserWithNoLocalPassword: ada exists only through
// the directory, so there is no password to change and none is set.
func TestChangeOwnPasswordRefusesAUserWithNoLocalPassword(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	plugintest.Install(t, dataDir, plugintest.SignInManifest("directory", "ada:ada-pw:subject-ada::"))
	srv := testharness.New(t, testharness.WithDataDir(dataDir))
	ada := login(t, srv, "ada", "ada-pw", "Laptop", "test", "ada-client")

	status, body := changePassword(srv, ada.Token, "ada-pw", "a-new-password")
	if status != http.StatusConflict || !strings.Contains(string(body), "NO_LOCAL_PASSWORD") {
		t.Fatalf("change = %d %s, want 409 NO_LOCAL_PASSWORD", status, body)
	}
}

func TestChangeOwnPasswordRefusesARemoteUser(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	peerID := createRemoteUser(t, srv, admin, "peer-server")
	peer := srv.IssueTokenForUser(peerID, "peer-client")

	status, body := changePassword(srv, peer, "x", "a-new-password")
	if status != http.StatusForbidden || !strings.Contains(string(body), "FORBIDDEN") {
		t.Fatalf("remote change = %d %s, want 403 FORBIDDEN", status, body)
	}
}

// TestChangeOwnPasswordRefusesOtherMethods: only POST is a password change.
func TestChangeOwnPasswordRefusesOtherMethods(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		status, _ := srv.JSON(method, "/api/v1/me/password", admin, nil, nil)
		if status != http.StatusMethodNotAllowed {
			t.Errorf("%s /me/password = %d, want 405", method, status)
		}
	}
}

// TestRepeatedWrongCurrentPasswordsAreThrottled: the current password is charged
// against the login limiter, so guessing it ends in 429 TOO_MANY_ATTEMPTS, and
// then even the right one is refused.
func TestRepeatedWrongCurrentPasswordsAreThrottled(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)

	var status int
	var body []byte
	for i := 0; i < 64 && status != http.StatusTooManyRequests; i++ {
		status, body = changePassword(srv, admin, fmt.Sprintf("wrong-%d", i), "a-new-password")
		if status != http.StatusForbidden && status != http.StatusTooManyRequests {
			t.Fatalf("attempt %d = %d %s, want 403 or 429", i, status, body)
		}
	}
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), "TOO_MANY_ATTEMPTS") {
		t.Fatalf("64 wrong current passwords were never throttled; last = %d %s", status, body)
	}
	if status, body := changePassword(srv, admin, brandonPassword, "a-new-password"); status != http.StatusTooManyRequests {
		t.Fatalf("the right password once throttled = %d %s, want 429", status, body)
	}
}

// TestChangeOwnPasswordKeepsTheCallersPlaybackAndEndsOtherDevices: stream tokens
// are keyed by playback session, so the caller Device's session keeps its token
// (its player keeps playing) while another Device's session loses it.
func TestChangeOwnPasswordKeepsTheCallersPlaybackAndEndsOtherDevices(t *testing.T) {
	t.Parallel()
	requireFixtures(t)
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	other := login(t, srv, "brandon", brandonPassword, "Phone", "ios", "phone-client").Token
	titleID := findTitle(t, scanFixtureLibrary(t, srv, admin), "Dune")
	mine := streamTokenSession(t, srv, admin, titleID)
	theirs := streamTokenSession(t, srv, other, titleID)

	if status, body := changePassword(srv, admin, brandonPassword, "a-new-password"); status != http.StatusNoContent {
		t.Fatalf("change = %d %s, want 204", status, body)
	}
	if n := srv.CountStreamTokensForSession(mine.SessionID); n != 1 {
		t.Errorf("the caller Device's stream tokens = %d, want 1 (kept)", n)
	}
	if n := srv.CountStreamTokensForSession(theirs.SessionID); n != 0 {
		t.Errorf("another Device's stream tokens = %d, want 0 (revoked)", n)
	}
}

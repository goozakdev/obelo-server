package api_test

import (
	"bufio"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/api"
	"github.com/goozakdev/obelo-server/internal/enrich"
	"github.com/goozakdev/obelo-server/internal/testharness"
)

// openEventStreamUntilEnd is openEventStream plus a channel that closes when the
// server ends the response, so a test can assert a stream was cut and not merely
// quiet.
func openEventStreamUntilEnd(t *testing.T, ctx context.Context, srv *testharness.Server, token string) (<-chan string, <-chan struct{}) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL("/api/v1/events"), nil)
	if err != nil {
		t.Fatalf("building events request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("events GET: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events GET = %d, want 200", resp.StatusCode)
	}
	lines := make(chan string, 128)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	waitForLine(t, lines, func(s string) bool { return strings.HasPrefix(s, ": connected") })
	return lines, ended
}

// requireStreamEnds fails unless the server ends the stream, and fails if any
// event arrived on it meanwhile: a revoked subscriber must not see a thing.
func requireStreamEnds(t *testing.T, lines <-chan string, ended <-chan struct{}) {
	t.Helper()
	timeout := time.After(settleTimeout)
	for {
		select {
		case l := <-lines:
			if strings.HasPrefix(l, "event:") || strings.HasPrefix(l, "data:") {
				t.Fatalf("revoked stream still received %q", l)
			}
		case <-ended:
			return
		case <-timeout:
			t.Fatal("stream was not ended after access was revoked")
		}
	}
}

// seedRevocationTitle inserts one directPlay-able movie Title with a small dummy
// File.
func seedRevocationTitle(t *testing.T, srv *testharness.Server, dir, titleID, libID, rating string) {
	t.Helper()
	media := filepath.Join(dir, titleID+".mp4")
	if err := os.WriteFile(media, []byte("DUMMY-"+titleID), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	srv.Exec(`INSERT INTO titles (id, library_id, kind, title, year, identity_key, sort_title, added_at, content_rating)
	          VALUES (?,?,'movie',?,2001,?,?,?,?)`, titleID, libID, "Dummy "+titleID, "dummy:"+titleID, "dummy "+titleID, now, rating)
	srv.Exec(`INSERT INTO editions (id, title_id, name) VALUES (?,?, '')`, "e-"+titleID, titleID)
	srv.Exec(`INSERT INTO files (id, edition_id, path, container, video_codec, audio_codec, width, height,
	          bitrate, duration_ms, size_bytes, present, part_ordinal)
	          VALUES (?,?,?,'mp4','h264','aac',1280,720,1000000,60000,?,1,1)`, "f-"+titleID, "e-"+titleID, media, len("DUMMY-"+titleID))
	srv.Exec(`INSERT INTO streams (id, file_id, stream_index, kind, codec, width, height, is_default)
	          VALUES (?,?,0,'video','h264',1280,720,1)`, "sv-"+titleID, "f-"+titleID)
	srv.Exec(`INSERT INTO streams (id, file_id, stream_index, kind, codec, channels, is_default)
	          VALUES (?,?,1,'audio','aac',2,1)`, "sa-"+titleID, "f-"+titleID)
}

// TestEventsStreamEndsWhenItsUserIsDeleted: an open /events stream does not
// outlive the User it authenticated. The deleted Admin goes on receiving the
// admin-only session events if the subscription is not cut.
func TestEventsStreamEndsWhenItsUserIsDeleted(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	seedRevocationTitle(t, srv, root, "t-rev", libID, "")

	exID := srv.CreateUser(admin, "exadmin", "exadminpass-123", "admin")
	ex := srv.LoginAs("exadmin", "exadminpass-123")
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	grantLibraries(t, srv, admin, kidID, libID)
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, ex)

	if st, _ := srv.JSON(http.MethodDelete, "/api/v1/users/"+exID, admin, nil, nil); st != http.StatusNoContent {
		t.Fatalf("delete user = %d", st)
	}
	// Anything the kid does now would reach a still-subscribed admin.
	srv.JSON(http.MethodPost, "/api/v1/titles/t-rev/playback", kid, mp4Profile(), nil)
	requireStreamEnds(t, lines, ended)
}

// TestEventsStreamEndsOnLogout: logging out ends the stream the token opened.
func TestEventsStreamEndsOnLogout(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	grantLibraries(t, srv, admin, kidID, libID)
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	if st, _ := srv.JSON(http.MethodPost, "/api/v1/auth/logout", kid, nil, nil); st != http.StatusNoContent {
		t.Fatalf("logout = %d", st)
	}
	scanLib(t, srv, admin, libID, "")
	requireStreamEnds(t, lines, ended)
}

type devicesBody struct {
	Devices []struct {
		ID string `json:"id"`
	} `json:"devices"`
}

// TestEventsStreamEndsOnDeviceDelete: deleting the Device a stream's token belongs
// to ends the stream, whoever deletes it.
func TestEventsStreamEndsOnDeviceDelete(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	root := t.TempDir()
	libID := createMovieLibrary(t, srv, admin, root)
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	grantLibraries(t, srv, admin, kidID, libID)
	kid := srv.LoginAs("kid", "kidpass-12345")

	var devs devicesBody
	if st, b := srv.AuthGET("/api/v1/devices", kid, &devs); st != http.StatusOK || len(devs.Devices) == 0 {
		t.Fatalf("devices = %d %s", st, b)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	if st, b := srv.JSON(http.MethodDelete, "/api/v1/devices/"+devs.Devices[0].ID, admin, nil, nil); st != http.StatusNoContent {
		t.Fatalf("delete device = %d %s", st, b)
	}
	scanLib(t, srv, admin, libID, "")
	requireStreamEnds(t, lines, ended)
}

// TestEventsStreamEndsOnAdminPasswordReset: an Admin's password reset ends the
// target's open streams (the reset is how a lost or stolen credential is cut off).
func TestEventsStreamEndsOnAdminPasswordReset(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	if st, b := srv.JSON(http.MethodPut, "/api/v1/users/"+kidID+"/password", admin,
		map[string]any{"password": "another-pass-456"}, nil); st != http.StatusNoContent {
		t.Fatalf("reset = %d %s", st, b)
	}
	requireStreamEnds(t, lines, ended)
}

// TestEventsStreamEndsOnGrantRemoval: a Member whose Library grant is removed
// stops receiving that Library's events on the stream they already had open.
func TestEventsStreamEndsOnGrantRemoval(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	libID := createMovieLibrary(t, srv, admin, t.TempDir())
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	grantLibraries(t, srv, admin, kidID, libID)
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	grantLibraries(t, srv, admin, kidID)
	scanLib(t, srv, admin, libID, "")
	requireStreamEnds(t, lines, ended)
}

// TestEventsStreamEndsOnRatingCeilingChange: a ceiling change re-judges the open
// stream (a reconnect resolves the new scope).
func TestEventsStreamEndsOnRatingCeilingChange(t *testing.T) {
	t.Parallel()
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	libID := createMovieLibrary(t, srv, admin, t.TempDir())
	kidID := srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	grantLibraries(t, srv, admin, kidID, libID)
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	setRatingCeiling(t, srv, admin, kidID, "PG-13")
	requireStreamEnds(t, lines, ended)
}

// TestEventsStreamEndsWhenItsTokenStopsAuthenticating: the periodic re-check is the
// backstop for a revocation no hook announced (here, the token row vanishing
// underneath the server). Not parallel: it shortens a package-level interval.
func TestEventsStreamEndsWhenItsTokenStopsAuthenticating(t *testing.T) {
	restore := api.SetEventsRecheckEveryForTest(50 * time.Millisecond)
	t.Cleanup(restore)
	srv := testharness.New(t)
	admin := adminToken(t, srv)
	srv.CreateUser(admin, "kid", "kidpass-12345", "member")
	kid := srv.LoginAs("kid", "kidpass-12345")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines, ended := openEventStreamUntilEnd(t, ctx, srv, kid)

	srv.Exec(`DELETE FROM auth_tokens WHERE user_id = (SELECT id FROM users WHERE username = 'kid')`)
	requireStreamEnds(t, lines, ended)
}

// TestEnrichProgressIsScopedToItsLibrary: enrichProgress names a Library and its
// counts, so a Member or linked peer with no grant to it must not receive it
// (scanProgress is already scoped this way), while an Admin and a granted Member do.
func TestEnrichProgressIsScopedToItsLibrary(t *testing.T) {
	t.Parallel()
	prov := &fakeProvider{fn: func(enrich.TitleRef) (enrich.TitleMetadata, error) { return richMeta(), nil }}
	srv := testharness.New(t,
		testharness.WithEnrichmentKey("test-key"),
		testharness.WithMetadataProvider(prov),
		testharness.WithArtworkFetcher(&fakeFetcher{data: []byte("x")}),
	)
	admin := adminToken(t, srv)
	hidden := createMovieLibrary(t, srv, admin, t.TempDir())
	granted := srv.CreateUser(admin, "granted", "memberpass123", "member")
	grantLibraries(t, srv, admin, granted, hidden)
	srv.CreateUser(admin, "nogrant", "memberpass123", "member")
	grantedTok := srv.LoginAs("granted", "memberpass123")
	noGrantTok := srv.LoginAs("nogrant", "memberpass123")
	peer := srv.IssueTokenForUser(createRemoteUser(t, srv, admin, "Peer Scope"), "peer-scope")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adminLines := openEventStream(t, ctx, srv, admin)
	grantedLines := openEventStream(t, ctx, srv, grantedTok)
	noGrantLines := openEventStream(t, ctx, srv, noGrantTok)
	peerLines := openEventStream(t, ctx, srv, peer)

	srv.AwaitEnrichPass(hidden)
	if st, body := srv.JSON(http.MethodPost, "/api/v1/libraries/"+hidden+"/enrich", admin, nil, nil); st != http.StatusAccepted {
		t.Fatalf("enrich = %d; %s", st, body)
	}
	isProgress := func(s string) bool { return strings.Contains(s, "event: "+enrichProgressEventName) }
	waitForLine(t, adminLines, isProgress)
	waitForLine(t, grantedLines, isProgress)
	// Gating happens at Publish, so once the Admin's terminal event is out anything
	// meant for the ungranted streams is already in their buffers.
	waitForLine(t, adminLines, func(s string) bool { return strings.Contains(s, `"complete":true`) })
	for name, ch := range map[string]<-chan string{"member": noGrantLines, "peer": peerLines} {
	drain:
		for {
			select {
			case l := <-ch:
				if strings.Contains(l, hidden) || isProgress(l) {
					t.Fatalf("%s without a grant received %q", name, l)
				}
			default:
				break drain
			}
		}
	}
}

package store_test

import (
	"testing"

	"github.com/goozakdev/obelo-server/internal/store"
)

// seedSessions gives u1 three bearer tokens (keep, gone and a stream-token pair
// per playback session s-keep / s-gone), an approved pairing, and u2 a bearer,
// a stream token and a pairing of their own.
func seedSessions(t *testing.T, db *store.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO users (id, username, role, password_hash) VALUES ('u1','ada','member','old'), ('u2','bo','member','x')`)
	mustExec(t, db, `INSERT INTO devices (id, user_id, client_id, name, platform) VALUES
		('d1','u1','c1','Phone','ios'), ('d2','u1','c2','Laptop','mac'), ('d3','u2','c3','Tablet','ios')`)
	for _, tok := range [][3]string{{"keep", "d1", "u1"}, {"gone", "d2", "u1"}, {"theirs", "d3", "u2"}} {
		if err := db.InsertToken(tok[0], tok[1], tok[2]); err != nil {
			t.Fatal(err)
		}
	}
	for _, st := range [][3]string{{"st-keep", "s-keep", "u1"}, {"st-gone", "s-gone", "u1"}, {"st-theirs", "s-theirs", "u2"}} {
		if err := db.InsertStreamToken(store.StreamToken{
			TokenHash: st[0], SessionID: st[1], UserID: st[2],
			CreatedAt: "2026-01-01T00:00:00Z", ExpiresAt: "2999-01-01T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, u := range []string{"u1", "u2"} {
		mustExec(t, db, `INSERT INTO device_auth_requests
			(device_code_hash, user_code, client_id, device_name, device_platform, state, approved_user_id, created_at, expires_at)
			VALUES (?, ?, 'tv', 'TV', 'tv', 'approved', ?, '2026-01-01T00:00:00Z', '2999-01-01T00:00:00Z')`,
			"dc"+u, "code"+string(rune('A'+i)), u)
	}
}

func alive(t *testing.T, db *store.DB, query string, args ...any) bool {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// SetPasswordEndingOtherSessions sets the hash and ends every session of the
// User but the kept bearer and the kept Playback sessions' stream tokens, and
// touches nobody else's.
func TestSetPasswordEndingOtherSessions(t *testing.T) {
	db := openTemp(t)
	seedSessions(t, db)

	if err := db.SetPasswordEndingOtherSessions("u1", "new", "keep", []string{"s-keep"}); err != nil {
		t.Fatal(err)
	}
	if u, err := db.UserByID("u1"); err != nil || u.PasswordHash != "new" {
		t.Fatalf("hash = %q, %v; want new", u.PasswordHash, err)
	}
	for hash, want := range map[string]bool{"keep": true, "gone": false, "theirs": true} {
		if got := alive(t, db, `SELECT COUNT(*) FROM auth_tokens WHERE token_hash = ?`, hash); got != want {
			t.Errorf("bearer %q alive = %v, want %v", hash, got, want)
		}
	}
	for hash, want := range map[string]bool{"st-keep": true, "st-gone": false, "st-theirs": true} {
		if got := alive(t, db, `SELECT COUNT(*) FROM stream_tokens WHERE token_hash = ?`, hash); got != want {
			t.Errorf("stream token %q alive = %v, want %v", hash, got, want)
		}
	}
	for code, want := range map[string]bool{"dcu1": false, "dcu2": true} {
		if got := alive(t, db, `SELECT COUNT(*) FROM device_auth_requests WHERE device_code_hash = ?`, code); got != want {
			t.Errorf("pairing %q alive = %v, want %v", code, got, want)
		}
	}
}

// With no Playback session to keep, every stream token of the User goes.
func TestSetPasswordEndingOtherSessionsWithNoKeptPlayback(t *testing.T) {
	db := openTemp(t)
	seedSessions(t, db)
	if err := db.SetPasswordEndingOtherSessions("u1", "new", "keep", nil); err != nil {
		t.Fatal(err)
	}
	if alive(t, db, `SELECT COUNT(*) FROM stream_tokens WHERE user_id = 'u1'`) {
		t.Error("u1 still holds a stream token")
	}
	if !alive(t, db, `SELECT COUNT(*) FROM stream_tokens WHERE user_id = 'u2'`) {
		t.Error("u2's stream token was revoked")
	}
}

// A failure partway leaves the old password and every session intact.
func TestSetPasswordEndingOtherSessionsRollsBackOnFailure(t *testing.T) {
	db := openTemp(t)
	seedSessions(t, db)
	mustExec(t, db, `CREATE TRIGGER boom BEFORE DELETE ON device_auth_requests
		BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	if err := db.SetPasswordEndingOtherSessions("u1", "new", "keep", []string{"s-keep"}); err == nil {
		t.Fatal("want an error from the failing revocation")
	}
	if u, err := db.UserByID("u1"); err != nil || u.PasswordHash != "old" {
		t.Fatalf("hash = %q, %v; want the old one", u.PasswordHash, err)
	}
	if !alive(t, db, `SELECT COUNT(*) FROM auth_tokens WHERE token_hash = 'gone'`) {
		t.Error("the other bearer was revoked despite the rollback")
	}
	if !alive(t, db, `SELECT COUNT(*) FROM stream_tokens WHERE token_hash = 'st-gone'`) {
		t.Error("the other stream token was revoked despite the rollback")
	}
}

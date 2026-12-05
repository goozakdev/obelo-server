package api_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

// A linked sharer controls the ids in its export feed (ADR-0056). Whatever it
// puts in one — a path separator, a ".." walk — must never reach the home
// Server's filesystem: the relayed-artwork cache is keyed on local values only,
// and a feed carrying such an id is not applied.
func TestLinkedPeerEntityIDCannotEscapeTheArtworkCache(t *testing.T) {
	const evilTitleID = "x/../../../peer-escape"
	payload := []byte("\x89PNG\r\n\x1a\nPEER-CONTROLLED-BYTES")

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		switch {
		case p == "/api/v1/server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "peer-1", "name": "Peer",
				"features":            map[string]bool{"serverLinking": true},
				"linkProtocolVersion": 1,
			})
		case p == "/api/v1/auth/link/redeem":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "peer-token", "device": map[string]any{"id": "dev-1"}, "linkProtocolVersion": 1,
			})
		case p == "/api/v1/libraries":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"libraries": []map[string]any{{"id": "rl1", "name": "Shared", "kind": "movie"}},
			})
		case p == "/api/v1/libraries/rl1/export":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"linkProtocolVersion": 1,
				"library":             map[string]any{"id": "rl1", "kind": "movie", "name": "Shared"},
				"entities": []map[string]any{
					{"type": "title", "id": evilTitleID, "updatedAt": "2026-01-01T00:00:00Z",
						"data": map[string]any{"title": "Innocent Movie", "year": 2020, "artworkRoles": []string{"poster"}, "artworkVersion": "1"}},
					{"type": "edition", "id": "ed1", "parentId": evilTitleID, "updatedAt": "2026-01-01T00:00:00Z",
						"data": map[string]any{"name": ""}},
					{"type": "file", "id": "f1", "parentId": "ed1", "updatedAt": "2026-01-01T00:00:00Z",
						"data": map[string]any{"container": "mp4", "durationMs": 1000}},
				},
				"nextCursor": "",
				"checkpoint": "c1",
			})
		case strings.Contains(p, "/artwork/"):
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(peer.Close)

	home := testharness.New(t)
	homeAdmin := adminToken(t, home)

	invJSON, _ := json.Marshal(map[string]any{
		"v": 1, "id": "peer-1", "name": "Peer", "origins": []string{peer.URL},
		"code": "c0de", "exp": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	invite := "obelo-link:" + base64.RawURLEncoding.EncodeToString(invJSON)

	var l linkResp
	st, body := postLink(t, home, homeAdmin, invite, &l)
	t.Logf("POST /links = %d: %s", st, body)

	// If the feed was applied anyway, ask for the artwork the way a member would.
	for _, lib := range l.Libraries {
		var raw map[string]any
		if st, _ := home.AuthGET("/api/v1/libraries/"+lib.ID+"/titles?limit=100", homeAdmin, &raw); st != http.StatusOK {
			continue
		}
		for _, row := range rawList(raw, "titles") {
			home.AuthGET("/api/v1/titles/"+str(row, "id")+"/artwork/poster", homeAdmin, nil)
		}
	}

	// Nothing named after the peer's id may exist anywhere near the data dir.
	parent := filepath.Dir(home.DataDir)
	_ = filepath.Walk(parent, func(path string, info os.FileInfo, err error) error {
		if err == nil && strings.Contains(info.Name(), "peer-escape") {
			t.Errorf("peer-controlled id created %s", path)
		}
		return nil
	})
}

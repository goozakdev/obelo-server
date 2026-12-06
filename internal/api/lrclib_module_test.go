package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/goozakdev/obelo-server/internal/bundled"
	"github.com/goozakdev/obelo-server/internal/plugins/plugintest"
	"github.com/goozakdev/obelo-server/internal/testharness"
)

// TestTheRealLRCLIBModuleAnswersALyricsOpenFromItsSource drives the shipped
// lrclib wasm module through the real sandbox, with its manifest's default URL
// pointed at an httptest stand-in for LRCLIB. It is installed under its own id
// (the Bundled lrclib is switched off), and the fetch policy is told the stub's
// address is the operator's own, as every other Lyric suite does; nothing in
// production overrides a lyric provider's URL.
func TestTheRealLRCLIBModuleAnswersALyricsOpenFromItsSource(t *testing.T) {
	t.Parallel()
	const id = "lrclib-wasm"
	var (
		mu      sync.Mutex
		queries []map[string]string
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := map[string]string{"path": r.URL.Path}
		for k := range r.URL.Query() {
			q[k] = r.URL.Query().Get(k)
		}
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		if r.URL.Path != "/api/get" {
			http.NotFound(w, r)
			return
		}
		dur, _ := strconv.ParseFloat(q["duration"], 64)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trackName": q["track_name"], "artistName": q["artist_name"], "duration": dur,
			"syncedLyrics": "[00:00.10] Stub line one\n[00:00.60] Stub line two\n",
			"plainLyrics":  "Stub line one\nStub line two",
		})
	}))
	t.Cleanup(stub.Close)

	manifest, err := bundled.Manifest("lrclib")
	if err != nil {
		t.Fatalf("reading the shipped lrclib manifest: %v", err)
	}
	module, err := bundled.Module("lrclib")
	if err != nil {
		t.Fatalf("reading the shipped lrclib module: %v", err)
	}
	manifest.ID = id
	manifest.Settings.DefaultURL = stub.URL + "/api"
	dataDir := t.TempDir()
	plugintest.InstallModule(t, dataDir, manifest, module)

	album := fetchedLyricsFixture(t)
	srv := testharness.New(t, testharness.WithDataDir(dataDir),
		testharness.WithPluginFetchesExemptAt(stub.Listener.Addr().String()))
	token := adminToken(t, srv)
	switchBundledLyricsOff(t, srv, token)
	libID := createMusicLibrary(t, srv, token, filepath.Dir(filepath.Dir(album)))
	scanLib(t, srv, token, libID, "")
	putConsent(t, srv, token, true)

	artistID := findArtist(t, listArtists(t, srv, token, libID), "Lyric Band")
	albums := artistAlbums(t, srv, token, artistID)
	if len(albums.Albums) != 1 {
		t.Fatalf("albums = %+v, want the one fixture album", albums.Albums)
	}
	tracks := map[string]string{}
	for _, tr := range albumTracks(t, srv, token, albums.Albums[0].ID).Tracks {
		tracks[tr.Title] = tr.ID
	}

	got := readLyrics(t, srv, token, tracks["Nothing Local"])
	if got.Lyrics == nil || got.Lyrics.Kind != "synced" || got.Lyrics.Source != "fetched" {
		t.Fatalf("lyrics = %+v, want synced from a fetched provider", got.Lyrics)
	}
	want := []lyricLineResp{{StartMs: 100, Text: "Stub line one"}, {StartMs: 600, Text: "Stub line two"}}
	if len(got.Lyrics.Lines) != len(want) {
		t.Fatalf("lines = %+v, want %+v", got.Lyrics.Lines, want)
	}
	for i := range want {
		if got.Lyrics.Lines[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i, got.Lyrics.Lines[i], want[i])
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(queries) == 0 {
		t.Fatal("the stub was never asked")
	}
	if q := queries[0]; q["path"] != "/api/get" || q["artist_name"] != "Lyric Band" || q["track_name"] != "Nothing Local" {
		t.Fatalf("first request = %v, want /api/get for Lyric Band / Nothing Local", q)
	}
}

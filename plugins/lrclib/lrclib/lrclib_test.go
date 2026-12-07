package lrclib

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
	"github.com/goozakdev/obelo-server/pluginsdk/sdktest"
)

// The LRCLIB plugin against an in-memory host — no network. Each case stubs the
// two endpoints and asserts what the plugin answers.

const base = "https://lrclib.test/api"

// stub is an LRCLIB stand-in: /get answers get (a status and body), /search
// answers search; paths records every request path in order.
type stub struct {
	getStatus    int
	getBody      string
	searchStatus int
	searchBody   string

	mu    sync.Mutex
	paths []string
	query []string
}

func (s *stub) host() *sdktest.Host {
	return sdktest.New(
		sdktest.WithSettings(pluginapi.Settings{Enabled: true, URL: base}),
		sdktest.WithHandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.paths = append(s.paths, r.URL.Path)
			s.query = append(s.query, r.URL.RawQuery)
			s.mu.Unlock()
			status, body := http.StatusNotFound, ""
			switch r.URL.Path {
			case "/api/get":
				status, body = s.getStatus, s.getBody
			case "/api/search":
				status, body = s.searchStatus, s.searchBody
			}
			if status == 0 {
				status = http.StatusNotFound
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}),
	)
}

func ask(t *testing.T, s *stub, req pluginapi.LyricsRequest) (pluginapi.LyricsResponse, error) {
	t.Helper()
	return New(s.host()).Lyrics(context.Background(), req)
}

var request = pluginapi.LyricsRequest{Artist: "Lyric Band", Title: "Words", Album: "Words", DurationMs: 215000}

func TestGetHitSynced(t *testing.T) {
	s := &stub{getStatus: 200, getBody: `{"trackName":"Words","artistName":"Lyric Band","duration":214.6,"instrumental":false,
"plainLyrics":"First\nSecond","syncedLyrics":"[ar:Lyric Band]\n[00:01.50] First\n[00:03.25]\n[01:02.5] Second"}`}
	resp, err := ask(t, s, request)
	if err != nil {
		t.Fatalf("Lyrics: %v", err)
	}
	if resp.Kind != pluginapi.LyricsSynced || resp.DurationMs != 214600 {
		t.Fatalf("response = %+v, want synced with duration 214600", resp)
	}
	want := []pluginapi.LyricLine{{StartMs: 1500, Text: "First"}, {StartMs: 3250, Text: ""}, {StartMs: 62500, Text: "Second"}}
	if len(resp.Lines) != len(want) {
		t.Fatalf("lines = %+v, want %+v", resp.Lines, want)
	}
	for i := range want {
		if resp.Lines[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i, resp.Lines[i], want[i])
		}
	}
	if len(s.paths) != 1 || !strings.Contains(s.query[0], "duration=215") || !strings.Contains(s.query[0], "artist_name=Lyric+Band") {
		t.Fatalf("requests = %v %v, want one /get carrying artist and a duration of 215 seconds", s.paths, s.query)
	}
}

func TestGetHitPlainOnly(t *testing.T) {
	s := &stub{getStatus: 200, getBody: `{"duration":215,"instrumental":false,"plainLyrics":"First\nSecond\n","syncedLyrics":null}`}
	resp, err := ask(t, s, request)
	if err != nil {
		t.Fatalf("Lyrics: %v", err)
	}
	if resp.Kind != pluginapi.LyricsPlain || resp.Text != "First\nSecond" {
		t.Fatalf("response = %+v, want plain \"First\\nSecond\"", resp)
	}
}

func TestGet404FallsBackToSearch(t *testing.T) {
	s := &stub{getStatus: 404, searchStatus: 200, searchBody: `[
{"duration":300,"instrumental":false,"plainLyrics":"Wrong cut","syncedLyrics":""},
{"duration":216,"instrumental":false,"plainLyrics":"Right cut","syncedLyrics":"[00:02.00] Right cut"}]`}
	resp, err := ask(t, s, request)
	if err != nil {
		t.Fatalf("Lyrics: %v", err)
	}
	if resp.Kind != pluginapi.LyricsSynced || len(resp.Lines) != 1 || resp.Lines[0].Text != "Right cut" || resp.DurationMs != 216000 {
		t.Fatalf("response = %+v, want the second result, synced, 216000 ms", resp)
	}
	if len(s.paths) != 2 || s.paths[0] != "/api/get" || s.paths[1] != "/api/search" {
		t.Fatalf("requests = %v, want /get then /search", s.paths)
	}
}

func TestSearchWithNoDurationTakesTheFirst(t *testing.T) {
	s := &stub{searchStatus: 200, searchBody: `[{"duration":300,"plainLyrics":"First hit"},{"duration":216,"plainLyrics":"Second"}]`}
	req := request
	req.DurationMs = 0
	resp, err := ask(t, s, req)
	if err != nil || resp.Text != "First hit" {
		t.Fatalf("response = %+v, %v; want the first result's plain words", resp, err)
	}
}

func TestSearchWithNothingInToleranceIsEmpty(t *testing.T) {
	s := &stub{searchStatus: 200, searchBody: `[{"duration":300,"plainLyrics":"Wrong cut"}]`}
	resp, err := ask(t, s, request)
	if err != nil || resp.Kind != "" {
		t.Fatalf("response = %+v, %v; want the empty answer", resp, err)
	}
}

func TestInstrumentalIsEmpty(t *testing.T) {
	s := &stub{getStatus: 200, getBody: `{"duration":215,"instrumental":true,"plainLyrics":"","syncedLyrics":""}`}
	resp, err := ask(t, s, request)
	if err != nil || resp.Kind != "" || len(resp.Lines) != 0 || resp.Text != "" {
		t.Fatalf("response = %+v, %v; want the empty answer", resp, err)
	}
}

func TestServerErrorIsAnError(t *testing.T) {
	for _, s := range []*stub{
		{getStatus: 503},
		{getStatus: 404, searchStatus: 500},
	} {
		if resp, err := ask(t, s, request); err == nil {
			t.Fatalf("a 5xx answered %+v with no error; want an error, which the host does not remember as a miss", resp)
		}
	}
}

func TestNothingFoundAnywhereIsEmpty(t *testing.T) {
	resp, err := ask(t, &stub{}, request)
	if err != nil || resp.Kind != "" {
		t.Fatalf("response = %+v, %v; want the empty answer when both endpoints 404", resp, err)
	}
}

func lrcLines(t *testing.T, lrc string) []pluginapi.LyricLine {
	t.Helper()
	body, err := json.Marshal(map[string]any{"duration": 215, "syncedLyrics": lrc})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ask(t, &stub{getStatus: 200, getBody: string(body)}, request)
	if err != nil {
		t.Fatalf("Lyrics: %v", err)
	}
	return resp.Lines
}

func wantLines(t *testing.T, got, want []pluginapi.LyricLine) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("lines = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestMultipleStampsOnOneLine(t *testing.T) {
	got := lrcLines(t, "[00:10.00][01:20.50] Chorus words")
	wantLines(t, got, []pluginapi.LyricLine{{StartMs: 10000, Text: "Chorus words"}, {StartMs: 80500, Text: "Chorus words"}})
}

func TestThreeDigitMilliseconds(t *testing.T) {
	got := lrcLines(t, "[00:01.250] Quarter\n[00:02.5] Half")
	wantLines(t, got, []pluginapi.LyricLine{{StartMs: 1250, Text: "Quarter"}, {StartMs: 2500, Text: "Half"}})
}

func TestTagAfterStampKeepsTheLine(t *testing.T) {
	got := lrcLines(t, "[00:12.00][Chorus] la la")
	wantLines(t, got, []pluginapi.LyricLine{{StartMs: 12000, Text: "[Chorus] la la"}})
}

func TestHeaderTagLinesAreSkipped(t *testing.T) {
	got := lrcLines(t, "[ar:Lyric Band]\n[ti:Words]\n[00:01.00] First")
	wantLines(t, got, []pluginapi.LyricLine{{StartMs: 1000, Text: "First"}})
}

func TestGet404WithNoSearchHitIsEmptyNotAnError(t *testing.T) {
	resp, err := ask(t, &stub{getStatus: 404, searchStatus: 404}, request)
	if err != nil || resp.Kind != "" {
		t.Fatalf("response = %+v, %v; want the empty answer and no error", resp, err)
	}
}

func TestRateLimitIsAnError(t *testing.T) {
	if resp, err := ask(t, &stub{getStatus: 429}, request); err == nil {
		t.Fatalf("a 429 answered %+v with no error; want an error", resp)
	}
}

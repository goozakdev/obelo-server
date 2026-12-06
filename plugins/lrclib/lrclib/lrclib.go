// Package lrclib is the Obelo Lyric provider for LRCLIB (https://lrclib.net), as
// a Bundled plugin (ADR-0059).
//
// LRCLIB is a community lyrics database that needs no account or key. A track is
// looked up by artist, title and length: `/get` first, which answers one record
// or 404, and on a 404 `/search`, whose first usable result is taken.
//
// # What the host judges and what this decides
//
// The plugin answers what LRCLIB has and nothing more: Synced when the record
// carries `syncedLyrics`, else Plain from `plainLyrics`, with the record's own
// length so the host can tell whether the timing fits the track. An instrumental,
// or a record with no words, is the empty answer — nothing found.
//
// # Where an error goes
//
// A Lyric provider's Go error means "I could not ask", and the host does not
// remember it as a miss. So a transport failure, a refusal, or a 5xx is an error
// here, and a 404 is not: LRCLIB saying it has no such record is an answer.
package lrclib

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
	"github.com/goozakdev/obelo-server/pluginsdk"
)

// DefaultBaseURL is the public LRCLIB API, used when the Settings carry no URL.
// The host normally supplies the manifest's defaultUrl.
const DefaultBaseURL = "https://lrclib.net/api"

// durationToleranceMs is how far a search result's length may be from the
// track's own and still be taken for the same recording. It is the host's own
// tolerance for trusting a Synced answer's timing.
const durationToleranceMs = 3000

// Provider is the LRCLIB plugin. It holds the host and nothing else.
type Provider struct {
	host pluginsdk.Host
}

var _ pluginapi.LyricProvider = (*Provider)(nil)

// New builds the provider over a host — pluginsdk.Sandbox() inside the module,
// an sdktest.Host in a native test.
func New(host pluginsdk.Host) *Provider {
	return &Provider{host: host}
}

// record is the part of an LRCLIB lyrics document this plugin reads. Duration is
// seconds, and fractional.
type record struct {
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

func (r record) durationMs() int64 { return int64(math.Round(r.Duration * 1000)) }

func (r record) hasWords() bool {
	return !r.Instrumental && (strings.TrimSpace(r.SyncedLyrics) != "" || strings.TrimSpace(r.PlainLyrics) != "")
}

// Lyrics asks LRCLIB for the track's words.
func (p *Provider) Lyrics(ctx context.Context, req pluginapi.LyricsRequest) (pluginapi.LyricsResponse, error) {
	if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Artist) == "" {
		return pluginapi.LyricsResponse{}, nil
	}
	rec, found, err := p.get(ctx, req)
	if err != nil {
		return pluginapi.LyricsResponse{}, fmt.Errorf("lrclib: get: %w", err)
	}
	if !found {
		rec, found, err = p.search(ctx, req)
		if err != nil {
			return pluginapi.LyricsResponse{}, fmt.Errorf("lrclib: search: %w", err)
		}
	}
	if !found || !rec.hasWords() {
		return pluginapi.LyricsResponse{}, nil
	}
	if lines := parseLRC(rec.SyncedLyrics); len(lines) > 0 {
		return pluginapi.LyricsResponse{Kind: pluginapi.LyricsSynced, Lines: lines, DurationMs: rec.durationMs()}, nil
	}
	if text := strings.TrimSpace(rec.PlainLyrics); text != "" {
		return pluginapi.LyricsResponse{Kind: pluginapi.LyricsPlain, Text: text}, nil
	}
	return pluginapi.LyricsResponse{}, nil
}

// get is LRCLIB's exact lookup. A 404 is "no such record", not a failure.
func (p *Provider) get(ctx context.Context, req pluginapi.LyricsRequest) (record, bool, error) {
	q := url.Values{}
	q.Set("artist_name", req.Artist)
	q.Set("track_name", req.Title)
	if req.Album != "" {
		q.Set("album_name", req.Album)
	}
	if req.DurationMs > 0 {
		q.Set("duration", strconv.FormatInt(int64(math.Round(float64(req.DurationMs)/1000)), 10))
	}
	var rec record
	if err := pluginsdk.GetJSON(ctx, p.host, p.baseURL()+"/get", q, &rec, p.headers()...); err != nil {
		var fe *pluginsdk.FetchError
		if errors.As(err, &fe) && fe.IsNotFound() {
			return record{}, false, nil
		}
		return record{}, false, err
	}
	return rec, true, nil
}

// search is the fallback: the first result with words whose length fits the
// track's, or just the first with words when the request carries no length.
func (p *Provider) search(ctx context.Context, req pluginapi.LyricsRequest) (record, bool, error) {
	q := url.Values{}
	q.Set("artist_name", req.Artist)
	q.Set("track_name", req.Title)
	var recs []record
	if err := pluginsdk.GetJSON(ctx, p.host, p.baseURL()+"/search", q, &recs, p.headers()...); err != nil {
		var fe *pluginsdk.FetchError
		if errors.As(err, &fe) && fe.IsNotFound() {
			return record{}, false, nil
		}
		return record{}, false, err
	}
	for _, r := range recs {
		if !r.hasWords() {
			continue
		}
		if req.DurationMs > 0 {
			d := r.durationMs() - req.DurationMs
			if d < 0 {
				d = -d
			}
			if d > durationToleranceMs {
				continue
			}
		}
		return r, true, nil
	}
	return record{}, false, nil
}

// baseURL is the API root: the Settings' URL, else the public one.
func (p *Provider) baseURL() string {
	base := strings.TrimSpace(p.host.Settings().URL)
	if base == "" {
		base = DefaultBaseURL
	}
	return strings.TrimRight(base, "/")
}

func (p *Provider) headers() []pluginapi.FetchHeader {
	return []pluginapi.FetchHeader{pluginsdk.Header("Accept", "application/json")}
}

// parseLRC reads LRC text into timed lines. A line may carry several
// `[mm:ss.xx]` stamps, each of which starts the same words; tags that are not
// stamps (`[ar:Artist]`) and lines with no stamp are skipped, while a tag after
// the stamps (`[00:12.00][Chorus] la`) stays in the text. The result is in file
// order; the host sorts it.
func parseLRC(lrc string) []pluginapi.LyricLine {
	var out []pluginapi.LyricLine
	for _, raw := range strings.Split(strings.ReplaceAll(lrc, "\r\n", "\n"), "\n") {
		rest := strings.TrimSpace(raw)
		var stamps []int64
		for strings.HasPrefix(rest, "[") {
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				break
			}
			ms, ok := parseStamp(rest[1:end])
			if !ok {
				break
			}
			stamps = append(stamps, ms)
			rest = rest[end+1:]
		}
		text := strings.TrimSpace(rest)
		for _, ms := range stamps {
			out = append(out, pluginapi.LyricLine{StartMs: ms, Text: text})
		}
	}
	return out
}

// parseStamp reads "mm:ss", "mm:ss.x", "mm:ss.xx" or "mm:ss.xxx" as milliseconds.
func parseStamp(s string) (int64, bool) {
	mm, ss, ok := strings.Cut(s, ":")
	if !ok {
		return 0, false
	}
	min, err := strconv.ParseInt(mm, 10, 64)
	if err != nil || min < 0 {
		return 0, false
	}
	secs, frac, _ := strings.Cut(ss, ".")
	sec, err := strconv.ParseInt(secs, 10, 64)
	if err != nil || sec < 0 || sec > 59 {
		return 0, false
	}
	var ms int64
	if frac != "" {
		if len(frac) > 3 {
			frac = frac[:3]
		}
		f, err := strconv.ParseInt(frac, 10, 64)
		if err != nil || f < 0 {
			return 0, false
		}
		for i := len(frac); i < 3; i++ {
			f *= 10
		}
		ms = f
	}
	return (min*60+sec)*1000 + ms, true
}

package enrich

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/goozakdev/obelo-server/internal/store"
	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// Go-level errors out of a Metadata provider Plugin on Lookup (obelo-server-8w2,
// ADR-0048's "did we manage to ask?" rule).
//
// A plugin call that never reached a definitive source refusal — a call whose
// caller deadline expired while queued for callMu, a context timeout or
// cancellation, or a sandbox deadline kill / trap / disabled plugin signaling
// Transient() — says nothing about the item and must be scheduled for retry
// rather than permanently parked as 'failed'.
//
// Conversely, a genuine permanent refusal (such as a guest's clean 401 rejected
// API key or an unclassified error) stays non-transient and parks the item, and
// cancellation of the enrichment worker's own shutdown context is propagated
// without being masked or parking items.

type fakeTransientSignalError struct {
	err       error
	transient bool
}

func (e fakeTransientSignalError) Error() string   { return e.err.Error() }
func (e fakeTransientSignalError) Unwrap() error   { return e.err }
func (e fakeTransientSignalError) Transient() bool { return e.transient }

// scriptedPlugin is a contract-level MetadataProvider driven by a per-call
// function, so pass-level tests can script queued deadlines, sandbox failures,
// clean refusals, worker shutdown cancellation, and recovery across passes.
type scriptedPlugin struct {
	lookup func(ctx context.Context, req pluginapi.LookupRequest) (pluginapi.LookupResponse, error)
	calls  int
}

func (s *scriptedPlugin) Lookup(ctx context.Context, req pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
	s.calls++
	return s.lookup(ctx, req)
}

func (s *scriptedPlugin) Search(context.Context, pluginapi.SearchRequest) (pluginapi.SearchResponse, error) {
	return pluginapi.SearchResponse{Outcome: pluginapi.OutcomeUnavailable}, nil
}

func (s *scriptedPlugin) ArtworkCandidates(context.Context, pluginapi.ArtworkCandidatesRequest) (pluginapi.ArtworkCandidatesResponse, error) {
	return pluginapi.ArtworkCandidatesResponse{Outcome: pluginapi.OutcomeUnavailable}, nil
}

// A queued call whose caller deadline expired before the guest ever ran wraps
// context.DeadlineExceeded. pluginProvider.Lookup must mark it transient while
// keeping the underlying cause and message intact.
func TestQueuedDeadlineErrorFromPluginIsTransient(t *testing.T) {
	queuedErr := fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", context.DeadlineExceeded)
	p := ProviderFromPlugin(fullyCapable(), &fakePlugin{lookupErr: queuedErr})

	_, err := p.Lookup(context.Background(), TitleRef{Kind: "movie", Title: "Dune", Year: 2021})
	if err == nil {
		t.Fatal("Lookup returned nil error for a queued-past-deadline call")
	}
	if !IsTransient(err) {
		t.Fatalf("err = %v is not transient; recordLeafFailure would permanently park an item whose lookup never ran (ADR-0048)", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v lost context.DeadlineExceeded from its unwrap chain", err)
	}
	if err.Error() != queuedErr.Error() {
		t.Errorf("err.Error() = %q, want %q", err.Error(), queuedErr.Error())
	}
	if errors.Is(err, ErrNoMatch) {
		t.Error("a queued deadline error must not read as ErrNoMatch")
	}
}

// A cancelled context error from a plugin lookup is transient (ADR-0048) AND
// keeps context.Canceled in its unwrap chain so callers can detect cancellation.
func TestCancelledPluginCallIsTransientAndPreservesCancellation(t *testing.T) {
	cancelErr := fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", context.Canceled)
	p := ProviderFromPlugin(fullyCapable(), &fakePlugin{lookupErr: cancelErr})

	_, err := p.Lookup(context.Background(), TitleRef{Kind: "movie", Title: "Dune"})
	if err == nil {
		t.Fatal("Lookup returned nil error for a cancelled call")
	}
	if !IsTransient(err) {
		t.Fatalf("err = %v is not transient (ADR-0048: a cancelled context is transient)", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v masked context.Canceled", err)
	}
}

// A plugin host error signaling Transient() == true (e.g., a wasm trap,
// deadline kill, or mid-pass disabled plugin from internal/plugins) is marked
// transient; Transient() == false stays permanent.
func TestTransientSignalFromPluginIsClassifiedBySignal(t *testing.T) {
	sentinel := errors.New("wasm error: unreachable")
	trapErr := fakeTransientSignalError{err: sentinel, transient: true}
	p := ProviderFromPlugin(fullyCapable(), &fakePlugin{lookupErr: trapErr})

	_, err := p.Lookup(context.Background(), TitleRef{Kind: "movie", Title: "Dune"})
	if !IsTransient(err) {
		t.Fatalf("err = %v with Transient()==true was not marked transient", err)
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("err = %v lost underlying cause %v", err, sentinel)
	}
	if err.Error() != sentinel.Error() {
		t.Errorf("err.Error() = %q, want %q", err.Error(), sentinel.Error())
	}

	nonTransient := fakeTransientSignalError{err: errors.New("permanent refusal"), transient: false}
	p2 := ProviderFromPlugin(fullyCapable(), &fakePlugin{lookupErr: nonTransient})
	_, err = p2.Lookup(context.Background(), TitleRef{Kind: "movie", Title: "Dune"})
	if IsTransient(err) {
		t.Fatalf("err = %v with Transient()==false was marked transient", err)
	}
}

// Genuine non-transient plugin errors (such as a guest's clean refusal on a
// 401 rejected API key, or a missing export) stay permanent so the item parks
// on the Admin's attention list (ADR-0048: opt-in).
func TestNonTransientPluginCallErrorStaysPermanent(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"rejected api key refusal", errors.New("the guest refused the call: tmdb lookup: status 401")},
		{"missing export", errors.New("the module does not export that call: metadata_lookup")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ProviderFromPlugin(fullyCapable(), &fakePlugin{lookupErr: tc.err})
			_, err := p.Lookup(context.Background(), TitleRef{Kind: "movie", Title: "Dune"})
			if err == nil {
				t.Fatal("Lookup returned nil error")
			}
			if IsTransient(err) {
				t.Fatalf("err = %v was marked transient — permanent refusal would loop silently instead of parking", err)
			}
			if !errors.Is(err, tc.err) {
				t.Errorf("err = %v did not preserve original error %v", err, tc.err)
			}
		})
	}
}

// End-to-end pass test over a real store through ProviderFromPlugin: a queued
// call whose deadline expired (or a plugin trap/deadline-kill signaling
// Transient()) schedules a retry instead of parking the leaf Movie, and a
// later only-new pass recovers it once the backoff expires.
func TestQueuedAndTrappedPluginLookupSchedulesRetryForLeaf(t *testing.T) {
	queuedErr := fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", context.DeadlineExceeded)
	trapErr := fakeTransientSignalError{err: errors.New("wasm error: out of bounds"), transient: true}

	for _, tc := range []struct {
		name     string
		firstErr error
	}{
		{"queued past caller deadline", queuedErr},
		{"sandbox trap or deadline kill", trapErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempt := 0
			plugin := &scriptedPlugin{
				lookup: func(_ context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
					attempt++
					if attempt == 1 {
						return pluginapi.LookupResponse{}, tc.firstErr
					}
					return pluginapi.LookupResponse{
						Outcome: pluginapi.OutcomeMatched,
						Record: pluginapi.MetadataRecord{
							Matched:    true,
							Name:       "Inception",
							Overview:   "A thief who steals corporate secrets.",
							ExternalID: "27205",
							Source:     "tmdb",
						},
					}, nil
				},
			}
			prov := ProviderFromPlugin(fullyCapable(), plugin)
			svc, db, clock := newRetryFixture(t, prov)

			res, err := svc.EnrichLibrary(context.Background(), "lib", ModeNew)
			if err != nil {
				t.Fatalf("pass 1: %v", err)
			}
			if res.Retrying != 1 || res.Failed != 0 {
				t.Fatalf("pass 1: retrying=%d failed=%d, want retrying=1 failed=0", res.Retrying, res.Failed)
			}
			got, err := db.TitleForEnrichmentByID("m1")
			if err != nil {
				t.Fatal(err)
			}
			if got.EnrichmentRetryAt == "" || got.EnrichmentAttempts != 1 {
				t.Fatalf("after pass 1: status=%q attempts=%d retryAt=%q, want retry scheduled (not parked)",
					got.EnrichmentStatus, got.EnrichmentAttempts, got.EnrichmentRetryAt)
			}
			needing, err := db.TitlesNeedingMatch("lib")
			if err != nil {
				t.Fatal(err)
			}
			if len(needing) != 0 {
				t.Fatalf("attention list has %d rows, want 0 while retry is pending", len(needing))
			}

			// Advance past backoff; the next only-new pass retries and matches.
			*clock = clock.Add(retryDelay(1))
			res, err = svc.EnrichLibrary(context.Background(), "lib", ModeNew)
			if err != nil {
				t.Fatalf("pass 2: %v", err)
			}
			if res.Matched != 1 {
				t.Fatalf("pass 2 matched=%d, want 1", res.Matched)
			}
			got, err = db.TitleForEnrichmentByID("m1")
			if err != nil {
				t.Fatal(err)
			}
			if got.EnrichmentStatus != "matched" || got.EnrichmentRetryAt != "" || got.EnrichmentAttempts != 0 {
				t.Fatalf("after recovery: status=%q attempts=%d retryAt=%q, want matched with cleared retry",
					got.EnrichmentStatus, got.EnrichmentAttempts, got.EnrichmentRetryAt)
			}
		})
	}
}

// Same guarantee for a browse parent (Show): a queued-past-deadline plugin
// error schedules a retry via recordParentFailure instead of parking the Show
// and silently stranding every Season and Episode beneath it.
func TestQueuedPluginLookupSchedulesRetryForParent(t *testing.T) {
	attempt := 0
	plugin := &scriptedPlugin{
		lookup: func(_ context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
			attempt++
			if attempt == 1 {
				return pluginapi.LookupResponse{}, fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", context.DeadlineExceeded)
			}
			return pluginapi.LookupResponse{
				Outcome: pluginapi.OutcomeMatched,
				Record: pluginapi.MetadataRecord{
					Matched:    true,
					Name:       "The Bear",
					Overview:   "A young chef returns to Chicago.",
					ExternalID: "136315",
					Source:     "tmdb",
				},
			}, nil
		},
	}
	prov := ProviderFromPlugin(fullyCapable(), plugin)
	svc, db, clock := newRetryFixture(t, prov)
	if _, err := db.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tv', 'TV', 'tv')`); err != nil {
		t.Fatalf("seed tv library: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO shows (id, library_id, title, identity_key, sort_title)
		 VALUES ('sh1', 'tv', 'The Bear', 'the bear', 'bear')`); err != nil {
		t.Fatalf("seed show: %v", err)
	}

	if _, err := svc.EnrichLibrary(context.Background(), "tv", ModeNew); err != nil {
		t.Fatalf("pass 1: %v", err)
	}
	got, err := db.EntityEnrichmentByID(store.EntityShow, "sh1")
	if err != nil {
		t.Fatal(err)
	}
	if got.RetryAt == "" || got.Attempts != 1 {
		t.Fatalf("Show after queued deadline: status=%q attempts=%d retryAt=%q, want retry scheduled",
			got.Status, got.Attempts, got.RetryAt)
	}

	*clock = clock.Add(retryDelay(1))
	if _, err := svc.EnrichLibrary(context.Background(), "tv", ModeNew); err != nil {
		t.Fatalf("pass 2: %v", err)
	}
	got, err = db.EntityEnrichmentByID(store.EntityShow, "sh1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "matched" || got.RetryAt != "" || got.Attempts != 0 {
		t.Fatalf("Show after retry: status=%q attempts=%d retryAt=%q, want matched with cleared retry",
			got.Status, got.Attempts, got.RetryAt)
	}
}

// A genuine permanent refusal from a plugin (e.g., 401 rejected API key)
// still parks the Title as 'failed' with no retry and surfaces it on the
// Admin's attention list.
func TestPermanentPluginRefusalStillParksTitle(t *testing.T) {
	plugin := &scriptedPlugin{
		lookup: func(_ context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
			return pluginapi.LookupResponse{}, errors.New("the guest refused the call: tmdb lookup: status 401")
		},
	}
	prov := ProviderFromPlugin(fullyCapable(), plugin)
	svc, db, _ := newRetryFixture(t, prov)

	res, err := svc.EnrichLibrary(context.Background(), "lib", ModeNew)
	if err != nil {
		t.Fatalf("pass: %v", err)
	}
	if res.Failed != 1 || res.Retrying != 0 {
		t.Fatalf("reported failed=%d retrying=%d, want failed=1 retrying=0", res.Failed, res.Retrying)
	}
	got, err := db.TitleForEnrichmentByID("m1")
	if err != nil {
		t.Fatal(err)
	}
	if got.EnrichmentStatus != "failed" || got.EnrichmentRetryAt != "" {
		t.Fatalf("status=%q retryAt=%q, want failed with no retry scheduled", got.EnrichmentStatus, got.EnrichmentRetryAt)
	}
	needing, err := db.TitlesNeedingMatch("lib")
	if err != nil {
		t.Fatal(err)
	}
	if len(needing) != 1 {
		t.Fatalf("attention list has %d rows, want 1 parked Title", len(needing))
	}
}

// Cancelling the enrichment worker's own shutdown context mid-lookup must NOT
// be masked as a successful pass and must NOT park the in-flight item (or
// touch subsequent items) as 'failed'.
func TestWorkerShutdownCancellationIsNotMaskedForLeaves(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	plugin := &scriptedPlugin{
		lookup: func(callCtx context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
			cancel() // simulate worker shutdown while the lookup is in flight
			return pluginapi.LookupResponse{}, fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", callCtx.Err())
		},
	}
	prov := ProviderFromPlugin(fullyCapable(), plugin)
	svc, db, _ := newRetryFixture(t, prov)
	if _, err := db.Exec(
		`INSERT INTO titles (id, library_id, kind, title, year, identity_key, sort_title)
		 VALUES ('m2', 'lib', 'movie', 'Dune', 2021, 'dune|2021', 'dune')`); err != nil {
		t.Fatalf("seed second title: %v", err)
	}

	res, err := svc.EnrichLibrary(ctx, "lib", ModeNew)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("EnrichLibrary err = %v, want context.Canceled (worker shutdown must not be masked)", err)
	}
	if res.Failed != 0 {
		t.Errorf("res.Failed = %d, want 0 on worker shutdown", res.Failed)
	}
	if plugin.calls != 1 {
		t.Errorf("plugin called %d times, want 1 (must stop immediately on shutdown)", plugin.calls)
	}
	for _, id := range []string{"m1", "m2"} {
		got, err := db.TitleForEnrichmentByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if got.EnrichmentStatus != "pending" {
			t.Errorf("title %s status = %q (retryAt=%q), want pending — worker shutdown must not park or fail items",
				id, got.EnrichmentStatus, got.EnrichmentRetryAt)
		}
	}
}

// Same shutdown guarantee for a single-leaf library (where there is no second
// iteration to catch ctx.Err()) and for a TV parent walk (collectTVLeaves).
func TestWorkerShutdownCancellationIsNotMaskedForSingleLeafAndParents(t *testing.T) {
	t.Run("single leaf", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		plugin := &scriptedPlugin{
			lookup: func(callCtx context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
				cancel()
				return pluginapi.LookupResponse{}, fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", callCtx.Err())
			},
		}
		prov := ProviderFromPlugin(fullyCapable(), plugin)
		svc, db, _ := newRetryFixture(t, prov)

		_, err := svc.EnrichLibrary(ctx, "lib", ModeNew)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EnrichLibrary err = %v, want context.Canceled", err)
		}
		got, err := db.TitleForEnrichmentByID("m1")
		if err != nil {
			t.Fatal(err)
		}
		if got.EnrichmentStatus != "pending" {
			t.Errorf("m1 status = %q, want pending", got.EnrichmentStatus)
		}
	})

	t.Run("tv parent walk", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		plugin := &scriptedPlugin{
			lookup: func(callCtx context.Context, _ pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
				cancel()
				return pluginapi.LookupResponse{}, fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", callCtx.Err())
			},
		}
		prov := ProviderFromPlugin(fullyCapable(), plugin)
		svc, db, _ := newRetryFixture(t, prov)
		if _, err := db.Exec(`INSERT INTO libraries (id, name, kind) VALUES ('tv', 'TV', 'tv')`); err != nil {
			t.Fatalf("seed tv library: %v", err)
		}
		if _, err := db.Exec(
			`INSERT INTO shows (id, library_id, title, identity_key, sort_title)
			 VALUES ('sh1', 'tv', 'The Bear', 'the bear', 'bear'),
			        ('sh2', 'tv', 'Severance', 'severance', 'severance')`); err != nil {
			t.Fatalf("seed shows: %v", err)
		}

		_, err := svc.EnrichLibrary(ctx, "tv", ModeNew)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("EnrichLibrary(tv) err = %v, want context.Canceled", err)
		}
		if plugin.calls != 1 {
			t.Errorf("plugin called %d times, want 1 (shutdown must stop the parent walk)", plugin.calls)
		}
		for _, id := range []string{"sh1", "sh2"} {
			got, err := db.EntityEnrichmentByID(store.EntityShow, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != "pending" {
				t.Errorf("show %s status = %q, want pending", id, got.Status)
			}
		}
	})
}

// Only Lookup applies lookupCallError: interactive picker calls (Search,
// ArtworkCandidates, SeriesSeasons, SeasonEpisodes) return Go errors as-is.
func TestOnlyLookupMarksPluginCallErrorsTransient(t *testing.T) {
	deadlineErr := fmt.Errorf("plugin tmdb: call queued past its caller's deadline: %w", context.DeadlineExceeded)
	plugin := &erroringPickerPlugin{err: deadlineErr}
	p := ProviderFromPlugin(fullyCapable(), plugin)
	lister := p.(EpisodeLister)

	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"search", func() error {
			_, err := p.Search(context.Background(), "movie", "Dune", SearchOptions{})
			return err
		}},
		{"artwork candidates", func() error {
			_, err := p.ArtworkCandidates(context.Background(), TitleRef{Kind: "movie", TMDBID: "1"}, "poster")
			return err
		}},
		{"series seasons", func() error {
			_, err := lister.SeriesSeasons(context.Background(), "1399")
			return err
		}},
		{"season episodes", func() error {
			_, err := lister.SeasonEpisodes(context.Background(), "1399", 1)
			return err
		}},
	} {
		err := tc.call()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err = %v, want context.DeadlineExceeded", tc.name, err)
		}
		if IsTransient(err) {
			t.Errorf("%s: err = %v was marked transient; only Lookup feeds the retry scheduler", tc.name, err)
		}
	}
}

type erroringPickerPlugin struct {
	err error
}

func (e *erroringPickerPlugin) Lookup(context.Context, pluginapi.LookupRequest) (pluginapi.LookupResponse, error) {
	return pluginapi.LookupResponse{}, e.err
}
func (e *erroringPickerPlugin) Search(context.Context, pluginapi.SearchRequest) (pluginapi.SearchResponse, error) {
	return pluginapi.SearchResponse{}, e.err
}
func (e *erroringPickerPlugin) ArtworkCandidates(context.Context, pluginapi.ArtworkCandidatesRequest) (pluginapi.ArtworkCandidatesResponse, error) {
	return pluginapi.ArtworkCandidatesResponse{}, e.err
}
func (e *erroringPickerPlugin) SeriesSeasons(context.Context, pluginapi.SeriesSeasonsRequest) (pluginapi.SeriesSeasonsResponse, error) {
	return pluginapi.SeriesSeasonsResponse{}, e.err
}
func (e *erroringPickerPlugin) SeasonEpisodes(context.Context, pluginapi.SeasonEpisodesRequest) (pluginapi.SeasonEpisodesResponse, error) {
	return pluginapi.SeasonEpisodesResponse{}, e.err
}

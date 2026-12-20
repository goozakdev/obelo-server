// Package catalog is the browse/read domain over the scanned Movie catalog
// (ADR-0006 seam): it lists a Library's Titles with stable cursor pagination and
// returns one Title with its nested Editions → Files → Streams. It is
// transport-agnostic — it speaks Titles and cursors, not HTTP; the api package
// wraps it in thin handlers, and the scanner package writes what it reads.
package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/lyrics"
	"github.com/goozakdev/obelo-server/internal/store"
)

// Domain errors mapped to HTTP by the api layer.
var (
	// ErrNotFound means the requested Library or Title does not exist. The api
	// layer maps it to 404 (never 403 — hide existence, api-contract.md).
	ErrNotFound = errors.New("catalog: not found")
	// ErrBadCursor means the cursor query param could not be decoded.
	ErrBadCursor = errors.New("catalog: invalid cursor")
)

// Store is the persistence the catalog service reads. *store.DB satisfies it.
type Store interface {
	LibraryExists(id string) (bool, error)
	LibraryByID(id string) (store.Library, error)
	AllLibraryRoots() ([]store.LibraryRoot, error)
	// DiscoveryCatalog is the Movie/Show facts the Discovery row engine groups by.
	DiscoveryCatalog(userID string, filter store.AccessFilter) ([]store.DiscoveryItem, error)
	// TitlesByIDs / ShowsByIDs bulk-read the entities of a Discovery row's items.
	TitlesByIDs(ids []string) (map[string]store.Title, error)
	ShowsByIDs(ids []string) (map[string]store.Show, error)
	ListTitles(libraryID string, sort store.TitleSort, cursor *store.TitleCursor, limit int, f store.BrowseFilter, filter store.AccessFilter) (store.TitlePage, error)
	TitleByID(id string) (store.TitleDetail, error)
	// FileByID loads one File (with Streams) by its stable id, or ErrNotFound —
	// the lookup behind the sessionless direct-file download route. It carries no
	// access information of its own (a File row knows only its Edition), so the
	// scope guard below supplies it.
	FileByID(id string) (store.File, error)
	// LibraryAndRatingOfFile resolves the owning Title's Library and Content
	// rating for a File id (ErrNotFound when the file — or its edition/title
	// chain — is missing), so the direct-file download can apply the caller's
	// Scope to a route that never loads a Title.
	LibraryAndRatingOfFile(fileID string) (libraryID, contentRating string, err error)
	// ShowRatingOfFile is the enriched rating of the Show owning the File's
	// Episode ("" for a non-Episode or an unrated Show), the other half of an
	// Episode's effective rating.
	ShowRatingOfFile(fileID string) (string, error)
	// GenresForTitles bulk-reads enriched genres for a page of Titles, keyed by
	// id, so a browse list attaches genres without an N+1 query.
	GenresForTitles(titleIDs []string) (map[string][]string, error)
	// ArtworkVersionsForTitles bulk-reads a per-Title artwork cache-bust version
	// (newest artwork added_at), keyed by id, so a browse grid reloads only the
	// posters whose artwork actually changed.
	ArtworkVersionsForTitles(titleIDs []string) (map[string]string, error)
	// TitleEnrichmentForMany bulk-reads enrichment display fields (overview /
	// enriched_title / status) for a page of Titles, so the Home + search readers
	// (which use the lean Title projection) can surface enrichment.
	TitleEnrichmentForMany(titleIDs []string) (map[string]store.Title, error)
	ListUnmatched(libraryID string) ([]store.UnmatchedFile, error)
	// TitlesNeedingMatch lists the Titles whose Enrichment could not settle on a
	// record (status unmatched/failed) — the Admin attention surface for correcting
	// a wrong/missing metadata match (issue 05), distinct from the identity
	// Unmatched files and needs-review Titles.
	TitlesNeedingMatch(libraryID string) ([]store.Title, error)
	// Needs-review attention surface (identity, not enrichment): the scanner-set
	// needs_review flag is Admin-resolvable. The two reads collect every still-
	// flagged Title / Show of a Library; the two writes dismiss a flag the parse got
	// right, sticky across rescans.
	TitlesNeedingReview(libraryID string) ([]store.NeedsReviewItem, error)
	ShowsNeedingReview(libraryID string) ([]store.NeedsReviewItem, error)
	// CollidingFilePaths names the Files behind an `ambiguous` Title — the two (or
	// more) that claim one Edition. Without them the flag is unactionable: the
	// Admin is told a title is ambiguous and given nothing to go and look at.
	CollidingFilePaths(titleIDs []string) (map[string][]string, error)
	// TitleFixContexts / ShowFixContexts batch-read the breadcrumb + representative
	// file each Needs-Fixing row shows so the Admin can tell one flagged item from
	// another without opening it (store/fixcontext.go).
	TitleFixContexts(ids []string) (map[string]store.FixContext, error)
	ShowFixContexts(ids []string) (map[string]store.FixContext, error)
	MarkTitleReviewed(id string) error
	MarkShowReviewed(id string) error
	ArtworkByTitleRole(titleID, role string) (store.Artwork, error)
	// Library resolution for the access guard on artwork: which Library a bare
	// Title / browse-parent id belongs to, so an out-of-scope entity's artwork is
	// hidden as 404 (ErrNotFound for an unknown id).
	LibraryOfTitle(id string) (string, error)
	LibraryAndRatingOfTitle(id string) (libraryID, contentRating, showRating string, err error)
	LibraryOfEntity(entityType, id string) (string, error)
	// Hand-editing + Locked fields (external-metadata-enrichment issue 04). An
	// Admin's PUT /metadata writes each supplied field and Locks it; DELETE
	// /metadata/locks/{field} releases a lock back to auto. Identity is untouched.
	WriteTitleMetadata(titleID string, edit store.MetadataEdit) error
	ReleaseFieldLock(titleID, field string) error
	// ReleaseTitleArtworkLock / ReleaseEntityArtworkLock release an artwork role's
	// Lock and, when the role is backed by an Admin upload, delete the 'uploaded'
	// row — the lock-coupled "undo my upload" (ADR-0026). They return the deleted
	// upload's on-disk path (empty if none) so the caller removes the cached bytes.
	ReleaseTitleArtworkLock(titleID, role string) (removedPath string, err error)
	// Parent-entity hand-edit + Locked fields (item-editing/02, ADR-0019): the
	// Show/Artist/Album analogue of the Title lock surface. WriteEntityMetadata
	// writes-and-Locks a parent's descriptive fields; ReleaseEntityFieldLock releases
	// one; EntityLockedFieldsSorted lists them for the parent detail. Identity untouched.
	WriteEntityMetadata(entityType, entityID string, edit store.EntityMetadataEdit) error
	ReleaseEntityFieldLock(entityType, entityID, field string) error
	ReleaseEntityArtworkLock(entityType, entityID, role string) (removedPath string, err error)
	EntityLockedFieldsSorted(entityType, entityID string) ([]string, error)
	// Wrong-item identity correction (item-editing/04, ADR-0019/0014): the
	// destructive Match-override apply re-keys the live Movie/Show row to the picked
	// work and — because identity actually changed — resets its watch state and
	// clears its Locked fields (a clean slate). AnyFilePathForShow derives the Show's
	// folder anchor. The folder-keyed override itself is written by the match domain.
	RekeyTitleIdentity(titleID, title string, year int, tmdbID, identityKey string) error
	RekeyShowIdentity(showID, title string, year int, tmdbID, identityKey string) error
	ResetWatchStateForTitle(titleID string) error
	ResetWatchStateForShow(showID string) error
	ClearTitleFieldLocks(titleID string) error
	ClearEntityFieldLocks(entityType, entityID string) error
	AnyFilePathForShow(showID string) (string, error)
	// Placement Apply (file-matcher/03, ADR-0044): the file-anchored, NON-destructive
	// sibling of the corrections above — the Admin says a File was filed in the wrong
	// place, so watch state is kept rather than reset. ShowFiles / EpisodeTitleIDs are
	// the "before" picture Apply plans against, LoadStoredFile supplies the already-
	// probed File rows it rebuilds Editions from (Apply never probes), and
	// ApplyShowArrangement commits the whole rearrangement in one transaction.
	ShowFiles(showID string) ([]store.ShowFile, error)
	EpisodeTitleIDs(showID string) (map[string]string, error)
	LoadStoredFile(path string) (store.File, error)
	ApplyShowArrangement(a store.ShowArrangement) error
	// The matcher READ (file-matcher/05): the same three states the Scanner replays,
	// plus the Slots the Show's Episode Titles already hold and the record each is
	// pinned to. FileDecisionsByLibrary is one read for the whole Library because
	// that is how the Scanner consumes it too — one map, consulted per file.
	FileDecisionsByLibrary(libraryID string) (map[string]store.FileDecisions, error)
	ShowEpisodeSlots(showID string) ([]store.EpisodeSlot, error)
	// The Needs-Fixing queue's collapsed Show row (file-matcher/07): every Show of
	// a Library, so the queue can count each one's unsettled Files the way the
	// matcher counts them, and a bulk dismiss that settles the whole set one row
	// stands for.
	ShowsByLibrary(libraryID string) ([]store.Show, error)
	MarkShowEpisodesReviewed(showID string) (int, error)
	// TV browse (issue tv-music/01): the explicit Show → Season → Episode
	// hierarchy. ListShows is the top-level grid for a TV Library; the rest drill
	// down. EpisodeContextForTitle attaches parent context to an Episode detail.
	ListShows(libraryID string, cursor *store.TitleCursor, limit int, f store.BrowseFilter, filter store.AccessFilter) (store.ShowPage, error)
	ShowByID(id string) (store.Show, error)
	SeasonsForShow(showID string) ([]store.Season, error)
	SeasonByID(id string) (store.Season, error)
	EpisodesForSeason(seasonID string) ([]store.Title, error)
	EpisodeContextForTitle(titleID string) (store.EpisodeContext, error)
	// Music browse (issue tv-music/03): the explicit Artist → Album → Track
	// hierarchy. ListArtists is the top-level list for a Music Library; the rest
	// drill down. TrackContextForTitle attaches parent context to a Track detail.
	ListArtists(libraryID string, cursor *store.TitleCursor, limit int, genre string) (store.ArtistPage, error)
	ArtistByID(id string) (store.Artist, error)
	AlbumsForArtist(artistID string) ([]store.Album, error)
	AlbumByID(id string) (store.Album, error)
	TracksForAlbum(albumID string) ([]store.Title, error)
	TrackDurationsForAlbum(albumID string) (map[string]int64, error)
	TrackContextForTitle(titleID string) (store.TrackContext, error)
	AlbumArtworkByID(albumID string) (store.Artwork, error)
	// Watch state + Home rows (issue 08), all per-User and hidden-excluded.
	WatchStateFor(userID, titleID string) (store.WatchState, error)
	WatchStatesForTitles(userID string, titleIDs []string) (map[string]store.WatchState, error)
	// The Home rows + Search are cross-Library aggregates, so they take the access
	// filter and apply it in SQL (so a restricted row never leaves the store and
	// cursor/limit stay correct). An all-access filter adds no predicate.
	ContinueWatching(userID string, limit int, filter store.AccessFilter) ([]store.ContinueWatchingRow, error)
	RecentlyAdded(limit int, filter store.AccessFilter) ([]store.Title, error)
	// UpNext is the TV-only computed Home row: the next unwatched Episode in Show
	// order for each Show the User has started (issue tv-music/02).
	UpNext(userID string, limit int, filter store.AccessFilter) ([]store.UpNextRow, error)
	// ResumePoint is the per-Show resume point for the detail page (issue 02,
	// ADR-0028): the same computation as UpNext scoped to one Show, but KEEPING the
	// in-progress-anchor case Home omits. found=false for a not-started/fully-watched
	// Show. The AccessFilter drops an inaccessible/above-ceiling candidate.
	ResumePoint(userID, showID string, filter store.AccessFilter) (store.ResumePoint, bool, error)
	// Search matches across all browse kinds by display name (issue tv-music/04),
	// hidden-excluded. UnwatchedEpisodeCounts powers the Show-poster watched
	// affordance (per-User unwatched count for a page of Shows).
	Search(query string, limit int, filter store.AccessFilter) (store.SearchResults, error)
	UnwatchedEpisodeCounts(userID string, showIDs []string) (map[string]int, error)

	// Parent-entity Enrichment (issue 03): the Show/Season/Artist/Album browse
	// parents gain descriptive metadata + fetched artwork via the generic entity
	// tables. The bulk readers decorate a grid without an N+1; EntityArtworkByRole
	// serves a fetched parent image.
	EntityEnrichmentByID(entityType, entityID string) (store.EntityEnrichment, error)
	EntityEnrichmentForMany(entityType string, ids []string) (map[string]store.EntityEnrichment, error)
	// EntityCredits reads a browse-parent's enriched cast (a Show's series main cast)
	// in billing order, each row carrying its person_ref + the person's headshot
	// cache-bust version (cast-photos/02) — the parent analogue of a Title's cast.
	EntityCredits(entityType, entityID string) ([]store.Credit, error)
	EntityArtworkByRole(entityType, entityID, role string) (store.Artwork, error)
	EntityArtworkRolesForMany(entityType string, ids []string) (map[string]map[string]bool, error)
	// Cast headshots (cast-photos/01): a person's fetched headshot is served by ref
	// (PersonArtworkByRef). A person has no Library of its own, so its access follows
	// the Titles that credit it — LibrariesCreditingPerson gives the Library set the
	// serve guard checks against the caller's Scope.
	PersonArtworkByRef(personRef, role string) (store.Artwork, error)
	LibrariesCreditingPerson(personRef string) ([]string, error)
	PersonVisible(personRef string, filter store.AccessFilter) (bool, error)
	// EntityArtworkVersionsForMany bulk-reads a per-entity artwork cache-bust
	// version (newest entity_artwork added_at), keyed by id, so a browse client
	// reloads a parent poster only when its fetched image actually changed.
	EntityArtworkVersionsForMany(entityType string, ids []string) (map[string]string, error)
	// LocalLyrics reads the Local lyrics the Scanner stored for a Track (found=false
	// when it has none), behind the lyrics view.
	LocalLyrics(titleID string) (lyrics.Lyrics, bool, error)
}

// Service implements the browse operations.
type Service struct {
	store Store
	// libraryLock is the per-Library scan lock (ADR-0031), shared with the Scanner
	// so a Placement Apply and a scan can never write the same catalog rows at
	// once. nil when no scanner is wired (tests, one-shot tools).
	libraryLock LibraryLock
	// reenricher queues the post-commit re-enrichment a rearrangement asks for. nil
	// simply leaves the moved Titles 'pending' for the next scheduled pass.
	reenricher Reenricher
	// slotLister fills a Slot's provider record for the matcher. nil is the
	// DEGRADED path, not a missing dependency: the matcher then serves bare
	// numbered Slots, which is all offline renumbering needs (ADR-0044).
	slotLister SlotLister
	// artworkDir is the on-disk root of the app's own artwork cache
	// (config.ArtworkCacheDir). Fetched/uploaded artwork rows store a path
	// RELATIVE to this dir so the DB survives a data-dir move/rename; ResolveArtworkPath
	// re-roots them at serve time. Local (media-adjacent) artwork stays absolute.
	artworkDir string
}

// NewService builds the catalog service over the given store. artworkDir is the
// artwork cache root used to re-root relative artwork paths at serve time (see
// ResolveArtworkPath).
func NewService(s Store, artworkDir string) *Service {
	return &Service{store: s, artworkDir: artworkDir}
}

// ResolveArtworkPath turns a stored artwork path into an absolute on-disk path to
// serve. Fetched/uploaded artwork is stored relative to the artwork cache dir (so
// the DB is portable across data-dir moves); such a relative path is joined onto
// artworkDir. An already-absolute path — local media-adjacent artwork, or a legacy
// pre-relativization row — is accepted only when it resolves inside artworkDir or
// a known Library root (when backed by a store). An empty path stays empty.
func (s *Service) ResolveArtworkPath(p string) string {
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		// A cache-relative name is one plain element directly under artworkDir. Anything
		// else (a ".." walk, a separator) resolves to a name that is never a file, not to
		// "": http.ServeFile("") would serve a directory.
		if !filepath.IsLocal(p) || strings.ContainsAny(p, `/\`) {
			return filepath.Join(s.artworkDir, ".refused")
		}
		return filepath.Join(s.artworkDir, p)
	}
	if s.store == nil {
		return p
	}
	if s.absArtworkContained(p) {
		return p
	}
	return filepath.Join(s.artworkDir, ".refused")
}

// LibraryRoots returns the configured filesystem root paths for libraryID.
func (s *Service) LibraryRoots(libraryID string) ([]string, error) {
	if s.store == nil || libraryID == "" {
		return nil, nil
	}
	lib, err := s.store.LibraryByID(libraryID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(lib.Roots))
	for _, r := range lib.Roots {
		if r.Path != "" {
			out = append(out, r.Path)
		}
	}
	return out, nil
}

// OpenArtworkForTitle opens stored artwork path p safely via os.OpenRoot,
// confining relative paths to artworkDir and absolute paths to artworkDir or
// the owning Title's Library roots. Symlinks escaping those roots are refused.
func (s *Service) OpenArtworkForTitle(titleID, p string) (*os.File, os.FileInfo, error) {
	var roots []string
	if s.store != nil && titleID != "" {
		if libID, err := s.store.LibraryOfTitle(titleID); err == nil {
			if lr, err := s.LibraryRoots(libID); err == nil {
				roots = append(roots, lr...)
			}
		}
	}
	return s.openArtworkInRoots(p, roots)
}

// OpenArtworkForEntity opens stored artwork path p safely via os.OpenRoot,
// confining relative paths to artworkDir and absolute paths to artworkDir or
// the owning entity's Library roots.
func (s *Service) OpenArtworkForEntity(entityType, entityID, p string) (*os.File, os.FileInfo, error) {
	var roots []string
	if s.store != nil && entityID != "" {
		if libID, err := s.store.LibraryOfEntity(entityType, entityID); err == nil {
			if lr, err := s.LibraryRoots(libID); err == nil {
				roots = append(roots, lr...)
			}
		}
	}
	return s.openArtworkInRoots(p, roots)
}

// OpenArtworkForPerson opens a cached cast headshot safely inside artworkDir.
func (s *Service) OpenArtworkForPerson(p string) (*os.File, os.FileInfo, error) {
	return s.openArtworkInRoots(p, nil)
}

func (s *Service) openArtworkInRoots(p string, libraryRoots []string) (*os.File, os.FileInfo, error) {
	if p == "" {
		return nil, nil, os.ErrNotExist
	}
	if !filepath.IsAbs(p) {
		if s.artworkDir == "" || !filepath.IsLocal(p) || strings.ContainsAny(p, `/\`) {
			return nil, nil, os.ErrNotExist
		}
		return openRegularInRoot(s.artworkDir, p)
	}
	candidates := make([]string, 0, len(libraryRoots)+1)
	if s.artworkDir != "" {
		candidates = append(candidates, s.artworkDir)
	}
	candidates = append(candidates, libraryRoots...)
	for _, rootDir := range candidates {
		if rootDir == "" {
			continue
		}
		if f, fi, err := openAbsInRoot(rootDir, p); err == nil {
			return f, fi, nil
		}
	}
	return nil, nil, os.ErrNotExist
}

func openAbsInRoot(rootDir, absPath string) (*os.File, os.FileInfo, error) {
	if rel, err := filepath.Rel(rootDir, absPath); err == nil && filepath.IsLocal(rel) && rel != "." {
		if f, fi, err := openRegularInRoot(rootDir, rel); err == nil {
			return f, fi, nil
		}
	}
	if rroot, err := filepath.EvalSymlinks(rootDir); err == nil && rroot != rootDir {
		if rel, err := filepath.Rel(rroot, absPath); err == nil && filepath.IsLocal(rel) && rel != "." {
			return openRegularInRoot(rroot, rel)
		}
	}
	return nil, nil, os.ErrNotExist
}

func openRegularInRoot(rootDir, rel string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	fi, err := root.Stat(rel)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	fi2, err := f.Stat()
	if err != nil || !fi2.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, os.ErrNotExist
	}
	return f, fi2, nil
}

func (s *Service) absArtworkContained(p string) bool {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if s.artworkDir != "" && resolvedUnderDir(s.artworkDir, resolved) {
		return true
	}
	roots, err := s.store.AllLibraryRoots()
	if err != nil {
		return false
	}
	for _, r := range roots {
		if r.Path != "" && resolvedUnderDir(r.Path, resolved) {
			return true
		}
	}
	return false
}

func resolvedUnderDir(dir, resolvedTarget string) bool {
	rdir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rdir, resolvedTarget)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Sort is the requested ordering for a title listing, parsed from the API
// sort= param.
type Sort int

const (
	// SortTitle orders case-insensitively by title (default).
	SortTitle Sort = iota
	// SortDateAdded orders newest-added first.
	SortDateAdded
)

// ListInput is a validated title-listing request.
type ListInput struct {
	LibraryID string
	Sort      Sort
	// Cursor is the opaque cursor from the previous page, or "" for the first.
	Cursor string
	// Limit is the page size; the service clamps it to a sane range.
	Limit int
	// Genre, when non-empty, filters the listing to Titles carrying that enriched
	// genre (the filter[genre] browse param). An un-enriched Title has no genres.
	Genre string
	// Studio (Movie libraries), Network (TV libraries), Decade (first year of the
	// decade, 0 = none) and Person (provider person ref, top-five billed cast) are
	// the other browse filters. All combine with AND. Studio on a TV library or
	// Network on a Movie library matches nothing.
	Studio, Network, Person string
	Decade                  int
}

// browseFilter is the store-level form of the listing filters.
func (in ListInput) browseFilter() store.BrowseFilter {
	return store.BrowseFilter{Genre: in.Genre, Studio: in.Studio, Network: in.Network, Decade: in.Decade, Person: in.Person}
}

// Page is one page of Title summaries plus the opaque cursor for the next page
// ("" when there are no more).
type Page struct {
	Titles     []store.Title
	NextCursor string
}

const (
	defaultLimit = 20
	maxLimit     = 100
)

// clampLimit applies the page-size rule every browse page and the search groups
// share: unset or non-positive means defaultLimit, and nothing exceeds maxLimit.
func clampLimit(n int) int {
	if n <= 0 {
		return defaultLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

// parseCursor decodes a page cursor, nil for none; ErrBadCursor when it will not
// decode.
func parseCursor(raw string) (*store.TitleCursor, error) {
	if raw == "" {
		return nil, nil
	}
	c, err := decodeCursor(raw)
	if err != nil {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// ListTitles returns one page of a Library's Titles. It returns ErrNotFound for
// an unknown Library (so the caller answers 404, not an empty 200), and
// ErrBadCursor for an undecodable cursor.
func (s *Service) ListTitles(scope access.Scope, in ListInput) (Page, error) {
	// A Library the caller may not access is hidden as 404 (not an empty 200) —
	// the library is fixed by the path, so this is the access check for the whole
	// listing. No-op under an all-access scope.
	if !scope.AllowsLibrary(in.LibraryID) {
		return Page{}, ErrNotFound
	}
	exists, err := s.store.LibraryExists(in.LibraryID)
	if err != nil {
		return Page{}, err
	}
	if !exists {
		return Page{}, ErrNotFound
	}

	limit := clampLimit(in.Limit)

	sortKind := store.SortByTitle
	if in.Sort == SortDateAdded {
		sortKind = store.SortByDateAdded
	}

	cursor, err := parseCursor(in.Cursor)
	if err != nil {
		return Page{}, err
	}

	page, err := s.store.ListTitles(in.LibraryID, sortKind, cursor, limit, in.browseFilter(), scope.StoreFilter())
	if err != nil {
		return Page{}, err
	}

	out := Page{Titles: page.Titles}
	if page.HasMore && len(page.Titles) > 0 {
		last := page.Titles[len(page.Titles)-1]
		out.NextCursor = encodeCursor(store.TitleCursor{
			SortKey: cursorSortKey(in.Sort, last),
			ID:      last.ID,
		})
	}
	return out, nil
}

// GetTitle returns one Title with its nested Editions/Files/Streams, or
// ErrNotFound.
func (s *Service) GetTitle(scope access.Scope, id string) (store.TitleDetail, error) {
	d, err := s.getTitleDetail(id)
	if err != nil {
		return store.TitleDetail{}, err
	}
	// A Title in a Library the caller may not access, or above their Rating
	// ceiling, is hidden as 404 (existence-hiding). No-op under an all-access scope.
	if !scope.AllowsLibrary(d.LibraryID) || !scope.AllowsTitleRating(d.ContentRating, d.ShowContentRating) {
		return store.TitleDetail{}, ErrNotFound
	}
	return d, nil
}

// getTitleDetail reads a Title's full detail, mapping store.ErrNotFound to the
// catalog ErrNotFound. It applies NO access scope: the User-facing GetTitle adds
// the scope guard, while the Admin metadata ops (EditMetadata/ReleaseLock) read
// unscoped — an Admin is all-access, and identity edits are never gated on browse
// visibility.
func (s *Service) getTitleDetail(id string) (store.TitleDetail, error) {
	d, err := s.store.TitleByID(id)
	if errors.Is(err, store.ErrNotFound) {
		return store.TitleDetail{}, ErrNotFound
	}
	if err != nil {
		return store.TitleDetail{}, err
	}
	return d, nil
}

// guardTitle returns ErrNotFound when a Title is unknown, its Library is
// outside the Scope, or its effective rating (own rating and, for Episodes,
// parent Show rating) is above the caller's Rating ceiling.
func (s *Service) guardTitle(scope access.Scope, titleID string) error {
	lib, ownRating, showRating, err := s.store.LibraryAndRatingOfTitle(titleID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !scope.AllowsLibrary(lib) || !scope.AllowsTitleRating(ownRating, showRating) {
		return ErrNotFound
	}
	return nil
}

// guardEntity is guardTitle for a browse parent (Show/Season/Artist/Album):
// ErrNotFound when the entity is unknown, its Library is outside the Scope, or
// (for Show/Season) its Show's enriched rating is above the caller's ceiling.
func (s *Service) guardEntity(scope access.Scope, entityType, entityID string) error {
	lib, err := s.store.LibraryOfEntity(entityType, entityID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !scope.AllowsLibrary(lib) {
		return ErrNotFound
	}
	if scope.RatingCeiling > 0 {
		switch entityType {
		case store.EntityShow:
			if !s.showRatingAllowed(scope, entityID) {
				return ErrNotFound
			}
		case store.EntitySeason:
			season, err := s.store.SeasonByID(entityID)
			if errors.Is(err, store.ErrNotFound) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if !s.showRatingAllowed(scope, season.ShowID) {
				return ErrNotFound
			}
		}
	}
	return nil
}

// AllowsEntity reports whether the given entity ("title", "show", "season",
// "artist", "album") is visible under scope (Library grant AND Rating ceiling).
// Used by the relay artwork fallback so mirrored above-ceiling items are never
// fetched from the sharer.
func (s *Service) AllowsEntity(scope access.Scope, kind, entityID string) bool {
	if kind == "title" {
		return s.guardTitle(scope, entityID) == nil
	}
	return s.guardEntity(scope, kind, entityID) == nil
}

// FileByID returns one File (with its Streams) by id, or ErrNotFound. It backs
// the sessionless direct-file download (an external player like VLC fetching the
// original bytes), addressed by the stable File id rather than a Playback session.
//
// It takes a Scope for the same reason GetTitle does, and applies BOTH dimensions
// against the Title that owns the File: this route bypasses GetTitle entirely, so
// without the guard here a Member could fetch the original bytes of any File in
// the catalog by id — around their Library grants AND around their Rating ceiling
// — on the one route whose credential is also the weakest (?token= in the URL).
// A refusal is ErrNotFound, never a distinct "forbidden" error, so the api layer
// answers the byte-identical 404 it gives an unknown id (existence-hiding,
// api-contract.md "404, not 403").
//
// The Scope is a required parameter rather than an optional guard alongside an
// unscoped variant, deliberately: an unscoped FileByID sitting next to this one
// is one autocomplete away from silently re-opening the hole, and nothing in the
// type system would notice. Admin callers pass access.AllAccess(), which makes
// both checks no-ops.
func (s *Service) FileByID(scope access.Scope, id string) (store.File, error) {
	// Resolve the owning Title's access facts BEFORE loading the File. An unknown
	// id, an orphaned File (edition or title row gone — the join finds nothing),
	// and an out-of-scope File all converge on ErrNotFound here, so the path that
	// opens bytes on disk is never reached by a caller who may not have them.
	lib, rating, err := s.store.LibraryAndRatingOfFile(id)
	if errors.Is(err, store.ErrNotFound) {
		return store.File{}, ErrNotFound
	}
	if err != nil {
		return store.File{}, err
	}
	// An Episode's effective rating is the stricter of its own and its Show's; a
	// failed lookup of the Show's rating is an error, never "unrated".
	showRating, err := s.store.ShowRatingOfFile(id)
	if err != nil {
		return store.File{}, err
	}
	if !scope.AllowsLibrary(lib) || !scope.AllowsTitleRating(rating, showRating) {
		return store.File{}, ErrNotFound
	}
	f, err := s.store.FileByID(id)
	if errors.Is(err, store.ErrNotFound) {
		return store.File{}, ErrNotFound
	}
	if err != nil {
		return store.File{}, err
	}
	return f, nil
}

// EditMetadata applies an Admin's hand-edit to a Title's descriptive fields and
// Locks each edited field (CONTEXT.md "Locked field"), then returns the updated
// detail. ErrNotFound for an unknown Title so the api layer answers 404 (hide
// existence). Identity (identity_key / watch state) is never touched — only
// descriptive columns, child rows, and lock rows change (ADR-0002).
func (s *Service) EditMetadata(titleID string, edit store.MetadataEdit) (store.TitleDetail, error) {
	if _, err := s.getTitleDetail(titleID); err != nil {
		return store.TitleDetail{}, err // ErrNotFound flows through
	}
	if err := s.store.WriteTitleMetadata(titleID, edit); err != nil {
		return store.TitleDetail{}, err
	}
	return s.getTitleDetail(titleID)
}

// ReleaseLock releases a Title's Lock on one field so the next enrich pass
// refreshes it again, returning the updated detail. ErrNotFound for an unknown
// Title. Releasing an absent lock is a no-op (idempotent).
func (s *Service) ReleaseLock(titleID, field string) (store.TitleDetail, error) {
	if _, err := s.getTitleDetail(titleID); err != nil {
		return store.TitleDetail{}, err // ErrNotFound flows through
	}
	// An artwork role is lock-coupled to any Admin upload: releasing it deletes the
	// uploaded row + cached file and reverts to the auto image (ADR-0026). A role
	// with no upload releases exactly like a descriptive field (lock dropped only).
	if isArtworkRole(field) {
		removed, err := s.store.ReleaseTitleArtworkLock(titleID, field)
		if err != nil {
			return store.TitleDetail{}, err
		}
		removeArtworkFile(s.ResolveArtworkPath(removed))
	} else if err := s.store.ReleaseFieldLock(titleID, field); err != nil {
		return store.TitleDetail{}, err
	}
	return s.getTitleDetail(titleID)
}

// isArtworkRole reports whether a Locked field is an artwork role (poster /
// background / cover / logo) rather than a descriptive field, so release can take
// the upload-aware path (ADR-0026). The set matches the pickable artwork roles.
func isArtworkRole(field string) bool {
	switch field {
	case "poster", "background", "cover", "logo":
		return true
	default:
		return false
	}
}

// removeArtworkFile deletes a released upload's cached bytes (best-effort — a
// dangling file is harmless). Empty path (the role had no upload) is a no-op.
func removeArtworkFile(path string) {
	if path == "" {
		return
	}
	_ = os.Remove(path)
}

// EntityExists reports whether a browse-parent (Show/Artist/Album) exists, so an
// Admin parent-edit endpoint answers 404 for an unknown id (hide existence). A
// Season is never edited (v1), so it is treated as non-existent for editing.
func (s *Service) EntityExists(entityType, entityID string) (bool, error) {
	var err error
	switch entityType {
	case store.EntityShow:
		_, err = s.store.ShowByID(entityID)
	case store.EntityArtist:
		_, err = s.store.ArtistByID(entityID)
	case store.EntityAlbum:
		_, err = s.store.AlbumByID(entityID)
	default:
		return false, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// EditEntityMetadata applies an Admin's hand-edit to a browse-parent's descriptive
// fields and Locks each edited field (the parent analogue of EditMetadata,
// ADR-0019 Fix-label for parents). ErrNotFound for an unknown parent (hide
// existence). Identity is never touched.
func (s *Service) EditEntityMetadata(entityType, entityID string, edit store.EntityMetadataEdit) error {
	ok, err := s.EntityExists(entityType, entityID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return s.store.WriteEntityMetadata(entityType, entityID, edit)
}

// ReleaseEntityLock releases a browse-parent's Lock on one field so the next
// enrich pass refreshes it again. ErrNotFound for an unknown parent; releasing an
// absent lock is a no-op (idempotent).
func (s *Service) ReleaseEntityLock(entityType, entityID, field string) error {
	ok, err := s.EntityExists(entityType, entityID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	if isArtworkRole(field) {
		removed, err := s.store.ReleaseEntityArtworkLock(entityType, entityID, field)
		if err != nil {
			return err
		}
		removeArtworkFile(s.ResolveArtworkPath(removed))
		return nil
	}
	return s.store.ReleaseEntityFieldLock(entityType, entityID, field)
}

// EntityLockedFields returns a browse-parent's Locked field names (stable order),
// for the parent detail's lockedFields[].
func (s *Service) EntityLockedFields(entityType, entityID string) ([]string, error) {
	return s.store.EntityLockedFieldsSorted(entityType, entityID)
}

// LibraryOfEntity returns the Library id a browse parent belongs to (for the
// realtime libraryUpdated nudge after a parent correction). ErrNotFound flows
// through for an unknown parent.
func (s *Service) LibraryOfEntity(entityType, entityID string) (string, error) {
	return s.store.LibraryOfEntity(entityType, entityID)
}

// mirroredLibrary reports whether a Library is a mirror of another household's
// (ADR-0056 §1), answering ErrNotFound for one that does not exist.
//
// The Admin attention queue — Unmatched, needs-review, enrichment-attention,
// show-problems — asks it and then returns NOTHING for a linked Library. That is
// not an omission, it is the correct answer: every row in that queue is an offer
// to fix something, and there is nothing on this machine to fix. A mirrored
// Title that arrived flagged is flagged on the SHARER's queue, where the files
// are and where the Admin who can act on it lives.
func (s *Service) mirroredLibrary(libraryID string) (bool, error) {
	lib, err := s.store.LibraryByID(libraryID)
	if errors.Is(err, store.ErrNotFound) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	return lib.Linked(), nil
}

// ListUnmatched returns a Library's Unmatched files (the Admin attention
// surface). ErrNotFound for an unknown Library so the caller answers 404.
func (s *Service) ListUnmatched(libraryID string) ([]UnmatchedFileItem, error) {
	lib, err := s.store.LibraryByID(libraryID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if lib.Linked() {
		return []UnmatchedFileItem{}, nil
	}
	files, err := s.store.ListUnmatched(libraryID)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(lib.Roots))
	for _, r := range lib.Roots {
		roots = append(roots, r.Path)
	}
	// Derive the fix-match anchor the same way the scanner keys an override for this
	// Library's kind, so the client never has to guess it from the path. Guessing is
	// wrong precisely where it matters: an unmatched episode's own folder is a SEASON
	// folder, and an override keyed there would never match the Show the scanner
	// resolves. store.NeedsReviewAnchor already encodes the per-kind rule.
	anchorKind := overrideAnchorKind(lib.Kind)
	out := make([]UnmatchedFileItem, 0, len(files))
	for _, f := range files {
		item := UnmatchedFileItem{UnmatchedFile: f}
		// An UNREADABLE file gets no anchor, because there is no identity correction
		// to key there. Its name was never the problem — ffprobe refused its bytes —
		// so a fix-match on its Show folder would rewrite the identity of a Show that
		// is already right and leave the file exactly as broken as it was. Withholding
		// the anchor is what stops the offer from being makeable at all, rather than
		// only unwise (CONTEXT.md "Unreadable").
		if !f.Unreadable() {
			item.Anchor = store.NeedsReviewAnchor(anchorKind, f.Path, roots)
		}
		out = append(out, item)
	}
	return out, nil
}

// UnmatchedFileItem is an Unmatched file plus the folder a fix-match for it must be
// keyed to — the one thing the Admin needs to correct it that the file row itself
// cannot say, because the answer depends on the Library's kind.
type UnmatchedFileItem struct {
	store.UnmatchedFile
	// Anchor is the fix-match override key, or "" when none applies.
	Anchor string
}

// overrideAnchorKind maps a Library's media kind onto the entity kind whose
// override-anchor rule applies to a file in it: a Movie library anchors like a
// Movie (its folder, or the file itself when loose at a root), a TV library like a
// Show (the top-level folder under a root, since episodes nest in Season folders),
// and a Music library like a Track (its album folder).
func overrideAnchorKind(libraryKind string) string {
	switch libraryKind {
	case "tv":
		return "show"
	case "music":
		return "track"
	default:
		return "movie"
	}
}

// TitlesNeedingMatch returns the Library's Titles whose Enrichment could not
// settle on a record (status unmatched/failed) — the Admin attention surface for
// hand-matching, kept distinct from the identity Unmatched bucket and the
// needs-review list. ErrNotFound for an unknown Library so the caller answers 404.
func (s *Service) TitlesNeedingMatch(libraryID string) ([]NeedsMatchItem, error) {
	linked, err := s.mirroredLibrary(libraryID)
	if err != nil {
		return nil, err
	}
	if linked {
		return []NeedsMatchItem{}, nil
	}
	titles, err := s.store.TitlesNeedingMatch(libraryID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(titles))
	for _, t := range titles {
		ids = append(ids, t.ID)
	}
	ctxs, err := s.store.TitleFixContexts(ids)
	if err != nil {
		return nil, err
	}
	out := make([]NeedsMatchItem, 0, len(titles))
	for _, t := range titles {
		out = append(out, NeedsMatchItem{Title: t, Context: ctxs[t.ID]})
	}
	return out, nil
}

// NeedsMatchItem is one entry on the metadata half of the Admin Needs-Fixing
// queue: a Title whose Enrichment could not settle on a record, paired with the
// context that says WHICH item it is. Without the context an Episode row reads as
// a bare episode name ("Pilot") with no Show, no numbering, and no file — which is
// not enough to act on, and was the old attention screen's central defect.
type NeedsMatchItem struct {
	Title   store.Title
	Context store.FixContext
}

// NeedsReview returns every still-flagged needs-review item of a Library — the
// Titles (Movies, Episodes, Tracks) followed by the Shows — for the Admin
// attention surface. This is the identity-parse attention list (uncertain parse),
// distinct from the enrichment TitlesNeedingMatch above. ErrNotFound for an
// unknown Library so the caller answers 404.
func (s *Service) NeedsReview(libraryID string) ([]store.NeedsReviewItem, error) {
	linked, err := s.mirroredLibrary(libraryID)
	if err != nil {
		return nil, err
	}
	if linked {
		return []store.NeedsReviewItem{}, nil
	}
	titles, err := s.store.TitlesNeedingReview(libraryID)
	if err != nil {
		return nil, err
	}
	shows, err := s.store.ShowsNeedingReview(libraryID)
	if err != nil {
		return nil, err
	}
	items := append(titles, shows...)

	// Decorate each item with the breadcrumb + representative file that says which
	// item it is (fixcontext.go). Titles and Shows are separate reads because a
	// Show is not a Title; both are batched, so the whole list costs two queries.
	titleIDs := make([]string, 0, len(titles))
	for _, it := range titles {
		titleIDs = append(titleIDs, it.ID)
	}
	showIDs := make([]string, 0, len(shows))
	for _, it := range shows {
		showIDs = append(showIDs, it.ID)
	}
	titleCtxs, err := s.store.TitleFixContexts(titleIDs)
	if err != nil {
		return nil, err
	}
	showCtxs, err := s.store.ShowFixContexts(showIDs)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].Kind == "show" {
			items[i].Context = showCtxs[items[i].ID]
		} else {
			items[i].Context = titleCtxs[items[i].ID]
		}
	}

	// Name the colliding Files on every ambiguous item. One batch read, and only
	// when something is actually flagged — the overwhelmingly common case is a
	// Library with no collisions at all, which costs no query.
	var ambiguousIDs []string
	for _, it := range items {
		if it.Ambiguous {
			ambiguousIDs = append(ambiguousIDs, it.ID)
		}
	}
	if len(ambiguousIDs) > 0 {
		colliding, err := s.store.CollidingFilePaths(ambiguousIDs)
		if err != nil {
			return nil, err
		}
		for i := range items {
			if items[i].Ambiguous {
				items[i].CollidingPaths = colliding[items[i].ID]
			}
		}
	}

	// Derive each item's fix-match anchor from its file path + the Library roots,
	// per kind — a Movie's folder (or the file itself when loose), a Show's
	// top-level folder, a Track's album folder; an Episode has none (its
	// needs-review is a numbering problem Enrichment maps, not a folder override).
	// store.NeedsReviewAnchor mirrors how the scanner keys each kind's override.
	lib, err := s.store.LibraryByID(libraryID)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(lib.Roots))
	for _, r := range lib.Roots {
		roots = append(roots, r.Path)
	}
	for i := range items {
		items[i].Anchor = store.NeedsReviewAnchor(items[i].Kind, items[i].Path, roots)
	}
	return items, nil
}

// MarkTitleReviewed dismisses a Title's (Movie / Episode / Track) needs_review
// flag — an Admin confirmed the uncertain parse is fine. ErrNotFound for an
// unknown Title. MarkShowReviewed is the same for a Show.
func (s *Service) MarkTitleReviewed(id string) error {
	if err := s.store.MarkTitleReviewed(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// MarkShowReviewed dismisses a Show's needs_review flag. ErrNotFound for an
// unknown Show.
func (s *Service) MarkShowReviewed(id string) error {
	if err := s.store.MarkShowReviewed(id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// Artwork returns the local artwork file for a Title+role, or ErrNotFound when
// the Title has no artwork in that role (the API serves the bytes).
// Artwork returns a Title's local artwork for a role, or ErrNotFound — including
// when the Title is outside the caller's access Scope (hide existence: an
// out-of-scope poster URL 404s exactly like a missing one). No-op under an
// all-access scope.
func (s *Service) Artwork(scope access.Scope, titleID, role string) (store.Artwork, error) {
	if err := s.guardTitle(scope, titleID); err != nil {
		return store.Artwork{}, err
	}
	a, err := s.store.ArtworkByTitleRole(titleID, role)
	if errors.Is(err, store.ErrNotFound) {
		return store.Artwork{}, ErrNotFound
	}
	if err != nil {
		return store.Artwork{}, err
	}
	return a, nil
}

// --- Watch state on Titles + the Home surface (issue 08) --------------------

// WatchStateFor returns the calling User's watch state (resume + watched) for a
// Title — the value the api layer attaches to the Title detail/summary so a
// client knows where to resume. Absence is the zero value (not started); never
// an error.
func (s *Service) WatchStateFor(userID, titleID string) (store.WatchState, error) {
	return s.store.WatchStateFor(userID, titleID)
}

// WatchStatesForTitles bulk-reads the User's watch state for a page of Titles,
// keyed by Title id (absent = not started). Used to decorate a browse list
// without an N+1 query.
func (s *Service) WatchStatesForTitles(userID string, titleIDs []string) (map[string]store.WatchState, error) {
	return s.store.WatchStatesForTitles(userID, titleIDs)
}

// GenresForTitles bulk-reads enriched genres for a page of Titles, keyed by id,
// so a browse list can attach genres without an N+1 query.
func (s *Service) GenresForTitles(titleIDs []string) (map[string][]string, error) {
	return s.store.GenresForTitles(titleIDs)
}

// ArtworkVersionsForTitles bulk-reads a per-Title artwork cache-bust version for
// a page of Titles, keyed by id (absent = no artwork), so a browse grid can
// reload only the posters whose artwork actually changed (no N+1).
func (s *Service) ArtworkVersionsForTitles(titleIDs []string) (map[string]string, error) {
	return s.store.ArtworkVersionsForTitles(titleIDs)
}

// TitleEnrichmentForMany bulk-reads enrichment display fields (overview /
// enriched_title / status) for a page of Titles, keyed by id, so the Home +
// search readers can surface enrichment without per-Title queries.
func (s *Service) TitleEnrichmentForMany(titleIDs []string) (map[string]store.Title, error) {
	return s.store.TitleEnrichmentForMany(titleIDs)
}

// HomeRow is one computed Home row: a label and the Titles in it, each paired
// with the resume position a client would seek to (0 for Recently Added).
type HomeRow struct {
	Titles []HomeTitle
}

// HomeTitle is a Title in a Home row plus its resume position (ms). Recently
// Added and Up Next entries carry resume 0; Continue Watching entries carry the
// stored resume. Episode carries the Show/Season/episode parent context for a
// non-Movie leaf (an Episode) so the row reads as "The Bear · S01E03"; it is nil
// for a Movie (issue tv-music/02, additive — Movie entries are unchanged).
type HomeTitle struct {
	store.Title
	ResumePositionMs int64
	// DurationMs is the Title's playable duration, paired with ResumePositionMs to
	// draw the Continue Watching card's progress bar (the same measure, and the same
	// MAX-across-Editions derivation, the Show detail's resumePoint reports). It is
	// populated for Continue Watching only — Up Next and Recently Added carry 0, as
	// they carry resume 0: neither row draws a progress bar, so neither pays for the
	// duration lookup. 0 also when the duration is genuinely unknown.
	DurationMs int64
	Episode    *store.EpisodeContext
	// Track is the Artist/Album/disc/track parent context for a non-Movie Track
	// leaf (kind "track"), so a Home card reads as "Radiohead · OK Computer"; nil
	// for a Movie/Episode (issue tv-music/03, additive).
	Track *store.TrackContext
}

// Home is the per-User computed Home surface (CONTEXT.md): Continue Watching
// (in-progress Titles between the 2%/90% band, most-recently-played first),
// Up Next (TV-only: the next unwatched Episode in Show order for started Shows),
// and Recently Added (Titles newest-added first). All three are computed views,
// never stored entities, and all exclude hidden (all-Files-Missing) Titles.
//
// The 2%/90% band is enforced where the resume is WRITTEN (playback's
// ReportProgress), so Continue Watching here is simply "has a resume, not
// watched" — the threshold is not re-derived at read time. Continue Watching and
// Recently Added Episode entries are decorated with their parent context so a
// client can label them without an extra round-trip (issue tv-music/02).
func (s *Service) Home(scope access.Scope, userID string, limit int) (continueWatching, upNext, recentlyAdded HomeRow, err error) {
	// The Home rows are cross-Library aggregates, so the access filter is pushed
	// into each query (filtered in SQL). No-op under an all-access scope.
	filter := scope.StoreFilter()
	cw, err := s.store.ContinueWatching(userID, limit, filter)
	if err != nil {
		return HomeRow{}, HomeRow{}, HomeRow{}, err
	}
	continueWatching.Titles = make([]HomeTitle, 0, len(cw))
	for _, r := range cw {
		ht := HomeTitle{Title: r.Title, ResumePositionMs: r.ResumePositionMs, DurationMs: r.DurationMs}
		continueWatching.Titles = append(continueWatching.Titles, ht)
	}

	un, err := s.store.UpNext(userID, limit, filter)
	if err != nil {
		return HomeRow{}, HomeRow{}, HomeRow{}, err
	}
	upNext.Titles = make([]HomeTitle, 0, len(un))
	for _, r := range un {
		// Up Next is always an Episode; its parent context is attached below.
		ht := HomeTitle{Title: r.Title}
		upNext.Titles = append(upNext.Titles, ht)
	}

	ra, err := s.store.RecentlyAdded(limit, filter)
	if err != nil {
		return HomeRow{}, HomeRow{}, HomeRow{}, err
	}
	recentlyAdded.Titles = make([]HomeTitle, 0, len(ra))
	for _, t := range ra {
		ht := HomeTitle{Title: t}
		recentlyAdded.Titles = append(recentlyAdded.Titles, ht)
	}

	s.decorateHomeRows([]*HomeRow{&continueWatching, &upNext, &recentlyAdded})
	return continueWatching, upNext, recentlyAdded, nil
}

// HomeTitles shapes the Titles as Home leaves in the given order, decorated exactly
// as the Home rows are: parent context for Episodes and Tracks, plus enrichment.
func (s *Service) HomeTitles(titles []store.Title) []HomeTitle {
	row := HomeRow{Titles: make([]HomeTitle, 0, len(titles))}
	for _, t := range titles {
		row.Titles = append(row.Titles, HomeTitle{Title: t})
	}
	s.decorateHomeRows([]*HomeRow{&row})
	return row.Titles
}

// decorateHomeRows attaches parent context and enrichment (overview/genres/display
// title) to every leaf in two bulk reads each — the Home queries use the lean Title
// projection, so this is how enrichment reaches the Home surface (issue 03).
func (s *Service) decorateHomeRows(rows []*HomeRow) {
	s.attachHomeContexts(rows)
	var ids []string
	for _, row := range rows {
		for i := range row.Titles {
			ids = append(ids, row.Titles[i].ID)
		}
	}
	enr, _ := s.store.TitleEnrichmentForMany(ids)
	genres, _ := s.store.GenresForTitles(ids)
	for _, row := range rows {
		for i := range row.Titles {
			if e, ok := enr[row.Titles[i].ID]; ok {
				row.Titles[i].Overview = e.Overview
				row.Titles[i].EnrichedTitle = e.EnrichedTitle
				row.Titles[i].EnrichmentStatus = e.EnrichmentStatus
			}
			row.Titles[i].Genres = genres[row.Titles[i].ID]
		}
	}
}

// homeContextReader is the optional bulk read behind attachHomeContexts. *store.DB
// satisfies it; a Store that does not is read one Title at a time.
type homeContextReader interface {
	EpisodeContextsForTitles(titleIDs []string) (map[string]store.EpisodeContext, error)
	TrackContextsForTitles(titleIDs []string) (map[string]store.TrackContext, error)
}

var _ homeContextReader = (*store.DB)(nil)

// attachHomeContexts fills the Show/Season/episode parent context of every Episode
// card and the Artist/Album context of every Track card across the rows (a Movie
// is left untouched, Episode and Track stay nil), in two bulk reads. A read that
// misses or fails is treated as "no context" rather than a fatal error — the row
// still renders as a bare title rather than failing the whole Home payload.
func (s *Service) attachHomeContexts(rows []*HomeRow) {
	br, ok := s.store.(homeContextReader)
	if !ok {
		for _, row := range rows {
			for i := range row.Titles {
				s.attachEpisodeContext(&row.Titles[i])
			}
		}
		return
	}
	var episodeIDs, trackIDs []string
	for _, row := range rows {
		for _, ht := range row.Titles {
			switch ht.Kind {
			case "episode":
				episodeIDs = append(episodeIDs, ht.ID)
			case "track":
				trackIDs = append(trackIDs, ht.ID)
			}
		}
	}
	episodes, _ := br.EpisodeContextsForTitles(episodeIDs)
	tracks, _ := br.TrackContextsForTitles(trackIDs)
	for _, row := range rows {
		for i := range row.Titles {
			ht := &row.Titles[i]
			switch ht.Kind {
			case "episode":
				if c, ok := episodes[ht.ID]; ok {
					ht.Episode = &c
				}
			case "track":
				if c, ok := tracks[ht.ID]; ok {
					ht.Track = &c
				}
			}
		}
	}
}

// attachEpisodeContext fills ht.Episode with the Show/Season/episode parent
// context when ht is an Episode (kind "episode"); a Movie is left untouched
// (Episode stays nil). Reuses EpisodeContextForTitle (issue tv-music/01). A
// lookup miss is treated as "no context" rather than a fatal error — the row
// still renders as a bare title rather than failing the whole Home payload.
func (s *Service) attachEpisodeContext(ht *HomeTitle) {
	switch ht.Kind {
	case "episode":
		c, err := s.store.EpisodeContextForTitle(ht.ID)
		if err != nil {
			return
		}
		ctx := c
		ht.Episode = &ctx
	case "track":
		c, err := s.store.TrackContextForTitle(ht.ID)
		if err != nil {
			return
		}
		ctx := c
		ht.Track = &ctx
	}
}

// --- TV browse (issue tv-music/01) -----------------------------------------

// LibraryKind returns a Library's media kind ("movie"|"tv"|"music"), or
// ErrNotFound. The browse handler reads it to decide whether GET
// /libraries/{id}/titles returns Movies (Titles) or Shows.
func (s *Service) LibraryKind(libraryID string) (string, error) {
	lib, err := s.store.LibraryByID(libraryID)
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return lib.Kind, nil
}

// ShowsPage is one page of Show summaries plus the next-page cursor.
type ShowsPage struct {
	Shows      []store.Show
	NextCursor string
}

// ListShows returns one cursor-paginated page of a TV Library's Shows — the
// top-level grid for a TV Library (the analogue of ListTitles for Movies). It
// returns ErrNotFound for an unknown Library and ErrBadCursor for a bad cursor.
func (s *Service) ListShows(scope access.Scope, in ListInput) (ShowsPage, error) {
	if !scope.AllowsLibrary(in.LibraryID) {
		return ShowsPage{}, ErrNotFound
	}
	exists, err := s.store.LibraryExists(in.LibraryID)
	if err != nil {
		return ShowsPage{}, err
	}
	if !exists {
		return ShowsPage{}, ErrNotFound
	}
	limit := clampLimit(in.Limit)
	cursor, err := parseCursor(in.Cursor)
	if err != nil {
		return ShowsPage{}, err
	}
	page, err := s.store.ListShows(in.LibraryID, cursor, limit, in.browseFilter(), scope.StoreFilter())
	if err != nil {
		return ShowsPage{}, err
	}
	out := ShowsPage{Shows: page.Shows}
	if page.HasMore && len(page.Shows) > 0 {
		last := page.Shows[len(page.Shows)-1]
		out.NextCursor = encodeCursor(store.TitleCursor{SortKey: last.SortTitle, ID: last.ID})
	}
	return out, nil
}

// Seasons returns a Show's Seasons (ordered, hidden excluded), or ErrNotFound for
// an unknown Show (so the handler answers 404, hide-existence).
func (s *Service) Seasons(scope access.Scope, showID string) (store.Show, []store.Season, error) {
	show, err := s.store.ShowByID(showID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Show{}, nil, ErrNotFound
	}
	if err != nil {
		return store.Show{}, nil, err
	}
	// A Show in a Library the caller may not access, or whose enriched maturity
	// rating is above their ceiling, is hidden as 404. No-op under all-access.
	if !scope.AllowsLibrary(show.LibraryID) || !s.showRatingAllowed(scope, showID) {
		return store.Show{}, nil, ErrNotFound
	}
	seasons, err := s.store.SeasonsForShow(showID)
	if err != nil {
		return store.Show{}, nil, err
	}
	return show, seasons, nil
}

// ShowResumePoint returns the Show detail page's resume point for the calling
// User (issue 02, ADR-0028): the Episode to surface with its mode (in-progress vs.
// next), or found=false for a not-started/fully-watched Show (the page then falls
// back to the Show description). The caller has already access-guarded the Show as
// 404; the scope's StoreFilter here additionally drops an above-ceiling candidate
// Episode, matching Home's Up Next exclusions. It shares store.ResumePoint with the
// Home row so both surfaces compute the same resume point.
func (s *Service) ShowResumePoint(scope access.Scope, userID, showID string) (store.ResumePoint, bool, error) {
	return s.store.ResumePoint(userID, showID, scope.StoreFilter())
}

// Episodes returns a Season's Episodes (Titles), or ErrNotFound for an unknown
// Season.
func (s *Service) Episodes(scope access.Scope, seasonID string) (store.Season, []store.Title, error) {
	season, err := s.store.SeasonByID(seasonID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Season{}, nil, ErrNotFound
	}
	if err != nil {
		return store.Season{}, nil, err
	}
	eps, err := s.store.EpisodesForSeason(seasonID)
	if err != nil {
		return store.Season{}, nil, err
	}
	// A Season carries no library_id of its own; its parent Show does. Checking the
	// Show rather than the first Episode means a Season with no visible Episodes in
	// an inaccessible Library is still a 404 and not a header leak. The Show is
	// also rating-gated, so a direct hit on a hidden Show's Season 404s too (not
	// just via the grid). No-op under an all-access scope.
	if !scope.AllLibraries {
		show, err := s.store.ShowByID(season.ShowID)
		if errors.Is(err, store.ErrNotFound) {
			return store.Season{}, nil, ErrNotFound
		}
		if err != nil {
			return store.Season{}, nil, err
		}
		if !scope.AllowsLibrary(show.LibraryID) {
			return store.Season{}, nil, ErrNotFound
		}
	}
	if !s.showRatingAllowed(scope, season.ShowID) {
		return store.Season{}, nil, ErrNotFound
	}
	if scope.RatingCeiling > 0 {
		filtered := eps[:0]
		for _, ep := range eps {
			if scope.AllowsTitleRating(ep.ContentRating, "") {
				filtered = append(filtered, ep)
			}
		}
		eps = filtered
	}
	return season, eps, nil
}

// showRatingAllowed reports whether a Show's enriched maturity rating is at or
// below the caller's ceiling. A Show with no enriched rating (or an unknown
// label) is visible — the same "unrated is visible" policy the SQL filter
// applies. Always true under an uncapped scope, so it short-circuits cheaply.
func (s *Service) showRatingAllowed(scope access.Scope, showID string) bool {
	if scope.RatingCeiling == 0 {
		return true
	}
	enr, err := s.store.EntityEnrichmentByID(store.EntityShow, showID)
	if err != nil {
		return true // no enrichment row → no rating info → visible
	}
	return scope.AllowsRating(enr.ContentRating)
}

// EpisodeContext returns the Show/Season/episode parent context for an Episode
// Title, or ErrNotFound when the Title is a Movie (no TV linkage) — the caller
// simply omits the context in that case.
func (s *Service) EpisodeContext(titleID string) (store.EpisodeContext, error) {
	c, err := s.store.EpisodeContextForTitle(titleID)
	if errors.Is(err, store.ErrNotFound) {
		return store.EpisodeContext{}, ErrNotFound
	}
	return c, err
}

// --- Music browse (issue tv-music/03) --------------------------------------

// ArtistsPage is one page of Artist summaries plus the next-page cursor.
type ArtistsPage struct {
	Artists    []store.Artist
	NextCursor string
}

// ListArtists returns one cursor-paginated page of a Music Library's Artists —
// the top-level list for a Music Library (the analogue of ListShows for TV). It
// returns ErrNotFound for an unknown Library and ErrBadCursor for a bad cursor.
func (s *Service) ListArtists(scope access.Scope, in ListInput) (ArtistsPage, error) {
	if !scope.AllowsLibrary(in.LibraryID) {
		return ArtistsPage{}, ErrNotFound
	}
	exists, err := s.store.LibraryExists(in.LibraryID)
	if err != nil {
		return ArtistsPage{}, err
	}
	if !exists {
		return ArtistsPage{}, ErrNotFound
	}
	limit := clampLimit(in.Limit)
	cursor, err := parseCursor(in.Cursor)
	if err != nil {
		return ArtistsPage{}, err
	}
	page, err := s.store.ListArtists(in.LibraryID, cursor, limit, in.Genre)
	if err != nil {
		return ArtistsPage{}, err
	}
	out := ArtistsPage{Artists: page.Artists}
	if page.HasMore && len(page.Artists) > 0 {
		last := page.Artists[len(page.Artists)-1]
		out.NextCursor = encodeCursor(store.TitleCursor{SortKey: last.SortName, ID: last.ID})
	}
	return out, nil
}

// Albums returns an Artist's Albums (ordered, hidden excluded), or ErrNotFound
// for an unknown Artist (so the handler answers 404, hide-existence).
func (s *Service) Albums(scope access.Scope, artistID string) (store.Artist, []store.Album, error) {
	artist, err := s.store.ArtistByID(artistID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Artist{}, nil, ErrNotFound
	}
	if err != nil {
		return store.Artist{}, nil, err
	}
	// An Artist in a Library the caller may not access is hidden as 404. No-op
	// under an all-access scope.
	if !scope.AllowsLibrary(artist.LibraryID) {
		return store.Artist{}, nil, ErrNotFound
	}
	albums, err := s.store.AlbumsForArtist(artistID)
	if err != nil {
		return store.Artist{}, nil, err
	}
	return artist, albums, nil
}

// Tracks returns an Album's Tracks (Titles) in disc/track order, or ErrNotFound
// for an unknown Album.
func (s *Service) Tracks(scope access.Scope, albumID string) (store.Album, store.Artist, []store.Title, error) {
	album, err := s.store.AlbumByID(albumID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Album{}, store.Artist{}, nil, ErrNotFound
	}
	if err != nil {
		return store.Album{}, store.Artist{}, nil, err
	}
	tracks, err := s.store.TracksForAlbum(albumID)
	if err != nil {
		return store.Album{}, store.Artist{}, nil, err
	}
	// The parent Artist supplies the album header's artist name/link. A missing
	// Artist row (data integrity) degrades to an empty Artist rather than failing
	// the whole listing.
	artist, err := s.store.ArtistByID(album.ArtistID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Album{}, store.Artist{}, nil, err
	}
	// An Album carries no library_id of its own; its Artist does (and its Tracks
	// share it). Checking the Artist rather than the first Track means an Album
	// with no Tracks in an inaccessible Library is still a 404, not a header leak.
	// Without an Artist row the first Track is the fallback. No-op under an
	// all-access scope.
	switch {
	case artist.ID != "":
		if !scope.AllowsLibrary(artist.LibraryID) {
			return store.Album{}, store.Artist{}, nil, ErrNotFound
		}
	case len(tracks) > 0 && !scope.AllowsLibrary(tracks[0].LibraryID):
		return store.Album{}, store.Artist{}, nil, ErrNotFound
	}
	if scope.RatingCeiling > 0 {
		filtered := tracks[:0]
		for _, t := range tracks {
			if scope.AllowsTitleRating(t.ContentRating, "") {
				filtered = append(filtered, t)
			}
		}
		tracks = filtered
	}
	return album, artist, tracks, nil
}

// TrackDurations returns each Track's playable duration in milliseconds for an
// Album, keyed by Track (Title) id — so the Album track list can show each song's
// length without a per-Track detail fetch. A Track with no file is absent from the
// map (the API then reports 0). See store.TrackDurationsForAlbum.
func (s *Service) TrackDurations(albumID string) (map[string]int64, error) {
	return s.store.TrackDurationsForAlbum(albumID)
}

// AlbumArtwork returns the cover image for an Album, or ErrNotFound, honoring the
// serve precedence uploaded > local > fetched (ADR-0026). An Admin-uploaded cover
// (an entity_artwork 'uploaded' row) outranks even a local folder cover
// (cover.jpg/folder.jpg in albums.artwork_path); absent an upload, the local
// cover still WINS over a fetched/picked one (CONTEXT.md "local wins", unchanged).
// The Album's local cover lives in a column (albums.artwork_path), not an
// entity_artwork 'local' row, so precedence is resolved here rather than by
// EntityArtworkByRole's ordering alone. ErrNotFound when the Album's Library is
// outside the caller's Scope. No-op under an all-access scope.
func (s *Service) AlbumArtwork(scope access.Scope, albumID string) (store.Artwork, error) {
	if err := s.guardEntity(scope, store.EntityAlbum, albumID); err != nil {
		return store.Artwork{}, err
	}
	// The entity_artwork winner (uploaded, else fetched — there is no local
	// entity_artwork row for an Album). An upload beats the folder cover below.
	ent, eerr := s.store.EntityArtworkByRole(store.EntityAlbum, albumID, "cover")
	if eerr != nil && !errors.Is(eerr, store.ErrNotFound) {
		return store.Artwork{}, eerr
	}
	if eerr == nil && ent.Source == "uploaded" {
		return ent, nil
	}
	// No upload: a local folder cover wins over a fetched cover (unchanged rule).
	local, lerr := s.store.AlbumArtworkByID(albumID)
	if lerr == nil {
		return local, nil
	}
	if !errors.Is(lerr, store.ErrNotFound) {
		return store.Artwork{}, lerr
	}
	// Neither uploaded nor local: fall back to a fetched cover if one exists.
	if errors.Is(eerr, store.ErrNotFound) {
		return store.Artwork{}, ErrNotFound
	}
	return ent, nil
}

// --- Parent-entity Enrichment reads (issue 03) ------------------------------

// EntityEnrichment returns a browse parent's enriched metadata (overview,
// genres, content rating, network), or the zero value (Status "pending") when it
// has never been enriched. entityType is one of store.Entity{Show,Season,Artist,
// Album}.
func (s *Service) EntityEnrichment(entityType, entityID string) (store.EntityEnrichment, error) {
	return s.store.EntityEnrichmentByID(entityType, entityID)
}

// EntityCredits returns a browse parent's enriched cast in billing order (a Show's
// series main cast), each credit carrying its person ref + headshot cache-bust
// version so the detail can render the same cast strip a Movie does (cast-photos/02).
// Empty for a parent with no captured cast. entityType is one of store.Entity{Show,
// Season,Artist,Album}.
func (s *Service) EntityCredits(entityType, entityID string) ([]store.Credit, error) {
	return s.store.EntityCredits(entityType, entityID)
}

// EntityEnrichmentForMany bulk-reads parent enrichment for a page of entity ids,
// keyed by id (absent = never enriched). Lets the Show grid attach overview/
// genres without an N+1 query.
func (s *Service) EntityEnrichmentForMany(entityType string, ids []string) (map[string]store.EntityEnrichment, error) {
	return s.store.EntityEnrichmentForMany(entityType, ids)
}

// EntityArtworkRoles returns, per entity id, which artwork roles it has fetched,
// so a grid can advertise a poster URL only when one exists.
func (s *Service) EntityArtworkRoles(entityType string, ids []string) (map[string]map[string]bool, error) {
	return s.store.EntityArtworkRolesForMany(entityType, ids)
}

// EntityArtworkVersions returns, per entity id, an opaque artwork cache-bust
// version (newest fetched-artwork timestamp), so a browse client busts a parent
// poster's URL only when its image changed (e.g. across a re-enrich).
func (s *Service) EntityArtworkVersions(entityType string, ids []string) (map[string]string, error) {
	return s.store.EntityArtworkVersionsForMany(entityType, ids)
}

// EntityArtwork returns the on-disk fetched artwork for a parent entity + role,
// or ErrNotFound (the API serves the bytes).
// EntityArtwork returns a browse parent's fetched artwork, or ErrNotFound —
// including when the entity's Library is outside the caller's Scope. No-op under
// an all-access scope.
func (s *Service) EntityArtwork(scope access.Scope, entityType, entityID, role string) (store.Artwork, error) {
	if err := s.guardEntity(scope, entityType, entityID); err != nil {
		return store.Artwork{}, err
	}
	a, err := s.store.EntityArtworkByRole(entityType, entityID, role)
	if errors.Is(err, store.ErrNotFound) {
		return store.Artwork{}, ErrNotFound
	}
	if err != nil {
		return store.Artwork{}, err
	}
	return a, nil
}

// PersonArtwork returns a cast member's fetched headshot for a role, or
// ErrNotFound — including when the person is not credited by any Title in the
// caller's access Scope (hide existence: an out-of-scope or photoless person's
// headshot URL 404s exactly like a missing one, so access control never leaks
// through the cast strip). Access follows the Titles that credit the person: the
// photo is served when the caller can reach at least one crediting Library. A
// person credited by no Title (unknown ref) is ErrNotFound. No-op access under an
// all-access scope, which still requires a cached photo to serve (cast-photos/01).
func (s *Service) PersonArtwork(scope access.Scope, personRef, role string) (store.Artwork, error) {
	visible, err := s.store.PersonVisible(personRef, scope.StoreFilter())
	if err != nil {
		return store.Artwork{}, err
	}
	if !visible {
		return store.Artwork{}, ErrNotFound // unknown ref, or every crediting Title/Show is out of scope
	}
	a, err := s.store.PersonArtworkByRef(personRef, role)
	if errors.Is(err, store.ErrNotFound) {
		return store.Artwork{}, ErrNotFound
	}
	if err != nil {
		return store.Artwork{}, err
	}
	return a, nil
}

// TrackContext returns the Artist/Album/disc/track parent context for a Track
// Title, or ErrNotFound when the Title is not a Track — the caller omits it.
func (s *Service) TrackContext(titleID string) (store.TrackContext, error) {
	c, err := s.store.TrackContextForTitle(titleID)
	if errors.Is(err, store.ErrNotFound) {
		return store.TrackContext{}, ErrNotFound
	}
	return c, err
}

// --- Cross-kind search + Show watched affordance (issue tv-music/04) --------

// Search returns catalog entities whose display name matches query, grouped by
// kind (Movies, Shows, Artists, Albums, Episodes, Tracks), hidden-excluded. The
// per-group cap is clamped to the same sane range as a browse page. An empty
// query returns empty results (the handler still answers 200 with empty groups).
func (s *Service) Search(scope access.Scope, query string, limit int) (store.SearchResults, error) {
	limit = clampLimit(limit)
	// Search spans every Library, so the access filter is applied in SQL across
	// each kind's query (filtered before rows leave the store). No-op under an
	// all-access scope.
	return s.store.Search(query, limit, scope.StoreFilter())
}

// UnwatchedEpisodeCounts returns the per-User unwatched-Episode count for each of
// the given Shows (absent = 0), so the TV grid can show a watched affordance on a
// Show poster the way a Movie shows a resume bar.
func (s *Service) UnwatchedEpisodeCounts(userID string, showIDs []string) (map[string]int, error) {
	return s.store.UnwatchedEpisodeCounts(userID, showIDs)
}

// cursorSortKey extracts the sort-key value of a Title for the active sort, so
// the next page seeks strictly past it.
func cursorSortKey(sort Sort, t store.Title) string {
	if sort == SortDateAdded {
		return t.AddedAt
	}
	return t.SortTitle
}

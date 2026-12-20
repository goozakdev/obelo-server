package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Per-User Favorites (CONTEXT.md "Favorite"): a private mark on a music Album or
// Track, listed newest first. An Album is not a Title, so Albums key to albums.id
// and Tracks to the stable Title id (ADR-0014); the two id spaces are UUIDs and
// never collide, which is what lets one `{id}` address either.

// ErrFavoriteKind means the id names a real Title that is neither a Track nor an
// Album (a Movie or an Episode) — not favoritable.
var ErrFavoriteKind = errors.New("store: only albums and tracks can be favorited")

// FavoriteKind is what a Favorite points at.
type FavoriteKind string

const (
	FavoriteAlbum FavoriteKind = "album"
	FavoriteTrack FavoriteKind = "track"
)

// Favorite is one listed Favorite, resolved to the context a client needs to
// render and link it. For a Track, Title is the Track's display title and
// AlbumID/AlbumTitle name its parent; for an Album, Title is the Album's.
type Favorite struct {
	Kind       FavoriteKind
	ID         string // album id or track Title id
	Title      string
	ArtistID   string
	ArtistName string
	AlbumID    string
	AlbumTitle string
	HasArtwork bool // the Album has a local cover (a fetched one is added by the caller)
	CreatedAt  string
}

// FavoriteTarget resolves an id to what it favorites, judged against filter: the
// same visibility ListFavorites applies (Library access, the Track rating ceiling,
// hidden Albums/Tracks). Anything the caller cannot see is ErrNotFound — checked
// before the kind, so the answer cannot reveal that a hidden Title exists. Then
// FavoriteTrack for a Track Title, FavoriteAlbum for an Album, ErrFavoriteKind for
// any other visible Title.
func (db *DB) FavoriteTarget(id string, filter AccessFilter) (FavoriteKind, error) {
	tc, ta := filter.titleClauses("t.library_id", "t.content_rating", "t.season_id")
	var kind string
	err := db.QueryRow(
		`SELECT t.kind FROM titles t
		  LEFT JOIN albums al ON al.id = t.album_id
		  WHERE t.id = ? AND (t.kind != 'track' OR (t.hidden = 0 AND al.hidden = 0))`+tc,
		append([]any{id}, ta...)...).Scan(&kind)
	switch {
	case err == nil && kind == "track":
		return FavoriteTrack, nil
	case err == nil:
		return "", ErrFavoriteKind
	case !errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("store: resolving favorite target: %w", err)
	}
	lc, la := filter.libraryClause("ar.library_id")
	err = db.QueryRow(
		`SELECT 1 FROM albums a JOIN artists ar ON ar.id = a.artist_id
		  WHERE a.id = ? AND a.hidden = 0`+lc,
		append([]any{id}, la...)...).Scan(new(int))
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("store: resolving favorite target: %w", err)
	}
	return FavoriteAlbum, nil
}

// AddFavorite marks an Album or Track a Favorite of userID. Idempotent: an
// existing mark is left as it is (keeping its original position in the list).
func (db *DB) AddFavorite(userID string, kind FavoriteKind, id string) error {
	col := "title_id"
	if kind == FavoriteAlbum {
		col = "album_id"
	}
	if _, err := db.Exec(
		`INSERT OR IGNORE INTO favorites (user_id, kind, `+col+`) VALUES (?, ?, ?)`,
		userID, string(kind), id,
	); err != nil {
		return fmt.Errorf("store: adding favorite: %w", err)
	}
	return nil
}

// RemoveFavorite clears userID's Favorite on id (an Album or Track id).
// Idempotent: removing a mark that is not there succeeds.
func (db *DB) RemoveFavorite(userID, id string) error {
	if _, err := db.Exec(
		`DELETE FROM favorites WHERE user_id = ? AND (album_id = ? OR title_id = ?)`,
		userID, id, id,
	); err != nil {
		return fmt.Errorf("store: removing favorite: %w", err)
	}
	return nil
}

// FavoriteStates reports, for each id in ids (Album or Track ids), whether userID
// has favorited it. Absent from the map means not a Favorite.
func (db *DB) FavoriteStates(userID string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := placeholders(len(ids))
	args := append(append([]any{userID}, toArgs(ids)...), toArgs(ids)...)
	rows, err := db.Query(
		`SELECT COALESCE(album_id, title_id) FROM favorites
		  WHERE user_id = ? AND (album_id IN (`+ph+`) OR title_id IN (`+ph+`))`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: reading favorite states: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scanning favorite state: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ListFavorites returns userID's Favorites newest first, Albums and Tracks mixed.
// Items outside filter (their Library not visible, or a Track above the rating
// ceiling) and Missing ones (hidden Album/Track) are omitted.
func (db *DB) ListFavorites(userID string, filter AccessFilter) ([]Favorite, error) {
	lc, la := filter.libraryClause("ar.library_id")
	// Albums carry no rating: apply the Track rating ceiling to Track rows only.
	rc, ra := filter.titleRatingClause("t.content_rating")
	if rc != "" {
		rc = " AND (t.id IS NULL OR" + strings.TrimPrefix(rc, " AND") + ")"
	}
	args := append(append([]any{userID}, la...), ra...)
	rows, err := db.Query(
		`SELECT f.kind, COALESCE(f.album_id, f.title_id),
		        CASE WHEN t.id IS NULL THEN al.title
		             WHEN t.enriched_title != '' THEN t.enriched_title ELSE t.title END,
		        ar.id, ar.name, al.id, al.title, al.artwork_path != '', f.created_at
		   FROM favorites f
		   LEFT JOIN titles  t  ON t.id  = f.title_id
		   JOIN albums  al ON al.id = COALESCE(f.album_id, t.album_id)
		   JOIN artists ar ON ar.id = al.artist_id
		  WHERE f.user_id = ? AND al.hidden = 0 AND (t.id IS NULL OR t.hidden = 0)`+lc+rc+`
		  ORDER BY f.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: listing favorites: %w", err)
	}
	defer rows.Close()
	var out []Favorite
	for rows.Next() {
		var f Favorite
		var kind string
		if err := rows.Scan(&kind, &f.ID, &f.Title, &f.ArtistID, &f.ArtistName,
			&f.AlbumID, &f.AlbumTitle, &f.HasArtwork, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: scanning favorite: %w", err)
		}
		f.Kind = FavoriteKind(kind)
		out = append(out, f)
	}
	return out, rows.Err()
}

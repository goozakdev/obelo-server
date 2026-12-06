package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/goozakdev/obelo-server/internal/store"
)

// Wire shapes + handlers for per-User Favorites: a private mark on a music Album
// or Track. Every route acts on the caller's own list. An Album is not a Title,
// so {id} is an Album id or a Track Title id; the store tells them apart. An id
// outside the caller's Library access answers like an unknown one (404), and a
// Title of any other kind (a Movie, an Episode) is a 422 KIND_MISMATCH.

// favoriteJSON is one entry in GET /favorites: enough for the left rail to render
// and link it without a follow-up fetch. For a Track, Title is the song and
// AlbumID/AlbumTitle its parent; for an Album, Title and AlbumTitle coincide.
// Cover art is always the (parent) Album's, at /albums/{albumId}/artwork.
type favoriteJSON struct {
	Kind       string `json:"kind"` // "album" | "track"
	ID         string `json:"id"`
	Title      string `json:"title"`
	ArtistID   string `json:"artistId"`
	ArtistName string `json:"artistName"`
	AlbumID    string `json:"albumId"`
	AlbumTitle string `json:"albumTitle"`
	// HasArtwork / ArtworkVersion describe the parent Album's cover, exactly as
	// albumJSON does.
	HasArtwork     bool   `json:"hasArtwork,omitempty"`
	ArtworkVersion string `json:"artworkVersion,omitempty"`
	FavoritedAt    string `json:"favoritedAt,omitempty"`
}

type favoritesListJSON struct {
	Favorites []favoriteJSON `json:"favorites"`
}

// handleListFavorites serves GET /favorites: the caller's Favorites, newest first,
// Albums and Tracks mixed, minus anything outside their access Scope.
func handleListFavorites(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ident, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		scope, ok := mustScope(w, r)
		if !ok {
			return
		}
		if deps.Favorites == nil {
			writeError(w, http.StatusServiceUnavailable, codeInternal, "favorites unavailable", nil)
			return
		}
		favs, err := deps.Favorites.ListFavorites(ident.User.ID, scope.StoreFilter())
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to list favorites", nil)
			return
		}
		// Cover decoration (fetched covers + cache-bust token), in bulk per Album.
		albumIDs := make([]string, 0, len(favs))
		for _, f := range favs {
			albumIDs = append(albumIDs, f.AlbumID)
		}
		roles, _ := deps.Catalog.EntityArtworkRoles(store.EntityAlbum, albumIDs)
		versions, _ := deps.Catalog.EntityArtworkVersions(store.EntityAlbum, albumIDs)
		out := favoritesListJSON{Favorites: make([]favoriteJSON, 0, len(favs))}
		for _, f := range favs {
			out.Favorites = append(out.Favorites, favoriteJSON{
				Kind:           string(f.Kind),
				ID:             f.ID,
				Title:          f.Title,
				ArtistID:       f.ArtistID,
				ArtistName:     f.ArtistName,
				AlbumID:        f.AlbumID,
				AlbumTitle:     f.AlbumTitle,
				HasArtwork:     f.HasArtwork || roles[f.AlbumID]["cover"],
				ArtworkVersion: versions[f.AlbumID],
				FavoritedAt:    formatTimestamp(f.CreatedAt),
			})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleFavoriteSubtree dispatches /favorites/{id}: PUT adds, DELETE removes. Both
// are idempotent and answer 204.
func handleFavoriteSubtree(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/favorites/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		switch r.Method {
		case http.MethodPut:
			// Adding is judged against what the caller can SEE.
			requireScope(deps.Access, handleAddFavorite(deps, id))(w, r)
		case http.MethodDelete:
			handleRemoveFavorite(deps, id)(w, r)
		default:
			w.Header().Set("Allow", "PUT, DELETE")
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
				"method not allowed", nil)
		}
	}
}

func handleAddFavorite(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ident, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		scope, ok := mustScope(w, r)
		if !ok {
			return
		}
		if deps.Favorites == nil {
			writeError(w, http.StatusServiceUnavailable, codeInternal, "favorites unavailable", nil)
			return
		}
		kind, err := deps.Favorites.FavoriteTarget(id, scope.StoreFilter())
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "album or track not found", nil)
			return
		case errors.Is(err, store.ErrFavoriteKind):
			writeError(w, http.StatusUnprocessableEntity, codeKindMismatch,
				"only albums and tracks can be favorited", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to add favorite", nil)
			return
		}
		if err := deps.Favorites.AddFavorite(ident.User.ID, kind, id); err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to add favorite", nil)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func handleRemoveFavorite(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ident, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		if deps.Favorites == nil {
			writeError(w, http.StatusServiceUnavailable, codeInternal, "favorites unavailable", nil)
			return
		}
		if err := deps.Favorites.RemoveFavorite(ident.User.ID, id); err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to remove favorite", nil)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

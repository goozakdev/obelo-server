package store_test

import (
	"errors"
	"testing"

	"github.com/goozakdev/obelo-server/internal/store"
)

// seedFavoritesCatalog migrates a DB holding two Users, a music Library with one
// Album ("al1", Tracks "tr1" and "tr2") and a Movie ("mv1").
func seedFavoritesCatalog(t *testing.T) *store.DB {
	t.Helper()
	db := openTemp(t)
	mustExec(t, db, `INSERT INTO libraries (id, name, kind) VALUES ('libmus','Music','music')`)
	mustExec(t, db, `INSERT INTO libraries (id, name, kind) VALUES ('libmov','Movies','movie')`)
	for _, u := range []string{"u1", "u2"} {
		if _, err := db.CreateUser(u, u, "member", "x"); err != nil {
			t.Fatalf("create user %s: %v", u, err)
		}
	}
	tree := albumTree("")
	tree.Albums[0].Tracks = append(tree.Albums[0].Tracks, store.TrackTree{
		TitleTree: store.TitleTree{
			Title: store.Title{
				ID: "tr2", LibraryID: "libmus", Kind: "track", Title: "Second",
				SortTitle: "second", IdentityKey: "harry connick jr|album:she|d01t04",
			},
		},
		DiscNumber: 1, TrackNumber: 4,
	})
	if err := db.UpsertArtistTree(tree); err != nil {
		t.Fatalf("seed music: %v", err)
	}
	mustExec(t, db, `INSERT INTO titles (id, library_id, kind, title, identity_key, sort_title)
		VALUES ('mv1','libmov','movie','Dune','dune','dune')`)
	return db
}

func albumIDByKey(t *testing.T, db *store.DB) string {
	t.Helper()
	var id string
	if err := db.QueryRow(`SELECT id FROM albums LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("album id: %v", err)
	}
	return id
}

func TestFavoriteTarget(t *testing.T) {
	db := seedFavoritesCatalog(t)
	al := albumIDByKey(t, db)

	all := store.AccessFilter{AllLibraries: true}
	kind, err := db.FavoriteTarget(al, all)
	if err != nil || kind != store.FavoriteAlbum {
		t.Fatalf("album target = %q %v", kind, err)
	}
	kind, err = db.FavoriteTarget("tr1", all)
	if err != nil || kind != store.FavoriteTrack {
		t.Fatalf("track target = %q %v", kind, err)
	}
	if _, err := db.FavoriteTarget("mv1", all); !errors.Is(err, store.ErrFavoriteKind) {
		t.Fatalf("movie target err = %v, want ErrFavoriteKind", err)
	}
	if _, err := db.FavoriteTarget("nope", all); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown target err = %v, want ErrNotFound", err)
	}

	// Visibility is judged before kind: no access to the Movie's Library is a 404-class
	// answer, not ErrFavoriteKind; no access to the music Library hides album and track.
	musOnly := store.AccessFilter{LibraryIDs: []string{"libmus"}}
	if _, err := db.FavoriteTarget("mv1", musOnly); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ungranted movie err = %v, want ErrNotFound", err)
	}
	movOnly := store.AccessFilter{LibraryIDs: []string{"libmov"}}
	for _, id := range []string{al, "tr1"} {
		if _, err := db.FavoriteTarget(id, movOnly); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("ungranted %s err = %v, want ErrNotFound", id, err)
		}
	}

	// A Track above the rating ceiling, or hidden, is invisible; its Album stays visible.
	mustExec(t, db, `UPDATE titles SET content_rating = 'R' WHERE id = 'tr1'`)
	capped := store.AccessFilter{AllLibraries: true, BlockedRatings: []string{"R"}}
	if _, err := db.FavoriteTarget("tr1", capped); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("over-ceiling track err = %v, want ErrNotFound", err)
	}
	if _, err := db.FavoriteTarget("tr2", capped); err != nil {
		t.Fatalf("unrated track under ceiling err = %v, want nil", err)
	}
	mustExec(t, db, `UPDATE titles SET hidden = 1 WHERE id = 'tr2'`)
	if _, err := db.FavoriteTarget("tr2", all); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("hidden track err = %v, want ErrNotFound", err)
	}
}

func TestFavoritesAddRemoveIdempotent(t *testing.T) {
	db := seedFavoritesCatalog(t)
	al := albumIDByKey(t, db)

	for i := 0; i < 2; i++ { // second add is a no-op, not an error
		if err := db.AddFavorite("u1", store.FavoriteTrack, "tr1"); err != nil {
			t.Fatalf("add track #%d: %v", i, err)
		}
	}
	if err := db.AddFavorite("u1", store.FavoriteAlbum, al); err != nil {
		t.Fatalf("add album: %v", err)
	}
	got, err := db.ListFavorites("u1", store.AllAccess())
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %d items, err %v; want 2", len(got), err)
	}

	for i := 0; i < 2; i++ { // second remove is a no-op, not an error
		if err := db.RemoveFavorite("u1", "tr1"); err != nil {
			t.Fatalf("remove #%d: %v", i, err)
		}
	}
	got, _ = db.ListFavorites("u1", store.AllAccess())
	if len(got) != 1 || got[0].Kind != store.FavoriteAlbum || got[0].ID != al {
		t.Fatalf("after remove = %+v, want only the album", got)
	}
	// Favoriting an album does not favorite its tracks.
	states, err := db.FavoriteStates("u1", []string{al, "tr1", "tr2"})
	if err != nil {
		t.Fatal(err)
	}
	if !states[al] || states["tr1"] || states["tr2"] {
		t.Fatalf("states = %v, want only the album", states)
	}
}

func TestFavoritesNewestFirstAndPerUser(t *testing.T) {
	db := seedFavoritesCatalog(t)
	al := albumIDByKey(t, db)

	// Same-second inserts: order must still be insertion-newest-first.
	for _, f := range []struct {
		kind store.FavoriteKind
		id   string
	}{{store.FavoriteTrack, "tr1"}, {store.FavoriteAlbum, al}, {store.FavoriteTrack, "tr2"}} {
		if err := db.AddFavorite("u1", f.kind, f.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddFavorite("u2", store.FavoriteTrack, "tr1"); err != nil {
		t.Fatal(err)
	}
	got, err := db.ListFavorites("u1", store.AllAccess())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range got {
		ids = append(ids, f.ID)
	}
	if want := []string{"tr2", al, "tr1"}; len(ids) != 3 || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("order = %v, want %v", ids, want)
	}
	if got[0].Title != "Second" || got[0].AlbumID != al || got[0].ArtistName != "Harry Connick, Jr." {
		t.Fatalf("track context = %+v", got[0])
	}

	// Per-user isolation.
	if err := db.RemoveFavorite("u2", "tr1"); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListFavorites("u1", store.AllAccess())
	if len(got) != 3 {
		t.Fatalf("u2's remove changed u1's list: %d items", len(got))
	}
	st, _ := db.FavoriteStates("u2", []string{"tr1"})
	if st["tr1"] {
		t.Fatal("u2 still sees tr1 favorited")
	}
}

func TestFavoritesAccessFilterAndCascade(t *testing.T) {
	db := seedFavoritesCatalog(t)
	al := albumIDByKey(t, db)
	_ = db.AddFavorite("u1", store.FavoriteTrack, "tr1")
	_ = db.AddFavorite("u1", store.FavoriteAlbum, al)

	none := store.AccessFilter{LibraryIDs: []string{"libmov"}}
	if got, _ := db.ListFavorites("u1", none); len(got) != 0 {
		t.Fatalf("filtered list = %+v, want empty", got)
	}
	some := store.AccessFilter{LibraryIDs: []string{"libmus"}}
	if got, _ := db.ListFavorites("u1", some); len(got) != 2 {
		t.Fatalf("permitted list = %d, want 2", len(got))
	}

	// Deleting the Album cascades its Tracks and both favorites away.
	mustExec(t, db, `DELETE FROM albums WHERE id = ?`, al)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM favorites`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("favorites after album delete = %d (%v), want 0", n, err)
	}
}

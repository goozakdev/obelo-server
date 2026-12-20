package catalog_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/store"
)

// TestOpenArtworkForTitleRefusesEscapingSymlinksAndOutOfRootPaths verifies
// Finding #3 at serve time: even if an escaping symlink or out-of-root path is
// present in the database, OpenArtworkForTitle refuses to open it.
func TestOpenArtworkForTitleRefusesEscapingSymlinksAndOutOfRootPaths(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "obelo.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	libRoot := t.TempDir()
	movieDir := filepath.Join(libRoot, "Movie (2001)")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	goodPoster := filepath.Join(movieDir, "good.jpg")
	if err := os.WriteFile(goodPoster, []byte("GOOD-IMG"), 0o600); err != nil {
		t.Fatalf("write good: %v", err)
	}
	escapePoster := filepath.Join(movieDir, "escape.jpg")
	if err := os.Symlink(dbPath, escapePoster); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	lib, err := db.CreateLibrary("lib-1", "Movies", "movie", []store.LibraryRootInput{{ID: "r1", Path: libRoot}})
	if err != nil {
		t.Fatalf("create library: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key) VALUES ('t1', ?, 'movie', 'Movie', 'movie', 'movie')`, lib.ID); err != nil {
		t.Fatalf("insert title: %v", err)
	}

	artDir := filepath.Join(dataDir, "artwork")
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		t.Fatalf("mkdir art: %v", err)
	}
	svc := catalog.NewService(db, artDir)

	// 1. Regular file inside library root succeeds.
	f, _, err := svc.OpenArtworkForTitle("t1", goodPoster)
	if err != nil {
		t.Fatalf("OpenArtworkForTitle(good): %v", err)
	}
	_ = f.Close()

	// 2. Symlink inside library root pointing to obelo.db is refused.
	if f, _, err := svc.OpenArtworkForTitle("t1", escapePoster); err == nil {
		_ = f.Close()
		t.Fatal("OpenArtworkForTitle opened escaping symlink to obelo.db")
	}

	// 3. Direct out-of-root absolute path to obelo.db is refused.
	if f, _, err := svc.OpenArtworkForTitle("t1", dbPath); err == nil {
		_ = f.Close()
		t.Fatal("OpenArtworkForTitle opened out-of-root obelo.db directly")
	}
}

package store_test

import (
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins"
	"github.com/goozakdev/obelo-server/internal/store"
)

// TestDeletePluginForgetsItsOnlineSourceGrants: an Online source's slug is its
// Plugin's id, so a grant that outlived the uninstall would authorise whatever
// package is next installed under that id. Uninstall forgets; disable remembers.
func TestDeletePluginForgetsItsOnlineSourceGrants(t *testing.T) {
	db := openTemp(t)
	for _, id := range []string{"tube", "other"} {
		if err := db.InsertPlugin(store.PluginInsert{
			ID: id, Name: "Test " + id, Version: "1.0.0", APIVersion: 1,
			Provides: []string{"onlineSource"}, Source: "upload", Origin: plugins.OriginAdmin,
		}); err != nil {
			t.Fatalf("InsertPlugin %s: %v", id, err)
		}
	}
	mustExec(t, db, `INSERT INTO users (id, username, role, password_hash) VALUES ('ada', 'ada', 'member', 'h')`)
	if err := db.ReplaceOnlineSourceAccess("ada", []string{"tube", "other"}); err != nil {
		t.Fatal(err)
	}

	if err := db.DeletePlugin("tube"); err != nil {
		t.Fatalf("DeletePlugin: %v", err)
	}

	if n, err := db.OnlineSourceGrantCount("tube"); err != nil || n != 0 {
		t.Errorf("grants for the uninstalled source = %d, %v; want 0", n, err)
	}
	got, err := db.OnlineSourceAccessForUser("ada")
	if err != nil || len(got) != 1 || got[0] != "other" {
		t.Errorf("ada's grants = %v, %v; want only the other source's", got, err)
	}
}

package store_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/goozakdev/obelo-server/internal/plugins"
	"github.com/goozakdev/obelo-server/internal/store"
)

// TestPluginKVEnforcesPerPluginQuota verifies Finding #9:
// a plugin cannot exceed MaxPluginKVKeys or MaxPluginKVBytes, while updating an
// existing key at the key limit still succeeds when total bytes stay within cap.
func TestPluginKVEnforcesPerPluginQuota(t *testing.T) {
	db := openTemp(t)

	// 1. Key-count limit.
	for i := 0; i < store.MaxPluginKVKeys; i++ {
		if err := db.SetPluginKV("p-keys", fmt.Sprintf("k-%04d", i), []byte("v")); err != nil {
			t.Fatalf("key %d failed unexpectedly: %v", i, err)
		}
	}
	if err := db.SetPluginKV("p-keys", "k-over", []byte("v")); !errors.Is(err, store.ErrPluginKVQuota) {
		t.Fatalf("over-count write = %v, want ErrPluginKVQuota", err)
	}
	// Updating an existing key at the key limit must succeed.
	if err := db.SetPluginKV("p-keys", "k-0000", []byte("updated")); err != nil {
		t.Fatalf("updating existing key at key limit failed: %v", err)
	}
	// Another plugin has its own independent quota.
	if err := db.SetPluginKV("p-other", "k-0", []byte("v")); err != nil {
		t.Fatalf("unrelated plugin write failed: %v", err)
	}

	// 2. Byte limit.
	chunk := bytes.Repeat([]byte("x"), 64*1024)
	var wrote int
	for i := 0; i < 100; i++ {
		err := db.SetPluginKV("p-bytes", fmt.Sprintf("b-%03d", i), chunk)
		if errors.Is(err, store.ErrPluginKVQuota) {
			break
		}
		if err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
		wrote++
	}
	if wrote == 0 || wrote >= 100 {
		t.Fatalf("expected byte quota to engage between 1 and 99 chunks, wrote=%d", wrote)
	}
	// Replacing an existing key with the same size at the byte limit succeeds.
	if err := db.SetPluginKV("p-bytes", "b-000", chunk); err != nil {
		t.Fatalf("replacing existing key at byte limit failed: %v", err)
	}
}

// TestInsertPluginClearsOrphanOnlineSourceGrants verifies Finding #11:
// an orphaned grant row left behind before the uninstall fix is purged both on
// migration and when a fresh plugin is inserted under the same id.
func TestInsertPluginClearsOrphanOnlineSourceGrants(t *testing.T) {
	db := openTemp(t)
	if _, err := db.CreateUser("u-alice", "alice", "member", "hash"); err != nil {
		t.Fatalf("create user: %v", err)
	}
	// Simulate an orphan row left by a v0.99.x uninstall.
	mustExec(t, db, `INSERT INTO user_online_source_access (user_id, source_id) VALUES ('u-alice', 'streamsite')`)

	if err := db.InsertPlugin(store.PluginInsert{
		ID: "streamsite", Name: "New Package", Version: "2.0.0", APIVersion: 1,
		Provides: []string{"online-source"}, Source: "upload", Origin: plugins.OriginAdmin,
	}); err != nil {
		t.Fatalf("InsertPlugin: %v", err)
	}

	ids, err := db.OnlineSourceAccessForUser("u-alice")
	if err != nil {
		t.Fatalf("OnlineSourceAccessForUser: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("orphan online-source grant survived InsertPlugin: %v", ids)
	}
}

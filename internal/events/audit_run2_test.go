package events_test

import (
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/events"
)

// TestPublishScanProgressStripsScopeAndDeltaForMembers verifies Finding #5:
// Admins receive the targeted-scan entity label and delta, while non-Admin
// Members granted that Library receive only libraryId, counts and complete.
func TestPublishScanProgressStripsScopeAndDeltaForMembers(t *testing.T) {
	b := events.NewBroker()
	adminCh, adminCancel := b.Subscribe(events.Identity{UserID: "u-admin", IsAdmin: true})
	defer adminCancel()
	memberCh, memberCancel := b.Subscribe(events.Identity{
		UserID:    "u-kid",
		IsAdmin:   false,
		Libraries: map[string]struct{}{"lib-1": {}},
	})
	defer memberCancel()
	otherCh, otherCancel := b.Subscribe(events.Identity{
		UserID:    "u-other",
		IsAdmin:   false,
		Libraries: map[string]struct{}{"lib-2": {}},
	})
	defer otherCancel()

	b.PublishScanProgress(events.ScanProgress{
		LibraryID:   "lib-1",
		TitlesFound: 1,
		FilesFound:  1,
		Complete:    true,
		Scope:       "Secret R Movie",
		Added:       0,
		Removed:     1,
	})

	select {
	case ev := <-adminCh:
		p := ev.Data.(events.ScanProgress)
		if p.Scope != "Secret R Movie" || p.Removed != 1 {
			t.Fatalf("admin scanProgress = %+v, want Scope and Removed preserved", p)
		}
	case <-time.After(time.Second):
		t.Fatal("admin did not receive scanProgress")
	}

	select {
	case ev := <-memberCh:
		p := ev.Data.(events.ScanProgress)
		if p.Scope != "" || p.Added != 0 || p.Removed != 0 {
			t.Fatalf("member scanProgress leaked scope/delta: %+v", p)
		}
		if p.LibraryID != "lib-1" || !p.Complete {
			t.Fatalf("member scanProgress lost library/complete: %+v", p)
		}
	case <-time.After(time.Second):
		t.Fatal("member did not receive scanProgress")
	}

	select {
	case ev := <-otherCh:
		t.Fatalf("ungranted member received scanProgress: %+v", ev)
	default:
	}
}

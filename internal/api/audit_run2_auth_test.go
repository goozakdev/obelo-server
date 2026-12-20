package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/store"
)

func newAuditAPIDB(t *testing.T) (*store.DB, *auth.Service) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "api-audit.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	svc, err := auth.NewService(db)
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	return db, svc
}

// TestSetupRejectsCrossSiteTextPlainFormAndTrailingBytes verifies NEEDS-VAL #1:
// decodeJSON refuses non-JSON Content-Type (415) and trailing form bytes (400),
// stopping cross-site <form enctype="text/plain"> submissions against /setup.
func TestSetupRejectsCrossSiteTextPlainFormAndTrailingBytes(t *testing.T) {
	t.Parallel()
	db, svc := newAuditAPIDB(t)
	h := handleSetup(svc, false)

	// 1. text/plain form POST with trailing "=\r\n" from a LAN peer.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/setup",
		strings.NewReader(`{"username":"mallory","password":"attacker-password-123"}=`+"\r\n"))
	req.RemoteAddr = "192.168.1.20:54321"
	req.Header.Set("Content-Type", "text/plain")
	h(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain setup = %d %s, want 415", rec.Code, rec.Body.String())
	}

	// 2. application/json with trailing garbage after the JSON object.
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/setup",
		strings.NewReader(`{"username":"mallory","password":"attacker-password-123"}=`))
	req2.RemoteAddr = "192.168.1.20:54321"
	req2.Header.Set("Content-Type", "application/json")
	h(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("trailing-bytes setup = %d %s, want 400", rec2.Code, rec2.Body.String())
	}

	n, err := db.CountUsers()
	if err != nil {
		t.Fatalf("count users: %v", err)
	}
	if n != 0 {
		t.Fatalf("users created = %d, want 0", n)
	}
}

// TestDeviceCodeRejectsOversizedDescriptor verifies Finding #6 at the HTTP boundary.
func TestDeviceCodeRejectsOversizedDescriptor(t *testing.T) {
	t.Parallel()
	db, svc := newAuditAPIDB(t)
	h := handleDeviceCode(svc)

	bigName := strings.Repeat("A", 1000)
	body := `{"device":{"name":"` + bigName + `","platform":"tvos","clientId":"tv-1"}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/device/code", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized device.name = %d %s, want 400", rec.Code, rec.Body.String())
	}

	live, err := db.CountLiveDeviceAuthRequests("1970-01-01T00:00:00Z")
	if err != nil {
		t.Fatalf("count live: %v", err)
	}
	if live != 0 {
		t.Fatalf("stored %d device_auth_requests rows, want 0", live)
	}
}

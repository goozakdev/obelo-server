package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/goozakdev/obelo-server/internal/auth"
)

// TestAFullKDFQueueIsAThrottledAnswerNotA500: Setup, CreateUser and the admin password
// reset hash through the same bounded KDF queue login does, so a refusal from it
// (auth.ErrKDFBusy, nothing derived) is the same 429 with Retry-After login gives —
// never the generic 500 "failed to create user".
func TestAFullKDFQueueIsAThrottledAnswerNotA500(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	if !writeKDFBusy(rec, fmt.Errorf("hashing: %w", auth.ErrKDFBusy)) {
		t.Fatal("a wrapped ErrKDFBusy was not recognised")
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "1" {
		t.Errorf("Retry-After = %q, want 1", got)
	}
	if rec.Body.Len() == 0 {
		t.Error("no error body written")
	}

	other := httptest.NewRecorder()
	if writeKDFBusy(other, errors.New("disk full")) || other.Body.Len() != 0 {
		t.Error("an unrelated error was answered as busy")
	}
	if writeKDFBusy(other, nil) {
		t.Error("a nil error was answered as busy")
	}
}

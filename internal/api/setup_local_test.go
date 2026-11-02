package api_test

import (
	"net/http"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

func setupBody(token string) map[string]any {
	m := map[string]any{"username": "brandon", "password": "hunter2hunter2"}
	if token != "" {
		m["claimToken"] = token
	}
	return m
}

func postSetup(srv *testharness.Server, remote string, h http.Header, token string) (int, string) {
	var env errorEnvelope
	status, _, body := srv.JSONFrom(http.MethodPost, "/api/v1/setup", "", remote, h, setupBody(token), &env)
	return status, env.Error.Code + string(body)
}

func TestSetupClaimTokenWaivedOnlyForLocalOrigins(t *testing.T) {
	t.Parallel()

	t.Run("local without token is created", func(t *testing.T) {
		t.Parallel()
		srv := testharness.New(t)
		if status, body := postSetup(srv, "192.168.1.20:5555", nil, ""); status != http.StatusCreated {
			t.Fatalf("status = %d, want 201; %s", status, body)
		}
	})
	t.Run("public without token is refused", func(t *testing.T) {
		t.Parallel()
		srv := testharness.New(t)
		status, body := postSetup(srv, "8.8.8.8:5555", nil, "")
		if status != http.StatusForbidden || len(body) < 19 || body[:19] != "INVALID_CLAIM_TOKEN" {
			t.Fatalf("status = %d, want 403 INVALID_CLAIM_TOKEN; %s", status, body)
		}
	})
	t.Run("spoofed XFF from loopback without token is refused", func(t *testing.T) {
		t.Parallel()
		srv := testharness.New(t)
		if status, body := postSetup(srv, "127.0.0.1:5555", http.Header{"X-Forwarded-For": {"8.8.8.8"}}, ""); status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; %s", status, body)
		}
	})
	t.Run("public with correct token is created", func(t *testing.T) {
		t.Parallel()
		srv := testharness.New(t)
		if status, body := postSetup(srv, "8.8.8.8:5555", nil, srv.ClaimToken()); status != http.StatusCreated {
			t.Fatalf("status = %d, want 201; %s", status, body)
		}
	})
	t.Run("override forces the token for local origins", func(t *testing.T) {
		t.Parallel()
		srv := testharness.New(t, testharness.WithSetupRequireClaim())
		if status, body := postSetup(srv, "127.0.0.1:5555", nil, ""); status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; %s", status, body)
		}
		if status, body := postSetup(srv, "127.0.0.1:5555", nil, srv.ClaimToken()); status != http.StatusCreated {
			t.Fatalf("with token: status = %d, want 201; %s", status, body)
		}
	})
}

func TestServerInfoSetupClaimRequired(t *testing.T) {
	t.Parallel()
	get := func(srv *testharness.Server, remote string) (required, claim bool) {
		var info struct {
			SetupRequired      bool `json:"setupRequired"`
			SetupClaimRequired bool `json:"setupClaimRequired"`
		}
		if status, _, body := srv.JSONFrom(http.MethodGet, "/api/v1/server", "", remote, nil, nil, &info); status != http.StatusOK {
			t.Fatalf("status = %d: %s", status, body)
		}
		return info.SetupRequired, info.SetupClaimRequired
	}
	srv := testharness.New(t)
	if r, c := get(srv, "192.168.1.20:1"); !r || c {
		t.Errorf("local: setupRequired=%v claim=%v, want true,false", r, c)
	}
	if r, c := get(srv, "8.8.8.8:1"); !r || !c {
		t.Errorf("public: setupRequired=%v claim=%v, want true,true", r, c)
	}
	forced := testharness.New(t, testharness.WithSetupRequireClaim())
	if _, c := get(forced, "127.0.0.1:1"); !c {
		t.Errorf("override: claim=false, want true")
	}
	setupAdmin(t, srv, "brandon", "hunter2hunter2")
	if r, c := get(srv, "8.8.8.8:1"); r || c {
		t.Errorf("after setup: setupRequired=%v claim=%v, want false,false", r, c)
	}
}

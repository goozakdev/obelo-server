package signin

import (
	"context"
	"testing"
	"time"

	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// oidcProvider is a verified redirect provider: its ID token is whatever token makes
// of the nonce the host asked for.
type oidcProvider struct {
	plainProvider
	issuer string
	nonce  *string
	token  func(nonce string) string
}

func (p oidcProvider) IDTokenAudience() (string, string, bool) { return p.issuer, "client", true }

func (p oidcProvider) AuthorizeURL(ctx context.Context, req pluginapi.SignInAuthorizeRequest) (pluginapi.SignInAuthorizeResponse, error) {
	*p.nonce = req.Nonce
	return p.plainProvider.AuthorizeURL(ctx, req)
}

func (p oidcProvider) Exchange(context.Context, pluginapi.SignInExchangeRequest) (pluginapi.SignInExchangeResponse, error) {
	return pluginapi.SignInExchangeResponse{
		Accepted: true,
		Identity: &pluginapi.SignInIdentity{Subject: "subject-ada", Username: "ada"},
		IDToken:  p.token(*p.nonce),
	}, nil
}

// A re-authentication is refused an ID token that is not freshly authenticated, which
// is what stops an IdP's still-live session from answering it silently; the same token
// signs somebody in as before.
func TestAReauthRoundTripRefusesAStaleOrUntimedIDToken(t *testing.T) {
	srv, key := ecIssuer(t)
	now := time.Now()
	for _, tc := range []struct {
		name     string
		authTime any // nil omits the claim
		reauthOK bool
	}{
		{"authenticated a minute ago", now.Add(-time.Minute).Unix(), true},
		{"authenticated yesterday", now.Add(-24 * time.Hour).Unix(), false},
		{"no auth_time", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var nonce string
			reg := pluginapi.NewRegistry()
			reg.RegisterSignInProvider(pluginapi.SignInProviderRegistration{
				Descriptor: pluginapi.Descriptor{
					Slug: "oidc", Name: "OIDC",
					Capabilities: []pluginapi.Capability{pluginapi.CapabilityRedirectSignIn},
				},
				New: func(pluginapi.Settings) (pluginapi.SignInProvider, error) {
					return oidcProvider{issuer: srv.URL, nonce: &nonce, token: func(n string) string {
						claims := map[string]any{
							"iss": srv.URL, "aud": "client", "sub": "subject-ada", "nonce": n,
							"exp": now.Add(time.Hour).Unix(),
						}
						if tc.authTime != nil {
							claims["auth_time"] = tc.authTime
						}
						return signES256(t, key, claims)
					}}, nil
				},
			})
			r := NewRedirects(reg)
			ctx := context.Background()
			const cb = "https://obelo.example/sign-in/callback"

			started, err := r.StartReauth(ctx, "oidc", cb, "client-a", "user-1")
			if err != nil {
				t.Fatalf("StartReauth: %v", err)
			}
			_, _, err = r.CompleteReauth(ctx, stateOf(t, started), "code", started.Binding, "user-1")
			if (err == nil) != tc.reauthOK {
				t.Fatalf("CompleteReauth = %v; want ok=%v", err, tc.reauthOK)
			}

			started, err = r.Start(ctx, "oidc", cb, "client-a")
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			if _, _, err := r.Complete(ctx, stateOf(t, started), "code", started.Binding); err != nil {
				t.Fatalf("a plain sign-in with the same token = %v; want ok", err)
			}
		})
	}
}

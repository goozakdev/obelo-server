package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/events"
	"github.com/goozakdev/obelo-server/internal/store"
)

// Wire shapes for the authentication endpoints (docs/api-contract.md). All
// fields are camelCase to match the contract; these types are the single source
// of truth for what crosses the HTTP boundary.

type deviceJSON struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	ClientID   string `json:"clientId"`
	CreatedAt  string `json:"createdAt,omitempty"`
	LastSeenAt string `json:"lastSeenAt,omitempty"`
}

type userJSON struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func toUserJSON(u store.User) userJSON {
	return userJSON{ID: u.ID, Username: u.Username, Role: u.Role}
}

func toDeviceJSON(d store.Device) deviceJSON {
	return deviceJSON{
		ID:         d.ID,
		Name:       d.Name,
		Platform:   d.Platform,
		ClientID:   d.ClientID,
		CreatedAt:  formatTimestamp(d.CreatedAt),
		LastSeenAt: formatTimestamp(d.LastSeenAt),
	}
}

// --- POST /setup -----------------------------------------------------------

type setupRequest struct {
	ClaimToken string `json:"claimToken"`
	Username   string `json:"username"`
	Password   string `json:"password"`
}

type setupResponse struct {
	User userJSON `json:"user"`
}

// setupClaimRequired reports whether setup from this request needs the claim
// token: always when the operator forces it, otherwise unless the request is
// from the local network (ADR-0072).
func setupClaimRequired(r *http.Request, requireClaim bool) bool {
	if requireClaim {
		return true
	}
	o, ok := requestOriginFrom(r.Context())
	if !ok {
		o = resolveOrigin(r, nil)
	}
	return !o.Local
}

func handleSetup(svc *auth.Service, requireClaim bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setupRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		var (
			user store.User
			err  error
		)
		if setupClaimRequired(r, requireClaim) {
			user, err = svc.Setup(r.Context(), req.ClaimToken, req.Username, req.Password)
		} else {
			user, err = svc.SetupLocal(r.Context(), req.Username, req.Password)
		}
		switch {
		case errors.Is(err, auth.ErrSetupClosed):
			writeError(w, http.StatusForbidden, codeSetupClosed,
				"setup is already complete", nil)
			return
		case errors.Is(err, auth.ErrInvalidClaimToken):
			writeError(w, http.StatusForbidden, codeInvalidClaim,
				"invalid claim token", nil)
			return
		case errors.Is(err, auth.ErrInvalidUser):
			writeError(w, http.StatusBadRequest, codeBadRequest, auth.UsernameRule, nil)
			return
		case errors.Is(err, auth.ErrUsernameTaken):
			// Setup counts no Users, so only a racing insert holds the name.
			writeError(w, http.StatusBadRequest, codeBadRequest, "username is already taken", nil)
			return
		case errors.Is(err, auth.ErrCredentialsRequired):
			writeError(w, http.StatusBadRequest, codeBadRequest, "username and password are required", nil)
			return
		case writeKDFBusy(w, err):
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to create admin", nil)
			return
		}
		writeJSON(w, http.StatusCreated, setupResponse{User: toUserJSON(user)})
	}
}

// --- POST /auth/login ------------------------------------------------------

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Device   struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
		ClientID string `json:"clientId"`
	} `json:"device"`
}

type loginResponse struct {
	Token  string     `json:"token"`
	User   userJSON   `json:"user"`
	Device deviceJSON `json:"device"`
}

func handleLogin(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req loginRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.Device.ClientID == "" {
			writeError(w, http.StatusBadRequest, codeBadRequest,
				"device.clientId is required", nil)
			return
		}
		res, err := svc.Login(r.Context(), req.Username, req.Password, auth.DeviceInput{
			Name:     req.Device.Name,
			Platform: req.Device.Platform,
			ClientID: req.Device.ClientID,
		}, clientIP(r))
		switch {
		case errors.Is(err, auth.ErrInvalidDevice):
			writeError(w, http.StatusBadRequest, codeBadRequest, auth.DeviceRule, nil)
			return
		case errors.Is(err, auth.ErrDeviceClientIDRequired):
			writeError(w, http.StatusBadRequest, codeBadRequest, "device.clientId is required", nil)
			return
		case errors.Is(err, auth.ErrTooManyLoginAttempts):
			// 429 with the same TOO_MANY_ATTEMPTS code the approve endpoint uses —
			// one vocabulary for "you are being rate limited", so a client has one
			// branch to write. The message says nothing about which counter tripped
			// or whether the username exists; see auth.ErrTooManyLoginAttempts.
			var throttled *auth.LoginThrottledError
			if errors.As(err, &throttled) {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(throttled.RetryAfter)))
			}
			writeError(w, http.StatusTooManyRequests, codeTooManyAttempts,
				"too many failed sign-in attempts; wait and try again", nil)
			return
		case errors.Is(err, auth.ErrInvalidCredentials):
			writeError(w, http.StatusUnauthorized, codeInvalidLogin,
				"invalid username or password", nil)
			return
		case errors.Is(err, auth.ErrUsernameCollision):
			// NOT a refusal: a Sign-in provider accepted the credential, and the new
			// identity's username is already a User here (ADR-0063 decision 7). It
			// gets its own answer; see sign_in_provider_handlers.go.
			writeError(w, http.StatusConflict, codeSignInUsernameTaken, signInUsernameTakenMessage, nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"login failed", nil)
			return
		}
		// Also set the media cookie carrying the SAME opaque token, so a browser
		// <video>/<img> can authenticate the read-only media GET endpoints (which
		// cannot send an Authorization header). Bearer remains the primary credential
		// for every JSON/mutation endpoint. Must run before writeJSON, which writes
		// the status line.
		setMediaCookie(w, r, res.Token)
		writeJSON(w, http.StatusOK, loginResponse{
			Token:  res.Token,
			User:   toUserJSON(res.User),
			Device: toDeviceJSON(res.Device),
		})
	}
}

// writeKDFBusy answers err with the 429 login gives when it is auth.ErrKDFBusy — the
// bounded password-hashing queue is full and nothing was derived — and reports whether
// it did. The paths that HASH a new password (Setup, CreateUser, an admin reset) call
// it before their generic 500, so a busy server is told to retry, not that it failed.
func writeKDFBusy(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, auth.ErrKDFBusy) {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(auth.KDFBusyRetryAfter)))
	writeError(w, http.StatusTooManyRequests, codeTooManyAttempts,
		"the server is busy checking passwords; wait and try again", nil)
	return true
}

// retryAfterSeconds renders d as an RFC 9110 Retry-After delay: whole seconds,
// rounded UP because rounding down invites a retry that is still refused, and
// never below 1 because "Retry-After: 0" reads as "go ahead now", which is the
// one thing this response means to deny.
func retryAfterSeconds(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		return 1
	}
	return secs
}

// --- POST /auth/logout (authenticated) -------------------------------------

func handleLogout(svc *auth.Service, broker *events.Broker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		if err := svc.Logout(id.Token); err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal, "logout failed", nil)
			return
		}
		// The token is gone, so the stream it opened must not outlive it (ADR-0015).
		if broker != nil {
			broker.CloseDevice(id.Device.ID)
		}
		// Clear the media cookie so the browser drops it immediately; the token is
		// already revoked server-side above. Must run before WriteHeader.
		clearMediaCookie(w, r)
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- POST /auth/media-cookie (authenticated, bearer-only) ------------------

// handleRefreshMediaCookie re-issues the ms_media cookie so it carries the
// REQUESTING BEARER's session token. It is the login cookie machinery minus the
// credential check: the request's already-validated bearer identity IS the
// authorization. It closes the identity-leak the web instant user switch opens
// (appletv-parity/12) — a switch swaps the bearer from JS but cannot touch the
// HttpOnly media cookie, so browser byte-serving keeps authenticating as the
// PREVIOUS user until the cookie is rewritten. Only the server can do that.
//
// It reuses setMediaCookie so every attribute (HttpOnly, SameSite=Lax, API-scoped
// path, Secure only under HTTPS) is byte-for-byte identical to the login cookie.
// It is registered under requireAuth (bearer-only), NOT requireAuthAllowCookie:
// a lone ms_media cookie must never authorize re-issuing itself, or a stale
// cookie could perpetuate the leak it exists to close.
func handleRefreshMediaCookie() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		// Re-issue carrying the bearer's token (id.Token is the raw bearer, set by
		// requireAuth), so the cookie identity always matches the active bearer. Must
		// run before WriteHeader, which writes the status line.
		setMediaCookie(w, r, id.Token)
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- GET /devices (authenticated) ------------------------------------------

type devicesResponse struct {
	Devices []deviceJSON `json:"devices"`
}

func handleListDevices(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		devices, err := svc.Devices(id.User.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to list devices", nil)
			return
		}
		out := make([]deviceJSON, 0, len(devices))
		for _, d := range devices {
			out = append(out, toDeviceJSON(d))
		}
		writeJSON(w, http.StatusOK, devicesResponse{Devices: out})
	}
}

// --- DELETE /devices/{id} (authenticated; self or Admin) -------------------

func handleDeleteDevice(svc *auth.Service, broker *events.Broker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		// Path is "/devices/{id}" after the version prefix is stripped.
		deviceID := strings.TrimPrefix(r.URL.Path, "/devices/")
		if deviceID == "" || strings.Contains(deviceID, "/") {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		err := svc.DeleteDevice(id.User, deviceID)
		switch {
		case errors.Is(err, auth.ErrDeviceNotFound):
			// Hide existence from non-owners: a 404 either way (api-contract.md
			// "404, not 403" posture for resources outside the caller's scope).
			writeError(w, http.StatusNotFound, codeNotFound, "device not found", nil)
			return
		case errors.Is(err, auth.ErrForbidden):
			writeError(w, http.StatusNotFound, codeNotFound, "device not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to delete device", nil)
			return
		}
		// Its tokens went with it; so do the streams they opened.
		if broker != nil {
			broker.CloseDevice(deviceID)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

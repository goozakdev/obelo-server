package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/goozakdev/obelo-server/internal/auth"
)

// The Device authorization grant's HTTP surface (ADR-0036, docs/api-contract.md
// §3.1): a TV asks for a code, a phone approves it, the TV polls and collects a
// session.
//
// Two of the three endpoints are unauthenticated, and that is the design rather
// than an oversight: a TV that could authenticate would not need this flow. What
// stands in for auth is the shape of the secrets — see auth/device_code.go.

// linkPath is the SPA route the phone lands on (web/src/App.tsx). The code rides
// in the PATH, not a query string, and that is load-bearing: the SPA's login
// bounce preserves only location.pathname, so `/link?code=X` would come back
// from the login screen as `/link` with the code silently gone. A path segment
// survives the round trip.
const linkPath = "/link"

// --- POST /auth/device/code ------------------------------------------------

type deviceCodeRequest struct {
	Device struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
		ClientID string `json:"clientId"`
	} `json:"device"`
}

type deviceCodeResponse struct {
	DeviceCode              string `json:"deviceCode"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete"`
	ExpiresIn               int    `json:"expiresIn"`
	Interval                int    `json:"interval"`
}

func handleDeviceCode(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req deviceCodeRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.Device.ClientID == "" {
			writeError(w, http.StatusBadRequest, codeBadRequest,
				"device.clientId is required", nil)
			return
		}
		start, err := svc.StartDeviceAuth(auth.DeviceInput{
			Name:     req.Device.Name,
			Platform: req.Device.Platform,
			ClientID: req.Device.ClientID,
		}, clientIP(r))
		switch {
		case errors.Is(err, auth.ErrDeviceAuthThrottled):
			// 429 rather than the 503 below, and the distinction is for the CLIENT,
			// not for us. These two refusals want opposite behaviour from a TV app:
			//
			//   503 DEVICE_AUTH_BUSY — the server's code space is full. Nothing the
			//   caller did caused it and nothing it does fixes it; codes expire on
			//   their own, so "try again in a few minutes" is honest advice and a
			//   retry may well succeed on the next attempt.
			//
			//   429 TOO_MANY_ATTEMPTS — this ADDRESS is over its own quota. Retrying
			//   is the one thing that must not happen: every further start spends the
			//   same budget, and behind a reverse proxy the operator has not listed in
			//   OBELO_TRUSTED_PROXIES that budget belongs to the whole household (see
			//   clientIP). A client here is either retry-looping
			//   — a bug it should be told about — or sharing an address with something
			//   that is. Retry-After says exactly when the window reopens, so it can
			//   stop guessing and stop hammering.
			//
			// Collapsing them into one code would give a client one branch to write
			// and the wrong behaviour in one of the two cases. There is no leak in
			// telling them apart: no username and no code identity is involved, and
			// the only fact disclosed is how many requests the caller itself has made.
			var throttled *auth.DeviceAuthThrottledError
			if errors.As(err, &throttled) {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(throttled.RetryAfter)))
			}
			writeError(w, http.StatusTooManyRequests, codeTooManyAttempts,
				"too many sign-in codes requested; wait and try again", nil)
			return
		case errors.Is(err, auth.ErrDeviceAuthBusy):
			writeError(w, http.StatusServiceUnavailable, codeDeviceAuthBusy,
				"too many sign-ins in progress; try again in a few minutes", nil)
			return
		case errors.Is(err, auth.ErrInvalidDevice):
			writeError(w, http.StatusBadRequest, codeBadRequest, auth.DeviceRule, nil)
			return
		case errors.Is(err, auth.ErrDeviceClientIDRequired):
			writeError(w, http.StatusBadRequest, codeBadRequest, "device.clientId is required", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"could not start device authorization", nil)
			return
		}

		base := externalBaseURL(r)
		writeJSON(w, http.StatusCreated, deviceCodeResponse{
			DeviceCode:              start.DeviceCode,
			UserCode:                start.UserCode,
			VerificationURI:         base + linkPath,
			VerificationURIComplete: base + linkPath + "/" + url.PathEscape(start.UserCode),
			ExpiresIn:               int(start.ExpiresIn.Seconds()),
			Interval:                int(start.Interval.Seconds()),
		})
	}
}

// --- POST /auth/device/token -----------------------------------------------

type deviceTokenRequest struct {
	DeviceCode string `json:"deviceCode"`
}

func handleDeviceToken(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req deviceTokenRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		res, err := svc.RedeemDeviceCode(req.DeviceCode)
		switch {
		case errors.Is(err, auth.ErrDeviceCodePending):
			// 400, not 202: RFC 8628's state machine models "keep polling" as an
			// error, and a client that treats 2xx as terminal must not see one here.
			writeError(w, http.StatusBadRequest, codeAuthorizationPending,
				"waiting for approval", nil)
			return
		case errors.Is(err, auth.ErrDeviceCodeSlowDown):
			writeError(w, http.StatusBadRequest, codeSlowDown,
				"polling too fast", nil)
			return
		case errors.Is(err, auth.ErrDeviceCodeExpired):
			writeError(w, http.StatusBadRequest, codeExpiredToken,
				"this code has expired; start again on your TV", nil)
			return
		case errors.Is(err, auth.ErrDeviceCodeUnknown):
			writeError(w, http.StatusBadRequest, codeInvalidDeviceCode,
				"unknown device code", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"could not complete device authorization", nil)
			return
		}

		// From here the response is byte-identical to POST /auth/login's, cookie
		// included. That is the contract: a client has ONE way to establish a
		// session from a LoginResponse, and this is just a second way to obtain one.
		setMediaCookie(w, r, res.Token)
		writeJSON(w, http.StatusOK, loginResponse{
			Token:  res.Token,
			User:   toUserJSON(res.User),
			Device: toDeviceJSON(res.Device),
		})
	}
}

// --- POST /auth/device/approve (authenticated) -----------------------------

type deviceApproveRequest struct {
	UserCode string `json:"userCode"`
}

// deviceApproveResponse names what was just authorized. There is no confirmation
// step before this (approval is immediate on code entry), so this response is
// the user's only chance to see which Device they signed in — worth returning
// even though nothing gates on it.
type deviceApproveResponse struct {
	Device struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
	} `json:"device"`
}

func handleDeviceApprove(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		var req deviceApproveRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		approved, err := svc.ApproveDeviceCode(req.UserCode, id.User.ID)
		switch {
		case errors.Is(err, auth.ErrTooManyAttempts):
			writeError(w, http.StatusTooManyRequests, codeTooManyAttempts,
				"too many incorrect codes; wait a few minutes and try again", nil)
			return
		case errors.Is(err, auth.ErrUserCodeUnknown):
			// One answer for unknown, expired, and already-used. Telling them apart
			// would let a caller map which codes are live.
			writeError(w, http.StatusNotFound, codeInvalidUserCode,
				"that code is not valid; check the code on your TV", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"could not approve the code", nil)
			return
		}

		var out deviceApproveResponse
		out.Device.Name = approved.DeviceName
		out.Device.Platform = approved.DevicePlatform
		writeJSON(w, http.StatusOK, out)
	}
}

// --- POST /auth/device/preview (authenticated) -----------------------------

// handleDevicePreview answers "which device does this code belong to?" without
// approving anything, so a client can show the requesting device's declared name
// and platform before a human decides. It goes through the same rate limit and the
// same single 404 as approve, and returns nothing but the descriptive half of the
// Device — never the deviceCode, never the User it would be approved for.
func handleDevicePreview(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		var req deviceApproveRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		pending, err := svc.PreviewDeviceCode(req.UserCode, id.User.ID)
		switch {
		case errors.Is(err, auth.ErrTooManyAttempts):
			writeError(w, http.StatusTooManyRequests, codeTooManyAttempts,
				"too many incorrect codes; wait a few minutes and try again", nil)
			return
		case errors.Is(err, auth.ErrUserCodeUnknown):
			writeError(w, http.StatusNotFound, codeInvalidUserCode,
				"that code is not valid; check the code on your TV", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"could not look up the code", nil)
			return
		}

		var out deviceApproveResponse
		out.Device.Name = pending.DeviceName
		out.Device.Platform = pending.DevicePlatform
		writeJSON(w, http.StatusOK, out)
	}
}

// --- verification URL ------------------------------------------------------

// externalBaseURL reconstructs the origin the CALLER used to reach us, which is
// the only origin worth putting in a QR code: the phone has to reach the same
// server, and it is standing next to the TV that just made this request.
//
// Deriving it from the request rather than from config is what makes the QR
// correct in all three deployments this server actually sees — a LAN IP, a
// hostname, or a reverse proxy on another origin (ADR-0005) — none of which the
// server can know about itself. r.Host is the inbound Host header, so it is
// already whatever the TV typed or discovered.
//
// The known-bad case is loopback: a TV pointed at 127.0.0.1 (the simulator)
// produces a QR that resolves to the PHONE when scanned. That is not fixable
// here — the server cannot know a better address than the one it was reached on
// — and it does not arise on real hardware, where the TV is a different host and
// must have used a routable address to get here at all.
func externalBaseURL(r *http.Request) string {
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	host := r.Host
	// A reverse proxy rewrites Host to the upstream; X-Forwarded-Host carries the
	// original. First hop of the chain, like X-Forwarded-Proto.
	//
	// Believed only from a peer on the trusted-proxy allowlist (forwarded.go), like
	// the scheme above and for the same reason: the URL is not only handed back to
	// the caller. redirectBaseURL registers it with an identity provider as a
	// callback, so an ungated header would let any caller steer a stored redirect_uri
	// (R01-13, D008). Anyone else gets the Host header the socket was actually asked
	// for, so a proxy the operator has not listed in OBELO_TRUSTED_PROXIES must pass
	// the original Host through.
	o, ok := requestOriginFrom(r.Context())
	if !ok {
		o = resolveOrigin(r, nil)
	}
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" && o.TrustedPeer {
		if i := strings.IndexByte(fwd, ','); i >= 0 {
			fwd = fwd[:i]
		}
		host = strings.TrimSpace(fwd)
	}
	return scheme + "://" + host
}

// redirectBaseURL is externalBaseURL for a URL that is handed to a THIRD PARTY,
// an OAuth redirect_uri registered with an identity provider. Both honour
// X-Forwarded-Host only from a trusted peer, so the two are the same rule; the
// name keeps the call sites saying which of the two uses they are.
func redirectBaseURL(r *http.Request) string {
	return externalBaseURL(r)
}

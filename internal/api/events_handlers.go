package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"time"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/events"
	"github.com/goozakdev/obelo-server/internal/store"
)

// eventsRecheckEvery is how often an open /events stream re-authenticates its
// token and re-resolves its access. The hooks at each revocation and access-change
// call site end a stream at once; this is the backstop for one nobody announced
// (a token row removed underneath the server, a role moved by a path with no hook).
var eventsRecheckEvery = 30 * time.Second

// handleEvents serves the single Server-Sent Events stream (ADR-0016):
// GET /api/v1/events. It subscribes to the Broker and streams each event as
//
//	event: <type>
//	data:  <json>
//
// until the client disconnects (request context done) or the Broker closes
// (server shutdown). An initial ": connected" comment flushes the response
// headers so a client (and tests) know the stream is live before any event.
//
// Auth is cookie-capable (requireAuthAllowCookie at the route) because a browser
// EventSource cannot set an Authorization header — same rationale as the media
// GETs; native clients may still send the bearer header.
//
// The subscription is identity-aware (ADR-0016): the authenticated identity the
// auth middleware attached is turned into an events.Identity (role + accessible-
// Library set) so the Broker gates each event's audience per subscriber. The
// handler stays a dumb pipe — it serializes whatever its (already-filtered)
// channel yields.
//
// The subscription does not outlive the credential that opened it: it is bound to
// the User and Device (events.Identity), the revocation and access-change call
// sites close it (Broker.CloseUser / CloseDevice), and a periodic re-check ends it
// when the token no longer authenticates or the User's role or Library set moved.
// Ending the response is the whole remedy — the client reconnects, and the new
// request is authenticated and scoped from scratch (a revoked token gets 401).
func handleEvents(broker *events.Broker, authSvc *auth.Service, accessSvc *access.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if broker == nil {
			// Deps.Events may be nil (a narrow wiring): no realtime feed to offer.
			writeError(w, http.StatusServiceUnavailable, codeServiceUnavailable, "events unavailable", nil)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, codeInternal, "streaming unsupported", nil)
			return
		}

		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("Connection", "keep-alive")
		// Defeat reverse-proxy response buffering so events arrive promptly (ADR-0005).
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		sub := subscriberIdentity(r)
		ch, cancel := broker.Subscribe(sub)
		defer cancel()

		fmt.Fprint(w, ": connected\n\n")
		flusher.Flush()

		ctx := r.Context()
		recheck := time.NewTicker(eventsRecheckEvery)
		defer recheck.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-recheck.C:
				if !streamStillAuthorised(r, authSvc, accessSvc, sub) {
					return
				}
			case e, open := <-ch:
				if !open {
					return // Broker closed (server shutdown) or the subscription was revoked
				}
				data, err := json.Marshal(e.Data)
				if err != nil {
					continue
				}
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
				flusher.Flush()
			}
		}
	}
}

// streamStillAuthorised re-judges an open stream: the token it opened with must
// still authenticate, and the role and Library set it was scoped to must be what
// they resolve to now. Any failure to answer ends the stream (fail closed — the
// reconnect costs one request). Without the services (a narrow wiring) there is
// nothing to re-check.
func streamStillAuthorised(r *http.Request, authSvc *auth.Service, accessSvc *access.Service, sub events.Identity) bool {
	if authSvc == nil || accessSvc == nil {
		return true
	}
	ident, ok := identityFrom(r.Context())
	if !ok {
		return false
	}
	tid, err := authSvc.Authenticate(ident.Token)
	if err != nil {
		return false
	}
	scope, err := accessSvc.Resolve(tid.User.ID)
	if err != nil {
		return false
	}
	now := eventsIdentity(tid.User, tid.Device.ID, scope, true)
	return now.UserID == sub.UserID && now.IsAdmin == sub.IsAdmin && maps.Equal(now.Libraries, sub.Libraries)
}

// subscriberIdentity turns the request's authenticated identity into the
// events.Identity the Broker gates on. The accessible-Library set is resolved
// here, at subscribe time, from the caller's access Scope (the same per-User
// grants the catalog enforces) — seeded onto the request by the requireScope
// middleware on the /events route. A change after that ends the stream instead of
// re-scoping it (handleEvents), and the reconnect recomputes it.
//
// An Admin resolves to AllLibraries, so its set is left nil — the Broker's
// library-scoped match short-circuits on IsAdmin, so an Admin still receives
// every library-scoped event. A Member's set is exactly their granted Libraries
// (empty when they have no grants → no library-scoped events). The defensive
// branches (no identity, no scope) yield a non-Admin identity with no Libraries,
// matching only broadcast events — fail-closed rather than over-delivering.
func subscriberIdentity(r *http.Request) events.Identity {
	ident, ok := identityFrom(r.Context())
	if !ok {
		return events.Identity{}
	}
	scope, hasScope := scopeFrom(r.Context())
	return eventsIdentity(ident.User, ident.Device.ID, scope, hasScope)
}

// eventsIdentity is the one place a User, their Device and their resolved Scope
// become an events.Identity, so the subscribe-time snapshot and the periodic
// re-check cannot disagree about what the identity is.
func eventsIdentity(user store.User, deviceID string, scope access.Scope, hasScope bool) events.Identity {
	sub := events.Identity{
		UserID:   user.ID,
		DeviceID: deviceID,
		IsAdmin:  user.Role == "admin",
	}
	if hasScope && !scope.AllLibraries {
		set := make(map[string]struct{}, len(scope.LibraryIDs))
		for _, id := range scope.LibraryIDs {
			set[id] = struct{}{}
		}
		sub.Libraries = set
	}
	return sub
}

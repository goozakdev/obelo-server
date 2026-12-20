package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/auth"
	"github.com/goozakdev/obelo-server/internal/signin"
	"github.com/goozakdev/obelo-server/internal/store"
)

// Admin-scope user management (docs/api-contract.md). These handlers let an
// Admin create and manage Users beyond the first-Admin bootstrap. The wire
// User shape is the shared userJSON from auth_handlers.go (id/username/role);
// granted libraries and the Rating ceiling join it in a later slice.

// --- POST /users, GET /users -----------------------------------------------

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

// adminUserJSON is the GET /users entry: the shared userJSON plus the one thing
// the Admin roster needs that a login response has no business carrying — when
// this User's Devices were last seen.
//
// A SEPARATE shape from userJSON on purpose. userJSON is the User as every
// authentication response returns it (setup, login, device grant, link redeem),
// and none of those callers is asking about somebody's Devices. The Users list
// is Admin scope, and there it is the only way to tell a `remote` User that has
// redeemed its Invite from one that never has (ADR-0055 §4).
//
// LastSeenAt is omitted — never "" — when the User has no Device at all, so
// "never linked" is the absence of the field rather than a sentinel.
//
// NoWorkingSignInPath is true for a User with no Local password whose every
// Sign-in provider is disabled, gone or failing its re-checks (ADR-0063
// decision 9): their sessions are kept, and the Admin is told. Omitted when
// false.
type adminUserJSON struct {
	ID                  string `json:"id"`
	Username            string `json:"username"`
	Role                string `json:"role"`
	LastSeenAt          string `json:"lastSeenAt,omitempty"`
	NoWorkingSignInPath bool   `json:"noWorkingSignInPath,omitempty"`
}

type usersResponse struct {
	Users []adminUserJSON `json:"users"`
}

// handleUsersCollection dispatches the collection-level methods on "/users":
// POST creates a User, GET lists them.
func handleUsersCollection(deps Deps) http.HandlerFunc {
	svc := deps.Auth
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			handleCreateUser(svc)(w, r)
		case http.MethodGet:
			handleListUsers(svc, deps.SignInRecheck)(w, r)
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
				"method not allowed", nil)
		}
	}
}

func handleCreateUser(svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req createUserRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		user, err := svc.CreateUser(r.Context(), req.Username, req.Password, req.Role)
		switch {
		case errors.Is(err, auth.ErrInvalidUser):
			writeError(w, http.StatusBadRequest, codeBadRequest,
				auth.UsernameRule+"; role must be admin, member or remote; "+
					"a password is required for admin and member and must be omitted for remote", nil)
			return
		case errors.Is(err, auth.ErrUsernameTaken):
			writeError(w, http.StatusConflict, codeUsernameTaken, "username already taken", nil)
			return
		case writeKDFBusy(w, err):
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to create user", nil)
			return
		}
		writeJSON(w, http.StatusCreated, toUserJSON(user))
	}
}

func handleListUsers(svc *auth.Service, recheck *signin.Rechecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		users, err := svc.Users()
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to list users", nil)
			return
		}
		// Best-effort: a failure to read the Device last-seen leaves every entry
		// without one (the list renders "never linked") rather than failing the
		// whole roster over a decoration.
		seen, err := svc.LastDeviceSeen()
		if err != nil {
			seen = nil
		}
		// Best-effort for the same reason: a flag that cannot be worked out is
		// left off rather than failing the roster.
		stranded := map[string]bool{}
		if recheck != nil {
			if ids, err := recheck.NoWorkingSignInPath(users); err == nil {
				for _, id := range ids {
					stranded[id] = true
				}
			}
		}
		out := make([]adminUserJSON, 0, len(users))
		for _, u := range users {
			out = append(out, adminUserJSON{
				ID:                  u.ID,
				Username:            u.Username,
				Role:                u.Role,
				LastSeenAt:          formatTimestamp(seen[u.ID]),
				NoWorkingSignInPath: stranded[u.ID],
			})
		}
		writeJSON(w, http.StatusOK, usersResponse{Users: out})
	}
}

// --- GET/DELETE /users/{id}, PUT /users/{id}/password ----------------------

type setPasswordRequest struct {
	Password string `json:"password"`
}

// setLibraryAccessRequest is the body of PUT /users/{id}/libraryAccess: the full
// desired set of granted Library ids (replace-set, not a delta).
type setLibraryAccessRequest struct {
	LibraryIDs []string `json:"libraryIds"`
}

// setOnlineSourceAccessRequest is the body of PUT /users/{id}/onlineSourceAccess:
// the full desired set of granted Online source ids (replace-set, not a delta).
type setOnlineSourceAccessRequest struct {
	SourceIDs []string `json:"sourceIds"`
}

// removedOnlineSourcesResponse is the 200 body of PUT /users/{id}/ratingCeiling when
// setting the ceiling took Online source grants from the User: each source by id and
// name, so the Admin's confirmation can say which. With nothing removed the answer is
// the plain 204.
type removedOnlineSourcesResponse struct {
	Removed []onlineSourceRefJSON `json:"removedOnlineSources"`
}

type onlineSourceRefJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// setRatingCeilingRequest is the body of PUT /users/{id}/ratingCeiling: the
// canonical ceiling label, or null/"" to clear it (uncapped).
type setRatingCeilingRequest struct {
	Rating string `json:"rating"`
}

// setPlaybackCeilingRequest is the body of PUT /users/{id}/playbackCeiling: the
// User's WHOLE Playback ceiling (ADR-0054 §2), not a patch. Every omitted field
// decodes to its zero value and clears that dimension to uncapped, exactly as the
// libraryAccess PUT is a replace-set — so a caller always sends the ceiling it
// means and re-sending the same body is idempotent.
type setPlaybackCeilingRequest struct {
	// MaxResolution is a settable rung ("720p", "1080p", "2160p"); "" = uncapped.
	MaxResolution string `json:"maxResolution"`
	// MaxBitrate is bits/sec; 0 = uncapped.
	MaxBitrate int64 `json:"maxBitrate"`
	// MaxStreams is concurrent Playback sessions; 0 = uncapped.
	MaxStreams int `json:"maxStreams"`
}

// userDetailJSON is the GET /users/{id} shape: the User plus their granted
// Library ids, Rating ceiling and Playback ceiling. libraryIds is empty for an
// Admin (all-access by role); ratingCeiling is "" when uncapped — the client
// reads role to interpret an Admin's empty fields as "all Libraries, no cap".
// The three Playback-ceiling fields are zero when uncapped and always zero for an
// Admin (who may not carry one), and are carried here so the Edit-User dialog can
// render the current ceiling without a second endpoint.
type userDetailJSON struct {
	ID            string   `json:"id"`
	Username      string   `json:"username"`
	Role          string   `json:"role"`
	LibraryIDs    []string `json:"libraryIds"`
	RatingCeiling string   `json:"ratingCeiling"`
	MaxResolution string   `json:"maxResolution"`
	MaxBitrate    int64    `json:"maxBitrate"`
	MaxStreams    int      `json:"maxStreams"`
	// OnlineSourceIDs are the Online sources granted to a Member; empty for an Admin
	// (who sees every enabled source by role) and for a User holding a Rating ceiling.
	OnlineSourceIDs []string `json:"onlineSourceIds"`
}

// handleUserSubtree dispatches the single-User endpoints under "/users/":
//
//	GET    /users/{id}                → one User (with granted libraryIds)
//	DELETE /users/{id}                → delete a User (last-Admin guarded)
//	PUT    /users/{id}/password       → reset a User's password
//	PUT    /users/{id}/libraryAccess  → replace a Member's granted Libraries
//	PUT    /users/{id}/onlineSourceAccess → replace a Member's granted Online sources
//	PUT    /users/{id}/ratingCeiling  → set/clear a Member's Rating ceiling
//	PUT    /users/{id}/playbackCeiling → set/clear a Member's Playback ceiling
//	POST   /users/{id}/invite         → mint a one-time link invite (remote only)
//
// Method is gated here (not via requireMethod) because the {id} subtree serves
// more than one method, mirroring the /libraries single-resource dispatcher.
func handleUserSubtree(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/users/")

		if id, ok := strings.CutSuffix(rest, "/password"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPut, handleSetUserPassword(deps, id))(w, r)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/libraryAccess"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPut, handleSetLibraryAccess(deps, id))(w, r)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/onlineSourceAccess"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPut, handleSetOnlineSourceAccess(deps, id))(w, r)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/ratingCeiling"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPut, handleSetRatingCeiling(deps, id))(w, r)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/playbackCeiling"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPut, handleSetPlaybackCeiling(deps.Access, id))(w, r)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/invite"); ok {
			if id == "" || strings.Contains(id, "/") {
				writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
				return
			}
			requireMethod(http.MethodPost, handleMintLinkInvite(deps, id))(w, r)
			return
		}

		if rest == "" || strings.Contains(rest, "/") {
			writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
			return
		}
		switch r.Method {
		case http.MethodGet:
			handleGetUser(deps, rest)(w, r)
		case http.MethodDelete:
			handleDeleteUser(deps.Auth, rest)(w, r)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed,
				"method not allowed", nil)
		}
	}
}

func handleGetUser(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := deps.Auth.User(id)
		switch {
		case errors.Is(err, auth.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to get user", nil)
			return
		}
		grants, err := deps.Access.LibraryAccess(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to get user", nil)
			return
		}
		if grants == nil {
			grants = []string{}
		}
		ceiling, err := deps.Access.RatingCeiling(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to get user", nil)
			return
		}
		play, err := deps.Access.PlaybackCeiling(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to get user", nil)
			return
		}
		sources, err := deps.Access.OnlineSourceAccess(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to get user", nil)
			return
		}
		if sources == nil {
			sources = []string{}
		}
		writeJSON(w, http.StatusOK, userDetailJSON{
			ID:              user.ID,
			Username:        user.Username,
			Role:            user.Role,
			LibraryIDs:      grants,
			RatingCeiling:   ceiling,
			MaxResolution:   play.MaxResolution,
			MaxBitrate:      play.MaxBitrate,
			MaxStreams:      play.MaxStreams,
			OnlineSourceIDs: sources,
		})
	}
}

// handleSetPlaybackCeiling sets a non-Admin User's Playback ceiling (Admin
// scope): how their sessions may play, never what they may see. The body is the
// whole ceiling — an omitted dimension clears it — and the refusals mirror the
// Rating ceiling's: an Admin target is 422 ADMIN_CEILING, an unsettable
// resolution rung is 422 UNKNOWN_RESOLUTION, and a negative bitrate/stream count
// is a 400 (0 already means uncapped).
func handleSetPlaybackCeiling(svc *access.Service, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setPlaybackCeilingRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		err := svc.SetPlaybackCeiling(id, store.PlaybackCeiling{
			MaxResolution: req.MaxResolution,
			MaxBitrate:    req.MaxBitrate,
			MaxStreams:    req.MaxStreams,
		})
		switch {
		case errors.Is(err, access.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case errors.Is(err, access.ErrAdminCeiling):
			writeError(w, http.StatusUnprocessableEntity, codeAdminCeiling,
				"cannot set a playback ceiling on an admin (admins are uncapped)", nil)
			return
		case errors.Is(err, access.ErrUnknownResolution):
			writeError(w, http.StatusUnprocessableEntity, codeUnknownResolution,
				"maxResolution must be one of 720p, 1080p, 2160p (or omitted for no limit)", nil)
			return
		case errors.Is(err, access.ErrInvalidCeiling):
			writeError(w, http.StatusBadRequest, codeBadRequest,
				"maxBitrate and maxStreams must not be negative (0 means no limit)", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to set playback ceiling", nil)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleSetRatingCeiling sets or clears a Member's Rating ceiling (Admin scope).
// rating "" (or null) clears it; an unknown label or an Admin target is rejected.
// Setting one removes the User's Online source grants and ends their live sessions
// on those sources (ADR-0068 Q17, Q19); the 200 body names each source removed, and a
// ceiling that removed none is the plain 204.
func handleSetRatingCeiling(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setRatingCeilingRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		removed, err := deps.Access.SetRatingCeilingRemovingSources(id, req.Rating)
		switch {
		case errors.Is(err, access.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case errors.Is(err, access.ErrAdminCeiling):
			writeError(w, http.StatusUnprocessableEntity, codeAdminCeiling,
				"cannot set a rating ceiling on an admin (admins see all)", nil)
			return
		case errors.Is(err, access.ErrUnknownRating):
			writeError(w, http.StatusUnprocessableEntity, codeUnknownRating,
				"unknown rating label", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to set rating ceiling", nil)
			return
		}
		if deps.Online != nil {
			deps.Online.Revalidate(id)
		}
		revalidateLive(deps, id)
		if len(removed) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		names := map[string]string{}
		if deps.Online != nil {
			for _, s := range deps.Online.Sources() {
				names[s.ID] = s.Name
			}
		}
		out := removedOnlineSourcesResponse{Removed: make([]onlineSourceRefJSON, 0, len(removed))}
		for _, sid := range removed {
			name := names[sid]
			if name == "" {
				name = sid // switched off or uninstalled since: the id is all there is
			}
			out.Removed = append(out.Removed, onlineSourceRefJSON{ID: sid, Name: name})
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// handleSetOnlineSourceAccess replaces a Member's granted Online sources (Admin
// scope), as handleSetLibraryAccess does for Libraries. A User holding a Rating
// ceiling, an Admin, a linked Server and an id that is not an enabled source are each
// refused with the prior set unchanged; a grant taken away ends that User's live
// sessions on the source (Q19).
func handleSetOnlineSourceAccess(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setOnlineSourceAccessRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		enabled := map[string]bool{}
		if deps.Online != nil {
			for _, s := range deps.Online.Sources() {
				enabled[s.ID] = true
			}
		}
		err := deps.Access.SetOnlineSourceAccess(id, req.SourceIDs, func(sid string) bool { return enabled[sid] })
		switch {
		case errors.Is(err, access.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case errors.Is(err, access.ErrAdminSourceGrant):
			writeError(w, http.StatusUnprocessableEntity, codeAdminGrant,
				"cannot grant online sources to an admin (admins see every enabled source)", nil)
			return
		case errors.Is(err, access.ErrRemoteSourceGrant):
			writeError(w, http.StatusUnprocessableEntity, codeRemoteGrant,
				"online sources are never shared with a linked server", nil)
			return
		case errors.Is(err, access.ErrRatingCappedSourceGrant):
			writeError(w, http.StatusUnprocessableEntity, codeRatingCeilingSet,
				"this user has a rating ceiling, and a source's items carry no ratings to apply it to, so it can't be granted", nil)
			return
		case errors.Is(err, access.ErrUnknownSource):
			writeError(w, http.StatusUnprocessableEntity, codeUnknownSource,
				"grant set names an online source that is not enabled", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to set online source access", nil)
			return
		}
		if deps.Online != nil {
			deps.Online.Revalidate(id)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleSetLibraryAccess replaces a Member's granted Library set (Admin scope).
// The body carries the FULL desired set; granting to an Admin, naming a linked
// Library for a `remote` User, or naming an unknown Library is rejected, leaving
// any prior set unchanged.
func handleSetLibraryAccess(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setLibraryAccessRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		err := deps.Access.SetLibraryAccess(id, req.LibraryIDs)
		switch {
		case errors.Is(err, access.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case errors.Is(err, access.ErrAdminGrant):
			writeError(w, http.StatusUnprocessableEntity, codeAdminGrant,
				"cannot grant libraries to an admin (admins see all)", nil)
			return
		case errors.Is(err, access.ErrLinkedGrant):
			writeError(w, http.StatusUnprocessableEntity, codeLinkedGrant,
				"libraries provided by another server can't be shared onward", nil)
			return
		case errors.Is(err, access.ErrUnknownLibrary):
			writeError(w, http.StatusUnprocessableEntity, codeUnknownLibrary,
				"grant set names a library that does not exist", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to set library access", nil)
			return
		}
		revalidateLive(deps, id)
		w.WriteHeader(http.StatusNoContent)
	}
}

// revalidateLive re-judges what is live for a User whose access just moved: their
// Playback sessions on Titles they can no longer see end (their stream tokens are
// revoked with them), and their open /events streams end so the reconnect is
// authenticated and scoped afresh. Online source sessions are revalidated by the
// callers that can change them.
func revalidateLive(deps Deps, userID string) {
	if deps.Playback != nil {
		deps.Playback.Revalidate(userID)
	}
	if deps.Events != nil {
		deps.Events.CloseUser(userID)
	}
}

func handleDeleteUser(svc *auth.Service, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		err := svc.DeleteUser(id)
		switch {
		case errors.Is(err, auth.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case errors.Is(err, auth.ErrLastLocalPasswordAdmin):
			writeError(w, http.StatusConflict, codeLastAdmin,
				"cannot delete the last admin with a local password", nil)
			return
		case errors.Is(err, auth.ErrLastAdmin):
			writeError(w, http.StatusConflict, codeLastAdmin,
				"cannot delete the last admin", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to delete user", nil)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func handleSetUserPassword(deps Deps, id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setPasswordRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		err := deps.Auth.SetPassword(r.Context(), id, req.Password)
		switch {
		case errors.Is(err, auth.ErrInvalidUser):
			writeError(w, http.StatusBadRequest, codeBadRequest, "password is required", nil)
			return
		case errors.Is(err, auth.ErrUserNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "user not found", nil)
			return
		case writeKDFBusy(w, err):
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal,
				"failed to set password", nil)
			return
		}
		// A reset is how a lost or stolen credential is cut off: what the old one
		// opened must not keep running. (Revoking the sessions themselves is
		// SetPassword's business; the open streams and live playback are the API's.)
		if deps.Playback != nil {
			deps.Playback.EndUser(id)
		}
		if deps.Online != nil {
			deps.Online.EndUser(id)
		}
		if deps.Events != nil {
			deps.Events.CloseUser(id)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

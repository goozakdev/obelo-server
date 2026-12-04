package api

import (
	"errors"
	"net/http"

	"github.com/goozakdev/obelo-server/internal/auth"
)

// POST /me/password: the caller changes their own Local password.
//
//	{ "currentPassword", "newPassword" } → 204
//
// The current password is the proof (auth.CheckReauth, limited like an attach's),
// so a stolen session alone cannot change it. Every OTHER session the User holds
// ends; the one asking stays. Only a User who already has a Local password may
// (409 NO_LOCAL_PASSWORD otherwise), and never a `remote` User (403).

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

func handleChangeOwnPassword(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		var req changePasswordRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		// Stream tokens carry only a session id, so the caller Device's playback
		// (which must not stop) is found through the Playback sessions it owns.
		var keep []string
		if deps.Playback != nil {
			keep = deps.Playback.Sessions().SessionIDsForDevice(id.User.ID, id.Device.ID)
		}
		err := deps.Auth.ChangeOwnPassword(r.Context(), id.User.ID, id.Token, keep,
			req.CurrentPassword, req.NewPassword, clientIP(r))
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case writeProofError(w, err):
		case errors.Is(err, auth.ErrForbidden):
			writeError(w, http.StatusForbidden, codeForbidden, "this account cannot change a password", nil)
		case errors.Is(err, auth.ErrNoLocalPassword):
			writeError(w, http.StatusConflict, codeNoLocalPassword,
				"this account has no password of its own to change", nil)
		case errors.Is(err, auth.ErrInvalidUser):
			writeError(w, http.StatusBadRequest, codeBadRequest, "a new password is required", nil)
		default:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to change password", nil)
		}
	}
}

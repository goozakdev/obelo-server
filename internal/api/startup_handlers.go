package api

import (
	"errors"
	"net/http"

	"github.com/goozakdev/obelo-server/internal/playback"
)

// Startup status (ADR-0073). One polled GET leaf on the session subtree, owner-only
// like markers, answering how far a session's ffmpeg is from having something
// playable so a player can show a status and progress bar instead of a blank screen:
//
//	GET /sessions/{id}/startup → { "state", "progress", "encodedSeconds", "targetSeconds", "speed" }
//
// state is pending | starting | encoding | ready | failed; progress is 0..1. A
// direct-play session is ready. The read never launches ffmpeg. A reaped, ended or
// foreign session is the same 404 as /markers. Bearer or media cookie, since a
// browser player polls it beside its hls.js requests.

type sessionStartupResponse struct {
	State          string  `json:"state"`
	Progress       float64 `json:"progress"`
	EncodedSeconds float64 `json:"encodedSeconds"`
	TargetSeconds  float64 `json:"targetSeconds"`
	Speed          float64 `json:"speed"`
}

func handleSessionStartup(svc *playback.Service, sessionID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := identityFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, codeUnauthorized, "not authenticated", nil)
			return
		}
		st, err := svc.StartupStatus(id.User.ID, sessionID)
		switch {
		case errors.Is(err, playback.ErrSessionNotFound):
			writeError(w, http.StatusNotFound, codeNotFound, "session not found", nil)
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, codeInternal, "failed to read startup status", nil)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, sessionStartupResponse{
			State: st.State, Progress: st.Progress, EncodedSeconds: st.EncodedSeconds,
			TargetSeconds: st.TargetSeconds, Speed: st.Speed,
		})
	}
}

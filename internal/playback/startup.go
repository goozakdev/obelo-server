package playback

import (
	"fmt"
	"math"
	"os"

	"github.com/goozakdev/obelo-server/internal/transcode"
)

// Startup states (ADR-0073). A client polls GET /sessions/{id}/startup from
// negotiate until its first frame, to show a status and progress bar instead of a
// blank screen while a transcode warms up.
const (
	StartupPending  = "pending"  // runtime exists, ffmpeg not launched yet
	StartupStarting = "starting" // launched, no progress lines yet
	StartupEncoding = "encoding" // progress lines arriving
	StartupReady    = "ready"    // the first segments from the start index exist
	StartupFailed   = "failed"   // the job exited abnormally before ready
)

// startupSegments is how many segments from the current start index must exist
// before a session is ready: at 4s segments, the first 8s of media.
const startupSegments = 2

// StartupStatus is one reading of how far a session's ffmpeg job is from having
// something playable. Progress is EncodedSeconds past the job's start ÷
// TargetSeconds, clamped to 0..1; Speed is 0 when unknown.
type StartupStatus struct {
	State          string
	Progress       float64
	EncodedSeconds float64
	TargetSeconds  float64
	Speed          float64
}

// StartupStatus reports the startup state of a session the user owns. A session
// with no HLS runtime (direct play) is ready. It only READS: it never creates a
// runtime and never launches ffmpeg. Unknown and foreign sessions are
// ErrSessionNotFound, like every other session read.
func (s *Service) StartupStatus(userID, sessionID string) (StartupStatus, error) {
	sess, ok := s.sessions.Get(sessionID)
	if !ok || sess.UserID != userID {
		return StartupStatus{}, ErrSessionNotFound
	}
	rt, ok := s.sessions.remuxRuntimeFor(sessionID)
	if !ok {
		return StartupStatus{State: StartupReady, Progress: 1}, nil
	}
	return rt.startupStatus(), nil
}

// startupStatus computes the status from the runtime's current job and the files
// in its scratch dir. A realign relaunch replaces the job and start index, so it
// naturally reads as starting again with new targets.
func (rt *hlsRuntime) startupStatus() StartupStatus {
	rt.mu.Lock()
	job := rt.job
	exited := rt.jobExited
	exitErr := rt.jobExitErr
	launching := rt.launching
	start := rt.startNumber
	rt.mu.Unlock()

	need, target := rt.startupTarget(start)
	ownPlaylist := !rt.synthesizesPlaylist()
	var ready bool
	if ownPlaylist {
		// The client waits on ffmpeg's own playlist, whatever segment names it uses.
		ready = fileNonEmpty(rt.playlistPath())
	} else {
		ready = rt.startupFilesExist(start, need, exited)
	}
	// A clean exit of a job we still hold means ffmpeg finished (a short clip, a
	// remux that wrote one segment): everything it will ever produce is on disk. With
	// no job it was killed (a realign) and nothing replaced it, so it proves nothing.
	if need == 0 || ready || (job != nil && exited && exitErr == nil) {
		return StartupStatus{State: StartupReady, Progress: 1, EncodedSeconds: target, TargetSeconds: target}
	}
	st := StartupStatus{State: StartupPending, TargetSeconds: target}
	if job == nil {
		// Killed and never replaced (the realign relaunch failed): nothing is running.
		// While the initial launch is in progress a fallback may still start one.
		if exited && !launching {
			st.State = StartupFailed
		}
		return st
	}
	st.State = StartupStarting
	if exited { // a clean exit returned ready above
		if !launching { // the HW job died; the CPU fallback may be about to launch
			st.State = StartupFailed
		}
		return st
	}
	if pj, ok := job.(transcode.ProgressJob); ok {
		if p := pj.Progress(); p.Seen {
			st.State = StartupEncoding
			st.EncodedSeconds = p.OutTime.Seconds()
			st.Speed = p.Speed
			st.Progress = progressFraction(st.EncodedSeconds, target)
			if ownPlaylist && st.Progress > 0.99 {
				st.Progress = 0.99 // a full bar is reserved for ready
			}
		}
	}
	return st
}

func progressFraction(encoded, target float64) float64 {
	if target <= 0 {
		return 0
	}
	return math.Max(0, math.Min(1, encoded/target))
}

// startupTarget returns how many segments from start gate readiness (fewer than
// startupSegments near the end of the file; 0 when none remain) and the media
// seconds they span.
func (rt *hlsRuntime) startupTarget(start int) (need int, seconds float64) {
	total := rt.segmentCount
	if len(rt.boundaries) > 1 {
		total = len(rt.boundaries) - 1
	}
	need = startupSegments
	if total > 0 {
		if r := total - start; r < need {
			need = r
		}
		if need <= 0 {
			return 0, 0
		}
	}
	if len(rt.boundaries) > start+need {
		return need, rt.boundaries[start+need] - rt.boundaries[start]
	}
	seconds = float64(need * rt.segmentSeconds)
	if total > 0 && start+need == total && rt.tailSeconds > 0 && rt.tailSeconds < float64(rt.segmentSeconds) {
		seconds -= float64(rt.segmentSeconds) - rt.tailSeconds
	}
	return need, seconds
}

// startupFilesExist reports whether the `need` segments from start (and the fMP4
// init segment, when there is one) are on disk and non-empty. A runtime whose
// muxer writes in place also needs the successor, unless the job is done — the
// same rule that gates serving the segment.
func (rt *hlsRuntime) startupFilesExist(start, need int, exited bool) bool {
	nameFmt := rt.segNameFmt
	if nameFmt == "" {
		nameFmt = segmentNameFmt
	}
	last := start + need - 1
	if rt.gateSequential && !exited {
		last++
	}
	if rt.initSegment != "" && !fileNonEmpty(rt.segmentPath(rt.initSegment)) {
		return false
	}
	for i := start; i <= last; i++ {
		if !fileNonEmpty(rt.segmentPath(fmt.Sprintf(nameFmt, i))) {
			return false
		}
	}
	return true
}

func fileNonEmpty(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Size() > 0
}

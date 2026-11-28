package transcode

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// Progress is what ffmpeg's `-progress` stream has said so far about one job.
// OutTime is how much OUTPUT media time the job has produced (relative to the job's
// own seek start); Seen is false until the first valid out_time line arrives, so
// "launched but silent" is distinguishable from "encoded 0s". Speed is the encode
// speed as a multiple of realtime, 0 when ffmpeg has not reported one.
type Progress struct {
	OutTime time.Duration
	Speed   float64
	Seen    bool
}

// ProgressJob is a Job that reports live -progress output. Runners that cannot
// (test fakes) simply do not implement it, and a startup status then stays "starting".
type ProgressJob interface {
	Job
	Progress() Progress
}

// progressArgs asks ffmpeg for machine-readable progress on stdout (which no
// builder uses: every output is a file) and silences the human stats line on stderr.
var progressArgs = []string{"-progress", "pipe:1", "-nostats"}

// progressParser is an io.Writer fed ffmpeg's `-progress` key=value lines. It
// tolerates writes split anywhere, "N/A" values, and unknown keys. Safe for
// concurrent Write/Snapshot.
type progressParser struct {
	mu      sync.Mutex
	partial string
	p       Progress
}

func (pp *progressParser) Write(b []byte) (int, error) {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	pp.partial += string(b)
	for {
		i := strings.IndexByte(pp.partial, '\n')
		if i < 0 {
			break
		}
		pp.line(strings.TrimSpace(pp.partial[:i]))
		pp.partial = pp.partial[i+1:]
	}
	// A pathological newline-free stream must not grow without bound.
	if len(pp.partial) > 4096 {
		pp.partial = ""
	}
	return len(b), nil
}

func (pp *progressParser) line(l string) {
	k, v, ok := strings.Cut(l, "=")
	if !ok {
		return
	}
	switch k {
	case "out_time_us", "out_time_ms": // both are microseconds in ffmpeg's output
		if us, err := strconv.ParseInt(v, 10, 64); err == nil && us >= 0 {
			pp.p.OutTime = time.Duration(us) * time.Microsecond
			pp.p.Seen = true
		}
	case "speed":
		if f, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "x"), 64); err == nil && f >= 0 {
			pp.p.Speed = f
		}
	}
}

func (pp *progressParser) Snapshot() Progress {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return pp.p
}

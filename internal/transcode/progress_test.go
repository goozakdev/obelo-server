package transcode

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestProgressParserReadsOutTimeAndSpeed(t *testing.T) {
	var pp progressParser
	if pp.Snapshot().Seen {
		t.Fatal("fresh parser must not report Seen")
	}
	// N/A values (ffmpeg's first block) are ignored; writes split mid-line are joined.
	pp.Write([]byte("frame=0\nout_time_us=N/A\nspeed=N/A\nprogress=continue\n"))
	if pp.Snapshot().Seen {
		t.Fatal("N/A out_time must not count as progress")
	}
	pp.Write([]byte("out_time_us=2500"))
	pp.Write([]byte("000\nspeed= 1.75x\nprogress=continue\n"))
	got := pp.Snapshot()
	if !got.Seen || got.OutTime != 2500*time.Millisecond || got.Speed != 1.75 {
		t.Fatalf("snapshot = %+v, want 2.5s at 1.75x", got)
	}
	// out_time_ms is microseconds too (ffmpeg's historical misnomer).
	var ms progressParser
	ms.Write([]byte("out_time_ms=1500000\nprogress=continue\n"))
	if g := ms.Snapshot(); !g.Seen || g.OutTime != 1500*time.Millisecond {
		t.Fatalf("out_time_ms snapshot = %+v, want 1.5s", g)
	}
	// A negative out_time (ffmpeg before the first frame) is not progress.
	pp.Write([]byte("out_time_us=-9223372036854775807\n"))
	if pp.Snapshot().OutTime != 2500*time.Millisecond {
		t.Fatalf("negative out_time overwrote progress: %+v", pp.Snapshot())
	}
}

// TestFFmpegJobReportsLiveProgress runs the real binary: -progress must reach the
// parser while the stderr tail keeps working.
func TestFFmpegJobReportsLiveProgress(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	out := filepath.Join(t.TempDir(), "out.mkv")
	job, err := FFmpeg{}.Start(context.Background(), []string{
		"-f", "lavfi", "-i", "testsrc=duration=3:size=64x64:rate=25", "-y", out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := job.Wait(); err != nil {
		t.Fatal(err)
	}
	p := job.(ProgressJob).Progress()
	if !p.Seen || p.OutTime < 2*time.Second || p.OutTime > 4*time.Second {
		t.Fatalf("progress = %+v, want ~3s of out_time", p)
	}
	if job.(StderrJob).Stderr() == "" {
		t.Error("stderr tail is empty; ffmpeg's banner should still land there")
	}
}

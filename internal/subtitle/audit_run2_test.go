package subtitle_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/subtitle"
)

// TestToWebVTTLinearCueTagScaling verifies Finding #4:
// a 1 MiB cue line of repeated "<v." converts linearly in well under a second.
func TestToWebVTTLinearCueTagScaling(t *testing.T) {
	payload := "1\n00:00:01,000 --> 00:00:02,000\n" + strings.Repeat("<v.", 350_000) + "\n"
	start := time.Now()
	out, err := subtitle.ToWebVTT([]byte(payload), "srt")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ToWebVTT: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("empty WebVTT output")
	}
	if elapsed > time.Second {
		t.Fatalf("1 MiB <v. cue took %v, expected < 1s", elapsed)
	}
}

// TestToWebVTTContextCancellation verifies cancelled contexts stop conversion.
func TestToWebVTTContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := subtitle.ToWebVTTContext(ctx, []byte("1\n00:00:01,000 --> 00:00:02,000\nhello\n"), "srt")
	if err == nil {
		t.Fatal("expected context cancellation error, got nil")
	}
}

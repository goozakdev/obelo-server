package transcode

import (
	"strings"
	"testing"
)

func TestMultiPartTranscodeArgsFiltergraph(t *testing.T) {
	parts := []PartInput{
		{Path: "/media/Movie - part1.mkv", DurationSeconds: 600, VideoStreamIndex: 0, AudioStreamIndex: 0},
		{Path: "/media/Movie - part2.mkv", DurationSeconds: 600, VideoStreamIndex: 1, AudioStreamIndex: 0},
	}

	t.Run("muxed video and audio with target canvas", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{Copy: true, MaxHeight: 720, TargetWidth: 1280, MaxBitrate: 3_000_000},
			Audio:     AudioPlan{Copy: true, SourceChannels: 2},
			HasAudio:  true,
			Accel:     AccelVideoToolbox,
		})
		joined := strings.Join(args, " ")

		if strings.Contains(joined, "-f concat") {
			t.Fatalf("multi-part filtergraph must not use concat demuxer: %s", joined)
		}
		if strings.Contains(joined, "-hwaccel") || strings.Contains(joined, "videotoolbox") {
			t.Errorf("multi-part filtergraph must pin to CPU backend (no hwaccel): %s", joined)
		}
		if !hasPair(args, "-i", "/media/Movie - part1.mkv") || !hasPair(args, "-i", "/media/Movie - part2.mkv") {
			t.Errorf("missing per-part -i inputs: %v", args)
		}
		fc := valueOf(args, "-filter_complex")
		if fc == "" {
			t.Fatalf("missing -filter_complex: %v", args)
		}
		for _, want := range []string{
			"[0:v:0]scale=1280:720:force_original_aspect_ratio=decrease,pad=1280:720:(ow-iw)/2:(oh-ih)/2,setsar=1,format=yuv420p,setpts=PTS-STARTPTS[v0]",
			"[0:a:0]aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS[a0]",
			"[1:v:1]scale=1280:720:force_original_aspect_ratio=decrease,pad=1280:720:(ow-iw)/2:(oh-ih)/2,setsar=1,format=yuv420p,setpts=PTS-STARTPTS[v1]",
			"[1:a:0]aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS[a1]",
			"[v0][a0][v1][a1]concat=n=2:v=1:a=1[v][a]",
		} {
			if !strings.Contains(fc, want) {
				t.Errorf("filter_complex missing %q:\n  %s", want, fc)
			}
		}
		if !hasPair(args, "-map", "[v]") || !hasPair(args, "-map", "[a]") {
			t.Errorf("expected -map [v] and -map [a]: %v", args)
		}
		if !hasPair(args, "-c:v", "libx264") || !hasPair(args, "-c:a", "aac") {
			t.Errorf("multi-part filtergraph must always encode video (libx264) and audio (aac): %v", args)
		}
		if hasFlag(args, "-vf") || hasFlag(args, "-af") {
			t.Errorf("must not combine -vf/-af with -filter_complex: %v", args)
		}
		if !Reencodes(args) {
			t.Errorf("Reencodes(args) = false, want true")
		}
	})

	t.Run("unknown target width falls back to scale=-2:H", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 480},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
		})
		fc := valueOf(args, "-filter_complex")
		if !strings.Contains(fc, "scale=-2:480,setsar=1,format=yuv420p,setpts=PTS-STARTPTS") {
			t.Errorf("unexpected video filter when TargetWidth==0: %s", fc)
		}
	})

	t.Run("video only demuxed variant", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 720, TargetWidth: 1280},
			HasAudio:  true,
			VideoOnly: true,
		})
		fc := valueOf(args, "-filter_complex")
		if !strings.Contains(fc, "[v0][v1]concat=n=2:v=1:a=0[v]") {
			t.Errorf("expected video-only concat: %s", fc)
		}
		if !hasFlag(args, "-an") || hasPair(args, "-map", "[a]") {
			t.Errorf("expected -an and no audio map: %v", args)
		}
	})

	t.Run("audio only multi-part", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Audio:     AudioPlan{SourceChannels: 2, MaxBitrate: 128_000},
			AudioOnly: true,
			HasAudio:  true,
		})
		fc := valueOf(args, "-filter_complex")
		if !strings.Contains(fc, "[a0][a1]concat=n=2:v=0:a=1[a]") {
			t.Errorf("expected audio-only concat: %s", fc)
		}
		if !hasFlag(args, "-vn") || !hasPair(args, "-map", "[a]") || !hasPair(args, "-b:a", "128000") {
			t.Errorf("unexpected audio-only flags: %v", args)
		}
	})

	t.Run("mixed audio and silent part synthesizes silence", func(t *testing.T) {
		mixed := []PartInput{
			{Path: "/media/p1.mkv", DurationSeconds: 6, VideoStreamIndex: 0, AudioStreamIndex: 0},
			{Path: "/media/p2.mkv", DurationSeconds: 4, VideoStreamIndex: 0, AudioStreamIndex: -1},
		}
		args := TranscodeArgs(TranscodeJob{
			Parts:     mixed,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 360, TargetWidth: 640},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
		})
		fc := valueOf(args, "-filter_complex")
		if !strings.Contains(fc, "anullsrc=channel_layout=stereo:sample_rate=48000") || !strings.Contains(fc, "atrim=duration=4.000") {
			t.Errorf("expected silence synthesis for silent part: %s", fc)
		}
	})

	t.Run("sidecar burn overlays onto concatenated video", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 720, TargetWidth: 1280},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
			Burn:      &BurnSubtitle{SidecarPath: "/media/Movie.sup", StreamIndex: -1},
		})
		if !hasPair(args, "-i", "/media/Movie.sup") {
			t.Errorf("missing sidecar input: %v", args)
		}
		fc := valueOf(args, "-filter_complex")
		if !strings.Contains(fc, "concat=n=2:v=1:a=1[vcat][a];[vcat][2:s]overlay[v]") {
			t.Errorf("unexpected burn filtergraph: %s", fc)
		}
	})
}

func TestMultiPartTranscodeArgsSeekAcrossParts(t *testing.T) {
	parts := []PartInput{
		{Path: "/media/p1.mkv", DurationSeconds: 6, VideoStreamIndex: 0, AudioStreamIndex: 0},
		{Path: "/media/p2.mkv", DurationSeconds: 6, VideoStreamIndex: 1, AudioStreamIndex: 0},
		{Path: "/media/p3.mkv", DurationSeconds: 6, VideoStreamIndex: 0, AudioStreamIndex: 0},
	}

	t.Run("seek inside part 1", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 360, TargetWidth: 640},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
			Seek:      SeekOffset{StartNumber: 1, StartSeconds: 4},
		})
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "-ss 4 -i /media/p1.mkv -i /media/p2.mkv -i /media/p3.mkv") {
			t.Errorf("unexpected seek input args: %s", joined)
		}
		if !hasPair(args, "-output_ts_offset", "4") || !hasPair(args, "-start_number", "1") {
			t.Errorf("missing output_ts_offset/start_number: %v", args)
		}
		if fc := valueOf(args, "-filter_complex"); !strings.Contains(fc, "concat=n=3:v=1:a=1[v][a]") {
			t.Errorf("expected concat=n=3: %s", fc)
		}
	})

	t.Run("seek at exact boundary skips part 1 with no -ss 0", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 360, TargetWidth: 640},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
			Seek:      SeekOffset{StartNumber: 2, StartSeconds: 6},
		})
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "p1.mkv") {
			t.Errorf("part 1 should be skipped when seeking to 6s: %s", joined)
		}
		if strings.Contains(joined, "-ss ") {
			t.Errorf("boundary seek should not emit -ss 0: %s", joined)
		}
		if !strings.Contains(joined, "-i /media/p2.mkv -i /media/p3.mkv") {
			t.Errorf("expected p2 and p3 inputs: %s", joined)
		}
		if fc := valueOf(args, "-filter_complex"); !strings.Contains(fc, "[0:v:1]") || !strings.Contains(fc, "concat=n=2:v=1:a=1[v][a]") {
			t.Errorf("expected part 2 mapped as input 0 with video index 1: %s", fc)
		}
	})

	t.Run("seek into last part uses single active part without concat node", func(t *testing.T) {
		args := TranscodeArgs(TranscodeJob{
			Parts:     parts,
			OutputDir: "/scratch/s1",
			Video:     VideoPlan{MaxHeight: 360, TargetWidth: 640},
			Audio:     AudioPlan{SourceChannels: 2},
			HasAudio:  true,
			Seek:      SeekOffset{StartNumber: 4, StartSeconds: 16},
		})
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "p1.mkv") || strings.Contains(joined, "p2.mkv") {
			t.Errorf("parts 1 and 2 should be skipped at 16s: %s", joined)
		}
		if !strings.Contains(joined, "-ss 4 -i /media/p3.mkv") {
			t.Errorf("expected -ss 4 -i /media/p3.mkv: %s", joined)
		}
		fc := valueOf(args, "-filter_complex")
		if strings.Contains(fc, "concat=") {
			t.Errorf("single active part should omit concat filter node: %s", fc)
		}
		if !strings.Contains(fc, "[v]") || !strings.Contains(fc, "[a]") {
			t.Errorf("single active part should label normalized outputs [v] and [a]: %s", fc)
		}
		if !hasPair(args, "-output_ts_offset", "16") || !hasPair(args, "-start_number", "4") {
			t.Errorf("missing output_ts_offset/start_number: %v", args)
		}
	})
}

func TestMultiPartAudioRenditionArgs(t *testing.T) {
	parts := []PartInput{
		{Path: "/media/p1.mkv", DurationSeconds: 6, VideoStreamIndex: -1, AudioStreamIndex: 1},
		{Path: "/media/p2.mkv", DurationSeconds: 6, VideoStreamIndex: -1, AudioStreamIndex: 0},
	}
	args := AudioRenditionArgs(AudioRenditionJob{
		Parts:          parts,
		OutputDir:      "/scratch/s1",
		Copy:           true, // must be ignored when joining through filtergraph
		SourceChannels: 6,
		MaxChannels:    2,
		PlaylistName:   "audio_a1.m3u8",
		SegmentPattern: "audio_a1_%03d.ts",
	})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "-f concat") {
		t.Fatalf("audio rendition filtergraph must not use concat demuxer: %s", joined)
	}
	if !hasPair(args, "-c:a", "aac") || hasPair(args, "-c:a", "copy") {
		t.Errorf("multi-part audio rendition must encode to AAC: %v", args)
	}
	if !hasFlag(args, "-vn") || !hasPair(args, "-map", "[a]") || !hasPair(args, "-ac", "2") {
		t.Errorf("unexpected audio rendition flags: %v", args)
	}
	fc := valueOf(args, "-filter_complex")
	for _, want := range []string{
		"[0:a:1]aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS[a0]",
		"[1:a:0]aformat=sample_fmts=fltp:sample_rates=48000:channel_layouts=stereo,asetpts=PTS-STARTPTS[a1]",
		"[a0][a1]concat=n=2:v=0:a=1[a]",
	} {
		if !strings.Contains(fc, want) {
			t.Errorf("audio rendition filter_complex missing %q:\n  %s", want, fc)
		}
	}
}

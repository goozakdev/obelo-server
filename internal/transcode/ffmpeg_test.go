package transcode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestRemuxArgsCopiesIntoHLS asserts the PURE remux command builder: it must use
// `-c copy` (the direct-stream contract — no re-encode) and emit HLS into the
// session scratch dir. The whole tier hinges on these flags, so they are pinned
// here without ever spawning ffmpeg.
func TestRemuxArgsCopiesIntoHLS(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath: "/movies/Blade Runner (1982).mkv",
		OutputDir:  "/data/transcode/sess-1",
	})
	joined := strings.Join(args, " ")

	// The input File is passed with -i.
	if !hasPair(args, "-i", "/movies/Blade Runner (1982).mkv") {
		t.Errorf("missing -i <source>; args: %v", args)
	}
	// -c copy is the load-bearing assertion: a remux NEVER re-encodes.
	if !hasPair(args, "-c", "copy") {
		t.Errorf("missing -c copy (remux must copy, not re-encode); args: %v", args)
	}
	// HLS output format + segmenting.
	if !hasPair(args, "-f", "hls") {
		t.Errorf("missing -f hls; args: %v", args)
	}
	if !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("missing -hls_playlist_type vod; args: %v", args)
	}
	if !hasPair(args, "-hls_time", "4") {
		t.Errorf("missing -hls_time %d; args: %v", SegmentSeconds, args)
	}
	// Segments and playlist are written INTO the session scratch dir.
	if !hasPair(args, "-hls_segment_filename", "/data/transcode/sess-1/"+SegmentPattern) {
		t.Errorf("hls_segment_filename not under scratch dir; args: %v", args)
	}
	if last := args[len(args)-1]; last != "/data/transcode/sess-1/"+PlaylistName {
		t.Errorf("output playlist = %q, want scratch/%s", last, PlaylistName)
	}
	// Defensive: a remux must not carry any encoder/scale flags (slice 2 territory).
	for _, bad := range []string{"libx264", "-vf", "scale=", "-b:v"} {
		if strings.Contains(joined, bad) {
			t.Errorf("remux args unexpectedly contain %q (should be copy-only); args: %v", bad, args)
		}
	}
}

// fakeRunner is the test seam standing in for FFmpeg: it records the args it was
// asked to run and returns a Job that does nothing, so a unit test can assert the
// command without a real process.
type fakeRunner struct {
	gotArgs []string
	started int
}

func (f *fakeRunner) Start(_ context.Context, args []string) (Job, error) {
	f.gotArgs = args
	f.started++
	return fakeJob{}, nil
}

type fakeJob struct{}

func (fakeJob) Wait() error { return nil }
func (fakeJob) Kill() error { return nil }

// TestRunnerSeamReceivesRemuxArgs confirms the Runner interface is the seam: a
// fake Runner receives exactly the args RemuxArgs produced, so higher layers can
// drive the remux without ffmpeg.
func TestRunnerSeamReceivesRemuxArgs(t *testing.T) {
	var r fakeRunner
	want := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/scratch/s"})
	if _, err := r.Start(context.Background(), want); err != nil {
		t.Fatalf("fake Start: %v", err)
	}
	if r.started != 1 {
		t.Fatalf("started = %d, want 1", r.started)
	}
	if strings.Join(r.gotArgs, " ") != strings.Join(want, " ") {
		t.Errorf("runner got %v, want %v", r.gotArgs, want)
	}
}

// hasPair reports whether args contains flag immediately followed by value.
func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// hasFlag reports whether args contains a bare flag.
func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// valueOf returns the value immediately following flag (or "" if absent).
func valueOf(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// --- TranscodeArgs (slice 2) ---

// TestTranscodeArgsReEncodesVideoAndAudio is the core transcode-tier assertion:
// with both tracks re-encoded, the builder emits libx264 video (scaled to the
// max height, capped to the bitrate) + AAC audio (downmixed to the channel cap),
// all into the same HLS container as remux — and NEVER `-c copy`.
func TestTranscodeArgsReEncodesVideoAndAudio(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/movies/Blade Runner (1982).mkv",
		OutputDir:  "/data/transcode/sess-1",
		Video:      VideoPlan{MaxHeight: 720, MaxBitrate: 4_000_000},
		Audio:      AudioPlan{MaxChannels: 2},
		HasAudio:   true,
	})
	joined := strings.Join(args, " ")

	if !hasPair(args, "-i", "/movies/Blade Runner (1982).mkv") {
		t.Errorf("missing -i <source>; args: %v", args)
	}
	// Video: libx264 (CPU path), NOT copy.
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("missing -c:v libx264; args: %v", args)
	}
	if hasPair(args, "-c:v", "copy") {
		t.Errorf("video unexpectedly copied (should re-encode); args: %v", args)
	}
	// Scale-down filter to the max height, with -2 even width (aspect preserved)
	// and a min() guard so a smaller source is never upscaled.
	scale := valueOf(args, "-vf")
	if !strings.Contains(scale, "scale=-2:") || !strings.Contains(scale, "720") || !strings.Contains(scale, "min(") {
		t.Errorf("-vf = %q, want a scale=-2:'min(720,ih)' downscale filter; args: %v", scale, args)
	}
	// Bitrate cap: -b:v + -maxrate at the cap, -bufsize at 2x.
	if !hasPair(args, "-b:v", "4000000") {
		t.Errorf("missing -b:v 4000000; args: %v", args)
	}
	if !hasPair(args, "-maxrate", "4000000") {
		t.Errorf("missing -maxrate 4000000; args: %v", args)
	}
	if !hasPair(args, "-bufsize", "8000000") {
		t.Errorf("missing -bufsize 8000000 (2x maxrate); args: %v", args)
	}
	// Audio: AAC re-encode with a 2-channel downmix.
	if !hasPair(args, "-c:a", audioEncoderAAC) {
		t.Errorf("missing -c:a aac; args: %v", args)
	}
	if !hasPair(args, "-ac", "2") {
		t.Errorf("missing -ac 2 (downmix); args: %v", args)
	}
	// Same HLS delivery as remux.
	if !hasPair(args, "-f", "hls") || !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("missing HLS output flags; args: %v", args)
	}
	if last := args[len(args)-1]; last != "/data/transcode/sess-1/"+PlaylistName {
		t.Errorf("output playlist = %q, want scratch/%s", last, PlaylistName)
	}
	if !hasPair(args, "-hls_segment_filename", "/data/transcode/sess-1/"+SegmentPattern) {
		t.Errorf("segments not under scratch dir; args: %v", args)
	}
	if strings.Contains(joined, "-c copy") {
		t.Errorf("transcode args contain `-c copy`; args: %v", args)
	}
}

// TestTranscodeArgsAccelCPUByDefault: with no Accel set (the zero value) the
// builder emits the CPU libx264 encoder — the always-available software path
// (ADR-0009: HW accel off by default, CPU is the guaranteed fallback).
func TestTranscodeArgsAccelCPUByDefault(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/data/t/s1",
		Video:      VideoPlan{},
	}) // Accel left as the zero value (AccelCPU)
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("default Accel did not select the CPU libx264 encoder; args: %v", args)
	}
}

// TestTranscodeArgsAccelAutoStillCPU: AccelAuto (HardwareAccel on) still resolves
// to the CPU encoder today — no real HW backend is wired, so the knob is honored
// without changing the output, and the CPU path stays the guaranteed fallback.
func TestTranscodeArgsAccelAutoStillCPU(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/data/t/s1",
		Video:      VideoPlan{},
		Accel:      AccelAuto,
	})
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("AccelAuto did not fall back to the CPU libx264 encoder; args: %v", args)
	}
}

// TestVideoBackendResolution: videoBackend maps each named HW value to its real
// descriptor and the software values — AccelCPU and an un-resolved AccelAuto — back
// to the CPU libx264 descriptor. It pins per-backend expectations for the encoder
// plus the surface-domain shape: ONLY the CPU descriptor has empty initArgs (pure
// software decode); all four HW backends carry a decode -hwaccel (issue 05).
// VideoToolbox and NVENC keep the plain auto-download form (a decode hwaccel but NO
// hwupload — frames return to system memory for the CPU scale + encode), while VAAPI
// and QSV run a full HW-surface pipeline (decode hwaccel WITH -hwaccel_output_format
// + an nv12 hwupload).
func TestVideoBackendResolution(t *testing.T) {
	for _, tc := range []struct {
		accel       Accel
		wantEncoder string
		wantInit    bool // descriptor carries device-init/-hwaccel decode flags before -i
		wantUpload  bool // descriptor moves system-memory frames onto HW surfaces
	}{
		{AccelCPU, videoEncoderLibx264, false, false},
		{AccelAuto, videoEncoderLibx264, false, false},
		{AccelVideoToolbox, videoEncoderVideoToolbox, true, false},
		{AccelNVENC, videoEncoderNVENC, true, false},
		{AccelVAAPI, videoEncoderVAAPI, true, true},
		{AccelQSV, videoEncoderQSV, true, true},
	} {
		be := videoBackend(tc.accel)
		if be.encoder != tc.wantEncoder {
			t.Errorf("videoBackend(%q).encoder = %q, want %q", tc.accel, be.encoder, tc.wantEncoder)
		}
		if gotInit := len(be.initArgs) > 0; gotInit != tc.wantInit {
			t.Errorf("videoBackend(%q) hasInitArgs = %v (%v), want %v", tc.accel, gotInit, be.initArgs, tc.wantInit)
		}
		if gotUpload := be.uploadFilter != ""; gotUpload != tc.wantUpload {
			t.Errorf("videoBackend(%q) hasUploadFilter = %v (%q), want %v", tc.accel, gotUpload, be.uploadFilter, tc.wantUpload)
		}
	}
}

// TestTranscodeArgsAccelVideoToolbox is the core HW-backend assertion: with the
// VideoToolbox knob the builder emits -c:v h264_videotoolbox (NOT libx264/copy),
// honors the scale-down and bitrate cap, and — load-bearing — STILL forces a
// keyframe at every segment boundary so HLS segments stay uniform and seek
// realignment keeps working. The audio branch is unchanged (AAC). No GPU is
// touched — this is the pure arg vector.
func TestTranscodeArgsAccelVideoToolbox(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/movies/Blade Runner (1982).mkv",
		OutputDir:  "/data/transcode/sess-1",
		Video:      VideoPlan{MaxHeight: 720, MaxBitrate: 4_000_000},
		Audio:      AudioPlan{MaxChannels: 2},
		HasAudio:   true,
		Accel:      AccelVideoToolbox,
	})

	// Decode into VideoToolbox surfaces: both the hwaccel and its output format must
	// appear BEFORE -i, so frames never round-trip through system memory (ADR-0009's
	// device-domain rule; measured 128% -> 32% CPU on this dev Mac).
	if !hasPair(args, "-hwaccel", "videotoolbox") {
		t.Errorf("missing -hwaccel videotoolbox (HW decode); args: %v", args)
	}
	// videotoolbox_vld, NOT videotoolbox — ffmpeg rejects the bare name with
	// "Unrecognised hwaccel output format" and the whole transcode fails.
	if !hasPair(args, "-hwaccel_output_format", "videotoolbox_vld") {
		t.Errorf("missing -hwaccel_output_format videotoolbox_vld — frames must stay on VT surfaces; args: %v", args)
	}
	if i := indexOf(args, "-hwaccel"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("VideoToolbox -hwaccel must precede -i; args: %v", args)
	}
	if i := indexOf(args, "-hwaccel_output_format"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("VideoToolbox -hwaccel_output_format must precede -i; args: %v", args)
	}
	// The real HW encoder, not the CPU encoder and not a copy.
	if !hasPair(args, "-c:v", videoEncoderVideoToolbox) {
		t.Errorf("missing -c:v h264_videotoolbox; args: %v", args)
	}
	if hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("VideoToolbox job unexpectedly used libx264; args: %v", args)
	}
	if hasPair(args, "-c:v", "copy") {
		t.Errorf("VideoToolbox job unexpectedly copied video; args: %v", args)
	}
	// VideoToolbox has no libx264-style -preset.
	if hasFlag(args, "-preset") {
		t.Errorf("VideoToolbox job must not carry the libx264 -preset; args: %v", args)
	}
	// VideoToolbox-domain scale, and no system-memory -pix_fmt: either a CPU scale
	// or a -pix_fmt would force a download straight back off the surfaces.
	scale := valueOf(args, "-vf")
	if scale != "scale_vt=-2:'min(720,ih)'" {
		t.Errorf("-vf = %q, want \"scale_vt=-2:'min(720,ih)'\"; args: %v", scale, args)
	}
	if strings.Contains(scale, "scale=-2:") || strings.Contains(scale, "hwupload") {
		t.Errorf("VideoToolbox -vf = %q, want no CPU scale or upload filter (forces a download); args: %v", scale, args)
	}
	if hasFlag(args, "-pix_fmt") {
		t.Errorf("VideoToolbox must carry no -pix_fmt (a system-memory format forces a download); args: %v", args)
	}
	// Bitrate cap honored via -b:v rate control.
	if !hasPair(args, "-b:v", "4000000") {
		t.Errorf("missing -b:v 4000000; args: %v", args)
	}
	if !hasPair(args, "-maxrate", "4000000") || !hasPair(args, "-bufsize", "8000000") {
		t.Errorf("missing -maxrate/-bufsize rate-control; args: %v", args)
	}
	// LOAD-BEARING: segment-boundary keyframe forcing is preserved on the HW path.
	kf := valueOf(args, "-force_key_frames")
	if !strings.Contains(kf, "n_forced") || !strings.Contains(kf, strconv.Itoa(SegmentSeconds)) {
		t.Errorf("-force_key_frames = %q, want the segment-boundary expr on the HW path; args: %v", kf, args)
	}
	// Audio re-encode unchanged.
	if !hasPair(args, "-c:a", audioEncoderAAC) || !hasPair(args, "-ac", "2") {
		t.Errorf("audio branch changed on the HW path; args: %v", args)
	}
	// Same HLS delivery tail.
	if !hasPair(args, "-f", "hls") || !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("missing HLS output flags; args: %v", args)
	}
}

// assertCapAndKeyframes pins the two cross-backend invariants every HW re-encode
// must keep: the bitrate cap expressed via its native -b:v/-maxrate/-bufsize rate
// control, and — LOAD-BEARING — the segment-boundary keyframe forcing that keeps
// HLS segments uniform so seek realignment stays exact (ADR-0004).
func assertCapAndKeyframes(t *testing.T, args []string, backend string) {
	t.Helper()
	if !hasPair(args, "-b:v", "4000000") || !hasPair(args, "-maxrate", "4000000") || !hasPair(args, "-bufsize", "8000000") {
		t.Errorf("%s: missing -b:v/-maxrate 4000000 + -bufsize 8000000 rate-control; args: %v", backend, args)
	}
	kf := valueOf(args, "-force_key_frames")
	if !strings.Contains(kf, "n_forced") || !strings.Contains(kf, strconv.Itoa(SegmentSeconds)) {
		t.Errorf("%s: -force_key_frames = %q, want the segment-boundary expr (load-bearing for seek realignment); args: %v", backend, kf, args)
	}
	// Audio + HLS delivery are backend-independent: unchanged on every HW path.
	if !hasPair(args, "-c:a", audioEncoderAAC) || !hasPair(args, "-ac", "2") {
		t.Errorf("%s: audio branch changed on the HW path; args: %v", backend, args)
	}
	if !hasPair(args, "-f", "hls") || !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("%s: missing HLS output flags; args: %v", backend, args)
	}
}

// nvencJob/vaapiJob/qsvJob share the same cap-forcing transcode plan so each
// per-backend test differs ONLY in its expected backend-specific fragments.
func hwTranscodeJob(accel Accel) TranscodeJob {
	return TranscodeJob{
		SourcePath: "/movies/Blade Runner (1982).mkv",
		OutputDir:  "/data/transcode/sess-1",
		Video:      VideoPlan{MaxHeight: 720, MaxBitrate: 4_000_000},
		Audio:      AudioPlan{MaxChannels: 2},
		HasAudio:   true,
		Accel:      accel,
	}
}

// TestTranscodeArgsAccelNVENC: the NVENC knob emits -c:v h264_nvenc with the
// rate-controlled -preset pN and a FULL CUDA surface chain — decode into CUDA
// frames (-hwaccel cuda -hwaccel_output_format cuda) then scale_cuda — plus the
// bitrate cap and preserved segment keyframes. Pure arg vector — no GPU touched
// (this Mac has no NVENC; the gated e2e self-skips).
func TestTranscodeArgsAccelNVENC(t *testing.T) {
	args := TranscodeArgs(hwTranscodeJob(AccelNVENC))

	if !hasPair(args, "-c:v", videoEncoderNVENC) {
		t.Errorf("missing -c:v h264_nvenc; args: %v", args)
	}
	if !hasPair(args, "-preset", nvencPreset) {
		t.Errorf("missing NVENC -preset %s; args: %v", nvencPreset, args)
	}
	// The decode hwaccel and its output format must BOTH precede -i: without the
	// output format ffmpeg auto-downloads every frame to system memory, which is
	// the ~9x-CPU regression this vector exists to prevent regressing into.
	if !hasPair(args, "-hwaccel", "cuda") {
		t.Errorf("missing -hwaccel cuda (HW decode); args: %v", args)
	}
	if !hasPair(args, "-hwaccel_output_format", "cuda") {
		t.Errorf("missing -hwaccel_output_format cuda — frames must stay on CUDA surfaces; args: %v", args)
	}
	if i := indexOf(args, "-hwaccel"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("NVENC -hwaccel must precede -i; args: %v", args)
	}
	if i := indexOf(args, "-hwaccel_output_format"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("NVENC -hwaccel_output_format must precede -i; args: %v", args)
	}
	scale := valueOf(args, "-vf")
	if scale != "scale_cuda=-2:'min(720,ih)':format=nv12" {
		t.Errorf("NVENC -vf = %q, want \"scale_cuda=-2:'min(720,ih)':format=nv12\"; args: %v", scale, args)
	}
	// format=nv12 is the 8-bit guarantee that -pix_fmt yuv420p used to provide:
	// without it a 10-bit source reaches h264_nvenc as p010 and fails encoder init,
	// dropping the session to CPU exactly on 4K HEVC content.
	if !strings.Contains(scale, "format=nv12") {
		t.Errorf("NVENC -vf = %q must pin format=nv12 (10-bit sources otherwise fail NVENC init); args: %v", scale, args)
	}
	// A CPU scale or a system-memory -pix_fmt would each force a download out of
	// the CUDA domain, defeating the surface chain.
	if strings.Contains(scale, "scale=-2:") {
		t.Errorf("NVENC -vf = %q, want no CPU-domain scale (forces a VRAM download); args: %v", scale, args)
	}
	if hasFlag(args, "-pix_fmt") {
		t.Errorf("NVENC must carry no -pix_fmt (a system-memory format forces a download); args: %v", args)
	}
	assertCapAndKeyframes(t, args, "NVENC")
}

// TestTranscodeArgsAccelVAAPI: the VAAPI knob emits the device-init flags BEFORE
// -i (-hwaccel vaapi -hwaccel_device <node> -hwaccel_output_format vaapi), -c:v
// h264_vaapi, and a HW-surface -vf chain (format=nv12,hwupload then scale_vaapi),
// while preserving the cap + segment keyframes. Pure arg vector — no VAAPI device
// on this host (the gated e2e self-skips).
func TestTranscodeArgsAccelVAAPI(t *testing.T) {
	args := TranscodeArgs(hwTranscodeJob(AccelVAAPI))

	if !hasPair(args, "-c:v", videoEncoderVAAPI) {
		t.Errorf("missing -c:v h264_vaapi; args: %v", args)
	}
	// Device-init / decode-hwaccel flags MUST precede -i.
	for _, p := range [][2]string{{"-hwaccel", "vaapi"}, {"-hwaccel_device", vaapiRenderNode}, {"-hwaccel_output_format", "vaapi"}} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("missing init pair %s %s; args: %v", p[0], p[1], args)
		}
	}
	if i := indexOf(args, "-hwaccel"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("VAAPI init flags must precede -i; args: %v", args)
	}
	// VAAPI has no libx264-style -preset.
	if hasFlag(args, "-preset") {
		t.Errorf("VAAPI must not carry a libx264 -preset; args: %v", args)
	}
	// HW-surface filter chain: nv12 hwupload then the VAAPI-domain scale.
	if vf := valueOf(args, "-vf"); vf != "format=nv12,hwupload,scale_vaapi=-2:'min(720,ih)'" {
		t.Errorf("VAAPI -vf = %q, want \"format=nv12,hwupload,scale_vaapi=-2:'min(720,ih)'\"; args: %v", vf, args)
	}
	assertCapAndKeyframes(t, args, "VAAPI")
}

// TestTranscodeArgsAccelQSV: the QSV knob emits the QSV device-init flags BEFORE -i
// (-init_hw_device qsv=hw -hwaccel qsv -hwaccel_output_format qsv), -c:v h264_qsv,
// and the HW-surface -vf chain (format=nv12,hwupload then scale_qsv), preserving the
// cap + segment keyframes. Pure arg vector — no QSV device here (gated e2e skips).
func TestTranscodeArgsAccelQSV(t *testing.T) {
	args := TranscodeArgs(hwTranscodeJob(AccelQSV))

	if !hasPair(args, "-c:v", videoEncoderQSV) {
		t.Errorf("missing -c:v h264_qsv; args: %v", args)
	}
	for _, p := range [][2]string{{"-init_hw_device", "qsv=hw"}, {"-hwaccel", "qsv"}, {"-hwaccel_output_format", "qsv"}} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("missing init pair %s %s; args: %v", p[0], p[1], args)
		}
	}
	if i := indexOf(args, "-init_hw_device"); i < 0 || i > indexOf(args, "-i") {
		t.Errorf("QSV init flags must precede -i; args: %v", args)
	}
	if hasFlag(args, "-preset") {
		t.Errorf("QSV must not carry a libx264 -preset; args: %v", args)
	}
	if vf := valueOf(args, "-vf"); vf != "format=nv12,hwupload,scale_qsv=-2:'min(720,ih)'" {
		t.Errorf("QSV -vf = %q, want \"format=nv12,hwupload,scale_qsv=-2:'min(720,ih)'\"; args: %v", vf, args)
	}
	assertCapAndKeyframes(t, args, "QSV")
}

// TestAllHardwareBackendsStayOnDevice pins ADR-0009's device-domain rule for every
// hardware backend at once: decode into device surfaces (-hwaccel plus a matching
// -hwaccel_output_format) AND scale in that same domain, so no frame is copied back
// to system memory mid-pipeline. The CPU descriptor is the one with neither — pure
// software decode, the guaranteed fallback.
//
// This is the assertion that stops a future backend shipping as partial offload:
// HW encode with a host-side scale looks like acceleration and reports as
// acceleration, while costing multiples of the real thing (NVENC measured ~450% vs
// ~50% CPU, VideoToolbox 128% vs 32%). Wiring only `encoder` is the easy mistake;
// this test makes it a failure rather than a silent regression.
func TestAllHardwareBackendsStayOnDevice(t *testing.T) {
	for _, tc := range []struct {
		accel     Accel
		wantArg   string // the -hwaccel method this backend decodes with
		wantOutF  string // the surface format decoded frames must stay in
		wantScale string // the device-domain scale filter for a 720 cap
	}{
		{AccelVideoToolbox, "videotoolbox", "videotoolbox_vld", "scale_vt=-2:'min(720,ih)'"},
		{AccelNVENC, "cuda", "cuda", "scale_cuda=-2:'min(720,ih)':format=nv12"},
		{AccelVAAPI, "vaapi", "vaapi", "scale_vaapi=-2:'min(720,ih)'"},
		{AccelQSV, "qsv", "qsv", "scale_qsv=-2:'min(720,ih)'"},
	} {
		be := videoBackend(tc.accel)
		if !hasPair(be.initArgs, "-hwaccel", tc.wantArg) {
			t.Errorf("videoBackend(%q).initArgs = %v, want a decode -hwaccel %s", tc.accel, be.initArgs, tc.wantArg)
		}
		if !hasPair(be.initArgs, "-hwaccel_output_format", tc.wantOutF) {
			t.Errorf("videoBackend(%q).initArgs = %v, want -hwaccel_output_format %s (frames must stay on device)", tc.accel, be.initArgs, tc.wantOutF)
		}
		if be.scaleFilter == nil {
			t.Errorf("videoBackend(%q) has no scaleFilter — a HW backend owes a device-domain scale, not just an encoder", tc.accel)
			continue
		}
		if got := be.scaleFilter(720); got != tc.wantScale {
			t.Errorf("videoBackend(%q).scaleFilter(720) = %q, want %q", tc.accel, got, tc.wantScale)
		}
	}
	// The CPU fallback is the one descriptor with NO decode hwaccel — software decode.
	if cpu := videoBackend(AccelCPU); hasFlag(cpu.initArgs, "-hwaccel") {
		t.Errorf("CPU backend must carry no -hwaccel (software decode); initArgs: %v", cpu.initArgs)
	}
}

// TestDecodeHwaccelOnlyOnReencodePath pins the load-bearing invariant: the decode
// -hwaccel is emitted ONLY when re-encoding video. A -c:v copy path and an
// audio-only path — even with a HW backend selected — carry NO -hwaccel at all (the
// copy/remux/audio paths are backend-independent and byte-for-byte unchanged).
func TestDecodeHwaccelOnlyOnReencodePath(t *testing.T) {
	// Copied video with a HW backend selected: no decode hwaccel (nothing to decode-
	// for-re-encode), and the args are identical to the AccelCPU copy path.
	hwCopy := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video: VideoPlan{Copy: true}, Audio: AudioPlan{Copy: true}, HasAudio: true,
		Accel: AccelVideoToolbox,
	})
	if hasFlag(hwCopy, "-hwaccel") {
		t.Errorf("copy path must carry no -hwaccel even with a HW backend; args: %v", hwCopy)
	}
	cpuCopy := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video: VideoPlan{Copy: true}, Audio: AudioPlan{Copy: true}, HasAudio: true,
	})
	if strings.Join(hwCopy, " ") != strings.Join(cpuCopy, " ") {
		t.Errorf("HW-backend copy path differs from CPU copy path (must be backend-independent):\n hw:  %v\n cpu: %v", hwCopy, cpuCopy)
	}

	// Audio-only with a HW backend selected: -vn, no video decode, no -hwaccel.
	hwAudioOnly := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.m4a", OutputDir: "/s",
		AudioOnly: true, HasAudio: true, Audio: AudioPlan{},
		Accel: AccelNVENC,
	})
	if hasFlag(hwAudioOnly, "-hwaccel") {
		t.Errorf("audio-only path must carry no -hwaccel even with a HW backend; args: %v", hwAudioOnly)
	}
	cpuAudioOnly := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.m4a", OutputDir: "/s",
		AudioOnly: true, HasAudio: true, Audio: AudioPlan{},
	})
	if strings.Join(hwAudioOnly, " ") != strings.Join(cpuAudioOnly, " ") {
		t.Errorf("HW-backend audio-only path differs from CPU (must be backend-independent):\n hw:  %v\n cpu: %v", hwAudioOnly, cpuAudioOnly)
	}
}

// TestTranscodeArgsBurnEmbeddedSubtitle: a burn-in job for an EMBEDDED image sub
// overlays the subtitle stream via -filter_complex (the portable, core-ffmpeg path
// — NO libass), -maps the overlay output as the video track, forces a CPU-backend
// re-encode (never -c:v copy, never a HW backend), and keeps the segment-boundary
// keyframe forcing + HLS tail intact.
func TestTranscodeArgsBurnEmbeddedSubtitle(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/movies/Sub Movie (2020).mkv",
		OutputDir:  "/data/transcode/sess-b",
		Video:      VideoPlan{Copy: true}, // would copy — burn-in must override to re-encode
		Audio:      AudioPlan{Copy: true},
		HasAudio:   true,
		Accel:      AccelVideoToolbox, // a HW backend is pinned to CPU for burn-in
		Burn:       &BurnSubtitle{StreamIndex: 1},
	})

	// Re-encode, not copy — you cannot overlay onto a copied stream.
	if hasPair(args, "-c:v", "copy") {
		t.Errorf("burn-in must re-encode video, not copy; args: %v", args)
	}
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("burn-in must use the CPU libx264 encoder (overlay runs in system memory); args: %v", args)
	}
	if hasPair(args, "-c:v", videoEncoderVideoToolbox) {
		t.Errorf("burn-in must pin the CPU backend even with a HW Accel selected; args: %v", args)
	}
	if hasFlag(args, "-hwaccel") {
		t.Errorf("burn-in CPU path must carry no -hwaccel; args: %v", args)
	}
	// The overlay graph reads the embedded track by its subtitle-relative index and
	// its output is mapped as the video track.
	fc := valueOf(args, "-filter_complex")
	if !strings.Contains(fc, "[0:s:1]") || !strings.Contains(fc, "overlay") || !strings.Contains(fc, "[v]") {
		t.Errorf("-filter_complex = %q, want [0:v][0:s:1]overlay[v]; args: %v", fc, args)
	}
	if !hasPair(args, "-map", "[v]") {
		t.Errorf("missing -map [v] for the overlay output; args: %v", args)
	}
	// Audio is mapped explicitly from input 0 (implicit selection is off under
	// -filter_complex/-map).
	if !hasPair(args, "-map", "0:a") {
		t.Errorf("missing -map 0:a for the source audio; args: %v", args)
	}
	// An embedded burn adds NO second input (the sub is in the source container).
	if strings.Count(strings.Join(args, " "), "-i ") != 1 {
		t.Errorf("embedded burn must have exactly one -i; args: %v", args)
	}
	// Load-bearing: keyframe forcing + HLS delivery survive the burn path.
	if kf := valueOf(args, "-force_key_frames"); !strings.Contains(kf, "n_forced") {
		t.Errorf("-force_key_frames = %q, want the segment-boundary expr on the burn path; args: %v", kf, args)
	}
	if !hasPair(args, "-f", "hls") || !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("missing HLS output flags on the burn path; args: %v", args)
	}
}

// TestTranscodeArgsBurnSidecarSubtitle: a burn-in job for a SIDECAR image sub
// (.sup/.idx) adds the sidecar as a SECOND input, overlays [1:s], and scales the
// COMPOSITE down (scale inside the overlay graph, after the overlay).
func TestTranscodeArgsBurnSidecarSubtitle(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/movies/Sub Movie (2020).mkv",
		OutputDir:  "/data/transcode/sess-b",
		Video:      VideoPlan{MaxHeight: 720},
		Burn:       &BurnSubtitle{SidecarPath: "/movies/Sub Movie (2020).de.sup", StreamIndex: -1},
	})
	// The sidecar file is a second -i input.
	if !hasPair(args, "-i", "/movies/Sub Movie (2020).de.sup") {
		t.Errorf("sidecar burn must add the sidecar as a second -i; args: %v", args)
	}
	fc := valueOf(args, "-filter_complex")
	// The sidecar's subtitle stream is input 1 — [1:s], never an embedded si=.
	if !strings.Contains(fc, "[1:s]") || !strings.Contains(fc, "overlay") {
		t.Errorf("-filter_complex = %q, want [0:v][1:s]overlay…; args: %v", fc, args)
	}
	if strings.Contains(fc, "[0:s:") {
		t.Errorf("-filter_complex = %q, sidecar burn must not reference an embedded [0:s:…]; args: %v", fc, args)
	}
	// Overlay precedes the scale so the sub scales WITH the picture and stays aligned.
	overlayIdx := strings.Index(fc, "overlay")
	scaleIdx := strings.Index(fc, "scale=")
	if overlayIdx < 0 || scaleIdx < 0 || overlayIdx > scaleIdx {
		t.Errorf("-filter_complex = %q, want overlay before scale=; args: %v", fc, args)
	}
}

// TestTranscodeArgsNoBurnUnchanged: with no Burn set the args are byte-for-byte the
// non-burn path — the burn extension never perturbs an ordinary transcode.
func TestTranscodeArgsNoBurnUnchanged(t *testing.T) {
	job := TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video: VideoPlan{MaxHeight: 720}, Audio: AudioPlan{}, HasAudio: true,
	}
	withNilBurn := TranscodeArgs(job)
	job.Burn = nil
	again := TranscodeArgs(job)
	if strings.Join(withNilBurn, " ") != strings.Join(again, " ") {
		t.Errorf("nil-Burn args differ from the plain path; %v vs %v", withNilBurn, again)
	}
	if strings.Contains(strings.Join(withNilBurn, " "), "-filter_complex") {
		t.Errorf("no-burn path must not emit a -filter_complex overlay; args: %v", withNilBurn)
	}
}

// TestCPUFallbackCarriesNoDecodeHwaccel is the decode-failure safety-net assertion
// (issue 05 + issue 03): the per-session fallback flips a failed HW job to AccelCPU,
// and the AccelCPU re-encode path carries NO -hwaccel — so the fallback drops BOTH
// the HW decode and the HW encode and runs fully in software (software decode +
// libx264). A HW DECODE that fails to init surfaces as an early non-zero exit and is
// caught by the playback launch probe (TestHWLaunchFailureFallsBackToCPU); this pins
// that the args it falls back TO are genuinely software end-to-end.
func TestCPUFallbackCarriesNoDecodeHwaccel(t *testing.T) {
	args := TranscodeArgs(hwTranscodeJob(AccelCPU)) // the builder the fallback uses
	if hasFlag(args, "-hwaccel") {
		t.Errorf("CPU fallback re-encode path must carry no -hwaccel (software decode); args: %v", args)
	}
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("CPU fallback must use libx264 (software encode); args: %v", args)
	}
}

// TestTranscodeArgsCPUUnchangedByAccelSeam: the knob-off (CPU) path emits exactly
// the same libx264 arg vector after the descriptor seam as the hand-written
// expectation — no regression. This pins the byte-for-byte CPU output so a future
// backend addition can never silently perturb the always-available software path.
func TestTranscodeArgsCPUUnchangedByAccelSeam(t *testing.T) {
	job := TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Video:      VideoPlan{MaxHeight: 720, MaxBitrate: 4_000_000},
		Audio:      AudioPlan{MaxChannels: 2},
		HasAudio:   true,
	} // Accel zero value = AccelCPU
	want := []string{
		"-nostdin", "-y",
		"-i", "/m/x.mkv",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-pix_fmt", "yuv420p",
		"-force_key_frames", forceKeyFramesExpr,
		"-vf", "scale=-2:'min(720,ih)'",
		"-b:v", "4000000",
		"-maxrate", "4000000",
		"-bufsize", "8000000",
		"-c:a", "aac",
		"-ac", "2",
		"-f", "hls",
		"-hls_time", "4",
		"-hls_playlist_type", "vod",
		"-hls_flags", "independent_segments+temp_file",
		"-hls_segment_type", "mpegts",
		"-hls_segment_filename", "/s/" + SegmentPattern,
		"-start_number", "0",
		"/s/" + PlaylistName,
	}
	got := TranscodeArgs(job)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("CPU arg vector changed by the seam:\n got: %v\nwant: %v", got, want)
	}
}

// TestTranscodeArgsNoScaleNoBitrate: a video plan with no caps re-encodes without
// a scale filter or bitrate flags (the source already fits the resolution/bitrate
// — only the codec/container forced the transcode).
func TestTranscodeArgsNoScaleNoBitrate(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Video:      VideoPlan{}, // re-encode, but no down-scale / no bitrate cap
		HasAudio:   false,
	})
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("want libx264; args: %v", args)
	}
	if hasFlag(args, "-vf") {
		t.Errorf("unexpected -vf (no scale needed); args: %v", args)
	}
	if hasFlag(args, "-b:v") {
		t.Errorf("unexpected -b:v (no bitrate cap); args: %v", args)
	}
	// No audio track → no audio codec flags at all.
	if hasFlag(args, "-c:a") {
		t.Errorf("unexpected audio flags for a silent job; args: %v", args)
	}
}

// TestTranscodeArgsCopiesCompatibleTracks: when the plan marks a track as already
// HLS-friendly, the builder copies it (`-c:v copy` / `-c:a copy`) rather than
// re-encoding — the conservative "copy a compatible track" optimization.
func TestTranscodeArgsCopiesCompatibleTracks(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Video:      VideoPlan{Copy: true},
		Audio:      AudioPlan{Copy: true},
		HasAudio:   true,
	})
	if !hasPair(args, "-c:v", "copy") {
		t.Errorf("compatible video not copied; args: %v", args)
	}
	if !hasPair(args, "-c:a", "copy") {
		t.Errorf("compatible audio not copied; args: %v", args)
	}
	// A copied track carries no encoder/scale/downmix flags.
	for _, bad := range []string{"libx264", "-vf", "-b:v", "-ac"} {
		if hasFlag(args, bad) {
			t.Errorf("copied tracks must not carry %q; args: %v", bad, args)
		}
	}
	// Still HLS output.
	if !hasPair(args, "-f", "hls") {
		t.Errorf("missing -f hls; args: %v", args)
	}
}

// TestTranscodeRunnerSeamReceivesArgs confirms the same Runner seam drives a
// transcode job: a fake Runner receives exactly the TranscodeArgs vector.
func TestTranscodeRunnerSeamReceivesArgs(t *testing.T) {
	var r fakeRunner
	want := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video: VideoPlan{MaxHeight: 480}, Audio: AudioPlan{MaxChannels: 2}, HasAudio: true,
	})
	if _, err := r.Start(context.Background(), want); err != nil {
		t.Fatalf("fake Start: %v", err)
	}
	if strings.Join(r.gotArgs, " ") != strings.Join(want, " ") {
		t.Errorf("runner got %v, want %v", r.gotArgs, want)
	}
}

// --- seek realignment (slice 3): -ss input seek + -start_number ---

// indexOf returns the position of the first occurrence of v in args, or -1.
func indexOf(args []string, v string) int {
	for i, a := range args {
		if a == v {
			return i
		}
	}
	return -1
}

// TestRemuxArgsSeekRealignment: a non-zero SeekOffset injects an INPUT seek
// (`-ss <seconds>` BEFORE -i, for a fast keyframe-accurate seek) and numbers the
// HLS segments from the target index (`-start_number`), so the realigned remux
// produces exactly the sought segment under its playlist name.
func TestRemuxArgsSeekRealignment(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Seek:       SeekOffset{StartNumber: 3, StartSeconds: 12},
	})
	// -ss 12 must appear BEFORE -i (input seek, not output seek).
	ssIdx, iIdx := indexOf(args, "-ss"), indexOf(args, "-i")
	if ssIdx < 0 {
		t.Fatalf("missing -ss for a seeked job; args: %v", args)
	}
	if !hasPair(args, "-ss", "12") {
		t.Errorf("-ss = %q, want 12; args: %v", valueOf(args, "-ss"), args)
	}
	if ssIdx > iIdx {
		t.Errorf("-ss (idx %d) must precede -i (idx %d) for an input seek; args: %v", ssIdx, iIdx, args)
	}
	// First segment numbered at the target index.
	if !hasPair(args, "-start_number", "3") {
		t.Errorf("-start_number = %q, want 3; args: %v", valueOf(args, "-start_number"), args)
	}
	// VIDEO still copies — that is the tier's entire purpose, and a realignment must
	// not turn a remux into a transcode.
	if !hasPair(args, "-c:v", "copy") {
		t.Errorf("seeked remux must still COPY VIDEO; args: %v", args)
	}
	// AUDIO does not. A realigned job resumes copying the audio elementary stream
	// from a point that may carry no decoder config (an AAC channel map living in a
	// PCE at the head of the stream), which decodes to silence for the whole run —
	// verified end-to-end against a TS source. Encoding makes it self-describing.
	if !hasPair(args, "-c:a", audioEncoderAAC) {
		t.Errorf("seeked remux must RE-ENCODE audio (mid-stream copy loses the decoder config); args: %v", args)
	}
	if hasPair(args, "-c", "copy") {
		t.Errorf("seeked remux must not blanket-copy — that would copy audio too; args: %v", args)
	}
}

// TestRealignedJobNeverCopiesAudio pins the fix for the resume-silence bug across
// EVERY job shape that can be realigned. A job producing from a non-zero offset
// resumes an audio stream-copy mid-stream, past the point where the decoder config
// lives; for a PCE-described AAC source in a container that carries no extradata
// (MPEG-TS, some MKV), every frame from the resume point then fails with "channel
// element N.M is not allocated" — video plays, audio is silent for the whole run.
// Reproduced end-to-end: the same 6.1 AAC bitstream realigns fine from an MP4 source
// (ffmpeg re-emits the config from extradata) and fails from a TS source.
//
// The INITIAL job must still copy — that is the common path and it is not broken.
func TestRealignedJobNeverCopiesAudio(t *testing.T) {
	realigned := SeekOffset{StartNumber: 20, StartSeconds: 80}

	t.Run("transcode", func(t *testing.T) {
		job := TranscodeJob{
			SourcePath: "/m/x.mkv", OutputDir: "/s",
			Video: VideoPlan{MaxHeight: 720}, Audio: AudioPlan{Copy: true}, HasAudio: true,
		}
		if args := TranscodeArgs(job); !hasPair(args, "-c:a", "copy") {
			t.Errorf("INITIAL transcode must still copy audio; args: %v", args)
		}
		job.Seek = realigned
		args := TranscodeArgs(job)
		if hasPair(args, "-c:a", "copy") {
			t.Errorf("realigned transcode must not copy audio; args: %v", args)
		}
		if !hasPair(args, "-c:a", audioEncoderAAC) {
			t.Errorf("realigned transcode must encode audio to aac; args: %v", args)
		}
	})

	t.Run("remux", func(t *testing.T) {
		job := RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s"}
		if args := RemuxArgs(job); !hasPair(args, "-c", "copy") {
			t.Errorf("INITIAL remux must stay a blanket copy; args: %v", args)
		}
		job.Seek = realigned
		args := RemuxArgs(job)
		if !hasPair(args, "-c:v", "copy") {
			t.Errorf("realigned remux must still copy VIDEO (the tier's purpose); args: %v", args)
		}
		if !hasPair(args, "-c:a", audioEncoderAAC) {
			t.Errorf("realigned remux must encode audio; args: %v", args)
		}
	})

	t.Run("remux_video_only_stays_pure_copy", func(t *testing.T) {
		// -an already dropped audio, so there is nothing unsafe to copy.
		args := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s", VideoOnly: true, Seek: realigned})
		if !hasPair(args, "-c", "copy") {
			t.Errorf("realigned video-only remux carries no audio and must stay a pure copy; args: %v", args)
		}
	})

	t.Run("audio_rendition", func(t *testing.T) {
		job := AudioRenditionJob{
			SourcePath: "/m/x.mkv", OutputDir: "/s", Copy: true,
			PlaylistName: "audio_a.m3u8", SegmentPattern: "audio_a_%03d.ts",
		}
		if args := AudioRenditionArgs(job); !hasPair(args, "-c:a", "copy") {
			t.Errorf("INITIAL audio rendition must still copy; args: %v", args)
		}
		job.Seek = realigned
		args := AudioRenditionArgs(job)
		if hasPair(args, "-c:a", "copy") {
			t.Errorf("realigned audio rendition must not copy — it would be silent for its whole run; args: %v", args)
		}
		if !hasPair(args, "-c:a", audioEncoderAAC) {
			t.Errorf("realigned audio rendition must encode audio; args: %v", args)
		}
	})
}

// TestRealignEncodeStaysADTSExpressible guards the trap that made the FIRST version
// of the realignment fix worse than the bug. A copied stream may carry a layout ADTS
// cannot describe (6.1 = 7 channels, whose channel map rides in a PCE). Re-encoding
// such a track without capping it makes ffmpeg's ADTS muxer refuse the stream —
// "channelConfiguration > 7 is not supported in ADTS" — and the job then writes NO
// OUTPUT AT ALL, converting silent audio into a hung playback. Verified against a
// real 6.1 source both ways.
func TestRealignEncodeStaysADTSExpressible(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, 0},  // unknown → no -ac, leave ffmpeg's default
		{1, 1},  // mono
		{2, 2},  // stereo
		{6, 6},  // 5.1
		{7, 6},  // 6.1 has NO ADTS configuration → nearest expressible
		{8, 6},  // 7.1: ffmpeg 9's -ac 8 is 7.1 = configuration 12, which ADTS refuses
		{10, 6}, // beyond the table → cap
	} {
		if got := adtsExpressibleChannels(tc.in); got != tc.want {
			t.Errorf("adtsExpressibleChannels(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}

	// The client's cap wins when it applies — it is already ADTS-safe by construction
	// and is the viewer's explicit choice.
	if got := encodedAudioChannels(2, 7); got != 2 {
		t.Errorf("encodedAudioChannels(max=2, src=7) = %d, want 2 (client cap wins)", got)
	}
	// A client cap above 6 is capped too: an 8-channel cap would otherwise reach -ac 8.
	if got := encodedAudioChannels(8, 8); got != 6 {
		t.Errorf("encodedAudioChannels(max=8, src=8) = %d, want 6", got)
	}
	// No cap and an already-expressible source → STILL emit the count. -ac is what
	// pins the standard layout for that count; without it a 5.1(side) source encodes
	// to channel_configuration=0 + a PCE, and only the first segment of each ffmpeg
	// run carries that PCE.
	if got := encodedAudioChannels(0, 6); got != 6 {
		t.Errorf("encodedAudioChannels(max=0, src=6) = %d, want 6 (pins the standard layout)", got)
	}
	// No cap and an INEXPRESSIBLE source → must emit the corrected count.
	if got := encodedAudioChannels(0, 7); got != 6 {
		t.Errorf("encodedAudioChannels(max=0, src=7) = %d, want 6", got)
	}

	// End to end through the args: a realigned 6.1 transcode must carry -ac 6.
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video:    VideoPlan{MaxHeight: 720},
		Audio:    AudioPlan{Copy: true, SourceChannels: 7},
		HasAudio: true,
		Seek:     SeekOffset{StartNumber: 20, StartSeconds: 80},
	})
	if !hasPair(args, "-ac", "6") {
		t.Errorf("realigned 6.1 transcode must cap to -ac 6 or ffmpeg writes nothing; args: %v", args)
	}
	// And a realigned remux likewise.
	rem := RemuxArgs(RemuxJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		AudioSourceChannels: 7,
		Seek:                SeekOffset{StartNumber: 20, StartSeconds: 80},
	})
	if !hasPair(rem, "-ac", "6") {
		t.Errorf("realigned 6.1 remux must cap to -ac 6; args: %v", rem)
	}
}

// TestAudioRenditionEncodesEightChannelSource runs the real ffmpeg: an AAC encode of a
// 7.1 source must still write its playlist and segments. ffmpeg 9 resolves `-ac 8` to
// the 7.1 layout, which AAC signals as channel_configuration 12, and the ADTS muxer
// refuses it ("channelConfiguration > 7 is not supported in ADTS") — writing nothing.
func TestAudioRenditionEncodesEightChannelSource(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: runs ffmpeg; skipped under -short")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	gen := exec.Command("ffmpeg", "-nostdin", "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "anullsrc=channel_layout=7.1:sample_rate=48000",
		"-t", "3", "-c:a", "flac", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("8-channel fixture gen failed: %v\n%s", err, out)
	}
	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		max, source int
	}{
		{"no client cap", 0, 8},
		{"client cap of 8", 8, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := filepath.Join(outDir, strings.ReplaceAll(tc.name, " ", "_"))
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			args := AudioRenditionArgs(AudioRenditionJob{
				SourcePath: src, OutputDir: sub, AudioStreamIndex: 0,
				MaxChannels: tc.max, SourceChannels: tc.source,
				PlaylistName:   AudioRenditionPlaylist("a1"),
				SegmentPattern: AudioRenditionSegmentPattern("a1"),
			})
			if out, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg failed: %v\n%s\nargs: %v", err, out, args)
			}
			for _, name := range []string{AudioRenditionPlaylist("a1"), "audio_a1_000.ts"} {
				if fi, err := os.Stat(filepath.Join(sub, name)); err != nil || fi.Size() == 0 {
					t.Errorf("%s not written (err=%v); args: %v", name, err, args)
				}
			}
		})
	}
}

// sevenOneSource writes a short 7.1 FLAC fixture (with a small video track when
// withVideo) and returns its path, or skips when ffmpeg is unavailable.
func sevenOneSource(t *testing.T, withVideo bool) string {
	t.Helper()
	if testing.Short() {
		t.Skip("slow: runs ffmpeg; skipped under -short")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	src := filepath.Join(t.TempDir(), "src.mkv")
	args := []string{"-nostdin", "-y", "-loglevel", "error"}
	if withVideo {
		args = append(args, "-f", "lavfi", "-i", "testsrc2=s=160x90:r=10")
	}
	args = append(args, "-f", "lavfi", "-i", "anullsrc=channel_layout=7.1:sample_rate=48000", "-t", "3")
	if withVideo {
		args = append(args, "-c:v", "libx264")
	}
	args = append(args, "-c:a", "flac", src)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("7.1 fixture gen failed: %v\n%s", err, out)
	}
	return src
}

// TestAudioRenditionEncodesUnknownChannelCount: a 7.1 source whose channel count is
// unknown (SourceChannels 0) emits no -ac, so the layout filter alone must keep the
// ADTS muxer from refusing it.
func TestAudioRenditionEncodesUnknownChannelCount(t *testing.T) {
	src := sevenOneSource(t, false)
	out := t.TempDir()
	args := AudioRenditionArgs(AudioRenditionJob{
		SourcePath: src, OutputDir: out, AudioStreamIndex: 0,
		PlaylistName:   AudioRenditionPlaylist("a1"),
		SegmentPattern: AudioRenditionSegmentPattern("a1"),
	})
	if hasFlag(args, "-ac") {
		t.Fatalf("an unknown count must not emit -ac; args: %v", args)
	}
	if msg, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s\nargs: %v", err, msg, args)
	}
	for _, name := range []string{AudioRenditionPlaylist("a1"), "audio_a1_000.ts"} {
		if fi, err := os.Stat(filepath.Join(out, name)); err != nil || fi.Size() == 0 {
			t.Errorf("%s not written (err=%v); args: %v", name, err, args)
		}
	}
}

// TestOnlineArgsEncodeEightChannelSource: the Online path never probes its remote
// source, so it emits no -ac; the layout filter must let a 7.1 source through. The
// run reads a local file, so the https-only protocol whitelist is widened to allow it.
func TestOnlineArgsEncodeEightChannelSource(t *testing.T) {
	src := sevenOneSource(t, true)
	out := t.TempDir()
	args := OnlineArgs(OnlineJob{Inputs: []string{src}, OutputDir: out})
	if hasFlag(args, "-ac") {
		t.Fatalf("the online path must not emit -ac; args: %v", args)
	}
	for i := range args {
		if args[i] == OnlineProtocolWhitelist {
			args[i] = "file," + OnlineProtocolWhitelist
		}
		if args[i] == "-tls_verify" { // an https-only option; a file input rejects it
			args = append(args[:i], args[i+2:]...)
			break
		}
	}
	if msg, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s\nargs: %v", err, msg, args)
	}
	for _, name := range []string{PlaylistName, fmt.Sprintf(SegmentPattern, 0)} {
		if fi, err := os.Stat(filepath.Join(out, name)); err != nil || fi.Size() == 0 {
			t.Errorf("%s not written (err=%v); args: %v", name, err, args)
		}
	}
}

// TestKnownStereoEncodeHasNoLayoutFilter: a known channel count is capped with -ac and
// never also filtered, so a stereo encode is exactly as before.
func TestKnownStereoEncodeHasNoLayoutFilter(t *testing.T) {
	for name, args := range map[string][]string{
		"transcode": TranscodeArgs(TranscodeJob{SourcePath: "/m/x.mkv", OutputDir: "/s", HasAudio: true,
			Audio: AudioPlan{SourceChannels: 2}}),
		"rendition": AudioRenditionArgs(AudioRenditionJob{SourcePath: "/m/x.mkv", OutputDir: "/s", SourceChannels: 2}),
	} {
		if hasFlag(args, "-af") {
			t.Errorf("%s: a known stereo encode must not carry -af; args: %v", name, args)
		}
		if !hasPair(args, "-ac", "2") {
			t.Errorf("%s: want -ac 2; args: %v", name, args)
		}
	}
}

// TestRemuxArgsZeroSeekUnchanged: the zero SeekOffset (the from-the-top launch)
// adds NO -ss and numbers from 0, i.e. it is byte-for-byte the original slice-1
// remux command — realignment must not perturb the initial launch.
func TestRemuxArgsZeroSeekUnchanged(t *testing.T) {
	withZero := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s"})
	if hasFlag(withZero, "-ss") {
		t.Errorf("zero-seek remux must not contain -ss; args: %v", withZero)
	}
	if !hasPair(withZero, "-start_number", "0") {
		t.Errorf("zero-seek remux must number from 0; args: %v", withZero)
	}
}

// TestTranscodeArgsSeekRealignment: a seeked transcode job input-seeks before -i,
// numbers from the target, AND forces a keyframe at every segment boundary — the
// three together make a realigned encode produce exactly the sought segment.
func TestTranscodeArgsSeekRealignment(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Video:      VideoPlan{},
		HasAudio:   true,
		Audio:      AudioPlan{},
		Seek:       SeekOffset{StartNumber: 5, StartSeconds: 20},
	})
	ssIdx, iIdx := indexOf(args, "-ss"), indexOf(args, "-i")
	if ssIdx < 0 || ssIdx > iIdx {
		t.Errorf("-ss must appear before -i for an input seek; args: %v", args)
	}
	if !hasPair(args, "-ss", "20") {
		t.Errorf("-ss = %q, want 20; args: %v", valueOf(args, "-ss"), args)
	}
	if !hasPair(args, "-start_number", "5") {
		t.Errorf("-start_number = %q, want 5; args: %v", valueOf(args, "-start_number"), args)
	}
}

// TestTranscodeArgsForcesSegmentKeyframes: a re-encoding transcode forces a
// keyframe at every SegmentSeconds boundary so segments are uniform and seek-
// aligned (the precondition for precise realignment + the server-owned playlist).
func TestTranscodeArgsForcesSegmentKeyframes(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{SourcePath: "/m/x.mkv", OutputDir: "/s", Video: VideoPlan{}})
	kf := valueOf(args, "-force_key_frames")
	if kf == "" {
		t.Fatalf("missing -force_key_frames on a re-encoding transcode; args: %v", args)
	}
	if !strings.Contains(kf, "n_forced") || !strings.Contains(kf, strconv.Itoa(SegmentSeconds)) {
		t.Errorf("-force_key_frames = %q, want an expr keyed to %d-second boundaries; args: %v", kf, SegmentSeconds, args)
	}
}

// TestTranscodeArgsCopiedVideoHasNoKeyframeForcing: a COPIED video track cannot be
// keyframe-forced (no re-encode), so the flag must be absent — defensive against a
// stray force on a copy path.
func TestTranscodeArgsCopiedVideoHasNoKeyframeForcing(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{SourcePath: "/m/x.mkv", OutputDir: "/s", Video: VideoPlan{Copy: true}})
	if hasFlag(args, "-force_key_frames") {
		t.Errorf("copied video must not carry -force_key_frames; args: %v", args)
	}
}

// --- PlanVideo / PlanAudio (copy-vs-re-encode policy) ---

func TestPlanVideo(t *testing.T) {
	const cap1080 = 1080
	const cap2160 = 2160
	tests := []struct {
		name                 string
		codec                string
		height               int
		bitrate              int64
		clientSupportsSource bool
		copyMaxHeight        int
		reencodeMaxHeight    int
		maxBitrate           int64
		wantCopy             bool
		wantCodec            string
		wantScaleToHeight    int
		wantBitrate          int64
	}{
		{
			name:  "h264 within limits → copy (mpegts, unchanged)",
			codec: "h264", height: 720, bitrate: 3_000_000, clientSupportsSource: true,
			copyMaxHeight: cap1080, reencodeMaxHeight: cap1080, maxBitrate: 8_000_000,
			wantCopy: true, wantCodec: "h264",
		},
		{
			name:  "mpeg4, client can't decode it → re-encode to h264",
			codec: "mpeg4", height: 720, bitrate: 3_000_000, clientSupportsSource: false,
			copyMaxHeight: cap1080, reencodeMaxHeight: cap1080, maxBitrate: 8_000_000,
			wantCopy: false, wantCodec: "h264",
		},
		{
			name:  "h264 over the resolution cap → re-encode + scale",
			codec: "h264", height: 2160, bitrate: 3_000_000, clientSupportsSource: true,
			copyMaxHeight: cap1080, reencodeMaxHeight: cap1080, maxBitrate: 8_000_000,
			wantCopy: false, wantCodec: "h264", wantScaleToHeight: cap1080,
		},
		{
			name:  "h264 over the bitrate cap → re-encode + cap",
			codec: "h264", height: 720, bitrate: 20_000_000, clientSupportsSource: true,
			copyMaxHeight: cap1080, reencodeMaxHeight: cap1080, maxBitrate: 8_000_000,
			wantCopy: false, wantCodec: "h264", wantBitrate: 8_000_000,
		},
		{
			// The BttF case: 4K HEVC, a HEVC-capable client (hevc@2160p), generous
			// bitrate → COPY the HEVC untouched (fMP4), NOT a 4K→1080p h264 re-encode.
			name:  "hevc 4K, client decodes hevc@2160p → copy hevc",
			codec: "hevc", height: 2160, bitrate: 60_000_000, clientSupportsSource: true,
			copyMaxHeight: cap2160, reencodeMaxHeight: cap1080, maxBitrate: 100_000_000,
			wantCopy: true, wantCodec: "hevc",
		},
		{
			// A HEVC file on a client that lacks HEVC → re-encode to h264, downscaled to
			// the h264 ceiling (today's behavior, unchanged).
			name:  "hevc 4K, client lacks hevc → re-encode to h264@1080p",
			codec: "hevc", height: 2160, bitrate: 60_000_000, clientSupportsSource: false,
			copyMaxHeight: cap2160, reencodeMaxHeight: cap1080, maxBitrate: 100_000_000,
			wantCopy: false, wantCodec: "h264", wantScaleToHeight: cap1080,
		},
		{
			// HEVC the client decodes but ABOVE its HEVC ceiling → can't copy (no
			// downscale on a copy) → re-encode to h264.
			name:  "hevc above the client's hevc ceiling → re-encode",
			codec: "hevc", height: 2160, bitrate: 60_000_000, clientSupportsSource: true,
			copyMaxHeight: cap1080, reencodeMaxHeight: cap1080, maxBitrate: 100_000_000,
			wantCopy: false, wantCodec: "h264", wantScaleToHeight: cap1080,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := PlanVideo(tc.codec, tc.height, tc.bitrate, tc.clientSupportsSource, tc.copyMaxHeight, tc.reencodeMaxHeight, tc.maxBitrate)
			if p.Copy != tc.wantCopy {
				t.Errorf("Copy = %v, want %v", p.Copy, tc.wantCopy)
			}
			if p.Codec != tc.wantCodec {
				t.Errorf("Codec = %q, want %q", p.Codec, tc.wantCodec)
			}
			if p.MaxHeight != tc.wantScaleToHeight {
				t.Errorf("MaxHeight = %d, want %d", p.MaxHeight, tc.wantScaleToHeight)
			}
			if p.MaxBitrate != tc.wantBitrate {
				t.Errorf("MaxBitrate = %d, want %d", p.MaxBitrate, tc.wantBitrate)
			}
		})
	}
}

// TestFMP4OutputArgs: the fMP4 flag flips the HLS muxer to fragmented-MP4 (init
// segment + .m4s) for a copied-HEVC video variant, and leaves the MPEG-TS output
// byte-for-byte unchanged when off (ADR-0024).
func TestFMP4OutputArgs(t *testing.T) {
	// Remux of a HEVC mkv (copy everything) → fMP4.
	rem := RemuxArgs(RemuxJob{SourcePath: "/in.mkv", OutputDir: "/s", FMP4: true})
	if !hasPair(rem, "-hls_segment_type", "fmp4") {
		t.Errorf("remux fMP4 args missing -hls_segment_type fmp4: %v", rem)
	}
	if !hasPair(rem, "-hls_fmp4_init_filename", InitSegmentName) {
		t.Errorf("remux fMP4 args missing init filename: %v", rem)
	}
	if !hasPair(rem, "-hls_segment_filename", "/s/"+SegmentPatternFMP4) {
		t.Errorf("remux fMP4 args missing .m4s segment pattern: %v", rem)
	}
	// The MPEG-TS remux is unchanged (no init filename, mpegts, .ts).
	ts := RemuxArgs(RemuxJob{SourcePath: "/in.mkv", OutputDir: "/s"})
	if !hasPair(ts, "-hls_segment_type", "mpegts") || hasFlag(ts, "-hls_fmp4_init_filename") {
		t.Errorf("mpegts remux args changed: %v", ts)
	}

	// A copy-video + transcode-audio transcode (Video.Copy + FMP4) copies the video
	// and re-encodes audio to AAC, delivered as fMP4.
	tc := TranscodeArgs(TranscodeJob{
		SourcePath: "/in.mkv", OutputDir: "/s",
		Video: VideoPlan{Copy: true, Codec: "hevc"},
		Audio: AudioPlan{}, HasAudio: true, FMP4: true,
	})
	if !hasPair(tc, "-c:v", "copy") {
		t.Errorf("copy-video transcode did not copy the video: %v", tc)
	}
	if !hasPair(tc, "-c:a", audioEncoderAAC) {
		t.Errorf("copy-video transcode did not re-encode audio to aac: %v", tc)
	}
	if !hasPair(tc, "-hls_segment_type", "fmp4") || !hasPair(tc, "-hls_fmp4_init_filename", InitSegmentName) {
		t.Errorf("copy-video transcode is not fMP4: %v", tc)
	}

	// A demuxed audio rendition carrying InitName is fMP4 too (matches the variant).
	ar := AudioRenditionArgs(AudioRenditionJob{
		SourcePath: "/in.mkv", OutputDir: "/s", AudioStreamIndex: 1,
		PlaylistName: AudioRenditionPlaylist("abc"), SegmentPattern: AudioRenditionSegmentPatternFMP4("abc"),
		InitName: AudioRenditionInit("abc"),
	})
	if !hasPair(ar, "-hls_segment_type", "fmp4") || !hasPair(ar, "-hls_fmp4_init_filename", "audio_abc_init.mp4") {
		t.Errorf("audio rendition is not fMP4: %v", ar)
	}
	if !hasPair(ar, "-hls_segment_filename", "/s/audio_abc_%03d.m4s") {
		t.Errorf("audio rendition missing .m4s pattern: %v", ar)
	}
}

func TestPlanAudio(t *testing.T) {
	tests := []struct {
		name            string
		codec           string
		channels        int
		clientAAC       bool
		maxChannels     int
		wantCopy        bool
		wantDownmixToCh int
	}{
		{name: "aac within channel cap → copy", codec: "aac", channels: 2, clientAAC: true, maxChannels: 6, wantCopy: true},
		{name: "mp3 → re-encode to aac", codec: "mp3", channels: 2, clientAAC: true, maxChannels: 6, wantCopy: false},
		{name: "aac but client lacks aac → re-encode", codec: "aac", channels: 2, clientAAC: false, maxChannels: 6, wantCopy: false},
		{name: "aac over channel cap → re-encode + downmix", codec: "aac", channels: 6, clientAAC: true, maxChannels: 2, wantCopy: false, wantDownmixToCh: 2},
		{name: "no channel cap → copy aac", codec: "aac", channels: 8, clientAAC: true, maxChannels: 0, wantCopy: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := PlanAudio(tc.codec, tc.channels, tc.clientAAC, tc.maxChannels)
			if p.Copy != tc.wantCopy {
				t.Errorf("Copy = %v, want %v", p.Copy, tc.wantCopy)
			}
			if p.MaxChannels != tc.wantDownmixToCh {
				t.Errorf("MaxChannels = %d, want %d", p.MaxChannels, tc.wantDownmixToCh)
			}
		})
	}
}

// --- explicit audio -map (audio-streams/02) ---------------------------------

// ptrInt is a tiny helper for the optional AudioStreamIndex pointer field.
func ptrInt(n int) *int { return &n }

// countMap counts how many times "-map <spec>" appears in args.
func countMap(args []string, spec string) int {
	n := 0
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-map" && args[i+1] == spec {
			n++
		}
	}
	return n
}

// TestRemuxArgsMapsNegotiatedAudio: a multi-audio remux maps the negotiated audio
// Stream by its audio-relative index AND the video (any -map disables ffmpeg's
// implicit selection) — closing the reported-vs-audible divergence. A single-audio
// remux (nil index) maps nothing and stays byte-for-byte the copy-everything args.
func TestRemuxArgsMapsNegotiatedAudio(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath:       "/movies/Audio Movie (2021).mkv",
		OutputDir:        "/data/transcode/sess-a",
		AudioStreamIndex: ptrInt(1), // the 2nd audio Stream
	})
	if !hasPair(args, "-map", "0:v:0") {
		t.Errorf("missing -map 0:v:0 (video must be mapped once audio is); args: %v", args)
	}
	if !hasPair(args, "-map", "0:a:1") {
		t.Errorf("missing -map 0:a:1 (the negotiated audio Stream); args: %v", args)
	}
	if !hasPair(args, "-c", "copy") {
		t.Errorf("remux must still copy; args: %v", args)
	}

	// Single-audio (nil index): no -map at all — byte-for-byte the original args.
	single := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s"})
	if hasFlag(single, "-map") {
		t.Errorf("single-audio remux must emit no -map; args: %v", single)
	}
	baseline := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s"})
	if strings.Join(single, " ") != strings.Join(baseline, " ") {
		t.Errorf("nil-index remux args drifted from the baseline; %v", single)
	}
}

// TestTranscodeArgsMapsNegotiatedAudioReencode: a multi-audio transcode that
// re-encodes both tracks maps 0:v:0 + 0:a:N so the encoded output carries the
// negotiated audio, not ffmpeg's most-channels pick.
func TestTranscodeArgsMapsNegotiatedAudioReencode(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath:       "/m/Audio Movie.mkv",
		OutputDir:        "/s",
		Video:            VideoPlan{MaxHeight: 720},
		Audio:            AudioPlan{},
		HasAudio:         true,
		AudioStreamIndex: ptrInt(2),
	})
	if !hasPair(args, "-map", "0:v:0") {
		t.Errorf("missing -map 0:v:0; args: %v", args)
	}
	if !hasPair(args, "-map", "0:a:2") {
		t.Errorf("missing -map 0:a:2 (negotiated audio); args: %v", args)
	}
	if !hasPair(args, "-c:v", videoEncoderLibx264) || !hasPair(args, "-c:a", audioEncoderAAC) {
		t.Errorf("re-encode both tracks expected; args: %v", args)
	}
}

// TestTranscodeArgsMapsNegotiatedAudioCopy: the copy path (both tracks already
// HLS-friendly) still maps the negotiated audio + video on a multi-audio File.
func TestTranscodeArgsMapsNegotiatedAudioCopy(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath:       "/m/Audio Movie.mkv",
		OutputDir:        "/s",
		Video:            VideoPlan{Copy: true},
		Audio:            AudioPlan{Copy: true},
		HasAudio:         true,
		AudioStreamIndex: ptrInt(1),
	})
	if !hasPair(args, "-c:v", "copy") {
		t.Errorf("expected -c:v copy; args: %v", args)
	}
	if !hasPair(args, "-map", "0:v:0") || !hasPair(args, "-map", "0:a:1") {
		t.Errorf("copy path must still map 0:v:0 + 0:a:1; args: %v", args)
	}
}

// TestTranscodeArgsAudioOnlyMapsAudio: an audio-only (Music) transcode with a
// selected Stream maps 0:a:N but NO video (there is none; -vn drops it).
func TestTranscodeArgsAudioOnlyMapsAudio(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath:       "/m/album.flac",
		OutputDir:        "/s",
		AudioOnly:        true,
		HasAudio:         true,
		Audio:            AudioPlan{},
		AudioStreamIndex: ptrInt(0),
	})
	if !hasFlag(args, "-vn") {
		t.Errorf("audio-only must drop video with -vn; args: %v", args)
	}
	if hasPair(args, "-map", "0:v:0") {
		t.Errorf("audio-only must not map a video track; args: %v", args)
	}
	if !hasPair(args, "-map", "0:a:0") {
		t.Errorf("missing -map 0:a:0; args: %v", args)
	}
}

// TestTranscodeArgsBurnMapsSelectedAudio: audio selection composes with a subtitle
// burn-in — the burn path maps the CHOSEN audio (0:a:N), not all source audio
// (0:a), while still mapping the overlay output [v] (PRD user story 14).
func TestTranscodeArgsBurnMapsSelectedAudio(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath:       "/m/Audio Movie.mkv",
		OutputDir:        "/s",
		Video:            VideoPlan{Copy: true},
		Audio:            AudioPlan{Copy: true},
		HasAudio:         true,
		Burn:             &BurnSubtitle{StreamIndex: 0},
		AudioStreamIndex: ptrInt(1),
	})
	if !hasPair(args, "-map", "[v]") {
		t.Errorf("burn must map the overlay output [v]; args: %v", args)
	}
	if !hasPair(args, "-map", "0:a:1") {
		t.Errorf("burn+selection must map the chosen audio 0:a:1; args: %v", args)
	}
	if countMap(args, "0:a") != 0 {
		t.Errorf("burn+selection must NOT map all audio (0:a) when a Stream is chosen; args: %v", args)
	}
}

// TestTranscodeArgsNoAudioIndexUnchanged: a nil AudioStreamIndex leaves the args
// byte-for-byte the pre-audio-map path — single-audio Files never regress.
func TestTranscodeArgsNoAudioIndexUnchanged(t *testing.T) {
	job := TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video: VideoPlan{MaxHeight: 720}, Audio: AudioPlan{}, HasAudio: true,
	}
	withField := TranscodeArgs(job) // AudioStreamIndex nil
	if hasFlag(withField, "-map") {
		t.Errorf("single-audio transcode must emit no -map; args: %v", withField)
	}
}

// --- demuxed multi-audio layout (audio-streams/03) ---

// TestRemuxArgsVideoOnly: the demuxed video variant copies ONLY the video
// (-map 0:v:0 -an -c copy) — no audio in the variant, since each audio Stream
// rides as its own in-band rendition. VideoOnly wins over any AudioStreamIndex.
func TestRemuxArgsVideoOnly(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath: "/movies/Audio Movie (2021).mkv",
		OutputDir:  "/s",
		VideoOnly:  true,
	})
	if !hasPair(args, "-map", "0:v:0") {
		t.Errorf("video-only remux must map the video 0:v:0; args: %v", args)
	}
	if !hasFlag(args, "-an") {
		t.Errorf("video-only remux must drop audio with -an; args: %v", args)
	}
	if countMap(args, "0:a:0") != 0 {
		t.Errorf("video-only remux must map NO audio; args: %v", args)
	}
	if !hasPair(args, "-c", "copy") {
		t.Errorf("video variant is still a copy (-c copy); args: %v", args)
	}
	if last := args[len(args)-1]; last != "/s/"+PlaylistName {
		t.Errorf("video variant still writes the standard playlist; got %q", last)
	}
}

// TestTranscodeArgsVideoOnly: a demuxed video transcode re-encodes video but drops
// audio (-an) and emits no audio codec/map — the audio is delivered as renditions.
func TestTranscodeArgsVideoOnly(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv",
		OutputDir:  "/s",
		Video:      VideoPlan{MaxHeight: 720},
		Audio:      AudioPlan{MaxChannels: 2},
		HasAudio:   true,
		VideoOnly:  true,
	})
	if !hasPair(args, "-c:v", videoEncoderLibx264) {
		t.Errorf("video-only transcode still re-encodes video; args: %v", args)
	}
	if !hasFlag(args, "-an") {
		t.Errorf("video-only transcode must drop audio with -an; args: %v", args)
	}
	if hasFlag(args, "-c:a") {
		t.Errorf("video-only transcode must emit no audio codec; args: %v", args)
	}
	if countMap(args, "0:a") != 0 || countMap(args, "0:a:0") != 0 {
		t.Errorf("video-only transcode must map no audio; args: %v", args)
	}
}

// TestAudioRenditionArgsCopy: a codec-compatible rendition stream-copies the chosen
// audio Stream (-map 0:a:N -vn -c:a copy) into its own namespaced HLS playlist +
// segments within the shared scratch dir.
func TestAudioRenditionArgsCopy(t *testing.T) {
	args := AudioRenditionArgs(AudioRenditionJob{
		SourcePath:       "/movies/Audio Movie (2021).mkv",
		OutputDir:        "/data/sess-1",
		AudioStreamIndex: 1,
		Copy:             true,
		PlaylistName:     AudioRenditionPlaylist("abc"),
		SegmentPattern:   AudioRenditionSegmentPattern("abc"),
	})
	if !hasPair(args, "-i", "/movies/Audio Movie (2021).mkv") {
		t.Errorf("missing -i <source>; args: %v", args)
	}
	if !hasFlag(args, "-vn") {
		t.Errorf("audio rendition must drop video with -vn; args: %v", args)
	}
	if !hasPair(args, "-map", "0:a:1") {
		t.Errorf("audio rendition must map the chosen Stream 0:a:1; args: %v", args)
	}
	if !hasPair(args, "-c:a", "copy") {
		t.Errorf("compatible-codec rendition must stream-copy; args: %v", args)
	}
	if hasFlag(args, "-ac") {
		t.Errorf("a copy must not downmix; args: %v", args)
	}
	if last := args[len(args)-1]; last != "/data/sess-1/audio_abc.m3u8" {
		t.Errorf("rendition playlist = %q, want the namespaced audio_abc.m3u8", last)
	}
	if !hasPair(args, "-hls_segment_filename", "/data/sess-1/audio_abc_%03d.ts") {
		t.Errorf("rendition segments not namespaced under scratch; args: %v", args)
	}
	if !hasPair(args, "-f", "hls") || !hasPair(args, "-hls_playlist_type", "vod") {
		t.Errorf("rendition must emit the same HLS VOD delivery; args: %v", args)
	}
}

// TestAudioRenditionArgsAAC: an incompatible-codec rendition (DTS, TrueHD)
// re-encodes to AAC with the channel-cap downmix, NOT a copy.
func TestAudioRenditionArgsAAC(t *testing.T) {
	args := AudioRenditionArgs(AudioRenditionJob{
		SourcePath:       "/m/x.mkv",
		OutputDir:        "/s",
		AudioStreamIndex: 2,
		Copy:             false,
		MaxChannels:      2,
		PlaylistName:     AudioRenditionPlaylist("dts"),
		SegmentPattern:   AudioRenditionSegmentPattern("dts"),
	})
	if !hasPair(args, "-map", "0:a:2") {
		t.Errorf("must map the chosen Stream 0:a:2; args: %v", args)
	}
	if !hasPair(args, "-c:a", audioEncoderAAC) {
		t.Errorf("incompatible-codec rendition must re-encode to AAC; args: %v", args)
	}
	if hasPair(args, "-c:a", "copy") {
		t.Errorf("incompatible-codec rendition must not copy; args: %v", args)
	}
	if !hasPair(args, "-ac", "2") {
		t.Errorf("missing -ac 2 downmix; args: %v", args)
	}
}

// --- explicit video -map (selectable-video/01) ------------------------------

// argValue returns the argument immediately following flag (the flag's value), or ""
// when the flag is absent — used to inspect the -filter_complex graph string.
func argValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// TestRemuxArgsMapsSelectedVideo: a multi-video remux that shares ONE audio maps the
// negotiated video Stream (0:v:N) AND all source audio (0:a) — any -map disables
// ffmpeg's implicit selection, so the shared audio must be mapped or it is dropped.
func TestRemuxArgsMapsSelectedVideo(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath:       "/movies/Spider Noir.mkv",
		OutputDir:        "/s",
		VideoStreamIndex: ptrInt(1), // the 2nd video Stream (the B&W cut)
	})
	if !hasPair(args, "-map", "0:v:1") {
		t.Errorf("missing -map 0:v:1 (the negotiated video Stream); args: %v", args)
	}
	if !hasPair(args, "-map", "0:a") {
		t.Errorf("multi-video remux must map the shared audio (0:a); args: %v", args)
	}
	if !hasPair(args, "-c", "copy") {
		t.Errorf("remux must still copy; args: %v", args)
	}
}

// TestRemuxArgsMapsSelectedVideoAndAudio: a multi-video AND multi-audio muxed remux
// pins both — 0:v:N + 0:a:M — not the bare all-audio map.
func TestRemuxArgsMapsSelectedVideoAndAudio(t *testing.T) {
	args := RemuxArgs(RemuxJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		VideoStreamIndex: ptrInt(1), AudioStreamIndex: ptrInt(2),
	})
	if !hasPair(args, "-map", "0:v:1") || !hasPair(args, "-map", "0:a:2") {
		t.Errorf("must map 0:v:1 + 0:a:2; args: %v", args)
	}
	if countMap(args, "0:a") != 0 {
		t.Errorf("a chosen audio must map 0:a:2, never the bare all-audio 0:a; args: %v", args)
	}
}

// TestRemuxArgsVideoOnlyMapsSelectedVideo: the demuxed video variant maps the chosen
// video (0:v:N), not ffmpeg's implicit first, and still drops audio.
func TestRemuxArgsVideoOnlyMapsSelectedVideo(t *testing.T) {
	args := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s", VideoOnly: true, VideoStreamIndex: ptrInt(1)})
	if !hasPair(args, "-map", "0:v:1") {
		t.Errorf("video-only remux must map the chosen video 0:v:1; args: %v", args)
	}
	if !hasFlag(args, "-an") {
		t.Errorf("video-only remux must drop audio with -an; args: %v", args)
	}
}

// TestTranscodeArgsMapsSelectedVideo: a multi-video transcode that shares one audio
// maps the chosen video (0:v:N) and, because that turns off implicit selection, all
// source audio (0:a) — the re-encoded output carries the negotiated cut.
func TestTranscodeArgsMapsSelectedVideo(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath:       "/m/Spider Noir.mkv",
		OutputDir:        "/s",
		Video:            VideoPlan{MaxHeight: 1080},
		Audio:            AudioPlan{},
		HasAudio:         true,
		VideoStreamIndex: ptrInt(1),
	})
	if !hasPair(args, "-map", "0:v:1") {
		t.Errorf("missing -map 0:v:1 (the negotiated video Stream); args: %v", args)
	}
	if !hasPair(args, "-map", "0:a") {
		t.Errorf("a pinned video must map the shared audio (0:a) or it is dropped; args: %v", args)
	}
}

// TestTranscodeArgsMapsSelectedVideoCopy: the video-copy path (a decodable chosen cut)
// still maps 0:v:N + the shared audio.
func TestTranscodeArgsMapsSelectedVideoCopy(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video:            VideoPlan{Copy: true},
		Audio:            AudioPlan{Copy: true},
		HasAudio:         true,
		VideoStreamIndex: ptrInt(2),
	})
	if !hasPair(args, "-c:v", "copy") {
		t.Errorf("expected -c:v copy; args: %v", args)
	}
	if !hasPair(args, "-map", "0:v:2") || !hasPair(args, "-map", "0:a") {
		t.Errorf("copy path must map 0:v:2 + shared audio 0:a; args: %v", args)
	}
}

// TestTranscodeArgsBurnOverlaysSelectedVideo: a burn on a multi-video File overlays
// onto the CHOSEN video's [0:v:N] input, so the reported and burned video agree.
func TestTranscodeArgsBurnOverlaysSelectedVideo(t *testing.T) {
	args := TranscodeArgs(TranscodeJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s",
		Video:            VideoPlan{Copy: true},
		Audio:            AudioPlan{Copy: true},
		HasAudio:         true,
		Burn:             &BurnSubtitle{StreamIndex: 0},
		VideoStreamIndex: ptrInt(1),
	})
	fc := argValue(args, "-filter_complex")
	if !strings.Contains(fc, "[0:v:1]") {
		t.Errorf("burn on a multi-video File must overlay onto [0:v:1]; graph: %q", fc)
	}
}

// TestVideoMapByteForByteSingleVideo: a nil VideoStreamIndex leaves every path
// byte-for-byte the pre-selectable args — single-video Files never regress. The
// overlay graph in particular keeps its bare [0:v] input (not [0:v:0]).
func TestVideoMapByteForByteSingleVideo(t *testing.T) {
	// Plain remux: no -map at all.
	if base := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s"}); hasFlag(base, "-map") {
		t.Errorf("single-video remux must emit no -map; args: %v", base)
	}
	// Video-only remux with nil index: the implicit first video, 0:v:0.
	if vo := RemuxArgs(RemuxJob{SourcePath: "/m/x.mkv", OutputDir: "/s", VideoOnly: true}); !hasPair(vo, "-map", "0:v:0") {
		t.Errorf("nil-index video-only remux must map 0:v:0; args: %v", vo)
	}
	// Single-video single-audio transcode: no -map.
	tj := TranscodeArgs(TranscodeJob{SourcePath: "/m/x.mkv", OutputDir: "/s", Video: VideoPlan{MaxHeight: 720}, Audio: AudioPlan{}, HasAudio: true})
	if hasFlag(tj, "-map") {
		t.Errorf("single-video single-audio transcode must emit no -map; args: %v", tj)
	}
	// Nil-index burn: bare [0:v], never a numbered [0:v:N].
	burn := TranscodeArgs(TranscodeJob{SourcePath: "/m/x.mkv", OutputDir: "/s", Video: VideoPlan{Copy: true}, Audio: AudioPlan{Copy: true}, HasAudio: true, Burn: &BurnSubtitle{StreamIndex: 0}})
	fc := argValue(burn, "-filter_complex")
	if !strings.Contains(fc, "[0:v]") || strings.Contains(fc, "[0:v:") {
		t.Errorf("nil-index burn must overlay onto the bare [0:v]; graph: %q", fc)
	}
}

// TestReencodesReadsEveryWayToAskForAnEncode: a codec named for a stream by
// index (`-c:0 aac`) re-encodes it, and so does a filter with no codec named —
// ffmpeg cannot filter a copied stream, so it encodes with its default. Copies,
// subtitle and data conversions, bitstream filters and filter-thread counts do
// not.
func TestReencodesReadsEveryWayToAskForAnEncode(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"-i", "in", "-c", "copy", "out"}, false},
		{[]string{"-i", "in", "-c:v", "copy", "-c:a", "aac", "out"}, true},
		{[]string{"-i", "in", "-c:0", "aac", "out"}, true},
		{[]string{"-i", "in", "-codec:1", "libx264", "out"}, true},
		{[]string{"-i", "in", "-c:0", "copy", "-c:1", "copy", "out"}, false},
		{[]string{"-i", "in", "-c:v:0", "libx264", "out"}, true},
		{[]string{"-i", "in", "-vf", "scale=-2:720", "out"}, true},
		{[]string{"-i", "in", "-af", "volume=2", "out"}, true},
		{[]string{"-i", "in", "-filter:a", "loudnorm", "out"}, true},
		{[]string{"-i", "in", "-filter_complex", "[0:v]scale=640:-2[v]", "-map", "[v]", "out"}, true},
		{[]string{"-i", "in", "-lavfi", "anull", "out"}, true},
		{[]string{"-i", "in", "-c", "copy", "-c:s", "webvtt", "out"}, false},
		{[]string{"-i", "in", "-c", "copy", "-bsf:v", "h264_mp4toannexb", "out"}, false},
		{[]string{"-filter_threads", "2", "-i", "in", "-c", "copy", "out"}, false},
	}
	for _, c := range cases {
		if got := Reencodes(c.args); got != c.want {
			t.Errorf("Reencodes(%q) = %v, want %v", strings.Join(c.args, " "), got, c.want)
		}
	}
}

// TestThreeChannelSourceUsesLayoutFilter: ffmpeg 9's `-ac 3` resolves to the 2.1
// layout, which AAC cannot express as a standard channel_configuration, so it writes
// configuration 0 plus a PCE and every segment after the first is undecodable. A
// known 3-channel source with no cap therefore emits no -ac and relies on the layout
// filter, which encodes 3.0 as configuration 3. A client cap of 3 becomes -ac 2.
func TestThreeChannelSourceUsesLayoutFilter(t *testing.T) {
	args := AudioRenditionArgs(AudioRenditionJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s", SourceChannels: 3,
	})
	if hasFlag(args, "-ac") {
		t.Errorf("a 3-channel source with no cap must not emit -ac; args: %v", args)
	}
	if !hasPair(args, "-af", aacSafeLayoutsFilter) {
		t.Errorf("a 3-channel source with no cap must emit %q; args: %v", aacSafeLayoutsFilter, args)
	}
	capped := AudioRenditionArgs(AudioRenditionJob{
		SourcePath: "/m/x.mkv", OutputDir: "/s", SourceChannels: 6, MaxChannels: 3,
	})
	if !hasPair(capped, "-ac", "2") {
		t.Errorf("a client cap of 3 must become -ac 2; args: %v", capped)
	}
}

// TestAudioRenditionThreeChannelSegmentsDecodeAlone runs the real ffmpeg on a 3.0
// source and checks that a segment other than the first decodes on its own, which is
// what a resuming player does.
func TestAudioRenditionThreeChannelSegmentsDecodeAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: runs ffmpeg; skipped under -short")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}
	dir := t.TempDir()
	args := AudioRenditionArgs(AudioRenditionJob{
		SourcePath: "anullsrc=channel_layout=3.0:sample_rate=48000", OutputDir: dir,
		SourceChannels: 3,
		PlaylistName:   AudioRenditionPlaylist("a1"),
		SegmentPattern: AudioRenditionSegmentPattern("a1"),
	})
	// Feed the synthetic source through lavfi: swap the input and bound its length.
	var full []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-i" && args[i+1] == "anullsrc=channel_layout=3.0:sample_rate=48000" {
			full = append(full, "-f", "lavfi", "-t", "10", "-i", args[i+1])
			i++
			continue
		}
		full = append(full, args[i])
	}
	if out, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, full...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s\nargs: %v", err, out, full)
	}
	seg := filepath.Join(dir, "audio_a1_001.ts")
	if _, err := os.Stat(seg); err != nil {
		t.Fatalf("segment 001 not written: %v (args: %v)", err, full)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=channels", "-of", "csv=p=0", seg).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe failed: %v\n%s", err, out)
	}
	if n, _ := strconv.Atoi(strings.Fields(string(out) + " 0")[0]); n <= 0 {
		t.Errorf("segment 001 probed with %q channels; it cannot be decoded on its own", strings.TrimSpace(string(out)))
	}
	if msg, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-xerror", "-i", seg, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Errorf("segment 001 does not decode alone: %v\n%s", err, msg)
	}
}

// TestAllHardwareScaleFiltersGuardAgainstUpscaling pins that every hardware scale
// filter (VAAPI, QSV, VideoToolbox, CUDA) uses a min(H,ih) guard rather than a
// fixed -2:H height, so a source shorter than MaxHeight is never upscaled even
// when a caller passes a ceiling height (e.g. unprobed Online or multi-part runs).
func TestAllHardwareScaleFiltersGuardAgainstUpscaling(t *testing.T) {
	for _, tc := range []struct {
		accel  Accel
		wantVF string
	}{
		{AccelCPU, "scale=-2:'min(2160,ih)'"},
		{AccelVAAPI, "format=nv12,hwupload,scale_vaapi=-2:'min(2160,ih)'"},
		{AccelQSV, "format=nv12,hwupload,scale_qsv=-2:'min(2160,ih)'"},
		{AccelVideoToolbox, "scale_vt=-2:'min(2160,ih)'"},
		{AccelNVENC, "scale_cuda=-2:'min(2160,ih)':format=nv12"},
	} {
		t.Run(string(tc.accel), func(t *testing.T) {
			args := TranscodeArgs(TranscodeJob{
				SourcePath: "/m/x.mkv", OutputDir: "/s",
				Video: VideoPlan{MaxHeight: 2160},
				Accel: tc.accel,
			})
			if vf := valueOf(args, "-vf"); vf != tc.wantVF {
				t.Errorf("TranscodeArgs(%q) -vf = %q, want %q", tc.accel, vf, tc.wantVF)
			}
		})
	}
}

// TestVideoToolboxScaleFilterNeverUpscales runs the real ffmpeg with
// AccelVideoToolbox on a 640x480 H.264 clip and verifies that scale_vt=-2:'min(H,ih)'
// leaves the picture at 640x480 under a 1080p cap (never upscaling to 1440x1080)
// and downscales it to 480x360 under a 360p cap.
func TestVideoToolboxScaleFilterNeverUpscales(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: runs ffmpeg; skipped under -short")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("VideoToolbox is macOS-only")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src_480p.mp4")
	if out, err := exec.Command("ffmpeg", "-nostdin", "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=640x480:duration=1:rate=24",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src).CombinedOutput(); err != nil {
		t.Skipf("480p fixture gen failed: %v\n%s", err, out)
	}
	// Verify VideoToolbox decode+encode is usable in this environment (no -vf);
	// skip cleanly on hosts/sandboxes without IOSurface access, while still failing
	// if scale_vt rejects our expression when VideoToolbox IS available.
	if out, err := exec.Command("ffmpeg", "-nostdin", "-y", "-loglevel", "error",
		"-hwaccel", "videotoolbox", "-hwaccel_output_format", "videotoolbox_vld",
		"-i", src, "-frames:v", "1", "-c:v", videoEncoderVideoToolbox, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Skipf("VideoToolbox unavailable in this environment: %v\n%s", err, out)
	}

	for _, tc := range []struct {
		name      string
		maxHeight int
		wantSize  string
	}{
		{"cap_above_source_does_not_upscale", 1080, "640,480"},
		{"cap_below_source_downscales", 360, "480,360"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outDir := filepath.Join(dir, tc.name)
			if err := os.Mkdir(outDir, 0o755); err != nil {
				t.Fatal(err)
			}
			args := TranscodeArgs(TranscodeJob{
				SourcePath: src, OutputDir: outDir,
				Video: VideoPlan{MaxHeight: tc.maxHeight},
				Accel: AccelVideoToolbox,
			})
			if out, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg failed: %v\n%s\nargs: %v", err, out, args)
			}
			seg := filepath.Join(outDir, "segment000.ts")
			probed, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
				"-show_entries", "stream=width,height", "-of", "csv=p=0", seg).CombinedOutput()
			if err != nil {
				t.Fatalf("ffprobe failed: %v\n%s", err, probed)
			}
			if got := strings.TrimSpace(string(probed)); got != tc.wantSize {
				t.Errorf("encoded dimensions = %q, want %q (args: %v)", got, tc.wantSize, args)
			}
		})
	}
}

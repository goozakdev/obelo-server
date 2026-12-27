package playback

import (
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/transcode"
)

// obelo-server-9hug: partsApproved must compare the mapped audio stream's codec
// across all parts and reject duplicate Stream.Index values within a part.

func TestMultiPartMismatchedAudioCodecEscalatesToTranscode(t *testing.T) {
	p1 := partOf("a", 1, partVideo{720, true})
	p2 := partOf("b", 2, partVideo{720, true})
	p2.Streams[1].Codec = "ac3"
	p2.AudioCodec = "ac3"

	svc := NewService(ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})}, nil, "", Governance{})
	svc.SetCanTranscode(true)
	req := d35Request()
	req.Profile.AudioCodecs = []string{"aac", "ac3"}
	req.Scope.MaxResolution = ""

	dec := negotiateOK(t, svc, req)
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier %s videoCopy %v, want video-encoding transcode when audio codecs differ across parts (aac vs ac3)", dec.Tier, dec.VideoCopy)
	}

	job := transcodeJobPlan(req.Profile, req.Constraints, dec)
	if len(job.Parts) != 2 {
		t.Fatalf("len(job.Parts) = %d, want 2 (multi-input concat filtergraph)", len(job.Parts))
	}
	if job.Audio.Copy {
		t.Errorf("job.Audio.Copy = true, want false for multi-input concat filtergraph")
	}
}

func TestMultiPartMismatchedAudioCodecContainerMismatchEscalatesInSelectEdition(t *testing.T) {
	p1 := partOf("a", 1, partVideo{720, true})
	p2 := partOf("b", 2, partVideo{720, true})
	p2.Streams[1].Codec = "ac3"
	p2.AudioCodec = "ac3"
	ed := store.Edition{ID: "e1", Files: []store.File{p1, p2}}

	// Client supports mp4 only (not mkv), so Negotiate fails with ReasonContainer.
	profile := DeviceProfile{
		Containers:       []string{"mp4"},
		VideoCodecs:      []VideoCodecSupport{{Codec: "h264", MaxResolution: "1080p"}},
		AudioCodecs:      []string{"aac", "ac3"},
		MaxAudioChannels: 8,
	}
	dec, unsup := SelectEdition(profile, Constraints{}, []store.Edition{ed}, "")
	if unsup != nil {
		t.Fatalf("SelectEdition returned unsupported: %+v", unsup)
	}
	if dec.Tier != TierTranscode {
		t.Errorf("SelectEdition tier = %s, want transcode when multi-part audio codecs differ", dec.Tier)
	}
}

func TestMultiPartDemuxedAudioCodecMismatchEscalatesAndUsesFiltergraph(t *testing.T) {
	p1 := partOf("a", 1, partVideo{720, true})
	p2 := partOf("b", 2, partVideo{720, true})
	p1.Streams = append(p1.Streams, store.Stream{ID: "aa1", Index: 2, Kind: "audio", Codec: "ac3", Channels: 2, Language: "fra"})
	p2.Streams = append(p2.Streams, store.Stream{ID: "ba1", Index: 2, Kind: "audio", Codec: "eac3", Channels: 2, Language: "fra"})

	svc := NewService(ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})}, nil, "", Governance{})
	svc.SetCanTranscode(true)
	req := d35Request()
	req.Profile.AudioCodecs = []string{"aac", "ac3", "eac3"}
	req.Scope.MaxResolution = ""

	dec := negotiateOK(t, svc, req)
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier %s videoCopy %v, want transcode when secondary demuxed audio codec differs", dec.Tier, dec.VideoCopy)
	}

	primary, cpuFallback, audioRendition := svc.hlsArgsBuilders(req.Profile, req.Constraints, dec, nil)
	if cpuFallback != nil {
		t.Errorf("expected nil cpuFallback for CPU-pinned multi-input concat")
	}
	vArgs := strings.Join(primary("/scratch/s1", transcode.SeekOffset{}), " ")
	if strings.Contains(vArgs, "-f concat") || !strings.Contains(vArgs, "concat=n=2:v=1:a=0[v]") {
		t.Errorf("demuxed multi-part video args should use video-only concat filtergraph: %s", vArgs)
	}
	if audioRendition == nil {
		t.Fatal("expected demuxed audioRendition builder")
	}
	aArgs := strings.Join(audioRendition("aa1", "/scratch/s1", transcode.SeekOffset{}), " ")
	if strings.Contains(aArgs, "-f concat") || !strings.Contains(aArgs, "concat=n=2:v=0:a=1[a]") {
		t.Errorf("demuxed multi-part audio rendition should use audio concat filtergraph: %s", aArgs)
	}
}

func TestMultiPartDuplicateStreamIndexIsRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(p1, p2 *store.File)
	}{
		{
			name: "all-zero indexes",
			mutate: func(p1, p2 *store.File) {
				for i := range p1.Streams {
					p1.Streams[i].Index = 0
				}
				for i := range p2.Streams {
					p2.Streams[i].Index = 0
				}
			},
		},
		{
			name: "duplicate video indexes",
			mutate: func(p1, p2 *store.File) {
				p1.Streams = []store.Stream{
					{ID: "av0", Index: 0, Kind: "video", Codec: "h264", Height: 720, IsDefault: true},
					{ID: "av1", Index: 0, Kind: "video", Codec: "h264", Height: 720},
					{ID: "aa0", Index: 1, Kind: "audio", Codec: "aac", Channels: 2, IsDefault: true},
				}
				p2.Streams = []store.Stream{
					{ID: "bv0", Index: 0, Kind: "video", Codec: "h264", Height: 2160, IsDefault: true},
					{ID: "bv1", Index: 0, Kind: "video", Codec: "h264", Height: 720},
					{ID: "ba0", Index: 1, Kind: "audio", Codec: "aac", Channels: 2, IsDefault: true},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p1 := partOf("a", 1, partVideo{720, true})
			p2 := partOf("b", 2, partVideo{720, true})
			tc.mutate(&p1, &p2)

			dec := multiPartNegotiate(t, p1, p2)
			if dec.Tier != TierTranscode || dec.VideoCopy {
				t.Errorf("tier %s videoCopy %v, want transcode when Stream.Index has duplicates", dec.Tier, dec.VideoCopy)
			}
		})
	}
}

func TestMultiPartMismatchedLayoutUsesFiltergraphAndSelectsApprovedPartVideo(t *testing.T) {
	// Alpha case from obelo-server-woxh: part 1 is V(720p)+A, part 2 is V(2160p)+V(720p)+A.
	p1 := partOf("a", 1, partVideo{720, true})
	p1.Width, p1.Streams[0].Width = 1280, 1280
	p2 := partOf("b", 2, partVideo{2160, false}, partVideo{720, true})
	p2.Streams[0].Width = 3840
	p2.Streams[1].Width = 1280

	svc := NewService(ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})}, nil, "", Governance{Accel: transcode.AccelVideoToolbox})
	svc.SetCanTranscode(true)
	req := d35Request()
	dec := negotiateOK(t, svc, req)
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier %s videoCopy %v, want transcode", dec.Tier, dec.VideoCopy)
	}

	clamped, _ := clampToCeiling(req.Constraints, req.Scope)
	primary, cpuFallback, _ := svc.hlsArgsBuilders(req.Profile, clamped, dec, nil)
	if cpuFallback != nil {
		t.Errorf("expected nil cpuFallback for multi-input concat job")
	}
	args := strings.Join(primary(t.TempDir(), transcode.SeekOffset{}), " ")
	if strings.Contains(args, "-f concat") {
		t.Errorf("mismatched layout must not use concat demuxer: %s", args)
	}
	// Part 2's decodable 720p stream is at video-relative index 1 ([1:v:1]).
	if !strings.Contains(args, "[1:v:1]") {
		t.Errorf("expected part 2's 720p video stream [1:v:1] to be selected: %s", args)
	}
	if !strings.Contains(args, "concat=n=2:v=1:a=1[v][a]") {
		t.Errorf("expected concat filtergraph: %s", args)
	}
}

func TestMultiPartMixedVideoCodecsUsesFiltergraph(t *testing.T) {
	// obelo-server-kcgc: part 1 is H.264 720p, part 2 is HEVC 720p, client decodes both.
	p1 := partOf("a", 1, partVideo{720, true})
	p1.Width, p1.Streams[0].Width = 1280, 1280
	p2 := partOf("b", 2, partVideo{720, true})
	p2.Width, p2.Streams[0].Width = 1280, 1280
	p2.VideoCodec, p2.Streams[0].Codec = "hevc", "hevc"

	svc := NewService(ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})}, nil, "", Governance{})
	svc.SetCanTranscode(true)
	req := d35Request()
	req.Scope.MaxResolution = ""
	req.Profile.VideoCodecs = []VideoCodecSupport{
		{Codec: "h264", MaxResolution: "2160p"},
		{Codec: "hevc", MaxResolution: "2160p"},
	}
	dec := negotiateOK(t, svc, req)
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier %s videoCopy %v, want transcode for mixed H.264/HEVC parts", dec.Tier, dec.VideoCopy)
	}
	primary, _, _ := svc.hlsArgsBuilders(req.Profile, req.Constraints, dec, nil)
	args := strings.Join(primary(t.TempDir(), transcode.SeekOffset{}), " ")
	if strings.Contains(args, "-f concat") {
		t.Errorf("mixed video codecs must not use concat demuxer: %s", args)
	}
	if !strings.Contains(args, "scale=1280:720:force_original_aspect_ratio=decrease") || !strings.Contains(args, "concat=n=2:v=1:a=1[v][a]") {
		t.Errorf("expected normalized multi-input concat filtergraph: %s", args)
	}
}

func TestMultiPartUniformTranscodeKeepsConcatDemuxer(t *testing.T) {
	// Identical layout, codecs, dimensions, and channels across parts, transcoded
	// due to a bitrate cap: stays on the fast concat demuxer (eligible for HW accel).
	p1 := partOf("a", 1, partVideo{1080, true})
	p1.Width, p1.Streams[0].Width, p1.Bitrate = 1920, 1920, 10_000_000
	p2 := partOf("b", 2, partVideo{1080, true})
	p2.Width, p2.Streams[0].Width, p2.Bitrate = 1920, 1920, 10_000_000

	svc := NewService(ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})}, nil, "", Governance{Accel: transcode.AccelVideoToolbox})
	svc.SetCanTranscode(true)
	req := d35Request()
	req.Constraints.MaxBitrate = 2_000_000
	dec := negotiateOK(t, svc, req)
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier %s videoCopy %v, want bitrate-capped transcode", dec.Tier, dec.VideoCopy)
	}
	primary, cpuFallback, _ := svc.hlsArgsBuilders(req.Profile, req.Constraints, dec, nil)
	if cpuFallback == nil {
		t.Errorf("uniform multi-part HW transcode should retain CPU fallback")
	}
	args := strings.Join(primary(t.TempDir(), transcode.SeekOffset{}), " ")
	if !strings.Contains(args, "-f concat -safe 0 -i") {
		t.Errorf("uniform multi-part transcode should keep concat demuxer: %s", args)
	}
}

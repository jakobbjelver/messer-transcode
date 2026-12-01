package planner

import (
	"testing"

	"github.com/jakobbjelver/messer-transcode/internal/media"
)

// The 480p rung is 960 kbps, and this library's SD masters miss the quality
// floor at it by 12–24 points: four 60 s windows from two shows, measured
// 2026-12-01 with the node's own encoder flags, scored VMAF 68.0, 74.8, 79.3 and
// 80.1 against a 91.9 floor. No affordable rung serves them — the sources are
// ~1,184 kbps, so anything higher would be an upward encode — and each one cost
// the window a minute of sampling to be parked. The class is skipped instead.
func TestLowResIsSkippedNotSampled(t *testing.T) {
	cfg := exampleConfig(t)

	for _, tc := range []struct {
		name   string
		facts  media.Facts
		want   string
		code   string
		target int
	}{
		{
			name:  "480p H.264 is skipped, not sampled at the bottom rung",
			facts: media.Facts{Width: 854, Height: 480, Codec: "h264", BitrateKbps: 3400},
			want:  "skip", code: "R_SD_UNSERVED",
		},
		{
			name:  "a letterboxed 480p frame is still 480p",
			facts: media.Facts{Width: 854, Height: 360, Codec: "h264", BitrateKbps: 3400},
			want:  "skip", code: "R_SD_UNSERVED",
		},
		{
			// Revolutionary Road, 2026-12-01: 1.85 GB reclaimed at VMAF 94.13.
			name:  "a letterboxed 720p frame is still 720p and still worth the encode",
			facts: media.Facts{Width: 1280, Height: 544, Codec: "h264", BitrateKbps: 5262},
			want:  "encode", code: "R_H264_ENCODE", target: 2700,
		},
		{
			name:  "a probe with no dimensions is not classified by a number nobody measured",
			facts: media.Facts{Codec: "h264", BitrateKbps: 3400},
			want:  "skip", code: "R_NO_RULE",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := Decide(cfg, tc.facts)
			if v.Decision != tc.want || v.Code != tc.code {
				t.Fatalf("Decide = %s/%s, want %s/%s (%s)", v.Decision, v.Code, tc.want, tc.code, v.Reason)
			}
			if tc.target != 0 && v.TargetKbps != tc.target {
				t.Fatalf("target = %d kbps, want %d", v.TargetKbps, tc.target)
			}
		})
	}
}

// A low-res file with lossless audio still gets its audio fixed: the remux rules
// sit above the low-res skip, so the class is not skipped wholesale.
func TestLowResStillGetsItsAudioRemuxed(t *testing.T) {
	cfg := exampleConfig(t)
	v := Decide(cfg, media.Facts{
		Width: 854, Height: 480, Codec: "h264", BitrateKbps: 3400,
		AudioTracks: 2, AudioCodecs: []string{"dts", "ac3"},
	})
	if v.Decision != "remux" || v.Code != "R_AUDIO_NEEDS_EAC3" {
		t.Fatalf("Decide = %s/%s, want remux/R_AUDIO_NEEDS_EAC3 (%s)", v.Decision, v.Code, v.Reason)
	}
}

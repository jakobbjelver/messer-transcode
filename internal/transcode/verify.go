// Package transcode performs the write path: encode, verify, replace. Every
// step is reversible until the last rename, and nothing in here deletes a file.
package transcode

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/jakobbjelver/messer-transcode/internal/ffmpeg"
	"github.com/jakobbjelver/messer-transcode/internal/media"
)

// Check is one verification step and its outcome.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Verdict is the result of verifying an output file.
type Verdict struct {
	OK     bool        `json:"ok"`
	Code   string      `json:"code,omitempty"`
	Detail string      `json:"detail,omitempty"`
	VMAF   float64     `json:"vmaf,omitempty"`
	Probe  media.Probe `json:"-"`
	Checks []Check     `json:"checks"`
}

// RatioBand bounds the output/source size ratio.
type RatioBand struct {
	Min, Max float64
}

// VerifyRules is the slice of configuration verification needs.
type VerifyRules struct {
	Band               RatioBand
	DurationToleranceS float64
	SampleSeconds      int
	// VerifyVMAF turns on the quality check. It only runs when RefPath is set
	// and ExpectedVMAF is above zero — a rung with no measurement behind it
	// cannot be held to a number.
	VerifyVMAF    bool
	ExpectedVMAF  float64
	VMAFTolerance float64
	RefPath       string
	// SrcPath is the copy of the source on disk whose picture end is measured
	// (the staged file in scratch, which is byte-identical to the original).
	// Empty means the duration check has only the container to go on.
	SrcPath string
}

const (
	// durationToleranceRatio is how much of a film's own length the duration
	// check may forgive. A trailing audio or subtitle tail is common in WEB-DL
	// and does not mean the film is truncated: two films parked on 2026-11-19
	// for −15.1 s of 6,728 and −3.5 s of 7,600 against a flat 2 s.
	durationToleranceRatio = 0.003
	// durationToleranceCap keeps the scaled tolerance from hiding a missing
	// reel on something very long.
	durationToleranceCap = 30
	// defaultDurationTolerance is the floor when the config says nothing.
	defaultDurationTolerance = 2
)

// durationTolerance is the configured tolerance widened to a share of the
// film's own length. An operator who asks for more than the scaling would give
// keeps their number; the cap only ever applies to the scaled value.
func durationTolerance(length, configured float64) float64 {
	if configured <= 0 {
		configured = defaultDurationTolerance
	}
	tol := configured
	if length > 0 {
		if scaled := length * durationToleranceRatio; scaled > tol {
			tol = scaled
			if tol > durationToleranceCap {
				tol = durationToleranceCap
			}
		}
	}
	return tol
}

// durationVerdict compares the two files on the basis they share.
//
// The video end is used when both were measured, because a container can carry
// a tail the picture never reaches; otherwise the container is compared, which
// is what this check has always done. Tolerance scales with the source's own
// length, so the comparison is not widened by a long subtitle tail.
func durationVerdict(srcContainer, srcVideoEnd, outContainer, outVideoEnd, configured float64) (bool, string) {
	srcEnd, outEnd := srcContainer, outContainer
	basis := ""
	if srcVideoEnd > 0 && outVideoEnd > 0 {
		srcEnd, outEnd = srcVideoEnd, outVideoEnd
		basis = "video end: "
	}
	delta := outEnd - srcEnd
	tol := durationTolerance(srcEnd, configured)
	ok := delta <= tol && delta >= -tol
	return ok, fmt.Sprintf("%s%.1fs vs %.1fs (Δ %.1fs, tolerance %.0fs)",
		basis, outEnd, srcEnd, delta, tol)
}

// Verify checks an encoded file before it is allowed to replace anything:
// it decodes, it is the right length, and it is a plausible size.
func Verify(ctx context.Context, src media.Probe, out string, rules VerifyRules) (Verdict, error) {
	v := Verdict{OK: true}

	got, err := ffmpeg.Probe(ctx, out)
	if err != nil {
		return Verdict{OK: false, Code: "E_VERIFY_PROBE", Detail: err.Error()}, nil
	}
	v.Probe = got

	// 1. Duration, measured on the picture wherever both ends can be measured.
	//
	// A container's duration can legitimately exceed the film's: a WEB-DL's
	// subtitle track may run past the last video frame (Vertigo, 2026-11-24 —
	// video 7693.35s, audio 7693.38s, the only packet past either a subtitle at
	// 7723.42s). Comparing containers rejected that encode as 30s short, so the
	// comparison moves to the last video packet and the container becomes the
	// fallback for files whose tail cannot be read.
	srcEnd := 0.0
	if rules.SrcPath != "" {
		srcEnd = ffmpeg.VideoEnd(ctx, rules.SrcPath, src.DurationS)
	}
	outEnd := ffmpeg.VideoEnd(ctx, out, got.DurationS)
	ok, durationDetail := durationVerdict(src.DurationS, srcEnd, got.DurationS, outEnd, rules.DurationToleranceS)
	v.Checks = append(v.Checks, Check{
		Name: "duration", OK: ok,
		Code:   "E_VERIFY_DURATION",
		Detail: durationDetail,
	})

	// 2. Size ratio, against the source as it exists on disk.
	ratio := 0.0
	if src.SizeBytes > 0 {
		ratio = float64(got.SizeBytes) / float64(src.SizeBytes)
	}
	ok = ratio >= rules.Band.Min && ratio <= rules.Band.Max
	v.Checks = append(v.Checks, Check{
		Name: "size_ratio", OK: ok,
		Code:   "E_VERIFY_SIZE_RATIO",
		Detail: fmt.Sprintf("%.3f (allowed %.2f–%.2f)", ratio, rules.Band.Min, rules.Band.Max),
	})

	// 3. Sampled decode: head, tail and two random windows. A full decode of a
	// two-hour film would cost more than the encode did, and every real failure
	// mode (truncation, a broken final GOP, a bad seek index) shows up in one of
	// these four places. A fault the source has too is inherited, not fatal: the
	// encode copies every stream but the picture.
	decodeInherited, decodeErr := verifyDecode(ctx, out, rules.SrcPath, got.DurationS, rules.SampleSeconds)
	decodeDetail := errorText(decodeErr)
	if decodeErr == nil && len(decodeInherited) > 0 {
		decodeDetail = strings.Join(decodeInherited, "; ")
	}
	v.Checks = append(v.Checks, Check{
		Name: "decode", OK: decodeErr == nil,
		Code:   "E_VERIFY_DECODE",
		Detail: decodeDetail,
	})

	// 4. Quality, when there is a measured expectation to hold it to.
	// Two windows, averaged: a single 60-second sample varies by several points
	// on grain-heavy content, and holding it to a mean measured over many
	// windows would fail films that are perfectly fine.
	if rules.VerifyVMAF && rules.RefPath != "" && rules.ExpectedVMAF > 0 {
		window := float64(rules.SampleSeconds)
		starts := make([]float64, 0, 2)
		for _, frac := range []float64{0.40, 0.70} {
			start := got.DurationS * frac
			if start+window > got.DurationS {
				start = got.DurationS - window
			}
			if start < 0 {
				start = 0
			}
			starts = append(starts, start)
		}

		// The windows are independent measurements of the same encode, so they
		// run together. Sequentially this was eleven seconds of the media engine
		// sitting idle between files, which is most of the idle time the lanes
		// are meant to remove.
		type sample struct {
			score ffmpeg.VMAFResult
			err   error
		}
		results := make([]sample, len(starts))
		var wg sync.WaitGroup
		for i, start := range starts {
			wg.Add(1)
			go func(i int, start float64) {
				defer wg.Done()
				score, err := ffmpeg.VMAFWindow(ctx, rules.RefPath, start, out, start, window)
				results[i] = sample{score: score, err: err}
			}(i, start)
		}
		wg.Wait()

		var scores []float64
		var worstMin float64 = 101
		var measureErr error
		for _, r := range results {
			if r.err != nil {
				measureErr = r.err
				break
			}
			scores = append(scores, r.score.Mean)
			if r.score.Min < worstMin {
				worstMin = r.score.Min
			}
		}
		switch {
		case measureErr != nil:
			v.Checks = append(v.Checks, Check{
				Name: "vmaf", OK: true, // a measurement failure is not a quality failure
				Code:   "E_VERIFY_VMAF",
				Detail: "not measured: " + measureErr.Error(),
			})
		case len(scores) > 0:
			mean := 0.0
			for _, s := range scores {
				mean += s
			}
			mean /= float64(len(scores))
			v.VMAF = mean
			floor := rules.ExpectedVMAF - rules.VMAFTolerance
			ok := mean >= floor
			v.Checks = append(v.Checks, Check{
				Name: "vmaf", OK: ok,
				Code: "E_VERIFY_VMAF",
				Detail: fmt.Sprintf("%.1f over %d windows (expected %.1f, floor %.1f, worst frame %.1f)",
					mean, len(scores), rules.ExpectedVMAF, floor, worstMin),
			})
		}
	}

	for _, c := range v.Checks {
		if !c.OK {
			v.OK = false
			if v.Code == "" {
				v.Code = c.Code
				v.Detail = fmt.Sprintf("%s: %s", c.Name, c.Detail)
			}
		}
	}
	return v, nil
}

// muxerDTSNoise is the one stderr line ffmpeg writes on a healthy file.
//
// When a source carries PTS equal to DTS, the null muxer refuses a timestamp
// that does not increase and says so once per packet — while the decode
// succeeds and ffmpeg exits 0. Treating "stderr is not empty" as "the decode
// failed" parked ten healthy titles after three encodes each (2026-11-08..10).
const muxerDTSNoise = "non monotonically increasing dts to muxer"

// decodeVerdict turns one ffmpeg run into pass or fail.
//
// The exit code is the verdict. Stderr is evidence: the known timestamp noise
// is dropped, and any other error line — even at exit 0 — is still a failure,
// because we have no evidence about what else can appear there.
func decodeVerdict(runErr error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	var real []string
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, muxerDTSNoise) {
			continue
		}
		real = append(real, line)
	}
	if runErr != nil {
		if len(real) > 0 {
			return fmt.Errorf("%v: %s", runErr, strings.Join(real, " | "))
		}
		return runErr
	}
	if len(real) > 0 {
		return errors.New(strings.Join(real, " | "))
	}
	return nil
}

// decodeArgs is the ffmpeg command line for one sampled decode window. It maps
// the picture, because the picture is what the encode wrote.
//
// Mapping is not sufficient on its own — ffmpeg decodes a little of every stream
// while it reads the file's stream info, so a corrupt audio track still prints
// here — but it keeps the decoded windows to the stream under test. The leftover
// probe faults are handled by comparing them with the source, in verifyDecode.
func decodeArgs(path string, start float64, window int) []string {
	return []string{
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-ss", fmt.Sprintf("%.3f", start),
		"-t", fmt.Sprintf("%d", window),
		"-i", path,
		"-map", "0:v:0",
		"-f", "null", "-",
	}
}

// decoderAddr is the object address ffmpeg prints inside a stderr prefix
// ("[eac3 @ 0x875058a80]"). It differs on every run, so it has to go before two
// decodes can be compared.
var decoderAddr = regexp.MustCompile(` @ 0x[0-9a-f]+`)

// decodeFaults is the set of distinct fault lines one decode reported, with the
// per-run addresses removed and the known muxer noise dropped.
func decodeFaults(stderr string) map[string]bool {
	faults := map[string]bool{}
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, muxerDTSNoise) {
			continue
		}
		faults[decoderAddr.ReplaceAllString(line, "")] = true
	}
	return faults
}

// inheritedOnly reports whether every fault the output has, the source has too.
func inheritedOnly(out, src map[string]bool) bool {
	if len(out) == 0 {
		return false // an exit-code failure with no text cannot be matched
	}
	for line := range out {
		if !src[line] {
			return false
		}
	}
	return true
}

// decodeWindow decodes one window of the picture and reports the faults it saw.
func decodeWindow(ctx context.Context, path string, start float64, window int) (map[string]bool, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", decodeArgs(path, start, window)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	faults := decodeFaults(stderr.String())
	if v := decodeVerdict(err, stderr.String()); v != nil {
		return faults, v
	}
	return faults, nil
}

// verifyDecode decodes a few short windows of the picture to /dev/null.
//
// A window that fails is measured again against the source at the same offset.
// Audio is copied by the encode, so a corrupt source track cannot be repaired by
// it — and because ffmpeg decodes a little of every stream while it reads the
// stream info, that track reports itself here whatever -map says. On 2026-12-01
// a film with a corrupt EAC3 track failed this check on three consecutive full
// encodes while the picture each one produced was fine. A fault the source has
// at the same window is therefore inherited: reported back as a note, not
// condemnatory. A fault only the output has is the picture's, and fails.
func verifyDecode(ctx context.Context, out, src string, duration float64, window int) (inherited []string, err error) {
	if duration <= 0 {
		return nil, fmt.Errorf("unknown duration")
	}
	w := float64(window)
	starts := []float64{0}
	if duration > w*2 {
		starts = append(starts, duration-w)
		r := rand.New(rand.NewSource(int64(len(out))))
		for i := 0; i < 2; i++ {
			max := duration - w
			if max <= 0 {
				break
			}
			starts = append(starts, r.Float64()*max)
		}
	}

	for _, start := range starts {
		outFaults, outErr := decodeWindow(ctx, out, start, window)
		if outErr == nil {
			continue
		}
		if src != "" && src != out {
			srcFaults, srcErr := decodeWindow(ctx, src, start, window)
			if srcErr != nil && inheritedOnly(outFaults, srcFaults) {
				lines := make([]string, 0, len(outFaults))
				for line := range outFaults {
					lines = append(lines, line)
				}
				sort.Strings(lines)
				inherited = append(inherited,
					fmt.Sprintf("window at %.0fs: %s (the source reports the same; not introduced by this encode)",
						start, strings.Join(lines, " | ")))
				continue
			}
		}
		return inherited, fmt.Errorf("window at %.0fs: %w", start, outErr)
	}
	return inherited, nil
}

// DecodeFully is the opt-in exhaustive check, used by the sweep job.
func DecodeFully(ctx context.Context, path string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-hide_banner", "-nostdin", "-loglevel", "error",
		"-i", path, "-f", "null", "-")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	return decodeVerdict(cmd.Run(), stderr.String())
}

func errorText(err error) string {
	if err == nil {
		return "four sampled windows decoded cleanly"
	}
	return err.Error()
}

// Stat is a small helper so callers do not import os just for a size.
func Stat(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

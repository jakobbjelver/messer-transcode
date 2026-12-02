package transcode

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The encode re-encodes the picture and copies every other stream, so a fault in
// the audio came from the source and no encode can repair it. A file whose EAC3
// track was corrupt at 0 s (A Memorable Christmas, 2026-12-01) failed the decode
// check on three consecutive full encodes in one night while the picture each of
// them produced was fine.
func TestDecodeArgsReadTheVideoStream(t *testing.T) {
	joined := strings.Join(decodeArgs("/media/Film (2020).mkv", 60, 60), " ")
	if !strings.Contains(joined, "-map 0:v:0") {
		t.Errorf("decode args map every stream (%q); want -map 0:v:0 so the window covers the picture only", joined)
	}
	if !strings.Contains(joined, "-f null") {
		t.Errorf("decode args lose the null muxer: %q", joined)
	}
}

// Two decodes of the same fault print different object addresses, so the lines
// only compare once the address is gone.
func TestDecodeFaultsDropDecoderAddresses(t *testing.T) {
	a := decodeFaults("[eac3 @ 0x875058a80] expacc 125 is out-of-range\n")
	b := decodeFaults("[eac3 @ 0x11223344a0] expacc 125 is out-of-range\n")
	if !inheritedOnly(a, b) || !inheritedOnly(b, a) {
		t.Fatalf("the same fault at two addresses should compare equal: %v vs %v", a, b)
	}
}

// A fault the output adds is the picture's and still fails.
func TestDecodeFaultsAreNotInheritedWhenTheOutputAddsOne(t *testing.T) {
	out := decodeFaults("[eac3 @ 0x1] expacc 125 is out-of-range\n[h264 @ 0x2] corrupted macroblock\n")
	src := decodeFaults("[eac3 @ 0x1] expacc 125 is out-of-range\n")
	if inheritedOnly(out, src) {
		t.Fatal("an output-only fault was treated as inherited")
	}
	if inheritedOnly(nil, src) {
		t.Fatal("an exit-code-only failure (no text) was treated as inherited")
	}
}

// TestVerifyDecodeInheritsSourceAudioFault is the same claim end to end: point
// TRANSCODE_CORRUPT_AUDIO_FILE at a source whose audio does not decode and whose
// picture does, and the compared decode must pass while the strict one fails.
//
//	TRANSCODE_CORRUPT_AUDIO_FILE="/path/to/corrupt-audio.mkv" go test ./internal/transcode -run InheritsSource -v
func TestVerifyDecodeInheritsSourceAudioFault(t *testing.T) {
	path := os.Getenv("TRANSCODE_CORRUPT_AUDIO_FILE")
	if path == "" {
		t.Skip("set TRANSCODE_CORRUPT_AUDIO_FILE to run the corrupt-audio check")
	}
	ctx := context.Background()
	dir := t.TempDir()
	// Two short copies of the film's own packets: the encode's output and its
	// source behave identically here, and a copy keeps the corruption.
	clip := func(name string) string {
		out := filepath.Join(dir, name)
		cmd := exec.CommandContext(ctx, "ffmpeg",
			"-hide_banner", "-nostdin", "-loglevel", "error", "-y",
			"-ss", "0", "-t", "40", "-i", path, "-map", "0", "-c", "copy", out)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("clip: %v: %s", err, b)
		}
		return out
	}
	output, source := clip("out.mkv"), clip("src.mkv")

	inherited, err := verifyDecode(ctx, output, source, 40, 20)
	if err != nil {
		t.Fatalf("verifyDecode(compared) = %v, want the inherited fault to pass", err)
	}
	if len(inherited) == 0 {
		t.Error("the inherited fault was not reported as a note; the verdict would look clean")
	}

	if _, err := verifyDecode(ctx, output, "", 40, 20); err == nil {
		t.Error("verifyDecode(strict) passed; the fixture does not reproduce the failure")
	}
}

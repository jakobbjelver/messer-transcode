package store

import (
	"context"
	"testing"

	"github.com/jakobbjelver/messer-transcode/internal/media"
)

// TestLibrarySavingIsNotTheLedger pins the difference the overview header
// draws. The ledger (ReclaimedBytes) is history: it keeps a replacement after
// the file has left the library, and it can only grow. The library figures are
// about the disk now: what the present files weighed before any of them were
// replaced, and what that took off. The fixture is the shape production has —
// a done file, an untouched file, a deleted title and a title that was replaced
// by a re-download — and every number is exact so a wrong denominator cannot
// hide behind a round percentage.
func TestLibrarySavingIsNotTheLedger(t *testing.T) {
	ctx := context.Background()
	s := tempStore(t)
	ts := newStamps()

	if _, _, err := s.UpsertScannedAt(ctx, "movies", []media.Scanned{
		{Path: "/lib/done.mkv", Size: 1000, MtimeNS: 1},
		{Path: "/lib/queued.mkv", Size: 2000, MtimeNS: 2},
		{Path: "/lib/deleted.mkv", Size: 3000, MtimeNS: 3},
		{Path: "/lib/redownloaded.mkv", Size: 800, MtimeNS: 4},
	}, ts.seed); err != nil {
		t.Fatal(err)
	}

	// Two ordinary replacements (1000→400 and 3000→1000) and one that is later
	// undone by a re-download (800→200). The output facts are what make a row
	// describe the file the scan will see next.
	for _, f := range []struct {
		path          string
		before, after int64
		mtime         int64
	}{
		{"/lib/done.mkv", 1000, 400, 10},
		{"/lib/deleted.mkv", 3000, 1000, 11},
		{"/lib/redownloaded.mkv", 800, 200, 12},
	} {
		if err := s.Finish(ctx, idOf(t, s, f.path), f.before, f.after, 94,
			&media.OutputFacts{Probe: media.Probe{VideoCodec: "hevc", SizeBytes: f.after}, MtimeNS: f.mtime}); err != nil {
			t.Fatalf("finish %s: %v", f.path, err)
		}
	}

	// The next scan no longer sees the deleted title, and sees the re-downloaded
	// one at a different size — which resets it to `new`, so a plan may later
	// skip it. Its old replacement stays in the ledger either way.
	if _, _, err := s.UpsertScannedAt(ctx, "movies", []media.Scanned{
		{Path: "/lib/done.mkv", Size: 400, MtimeNS: 10},
		{Path: "/lib/queued.mkv", Size: 2000, MtimeNS: 2},
		{Path: "/lib/redownloaded.mkv", Size: 900, MtimeNS: 20},
	}, ts.scan); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkGone(ctx, "movies", ts.scan); err != nil {
		t.Fatal(err)
	}
	if err := s.Skip(ctx, idOf(t, s, "/lib/redownloaded.mkv"), "R_ALREADY_LEAN", "test"); err != nil {
		t.Fatal(err)
	}

	d, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Present: done 400 + queued 2000 + re-downloaded 900.
	if d.TotalBytes != 3300 {
		t.Errorf("total_bytes = %d, want 3300", d.TotalBytes)
	}
	if d.TotalFiles != 3 {
		t.Errorf("total_files = %d, want 3", d.TotalFiles)
	}
	// Before: done at 1000, the untouched files at their current size.
	if d.LibraryBeforeBytes != 3900 {
		t.Errorf("library_before_bytes = %d, want 3900 (1000 + 2000 + 900)", d.LibraryBeforeBytes)
	}
	if d.LibrarySavedBytes != 600 {
		t.Errorf("library_saved_bytes = %d, want 600 — only the file still on disk counts", d.LibrarySavedBytes)
	}
	if want := d.LibraryBeforeBytes - d.TotalBytes; d.LibrarySavedBytes != want {
		t.Errorf("library_saved_bytes = %d, want before-now = %d", d.LibrarySavedBytes, want)
	}
	if d.SavedPercent < 15.38 || d.SavedPercent > 15.39 {
		t.Errorf("saved_percent = %v, want 15.38 (600 of 3900)", d.SavedPercent)
	}
	// The ledger holds all three replacements, deleted and re-downloaded
	// included: 600 + 2000 + 600.
	if d.ReclaimedBytes != 3200 {
		t.Errorf("reclaimed_bytes = %d, want 3200 — the ledger keeps every replacement", d.ReclaimedBytes)
	}
	if d.ReclaimedBytes == d.LibrarySavedBytes {
		t.Error("ledger and library saving agree; the fixture is not distinguishing them")
	}
}

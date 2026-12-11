package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jakobbjelver/messer-transcode/internal/media"
)

// Dashboard is everything the overview page shows, in one round trip.
type Dashboard struct {
	TotalFiles     int   `json:"total_files"`
	TotalBytes     int64 `json:"total_bytes"`
	ReclaimedBytes int64 `json:"reclaimed_bytes"`
	// LibrarySavedBytes and LibraryBeforeBytes are about the library that is on
	// disk now, not about history. ReclaimedBytes keeps counting a replacement
	// after its file was deleted or re-downloaded — the replacement did happen
	// — so it can only ever grow and says nothing about what the current files
	// weigh. These two say exactly that: what the present library weighed
	// before the pipeline replaced any of it, and what replacing it took off.
	// A finished row that is no longer `done` is left out of the before-side
	// on purpose: its path now holds a different copy, which was never encoded.
	LibrarySavedBytes  int64          `json:"library_saved_bytes"`
	LibraryBeforeBytes int64          `json:"library_before_bytes"`
	SavedPercent       float64        `json:"saved_percent"`
	DoneBytes          int64          `json:"done_bytes"`
	ProjectedBytes     int64          `json:"projected_bytes"`
	States             map[string]int `json:"states"`
	Decisions          map[string]int `json:"decisions"`
	Failures           int            `json:"failures"`
}

// Snapshot builds the dashboard figures. It is deliberately a handful of cheap
// aggregates over an indexed table: the page polls it once a second.
//
// Two kinds of number live here and they answer different questions. The
// catalogue — TotalFiles, TotalBytes, Decisions, Failures, ProjectedBytes — is
// what is on the disk now, so a `gone` row is excluded: a file deleted from the
// library is not part of the library, is not a live failure and is not work.
// The ledger — ReclaimedBytes, DoneBytes — is what happened, so it counts every
// row that finished, gone or not; a saving does not stop having happened because
// the file was later deleted. States keeps `gone` visible so the page can say so.
// The library pair — LibraryBeforeBytes, LibrarySavedBytes, SavedPercent — is
// the one measure of now that history cannot give: how much lighter the files
// still in the library are because of what was done to them.
func (s *Store) Snapshot(ctx context.Context) (Dashboard, error) {
	d := Dashboard{
		States:    map[string]int{},
		Decisions: map[string]int{},
	}

	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(CASE WHEN state <> 'gone' THEN 1 ELSE 0 END),0),
       COALESCE(SUM(CASE WHEN state <> 'gone' THEN size_bytes ELSE 0 END),0),
       COALESCE(SUM(CASE WHEN finished_at IS NOT NULL
                         THEN MAX(COALESCE(bytes_before,0) - COALESCE(bytes_after,0), 0)
                         ELSE 0 END),0),
       COALESCE(SUM(CASE WHEN finished_at IS NOT NULL THEN COALESCE(bytes_after,0) ELSE 0 END),0),
       COALESCE(SUM(CASE WHEN state <> 'gone' AND state = 'done' THEN COALESCE(bytes_before,0)
                         WHEN state <> 'gone' THEN size_bytes ELSE 0 END),0),
       COALESCE(SUM(CASE WHEN state='failed' THEN 1 ELSE 0 END),0)
FROM files`).Scan(&d.TotalFiles, &d.TotalBytes, &d.ReclaimedBytes, &d.DoneBytes, &d.LibraryBeforeBytes, &d.Failures)
	if err != nil {
		return d, err
	}

	// The difference of two exact sums, rather than a third SUM(CASE …): the
	// before-side already holds every present file, and subtracting keeps a
	// file that grew (a remux that adds a track) counted as the negative it is
	// instead of vanishing behind a MAX(…,0) clamp.
	d.LibrarySavedBytes = d.LibraryBeforeBytes - d.TotalBytes
	if d.LibraryBeforeBytes > 0 {
		d.SavedPercent = math.Round(float64(d.LibrarySavedBytes)/float64(d.LibraryBeforeBytes)*10000) / 100
	}

	if err := s.countInto(ctx, `SELECT state, COUNT(*) FROM files GROUP BY 1`, d.States); err != nil {
		return d, err
	}
	if err := s.countInto(ctx, `SELECT COALESCE(decision,'pending'), COUNT(*) FROM files WHERE state <> 'gone' GROUP BY 1`, d.Decisions); err != nil {
		return d, err
	}

	// What the queue still intends to do, in bytes.
	var projected int64
	err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(CASE WHEN decision='encode' AND target_kbps > 0 AND duration_s > 0
                         THEN CAST(target_kbps * 1000.0 / 8 * duration_s AS INTEGER)
                         ELSE size_bytes END),0)
FROM files
WHERE state IN ('planned','encoding','verifying','replacing')`).Scan(&projected)
	if err != nil {
		return d, err
	}
	d.ProjectedBytes = projected
	return d, nil
}

func (s *Store) countInto(ctx context.Context, query string, into map[string]int) error {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			return err
		}
		into[key] = n
	}
	return rows.Err()
}

// MaxEventID is the newest event's id: a monotonic revision a client can compare
// to decide whether a cached page is stale. It runs once per stream tick, so it
// has to stay one indexed lookup (events.id is INTEGER PRIMARY KEY).
func (s *Store) MaxEventID(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&id)
	return id, err
}

// EventRow is one line of the activity feed.
type EventRow struct {
	At      int64  `json:"at"`
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
	FileID  int64  `json:"file_id,omitempty"`
}

// RecentEvents returns the newest activity, for the dashboard feed.
func (s *Store) RecentEvents(ctx context.Context, limit int) ([]EventRow, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT at, level, COALESCE(code,''), message, COALESCE(file_id,0)
FROM events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []EventRow
	for rows.Next() {
		var e EventRow
		if err := rows.Scan(&e.At, &e.Level, &e.Code, &e.Message, &e.FileID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SummaryRow is one line of the queue page.
type SummaryRow struct {
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Library    string `json:"library"`
	Decision   string `json:"decision"`
	ReasonCode string `json:"reason_code"`
	Reason     string `json:"reason"`
	State      string `json:"state"`
	Codec      string `json:"codec"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Bitrate    int    `json:"bitrate_kbps"`
	Target     int    `json:"target_kbps"`
	SizeBytes  int64  `json:"size_bytes"`
	// Priority is the operator's ordering (-100 last, 0 normal, 100 next).
	Priority int `json:"priority"`
	// The finished columns are what the Done view shows: a file that was
	// replaced is still a queue row, and "done" without the sizes and the VMAF
	// says nothing.
	FinishedAt  int64   `json:"finished_at,omitempty"`
	BytesBefore int64   `json:"bytes_before,omitempty"`
	BytesAfter  int64   `json:"bytes_after,omitempty"`
	VMAF        float64 `json:"vmaf,omitempty"`
	Attempts    int     `json:"attempts"`
	// LastErrorCode is the encoder's failure code (E_*), which is what a Failed
	// row is about — reason_code describes the planner's decision, not the
	// failure, and showing it in a failures table reads as the wrong answer.
	LastErrorCode string `json:"last_error_code,omitempty"`
}

// QueueFilter is what the queue page asks for. The zero value means everything,
// in claim order.
type QueueFilter struct {
	State    string   // one exact state
	States   []string // any of these (the "in flight" tab)
	Decision string   // one exact decision
	Query    string   // substring of the path
	RunID    int64    // only rows claimed in this run
	Sort     string   // "queue" (default) | "recent" | "size"
	Limit    int
	Offset   int
}

// Sort names, so the server does not have to trust an arbitrary string.
const (
	SortQueue  = "queue"
	SortRecent = "recent"
	SortSize   = "size"
)

// QueuePage is one page plus the total under the same filter, which is what a
// pager and a "1–100 of 3136" caption both need.
type QueuePage struct {
	Rows  []SummaryRow
	Total int
}

// Queue lists files for the queue page.
//
// The ordering is the part with the most meaning: in-flight first (so a running
// job is never buried), then the queue itself ordered by the operator's
// priority and then by size, then parked files. "Everything" therefore reads
// top-down as "happening, queued, broken, retired" instead of as a size ranking.
func (s *Store) Queue(ctx context.Context, f QueueFilter) (QueuePage, error) {
	where := []string{"1=1"}
	args := []any{}
	if f.State != "" {
		where = append(where, "state = ?")
		args = append(args, f.State)
	}
	if len(f.States) > 0 {
		ph := make([]string, len(f.States))
		for i, st := range f.States {
			ph[i] = "?"
			args = append(args, st)
		}
		where = append(where, "state IN ("+strings.Join(ph, ",")+")")
	}
	if f.Decision != "" {
		where = append(where, "COALESCE(decision,'') = ?")
		args = append(args, f.Decision)
	}
	if f.Query != "" {
		where = append(where, "path LIKE ?")
		args = append(args, "%"+f.Query+"%")
	}
	if f.RunID > 0 {
		where = append(where, "run_id = ?")
		args = append(args, f.RunID)
	}
	predicate := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE `+predicate, args...).Scan(&total); err != nil {
		return QueuePage{}, err
	}

	order := `CASE state WHEN 'encoding' THEN 0 WHEN 'verifying' THEN 1 WHEN 'replacing' THEN 2
             WHEN 'planned' THEN 3 WHEN 'failed' THEN 4 WHEN 'skipped' THEN 5 ELSE 6 END,
       priority DESC, id`
	switch f.Sort {
	case SortRecent:
		// NULLs last: an unfinished row has no finish time and belongs at the
		// bottom of a list sorted by one.
		order = `finished_at IS NULL, finished_at DESC, id DESC`
	case SortSize:
		order = `size_bytes DESC, id`
	}

	query := `
SELECT id, path, library, COALESCE(decision,''), COALESCE(reason_code,''), COALESCE(reason,''),
       state, COALESCE(video_codec,''), COALESCE(width,0), COALESCE(height,0), COALESCE(bitrate_kbps,0),
       COALESCE(target_kbps,0), size_bytes, priority,
       COALESCE(finished_at,0), COALESCE(bytes_before,0), COALESCE(bytes_after,0), COALESCE(vmaf,0), attempts,
       COALESCE(last_error_code,'')
FROM files
WHERE ` + predicate + `
ORDER BY ` + order + `
LIMIT ? OFFSET ?`

	rows, err := s.db.QueryContext(ctx, query, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return QueuePage{}, err
	}
	defer func() { _ = rows.Close() }()

	var out []SummaryRow
	for rows.Next() {
		var r SummaryRow
		if err := rows.Scan(&r.ID, &r.Path, &r.Library, &r.Decision, &r.ReasonCode, &r.Reason,
			&r.State, &r.Codec, &r.Width, &r.Height, &r.Bitrate, &r.Target, &r.SizeBytes, &r.Priority,
			&r.FinishedAt, &r.BytesBefore, &r.BytesAfter, &r.VMAF, &r.Attempts, &r.LastErrorCode); err != nil {
			return QueuePage{}, err
		}
		out = append(out, r)
	}
	return QueuePage{Rows: out, Total: total}, rows.Err()
}

// QueueSummary is the tab strip's counts: one query, scoped to what each tab
// actually means.
//
// The dashboard's decision counts cannot answer this — they include finished
// work, so "to encode" reads 761 while only 74 are waiting. That number is how
// a queue looks like it is only ever growing.
type QueueSummary struct {
	Queued     int `json:"queued"`
	Encode     int `json:"encode"`
	Remux      int `json:"remux"`
	InFlight   int `json:"inflight"`
	Failed     int `json:"failed"`
	Done       int `json:"done"`
	Skipped    int `json:"skipped"`
	Gone       int `json:"gone"`
	Everything int `json:"everything"`
}

// QueueCounts fills the tab strip.
func (s *Store) QueueCounts(ctx context.Context) (QueueSummary, error) {
	var q QueueSummary
	err := s.db.QueryRowContext(ctx, `
SELECT
  COALESCE(SUM(CASE WHEN state='planned' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='planned' AND decision='encode' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='planned' AND decision='remux' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state IN ('encoding','verifying','replacing') THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='failed' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='done' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='skipped' THEN 1 ELSE 0 END),0),
  COALESCE(SUM(CASE WHEN state='gone' THEN 1 ELSE 0 END),0),
  COUNT(*)
FROM files`).Scan(&q.Queued, &q.Encode, &q.Remux, &q.InFlight, &q.Failed, &q.Done, &q.Skipped, &q.Gone, &q.Everything)
	return q, err
}

// FileDetail is the per-file page.
type FileDetail struct {
	SummaryRow
	DurationS   float64 `json:"duration_s"`
	BytesBefore int64   `json:"bytes_before"`
	BytesAfter  int64   `json:"bytes_after"`
	VMAF        float64 `json:"vmaf"`
	Attempts    int     `json:"attempts"`
	LastError   string  `json:"last_error"`
	LastErrorAt int64   `json:"last_error_at"`
	AudioTracks string  `json:"audio_tracks"`
	SubTracks   string  `json:"sub_tracks"`
}

// File returns one file with its full history.
func (s *Store) File(ctx context.Context, id int64) (FileDetail, error) {
	var d FileDetail
	var lastErrCode string
	err := s.db.QueryRowContext(ctx, `
SELECT id, path, library, COALESCE(decision,''), COALESCE(reason_code,''), COALESCE(reason,''),
       state, COALESCE(video_codec,''), COALESCE(width,0), COALESCE(height,0), COALESCE(bitrate_kbps,0),
       COALESCE(target_kbps,0), size_bytes, COALESCE(duration_s,0),
       COALESCE(bytes_before,0), COALESCE(bytes_after,0), COALESCE(vmaf,0), attempts,
       COALESCE(last_error,''), COALESCE(last_error_code,''), COALESCE(updated_at,0),
       COALESCE(audio_tracks,''), COALESCE(sub_tracks,'')
FROM files WHERE id = ?`, id).Scan(
		&d.ID, &d.Path, &d.Library, &d.Decision, &d.ReasonCode, &d.Reason,
		&d.State, &d.Codec, &d.Width, &d.Height, &d.Bitrate, &d.Target, &d.SizeBytes, &d.DurationS,
		&d.BytesBefore, &d.BytesAfter, &d.VMAF, &d.Attempts,
		&d.LastError, &lastErrCode, &d.LastErrorAt, &d.AudioTracks, &d.SubTracks)
	if err != nil {
		return d, err
	}
	if d.LastError != "" && lastErrCode != "" {
		d.LastError = lastErrCode + ": " + d.LastError
	}
	return d, nil
}

// AudioList renders the stored track JSON as something a person reads.
// The raw column is a JSON array because the planner needs the full detail;
// the page needs a sentence.
func (f FileDetail) AudioList() string {
	if f.AudioTracks == "" {
		return "—"
	}
	var tracks []media.AudioTrack
	if err := json.Unmarshal([]byte(f.AudioTracks), &tracks); err != nil {
		return f.AudioTracks
	}
	parts := make([]string, 0, len(tracks))
	for _, t := range tracks {
		s := t.Lang
		if s == "" {
			s = "und"
		}
		if t.Codec != "" {
			s += " " + t.Codec
		}
		if t.Channels > 0 {
			s += fmt.Sprintf(" %dch", t.Channels)
		}
		if t.Commentary {
			s += " (commentary)"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " · ")
}

// SubList is the same for subtitles, keeping the flags that decide whether one
// is worth keeping.
func (f FileDetail) SubList() string {
	if f.SubTracks == "" {
		return "none"
	}
	var tracks []media.SubTrack
	if err := json.Unmarshal([]byte(f.SubTracks), &tracks); err != nil {
		return f.SubTracks
	}
	parts := make([]string, 0, len(tracks))
	for _, t := range tracks {
		s := t.Lang
		if s == "" {
			s = "und"
		}
		switch {
		case t.Forced:
			s += " (forced)"
		case t.HearingImpaired:
			s += " (SDH)"
		}
		parts = append(parts, s)
	}
	// "[]" is a file with no subtitle tracks, which reads as none — not as blank.
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " · ")
}

// Reclaim estimates the bytes a planned job will return.
func (f FileDetail) Reclaim() int64 {
	if f.BytesBefore > f.BytesAfter && f.BytesAfter > 0 {
		return f.BytesBefore - f.BytesAfter
	}
	if f.State == "planned" && f.Target > 0 && f.DurationS > 0 {
		projected := int64(float64(f.Target) * 1000 / 8 * f.DurationS)
		if f.SizeBytes > projected {
			return f.SizeBytes - projected
		}
	}
	return 0
}

// Now is a package hook so tests can pin the clock.
var Now = time.Now

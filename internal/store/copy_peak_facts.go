package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// CopyPeakFact is measured copy-video HLS peak evidence for one file content,
// bound to its fingerprint and the analyzer algorithm version that produced it.
type CopyPeakFact struct {
	ContentFingerprint string
	Algorithm          int
	PeakBitsPerSecond  int64
	AverageBitsPerSec  int64
	Segments           int
	Duration           time.Duration
	MeasuredAt         time.Time
}

// PutCopyPeakFact stores a complete measurement. Invalid values are refused so
// no wrapped, zero or negative evidence can ever be read back.
func (s *Store) PutCopyPeakFact(ctx context.Context, f CopyPeakFact) error {
	if strings.TrimSpace(f.ContentFingerprint) == "" || f.Algorithm <= 0 ||
		f.PeakBitsPerSecond <= 0 || f.AverageBitsPerSec < 0 || f.Segments <= 0 || f.Duration < time.Millisecond {
		return ValidationError("invalid copy peak fact")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO copy_peak_facts (content_fingerprint, algorithm, peak_bps, average_bps, segments, duration_ms, measured_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(content_fingerprint, algorithm) DO UPDATE SET
			peak_bps = excluded.peak_bps, average_bps = excluded.average_bps, segments = excluded.segments,
			duration_ms = excluded.duration_ms, measured_at_ms = excluded.measured_at_ms`,
		f.ContentFingerprint, f.Algorithm, f.PeakBitsPerSecond, f.AverageBitsPerSec, f.Segments,
		f.Duration.Milliseconds(), f.MeasuredAt.UnixMilli())
	return err
}

// CopyPeakFactFor returns the fact for a fingerprint and algorithm, or false
// when none exists (never scanned, or the content changed).
func (s *Store) CopyPeakFactFor(ctx context.Context, fingerprint string, algorithm int) (CopyPeakFact, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return CopyPeakFact{}, false, err
	}
	var f CopyPeakFact
	var durMs, atMs int64
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT peak_bps, average_bps, segments, duration_ms, measured_at_ms
		FROM copy_peak_facts WHERE content_fingerprint = ? AND algorithm = ?`, fingerprint, algorithm).
		Scan(&f.PeakBitsPerSecond, &f.AverageBitsPerSec, &f.Segments, &durMs, &atMs)
	if errors.Is(err, sql.ErrNoRows) {
		return CopyPeakFact{}, false, nil
	}
	if err != nil {
		return CopyPeakFact{}, false, err
	}
	f.ContentFingerprint, f.Algorithm = fingerprint, algorithm
	f.Duration = time.Duration(durMs) * time.Millisecond
	f.MeasuredAt = millisToTime(atMs)
	return f, true, nil
}

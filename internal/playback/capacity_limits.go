package playback

import "sync"

// Process and egress limits bound every session that holds an FFmpeg process,
// including the copied-video and audio-only sessions that cost no transcode
// slot (sessionSlotCost). They are separate dimensions from the weighted
// transcode cap: a copied 100 Mbit/s remux costs no encode time but still holds
// a process, a read stream and a socket's worth of egress (CORE-3879).

// egressCeilingPercent is the share of the configured egress budget that
// reservations may reach; the rest is headroom for direct play and control
// traffic.
const egressCeilingPercent = 80

// SetCapacityLimits sets the FFmpeg-process cap and the egress budget in bits
// per second. Zero (or less) leaves that dimension unbounded.
func (s *Sessions) SetCapacityLimits(processCap int, egressBudgetBPS int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.processCap = max(0, processCap)
	s.egressBudgetBPS = max(0, egressBudgetBPS)
}

// SetStorageReadBudget sets the source-storage read budget in bits per second
// (the NAS budget). Reservations may use all of it. Zero leaves it unbounded.
func (s *Sessions) SetStorageReadBudget(bps int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storageReadBudgetBPS = max(0, bps)
}

// sessionRead is the rate a session reads from source storage: the source's
// average bit rate when known, never below what the session serves of a
// copied stream. Scratch writes are bounded in bytes by the scratch budget.
func sessionRead(h *hlsSession) int64 {
	if h == nil {
		return 0
	}
	var avg int64
	if h.sourceInfo != nil && h.sourceDurationSeconds > 0 {
		avg = h.sourceInfo.Size() / int64(h.sourceDurationSeconds) * 8
	}
	for _, r := range h.rungs {
		if r.CopyVideo || r.AudioOnly {
			return max(avg, sessionEgress(h))
		}
	}
	return avg
}

// directReservation is one direct-play stream's share of egress and storage
// reads, shared by every in-flight request of the same playback.
type directReservation struct {
	bps  int64
	refs int
}

// ReserveDirect reserves bps of egress and storage reads for one in-flight
// direct-play request of the playback identified by key. Concurrent requests
// for the same key (a player's parallel Range reads) share one reservation.
// It reports false, reserving nothing, when the budgets cannot hold it. The
// returned release must be called when the request ends; direct play holds no
// FFmpeg process.
func (s *Sessions) ReserveDirect(key string, bps int64) (release func(), ok bool) {
	if bps <= 0 {
		return func() {}, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := s.direct[key]
	if res == nil {
		if !s.directFitsLocked(bps) {
			return nil, false
		}
		if s.direct == nil {
			s.direct = make(map[string]*directReservation)
		}
		res = &directReservation{bps: bps}
		s.direct[key] = res
	}
	res.refs++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if res.refs--; res.refs == 0 && s.direct[key] == res {
				delete(s.direct, key)
			}
		})
	}, true
}

func (s *Sessions) reservedLocked(skip *hlsSession) (egress, read int64) {
	for owner := range s.charges {
		if owner != skip {
			egress += sessionEgress(owner)
			read += sessionRead(owner)
		}
	}
	for _, res := range s.direct {
		egress += res.bps
		read += res.bps
	}
	return egress, read
}

func (s *Sessions) directFitsLocked(bps int64) bool {
	egress, read := s.reservedLocked(nil)
	return s.budgetsFitLocked(egress+bps, read+bps)
}

func (s *Sessions) budgetsFitLocked(egress, read int64) bool {
	if s.egressBudgetBPS > 0 && egress > s.egressBudgetBPS/100*egressCeilingPercent {
		return false
	}
	return s.storageReadBudgetBPS == 0 || read <= s.storageReadBudgetBPS
}

// sessionEgress is the peak bit rate a session may serve: its highest rung.
func sessionEgress(h *hlsSession) int64 {
	var peak int64
	if h == nil {
		return peak
	}
	for _, r := range h.rungs {
		peak = max(peak, int64(r.Bandwidth))
	}
	return peak
}

// processFreeLocked reports whether one more FFmpeg process fits. Callers
// hold mu.
func (s *Sessions) processFreeLocked() bool {
	return s.processCap == 0 || len(s.charges) < s.processCap
}

// limitsFitLocked reports whether h fits the process cap and the egress
// ceiling, as if victim (which may be nil) had already been released. Callers
// hold mu.
func (s *Sessions) limitsFitLocked(h, victim *hlsSession) bool {
	if s.processCap > 0 {
		held := len(s.charges)
		if _, ok := s.charges[victim]; ok && victim != nil {
			held--
		}
		if held+1 > s.processCap {
			return false
		}
	}
	var egress, read int64
	for owner := range s.charges {
		if owner != victim && owner != h {
			egress += sessionEgress(owner)
			read += sessionRead(owner)
		}
	}
	for _, res := range s.direct {
		egress += res.bps
		read += res.bps
	}
	return s.budgetsFitLocked(egress+sessionEgress(h), read+sessionRead(h))
}

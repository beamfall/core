package playback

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
	if s.egressBudgetBPS > 0 {
		var reserved int64
		for owner := range s.charges {
			if owner != victim && owner != h {
				reserved += sessionEgress(owner)
			}
		}
		if reserved+sessionEgress(h) > s.egressBudgetBPS/100*egressCeilingPercent {
			return false
		}
	}
	return true
}

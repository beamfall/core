package playback

import (
	"log/slog"
	"sync"
)

// leadSegments is how far past the viewer's playhead a staged run may
// publish (CORE-0022 split, L5). The L7a pacing policy pauses the encoder
// once its commits reach that limit (CORE-2643).
const leadSegments = 8

// stageDemand is the segment demand of one staged run (a file stage's
// generation, or an uploaded run with a publication limit): the newest
// request's segment, the playhead, and the last segment of every request that
// generation serves. Its limit is the highest segment the generation may
// publish. A request counts toward a generation only after ensureRung decided
// that generation serves it (segmentDemand.attach), so a cache hit or a
// request another generation serves never raises it.
type stageDemand struct {
	mu       sync.Mutex
	playhead int
	served   map[*segmentDemand]struct{}
}

func newStageDemand(base int) *stageDemand {
	return &stageDemand{playhead: base, served: map[*segmentDemand]struct{}{}}
}

// touch moves the playhead to segment, the newest request's.
func (d *stageDemand) touch(segment int) {
	d.mu.Lock()
	d.playhead = segment
	d.mu.Unlock()
}

// limit is max(playhead + leadSegments, the last segment of each request the
// generation serves). Rewinding the playhead to a cached segment therefore
// never drops a pending fetch's demand.
func (d *stageDemand) limit() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	limit := d.playhead + leadSegments
	for r := range d.served {
		limit = max(limit, r.last)
	}
	return limit
}

// segmentDemand is one request's demand: its own identity, so two identical
// requests are two registrations and cancelling one leaves the other's, and
// the full range of a merged keyframe segment, so a tail part is not stranded
// when the playhead moves back. A nil *segmentDemand is a request that
// registers nothing (init.mp4, linear playlists).
type segmentDemand struct {
	first, last int

	mu    sync.Mutex
	owner *stageDemand
	done  bool
}

// newSegmentDemand returns the demand of a request for encoder segments
// first..last.
func newSegmentDemand(first, last int) *segmentDemand {
	return &segmentDemand{first: first, last: max(first, last)}
}

// attach registers the request with demand, the run ensureRung decided serves
// it, and makes it the playhead. It moves the registration off the run that
// served the request before, and releases it for a nil demand (a
// direct-output run). Attaching after release is a no-op.
func (r *segmentDemand) attach(demand *stageDemand) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	if r.owner != demand {
		r.detachLocked()
		if demand != nil {
			demand.mu.Lock()
			demand.served[r] = struct{}{}
			demand.mu.Unlock()
			r.owner = demand
		}
	}
	if demand != nil {
		demand.touch(r.first)
	}
}

// hit makes a request served from cache the playhead of the run that is
// running, without registering it.
func (r *segmentDemand) hit(demand *stageDemand) {
	if r == nil || demand == nil {
		return
	}
	demand.touch(r.first)
}

// release drops the request's registration when it returns or is cancelled.
func (r *segmentDemand) release() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.done = true
	r.detachLocked()
	r.mu.Unlock()
}

func (r *segmentDemand) detachLocked() {
	if r.owner == nil {
		return
	}
	r.owner.mu.Lock()
	delete(r.owner.served, r)
	r.owner.mu.Unlock()
	r.owner = nil
}

// noteDemand tells a request's demand which run serves it, once ensureRung
// (or the follow and restart paths after it) decided. A nil run means the
// artifact was already cached: the request only moves the playhead of the run
// the session has live, which a cached rung on the same segment grid moves
// too, so a viewer on a cached rendition keeps the live one's lead. A demand
// that raises the run's limit publishes what it now admits and resumes the
// run if its commits are behind the new limit (CORE-2643).
func (s *Sessions) noteDemand(d *segmentDemand, session *hlsSession, rung Rung, run *encoderRun) {
	if d == nil {
		return
	}
	s.mu.Lock()
	target := run
	if run == nil && session.proc != nil && session.run != nil && session.onRunGridLocked(rung) {
		target = session.run
	}
	var demand *stageDemand
	if target != nil {
		demand = target.demand
	}
	s.mu.Unlock()
	if demand == nil {
		if run != nil {
			d.attach(nil) // a direct-output run: release any earlier registration
		}
		return
	}
	before := demand.limit()
	if run == nil {
		d.hit(demand)
	} else {
		d.attach(demand)
	}
	if limit := demand.limit(); limit > before {
		s.demandRaised(session, target, rung, limit)
	}
}

// onRunGridLocked reports whether rung's segment numbers are the live run's:
// a rung it writes, or one cut on the same segment length.
func (session *hlsSession) onRunGridLocked(rung Rung) bool {
	if session.emitsRungLocked(rung.ID) {
		return true
	}
	current, ok := session.rung(session.currentRung)
	return ok && session.timeline == nil && rungSegmentSeconds(current) == rungSegmentSeconds(rung)
}

// demandRaised acts on run's raised demand limit: an uploaded run publishes
// the staged segments it now admits (a file stage's watcher does on its next
// poll), and a paused run whose commits are
// behind limit resumes. One that is still at or past it stays paused.
func (s *Sessions) demandRaised(session *hlsSession, run *encoderRun, rung Rung, limit int) {
	s.mu.Lock()
	live := run.live
	rungID, base := session.currentRung, session.baseSegment
	s.mu.Unlock()
	if live != nil {
		live.Publish()
	}
	if !run.paused.Load() {
		return
	}
	if frontier, ok := session.runFrontier(run, rungID, base, run.prior()); ok && frontier >= limit {
		return
	}
	if err := s.resumeEncoder(run); err != nil {
		slog.Debug("could not resume a paced encoder", "rung", rung.ID, "err", err)
	}
}

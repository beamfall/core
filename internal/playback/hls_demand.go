package playback

import "sync"

// leadSegments is how far past the viewer's playhead a staged run may
// publish (CORE-0022 split, L5; the L7a pacing policy pauses at it).
const leadSegments = 8

// stageDemand is the segment demand of one staged generation: the newest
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
	stage *encoderStage
	done  bool
}

// newSegmentDemand returns the demand of a request for encoder segments
// first..last.
func newSegmentDemand(first, last int) *segmentDemand {
	return &segmentDemand{first: first, last: max(first, last)}
}

// attach registers the request with stage, the generation ensureRung decided
// serves it, and makes it the playhead. It moves the registration off the
// generation that served the request before, and releases it for a nil stage
// (a direct-output run). Attaching after release is a no-op.
func (r *segmentDemand) attach(stage *encoderStage) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	if r.stage != stage {
		r.detachLocked()
		if stage != nil {
			stage.demand.mu.Lock()
			stage.demand.served[r] = struct{}{}
			stage.demand.mu.Unlock()
			r.stage = stage
		}
	}
	if stage != nil {
		stage.demand.touch(r.first)
	}
}

// hit makes a request served from cache the playhead of the generation that
// is running, without registering it.
func (r *segmentDemand) hit(stage *encoderStage) {
	if r == nil || stage == nil {
		return
	}
	stage.demand.touch(r.first)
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
	if r.stage == nil {
		return
	}
	r.stage.demand.mu.Lock()
	delete(r.stage.demand.served, r)
	r.stage.demand.mu.Unlock()
	r.stage = nil
}

// noteDemand tells a request's demand which generation serves it, once
// ensureRung (or the follow and restart paths after it) decided. A nil run
// means the artifact was already cached: the request only moves the playhead
// of the generation running rung.
func (s *Sessions) noteDemand(d *segmentDemand, session *hlsSession, rung Rung, run *encoderRun) {
	if d == nil {
		return
	}
	s.mu.Lock()
	var stage *encoderStage
	switch {
	case run != nil:
		stage = run.stage
	case session.proc != nil && session.run != nil && session.emitsRungLocked(rung.ID):
		stage = session.run.stage
	}
	s.mu.Unlock()
	if run == nil {
		d.hit(stage)
		return
	}
	d.attach(stage)
}

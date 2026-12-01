package governor

import "sync"

// ClassInference is the heavy, preemptible job class local AI enrichment runs
// under: inference is niced background work, preempted
// by interactive playback/transcode, and cancellable — batched overnight, never
// synchronously depended on. Disabling the AI capability cancels every in-flight
// inference job through CancelClass (the disable-cancels-jobs lifecycle ADR-0124
// decision 3 states for Workflow Plugins, restated here for this Integration
// Plugin).
const ClassInference = "inference"

// jobRegistry tracks the in-flight jobs of a heavy governor job class so the
// capability's disable path can cancel them all before deactivation, never
// orphaning a running job. Each registered job carries a cancel func (typically
// a context.CancelFunc); cancelling one is idempotent — a job that already
// finished has been deregistered and is a no-op.
//
// The cancellable map and the live count are separate on purpose: preemption
// and CancelClass drop a job from the map as they cancel it, but the job is
// still running until its release fires, and teardown must join it all the same
// (CORE-0699).
type jobRegistry struct {
	mu     sync.Mutex
	nextID int64
	jobs   map[string]map[int64]func()
	// live counts registered jobs whose release has not fired yet.
	live int
	// retired refuses every later registration once teardown has begun.
	retired bool
	// idle is broadcast whenever live drops to zero.
	idle *sync.Cond
}

func newJobRegistry() *jobRegistry {
	r := &jobRegistry{jobs: map[string]map[int64]func(){}}
	r.idle = sync.NewCond(&r.mu)
	return r
}

// register enrolls one in-flight job of the named class, returning a release
// func the caller MUST invoke when the job finishes so a completed job is never
// later cancelled. cancel is stored verbatim; a nil cancel registers a job that
// occupies the class but has no cancellation effect. The release is idempotent.
// ok is false once the registry is retired: nothing was registered and the
// caller must not start the job.
func (r *jobRegistry) register(class string, cancel func()) (release func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retired {
		return nil, false
	}
	r.nextID++
	id := r.nextID
	byID, found := r.jobs[class]
	if !found {
		byID = map[int64]func(){}
		r.jobs[class] = byID
	}
	byID[id] = cancel
	r.live++
	var once sync.Once
	return func() { once.Do(func() { r.deregister(class, id) }) }, true
}

// deregister removes one job from its class without cancelling it — the normal
// completion path — and wakes a teardown join when it was the last live job.
func (r *jobRegistry) deregister(class string, id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if byID, ok := r.jobs[class]; ok {
		delete(byID, id)
		if len(byID) == 0 {
			delete(r.jobs, class)
		}
	}
	r.live--
	if r.live == 0 {
		r.idle.Broadcast()
	}
}

// retire refuses every later registration and cancels every job still in the
// map, invoking the cancels outside the lock.
func (r *jobRegistry) retire() {
	r.mu.Lock()
	r.retired = true
	r.mu.Unlock()
	for _, cancel := range r.drainAll() {
		cancel()
	}
}

// wait blocks until every registered job has released.
func (r *jobRegistry) wait() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.live > 0 {
		r.idle.Wait()
	}
}

// cancelClass cancels every in-flight job of the named class and clears it,
// returning how many jobs were cancelled. Cancel funcs are invoked outside the
// lock so a cancel callback that races to deregister itself cannot deadlock.
func (r *jobRegistry) cancelClass(class string) int {
	r.mu.Lock()
	byID := r.jobs[class]
	cancels := make([]func(), 0, len(byID))
	for _, cancel := range byID {
		cancels = append(cancels, cancel)
	}
	delete(r.jobs, class)
	r.mu.Unlock()

	for _, cancel := range cancels {
		if cancel != nil {
			cancel()
		}
	}
	return len(cancels)
}

// activeClass reports how many in-flight jobs of the named class are registered.
func (r *jobRegistry) activeClass(class string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.jobs[class])
}

// drainAll removes every in-flight job across all classes and returns their
// cancel funcs so the caller can invoke them outside any lock.
func (r *jobRegistry) drainAll() []func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	var cancels []func()
	for class, byID := range r.jobs {
		for _, cancel := range byID {
			if cancel != nil {
				cancels = append(cancels, cancel)
			}
		}
		delete(r.jobs, class)
	}
	return cancels
}

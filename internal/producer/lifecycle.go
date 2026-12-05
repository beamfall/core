package producer

import "slices"

var jobTransitions = map[JobState][]JobState{
	JobQueued:  {JobRunning, JobCancelled, JobExpired},
	JobRunning: {JobYielded, JobCompleted, JobFailed, JobCancelled, JobExpired},
	JobYielded: {JobQueued, JobRunning, JobCancelled, JobExpired},
}

// TransitionObject returns a copy in the requested state or fails without
// mutating the input. Terminal objects cannot be revived or replayed.
func TransitionObject(object StagedObject, next ObjectState) (StagedObject, error) {
	if object.Validate() != nil || object.State != ObjectAvailable {
		return StagedObject{}, ErrInvalidTransition
	}
	allowed := []ObjectState{ObjectExpired, ObjectCancelled}
	if object.Kind == ObjectArtifact {
		allowed = append(allowed, ObjectConsumed)
	}
	if !slices.Contains(allowed, next) {
		return StagedObject{}, ErrInvalidTransition
	}
	object.State = next
	return object, nil
}

// TransitionJob returns a copy in the requested state or fails without
// mutating the input. Checkpoints survive yield/requeue transitions and remain
// bound to this job; callers clear them only under their producer protocol.
func TransitionJob(job Job, next JobState) (Job, error) {
	if job.Validate() != nil || !slices.Contains(jobTransitions[job.State], next) {
		return Job{}, ErrInvalidTransition
	}
	job.State = next
	return job, nil
}

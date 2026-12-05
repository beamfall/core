package producer

// CheckpointBinding returns the exact invocation commitment a checkpoint must
// echo. The invocation digest already binds job identity, ordered input
// metadata, plan/provider revisions, resources, causation, destination and
// expiries; checkpoint data itself remains producer-owned and mutable.
func CheckpointBinding(job Job) string { return job.InvocationBindingSHA256 }

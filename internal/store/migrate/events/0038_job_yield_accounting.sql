-- CORE-4040: a job that yields (refused admission by the governor, preempted
-- by playback, or checkpointing at a batch boundary) is re-claimed later, and
-- every claim raises attempt_count, which is also the lease fencing
-- generation and so must keep rising. yield_count counts the claims that
-- ended in a yield, so Console can show attempts as attempt_count minus
-- yield_count. wait_reason and waiting_since_ms record why a yielded job is
-- waiting for admission and since when; any other outcome clears them.
ALTER TABLE job ADD COLUMN yield_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE job ADD COLUMN wait_reason TEXT;
ALTER TABLE job ADD COLUMN waiting_since_ms INTEGER;

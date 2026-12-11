-- CORE-4040: every claim raises attempt_count, which is also the lease
-- fencing generation and so must keep rising, but a claim that ends in a
-- yield (refused admission by the resource governor, preemption by playback
-- or a scan, or a sweep checkpointing at a batch boundary) is not a failed
-- try. yield_count counts those claims, so GraphQL and the Console report
-- attempts as attempt_count minus yield_count.
ALTER TABLE job ADD COLUMN yield_count INTEGER NOT NULL DEFAULT 0 CHECK (yield_count >= 0);

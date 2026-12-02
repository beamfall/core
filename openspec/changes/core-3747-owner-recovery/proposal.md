# Require data directory ownership for startup recovery

Ticket CORE-3747 (CORE-3164 slice F).

Store startup can replay durable operation state and remove abandoned scratch files. An
inspection command can currently trigger that work alongside the running server.

Require exclusive data directory ownership for recovery. Serve recovers after acquiring
the data directory lock and before starting listeners or jobs. Offline store writers hold
the same lock through recovery and the requested write. Inspection commands leave pending
recovery alone. Restore drills recover their private copy.

An owner stops on recovery failure and releases the lock. Tests exercise competing
openers, offline writer refusal, and recovery on a restored copy. Reverting the change
restores the prior startup behavior. The change requires no schema or wire changes.

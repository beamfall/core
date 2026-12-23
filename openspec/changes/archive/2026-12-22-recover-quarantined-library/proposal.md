# Recover a quarantined library offline

CORE-4941 follows CORE-4937. Provide an explicit, authenticated operator
command for recovering the latest committed catalog after an interrupted
shutdown. Keep the original data directory as rollback evidence.

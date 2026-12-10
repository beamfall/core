# Tasks

- [x] Keyed governor admission with oldest-waiter-first fairness and a read-only snapshot
- [x] Reap sweep leases held past the bound when work is waiting
- [x] Wake job claimers when a slot frees while jobs wait; short retry for budget and turn refusals
- [x] Rate-limited refused-admission log with reason and waiting time
- [x] Events migration 0038 and store yield accounting
- [x] GraphQL job fields, governor leases and waiters; wire contract 3.27.0
- [x] Console waiting state in every locale
- [x] Tests: incumbent fairness, reap, admission after playback, yield accounting, wait start reset, slot-freed wake, refusal log, Console

## 1. Server

- [x] 1.1 Count each offline finish of a watched title once
- [x] 1.2 Store the position of an unfinished offline rewatch
- [x] 1.3 Log both so a projection rebuild reproduces them

## 2. Tests

- [x] 2.1 Store: two finishes, resend, delivery order, known finishes, a late online report,
      unfinished rewatch, rewatch of imported history, rebuild
- [x] 2.2 Graph: the watched observer hears of each finish once

## 3. Close

- [ ] 3.1 `openspec validate --all --strict`, then archive the change
- [ ] 3.2 `make gate`

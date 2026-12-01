## 1. Stream-Token key

- [x] 1.1 Exclusive, atomic first-boot key publication with read-back for the losing boot
- [x] 1.2 Forced two-boot race test and an eight-boot test

## 2. Governor heavy jobs

- [x] 2.1 `RetireJobs` and `WaitJobs` with idempotent releases
- [x] 2.2 App teardown retires and joins heavy jobs before the store closes
- [x] 2.3 Governor and app tests driven by channels, no sleeps

## 3. Node sessions

- [x] 3.1 Race test: shutdown joins a handler inside its session admission

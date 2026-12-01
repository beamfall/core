## 1. Shared errors

- [x] 1.1 `ErrorState` renders a retry, contextual or reload action and can focus it once
- [x] 1.2 `ErrorLine` optional retry without changing its bare markup
- [x] 1.3 Contract tests: action always present, retry runs, single alert, focus not trapped

## 2. Viewer bootstrap

- [x] 2.1 Setup probe: AbortSignal, 10 s bound, retryable timeout state, announced placeholder
- [x] 2.2 Session pending: 20 s bound to a retryable timeout state
- [x] 2.3 Distinct stale-client, incompatible-server, timeout and transient states
- [x] 2.4 Tests: aborted probe and retry, timeout and retry, compat reload, prior-profile routes dropped

## 3. Deferred

- [ ] 3.1 Pass consumer-specific `onRetry` refetches in Console and Manage sections (reload today)
- [ ] 3.2 Desktop and narrow screenshots of loading, timeout, generic, offline and auth-rejection states
- [ ] 3.3 axe pass and `make web-ui-e2e-smoke` on the landing gate

## ADDED Requirements

### Requirement: Shared errors carry a recovery action

The web UI's shared `ErrorState` SHALL render exactly one alert and one operable recovery action:
the consumer's retry when provided, a contextual action when provided, and otherwise a page reload.
When asked to, it SHALL move focus to that action once, without trapping focus.

#### Scenario: Consumer without a retry

- **WHEN** a surface renders `ErrorState` without `onRetry` or `action`
- **THEN** a "Reload" button is shown and reloads the page when activated

#### Scenario: Consumer with a retry

- **WHEN** a surface renders `ErrorState` with `onRetry`
- **THEN** a "Try again" button runs that retry

### Requirement: Viewer bootstrap waits are bounded

The Viewer SHALL abort the setup probe on unmount and after a bound, and SHALL replace a session
read that has not settled within its bound with a retryable error. Waits SHALL render a nonblank,
announced placeholder, and no route of a prior profile SHALL stay mounted once its session clears.

#### Scenario: Probe outlives its bound

- **WHEN** the setup probe has not answered within its bound
- **THEN** the probe's signal is aborted and a focused "Try again" action re-runs it

#### Scenario: Session never settles

- **WHEN** the session read has not settled within its bound
- **THEN** the Viewer shows a "taking too long" error whose retry refreshes the session and restarts the bound

#### Scenario: Stale client

- **WHEN** the server refuses the client as too old
- **THEN** the Viewer asks the user to reload instead of reporting the server unreachable

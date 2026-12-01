## ADDED Requirements

### Requirement: Shared error states offer an action

Every shared web error state SHALL show its message with a concrete action: Try again when the
surface can refetch, otherwise Reload.

#### Scenario: Console section load fails

- **WHEN** a console section's query fails
- **THEN** the section shows its error message and a Try again button that refetches it

#### Scenario: No refetch available

- **WHEN** an error state has no retry handler
- **THEN** it shows a Reload button that reloads the page

### Requirement: Viewer session failure names its cause

The viewer SHALL distinguish an offline browser, an unreachable server and an outdated client
when the session cannot load, and SHALL move focus to the failure heading.

#### Scenario: Browser offline

- **WHEN** the session fails while the browser reports offline
- **THEN** the viewer says the device is offline, does not poll, and retries when it comes online

#### Scenario: Server unreachable

- **WHEN** the session fails while the browser is online
- **THEN** the viewer says it cannot reach the server, retries with backoff, and offers Try again

#### Scenario: Client outdated

- **WHEN** the server refuses the client as incompatible
- **THEN** the viewer asks for a reload and does not retry on its own

# plugin-surface-templates Specification

## Purpose

Define how plugins select host-owned UI templates and bind typed data, state and actions without
shipping client rendering code.

## ADDED Requirements

### Requirement: Plugins select versioned host-owned templates

Core SHALL accept only template identifiers and versions from a closed, host-owned vocabulary.
Plugins SHALL configure templates through typed bindings and localized data and SHALL NOT provide
executable UI, style, markup, network or authorization logic.

#### Scenario: Render a supported plugin surface

- **WHEN** an active plugin declares a template version supported by the connected client
- **THEN** Core exposes only its validated typed bindings and the client renders host-owned components

#### Scenario: Reject arbitrary UI

- **WHEN** a plugin manifest contains an unknown template, slot, binding type or executable payload
- **THEN** admission fails closed with a bounded diagnostic and no part of that surface executes

### Requirement: The template catalog covers platform workflows

The host template vocabulary SHALL cover catalog browse and detail, search/discovery, setup/config/auth,
import, jobs, staged review, approval, health, live schedules, shared sessions, playback companions,
interactive runtimes, generation and spatial/temporal collections. Template and slot names SHALL describe interaction
shape, never a media domain or third-party service.

#### Scenario: Express an active plugin workflow without a domain page

- **WHEN** a plugin needs a workflow represented by a catalog template
- **THEN** it can bind its data and server-performed actions without a client branch on plugin ID

#### Scenario: Launch an interactive runtime

- **WHEN** a plugin binds launch prerequisites, input devices, mappings, checkpoints and reconnect state to an interactive-session template
- **THEN** the host renders and authorizes those typed slots without a domain-specific player or arbitrary plugin UI

### Requirement: Templates carry complete state families

Every template SHALL define loading, refreshing, ready, empty, no-results, setup-required,
auth-required, permission-required, offline, stale, degraded, error, partial-error, cancelled,
unauthorized, restricted, relocked and complete behavior where applicable. Core SHALL derive the
truthful state and SHALL preserve reveal and authorization non-disclosure.

#### Scenario: A plugin source fails while cached data exists

- **WHEN** a permitted surface has reveal-safe last-good data and refresh fails
- **THEN** the host renders that data with the template's stale or degraded state and sanitized remediation

#### Scenario: A restricted contribution is not visible

- **WHEN** the active Profile is not allowed to know a surface or contribution exists
- **THEN** Core omits it and its absence is indistinguishable from no contribution

### Requirement: Forms, jobs and actions stay host-authoritative

Form fields SHALL use typed host controls. Secrets SHALL use host secret handoff and SHALL NOT
appear in manifests, job payloads or result bindings. Actions SHALL be server-performed descriptors
subject to host permissions, confirmation, idempotency and audit policy. Job surfaces SHALL expose
bounded progress, checkpoint, cancellation, retry and sanitized result state.

#### Scenario: Run an import that can resume

- **WHEN** a plugin binds an Importer to an import-flow template
- **THEN** the host collects its declared input securely, previews it where supported, runs a durable job and renders checkpointed progress and partial results

### Requirement: Child contributions are bounded and typed

A template MAY expose host-owned child contribution slots. Core SHALL validate parent compatibility,
slot version, contribution identity, permission, sensitivity, ordering and budgets before exposing
a child. Contributions SHALL NOT recurse, replace required slots or access undeclared parent or
sibling data.

#### Scenario: Enrichment contributes review suggestions

- **WHEN** an active enrichment provider declares a compatible review-suggestion contribution
- **THEN** the parent review template renders the bounded typed suggestions with host accept/reject actions

#### Scenario: Child plugin is inactive

- **WHEN** a compatible child is installed but inactive
- **THEN** the host performs no child query, hydration, storage or render work

### Requirement: Clients negotiate support with deterministic fallback

Clients SHALL advertise supported template and slot version ranges. Core SHALL select the highest
compatible declaration or a plugin-declared safe fallback. It SHALL NOT send a workflow that the
client would only partially render.

#### Scenario: Client lacks a rich template

- **WHEN** the client cannot render a declared template version but supports its declared fallback
- **THEN** Core returns the fallback with an explicit capability diagnostic

### Requirement: Template conformance includes accessibility and performance

Every template version SHALL ship shared semantic fixtures for all supported clients. Fixtures SHALL
cover focus/touch order, accessibility, Reduce Motion, text expansion, state transitions, unknown
vocabulary, offline behavior and reveal/relock. Each template SHALL impose bounded slots, items,
actions and child contributions, independently cancellable hydration, virtualization and measurable
payload, query, first-content and frame-time budgets.

#### Scenario: Render a very large collection

- **WHEN** a surface binds a collection larger than its inline budget
- **THEN** the client renders only a virtualized/paged window with stable keys and Core does not hydrate hidden or unsupported slots


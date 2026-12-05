# Declarative plugin surface templates

Ticket: CORE-204 (`https://github.com/beamfall/core/issues/204`).

## Why

Plugins can currently declare one browse Layout and a small number of detail Layouts composed from
fixed Sections. That is enough for catalog rails, grids and basic entity pages, but not for the
setup, discovery, playback, review, job, health and integration workflows already present in active
plugins. Those workflows consequently live in client-specific code or cannot be surfaced at all.
The result is domain hardcoding, cross-client drift, and plugins whose backend capability has no
portable UI.

Beamfall should own a tested, accessible and bounded catalog of surface templates. A plugin should
select templates, bind typed host data and actions to named slots, and supply labels and policy; it
must never ship executable client UI.

## What Changes

- Generalize `LayoutSpec` from the fixed browse/detail pair into versioned, host-owned templates
  with typed slots and explicit capability negotiation.
- Cover catalog browse/detail plus search/discovery, setup/config/auth, import, long-running jobs,
  staged review, health/diagnostics, request/approval, live guide, playback companion/session and
  generation workflows.
- Make loading, empty, no-result, error, offline/stale, unauthorized, restricted and setup-required
  states part of every template contract rather than plugin-authored pages.
- Add bounded child-extension contribution points so a parent surface can accept compatible tabs,
  actions, filters or status panels without granting layout or code execution authority.
- Require the same safety, accessibility, performance and rendering-conformance guarantees on
  every template and client.

## Non-goals

- Downloaded JavaScript, WebViews, plugin-defined styling, arbitrary layout trees or plugin code in
  a client.
- Domain-named Core templates or slots.
- Replacing Core-owned navigation, authorization, confirmation, secret storage or job execution.
- Implementing every template in this change. This change defines the coverage contract and staged
  delivery order.


# Actionable recovery states in the web app

Ticket: CORE-0060 (`queue:core:main`), UIFIX-COREWEB-RECOVERY-STATES-1.

## Why

Shared load failures in the web console showed a line of red text and nothing to do about it, and
the viewer's session failure said "Could not reach the server" even when the browser was offline
or the client was too old for the server. The setup probe placeholder had no accessible label.

## What Changes

- The shared `ErrorState` always offers an action: Try again when the caller supplies a retry,
  otherwise Reload. Every console consumer passes its refetch, and standalone retry buttons that
  sat beside an `ErrorState` fold into it.
- The viewer session failure names its cause: offline (retries when the browser comes back
  online), server unreachable (backs off and retries, with a manual Try again), or client outdated
  (Reload, no automatic retry). Its heading takes focus.
- The setup probe placeholder is a labelled busy region.

## Non-goals

- Route error boundaries, session pending, sign-in-again and access-ended screens, which already
  offer actions.
- Player and live TV surfaces.

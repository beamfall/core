# Nested wire schema follows the marshaled JSON

Ticket: CORE-0691 (AUDITFIX-WIRE-COORDINATED-RELEASE), `queue:core:main`. Partial slice; the wire
version that carries it is published once at the head of the landing stack.

## Why

The nested schema is reflected from Go result types, but a type with its own JSON marshaler can
write fields its struct does not export. `plugins` emits `libraryDefaults` for a restricted plugin,
and the published schema did not list it. The reflection also departed from `encoding/json` on
three rules no current result type exercises yet: unexported embedded structs, embedded
non-struct names, and byte arrays.

## What Changes

- `graphshape.WireShaper` lets a self-marshaling type declare the exact type it writes; the
  reflection publishes that type. `PluginInfo` marshals and publishes one shared struct.
- Reflection promotes fields of unexported embedded structs, keeps an embedded non-struct's Go
  name, and describes a byte array as a list, matching `encoding/json`.
- The nested schema adds `plugins.libraryDefaults` (`Icon`, `Restricted`). Additive; selection
  validation is unchanged.

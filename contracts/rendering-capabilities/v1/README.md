# Rendering-capability vocabulary v1

`vocabulary.json` is the static core-owned ADR-0138/ADR-0219 Tier-1 artifact.
Its IDs are closed, shape-named, domain-neutral, and mechanically derived from
renderable `Bundle` fields and their closed discriminator values.

Per-client capability profiles are live Client Contract assertions only. They
are not static registry artifacts and are not authoritative outside the running
build whose compatibility decision carries them.

## 1.1.0: Player Spec IDs

Vocabulary 1.1.0 adds the `playerspec-<field>-<value>` IDs (ADR-0246). They
are generated from the closed Player Spec vocabularies in
`internal/playerspec` (`playerspec.CapabilityEntries`), never hand-listed:
one ID per non-guaranteed transport control, sheet tab, playback option,
input mode, queue mode, marker behaviour and host `more` entry, plus
`playerspec-more-action` for any plugin `action:` entry. The host guarantees
(`play-pause`, `audio-subtitles`, the `info`, `audio` and `subtitles` tabs)
and the `none` values are never capabilities. `contracts/player-spec/v1`
documents how core filters a resolved Player Spec against a client's
declared set.

A client that declares a rendering profile must list every Player Spec ID it
renders: an omitted ID is filtered out of the spec that client receives.

## 1.3.0: duration and geo field types

Vocabulary 1.3.0 adds `config-duration`, `config-geo`, `field-duration` and
`field-geo`, following the field types of plugin SDK v0.7.13. Clients that do not
advertise them are unaffected, because negotiation is set intersection.

## 1.2.0: two Player Spec input values

Vocabulary 1.2.0 adds `playerspec-horizontal-skip-interval-scrubber` and
`playerspec-vertical-queue`, generated from the Player Spec input vocabularies
that gained those values (ADR-0246 §3.2).

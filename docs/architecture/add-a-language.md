# Add a language

Status: accepted
Date: 2026-12-11

Realizes: CORE-2105. Depends on the shared locale declaration (CORE-2104, spec
`openspec/specs/locale-declaration/spec.md`) and the server text rules in
[server-text-localization.md](server-text-localization.md).

A locale is one entry in `contracts/locales/locales.json`. Core and the web app derive their
locale lists and l10n checks from it. A locale is `in-progress` (built, key-parity checked, never
offered, missing keys fall back to `en` per key) until every key is translated, then `shipped`.

## 1. Scaffold core and web

```sh
script/l10n-add-locale.py eo --english-name Esperanto --native-name Esperanto [--direction rtl]
```

The tag must be a canonical BCP-47 tag (`eo`, `pt-BR`, `zh-Hant`). The script refuses a declared
tag and invents no translations. It:

- adds the locale to `contracts/locales/locales.json` as `in-progress`;
- re-vendors that file byte for byte to `internal/l10n/locales.json` and
  `internal/web/app/src/l10n/locales.json`;
- creates an empty `internal/l10n/catalog/<tag>.json` (server text);
- appends an empty, `TODO(l10n:<tag>)`-marked export to `internal/web/app/src/strings/catalog.ts`.

Empty catalogs are deliberate: copying English in would trip the "untranslated source text"
check, and an empty catalog falls back to `en` per key. `script/l10n-add-locale_test.sh` covers
the script and runs in `make gate`.

## 2. Translate

- **Server:** add `key: translation` pairs to `internal/l10n/catalog/<tag>.json`. Keep the
  `{name}` placeholders exactly as in `en.json`; a translation equal to the source text fails
  unless listed in `identicalToSource` in `internal/l10n/l10n_test.go`.
- **Web:** under the `export const <tag>` block in `catalog.ts`, spread each `strings/*.ts`
  file's `<tag>` block like `en` and `fr` do, and add a `<tag>:` block to each `strings/*.ts`
  file. Never put HTML in a string.
- Clients (Apple, Android, Windows) keep their own catalogs. See their repos' guides; core
  does not scaffold them (gap below).

## 3. Verify

- `go test ./internal/l10n/...` (on wsl-lanes: `GOWORK=off nice go test`), and in
  `internal/web/app`: `npx vitest run src/l10n src/strings.test.ts`. These check declaration
  shape, vendored copies, catalog and key parity.
- Look at it: run the web app with the locale selected via a development override, check long
  strings with `make web-text-expansion-gate` ([text-expansion gate](../release/localization-text-expansion-gate.md)),
  and for a right-to-left language check mirrored layout. Pseudo-locale and screenshot capture
  are not scripted yet.

## 4. Ship it

1. Set `"status": "shipped"` in `contracts/locales/locales.json`; re-copy it to the two vendored
   paths (`cp`). Shipped locales fail every parity check on a missing key.
2. Update store metadata for each store listing language (see `docs/store/`).
3. Land the client catalogs before core pins the new declaration: consumers first.
4. Run `make gate`.

## Not covered yet

- Translator-facing context for the web strings and the clients. Server text has it:
  `internal/l10n/context/en.json` holds one note per `en.json` key and
  `TestSourceStringsHaveTranslatorContext` fails a new key without one (CORE-2105). Add the note
  in the same change as the key.
- Scaffolds for the Apple (`.xcstrings`/`.lproj`), Android (`values-xx`) and Windows (`.resw`)
  clients, and a pseudo-locale generator.

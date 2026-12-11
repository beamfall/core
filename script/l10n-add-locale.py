#!/usr/bin/env python3
"""Scaffold a new locale in core (CORE-2105). Guide: docs/architecture/add-a-language.md.

    script/l10n-add-locale.py TAG --english-name NAME --native-name NAME [--direction ltr|rtl] [--root DIR]

Declares TAG as `in-progress` in contracts/locales/locales.json, re-vendors that file byte for
byte into the Go server and the web app, creates an EMPTY server catalog
(internal/l10n/catalog/TAG.json) and an EMPTY web catalog (export in
internal/web/app/src/strings/catalog.ts). Nothing is translated: every key falls back to the
source locale per key until a translator fills it in, and the locale is never offered while
`in-progress`. Fails without writing anything if TAG is already declared.
"""
import argparse, json, re, shutil, sys
from pathlib import Path

DECL = "contracts/locales/locales.json"
VENDORED = ["internal/l10n/locales.json", "internal/web/app/src/l10n/locales.json"]
SERVER_CATALOG = "internal/l10n/catalog/{tag}.json"
WEB_CATALOG = "internal/web/app/src/strings/catalog.ts"
TAG_RE = re.compile(r"^[a-z]{2,3}(-[A-Z][a-z]{3})?(-([A-Z]{2}|\d{3}))?$")


def web_block(tag):
    ident = re.sub(r"-(\w)", lambda m: m.group(1).upper(), tag)
    lines = [
        f"// TODO(l10n:{tag}): untranslated scaffold (CORE-2105). Keys missing here resolve to the",
        "// source locale per key; add translations here, then flip the locale to `shipped`.",
        f"export const {ident} = {{}} as const;",
    ]
    if ident != tag:
        lines.append(f'export {{ {ident} as "{tag}" }};')
    return "\n".join(lines) + "\n"


def main(argv):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("tag")
    p.add_argument("--english-name", required=True)
    p.add_argument("--native-name", required=True)
    p.add_argument("--direction", choices=["ltr", "rtl"], default="ltr")
    p.add_argument("--root", default=str(Path(__file__).resolve().parent.parent))
    a = p.parse_args(argv)
    root = Path(a.root)
    if not TAG_RE.match(a.tag):
        sys.exit(f"l10n-add-locale: {a.tag!r} is not a canonical BCP-47 tag (for example eo, pt-BR, zh-Hant)")
    decl_path = root / DECL
    text = decl_path.read_text(encoding="utf-8")
    decl = json.loads(text)
    if any(l["tag"] == a.tag for l in decl["locales"]):
        sys.exit(f"l10n-add-locale: {a.tag} is already declared")
    catalog = root / SERVER_CATALOG.format(tag=a.tag)
    web = root / WEB_CATALOG
    if catalog.exists():
        sys.exit(f"l10n-add-locale: {catalog} already exists")
    entry = {"tag": a.tag, "englishName": a.english_name, "nativeName": a.native_name,
             "direction": a.direction, "status": "in-progress"}
    # Insert one line after the last locale line, matching the file's one-entry-per-line layout.
    lines = text.split("\n")
    end = max(i for i, l in enumerate(lines) if l.strip() == "]")
    last = end - 1
    lines[last] = lines[last].rstrip() + ","
    pad = " " * max(0, 10 - len(a.english_name))
    lines.insert(end, "    {" + ", ".join(
        f'"{k}": {json.dumps(v, ensure_ascii=False)}' + (pad if k == "englishName" else "")
        for k, v in entry.items()) + "}")
    new = "\n".join(lines)
    json.loads(new)  # must stay valid
    web_text = web.read_text(encoding="utf-8")
    decl_path.write_text(new, encoding="utf-8")
    for v in VENDORED:
        shutil.copyfile(decl_path, root / v)
    catalog.write_text("{}\n", encoding="utf-8")
    web.write_text(web_text.rstrip("\n") + "\n\n" + web_block(a.tag), encoding="utf-8")
    print(f"scaffolded {a.tag} (in-progress): {DECL}, {', '.join(VENDORED)},")
    print(f"  {catalog.relative_to(root)}, {WEB_CATALOG}")
    print("nothing was translated; next steps: docs/architecture/add-a-language.md")


if __name__ == "__main__":
    main(sys.argv[1:])

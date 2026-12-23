# Read legacy media tags as Windows-1252

Ticket: CORE-5044 (`queue:core:main`).

## Why

ID3v1 tags, and some other old tags, declare no text encoding and usually hold Latin-1 or
Windows-1252 bytes. ffprobe replaces every byte that is not valid UTF-8 with U+FFFD in its JSON, so
"Jürgens" is stored as "J�rgens" and the original letter is lost before core sees it.

## What Changes

- Probes that read tag or chapter text ask ffprobe for the original bytes.
- Core reads each string that is not valid UTF-8 as Windows-1252. Valid UTF-8 is unchanged, and one
  file can mix both.
- UTF-8 that a fixed-width field cut inside its last character loses only that partial character.

Out of scope: detecting other legacy encodings (Shift-JIS, GBK, Windows-1251), and repairing values
already stored. An unchanged file is not probed again, so its stored value stays until the file's
modification time or content changes.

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

- A scan reads the tags of an unchanged file again when its stored title or a tag-derived parser field
  holds U+FFFD, so values damaged before this change are repaired. Each file is read again once.

Out of scope: detecting other legacy encodings (Shift-JIS, GBK, Windows-1251), and repairing fields
or entities written by a metadata hydrator (music, podcasts, audiobooks). Those stay as stored until
the file's content changes.

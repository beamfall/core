- [x] Request unreplaced strings from ffprobe in every tag and chapter reader
- [x] Decode strings that are not UTF-8 before parsing the JSON
- [x] Tests: Latin-1, valid UTF-8, mixed and cut tags, through real ffprobe
- [x] Probe unchanged files whose stored tag text holds U+FFFD, once per file
- [x] Tests: repair, manual edit and lock kept, one read per file, failed or empty probe retried, resume, multi-part items,
  attached versions, pinned parts, several roots

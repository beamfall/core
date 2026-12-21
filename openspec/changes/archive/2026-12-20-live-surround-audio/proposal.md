# Live TV keeps 5.1 surround for clients that declare it

Ticket: CORE-4891 (`queue:core:main`).

## Why

Every live encode normalizes audio to stereo AAC (`internal/livetune`), so a broadcast's 5.1 track
reaches a home-theatre client as stereo even though the same client gets E-AC-3 5.1 for on-demand
transcodes. Competing live-TV apps advertise Dolby Digital 5.1 on live channels.

## What Changes

- Two new live renditions, `remux-surround` and `h264-surround`, match the existing `remux` and
  `h264` video handling and encode audio as 5.1 E-AC-3 instead of stereo AAC.
- `playbackInfo` picks a surround rendition for a live Media under the same rule the on-demand
  transcode uses for its E-AC-3 target: the profile declares E-AC-3 with six or more channels, its
  downstream audio is not stereo, and no matched quirk denies E-AC-3 or caps audio below six
  channels. Every other client keeps the stereo renditions.
- Surround and stereo viewers of one channel run separate shared sessions, so each counts toward
  the tune and transcode limits like any other rendition.

## Impact

- `internal/livetune`: the two renditions and their FFmpeg settings.
- `internal/playback`: the rendition choice. The grant binds the chosen rendition as before.
- No wire or schema change: the rendition rides in the existing playlist path and grant.
- A stereo source in a surround rendition is upmixed by FFmpeg, as on-demand transcodes already do
  for a source whose channel count is unknown.

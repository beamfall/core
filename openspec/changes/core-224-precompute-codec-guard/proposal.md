# Reject unsupported precomputed video codecs

Ticket: CORE-224.

## Why

Precompute requests record a caller-supplied codec, but the generator currently
always produces H.264 and the generated master advertises AVC. Accepting another
codec can therefore publish metadata that does not describe the bytes.

## What Changes

- Precompute validation accepts only the H.264 codec the generator implements.
- Unsupported or differently cased codec values fail before a job is enqueued or
  an output artifact is generated.
- The bounded fMP4 initialization section is parsed before publication; output
  whose video sample entry is not H.264 fails closed and cannot displace a prior
  Ready artifact.

## Non-goals

- Adding HEVC or another precompute encoder.
- Changing the live HLS ladder.

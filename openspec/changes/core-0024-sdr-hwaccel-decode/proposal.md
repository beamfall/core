# Hardware decode for live HLS transcodes (SDR)

Ticket: CORE-0024 (`queue:core:main`, FFMPEG-HWACCEL-DECODE-CHAIN-1).

## Why

Live HLS transcodes of 8-bit SDR sources decoded on the CPU even when the host had a working
hardware decoder. The SDR device-decode gate only checked that a filter name was listed (and took
VideoToolbox on faith), so a host whose decoder could not run the chain had no verified fallback,
and VideoToolbox frames were copied back to system memory before the hardware encoder.

## What Changes

- The SDR device-decode probe runs the production argv: it encodes a small software sample,
  decodes it once in software as a control and once through the device chain, and certifies the
  chain only when both pictures match. Verdicts are `working`, `configured-but-failed` or
  `unavailable`, cached per backend, codec and FFmpeg identity, and prewarmed at startup.
- h264, hevc and av1 SDR sources are eligible; only a `working` verdict switches a transcode to
  device decode. Every other verdict keeps today's software decode argv.
- VideoToolbox keeps frames on the device (`videotoolbox_vld` output, `scale_vt`).
- No wire contract change. Surfacing decode verdicts in the probe UI is deferred.

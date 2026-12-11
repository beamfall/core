# BUGREV0926-FU-CORE-HDR-TOKEN-TONEMAP-1 (CORE-0590)

`HDRFormatSDR` ("sdr") is a documented declaration token for `CapabilityProfile.HDRFormats`. A list holding it turns HDR gating on, so HDR sources transcode (tone-map) and SDR sources direct-play; an empty list stays ungated. A quirk denying "sdr" is rejected (not in `canonicalHDRFormats`). No wire change. The client-tonemap fallback in `FullTranscodeRefusal` is split to a follow-up (needs an HDR-preserving rendition).

Proof: `internal/playback/hdr_sdr_declaration_test.go`; red (undefined: HDRFormatSDR) without the change, green with it. `golangci-lint --new-from-rev` clean, gofmt clean.

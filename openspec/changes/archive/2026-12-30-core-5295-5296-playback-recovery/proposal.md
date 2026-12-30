# Recover playback context and background progress

CORE-5295 restores the ordered video context missing on a direct Web watch link. CORE-5296 bounds stalled preview encoders so detection can resume. Neither change alters the wire format, playback settings or stored schema.

CORE-5297 reduces repeated audio work. The library coverage check also found unrecognized authored title chapters. Classify only complete labels with safe positions, without lowering the shared-audio confidence threshold.

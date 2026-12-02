# Discover audiobook covers during library scans

CORE-3484

Grouped audio Parts currently bypass local Media artwork discovery. A single audio file can use a recognised sidecar, but the generic sidecar rules do not match the audiobook folder convention.

Enable a folder poster rule through the compiled audiobook parser hook. Resolve a named cover, another supported folder image, or an embedded picture from the default Version's first Part. Use the existing artwork slot and the audio-only library's image admission rule.

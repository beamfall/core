# Vendored Oscillux v0.2.30 (web)

The Web Viewer's audio visualizer (CORE-1309) and photo slideshow (CORE-2980) run Oscillux, the only source of visual effects
in Beamfall (ADR-0228). These files are copied unchanged from the Oscillux v0.2.30 release, cut
from rev `86f773d54e891e443b81e84149a3b058bdd491a5` under `AGPL-3.0-only` (ADR-0233). Core adds no
licence terms to them. `pin.json` records the release assets and their SHA-256 sums.

- `wasm/`: the `oscillux-wasm.tgz` package as released (`@oscillux/core`), with its licence,
  notices and third-party licences.
- `glsl300/`: the subset of `oscillux-glsl300.zip` the viewer draws: `index.json` (the bundle's
  own SHA-256 list for every file kept here), the shared vertex shader, every visual (all 63 `.web.frag` legs), the
  present pass, the switch pass, the six frame flash limiter passes, the photo slideshow pass
  (`slideshow/slideshow.frag`) and `legal/`.
- `visuals.json`: the fields of every visual in the release set the shader legs ship, in the
  catalog's `catalogOrder`: from `shaders/manifest.json`, with the header, palette, trail decay,
  params and post of each rebuilt original in `shaders/originals/manifest.json` that overrides it,
  at the pinned rev (both SHA-256s are in the file).

`wasm/oscillux_bg.wasm` and its glue `wasm/oscillux.js` come from the same v0.2.30 build and
were updated together from 0.2.28 (sha256 of the binary
`b16bdcfde8d586f5e08897c135414e6b8d69d1a9a5db0e0f2f93f3856a6ab07c`);
`src/areas/viewer/player/visualizer/oscillux.vendor.test.ts` fails if any import a pinned binary
declares is missing from its glue.

Never edit these bytes. A change belongs in Oscillux; take it here by vendoring a new release
and updating `pin.json`. The host glue that drives them is
`src/areas/viewer/player/visualizer/` and, for the slideshow pass,
`src/areas/slideshow/lib/slideshowMotion.ts`.

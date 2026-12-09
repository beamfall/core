# Design

- `ffmpeg.AnalyzeCopyPeak` / `Runner.ProbeCopyPeak`: ffprobe packet CSV, DTS-based cuts, ceil-rounded
  saturating rates, hard packet/line caps.
- `copy_peak_facts` catalog table keyed by (content_fingerprint, algorithm); a row is written only
  after a complete successful scan, so cancellation or read errors leave no partial fact.
- Evidence = {algorithm, peak bps}. The rung is `peak + audio budget + mux overhead`, saturating.
- Evidence rides in the signed grant so every layer rebuilds the same rung without a store read.

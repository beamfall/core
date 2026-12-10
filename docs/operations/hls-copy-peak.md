# HLS copy-video peak evidence

When a source's video can be copied and only the audio needs converting, Core
advertises the copied-video rendition with the **measured peak** bit rate of
the segments it will serve, plus the audio budget. It never guesses.

- A background job, `copy-peak-scan`, streams the file's video packets through
  ffprobe, cuts them into 4 s segments at keyframes and records the largest
  segment rate. The result is stored per content fingerprint and analyzer
  version (`copy_peak_facts`), so a replaced file is measured again.
- The first request for a file without evidence is served as a bounded
  transcode and queues the scan. Later requests copy the video.
- Multi-Part items need every Part measured; the largest peak is advertised.
- The peak travels in the playback grant (`hlsCopyPeakBps`,
  `hlsCopyPeakAlg`), so `playbackInfo`, the HLS master and the byte route
  report the same number. A grant with no valid evidence cannot open a
  copied-video session.
- `AVERAGE-BANDWIDTH` is not emitted.

A scan reads the whole file once at background priority. If the media sits on
a slow network share, expect the first play of each file to transcode.

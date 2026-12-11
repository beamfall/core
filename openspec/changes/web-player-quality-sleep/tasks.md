## 1. Quality per Profile (CORE-3714)

- [x] 1.1 Keep the remembered quality step under the playing Profile, keeping a legacy step until a Profile picks again
- [x] 1.2 vitest for per-Profile storage and the playback-info `maxStreamingBitrate`

## 2. Sleep timer for video (CORE-3696, web)

- [x] 2.1 Export the sleep timer row and render it in the video settings sheet
- [x] 2.2 Run the timer for video items; an end-of-item timer holds Up Next and "still watching"
- [x] 2.3 vitest for the row, arming, cancelling, expiry and carrying into the next item

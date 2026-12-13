import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PlaybackInfo } from "../lib/playback";
import {
  buildPlaybackInfoParts,
  formatPlaybackInfoOverlay,
  INFO_OVERLAY_MS,
  INFO_OVERLAY_STORAGE_KEY,
  loadPlaybackInfoOverlayEnabled,
  type PlaybackInfoOverlayLabels,
  savePlaybackInfoOverlayEnabled,
} from "./playbackInfoOverlay";

const labels: PlaybackInfoOverlayLabels = {
  directPlay: "Direct play",
  directStream: "Direct stream",
  preparedStream: "Prepared stream",
  transcode: "Transcode",
  mono: "Mono",
  stereo: "Stereo",
  channels: (count) => `${count} ch`,
};

describe("playbackInfoOverlay parts builder (CORE-4551)", () => {
  it("formats resolution, HDR, selected audio track, and decision joined by middle dots", () => {
    const info: PlaybackInfo = {
      mediaClass: "video",
      decision: "direct-play",
      sourceVideo: { resolution: "4K", hdr: "hdr10" },
      audioTracks: [
        { streamIndex: 1, codec: "aac", channels: 2 },
        { streamIndex: 2, codec: "eac3", channels: 6, selected: true },
      ],
    };
    expect(buildPlaybackInfoParts(info, labels)).toEqual([
      "4K",
      "HDR10",
      "Dolby Digital Plus 5.1",
      "Direct play",
    ]);
    expect(formatPlaybackInfoOverlay(info, labels)).toBe(
      "4K · HDR10 · Dolby Digital Plus 5.1 · Direct play",
    );
  });

  it("maps every supported HDR format and omits SDR or empty HDR", () => {
    expect(
      buildPlaybackInfoParts(
        { mediaClass: "video", sourceVideo: { resolution: "4K", hdr: "dolby-vision-p5" } },
        labels,
      ),
    ).toEqual(["4K", "Dolby Vision"]);
    expect(
      buildPlaybackInfoParts(
        { mediaClass: "video", sourceVideo: { resolution: "4K", hdr: "hdr10plus" } },
        labels,
      ),
    ).toEqual(["4K", "HDR10+"]);
    expect(
      buildPlaybackInfoParts(
        { mediaClass: "video", sourceVideo: { resolution: "1080p", hdr: "sdr" } },
        labels,
      ),
    ).toEqual(["1080p"]);
    expect(
      buildPlaybackInfoParts(
        { mediaClass: "video", sourceVideo: { resolution: "1080p", hdr: "SDR" } },
        labels,
      ),
    ).toEqual(["1080p"]);
    expect(
      buildPlaybackInfoParts(
        { mediaClass: "video", sourceVideo: { resolution: "1080p", hdr: "" } },
        labels,
      ),
    ).toEqual(["1080p"]);
  });

  it("falls back to the first audio track and formats Mono, Stereo, 5.1, 7.1, and N ch", () => {
    const cases: Array<[number | undefined, string]> = [
      [1, "AAC Mono"],
      [2, "AAC Stereo"],
      [6, "AAC 5.1"],
      [8, "AAC 7.1"],
      [4, "AAC 4 ch"],
      [undefined, "AAC"],
    ];
    for (const [channels, expected] of cases) {
      expect(
        buildPlaybackInfoParts(
          {
            mediaClass: "video",
            audioTracks: [{ streamIndex: 1, codec: "aac", channels }],
          },
          labels,
        ),
      ).toEqual([expected]);
    }
  });

  it("maps every playback decision and omits unknown or missing decisions", () => {
    expect(
      buildPlaybackInfoParts({ mediaClass: "video", decision: "direct-stream" }, labels),
    ).toEqual(["Direct stream"]);
    expect(
      buildPlaybackInfoParts({ mediaClass: "video", decision: "precomputed-rendition" }, labels),
    ).toEqual(["Prepared stream"]);
    expect(buildPlaybackInfoParts({ mediaClass: "video", decision: "transcode" }, labels)).toEqual([
      "Transcode",
    ]);
    expect(
      buildPlaybackInfoParts({ mediaClass: "video", decision: "unavailable" }, labels),
    ).toEqual([]);
  });

  it("omits missing facts and returns empty for null, empty, or audio-only items", () => {
    expect(buildPlaybackInfoParts(null, labels)).toEqual([]);
    expect(buildPlaybackInfoParts({}, labels)).toEqual([]);
    expect(formatPlaybackInfoOverlay({}, labels)).toBe("");
    expect(
      buildPlaybackInfoParts(
        {
          mediaClass: "audio",
          decision: "direct-play",
          audioTracks: [{ streamIndex: 1, codec: "flac", channels: 2, selected: true }],
        },
        labels,
      ),
    ).toEqual([]);
  });

  it("uses the 3-second display duration constant", () => {
    expect(INFO_OVERLAY_MS).toBe(3000);
  });
});

describe("playbackInfoOverlay storage (CORE-4551)", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it("defaults to enabled and disables when 'off' is stored", () => {
    expect(loadPlaybackInfoOverlayEnabled()).toBe(true);

    savePlaybackInfoOverlayEnabled(false);
    expect(window.localStorage.getItem(INFO_OVERLAY_STORAGE_KEY)).toBe("off");
    expect(loadPlaybackInfoOverlayEnabled()).toBe(false);

    savePlaybackInfoOverlayEnabled(true);
    expect(window.localStorage.getItem(INFO_OVERLAY_STORAGE_KEY)).toBe("on");
    expect(loadPlaybackInfoOverlayEnabled()).toBe(true);
  });

  it("falls back safely when localStorage throws", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });

    expect(loadPlaybackInfoOverlayEnabled()).toBe(true);
    expect(() => savePlaybackInfoOverlayEnabled(false)).not.toThrow();
  });
});

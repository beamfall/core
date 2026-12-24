import { describe, expect, it } from "vitest";
import {
  buildCastLoad,
  CAST_RECEIVER_PROFILE,
  type CastPlaybackInfo,
  castProfileForModel,
} from "./castMedia";

const origin = "https://server.example:8443";

const info: CastPlaybackInfo = {
  mediaClass: "video",
  streams: [{ kind: "hls", url: "/api/media/hls/tok/master.m3u8" }],
  timeline: { positionSeconds: 754 },
  captionTracks: [
    { id: "sidecar-a-0", url: "/api/media/sidecar/tok/0.vtt", format: "srt", language: "en" },
    {
      id: "sidecar-a-1",
      url: "/api/media/sidecar/tok/1.vtt",
      format: "srt",
      language: "fr",
      sdh: true,
    },
    { id: "muxed-a-3", format: "hdmv_pgs_subtitle", streamIndex: 3, language: "de" },
    { id: "sidecar-a-2", url: "/api/media/sidecar/tok/2.ass", format: "ass", language: "es" },
  ],
  selectedSubtitleTrack: { track: { language: "fr", kind: "sidecar", roles: { sdh: true } } },
};

describe("CAST_RECEIVER_PROFILE", () => {
  it("declares the Default Media Receiver as a chromecast client", () => {
    expect(CAST_RECEIVER_PROFILE.client).toBe("chromecast-default-receiver");
    expect(CAST_RECEIVER_PROFILE.containers).toEqual(["mp4"]);
    expect(CAST_RECEIVER_PROFILE.videoCodecs.map((cap) => cap.codec)).toEqual(["h264"]);
    expect(CAST_RECEIVER_PROFILE.audioCodecs).toEqual([{ codec: "aac", maxChannels: 2 }]);
    expect(CAST_RECEIVER_PROFILE.hdrFormats).toEqual(["sdr"]);
    expect(CAST_RECEIVER_PROFILE.subtitleFormats).toEqual(["webvtt"]);
  });

  it("asks for no more than the 720-line floor the core quirks baseline enforces", () => {
    expect(CAST_RECEIVER_PROFILE.videoCodecs.map((cap) => cap.maxHeight)).toEqual([720]);
  });
});

describe("castProfileForModel", () => {
  it("maps Chromecast Ultra case-insensitively and by client id", () => {
    for (const model of ["Chromecast Ultra", "chromecast ultra", "chromecast-ultra"]) {
      const profile = castProfileForModel(model);
      expect(profile.client).toBe("chromecast-ultra");
      expect(profile.containers).toEqual(["mp4"]);
      expect(profile.videoCodecs.map((cap) => cap.codec)).toEqual(["hevc", "h264", "vp9"]);
      expect(profile.videoCodecs.every((cap) => cap.maxHeight === 2160)).toBe(true);
      expect(profile.audioCodecs).toEqual([
        { codec: "aac", maxChannels: 6 },
        { codec: "ac3", maxChannels: 6 },
        { codec: "eac3", maxChannels: 6 },
      ]);
      expect(profile.hdrFormats).toEqual(["hdr10", "dolby-vision-p5", "dolby-vision-p8"]);
      expect(profile.downstreamAudio).toBeUndefined();
    }
  });

  it("maps Chromecast with Google TV case-insensitively and by client id", () => {
    for (const model of [
      "Chromecast with Google TV",
      "Chromecast with Google TV (4K)",
      "Chromecast Google TV",
      "chromecast-google-tv",
    ]) {
      const profile = castProfileForModel(model);
      expect(profile.client).toBe("chromecast-google-tv");
      expect(profile.videoCodecs.map((cap) => cap.codec)).toEqual(["hevc", "h264", "vp9"]);
      expect(profile.videoCodecs.every((cap) => cap.maxHeight === 2160)).toBe(true);
      expect(profile.audioCodecs).toEqual([
        { codec: "aac", maxChannels: 6 },
        { codec: "ac3", maxChannels: 6 },
        { codec: "eac3", maxChannels: 6 },
      ]);
      expect(profile.hdrFormats).toEqual([
        "hdr10",
        "hdr10plus",
        "hlg",
        "dolby-vision-p5",
        "dolby-vision-p8",
      ]);
      expect(profile.downstreamAudio).toBeUndefined();
    }
  });

  it("maps Google TV Streamer case-insensitively and by client id, including AV1", () => {
    for (const model of [
      "Google TV Streamer",
      "Google TV Streamer (4K)",
      "google tv streamer",
      "chromecast-google-tv-streamer",
    ]) {
      const profile = castProfileForModel(model);
      expect(profile.client).toBe("chromecast-google-tv-streamer");
      expect(profile.videoCodecs.map((cap) => cap.codec)).toEqual(["hevc", "h264", "vp9", "av1"]);
      expect(profile.videoCodecs.every((cap) => cap.maxHeight === 2160)).toBe(true);
      expect(profile.audioCodecs).toEqual([
        { codec: "aac", maxChannels: 6 },
        { codec: "ac3", maxChannels: 6 },
        { codec: "eac3", maxChannels: 6 },
      ]);
      expect(profile.hdrFormats).toEqual([
        "hdr10",
        "hdr10plus",
        "hlg",
        "dolby-vision-p5",
        "dolby-vision-p8",
      ]);
      expect(profile.downstreamAudio).toBeUndefined();
    }
  });

  it("returns the floor profile for unknown, ambiguous or missing model names", () => {
    for (const model of [
      undefined,
      "",
      "   ",
      "Chromecast",
      "Nest Hub",
      "Chromecast with Google TV (HD)",
      "chromecast-default-receiver",
      "Unknown Cast Device",
    ]) {
      expect(castProfileForModel(model)).toEqual(CAST_RECEIVER_PROFILE);
    }
  });
});

describe("buildCastLoad", () => {
  it("casts the server's route with the resume point and its subtitle choice", () => {
    const load = buildCastLoad(info, { origin, title: "Sample" });
    expect(load).toEqual({
      contentId: `${origin}/api/media/hls/tok/master.m3u8`,
      contentType: "application/x-mpegurl",
      hls: true,
      title: "Sample",
      startSeconds: 754,
      tracks: [
        {
          trackId: 1,
          url: `${origin}/api/media/sidecar/tok/0.vtt`,
          language: "en",
          captions: false,
        },
        {
          trackId: 2,
          url: `${origin}/api/media/sidecar/tok/1.vtt`,
          language: "fr",
          captions: true,
        },
      ],
      activeTrackIds: [2],
    });
  });

  it("starts where local playback is once it has moved", () => {
    const load = buildCastLoad(info, { origin, title: "Sample", localSeconds: 1203.5 });
    expect(load).toMatchObject({ startSeconds: 1203.5 });
  });

  it("casts a direct MP4 route as MP4 with no subtitle selected when none is chosen", () => {
    const load = buildCastLoad(
      { streams: [{ kind: "direct-play", url: "/api/media/direct/tok" }] },
      { origin, title: "Sample" },
    );
    expect(load).toMatchObject({
      contentId: `${origin}/api/media/direct/tok`,
      contentType: "video/mp4",
      hls: false,
      startSeconds: 0,
      tracks: [],
      activeTrackIds: [],
    });
  });

  it("reports when the server offers the receiver no route", () => {
    expect(buildCastLoad({ streams: [] }, { origin, title: "Sample" })).toBe("no-route");
    expect(buildCastLoad({ reason: "requires-transcode" }, { origin, title: "Sample" })).toBe(
      "no-route",
    );
  });
});

it.each([
  "https://other.example/api/media/direct/token",
  "https://user@relay.example/api/media/direct/token",
  "/api/graphql",
  "//other.example/live",
])("refuses unsafe receiver stream or caption URL %s", (url) => {
  const options = { origin: "https://relay.example", title: "Sample" };
  expect(buildCastLoad({ streams: [{ url, kind: "direct-play" }] }, options)).toBe("no-route");
  expect(
    buildCastLoad(
      { ...info, captionTracks: [{ url: url + ".vtt", format: "srt", language: "en", id: "bad" }] },
      options,
    ),
  ).toBe("no-route");
});

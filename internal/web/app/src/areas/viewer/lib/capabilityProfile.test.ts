import { describe, expect, it, vi } from "vitest";

import { probeCapabilityProfile, resetCapabilityProbeCache } from "./capabilityProfile";

function fakeVideo(supportedSubstrings: string[]) {
  return {
    canPlayType(contentType: string) {
      return supportedSubstrings.some((s) => contentType.includes(s)) ? "probably" : "";
    },
  };
}

function fakeMediaCapabilities(
  predicate: (configuration: MediaDecodingConfiguration) => boolean,
): MediaCapabilities {
  return {
    decodingInfo: async (configuration: MediaDecodingConfiguration) => ({
      supported: predicate(configuration),
      smooth: true,
      powerEfficient: true,
      keySystemAccess: null,
      configuration,
    }),
    encodingInfo: async () => ({
      supported: false,
      smooth: false,
      powerEfficient: false,
      keySystemAccess: null,
      configuration: { type: "record" },
    }),
  } as MediaCapabilities;
}

describe("probeCapabilityProfile", () => {
  it("falls back to a conservative 1080p canPlayType profile", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["avc1"]),
      mediaCapabilities: null,
      clientPrefs: [],
    });

    expect(profile.containers).toEqual(["mp4"]);
    expect(profile.directCodecs).toEqual(["h264"]);
    expect(profile.videoCodecs).toHaveLength(1);
    expect(profile.videoCodecs[0]).toMatchObject({ codec: "h264", maxHeight: 1080 });
    expect(profile.hdrFormats).toEqual(["sdr"]);
    expect(profile.subtitleFormats).toEqual(["srt", "webvtt", "ass"]);
    expect(profile.downstreamAudio).toBe("stereo");
  });

  it("uses Media Capabilities for codec ceilings, HDR, and downstream audio", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo([]),
      clientPrefs: [{ key: "playback.downstream-audio", value: "surround" }],
      mediaCapabilities: fakeMediaCapabilities((config) => {
        if (config.audio) {
          return config.audio.contentType.includes("ec-3") && config.audio.channels !== "8";
        }
        if (config.video?.transferFunction) {
          return config.video.transferFunction === "pq" && !config.video.hdrMetadataType;
        }
        return Boolean(config.video?.contentType.includes("hev1") && config.video.height <= 1080);
      }),
    });

    expect(profile.directCodecs).toEqual(["hevc"]);
    expect(profile.videoCodecs[0]).toMatchObject({
      codec: "hevc",
      profiles: ["Main", "Main 10"],
      maxHeight: 1080,
    });
    expect(profile.audioCodecs).toEqual([{ codec: "eac3", maxChannels: 6 }]);
    expect(profile.hdrFormats).toEqual(["hdr10"]);
    expect(profile.downstreamAudio).toBe("passthrough");
  });

  it("declares the audio containers and file-only codecs a music track direct-plays with", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["avc1", "audio/mpeg", "audio/flac", "mp4a.40.2"]),
      mediaCapabilities: fakeMediaCapabilities((config) => {
        if (config.audio) {
          return config.type === "file" && config.audio.contentType === "audio/mpeg";
        }
        return false;
      }),
      clientPrefs: [],
    });

    expect(profile.containers).toEqual(["mp4", "mp3", "m4a", "flac"]);
    expect(profile.audioCodecs).toEqual([
      { codec: "flac", maxChannels: 2 },
      { codec: "mp3", maxChannels: 2 },
    ]);
  });

  it("declares ALAC, PCM and AIFF when the audio element plays them", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["avc1", "alac", "audio/wav", "audio/aiff"]),
      mediaCapabilities: fakeMediaCapabilities(() => false),
      clientPrefs: [],
    });

    expect(profile.containers).toEqual(["mp4", "wav", "aiff"]);
    expect(profile.audioCodecs).toEqual([
      { codec: "alac", maxChannels: 2 },
      { codec: "pcm", maxChannels: 2 },
    ]);
  });

  // Safari 27 answers Media Capabilities "unsupported" for a bare FLAC or mp3
  // file, and in MSE, while its audio element plays both: the music track must
  // still direct-play there, or it is transcoded and loses its visual.
  it("declares a bare audio file's codec the audio element plays though Media Capabilities refuses it", async () => {
    const safari = {
      canPlayType: (type: string) =>
        (
          ({
            'video/mp4; codecs="avc1.640028"': "probably",
            "audio/mpeg": "maybe",
            'audio/mp4; codecs="mp4a.40.2"': "probably",
            'audio/mp4; codecs="flac"': "probably",
            "audio/flac": "maybe",
          }) as Record<string, CanPlayTypeResult>
        )[type] ?? "",
    };
    const profile = await probeCapabilityProfile({
      video: safari,
      mediaCapabilities: fakeMediaCapabilities(
        (config) =>
          config.audio?.contentType === 'audio/mp4; codecs="mp4a.40.2"' ||
          Boolean(config.video?.contentType.includes("avc1")),
      ),
      clientPrefs: [],
    });

    expect(profile.containers).toEqual(["mp4", "mp3", "m4a", "flac"]);
    expect(profile.audioCodecs.map((cap) => cap.codec)).toEqual(["aac", "flac", "mp3"]);
  });

  it("leaves out a file codec the audio element cannot play", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["avc1", "mp4a.40.2"]),
      mediaCapabilities: fakeMediaCapabilities((config) =>
        Boolean(config.audio?.contentType.includes("mp4a")),
      ),
      clientPrefs: [],
    });

    expect(profile.audioCodecs.map((cap) => cap.codec)).toEqual(["aac"]);
  });

  it("reports every container and codec unsupported when video is null", async () => {
    const profile = await probeCapabilityProfile({
      video: null,
      mediaCapabilities: null,
      clientPrefs: [],
    });

    expect(profile.containers).toEqual([]);
    expect(profile.directCodecs).toEqual([]);
    expect(profile.videoCodecs).toEqual([]);
    expect(profile.audioCodecs).toEqual([]);
  });

  it("advertises no codec for a null video even when mediaCapabilities reports support", async () => {
    const profile = await probeCapabilityProfile({
      video: null,
      mediaCapabilities: {
        decodingInfo: vi.fn(async () => ({ supported: true })),
      } as unknown as MediaCapabilities,
      clientPrefs: [],
    });

    expect(profile.videoCodecs).toEqual([]);
    expect(profile.directCodecs).toEqual([]);
    expect(profile.audioCodecs).toEqual([]);
  });

  it("declares 7.1 for eac3, truehd and flac when Media Capabilities accepts 8 channels", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo([]),
      clientPrefs: [],
      mediaCapabilities: fakeMediaCapabilities((config) =>
        Boolean(
          config.audio &&
            /ec-3|mlpa|flac/.test(config.audio.contentType) &&
            (config.audio.channels === "8" || config.audio.channels === "6"),
        ),
      ),
    });

    expect(profile.audioCodecs).toEqual([
      { codec: "eac3", maxChannels: 8 },
      { codec: "truehd", maxChannels: 8 },
      { codec: "flac", maxChannels: 8 },
    ]);
  });

  it("falls back to 5.1 for eac3 when only six channels are accepted", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo([]),
      clientPrefs: [],
      mediaCapabilities: fakeMediaCapabilities(
        (config) =>
          config.audio?.contentType.includes("ec-3") === true && config.audio.channels === "6",
      ),
    });

    expect(profile.audioCodecs).toEqual([{ codec: "eac3", maxChannels: 6 }]);
  });

  it("probes Dolby Vision profiles and HDR10+ by codec string and metadata type", async () => {
    const decodingInfo = vi.fn();
    const profile = await probeCapabilityProfile({
      video: fakeVideo([]),
      clientPrefs: [],
      mediaCapabilities: fakeMediaCapabilities((config) => {
        decodingInfo(config);
        const video = config.video;
        if (!video?.transferFunction) return false;
        return video.contentType.includes("dvhe.08") || video.hdrMetadataType === "smpteSt2094-40";
      }),
    });

    expect(profile.hdrFormats).toEqual(["hdr10plus", "dolby-vision-p8"]);
    const strings = decodingInfo.mock.calls.map(([c]) => c.video?.contentType).filter(Boolean);
    expect(strings).toContain('video/mp4; codecs="dvh1.05.06"');
    expect(strings).toContain('video/mp4; codecs="dvhe.08.06"');
  });

  it("probes the device once and reuses it for the next play", async () => {
    resetCapabilityProbeCache();
    const decodingInfo = vi.fn(async (configuration: MediaDecodingConfiguration) => ({
      supported: true,
      smooth: true,
      powerEfficient: true,
      keySystemAccess: null,
      configuration,
    }));
    vi.stubGlobal("navigator", { mediaCapabilities: { decodingInfo } });
    try {
      const first = await probeCapabilityProfile({ clientPrefs: [] });
      const callsAfterFirst = decodingInfo.mock.calls.length;
      expect(callsAfterFirst).toBeGreaterThan(0);
      const second = await probeCapabilityProfile({ clientPrefs: [] });
      expect(decodingInfo.mock.calls.length).toBe(callsAfterFirst);
      expect(second).toEqual(first);
      expect(second.audioCodecs).not.toBe(first.audioCodecs);
    } finally {
      vi.unstubAllGlobals();
      resetCapabilityProbeCache();
    }
  });

  it("rejects unsmooth software-decoded 4K AV1/HEVC while allowing smooth 1080p", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["avc1", "hev1", "av01"]),
      clientPrefs: [],
      mediaCapabilities: {
        decodingInfo: async (configuration: MediaDecodingConfiguration) => {
          const contentType = configuration.video?.contentType ?? "";
          const height = configuration.video?.height ?? 0;
          const is4k = height >= 2160;
          const isAv1OrHevc = contentType.includes("av01") || contentType.includes("hev1");
          return {
            supported: Boolean(configuration.video && !configuration.video.transferFunction),
            smooth: !(is4k && isAv1OrHevc),
            powerEfficient: true,
            keySystemAccess: null,
            configuration,
          };
        },
        encodingInfo: async () => ({
          supported: false,
          smooth: false,
          powerEfficient: false,
          keySystemAccess: null,
          configuration: { type: "record" },
        }),
      } as MediaCapabilities,
    });

    expect(profile.videoCodecs).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ codec: "h264", maxHeight: 2160 }),
        expect.objectContaining({ codec: "hevc", maxHeight: 1080 }),
        expect.objectContaining({ codec: "av1", maxHeight: 1080 }),
      ]),
    );
  });

  it("excludes codecs that report supported=true but smooth=false at both 4K and 1080p", async () => {
    const profile = await probeCapabilityProfile({
      video: fakeVideo(["av01"]),
      clientPrefs: [],
      mediaCapabilities: {
        decodingInfo: async (configuration: MediaDecodingConfiguration) => ({
          supported: Boolean(configuration.video?.contentType.includes("av01")),
          smooth: false,
          powerEfficient: false,
          keySystemAccess: null,
          configuration,
        }),
        encodingInfo: async () => ({
          supported: false,
          smooth: false,
          powerEfficient: false,
          keySystemAccess: null,
          configuration: { type: "record" },
        }),
      } as MediaCapabilities,
    });

    expect(profile.videoCodecs).toEqual([]);
    expect(profile.directCodecs).toEqual([]);
  });
});

import { describe, expect, it } from "vitest";
import { hdrName, type PlaybackInfo } from "./playback";
import {
  autoSkipSegmentAt,
  autoSkipSegmentKey,
  buildChapterList,
  buildMarkerStripModel,
  buildRenditionMenuModel,
  buildRouteDetailModel,
  chapterSeekTarget,
  formatClockTime,
  formatRemainingTime,
  playbackDurationSeconds,
  renditionIndex,
  renditionKey,
  resolveTrickplaySheetURL,
  scrubberPosition,
  shouldShowUpNext,
} from "./transport";

describe("chapterSeekTarget", () => {
  it("moves to adjacent marker starts without looping on the current chapter", () => {
    const markers = [
      { title: "One", startSeconds: 0, endSeconds: 10, segmentKind: "" },
      { title: "Two", startSeconds: 30, endSeconds: 40, segmentKind: "" },
      { title: "Three", startSeconds: 60, endSeconds: 70, segmentKind: "" },
    ];

    expect(chapterSeekTarget(markers, 31, -1)).toBe(0);
    expect(chapterSeekTarget(markers, 31, 1)).toBe(60);
    expect(chapterSeekTarget(markers, 60.5, 1)).toBeNull();
  });
});

describe("resolveTrickplaySheetURL", () => {
  it("resolves a sheet against a root-relative manifest URL", () => {
    expect(resolveTrickplaySheetURL("sheet-0.jpg", "/api/media/assets/t/trickplay.json")).toBe(
      `${window.location.origin}/api/media/assets/t/sheet-0.jpg`,
    );
  });

  it("keeps an absolute manifest URL and an absolute sheet", () => {
    expect(resolveTrickplaySheetURL("s.jpg", "https://cdn.example/a/trickplay.json")).toBe(
      "https://cdn.example/a/s.jpg",
    );
    expect(resolveTrickplaySheetURL("https://x.example/s.jpg", "")).toBe("https://x.example/s.jpg");
  });
});

describe("buildChapterList", () => {
  const markers = [
    { title: "Credits", startSeconds: 300, endSeconds: 330, segmentKind: "credits" },
    { title: "Second", startSeconds: 120, endSeconds: 240, segmentKind: "" },
    { title: "", startSeconds: 0, endSeconds: 120, segmentKind: "" },
    { title: "Opening", startSeconds: 0, endSeconds: null, segmentKind: "" },
    { title: "Intro", startSeconds: 5, endSeconds: 30, segmentKind: "intro" },
    { title: "Third", startSeconds: 240.5, endSeconds: null, segmentKind: "" },
  ];

  it("keeps range and point Markers without a segment kind, sorted and de-duplicated", () => {
    const chapters = buildChapterList(markers, { currentTimeSeconds: 130 });
    expect(chapters.map((chapter) => [chapter.startSeconds, chapter.title])).toEqual([
      [0, "Opening"],
      [120, "Second"],
      [240.5, "Third"],
    ]);
    expect(chapters.map((chapter) => chapter.current)).toEqual([false, true, false]);
    expect(chapters.every((chapter) => chapter.thumbnailURL === null)).toBe(true);
  });

  it("names thumbnails with the server's millisecond marker file name", () => {
    const chapters = buildChapterList(markers, { thumbnailBase: "/api/media/assets/tok/" });
    expect(chapters.map((chapter) => chapter.thumbnailURL)).toEqual([
      "/api/media/assets/tok/marker-0.jpg",
      "/api/media/assets/tok/marker-120000.jpg",
      "/api/media/assets/tok/marker-240500.jpg",
    ]);
    expect(chapters[0].current).toBe(true);
  });

  it("returns no chapters when every Marker is a segment", () => {
    expect(buildChapterList([markers[0], markers[4]])).toEqual([]);
  });
});

describe("autoSkipSegmentAt", () => {
  const allOn = { intro: true, recap: true, credits: true };
  const markers = [
    { title: "Intro", startSeconds: 0, endSeconds: 30, segmentKind: "intro" },
    { title: "Recap", startSeconds: 40, endSeconds: 55, segmentKind: "recap" },
    { title: "Ad Break", startSeconds: 60, endSeconds: 90, segmentKind: "commercial" },
    { title: "Credits", startSeconds: 1200, endSeconds: 1260, segmentKind: "credits" },
  ];

  it("returns the matching segment while the playhead is inside its range", () => {
    expect(autoSkipSegmentAt(markers, 10, allOn)).toEqual({
      segmentKind: "intro",
      startSeconds: 0,
      endSeconds: 30,
      title: "Intro",
    });
    expect(autoSkipSegmentAt(markers, 30, allOn)).toBeNull(); // end is exclusive
    expect(autoSkipSegmentAt(markers, 35, allOn)).toBeNull(); // gap between segments
  });

  it("gates each kind on its own pref, independent of the others", () => {
    expect(autoSkipSegmentAt(markers, 10, { intro: false, recap: true, credits: true })).toBeNull();
    expect(autoSkipSegmentAt(markers, 45, { intro: true, recap: false, credits: true })).toBeNull();
    expect(autoSkipSegmentAt(markers, 45, { intro: true, recap: true, credits: false })).toEqual(
      expect.objectContaining({ segmentKind: "recap" }),
    );
  });

  it("never auto-skips a kind with no autoskip pref (commercial/intermission)", () => {
    expect(autoSkipSegmentAt(markers, 70, allOn)).toBeNull();
  });

  it("reports the marker's own segment end, never EOF, for credits", () => {
    const segment = autoSkipSegmentAt(markers, 1230, allOn);
    expect(segment?.endSeconds).toBe(1260);
  });

  it("auto-skips an ad segment when prefs.ad is enabled (ADR-0193)", () => {
    const withAd = [
      ...markers,
      { title: "Sponsor break", startSeconds: 100, endSeconds: 130, segmentKind: "ad" },
    ];
    expect(autoSkipSegmentAt(withAd, 110, { ...allOn, ad: false })).toBeNull();
    expect(autoSkipSegmentAt(withAd, 110, { ...allOn, ad: true })).toEqual({
      segmentKind: "ad",
      startSeconds: 100,
      endSeconds: 130,
      title: "Sponsor break",
    });
  });
});

describe("autoSkipSegmentKey", () => {
  it("is stable per kind+start so re-entering the same segment matches", () => {
    const a = { segmentKind: "intro", startSeconds: 0, endSeconds: 30, title: "" };
    const b = { segmentKind: "intro", startSeconds: 0, endSeconds: 30, title: "" };
    const c = { segmentKind: "recap", startSeconds: 0, endSeconds: 30, title: "" };
    expect(autoSkipSegmentKey(a)).toBe(autoSkipSegmentKey(b));
    expect(autoSkipSegmentKey(a)).not.toBe(autoSkipSegmentKey(c));
  });
});

describe("rendition keys", () => {
  it("uses the first non-empty of id, height and bandwidth", () => {
    expect(renditionKey({ id: "r1", height: 720 })).toBe("r1");
    expect(renditionKey({ height: 720, bandwidth: 4_000_000 })).toBe("720");
    expect(renditionKey({ bandwidth: 4_000_000 })).toBe("4000000");
    expect(renditionKey({})).toBe("");
  });

  it("never resolves an id-less rendition to level 0 on a miss", () => {
    const renditions = [{ height: 1080 }, { height: 720 }];
    expect(renditionIndex(renditions, "720")).toBe(1);
    expect(renditionIndex(renditions, "480")).toBe(-1);
    expect(renditionIndex(renditions, "")).toBe(-1);
    expect(renditionIndex(undefined, "720")).toBe(-1);
  });
});

describe("buildRenditionMenuModel", () => {
  const direct = { kind: "direct-play", url: "/d" };
  const hls = {
    kind: "hls",
    url: "/h",
    renditions: [{ id: "1080", height: 1080 }, { height: 720 }],
  };

  it("offers direct play plus the HLS sibling's renditions on a direct-play stream", () => {
    const model = buildRenditionMenuModel({ stream: direct, alternate: hls });
    expect(model.manualPinActive).toBe(false);
    expect(model.options.map((o) => [o.id, o.selected])).toEqual([
      ["direct", true],
      ["1080", false],
      ["720", false],
    ]);
  });

  it("keeps a single direct-play row when no sibling exists", () => {
    const model = buildRenditionMenuModel({ stream: direct });
    expect(model.options.map((o) => o.id)).toEqual(["direct"]);
  });

  it("marks the pinned rendition on an HLS stream, including id-less ones", () => {
    const model = buildRenditionMenuModel({ stream: hls, manualRenditionID: "720" });
    expect(model.manualPinActive).toBe(true);
    expect(model.options.map((o) => [o.id, o.selected])).toEqual([
      ["auto", false],
      ["1080", false],
      ["720", true],
    ]);
  });

  it("marks a remembered step the stream lists unless a pin overrides it (CORE-1971)", () => {
    const remembered = buildRenditionMenuModel({ stream: hls, rememberedID: "720" });
    expect(remembered.manualPinActive).toBe(false);
    expect(remembered.options.map((o) => [o.id, o.selected])).toEqual([
      ["auto", false],
      ["1080", false],
      ["720", true],
    ]);

    const pinned = buildRenditionMenuModel({
      stream: hls,
      rememberedID: "720",
      manualRenditionID: "1080",
    });
    expect(pinned.options.filter((o) => o.selected).map((o) => o.id)).toEqual(["1080"]);

    const unlisted = buildRenditionMenuModel({ stream: hls, rememberedID: "2160" });
    expect(unlisted.options.filter((o) => o.selected).map((o) => o.id)).toEqual(["auto"]);
  });

  it("offers Auto beside Original on direct play while a step is remembered (CORE-1971)", () => {
    const model = buildRenditionMenuModel({ stream: direct, alternate: hls, rememberedID: "720" });
    expect(model.options.map((o) => [o.id, o.selected])).toEqual([
      ["auto", false],
      ["direct", true],
      ["1080", false],
      ["720", false],
    ]);
  });

  it("drops renditions that carry no usable key", () => {
    const model = buildRenditionMenuModel({
      stream: { kind: "hls", url: "/h", renditions: [{}, { height: 480 }] },
    });
    expect(model.options.map((o) => o.id)).toEqual(["auto", "480"]);
  });

  it("appends lower-bitrate steps from an alternate HLS stream without duplicating the cached step", () => {
    const cached = {
      id: "precomputed-1",
      kind: "hls",
      url: "/cached",
      renditions: [{ id: "720p", height: 720, bandwidth: 4_128_000 }],
    };
    const live = {
      id: "hls-1",
      kind: "hls",
      url: "/live",
      renditions: [
        { id: "720p", height: 720, bandwidth: 4_128_000 },
        { id: "480p", height: 480, bandwidth: 1_628_000 },
      ],
    };
    const model = buildRenditionMenuModel({ stream: cached, alternate: live });
    expect(model.options.map((o) => [o.id, o.label])).toEqual([
      ["auto", "Auto"],
      ["720p", "720p"],
      ["480p", "480p"],
    ]);
  });
});

describe("playbackDurationSeconds (CORE-2314)", () => {
  it("prefers the probed duration over a growing transcode duration", () => {
    expect(playbackDurationSeconds(7200, 268)).toBe(7200);
  });
  it("falls back to the stream duration when the server does not know it", () => {
    expect(playbackDurationSeconds(undefined, 3273)).toBe(3273);
    expect(playbackDurationSeconds(0, 3273)).toBe(3273);
  });
  it("never returns NaN or a negative length", () => {
    expect(playbackDurationSeconds(undefined, Number.NaN)).toBe(0);
    expect(playbackDurationSeconds(-5, Number.POSITIVE_INFINITY)).toBe(0);
  });
});

describe("resolution labels (CORE-2485)", () => {
  it("names HDR formats the way players do", () => {
    expect(hdrName("dolby-vision-p8")).toBe("Dolby Vision");
    expect(hdrName("hdr10plus")).toBe("HDR10+");
    expect(hdrName("hlg")).toBe("HLG");
    expect(hdrName(undefined)).toBe("");
  });

  it("prefers the server's resolution class for a rendition", () => {
    const hls = {
      kind: "hls",
      url: "/h",
      renditions: [
        { id: "a", height: 1600, resolution: "4K" },
        { id: "b", height: 720 },
      ],
    };
    const model = buildRenditionMenuModel({ stream: hls });
    expect(model.options.map((o) => o.label)).toContain("4K");
    expect(model.options.map((o) => o.label)).toContain("720p");
  });

  it("keeps quality choices that share a resolution class distinguishable", () => {
    // A 3840x2160 source with the HEVC ladder: the 1440p HEVC and 1080p H.264
    // rungs are both the server's "1080p".
    const hls = {
      kind: "hls",
      url: "/h",
      renditions: [
        { id: "hevc-1440", height: 1440, bandwidth: 12_000_000, resolution: "1080p" },
        { id: "h264-1080", height: 1080, bandwidth: 6_000_000, resolution: "1080p" },
        { id: "h264-720", height: 720, resolution: "720p" },
      ],
    };
    const labels = buildRenditionMenuModel({ stream: hls }).options.map((o) => o.label);
    expect(labels).toEqual(["Auto", "1080p · 12 Mbps", "1080p · 6.0 Mbps", "720p"]);
  });

  it("shows the source video's resolution, HDR and frame size", () => {
    const info = {
      streams: [],
      sourceVideo: { resolution: "4K", width: 3840, height: 1600, hdr: "hdr10" },
    } as unknown as PlaybackInfo;
    const rows = buildRouteDetailModel({ stream: { kind: "direct-play", url: "/d" }, info });
    expect(rows.find((r) => r.labelKey === "infoSource")?.value).toBe("4K · HDR10 · 3840×1600");
  });

  it("omits the source row when the server does not know the video", () => {
    const rows = buildRouteDetailModel({
      stream: { kind: "direct-play", url: "/d" },
      info: { streams: [] } as unknown as PlaybackInfo,
    });
    expect(rows.some((r) => r.labelKey === "infoSource")).toBe(false);
  });
});

describe("route detail codec rows (CORE-1686)", () => {
  it("names the HLS level's codecs, bitrate and dropped frames the browser reports", () => {
    const stream = {
      kind: "hls",
      url: "/h.m3u8",
      renditions: [{ id: "a", height: 1080, bandwidth: 8_000_000 }],
    };
    const info = { decision: "transcode", streams: [stream] } as unknown as PlaybackInfo;
    const rows = buildRouteDetailModel({
      stream,
      info,
      playing: {
        videoCodec: "hvc1.2.4.L120.90",
        audioCodec: "mp4a.40.2",
        bitrate: 4_500_000,
        droppedFrames: 3,
      },
    });
    const value = (key: string) => rows.find((r) => r.labelKey === key)?.value;
    expect(value("infoContainer")).toBe("HLS");
    expect(value("infoVideoCodec")).toBe("HEVC");
    expect(value("infoAudioCodec")).toBe("AAC");
    expect(value("infoBitrate")).toBe("4.5 Mbps");
    expect(value("infoDroppedFrames")).toBe("3");
  });

  it("takes direct play codecs from the server's file facts, never a transcode's", () => {
    const direct = {
      decision: "direct-play",
      streams: [],
      versions: [
        { id: "v1", label: "", videoCodec: "h264", selected: false },
        { id: "v2", label: "4K", videoCodec: "hevc", selected: true },
      ],
      audioTracks: [
        { streamIndex: 1, codec: "aac" },
        { streamIndex: 2, codec: "eac3", selected: true },
      ],
    } as unknown as PlaybackInfo;
    const rows = buildRouteDetailModel({
      stream: { kind: "direct-play", url: "/d" },
      info: direct,
      playing: { droppedFrames: 0 },
    });
    const value = (key: string) => rows.find((r) => r.labelKey === key)?.value;
    expect(value("infoVideoCodec")).toBe("HEVC");
    expect(value("infoAudioCodec")).toBe("Dolby Digital Plus");
    expect(value("infoDroppedFrames")).toBe("0");
    expect(value("infoContainer")).toBeUndefined();

    const transcode = buildRouteDetailModel({
      stream: { kind: "transcode", url: "/t.m3u8" },
      info: { ...direct, decision: "transcode" },
    });
    expect(transcode.some((r) => r.labelKey === "infoVideoCodec")).toBe(false);
    expect(transcode.some((r) => r.labelKey === "infoAudioCodec")).toBe(false);
    expect(transcode.some((r) => r.labelKey === "infoDroppedFrames")).toBe(false);
  });

  it("names a transcode's audio from the server when it arrives unchanged", () => {
    const rows = buildRouteDetailModel({
      stream: { kind: "transcode", url: "/t.m3u8" },
      info: {
        decision: "transcode",
        streams: [],
        audioQuality: { codec: "flac", delivery: "direct" },
      } as unknown as PlaybackInfo,
    });
    expect(rows.find((r) => r.labelKey === "infoAudioCodec")?.value).toBe("FLAC");
  });
});

describe("container chapter markers and chapter durations", () => {
  it("renders markers without segmentKind as boundary ticks with no full-bar ranges", () => {
    const model = buildMarkerStripModel(
      [
        { title: "Chapter 1", startSeconds: 0, endSeconds: 600, segmentKind: "" },
        { title: "Chapter 2", startSeconds: 600, endSeconds: 1200, segmentKind: "" },
        { title: "Chapter 3", startSeconds: 1200, endSeconds: 1800, segmentKind: "" },
      ],
      { durationSeconds: 1800, currentTimeSeconds: 300 },
    );
    expect(model.ranges).toEqual([]);
    expect(model.ticks).toHaveLength(2);
    expect(model.skip).toBeNull();
  });

  it("still emits skip ranges for markers with an explicit segmentKind", () => {
    const model = buildMarkerStripModel(
      [
        { title: "Chapter 1", startSeconds: 0, endSeconds: 1800, segmentKind: "" },
        { title: "Intro", startSeconds: 60, endSeconds: 120, segmentKind: "intro" },
      ],
      { durationSeconds: 1800, currentTimeSeconds: 90 },
    );
    expect(model.ranges).toHaveLength(1);
    expect(model.skip).toBeTruthy();
  });

  it("computes chapter durations from marker bounds, next chapter, or total duration", () => {
    const chapters = buildChapterList(
      [
        { title: "Opening", startSeconds: 0, endSeconds: 450, segmentKind: "" },
        { title: "Part Two", startSeconds: 450, segmentKind: "" },
        { title: "Finale", startSeconds: 1000, segmentKind: "" },
      ],
      { currentTimeSeconds: 500, durationSeconds: 1500 },
    );
    expect(chapters.map((c) => c.durationSeconds)).toEqual([450, 550, 500]);
    expect(chapters.map((c) => c.current)).toEqual([false, true, false]);
  });
});

describe("formatRemainingTime (CORE-4510)", () => {
  it("adds up with the elapsed clock to the displayed duration", () => {
    for (const duration of [2, 2.4, 61, 3600.9]) {
      for (let position = 0; position <= duration; position += 0.25) {
        const elapsed = formatClockTime(position);
        const remaining = formatRemainingTime(position, duration);
        const toSeconds = (clock: string) =>
          clock
            .replace(/^-/, "")
            .split(":")
            .reduce((total, part) => total * 60 + Number(part), 0);
        expect(toSeconds(elapsed) + toSeconds(remaining)).toBe(Math.floor(duration));
      }
    }
  });

  it("shows one second left at 1.5s into a 2s item, not -0:00", () => {
    expect(formatClockTime(1.5)).toBe("0:01");
    expect(formatRemainingTime(1.5, 2)).toBe("-0:01");
    expect(formatRemainingTime(2, 2)).toBe("-0:00");
  });

  it("never goes negative past the end or with an unknown duration", () => {
    expect(formatRemainingTime(5, 2)).toBe("-0:00");
    expect(formatRemainingTime(5, Number.NaN)).toBe("-0:00");
  });
});

describe("scrubberPosition (CORE-4510)", () => {
  it("derives the fill and both labels from one clamped position", () => {
    expect(scrubberPosition(30, 120)).toEqual({
      seconds: 30,
      percent: 25,
      elapsedLabel: "0:30",
      remainingLabel: "-1:30",
    });
  });

  it("clamps a position past the duration so labels and bar agree at the end", () => {
    const end = scrubberPosition(500, 120);
    expect(end.percent).toBe(100);
    expect(end.elapsedLabel).toBe("2:00");
    expect(end.remainingLabel).toBe("-0:00");
  });

  it("is empty and finite while the duration is unknown or the position invalid", () => {
    expect(scrubberPosition(12, 0)).toMatchObject({ seconds: 0, percent: 0, elapsedLabel: "0:00" });
    expect(scrubberPosition(Number.NaN, 60).percent).toBe(0);
    expect(scrubberPosition(-5, 60).seconds).toBe(0);
  });
});

describe("shouldShowUpNext credits & post-credits intelligence", () => {
  const next = { mediaID: "ep-2", title: "Episode 2", streams: [] };

  it("triggers immediately when entering terminal credits within 15s of duration", () => {
    const markers = [
      { title: "Credits", segmentKind: "credits", startSeconds: 1200, endSeconds: 1295 },
    ];
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1199, markers })).toBe(false);
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1200, markers })).toBe(true);
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1250, markers })).toBe(true);
  });

  it("defers Up Next during mid-credits when a post-credits scene exists (>15s left after credits)", () => {
    const markers = [
      { title: "Credits", segmentKind: "credits", startSeconds: 1100, endSeconds: 1220 },
    ];
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1150, markers })).toBe(false);
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1285, markers })).toBe(true);
  });

  it("behaves identically without markers", () => {
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1200 })).toBe(false);
    expect(shouldShowUpNext({ next, duration: 1300, currentTime: 1285 })).toBe(true);
  });

  it("includes startSeconds and prefers nearest-end active segment when recap and intro overlap", () => {
    const model = buildMarkerStripModel(
      [
        { title: "Intro", segmentKind: "intro", startSeconds: 40, endSeconds: 100 },
        { title: "Recap", segmentKind: "recap", startSeconds: 0, endSeconds: 45 },
      ],
      { durationSeconds: 600, currentTimeSeconds: 42 },
    );
    expect(model.skip).toEqual({
      title: "Recap",
      segmentKind: "recap",
      startSeconds: 0,
      endSeconds: 45,
    });
  });
});

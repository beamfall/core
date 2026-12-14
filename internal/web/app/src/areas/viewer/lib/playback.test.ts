import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, setExpectedProfile } from "@/lib/api";
import { playerRecoveryStrings } from "@/strings/player-recovery";
import {
  adjustmentApplied,
  fetchPlaybackInfo,
  hasPicture,
  isComposedPictureServed,
  prewarmPlayback,
  resetPrewarmCooldownForTest,
  serverErrorReason,
  songSecondsPerStreamSecond,
  UNAVAILABLE_REASONS,
  type UnavailableReasonMessages,
  unavailableReason,
} from "./playback";
import { writeQualityChoice } from "./qualityChoice";

const postJSON = vi.hoisted(() =>
  vi.fn(async (_path: string, _body: object): Promise<object> => ({})),
);
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  postJSON,
}));
vi.mock("./capabilityProfile", () => ({ probeCapabilityProfile: async () => ({}) }));
const queue = vi.hoisted(() => ({ next: "", title: "" }));
const nextInPlayQueue = vi.hoisted(() => vi.fn(async () => queue.next));
const leavePlayQueue = vi.hoisted(() => vi.fn());
vi.mock("./playQueue", () => ({
  playQueueHandle: () => "queue",
  nextInPlayQueue,
  leavePlayQueue,
  playQueueTitle: () => queue.title,
}));

describe("fetchPlaybackInfo", () => {
  beforeEach(() => {
    postJSON.mockReset();
    postJSON.mockResolvedValue({});
    nextInPlayQueue.mockClear();
    leavePlayQueue.mockClear();
    queue.next = "";
    queue.title = "";
  });

  it("names the queue's next item, which the server issues without a title", async () => {
    queue.next = "b";
    queue.title = "Title b";
    postJSON.mockResolvedValue({ next: { mediaID: "b" } });

    const info = await fetchPlaybackInfo("a");

    expect(postJSON).toHaveBeenCalledWith(
      "/api/playback-info",
      expect.objectContaining({ mediaID: "a", nextMediaID: "b" }),
      undefined,
    );
    expect(info.next).toEqual({ mediaID: "b", title: "Title b" });
  });

  it("hands the caller's abort signal to the playback-info request", async () => {
    const controller = new AbortController();

    await fetchPlaybackInfo("a", undefined, undefined, undefined, undefined, controller.signal);

    expect(postJSON).toHaveBeenCalledWith(
      "/api/playback-info",
      expect.anything(),
      controller.signal,
    );
  });

  it("keeps the server's own title and its own next pick as issued", async () => {
    queue.title = "Title b";
    postJSON.mockResolvedValue({ next: { mediaID: "z", title: "Server title" } });
    expect((await fetchPlaybackInfo("a")).next).toEqual({ mediaID: "z", title: "Server title" });

    // The queue is finished: the server's next pick is not a queue item.
    postJSON.mockResolvedValue({ next: { mediaID: "z" } });
    expect((await fetchPlaybackInfo("a")).next).toEqual({ mediaID: "z" });
  });

  it("declares a card queue's next item and leaves the Play all queue (CORE-1143)", async () => {
    queue.next = "play-all-next";
    queue.title = "Play all title";
    postJSON.mockResolvedValue({ next: { mediaID: "card-next" } });

    const info = await fetchPlaybackInfo("media-a", "card-next");

    expect(leavePlayQueue).toHaveBeenCalledWith("queue");
    expect(nextInPlayQueue).not.toHaveBeenCalled();
    expect(postJSON).toHaveBeenCalledWith(
      "/api/playback-info",
      expect.objectContaining({ mediaID: "media-a", nextMediaID: "card-next" }),
      undefined,
    );
    // The Play all queue's title is not borrowed for the card queue's item.
    expect(info.next).toEqual({ mediaID: "card-next" });
  });

  it("does not fall back to the Play all queue after a card queue's last item (CORE-1143)", async () => {
    queue.next = "play-all-next";

    await fetchPlaybackInfo("media-last", "");

    expect(leavePlayQueue).toHaveBeenCalledWith("queue");
    expect(nextInPlayQueue).not.toHaveBeenCalled();
    expect(postJSON.mock.calls[0][1]).not.toHaveProperty("nextMediaID");
  });

  it("omits the next item when neither queue has one (CORE-1143)", async () => {
    await fetchPlaybackInfo("media-b");
    expect(postJSON.mock.calls[0][1]).not.toHaveProperty("nextMediaID");
  });

  it("sends a remembered Version only when one is chosen (CORE-1676)", async () => {
    await fetchPlaybackInfo("media-v", undefined, undefined, "v0123456789abcdef");
    expect(postJSON).toHaveBeenCalledWith(
      "/api/playback-info",
      expect.objectContaining({ mediaID: "media-v", selectedVersion: "v0123456789abcdef" }),
      undefined,
    );

    postJSON.mockClear();
    await fetchPlaybackInfo("media-v");
    expect(postJSON.mock.calls[0][1]).not.toHaveProperty("selectedVersion");
  });

  it("caps the profile at the remembered quality step, and not under Auto (CORE-1971)", async () => {
    writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 });
    try {
      await fetchPlaybackInfo("media-q");
      expect(postJSON.mock.calls[0][1]).toMatchObject({
        capabilityProfile: { maxStreamingBitrate: 4_256_000 },
      });
    } finally {
      writeQualityChoice(null);
    }

    postJSON.mockClear();
    await fetchPlaybackInfo("media-q");
    expect(
      (postJSON.mock.calls[0][1] as { capabilityProfile: object }).capabilityProfile,
    ).not.toHaveProperty("maxStreamingBitrate");
  });

  it("asks under the playing Profile's own quality step on this device (CORE-3714)", async () => {
    setExpectedProfile("profile-a");
    writeQualityChoice({ id: "480p", maxBitrate: 1_628_000 });
    try {
      await fetchPlaybackInfo("media-q");
      expect(postJSON.mock.calls[0][1]).toMatchObject({
        capabilityProfile: { maxStreamingBitrate: 1_628_000 },
      });
      setExpectedProfile("profile-b");
      postJSON.mockClear();
      await fetchPlaybackInfo("media-q");
      expect(
        (postJSON.mock.calls[0][1] as { capabilityProfile: object }).capabilityProfile,
      ).not.toHaveProperty("maxStreamingBitrate");
    } finally {
      setExpectedProfile("profile-a");
      writeQualityChoice(null);
      setExpectedProfile();
    }
  });

  it("asks for a key or tempo adjustment and omits the recorded one (CORE-1659)", async () => {
    await fetchPlaybackInfo("media-song", undefined, { pitchShiftSemitones: -2, tempo: 0.9 });
    expect(postJSON.mock.calls[0][1]).toMatchObject({
      adjustment: { pitchShiftSemitones: -2, tempo: 0.9 },
    });
    await fetchPlaybackInfo("media-song", undefined, { pitchShiftSemitones: 3 });
    expect(postJSON.mock.calls[1][1]).toMatchObject({
      adjustment: { pitchShiftSemitones: 3, tempo: 1 },
    });
    await fetchPlaybackInfo("media-song", undefined, { pitchShiftSemitones: 0, tempo: 1 });
    expect(postJSON.mock.calls[2][1]).not.toHaveProperty("adjustment");
  });
});

describe("playback adjustment helpers (CORE-1659)", () => {
  it("scales stream seconds to song seconds by the applied tempo only", () => {
    expect(songSecondsPerStreamSecond({ adjustment: { tempo: 0.8 } })).toBe(0.8);
    expect(songSecondsPerStreamSecond({ adjustment: { pitchShiftSemitones: 2 } })).toBe(1);
    expect(songSecondsPerStreamSecond({ adjustment: { tempo: 0 } })).toBe(1);
    expect(songSecondsPerStreamSecond({})).toBe(1);
    expect(songSecondsPerStreamSecond(null)).toBe(1);
  });

  it("calls an adjustment applied only when the server echoed it", () => {
    const asked = { pitchShiftSemitones: 2, tempo: 1.1 };
    expect(adjustmentApplied({ adjustment: { pitchShiftSemitones: 2, tempo: 1.1 } }, asked)).toBe(
      true,
    );
    expect(adjustmentApplied({}, asked)).toBe(false);
    expect(adjustmentApplied({ adjustment: { pitchShiftSemitones: 1, tempo: 1.1 } }, asked)).toBe(
      false,
    );
    expect(adjustmentApplied({}, { pitchShiftSemitones: 0, tempo: 1 })).toBe(true);
  });
});

describe("unavailableReason (CORE-1146)", () => {
  // Every reason an `unavailable` playback-info decision can carry:
  // internal/playback/playback.go (decide, transcodeRefusal) and
  // internal/ffmpeg/tonemap.go (VideoSignal.FullTranscodeRefusal).
  const serverReasons = {
    "media-unavailable": ["mediaNotAvailable", "back"],
    "media-source-incomplete": ["sourceEndsEarly", "back"],
    "media-file-unavailable": ["mediaFileMissing", "retry"],
    "transcode-disallowed": ["transcodeDisallowed", "back"],
    "stream-limit-reached": ["streamLimitReached", "retry"],
    "transcode-capacity-reached": ["transcodeCapacityReached", "retry"],
    "dolby-vision-p5-transcode-unavailable": ["dolbyVisionUnavailable", "back"],
    "hdr-tone-map-unverified": ["hdrToneMapUnavailable", "back"],
    "hdr-tone-map-disabled": ["hdrToneMapDisabled", "back"],
  } as const;
  const messages: Required<UnavailableReasonMessages> = {
    mediaFileMissing: "file missing",
    mediaNotAvailable: "not available",
    sourceEndsEarly: "source ends early",
    transcodeDisallowed: "transcode off",
    streamLimitReached: "stream limit",
    transcodeCapacityReached: "server busy",
    dolbyVisionUnavailable: "dolby vision",
    hdrToneMapUnavailable: "hdr",
    hdrToneMapDisabled: "hdr off",
  };

  it.each(Object.entries(playerRecoveryStrings))(
    "uses the localized EOF explanation and Back for an incomplete source in %s",
    (_locale, strings) => {
      expect(
        unavailableReason("media-source-incomplete", {
          sourceEndsEarly: strings.playbackSourceEndsEarly,
        }),
      ).toEqual({ message: strings.playbackSourceEndsEarly, action: "back" });
    },
  );

  it("maps exactly the server's reasons", () => {
    expect(Object.keys(UNAVAILABLE_REASONS).sort()).toEqual(Object.keys(serverReasons).sort());
  });

  it("gives every message key its own reason", () => {
    const keys = Object.values(UNAVAILABLE_REASONS).map((entry) => entry.message);
    expect(new Set(keys).size).toBe(keys.length);
    expect(keys.sort()).toEqual(Object.keys(messages).sort());
  });

  it.each(Object.entries(serverReasons))(
    "maps %s to its copy and action",
    (reason, [key, action]) => {
      expect(unavailableReason(reason, messages)).toEqual({ message: messages[key], action });
    },
  );

  it.each([undefined, "", "requires-transcode", "something-new", "toString", "__proto__"])(
    "falls back to the generic copy with Try again for %s",
    (reason) => {
      expect(unavailableReason(reason, messages)).toEqual({ action: "retry" });
    },
  );
});

describe("serverErrorReason", () => {
  it("returns the server's error text", () => {
    expect(
      serverErrorReason(new ApiError("x", 500, { error: " playback info unavailable " })),
    ).toBe("playback info unavailable");
  });

  it.each([
    ["no payload", new ApiError("x", 500)],
    ["a non-string error", new ApiError("x", 400, { error: 7 })],
    ["a string payload", new ApiError("x", 400, "bad request")],
    ["a non-ApiError", new Error("boom")],
  ])("is empty for %s", (_label, err) => {
    expect(serverErrorReason(err)).toBe("");
  });
});

describe("hasPicture (CORE-1656)", () => {
  it("is true for video and for unknown info", () => {
    expect(hasPicture({ mediaClass: "video" })).toBe(true);
    expect(hasPicture(null)).toBe(true);
  });
  it("is false for plain audio", () => {
    expect(hasPicture({ mediaClass: "audio", streams: [{ kind: "direct-play" }] })).toBe(false);
    expect(hasPicture({ mediaClass: "audio", reason: "requires-transcode" })).toBe(false);
  });
  it("is true for audio served as a composed picture", () => {
    expect(hasPicture({ mediaClass: "audio", reason: " composed-picture " })).toBe(true);
    expect(
      hasPicture({
        mediaClass: "audio",
        streams: [{ renditions: [{ id: "composed", height: 720 }] }],
      }),
    ).toBe(true);
    expect(isComposedPictureServed({ streams: [{ renditions: [{ height: 0 }] }] })).toBe(false);
  });
});

describe("prewarmPlayback", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-14T00:00:00Z"));
    resetPrewarmCooldownForTest();
    postJSON.mockReset();
    postJSON.mockResolvedValue({ status: "warming" });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("deduplicates repeated calls within the 30s cooldown per (mediaID, mode)", async () => {
    prewarmPlayback("media-1", "metadata");
    prewarmPlayback("media-1", "metadata");
    prewarmPlayback("media-1", "transcode");
    prewarmPlayback("media-2", "metadata");

    await vi.runAllTicks();
    await Promise.resolve();

    expect(postJSON).toHaveBeenCalledTimes(3);
    expect(postJSON).toHaveBeenNthCalledWith(
      1,
      "/api/playback-prewarm",
      expect.objectContaining({ mediaID: "media-1", mode: "metadata" }),
    );
    expect(postJSON).toHaveBeenNthCalledWith(
      2,
      "/api/playback-prewarm",
      expect.objectContaining({ mediaID: "media-1", mode: "transcode" }),
    );
    expect(postJSON).toHaveBeenNthCalledWith(
      3,
      "/api/playback-prewarm",
      expect.objectContaining({ mediaID: "media-2", mode: "metadata" }),
    );

    vi.advanceTimersByTime(29_999);
    prewarmPlayback("media-1", "metadata");
    await Promise.resolve();
    expect(postJSON).toHaveBeenCalledTimes(3);

    vi.advanceTimersByTime(1);
    prewarmPlayback("media-1", "metadata");
    await Promise.resolve();
    expect(postJSON).toHaveBeenCalledTimes(4);
  });

  it("swallows network and abort errors cleanly (fire-and-forget)", async () => {
    postJSON.mockRejectedValueOnce(new DOMException("aborted", "AbortError"));
    expect(() => prewarmPlayback("media-err", "transcode")).not.toThrow();
    await Promise.resolve();
    await Promise.resolve();
    expect(postJSON).toHaveBeenCalledTimes(1);
  });

  it("ignores empty mediaID", async () => {
    prewarmPlayback("", "metadata");
    await Promise.resolve();
    expect(postJSON).not.toHaveBeenCalled();
  });
});

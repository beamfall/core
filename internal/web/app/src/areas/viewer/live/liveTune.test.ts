import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, postJSON } from "@/lib/api";
import { endPlayback } from "../lib/playback";
import { LiveTuneError, liveTuneFailure, releaseLiveTune, requestLiveTune } from "./liveTune";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  postJSON: vi.fn(),
}));
vi.mock("../lib/capabilityProfile", () => ({
  probeCapabilityProfile: vi.fn(async () => ({ containers: ["mp4"] })),
}));
vi.mock("../lib/qualityChoice", () => ({ withQualityCeiling: (profile: unknown) => profile }));
vi.mock("../lib/playback", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/playback")>()),
  endPlayback: vi.fn(),
}));

beforeEach(() => {
  vi.mocked(postJSON).mockReset();
  vi.mocked(endPlayback).mockReset();
});

async function failureOf(promise: Promise<unknown>) {
  const err = await promise.catch((caught: unknown) => caught);
  expect(err).toBeInstanceOf(LiveTuneError);
  return (err as LiveTuneError).failure;
}

describe("requestLiveTune", () => {
  it("asks Playback Info for the Live Source and returns its HLS window", async () => {
    vi.mocked(postJSON).mockResolvedValue({
      streams: [
        { kind: "direct", url: "/direct" },
        { kind: "hls", url: "/live/abc/index.m3u8" },
      ],
    });
    const signal = new AbortController().signal;
    await expect(requestLiveTune("src-1", signal)).resolves.toEqual({
      liveSourceID: "src-1",
      url: "/live/abc/index.m3u8",
    });
    expect(postJSON).toHaveBeenCalledWith(
      "/api/playback-info",
      { mediaID: "src-1", capabilityProfile: { containers: ["mp4"] } },
      signal,
    );
  });

  it("refuses an answer with no HLS stream", async () => {
    vi.mocked(postJSON).mockResolvedValue({ streams: [{ kind: "direct", url: "/x" }] });
    expect(await failureOf(requestLiveTune("src-1"))).toBe("unavailable");
  });

  it("reads the CORE-3775 unavailable verdicts", async () => {
    vi.mocked(postJSON).mockResolvedValueOnce({
      verdict: "unavailable",
      reason: "live-tune-limit",
      streams: [],
    });
    expect(await failureOf(requestLiveTune("src-1"))).toBe("busy");
    vi.mocked(postJSON).mockResolvedValueOnce({
      verdict: "unavailable",
      reason: "live-source-unavailable",
      streams: [],
    });
    expect(await failureOf(requestLiveTune("src-1"))).toBe("unavailable");
  });

  it("names a refusal by its reason first, then by its status", async () => {
    vi.mocked(postJSON).mockRejectedValueOnce(
      new ApiError("busy", 409, { reason: "stream-limit-reached" }),
    );
    expect(await failureOf(requestLiveTune("s"))).toBe("busy");
    vi.mocked(postJSON).mockRejectedValueOnce(new ApiError("locked", 403));
    expect(await failureOf(requestLiveTune("s"))).toBe("locked");
    vi.mocked(postJSON).mockRejectedValueOnce(new ApiError("gone", 404));
    expect(await failureOf(requestLiveTune("s"))).toBe("gone");
    vi.mocked(postJSON).mockRejectedValueOnce(new ApiError("oops", 500));
    expect(await failureOf(requestLiveTune("s"))).toBe("unavailable");
  });

  it("passes a network failure through unchanged", async () => {
    const network = new TypeError("offline");
    vi.mocked(postJSON).mockRejectedValue(network);
    await expect(requestLiveTune("s")).rejects.toBe(network);
  });
});

it("maps unknown reasons to unavailable", () => {
  expect(liveTuneFailure("certification-locked")).toBe("locked");
  expect(liveTuneFailure("toString")).toBe("unavailable");
  expect(liveTuneFailure(undefined)).toBe("unavailable");
});

it("releases a tune by ending its playback", () => {
  releaseLiveTune("src-1");
  expect(endPlayback).toHaveBeenCalledWith("src-1", undefined);
});

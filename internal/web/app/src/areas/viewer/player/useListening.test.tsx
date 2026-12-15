import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useLongPauseSkip } from "./useListening";

function silenceMapResponse(body: unknown) {
  return vi.fn(async () => ({ ok: true, json: async () => body }) as Response);
}

function makeVideo({ paused = false, duration = Number.NaN } = {}) {
  const video = document.createElement("video");
  Object.defineProperties(video, {
    currentTime: { configurable: true, writable: true, value: 0 },
    duration: { configurable: true, writable: true, value: duration },
    paused: { configurable: true, writable: true, value: paused },
  });
  return video;
}

afterEach(() => vi.unstubAllGlobals());

describe("useLongPauseSkip (CORE-3153)", () => {
  async function jumpedVideo(url: string) {
    vi.stubGlobal(
      "fetch",
      silenceMapResponse({ version: 1, spans: [{ startSeconds: 10, endSeconds: 12 }] }),
    );
    const video = makeVideo();
    const hook = renderHook(() => useLongPauseSkip({ current: video }, url, true));
    await waitFor(() => expect(hook.result.current.mapped).toBe(true));
    video.currentTime = 10.5;
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });
    expect(video.currentTime).toBe(12);
    return { video, hook };
  }

  it("credits the time an automatic jump skipped", async () => {
    const { video, hook } = await jumpedVideo("/silence-jump.json");
    act(() => {
      video.dispatchEvent(new Event("seeked"));
    });
    expect(hook.result.current.saved).toBeCloseTo(1.5);
  });

  it("credits nothing when the listener scrubs past the span while the jump is pending", async () => {
    const { video, hook } = await jumpedVideo("/silence-scrub.json");
    video.currentTime = 40;
    act(() => {
      video.dispatchEvent(new Event("seeked"));
    });
    expect(hook.result.current.saved).toBe(0);
  });

  it("counts a body that is not a version-1 envelope as not mapped, and a valid empty map as mapped", async () => {
    vi.stubGlobal("fetch", silenceMapResponse({}));
    const bad = renderHook(() =>
      useLongPauseSkip({ current: makeVideo() }, "/silence-bad.json", true),
    );
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled());
    expect(bad.result.current.mapped).toBe(false);

    vi.stubGlobal("fetch", silenceMapResponse({ version: 1, spans: [] }));
    const empty = renderHook(() =>
      useLongPauseSkip({ current: makeVideo() }, "/silence-empty.json", true),
    );
    await waitFor(() => expect(empty.result.current.mapped).toBe(true));
  });

  it("does not jump when the element is paused", async () => {
    vi.stubGlobal(
      "fetch",
      silenceMapResponse({ version: 1, spans: [{ startSeconds: 10, endSeconds: 12 }] }),
    );
    const video = makeVideo({ paused: true, duration: 60 });
    const hook = renderHook(() =>
      useLongPauseSkip({ current: video }, "/silence-paused.json", true),
    );
    await waitFor(() => expect(hook.result.current.mapped).toBe(true));
    video.currentTime = 10.5;
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });
    expect(video.currentTime).toBe(10.5);
  });

  it("does not jump past end of track on trailing silence near video.duration", async () => {
    vi.stubGlobal(
      "fetch",
      silenceMapResponse({ version: 1, spans: [{ startSeconds: 58, endSeconds: 59.8 }] }),
    );
    const video = makeVideo({ paused: false, duration: 60 });
    const hook = renderHook(() =>
      useLongPauseSkip({ current: video }, "/silence-trailing.json", true),
    );
    await waitFor(() => expect(hook.result.current.mapped).toBe(true));
    video.currentTime = 58.2;
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });
    expect(video.currentTime).toBe(58.2);
  });
});

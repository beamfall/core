import { renderHook } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useWakeLock } from "./useWakeLock";

let release: ReturnType<typeof vi.fn>;
let request: ReturnType<typeof vi.fn>;

function playingVideo(): HTMLVideoElement {
  const video = document.createElement("video");
  Object.defineProperty(video, "paused", { value: false, configurable: true, writable: true });
  return video;
}

async function flush() {
  await Promise.resolve();
  await Promise.resolve();
}

beforeEach(() => {
  release = vi.fn(async () => {});
  request = vi.fn(async () => ({ release, addEventListener: vi.fn() }));
  vi.stubGlobal("navigator", { wakeLock: { request } });
});

afterEach(() => vi.unstubAllGlobals());

describe("useWakeLock", () => {
  it("takes a screen lock while playing and releases it on unmount", async () => {
    const ref = createRef<HTMLVideoElement>();
    (ref as { current: HTMLVideoElement }).current = playingVideo();
    const { unmount } = renderHook(() => useWakeLock(ref, true));
    await flush();
    expect(request).toHaveBeenCalledWith("screen");
    expect(release).not.toHaveBeenCalled();
    unmount();
    expect(release).toHaveBeenCalledTimes(1);
  });

  it("releases on pause and takes it again on play", async () => {
    const video = playingVideo();
    const ref = { current: video };
    renderHook(() => useWakeLock(ref, true));
    await flush();
    (video as { paused: boolean }).paused = true;
    video.dispatchEvent(new Event("pause"));
    expect(release).toHaveBeenCalledTimes(1);
    (video as { paused: boolean }).paused = false;
    video.dispatchEvent(new Event("play"));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
  });

  it("asks for nothing while inactive or without the API", async () => {
    const ref = { current: playingVideo() };
    renderHook(() => useWakeLock(ref, false));
    vi.stubGlobal("navigator", {});
    renderHook(() => useWakeLock(ref, true));
    await flush();
    expect(request).not.toHaveBeenCalled();
  });
});

import { renderHook } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { isAnyGaplessPlaying } from "./useGaplessAudio";
import { useWakeLock } from "./useWakeLock";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    isAnyGaplessPlaying: vi.fn(actual.isAnyGaplessPlaying),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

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
  vi.mocked(isAnyGaplessPlaying).mockImplementation(actualGapless.isAnyGaplessPlaying);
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

  it("holds the screen wake lock across shadow pause and ended events while gapless plays", async () => {
    let gaplessActive = true;
    vi.mocked(isAnyGaplessPlaying).mockImplementation(() => gaplessActive);

    const video = document.createElement("video");
    Object.defineProperty(video, "paused", { value: true, configurable: true, writable: true });
    const ref = { current: video };

    const { unmount } = renderHook(() => useWakeLock(ref, true));
    await flush();
    expect(request).toHaveBeenCalledTimes(1);
    expect(release).not.toHaveBeenCalled();

    video.dispatchEvent(new Event("pause"));
    video.dispatchEvent(new Event("ended"));
    expect(release).not.toHaveBeenCalled();

    gaplessActive = false;
    video.dispatchEvent(new Event("pause"));
    expect(release).toHaveBeenCalledTimes(1);

    // Unmount still releases if a new lock was held.
    gaplessActive = true;
    video.dispatchEvent(new Event("play"));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
    unmount();
    expect(release).toHaveBeenCalledTimes(2);
  });
});

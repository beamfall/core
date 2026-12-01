import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { holdMute, setListenerMuted } from "./listenerMute";
import { sleepHoldsAutoplay, sleepStopMark } from "./sleepStop";
import { fadeAdvance, holdVolume, volumeHeld } from "./trackFade";
import { useSleepTimer } from "./useListening";

// The sleep timer's fade: equal power over the last stretch, then a pause and
// the listener's level back. A detached, muted element never makes a sound.

function element(volume = 0.8) {
  const video = document.createElement("video");
  video.muted = true;
  let paused = false;
  Object.defineProperty(video, "paused", {
    configurable: true,
    get: () => paused,
  });
  video.pause = () => {
    if (paused) return;
    paused = true;
    video.dispatchEvent(new Event("pause"));
  };
  video.play = () => {
    paused = false;
    video.dispatchEvent(new Event("play"));
    return Promise.resolve();
  };
  video.volume = volume;
  return video;
}

// The element stays silent while the listener counts as unmuted, so a skip fades.
function audible(video: HTMLVideoElement) {
  holdMute(video);
  setListenerMuted(video, false);
  return video;
}

function render(video: HTMLVideoElement, durationSeconds?: number) {
  const ref = { current: video };
  return renderHook(() => useSleepTimer(ref, "m1", true, durationSeconds));
}

function startMinutes(
  hook: { result: { current: ReturnType<typeof useSleepTimer> } },
  minutes: number,
) {
  act(() =>
    hook.result.current.setTimer({
      kind: "minutes",
      minutes,
      until: Date.now() + minutes * 60_000,
    }),
  );
}

function advance(ms: number) {
  act(() => {
    vi.advanceTimersByTime(ms);
  });
}

describe("useSleepTimer fade", () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: [
        "setTimeout",
        "clearTimeout",
        "setInterval",
        "clearInterval",
        "Date",
        "requestAnimationFrame",
        "cancelAnimationFrame",
        "performance",
      ],
    });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("starts the equal-power fade 10 seconds before expiry, then pauses and restores volume", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 11_000);
    expect(video.volume).toBe(0.8);
    advance(1_000); // 10 s left, the fade starts at full volume
    expect(video.volume).toBe(0.8);
    advance(50);
    expect(video.volume).toBeLessThan(0.8);
    advance(4_950); // 5 s left, halfway through the fade
    expect(video.volume).toBeCloseTo(0.8 * Math.SQRT1_2, 2);
    advance(4_750); // 0.25 s left
    expect(video.volume).toBeLessThan(0.05);
    expect(video.paused).toBe(false);
    advance(250);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.8);
    expect(hook.result.current.timer).toBeNull();
  });

  it("keeps a minutes timer across the next video, which it fades and pauses (CORE-3696)", () => {
    const video = element();
    const ref = { current: video };
    const hook = renderHook(({ mediaID }) => useSleepTimer(ref, mediaID, true, 1800), {
      initialProps: { mediaID: "episode-1" },
    });
    startMinutes(hook, 15);
    advance(5 * 60_000);
    hook.rerender({ mediaID: "episode-2" });
    expect(hook.result.current.timer).toMatchObject({
      kind: "minutes",
      minutes: 15,
    });
    expect(hook.result.current.remaining).toBeCloseTo(10 * 60, 0);
    advance(10 * 60_000);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.8);
    expect(hook.result.current.timer).toBeNull();
  });

  it("ends an end-of-item timer when the next video starts, so that one plays on (CORE-3696)", () => {
    const video = element();
    const ref = { current: video };
    const hook = renderHook(({ mediaID }) => useSleepTimer(ref, mediaID, true, 1800), {
      initialProps: { mediaID: "episode-1" },
    });
    act(() => hook.result.current.setTimer({ kind: "item" }));
    expect(hook.result.current.timer).toEqual({ kind: "item" });
    hook.rerender({ mediaID: "episode-2" });
    expect(hook.result.current.timer).toBeNull();
    advance(30 * 60_000);
    expect(video.paused).toBe(false);
  });

  it("stops counting when the timer is cancelled (CORE-3696)", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    expect(hook.result.current.remaining).toBeCloseTo(15 * 60, 0);
    act(() => hook.result.current.setTimer(null));
    expect(hook.result.current.remaining).toBeNull();
    advance(20 * 60_000);
    expect(video.paused).toBe(false);
    expect(video.volume).toBe(0.8);
  });

  it("steps the volume finely enough to sound smooth", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 10_000);
    const before = video.volume;
    advance(50);
    const step = before - video.volume;
    expect(step).toBeGreaterThan(0);
    expect(step).toBeLessThan(0.01);
  });

  it("gives the level straight back when the timer is cancelled or extended mid-fade", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 5_000);
    expect(video.volume).toBeLessThan(0.8);
    act(() => hook.result.current.setTimer(null));
    expect(video.volume).toBe(0.8);

    startMinutes(hook, 15);
    advance(15 * 60_000 - 5_000);
    expect(video.volume).toBeLessThan(0.8);
    startMinutes(hook, 30);
    expect(video.volume).toBe(0.8);
    advance(60_000);
    expect(video.volume).toBe(0.8);
  });

  it("keeps a volume the listener sets mid-fade, and fades what is left from it", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 5_000);
    expect(video.volume).toBeLessThan(0.8);
    act(() => {
      video.volume = 0.5;
    });
    advance(50);
    expect(video.volume).toBeCloseTo(0.5, 2);
    advance(2_450); // half of the 5 s left when they set it
    expect(video.volume).toBeCloseTo(0.5 * Math.SQRT1_2, 2);
    advance(2_500);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.5);
  });

  it("gives the level back on a pause, and fades afresh from it on play", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 8_000);
    expect(video.volume).toBeLessThan(0.8);
    act(() => video.pause());
    expect(video.volume).toBe(0.8);
    advance(2_000);
    expect(video.volume).toBe(0.8);
    act(() => void video.play());
    expect(video.volume).toBeCloseTo(0.8, 2);
    advance(3_000); // half of the 6 s left at play
    expect(video.volume).toBeCloseTo(0.8 * Math.SQRT1_2, 2);
  });

  it("fades an end-of-item timer over the end of the track", () => {
    const video = element();
    let positionMs = 0;
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => positionMs / 1000,
    });
    const hook = render(video, 200.3);
    act(() => hook.result.current.setTimer({ kind: "item" }));
    positionMs = 189_000; // 11 s before the stop, accounting for the 0.3 s end lead
    advance(250);
    expect(video.volume).toBe(0.8);
    // Move playback with the 50 ms fade steps through the midpoint.
    while (positionMs < 195_000) {
      positionMs += 50;
      advance(50);
    }
    expect(video.volume).toBeCloseTo(0.8 * Math.SQRT1_2, 2);
    positionMs = 200_300;
    advance(250);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.8);
  });

  it("waits while a skip's fade holds the volume, then fades from the listener's level", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 8_000);
    expect(video.volume).toBeLessThan(0.8);
    const skip = holdVolume(video);
    expect(skip.base).toBe(0.8);
    act(() => skip.write(0.1));
    advance(1_000);
    expect(video.volume).toBeCloseTo(0.08);
    act(() => skip.release(true));
    advance(50);
    expect(video.volume).toBeCloseTo(0.8, 2);
    advance(6_950);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.8);
  });
  it("fades a skip out from the sleep fade's level, with no jump back up", () => {
    const video = audible(element());
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 750);
    const faded = video.volume;
    expect(faded).toBeLessThan(0.1);
    const next = vi.fn();
    act(() => fadeAdvance(video, next));
    expect(next).not.toHaveBeenCalled();
    for (let i = 0; i < 10; i++) {
      advance(16);
      expect(video.volume).toBeLessThanOrEqual(faded + 1e-9);
    }
    advance(400);
    expect(next).toHaveBeenCalledOnce();
  });

  it("drops a skip still fading out when the timer stops, so nothing plays on", () => {
    const video = audible(element());
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 100);
    const next = vi.fn();
    act(() => fadeAdvance(video, next));
    advance(1_000);
    expect(video.paused).toBe(true);
    expect(next).not.toHaveBeenCalled();
    expect(video.volume).toBe(0.8);
  });

  it("ends a skip that already moved on when the timer stops, giving the level back", () => {
    const video = audible(element());
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 600);
    const next = vi.fn();
    act(() => fadeAdvance(video, next));
    advance(400); // the skip has faded out and moved on; the next item is still loading
    expect(next).toHaveBeenCalledOnce();
    expect(video.volume).toBeLessThan(0.1);
    advance(400);
    expect(video.paused).toBe(true);
    expect(video.volume).toBe(0.8);
    expect(volumeHeld(video)).toBe(false);
    act(() => video.dispatchEvent(new Event("playing")));
    advance(1_000);
    expect(video.volume).toBe(0.8);
  });

  it("gives the listener's level back when a skip cuts through the sleep fade", () => {
    const video = element();
    const hook = render(video);
    startMinutes(hook, 15);
    advance(15 * 60_000 - 4_000);
    expect(video.volume).toBeLessThan(0.5);
    const next = vi.fn();
    act(() => fadeAdvance(video, next)); // muted: a cut
    expect(next).toHaveBeenCalledOnce();
    expect(video.volume).toBe(0.8);
    advance(50);
    expect(video.volume).toBeCloseTo(0.8, 2);
    advance(1_950); // half of the 4 s left
    expect(video.volume).toBeCloseTo(0.8 * Math.SQRT1_2, 2);
  });

  it("still fades a chapter timer set with a second left before it pauses", () => {
    const video = element();
    // Whole milliseconds, so a poll lands exactly on the 250 ms fade's start.
    let ms = 0;
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => 100 + ms / 1000,
    });
    const hook = render(video);
    act(() => hook.result.current.setTimer({ kind: "chapter", end: 101 }));
    let quietest = video.volume;
    while (!video.paused && ms < 2_000) {
      ms += 10;
      advance(10);
      if (!video.paused) quietest = Math.min(quietest, video.volume);
    }
    expect(video.paused).toBe(true);
    expect(quietest).toBeLessThan(0.5);
    expect(video.volume).toBe(0.8);
  });

  it("holds back a load already under way from starting after the stop", () => {
    const video = element();
    const hook = render(video);
    const mark = sleepStopMark();
    startMinutes(hook, 1);
    advance(30_000);
    expect(sleepHoldsAutoplay(mark)).toBe(false);
    advance(31_000);
    expect(video.paused).toBe(true);
    expect(sleepHoldsAutoplay(mark)).toBe(true);
    // A load begun after the stop starts as usual.
    expect(sleepHoldsAutoplay(sleepStopMark())).toBe(false);
  });

  it("moves to the element Try again mounts, fading and pausing that one", () => {
    const first = element();
    const ref: { current: HTMLVideoElement } = { current: first };
    const hook = renderHook(() => useSleepTimer(ref, "m1", true, undefined));
    startMinutes(hook, 15);
    advance(15 * 60_000 - 5_000);
    expect(first.volume).toBeLessThan(0.8);
    const second = element(0.6);
    ref.current = second;
    advance(300);
    expect(first.volume).toBe(0.8);
    expect(second.volume).toBeLessThan(0.6);
    advance(4_700);
    expect(second.paused).toBe(true);
    expect(second.volume).toBe(0.6);
    expect(first.paused).toBe(false);
  });
});

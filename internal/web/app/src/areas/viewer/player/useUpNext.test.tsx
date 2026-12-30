import "@testing-library/jest-dom/vitest";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act, render, renderHook, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { nextUpChild } from "../lib/containerChildren";
import type { PlaybackNext } from "../lib/playback";
import { buildMarkerStripModel, episodeCreditsRanges, playableUpNext } from "../lib/transport";
import { playQueueOf } from "../lib/watchQueue";
import { noteSleepStop } from "./sleepStop";
import { UpNextCard } from "./UpNextCard";
import { useUpNext } from "./useUpNext";

// A minimal fake <video> — the EventTarget + time surface useUpNext drives
// (mirrors useAutoSkip.test.tsx's FakeVideo).
class FakeVideo {
  currentTime = 0;
  duration = 100;
  ended = false;
  paused = false;
  seeking = false;
  private listeners = new Map<string, Set<() => void>>();
  addEventListener(type: string, cb: () => void) {
    (this.listeners.get(type) ?? this.listeners.set(type, new Set()).get(type)!).add(cb);
  }
  removeEventListener(type: string, cb: () => void) {
    this.listeners.get(type)?.delete(cb);
  }
  emit(type: string, time = this.currentTime) {
    this.currentTime = time;
    this.listeners.get(type)?.forEach((cb) => cb());
  }
  finish() {
    this.ended = true;
    this.emit("ended", this.duration);
  }
}

const next: PlaybackNext = {
  mediaID: "media-next",
  title: "Next Episode",
  streams: [{ kind: "direct-play", url: "/api/media/next" }],
};

const episodeMarkers = [
  { segmentKind: "intro", title: "Opening studio bumper", startSeconds: 0, endSeconds: 5 },
  { segmentKind: "credits", title: "Credits", startSeconds: 60, endSeconds: 80 },
  { segmentKind: "", title: "Closing studio bumper", startSeconds: 96, endSeconds: 100 },
];
const credits = episodeCreditsRanges(episodeMarkers, 100);
type Options = Partial<Omit<Parameters<typeof useUpNext>[0], "videoRef" | "onAdvance">>;

function setup(options: Options = {}) {
  const video = new FakeVideo();
  const ref = createRef<HTMLVideoElement>();
  (ref as { current: unknown }).current = video;
  const onAdvance = vi.fn();
  const view = renderHook(
    (props: Options) =>
      useUpNext({ videoRef: ref, mediaID: "episode-a", next, autoplay: true, onAdvance, ...props }),
    { initialProps: options },
  );
  return { video, view, onAdvance };
}

function tick(video: FakeVideo, currentTime: number) {
  act(() => video.emit("timeupdate", currentTime));
}

describe("useUpNext", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("waits for EOF when cards are hidden and advances only once", () => {
    const { video, view, onAdvance } = setup({ credits, showCard: false });
    tick(video, 61);
    expect(view.result.current.visible).toBe(false);
    expect(view.result.current.countdown).toBeNull();
    act(() => vi.advanceTimersByTime(11_000));
    expect(onAdvance).not.toHaveBeenCalled();
    act(() => video.finish());
    act(() => video.finish());
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
  });

  it("respects disabled autoplay at EOF when cards are hidden", () => {
    const { video, onAdvance } = setup({ showCard: false, autoplay: false });
    act(() => video.finish());
    act(() => vi.advanceTimersByTime(11_000));
    expect(onAdvance).not.toHaveBeenCalled();
  });

  it("does not restart after an end-of-item sleep stop restores the offer", () => {
    const { video, view, onAdvance } = setup({ next: null });
    act(() => {
      noteSleepStop();
      video.paused = true;
      video.finish();
    });
    view.rerender({ next });
    act(() => video.emit("ended"));
    act(() => vi.advanceTimersByTime(11_000));
    expect(view.result.current.visible).toBe(false);
    expect(onAdvance).not.toHaveBeenCalled();
    view.rerender({ mediaID: "episode-b", next });
    video.paused = false;
    act(() => video.finish());
    act(() => vi.advanceTimersByTime(10_000));
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
  });

  it("re-arms after resuming playback following a sleep stop", () => {
    const { video, view, onAdvance } = setup({ credits });
    tick(video, 61);
    noteSleepStop();
    video.paused = true;
    act(() => video.emit("pause"));
    act(() => vi.advanceTimersByTime(11_000));
    expect(onAdvance).not.toHaveBeenCalled();
    video.paused = false;
    act(() => video.emit("play"));
    expect(view.result.current.visible).toBe(true);
    act(() => vi.advanceTimersByTime(10_000));
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
  });

  it("honors Stop while Still Watching owns the ended video", () => {
    const { video, view, onAdvance } = setup({ next: null });
    act(() => video.finish());
    act(() => view.result.current.dismiss());
    view.rerender({ next });
    act(() => video.emit("ended"));
    act(() => vi.advanceTimersByTime(11_000));
    expect(view.result.current.visible).toBe(false);
    expect(onAdvance).not.toHaveBeenCalled();
  });

  it("keeps the card visible and clickable while chrome auto-hide is active", () => {
    // jsdom cannot parse the whole sheet, so load every rule whose selector
    // names the auto-hide state straight from the shipped stylesheet.
    const css = readFileSync(join(__dirname, "player-deferred.css"), "utf8");
    const autoHideRules = css.match(/[^{}]*\.is-chrome-hidden[^{}]*\{[^}]*\}/g) ?? [];
    expect(autoHideRules.length).toBeGreaterThan(0);
    const style = document.createElement("style");
    style.textContent = autoHideRules.join("\n");
    document.head.append(style);
    try {
      render(
        <I18nProvider initialLocale="en">
          <div className="bf-player-stage is-chrome-hidden">
            <div className="bf-transport" data-testid="transport" />
            <UpNextCard title="Next Episode" countdown={7} onPlay={() => {}} onDismiss={() => {}} />
          </div>
        </I18nProvider>,
      );
      const card = screen.getByRole("region", { name: "Up Next" });
      const transport = screen.getByTestId("transport");
      // The transport proves the hidden-chrome rule is in effect in this DOM...
      expect(getComputedStyle(transport).pointerEvents).toBe("none");
      expect(getComputedStyle(transport).opacity).toBe("0");
      // ...and the card is exempt from it.
      expect(getComputedStyle(card).pointerEvents).not.toBe("none");
      expect(getComputedStyle(card).opacity).not.toBe("0");
      expect(screen.getByRole("button", { name: "Dismiss" })).toBeVisible();
    } finally {
      style.remove();
    }
  });

  it("cancels the countdown when playback seeks back out of the end window", () => {
    const { video, view, onAdvance } = setup();
    tick(video, 90);
    expect(view.result.current.visible).toBe(true);
    act(() => vi.advanceTimersByTime(3000));
    expect(view.result.current.countdown).toBe(7);

    tick(video, 20);
    expect(view.result.current.visible).toBe(false);
    act(() => vi.advanceTimersByTime(20_000));
    expect(onAdvance).not.toHaveBeenCalled();

    // Undismissed: crossing the window again re-arms a fresh countdown.
    tick(video, 92);
    expect(view.result.current.visible).toBe(true);
    expect(view.result.current.countdown).toBe(10);
  });

  it("cancels from the interval tick when the seek lands between timeupdate events", () => {
    const { video, view, onAdvance } = setup();
    tick(video, 90);
    video.currentTime = 10;
    act(() => vi.advanceTimersByTime(1000));
    expect(view.result.current.visible).toBe(false);
    act(() => vi.advanceTimersByTime(20_000));
    expect(onAdvance).not.toHaveBeenCalled();
  });

  it("offers at credits, ignoring the opening and closing studio bumpers", () => {
    const { video, view, onAdvance } = setup({ credits });
    tick(video, 2);
    expect(view.result.current.visible).toBe(false);
    tick(video, 60);
    expect(view.result.current.visible).toBe(true);
    expect(view.result.current.countdown).toBe(10);

    // The existing Skip Credits target is the authored range end, not EOF.
    const skip = buildMarkerStripModel(episodeMarkers, { currentTimeSeconds: 60 }).skip;
    expect(skip).toMatchObject({ segmentKind: "credits", endSeconds: 80 });
    act(() => {
      video.emit("seeking", skip?.endSeconds);
      video.emit("seeked");
    });
    tick(video, 97);
    expect(view.result.current.visible).toBe(false);
    act(() => vi.advanceTimersByTime(15_000));
    expect(onAdvance).not.toHaveBeenCalled();
  });

  it("offers manual play without a countdown when profile autoplay is off", () => {
    const { video, view, onAdvance } = setup({ autoplay: false, credits });
    tick(video, 60);
    expect(view.result.current.visible).toBe(true);
    expect(view.result.current.countdown).toBeNull();
    act(() => video.finish());
    act(() => vi.advanceTimersByTime(15_000));
    expect(onAdvance).not.toHaveBeenCalled();
    act(() => view.result.current.advance());
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
  });

  it("persists dismissal through seek, replacement issuance, and EOF for the episode", () => {
    const { video, view, onAdvance } = setup({ credits });
    tick(video, 62);
    act(() => view.result.current.dismiss());
    view.rerender({ credits, next: { ...next, title: "Refreshed issuance" } });
    tick(video, 20);
    tick(video, 62);
    act(() => video.finish());
    act(() => vi.advanceTimersByTime(15_000));
    expect(view.result.current.visible).toBe(false);
    expect(onAdvance).not.toHaveBeenCalled();

    video.ended = false;
    video.currentTime = 0;
    view.rerender({ credits, mediaID: "episode-b" });
    tick(video, 60);
    expect(view.result.current.visible).toBe(true);
  });

  it("cancels a credits countdown on seeking and starts a fresh one on reentry", () => {
    const { video, view } = setup({ credits });
    tick(video, 65);
    act(() => vi.advanceTimersByTime(2000));
    expect(view.result.current.countdown).toBe(8);
    act(() => video.emit("seeking", 20));
    expect(view.result.current.visible).toBe(false);
    act(() => video.emit("seeked", 64));
    expect(view.result.current.countdown).toBe(10);
  });

  it.each(["manual", "auto"] as const)("advances only once across %s and EOF", (owner) => {
    const onAutoAdvance = vi.fn();
    const { video, view, onAdvance } = setup({ credits, onAutoAdvance });
    tick(video, 60);
    act(() => vi.advanceTimersByTime(9000));
    act(() => {
      if (owner === "manual") view.result.current.advance();
      video.finish();
      vi.advanceTimersByTime(2000);
      view.result.current.advance();
      video.finish();
    });
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
    expect(onAutoAdvance).toHaveBeenCalledTimes(owner === "auto" ? 1 : 0);
  });

  it.each([undefined, { ...next, streams: [] }])(
    "offers nothing when there is no playable issuance",
    (unavailable) => {
      const { video, view, onAdvance } = setup({ credits, next: unavailable });
      tick(video, 60);
      act(() => video.finish());
      act(() => vi.advanceTimersByTime(15_000));
      expect(view.result.current.visible).toBe(false);
      expect(onAdvance).not.toHaveBeenCalled();
    },
  );

  it("yields to the party even before the next React render", () => {
    let partyOwnsAdvance = false;
    const { video, view, onAdvance } = setup({ credits, canAdvance: () => !partyOwnsAdvance });
    tick(video, 62);
    act(() => vi.advanceTimersByTime(9000));
    partyOwnsAdvance = true;
    act(() => {
      video.finish();
      view.result.current.advance();
      vi.advanceTimersByTime(2000);
    });
    expect(view.result.current.visible).toBe(false);
    expect(onAdvance).not.toHaveBeenCalled();
  });

  it("uses a Part's episode position and ignores a nonfinal Part end", () => {
    let position = 40;
    let finalPart = false;
    const timeline = {
      durationSeconds: 100,
      position: () => position,
      isFinalPart: () => finalPart,
    };
    const { video, view } = setup({ credits, timeline });
    act(() => video.finish());
    expect(view.result.current.visible).toBe(false);
    video.ended = false;
    finalPart = true;
    position = 61;
    tick(video, 21);
    expect(view.result.current.visible).toBe(true);
  });

  it("uses the authorized issuance in explicit queue order without substituting a listed item", () => {
    const listed = [
      { kind: "media", id: "current", title: "Current" },
      { kind: "media", id: "earlier", title: "Locked", locked: true },
      { kind: "media", id: next.mediaID, title: next.title ?? "" },
    ] as const;
    const successor = playQueueOf(listed)[1]?.id;
    expect(successor).toBe(next.mediaID);
    expect(playableUpNext(next, successor)).toBe(next);
    expect(playableUpNext(next, "earlier")).toBeUndefined();
    expect(playableUpNext(next, "")).toBeUndefined();
    expect(playableUpNext(undefined, successor)).toBeUndefined();
  });

  it("distinguishes a watched entry from an explicit queue successor", () => {
    const episodes = [
      {
        kind: "media",
        id: "watched",
        title: "Completed episode",
        sequence: 1,
        index: 7,
        engagement: { completed: true },
      },
      { kind: "media", id: next.mediaID, title: "Unwatched episode", sequence: 1, index: 8 },
    ] as const;
    expect(nextUpChild(episodes)?.item.id).toBe(next.mediaID);
    expect(playQueueOf(episodes).map(({ id }) => id)).toEqual(["watched", next.mediaID]);
  });

  it("clears the countdown interval on unmount", () => {
    const clearInterval = vi.spyOn(window, "clearInterval");
    const { video, view, onAdvance } = setup();
    tick(video, 90);
    expect(view.result.current.visible).toBe(true);
    expect(vi.getTimerCount()).toBe(1);

    view.unmount();
    expect(clearInterval).toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
    act(() => vi.advanceTimersByTime(20_000));
    expect(onAdvance).not.toHaveBeenCalled();
  });
});

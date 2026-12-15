import { act, renderHook } from "@testing-library/react";
import { createRef, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { type Locale, STRINGS } from "@/strings";
import type { PlaybackNext } from "../lib/playback";
import {
  activeGaplessMediaID,
  handBack,
  heardDuration,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  seekGapless,
} from "./useGaplessAudio";
import { useMediaSession } from "./useMediaSession";
import { lastViewerIntent } from "./viewerIntent";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    activeGaplessMediaID: vi.fn(actual.activeGaplessMediaID),
    handBack: vi.fn(actual.handBack),
    heardDuration: vi.fn(actual.heardDuration),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
    pauseGapless: vi.fn(actual.pauseGapless),
    seekGapless: vi.fn(actual.seekGapless),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

// feature:browser-media-session
// Minimal stubs for the Media Session API surface jsdom lacks.
type Handler = ((d?: { seekOffset?: number; seekTime?: number }) => void) | null;

class FakeVideo {
  paused = true;
  currentTime = 0;
  duration = 100;
  playbackRate = 1;
  private listeners = new Map<string, Set<() => void>>();
  play = vi.fn(() => {
    this.paused = false;
    return Promise.resolve();
  });
  pause = vi.fn(() => {
    this.paused = true;
  });
  addEventListener(type: string, cb: () => void) {
    (this.listeners.get(type) ?? this.listeners.set(type, new Set()).get(type)!).add(cb);
  }
  removeEventListener(type: string, cb: () => void) {
    this.listeners.get(type)?.delete(cb);
  }
  emit(type: string) {
    this.listeners.get(type)?.forEach((cb) => cb());
  }
}

let handlers: Map<string, Handler>;
let fakeSession: {
  metadata: unknown;
  playbackState: string;
  setActionHandler: (a: string, h: Handler) => void;
  setPositionState: ReturnType<typeof vi.fn>;
};

beforeEach(() => {
  handlers = new Map();
  fakeSession = {
    metadata: null,
    playbackState: "none",
    setActionHandler: (a: string, h: Handler) => handlers.set(a, h),
    setPositionState: vi.fn(),
  };
  vi.stubGlobal(
    "MediaMetadata",
    class {
      title: string;
      album?: string;
      constructor(init: { title: string; album?: string }) {
        this.title = init.title;
        this.album = init.album;
      }
    },
  );
  Object.defineProperty(navigator, "mediaSession", {
    value: fakeSession,
    configurable: true,
    writable: true,
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.mocked(activeGaplessMediaID).mockImplementation(actualGapless.activeGaplessMediaID);
  vi.mocked(handBack).mockImplementation(actualGapless.handBack);
  vi.mocked(heardDuration).mockImplementation(actualGapless.heardDuration);
  vi.mocked(heardTime).mockImplementation(actualGapless.heardTime);
  vi.mocked(isGaplessPlaying).mockImplementation(actualGapless.isGaplessPlaying);
  vi.mocked(pauseGapless).mockImplementation(actualGapless.pauseGapless);
  vi.mocked(seekGapless).mockImplementation(actualGapless.seekGapless);
});

type Props = Parameters<typeof useMediaSession>[0];

function setup(over: Partial<Props> = {}, locale: Locale = "en") {
  const video = new FakeVideo();
  const ref = createRef<HTMLVideoElement>();
  (ref as { current: unknown }).current = video;
  const initialProps: Props = {
    videoRef: ref,
    active: true,
    title: "The Episode",
    next: null,
    ...over,
  } as Props;
  const wrapper = ({ children }: { children: ReactNode }) => (
    <I18nProvider initialLocale={locale}>{children}</I18nProvider>
  );
  const view = renderHook((props: Props) => useMediaSession(props), {
    initialProps,
    wrapper,
  });
  return { video, ref, view, initialProps };
}

describe("useMediaSession", () => {
  it("sets metadata from the Media title while active", () => {
    setup();
    expect((fakeSession.metadata as { title: string }).title).toBe("The Episode");
  });

  it("falls back to the localized brand string when title or album is empty", () => {
    const spy = vi.spyOn(STRINGS.fr, "brand", "get").mockReturnValue("Beamfall FR");
    try {
      setup({ title: "", album: "" }, "fr");
      expect(fakeSession.metadata).toMatchObject({
        title: "Beamfall FR",
        album: "Beamfall FR",
      });
    } finally {
      spy.mockRestore();
    }
  });

  it("is a no-op when the Media Session API is absent", () => {
    Object.defineProperty(navigator, "mediaSession", {
      value: undefined,
      configurable: true,
      writable: true,
    });

    expect(() => setup()).not.toThrow();
  });

  it("routes play/pause intents through the engine-owned video element", () => {
    const { video } = setup();
    handlers.get("play")?.();
    expect(video.play).toHaveBeenCalled();
    handlers.get("pause")?.();
    expect(video.pause).toHaveBeenCalled();
  });

  it("marks each transport intent as the viewer's own", () => {
    setup();
    for (const action of ["play", "pause", "seekforward", "seekbackward", "seekto"]) {
      const before = performance.now();
      handlers.get(action)?.({ seekOffset: 1, seekTime: 1 });
      expect(lastViewerIntent(), action).toBeGreaterThanOrEqual(before);
    }
  });

  it("keeps supported handlers when a browser rejects one action", () => {
    fakeSession.setActionHandler = (action: string, handler: Handler) => {
      if (action === "seekto") throw new Error("unsupported");
      handlers.set(action, handler);
    };

    const { video } = setup();
    handlers.get("play")?.();
    expect(video.play).toHaveBeenCalled();
    expect(handlers.has("seekto")).toBe(false);
  });

  it("seeks relative and absolute through currentTime, clamped", () => {
    const { video } = setup();
    video.currentTime = 50;
    handlers.get("seekforward")?.({ seekOffset: 10 });
    expect(video.currentTime).toBe(60);
    handlers.get("seekbackward")?.({ seekOffset: 100 });
    expect(video.currentTime).toBe(0); // clamped at 0
    handlers.get("seekto")?.({ seekTime: 42 });
    expect(video.currentTime).toBe(42);
    // Overshoot the duration clamps to the end.
    video.currentTime = 95;
    handlers.get("seekforward")?.({ seekOffset: 20 });
    expect(video.currentTime).toBe(100);
  });

  it("steps by direction when the OS names no offset", () => {
    const { video } = setup({ skipBack: 15, skipForward: 30 });
    video.currentTime = 50;
    handlers.get("seekforward")?.({});
    expect(video.currentTime).toBe(80);
    handlers.get("seekbackward")?.();
    expect(video.currentTime).toBe(65);
    handlers.get("seekbackward")?.({ seekOffset: 5 });
    expect(video.currentTime).toBe(60);
  });

  it("mirrors playbackState and position from video events", () => {
    const { video } = setup();
    video.paused = false;
    video.emit("play");
    expect(fakeSession.playbackState).toBe("playing");
    video.currentTime = 30;
    video.emit("timeupdate");
    expect(fakeSession.setPositionState).toHaveBeenCalledWith(
      expect.objectContaining({ duration: 100, position: 30 }),
    );
  });

  // CORE-1659: under an applied tempo the OS surface shows song time.
  it("mirrors song time and maps OS seeks back to stream time under a tempo", () => {
    const { video } = setup({ songScale: 1.25 });
    video.currentTime = 40;
    video.emit("timeupdate");
    expect(fakeSession.setPositionState).toHaveBeenLastCalledWith({
      duration: 125,
      position: 50,
      playbackRate: 1.25,
    });
    handlers.get("seekto")?.({ seekTime: 50 });
    expect(video.currentTime).toBe(40);
    handlers.get("seekforward")?.({ seekOffset: 10 });
    expect(video.currentTime).toBe(48);
    handlers.get("seekbackward")?.({ seekOffset: 5 });
    expect(video.currentTime).toBe(44);
  });

  it("only wires nexttrack when a next item exists, routing through onNext", () => {
    setup();
    expect(handlers.get("nexttrack")).toBeNull();

    const onNext = vi.fn();
    const next: PlaybackNext = { mediaID: "m2", title: "Next" };
    setup({ next, onNext });
    handlers.get("nexttrack")?.();
    expect(onNext).toHaveBeenCalledWith(next);
  });

  it("clears metadata and handlers when no longer active (no leak)", () => {
    const { view, initialProps } = setup();
    expect(fakeSession.metadata).not.toBeNull();
    view.rerender({ ...initialProps, active: false });
    // After the active->inactive transition the metadata effect clears it and
    // the handler effect's cleanup nulls every action handler + playbackState.
    expect(fakeSession.metadata).toBeNull();
    expect(handlers.get("play")).toBeNull();
    expect(fakeSession.playbackState).toBe("none");
  });

  it("mirrors gapless playing state, heardTime, and heardDuration on a paused shadow video and ticks every 1000ms", () => {
    vi.useFakeTimers();
    let webAudioTime = 24;
    let gaplessActive = true;
    vi.mocked(activeGaplessMediaID).mockImplementation(() => (gaplessActive ? "m2" : ""));
    vi.mocked(isGaplessPlaying).mockImplementation((_v, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);
    vi.mocked(heardDuration).mockImplementation(() => 210);

    // Omit mediaID to verify fallback to activeGaplessMediaID(video).
    const { video } = setup();
    video.paused = true;
    video.duration = Number.NaN;
    video.currentTime = 0;

    expect(fakeSession.playbackState).toBe("playing");
    expect(fakeSession.setPositionState).toHaveBeenLastCalledWith({
      duration: 210,
      position: 24,
      playbackRate: 1,
    });

    webAudioTime = 25;
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    expect(fakeSession.setPositionState).toHaveBeenLastCalledWith({
      duration: 210,
      position: 25,
      playbackRate: 1,
    });

    // Pause handler captures heardTime, calls pauseGapless, syncs currentTime, and pauses video.
    vi.mocked(pauseGapless).mockImplementation(() => {
      gaplessActive = false;
    });
    handlers.get("pause")?.();
    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(video.currentTime).toBe(25);
    expect(video.pause).toHaveBeenCalled();
    expect(fakeSession.playbackState).toBe("paused");
  });

  it("seeks gapless playback from heardTime via seekGapless and falls back to pauseGapless + video.play", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_v, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 40);
    vi.mocked(heardDuration).mockImplementation(() => 180);
    vi.mocked(seekGapless).mockImplementation(() => true);

    const { video } = setup({ mediaID: "m2" });
    video.paused = true;
    video.currentTime = 0;
    video.duration = 100;

    handlers.get("seekforward")?.({ seekOffset: 15 });
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 55);

    handlers.get("seekbackward")?.({ seekOffset: 10 });
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 30);

    handlers.get("seekto")?.({ seekTime: 150 });
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 150);

    // Fallback when seekGapless returns false (e.g. near track end).
    vi.mocked(seekGapless).mockImplementation(() => false);
    vi.mocked(pauseGapless).mockClear();
    vi.mocked(handBack).mockClear();
    video.play.mockClear();
    handlers.get("seekto")?.({ seekTime: 179.95 });
    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(handBack).toHaveBeenCalledWith(video);
    expect(video.currentTime).toBe(179.95);
    expect(video.play).toHaveBeenCalled();
  });
});

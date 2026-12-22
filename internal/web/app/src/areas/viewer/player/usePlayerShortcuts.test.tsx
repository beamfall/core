import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PlaybackMarker } from "@/lib/graphql/types";
import type { MenuOption } from "./useLiveTracks";
import { type PlayerShortcutHandlers, usePlayerShortcuts } from "./usePlayerShortcuts";

const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2];

function option(id: string, selected: boolean): MenuOption {
  return { id, label: id, selected, disabled: false, reason: "" } as MenuOption;
}

type Overrides = Partial<Omit<PlayerShortcutHandlers, "videoRef">>;

function Probe(props: Overrides) {
  const videoRef = useRef<HTMLVideoElement | null>(null);
  usePlayerShortcuts({
    videoRef,
    skipBack: 15,
    skipForward: 30,
    speeds: SPEEDS,
    markers: [],
    togglePlay: vi.fn(),
    toggleFullscreen: vi.fn(),
    toggleMute: vi.fn(),
    seekBy: (seconds) => {
      const video = videoRef.current;
      if (video)
        video.currentTime = Math.max(0, Math.min(video.duration, video.currentTime + seconds));
    },
    setVolume: vi.fn(),
    subtitleOptions: [],
    audioOptions: [],
    selectSubtitle: vi.fn(),
    selectAudio: vi.fn(),
    onHelp: vi.fn(),
    ...props,
  });
  return (
    <div data-testid="stage" tabIndex={-1}>
      <video data-testid="video" ref={videoRef} tabIndex={-1} />
      <input aria-label="Search" />
      <input type="range" aria-label="Scrubber" min={0} max={100} defaultValue={50} />
      <div role="slider" aria-label="Volume" aria-valuenow={50} tabIndex={0} />
      <button type="button">Play</button>
      <input type="checkbox" aria-label="Captions" />
      <textarea aria-label="Notes" />
      <select aria-label="Quality">
        <option value="auto">Auto</option>
      </select>
    </div>
  );
}

function setup(props: Overrides = {}, { currentTime = 30, duration = 200, paused = false } = {}) {
  const view = render(<Probe {...props} />);
  const video = screen.getByTestId("video") as HTMLVideoElement;
  Object.defineProperties(video, {
    currentTime: { configurable: true, writable: true, value: currentTime },
    duration: { configurable: true, writable: true, value: duration },
    playbackRate: { configurable: true, writable: true, value: 1 },
    paused: { configurable: true, writable: true, value: paused },
  });
  return { ...view, video };
}

function press(key: string, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  fireEvent(window, event);
  return event;
}

describe("usePlayerShortcuts (CORE-1682)", () => {
  it("moves the arrows by the resolved skip pair under a skip spec (ADR-0246)", () => {
    const horizontal = {
      left: { action: "skip-back", seconds: 15 },
      right: { action: "skip-forward", seconds: 30 },
    };
    // The resolved pair, not the spec's seconds: the viewer's own interval wins.
    const { video } = setup({ horizontal, skipBack: 5, skipForward: 20 });
    press("ArrowRight");
    expect(video.currentTime).toBe(50);
    press("ArrowLeft");
    expect(video.currentTime).toBe(45);
  });

  it("steps the queue under horizontal item and holds the position on reveal-chrome", () => {
    const onPreviousInQueue = vi.fn();
    const onNextInQueue = vi.fn();
    const items = { left: { action: "previous-item" }, right: { action: "next-item" } };
    const { video, unmount } = setup({ horizontal: items, onPreviousInQueue, onNextInQueue });
    press("ArrowLeft");
    press("ArrowRight");
    expect(onPreviousInQueue).toHaveBeenCalledOnce();
    expect(onNextInQueue).toHaveBeenCalledOnce();
    expect(video.currentTime).toBe(30);
    unmount();
    const reveal = { left: { action: "reveal-chrome" }, right: { action: "reveal-chrome" } };
    const held = setup({ horizontal: reveal });
    press("ArrowRight");
    expect(held.video.currentTime).toBe(30);
  });

  it("jumps 10 s with J and L, independent of the skip interval", () => {
    const { video } = setup();
    expect(press("l").defaultPrevented).toBe(true);
    expect(video.currentTime).toBe(40);
    press("j");
    expect(video.currentTime).toBe(30);
  });

  it("seeks to a tenth of the duration per digit", () => {
    const { video } = setup();
    press("5");
    expect(video.currentTime).toBe(100);
    press("0");
    expect(video.currentTime).toBe(0);
    press("9");
    expect(video.currentTime).toBe(180);
  });

  it("leaves digits alone while the duration is unknown", () => {
    const { video } = setup({}, { duration: Number.NaN });
    press("5");
    expect(video.currentTime).toBe(30);
  });

  it("steps the speed through the menu values and stops at the ends", () => {
    const { video } = setup();
    press(">", { shiftKey: true });
    expect(video.playbackRate).toBe(1.25);
    press("<", { shiftKey: true });
    press("<", { shiftKey: true });
    press("<", { shiftKey: true });
    expect(video.playbackRate).toBe(0.5);
    press("<", { shiftKey: true });
    expect(video.playbackRate).toBe(0.5);
  });

  it("jumps between chapters in song seconds under an applied tempo", () => {
    const markers = [0, 60, 120].map((startSeconds) => ({ startSeconds }) as PlaybackMarker);
    // At songScale 2 the stream runs twice as long: stream 20 s is song 40 s.
    const { video } = setup({ markers, songScale: 2 }, { currentTime: 20, duration: 100 });
    press("PageDown");
    expect(video.currentTime).toBe(30);
    press("PageUp");
    expect(video.currentTime).toBe(0);
  });

  it("frame-steps only while paused", () => {
    const { video } = setup({}, { paused: false });
    press(".");
    expect(video.currentTime).toBe(30);
    Object.defineProperty(video, "paused", { configurable: true, value: true });
    press(".");
    expect(video.currentTime).toBeCloseTo(30 + 1 / 30);
    press(",");
    expect(video.currentTime).toBeCloseTo(30);
  });

  describe("with presented-frame timing", () => {
    const callbacks: VideoFrameRequestCallback[] = [];
    const proto = HTMLVideoElement.prototype as Partial<HTMLVideoElement>;
    const present = (mediaTime: number, presentedFrames: number) => {
      const callback = callbacks.shift();
      callback?.(0, { mediaTime, presentedFrames } as VideoFrameCallbackMetadata);
    };
    const pauseAt = (video: HTMLVideoElement, currentTime: number) => {
      Object.defineProperty(video, "paused", { configurable: true, value: true });
      video.currentTime = currentTime;
    };
    beforeEach(() => {
      callbacks.length = 0;
      proto.requestVideoFrameCallback = (callback) => callbacks.push(callback);
      proto.cancelVideoFrameCallback = () => {};
    });
    afterEach(() => {
      cleanup();
      Reflect.deleteProperty(proto, "requestVideoFrameCallback");
      Reflect.deleteProperty(proto, "cancelVideoFrameCallback");
    });

    it("steps by the frame interval the browser presents", () => {
      const { video } = setup({}, { currentTime: 10, paused: false });
      // Playing at 24 fps, then a dropped frame that must not stretch the step.
      present(10, 100);
      present(10 + 1 / 24, 101);
      present(10 + 3 / 24, 102);
      pauseAt(video, 10 + 3 / 24);
      press(".");
      expect(video.currentTime).toBeCloseTo(10 + 4 / 24 + 1 / 48);
    });

    it("measures low frame rates too", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      present(0, 1);
      present(0.2, 2);
      pauseAt(video, 0.2);
      press(".");
      expect(video.currentTime).toBeCloseTo(0.5);
    });

    it("follows a cadence change from 30 fps to 5 fps", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      let frames = 0;
      let t = 0;
      present(t, ++frames);
      for (let i = 0; i < 5; i++) present((t += 1 / 30), ++frames);
      for (let i = 0; i < 5; i++) present((t += 1 / 5), ++frames);
      pauseAt(video, t);
      press(".");
      expect(video.currentTime).toBeCloseTo(t + 1.5 / 5);
    });

    it("ignores a single dropped frame among steady frames", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      present(0, 1);
      present(1 / 24, 2);
      present(2 / 24, 3);
      present(4 / 24, 4);
      present(5 / 24, 5);
      pauseAt(video, 5 / 24);
      press(".");
      expect(video.currentTime).toBeCloseTo(6.5 / 24);
    });

    it("steps one frame of video under 1 fps", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      present(0, 1);
      present(2, 2);
      pauseAt(video, 2);
      press(".");
      expect(video.currentTime).toBeCloseTo(5);
    });

    it("steps forward from a shown frame ahead of the playhead", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      present(0.7, 1);
      present(0.7 + 1 / 120, 2);
      present(0.725, 3);
      pauseAt(video, 0.712065);
      press(".");
      expect(video.currentTime).toBeGreaterThan(0.725);
    });

    it("steps from the seek target until the seek shows its frame", () => {
      const { video } = setup({}, { currentTime: 0, paused: false });
      present(5, 1);
      present(5 + 1 / 24, 2);
      pauseAt(video, 5 + 1 / 24);
      fireEvent(video, new Event("seeking"));
      video.currentTime = 40;
      press(".");
      expect(video.currentTime).toBeCloseTo(40 + 1 / 24);
    });
  });

  it("moves between chapters with Page Up and Page Down", () => {
    const markers: PlaybackMarker[] = [
      { startSeconds: 0, segmentKind: "chapter", title: "Opening" },
      { startSeconds: 120, segmentKind: "chapter", title: "Middle" },
    ];
    const { video } = setup({ markers });
    press("PageDown");
    expect(video.currentTime).toBe(120);
    press("PageDown");
    expect(video.currentTime).toBe(120);
    press("PageUp");
    expect(video.currentTime).toBe(0);
  });

  it("toggles captions off and back to the last shown track", () => {
    const selectSubtitle = vi.fn();
    const shown = [option("off", false), option("0", false), option("1", true)];
    const { rerender } = setup({ subtitleOptions: shown, selectSubtitle });
    press("c");
    expect(selectSubtitle).toHaveBeenLastCalledWith("off");

    const off = [option("off", true), option("0", false), option("1", false)];
    rerender(<Probe subtitleOptions={off} selectSubtitle={selectSubtitle} />);
    press("c");
    expect(selectSubtitle).toHaveBeenLastCalledWith("1");
  });

  it("cycles subtitle and audio tracks with S and A", () => {
    const selectSubtitle = vi.fn();
    const selectAudio = vi.fn();
    setup({
      subtitleOptions: [option("off", false), option("0", false), option("1", true)],
      audioOptions: [option("0", true), option("1", false)],
      selectSubtitle,
      selectAudio,
    });
    press("s");
    expect(selectSubtitle).toHaveBeenLastCalledWith("off");
    press("a");
    expect(selectAudio).toHaveBeenLastCalledWith("1");
  });

  it("calls the queue callbacks for Shift+N and Shift+P only", () => {
    const onNextInQueue = vi.fn();
    const onPreviousInQueue = vi.fn();
    setup({ onNextInQueue, onPreviousInQueue });
    expect(press("n").defaultPrevented).toBe(false);
    expect(onNextInQueue).not.toHaveBeenCalled();
    press("N", { shiftKey: true });
    press("P", { shiftKey: true });
    expect(onNextInQueue).toHaveBeenCalledOnce();
    expect(onPreviousInQueue).toHaveBeenCalledOnce();
  });

  it("steps the visual with V and Shift+V, never inside a text field (CORE-2814)", () => {
    const onNextVisual = vi.fn();
    const onPreviousVisual = vi.fn();
    setup({ onNextVisual, onPreviousVisual });
    expect(press("v").defaultPrevented).toBe(true);
    press("V", { shiftKey: true });
    expect(onNextVisual).toHaveBeenCalledOnce();
    expect(onPreviousVisual).toHaveBeenCalledOnce();

    screen.getByRole("textbox", { name: "Search" }).focus();
    expect(press("v").defaultPrevented).toBe(false);
    press("V", { shiftKey: true });
    expect(onNextVisual).toHaveBeenCalledOnce();
    expect(onPreviousVisual).toHaveBeenCalledOnce();
  });

  it("opens help on ? and never fires inside a text field", () => {
    const onHelp = vi.fn();
    const { video } = setup({ onHelp });
    expect(press("?", { shiftKey: true }).defaultPrevented).toBe(true);
    expect(onHelp).toHaveBeenCalledOnce();

    screen.getByRole("textbox", { name: "Search" }).focus();
    for (const key of ["l", "5", "?", ">", "c"]) {
      expect(press(key).defaultPrevented).toBe(false);
    }
    expect(video.currentTime).toBe(30);
    expect(video.playbackRate).toBe(1);
    expect(onHelp).toHaveBeenCalledOnce();
  });

  it("toggles play/pause on Space when focused on body, video, stage, or range/slider controls", () => {
    const togglePlay = vi.fn();
    const { video } = setup({ togglePlay });
    const stage = screen.getByTestId("stage");
    const range = screen.getByRole("slider", { name: "Scrubber" });
    const roleSlider = screen.getByRole("slider", { name: "Volume" });

    (document.body as HTMLElement).focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(true);
    expect(togglePlay).toHaveBeenCalledTimes(1);

    video.focus();
    expect(press("", { code: "Space" }).defaultPrevented).toBe(true);
    expect(togglePlay).toHaveBeenCalledTimes(2);

    stage.focus();
    expect(press(" ").defaultPrevented).toBe(true);
    expect(togglePlay).toHaveBeenCalledTimes(3);

    range.focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(true);
    expect(togglePlay).toHaveBeenCalledTimes(4);
    expect(press("ArrowRight").defaultPrevented).toBe(false);

    roleSlider.focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(true);
    expect(togglePlay).toHaveBeenCalledTimes(5);
    expect(press("ArrowUp").defaultPrevented).toBe(false);
  });

  it("routes chapter jumps, frame steps, and digit percentage jumps through seekTo callback when provided", () => {
    const seekTo = vi.fn();
    const markers: PlaybackMarker[] = [
      { startSeconds: 0, segmentKind: "chapter", title: "Opening" },
      { startSeconds: 120, segmentKind: "chapter", title: "Middle" },
    ];
    const { video } = setup(
      {
        markers,
        seekTo,
        streamTime: () => 50,
        streamDuration: () => 250,
      },
      { currentTime: 0, duration: 100, paused: true },
    );

    press("5");
    expect(seekTo).toHaveBeenLastCalledWith(125);
    expect(video.currentTime).toBe(0);

    press("PageDown");
    expect(seekTo).toHaveBeenLastCalledWith(120);

    press(".");
    expect(seekTo).toHaveBeenLastCalledWith(1 / 30);
    expect(video.currentTime).toBe(0);
  });

  it("keeps Space native on buttons, checkboxes, text inputs, textareas, selects, contenteditable, and open dialogs/menus", () => {
    const togglePlay = vi.fn();
    setup({ togglePlay });

    for (const control of [
      screen.getByRole("button", { name: "Play" }),
      screen.getByRole("checkbox", { name: "Captions" }),
      screen.getByRole("textbox", { name: "Search" }),
      screen.getByRole("textbox", { name: "Notes" }),
      screen.getByRole("combobox", { name: "Quality" }),
    ]) {
      control.focus();
      expect(press(" ", { code: "Space" }).defaultPrevented).toBe(false);
    }

    const editable = document.createElement("div");
    editable.setAttribute("contenteditable", "true");
    editable.tabIndex = 0;
    document.body.append(editable);
    editable.focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(false);
    editable.remove();

    const dialog = document.createElement("div");
    dialog.setAttribute("role", "dialog");
    dialog.setAttribute("aria-modal", "true");
    const dialogRange = document.createElement("input");
    dialogRange.type = "range";
    dialog.append(dialogRange);
    document.body.append(dialog);
    dialogRange.focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(false);
    (document.body as HTMLElement).focus();
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(false);
    dialog.remove();

    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    document.body.append(menu);
    expect(press(" ", { code: "Space" }).defaultPrevented).toBe(false);
    menu.remove();

    expect(togglePlay).not.toHaveBeenCalled();
  });
});

describe("a player that shares its page (CORE-4977)", () => {
  function Shared({ togglePlay }: { togglePlay: () => void }) {
    const within = useRef<HTMLDivElement | null>(null);
    return (
      <>
        <button type="button">Outside</button>
        <div ref={within}>
          <Probe togglePlay={togglePlay} within={within} />
        </div>
      </>
    );
  }

  it("answers keys pressed inside it only", () => {
    const togglePlay = vi.fn();
    render(<Shared togglePlay={togglePlay} />);
    fireEvent.keyDown(document.body, { key: "k" });
    fireEvent.keyDown(screen.getByText("Outside"), { key: "k" });
    expect(togglePlay).not.toHaveBeenCalled();
    fireEvent.keyDown(screen.getByTestId("stage"), { key: "k" });
    expect(togglePlay).toHaveBeenCalledTimes(1);
  });

  it("answers every key while it fills the screen", () => {
    const togglePlay = vi.fn();
    render(<Shared togglePlay={togglePlay} />);
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      value: screen.getByTestId("stage"),
    });
    try {
      fireEvent.keyDown(document.body, { key: "k" });
      expect(togglePlay).toHaveBeenCalledTimes(1);
    } finally {
      Reflect.deleteProperty(document, "fullscreenElement");
    }
  });
});

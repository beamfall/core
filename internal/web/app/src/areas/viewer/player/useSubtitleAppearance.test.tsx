import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SUBTITLE_APPEARANCE_DEFAULTS, type SubtitleAppearance } from "../lib/subtitleAppearance";
import {
  adaptiveSubtitleBasePx,
  cueLinePercent,
  placeCue,
  subtitleEdgeShadow,
  subtitleStageVars,
  useSubtitleAppearance,
} from "./useSubtitleAppearance";

function fakeCue(): TextTrackCue {
  return { line: "auto", snapToLines: true, lineAlign: "start" } as unknown as TextTrackCue;
}

function fakeTrack(cues: TextTrackCue[]) {
  const listeners = new Set<EventListener>();
  const track = {
    cues,
    activeCues: [] as TextTrackCue[],
    addEventListener: (_: string, fn: EventListener) => listeners.add(fn),
    removeEventListener: (_: string, fn: EventListener) => listeners.delete(fn),
    fire() {
      for (const fn of listeners) fn({ target: track } as unknown as Event);
    },
    listeners,
  };
  return track;
}

const look = (patch: Partial<SubtitleAppearance>): SubtitleAppearance => ({
  ...SUBTITLE_APPEARANCE_DEFAULTS,
  ...patch,
});

describe("subtitle appearance styling (CORE-1681)", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("computes screen-adaptive base font sizes across display sizes and aspect ratios", () => {
    expect(adaptiveSubtitleBasePx(0, 0)).toBe(16);
    expect(adaptiveSubtitleBasePx(-100, 720)).toBe(16);
    expect(adaptiveSubtitleBasePx(360, 202)).toBe(16); // small / docked
    expect(adaptiveSubtitleBasePx(1280, 720)).toBe(34.6); // 720p
    expect(adaptiveSubtitleBasePx(1920, 1080)).toBe(51.8); // 1080p fullscreen
    expect(adaptiveSubtitleBasePx(3840, 2160)).toBe(68); // 4K fullscreen
    expect(adaptiveSubtitleBasePx(3440, 1440)).toBe(68); // ultrawide 21:9
    expect(adaptiveSubtitleBasePx(390, 844)).toBe(16); // portrait mobile
  });

  it("maps colour, opacity, font and size to stage custom properties", () => {
    const vars = subtitleStageVars(look({ color: "#ffff00", opacity: "0.75", size: "1.25" }));
    expect(vars["--bf-subtitle-color"]).toBe("rgb(255 255 0 / 0.75)");
    expect(vars["--bf-subtitle-size-scale"]).toBe("1.25");
    expect(vars["--bf-subtitle-edge"]).toBe("none");
    expect(subtitleStageVars(look({ font: "mono" }))["--bf-subtitle-font"]).toContain("monospace");
  });

  it("draws the edge in black, or white behind black text", () => {
    expect(subtitleEdgeShadow(look({ edge: "drop-shadow" }))).toBe(
      "0.06em 0.06em 0.18em rgb(0 0 0 / 1)",
    );
    expect(subtitleEdgeShadow(look({ edge: "raised", color: "#000000" }))).toBe(
      "0.06em 0.06em 0 rgb(255 255 255 / 1)",
    );
    expect(subtitleEdgeShadow(look({ edge: "outline" })).split(", ")).toHaveLength(4);
  });

  it("pins a cue's bottom edge and restores the authored line for auto", () => {
    const cue = fakeCue() as unknown as VTTCue;
    placeCue(cue, "auto");
    expect(cue.snapToLines).toBe(true);
    placeCue(cue, "25");
    expect([cue.line, cue.snapToLines, cue.lineAlign]).toEqual([75, false, "end"]);
    placeCue(cue, "80");
    expect(cue.line).toBe(20);
    placeCue(cue, "auto");
    expect([cue.line, cue.snapToLines, cue.lineAlign]).toEqual(["auto", true, "start"]);
  });

  it("raises the cue by its estimated height where lineAlign is unsupported", () => {
    // 640x360 at size 1: adaptive base is 17.3px; on a 1.3 line-height that is ~6.247% of the height.
    const expectedLinePct = ((17.3 * 1.3) / 360) * 100;
    expect(cueLinePercent(640, 360, "1")).toBeCloseTo(expectedLinePct);
    expect(cueLinePercent(0, 0, "1")).toBe(0);
    const cue = { ...fakeCue(), text: "first line\nsecond line" } as unknown as VTTCue;
    placeCue(cue, "50", expectedLinePct);
    expect(cue.line).toBeCloseTo(50 - 2 * expectedLinePct);
    expect(cue.snapToLines).toBe(false);
    placeCue(cue, "10", 50);
    expect(cue.line).toBe(0);
  });

  it("applies the look to the stage and places loaded and newly active cues", () => {
    const stage = document.createElement("div");
    stage.classList.add("bf-subtitle-bg-dark");
    const loaded = fakeCue() as unknown as VTTCue;
    const late = fakeCue() as unknown as VTTCue;
    const track = fakeTrack([loaded]);
    const video = { textTracks: [track] } as unknown as HTMLVideoElement;
    const { rerender, unmount } = renderHook(
      (appearance: SubtitleAppearance) =>
        useSubtitleAppearance({
          stageRef: { current: stage },
          videoRef: { current: video },
          tracksVersion: 1,
          appearance,
        }),
      { initialProps: look({ background: "solid", color: "#00ffff", position: "50" }) },
    );

    expect(stage.classList.contains("bf-subtitle-bg-solid")).toBe(true);
    expect(stage.classList.contains("bf-subtitle-bg-dark")).toBe(false);
    expect(stage.style.getPropertyValue("--bf-subtitle-color")).toBe("rgb(0 255 255 / 1)");
    expect(loaded.line).toBe(50);

    track.cues.push(late);
    track.activeCues = [late];
    track.fire();
    expect(late.line).toBe(50);

    rerender(look({ position: "auto" }));
    expect(loaded.line).toBe("auto");
    expect(late.line).toBe("auto");

    unmount();
    expect(track.listeners.size).toBe(0);
  });

  it("sets --bf-subtitle-base-size on the stage and updates on ResizeObserver changes", () => {
    let observerCb: (() => void) | undefined;
    const observed: Element[] = [];
    const disconnected = vi.fn();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          observerCb = cb;
        }
        observe(el: Element) {
          observed.push(el);
        }
        disconnect() {
          disconnected();
        }
      },
    );

    const stage = document.createElement("div");
    let width = 1280;
    let height = 720;
    const video = {
      textTracks: [],
      get clientWidth() {
        return width;
      },
      get clientHeight() {
        return height;
      },
    } as unknown as HTMLVideoElement;

    const { unmount } = renderHook(() =>
      useSubtitleAppearance({
        stageRef: { current: stage },
        videoRef: { current: video },
        tracksVersion: 0,
        appearance: SUBTITLE_APPEARANCE_DEFAULTS,
      }),
    );

    expect(observed).toEqual([video as unknown as Element]);
    expect(stage.style.getPropertyValue("--bf-subtitle-base-size")).toBe("34.6px");

    act(() => {
      width = 1920;
      height = 1080;
      observerCb?.();
    });
    expect(stage.style.getPropertyValue("--bf-subtitle-base-size")).toBe("51.8px");

    act(() => {
      width = 360;
      height = 202;
      observerCb?.();
    });
    expect(stage.style.getPropertyValue("--bf-subtitle-base-size")).toBe("16px");

    unmount();
    expect(disconnected).toHaveBeenCalledTimes(1);
  });

  it("falls back to stage dimensions and window resize when ResizeObserver is absent", () => {
    vi.stubGlobal("ResizeObserver", undefined);
    // Simulate Chromium (VTTCue exists without lineAlign on its prototype).
    class ChromiumVTTCue {}
    vi.stubGlobal("VTTCue", ChromiumVTTCue);

    const stage = document.createElement("div");
    let stageWidth = 1280;
    let stageHeight = 720;
    Object.defineProperty(stage, "clientWidth", { get: () => stageWidth, configurable: true });
    Object.defineProperty(stage, "clientHeight", { get: () => stageHeight, configurable: true });

    const cue = { ...fakeCue(), text: "single line" } as unknown as VTTCue;
    const track = fakeTrack([cue]);
    const video = {
      textTracks: [track],
      clientWidth: 0,
      clientHeight: 0,
    } as unknown as HTMLVideoElement;

    const { unmount } = renderHook(() =>
      useSubtitleAppearance({
        stageRef: { current: stage },
        videoRef: { current: video },
        tracksVersion: 1,
        appearance: look({ position: "10", size: "1" }),
      }),
    );

    expect(stage.style.getPropertyValue("--bf-subtitle-base-size")).toBe("34.6px");
    expect(cue.line).toBeCloseTo(90 - cueLinePercent(1280, 720, "1"));

    act(() => {
      stageWidth = 1920;
      stageHeight = 1080;
      window.dispatchEvent(new Event("resize"));
    });

    expect(stage.style.getPropertyValue("--bf-subtitle-base-size")).toBe("51.8px");
    expect(cue.line).toBeCloseTo(90 - cueLinePercent(1920, 1080, "1"));

    unmount();
  });
});

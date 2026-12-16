import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";

import { VisualControls } from "../VisualControls";
import { VisualSettings } from "../VisualSettings";
import {
  getVisualChoice,
  resetVisualChoiceForTest,
  setListeningMode,
  setShownVisual,
  setVisualChoice,
  stepVisual,
  useVisualChoice,
} from "./visualChoice";
import {
  getVisualPrefs,
  ROTATE_EVERY,
  resetVisualPrefsForTest,
  rotateSeconds,
  rotatesPerTrack,
  SWITCH_STYLES,
  setVisualPrefs,
  switchStyleIndex,
} from "./visualPrefs";
import {
  nextInRotation,
  ROTATE_SECONDS,
  steppedVisual,
  VISUALS,
  visualById,
  visualFor,
} from "./visuals";

const KEY = "beamfall.visualChoice";

describe("visual choice and rotation (CORE-2368)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    resetVisualChoiceForTest();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("offers only the curated list and reserves Cover Drift for Ambient", () => {
    expect(VISUALS.map((v) => v.id)).toEqual([
      "waveform",
      "ribbons",
      "filament",
      "drift",
      "spectrum",
      "seismograph",
      "photo-veil",
    ]);
    expect(visualById("cover-drift")?.imageInput).toBe(true);
    expect(visualById("drift")?.imageInput).toBe(true);
    expect(new Set(VISUALS.map((v) => v.id)).size).toBe(VISUALS.length);
    expect(VISUALS.some((v) => v.calm)).toBe(true);
  });

  it("defaults to Artwork and keeps a choice in this browser", () => {
    expect(getVisualChoice()).toBe("off");
    const id = VISUALS[3].id;
    setVisualChoice(id);
    expect(window.localStorage.getItem(KEY)).toBe(id);
    resetVisualChoiceForTest();
    expect(getVisualChoice()).toBe(id);
    setVisualChoice("album");
    expect(window.localStorage.getItem(KEY)).toBe("album");
    setVisualChoice("rotate");
    expect(window.localStorage.getItem(KEY)).toBe("rotate");
  });

  it("reads an unknown stored visual as Artwork", () => {
    window.localStorage.setItem(KEY, "not-a-visual");
    expect(getVisualChoice()).toBe("off");
  });

  it("re-renders hook users when the choice changes", () => {
    const { result } = renderHook(() => useVisualChoice());
    act(() => setVisualChoice("album"));
    expect(result.current).toBe("album");
  });

  it("rotates to a different visual, and only calm ones under reduced motion", () => {
    for (let i = 0; i < 20; i++) {
      const r = i / 20;
      expect(visualFor(String(i)).imageInput).toBe(false);
      expect(nextInRotation(null, false, () => r).imageInput).toBe(false);
      expect(nextInRotation(VISUALS[0].id, false, () => r).id).not.toBe(VISUALS[0].id);
      const calm = nextInRotation(null, true, () => r);
      expect(visualById(calm.id)?.calm).toBe(true);
    }
    expect(nextInRotation(null, false, () => 0.999999).imageInput).toBe(false);
  });

  it("shows three modes and only exposes the shortlist in Visualizer", () => {
    vi.stubGlobal("WebGL2RenderingContext", class {});
    vi.stubGlobal("AudioContext", class {});
    vi.stubGlobal("ResizeObserver", class {});
    render(
      <I18nProvider initialLocale="en">
        <VisualSettings />
      </I18nProvider>,
    );
    const mode = screen.getByRole("combobox", { name: "Listening mode" });
    expect(Array.from(mode.querySelectorAll("option"), (o) => o.textContent)).toEqual([
      "Artwork",
      "Ambient",
      "Visualizer",
    ]);
    expect(screen.queryByRole("combobox", { name: "Visualizer" })).toBeNull();
    fireEvent.change(mode, { target: { value: "ambient" } });
    expect(getVisualChoice()).toBe("cover-drift");
    expect(screen.queryByRole("combobox", { name: "Transition" })).toBeNull();
    fireEvent.change(mode, { target: { value: "visualizer" } });
    const select = screen.getByRole("combobox", { name: "Visualizer" });
    expect(Array.from(select.querySelectorAll("option"), (o) => o.value)).toEqual([
      "rotate",
      "album",
      ...VISUALS.map((v) => v.id),
    ]);
  });

  it("renders nothing where the browser cannot draw a visual", () => {
    vi.stubGlobal("WebGL2RenderingContext", undefined);
    const { container } = render(
      <I18nProvider initialLocale="en">
        <VisualSettings />
      </I18nProvider>,
    );
    expect(container.querySelector("select")).toBeNull();
  });
});

describe("visualizer off and stepping (CORE-2814)", () => {
  const calm = VISUALS.filter((v) => v.calm);
  const last = VISUALS[VISUALS.length - 1];

  beforeEach(() => {
    window.localStorage.clear();
    resetVisualChoiceForTest();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("restores the previous visual choice and persists Artwork on reload", () => {
    setVisualChoice("album");
    setListeningMode("ambient");
    setListeningMode("visualizer");
    expect(getVisualChoice()).toBe("album");
    setListeningMode("artwork");
    resetVisualChoiceForTest();
    expect(getVisualChoice()).toBe("off");
    setListeningMode("visualizer");
    expect(getVisualChoice()).toBe("waveform");
  });

  it.each(["rotate", "album"])("restores the last %s effect when stepping from Ambient", (mode) => {
    setVisualChoice(mode);
    setShownVisual("ribbons");
    setListeningMode("ambient");
    setShownVisual("cover-drift");
    stepVisual(1, false);
    expect(getVisualChoice()).toBe("ribbons");
  });

  it("steps through the catalog in order and wraps at both ends", () => {
    expect(steppedVisual(VISUALS[0].id, 1, false).id).toBe(VISUALS[1].id);
    expect(steppedVisual(VISUALS[1].id, -1, false).id).toBe(VISUALS[0].id);
    expect(steppedVisual(last.id, 1, false).id).toBe(VISUALS[0].id);
    expect(steppedVisual(VISUALS[0].id, -1, false).id).toBe(last.id);
    expect(steppedVisual(null, 1, false).id).toBe(VISUALS[0].id);
    expect(steppedVisual(null, -1, false).id).toBe(last.id);
  });

  it("steps only between calm visuals under reduced motion", () => {
    expect(calm.length).toBeGreaterThan(1);
    expect(steppedVisual(calm[0].id, 1, true).id).toBe(calm[1].id);
    expect(steppedVisual(calm[0].id, -1, true).id).toBe(calm[calm.length - 1].id);
    const busy = VISUALS.find((v) => !v.calm);
    expect(busy).toBeDefined();
    expect(steppedVisual(busy?.id ?? null, 1, true).calm).toBe(true);
  });

  it("pins the visual next to the one on screen, whatever the choice", () => {
    setVisualChoice("rotate");
    setShownVisual(VISUALS[2].id);
    stepVisual(1, false);
    expect(getVisualChoice()).toBe(VISUALS[3].id);
    stepVisual(-1, false);
    expect(getVisualChoice()).toBe(VISUALS[2].id);
    setListeningMode("artwork");
    stepVisual(1, false);
    expect(getVisualChoice()).toBe(VISUALS[2].id);
  });

  it("changes modes and steps from the transport", () => {
    vi.stubGlobal("WebGL2RenderingContext", class {});
    vi.stubGlobal("AudioContext", class {});
    vi.stubGlobal("ResizeObserver", class {});
    render(
      <I18nProvider initialLocale="en">
        <VisualControls />
      </I18nProvider>,
    );
    const mode = screen.getByRole("combobox", { name: "Listening mode" });
    expect(screen.queryByRole("button", { name: "Next visual" })).toBeNull();
    fireEvent.change(mode, { target: { value: "visualizer" } });
    fireEvent.click(screen.getByRole("button", { name: "Next visual" }));
    expect(getVisualChoice()).toBe("ribbons");
    fireEvent.click(screen.getByRole("button", { name: "Previous visual" }));
    expect(getVisualChoice()).toBe("waveform");
    fireEvent.change(mode, { target: { value: "artwork" } });
    expect(getVisualChoice()).toBe("off");
  });

  it("renders no transport control where the browser cannot draw a visual", () => {
    vi.stubGlobal("WebGL2RenderingContext", undefined);
    const { container } = render(
      <I18nProvider initialLocale="en">
        <VisualControls />
      </I18nProvider>,
    );
    expect(container.firstChild).toBeNull();
  });
});

describe("visual rotation and switch settings (CORE-2234)", () => {
  const PREFS_KEY = "beamfall.visualPrefs";
  const DEFAULTS = { rotate: "auto", style: "lumaKey", seconds: 1.2 };
  beforeEach(() => {
    window.localStorage.clear();
    resetVisualChoiceForTest();
    resetVisualPrefsForTest();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("defaults to the rotation and Luma Key switch from before, and keeps a change", () => {
    expect(getVisualPrefs()).toEqual(DEFAULTS);
    setVisualPrefs({ rotate: "5", style: "melt", seconds: 2 });
    resetVisualPrefsForTest();
    expect(getVisualPrefs()).toEqual({ rotate: "5", style: "melt", seconds: 2 });
    setVisualPrefs(DEFAULTS as Parameters<typeof setVisualPrefs>[0]);
    expect(window.localStorage.getItem(PREFS_KEY)).toBeNull();
  });

  it("reads an invalid field, or an unreadable store, as the default", () => {
    window.localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({ rotate: "7", style: "beatIris", seconds: 9 }),
    );
    expect(getVisualPrefs()).toEqual({ ...DEFAULTS, style: "beatIris" });
    resetVisualPrefsForTest();
    window.localStorage.setItem(PREFS_KEY, "{");
    expect(getVisualPrefs()).toEqual(DEFAULTS);
  });

  it("times a rotation and maps each style to its Oscillux index", () => {
    expect(rotateSeconds("auto")).toBe(ROTATE_SECONDS);
    expect(rotateSeconds("track")).toBe(Number.POSITIVE_INFINITY);
    expect(rotateSeconds("5")).toBe(300);
    expect(ROTATE_EVERY.filter(rotatesPerTrack)).toEqual(["auto", "track"]);
    expect(SWITCH_STYLES.map(switchStyleIndex)).toEqual([0, 1, 2, 3, 4]);
  });

  it("offers the rotation row for a rotation and the transition rows while a visual shows", () => {
    vi.stubGlobal("WebGL2RenderingContext", class {});
    vi.stubGlobal("AudioContext", class {});
    vi.stubGlobal("ResizeObserver", class {});
    render(
      <I18nProvider initialLocale="en">
        <VisualSettings />
      </I18nProvider>,
    );
    act(() => setVisualChoice("rotate"));
    const rotate = screen.getByRole("combobox", { name: "Change visual" });
    expect(Array.from(rotate.querySelectorAll("option"), (o) => o.textContent)).toEqual([
      "Every track and 40 s",
      "Every track",
      "Every 2 minutes",
      "Every 5 minutes",
      "Every 10 minutes",
    ]);
    fireEvent.change(rotate, { target: { value: "10" } });
    fireEvent.change(screen.getByRole("combobox", { name: "Transition" }), {
      target: { value: "photoKey" },
    });
    fireEvent.change(screen.getByRole("combobox", { name: "Transition length" }), {
      target: { value: "2.5" },
    });
    expect(getVisualPrefs()).toEqual({ rotate: "10", style: "photoKey", seconds: 2.5 });

    act(() => setVisualChoice("album"));
    expect(screen.queryByRole("combobox", { name: "Change visual" })).toBeNull();
    expect(screen.getByRole("combobox", { name: "Transition" })).toBeTruthy();
    act(() => setVisualChoice("off"));
    expect(screen.queryByRole("combobox", { name: "Transition" })).toBeNull();
  });
});

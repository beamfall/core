import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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
  chosenVisual,
  nextInRotation,
  offeredVisuals,
  ROTATE_SECONDS,
  steppedVisual,
  VISUALS,
  visualById,
  visualFor,
} from "./visuals";

const KEY = "beamfall.visualChoice";

// The offered list depends on the date, so every test runs on a fixed local day.
const onDay = (year: number, month: number, day: number, hour = 12, minute = 0, second = 0) =>
  vi.setSystemTime(new Date(year, month - 1, day, hour, minute, second));
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  onDay(2026, 12, 23);
});
afterEach(() => {
  vi.useRealTimers();
});

describe("the festive fire's season (CORE-5030)", () => {
  const FESTIVE = "fireplace-festive";
  const offered = () => offeredVisuals().map((v) => v.id);

  beforeEach(() => {
    window.localStorage.clear();
    resetVisualChoiceForTest();
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it.each([
    ["the last second of November", [2026, 11, 30, 23, 59, 59], false],
    ["the start of December 1", [2026, 12, 1, 0, 0, 0], true],
    ["New Year's Eve", [2026, 12, 31, 23, 59, 59], true],
    ["New Year's Day", [2027, 1, 1, 0, 0, 0], true],
    ["the last second of January 6", [2027, 1, 6, 23, 59, 59], true],
    ["the start of January 7", [2027, 1, 7, 0, 0, 0], false],
    ["July", [2027, 7, 1, 12, 0, 0], false],
  ] as const)("on %s", (_, [y, mo, d, h, mi, s], festive) => {
    onDay(y, mo, d, h, mi, s);
    const all = VISUALS.map((v) => v.id);
    expect(offered()).toEqual(festive ? all : all.filter((id) => id !== FESTIVE));
    expect(offered()).toContain("fireplace");
  });

  it("stays out of rotation, albums and stepping out of season, and moves no other album", () => {
    const keys = Array.from({ length: 200 }, (_, i) => `album-${i}`);
    const inDecember = keys.map((key) => visualFor(key).id);
    const picks = () =>
      Array.from({ length: 50 }, (_, i) => nextInRotation(null, false, () => i / 50).id);
    expect(inDecember).toContain(FESTIVE);
    expect(picks()).toContain(FESTIVE);
    expect(steppedVisual("fireplace", 1, false).id).toBe(FESTIVE);

    onDay(2027, 1, 7);
    expect(keys.map((key) => visualFor(key).id)).toEqual(
      inDecember.map((id) => (id === FESTIVE ? "fireplace" : id)),
    );
    expect(picks()).not.toContain(FESTIVE);
    expect(steppedVisual("fireplace", 1, false).id).toBe("photo-veil");
    expect(steppedVisual("photo-veil", -1, false).id).toBe("fireplace");
  });

  it("shows a saved festive choice as Fireplace until the next season", () => {
    vi.stubGlobal("WebGL2RenderingContext", class {});
    vi.stubGlobal("AudioContext", class {});
    vi.stubGlobal("ResizeObserver", class {});
    setVisualChoice(FESTIVE);
    expect(getVisualChoice()).toBe(FESTIVE);
    // A page left open over the end of the season, then a reload.
    onDay(2027, 1, 7);
    expect(getVisualChoice()).toBe("fireplace");
    resetVisualChoiceForTest();
    expect(getVisualChoice()).toBe("fireplace");
    expect(chosenVisual(FESTIVE, "k", false).id).toBe("fireplace");
    render(
      <I18nProvider initialLocale="en">
        <VisualSettings />
      </I18nProvider>,
    );
    const select = screen.getByRole<HTMLSelectElement>("combobox", { name: "Visualizer" });
    expect(select.value).toBe("fireplace");
    expect(Array.from(select.options, (o) => o.value)).not.toContain(FESTIVE);
    onDay(2027, 12, 1);
    expect(getVisualChoice()).toBe(FESTIVE);
  });

  it.each([
    ["choosing Visualizer again", () => setListeningMode("visualizer")],
    ["stepping", () => stepVisual(1, false)],
  ])("keeps a saved festive choice through a change of mode and %s", (_, back) => {
    setVisualChoice(FESTIVE);
    onDay(2027, 1, 7);
    setListeningMode("artwork");
    back();
    expect(getVisualChoice()).toBe("fireplace");
    expect(window.localStorage.getItem(KEY)).toBe(FESTIVE);
  });

  it("steps from the fire's place when the season ends while it shows", () => {
    setVisualChoice("rotate");
    setShownVisual(FESTIVE);
    onDay(2027, 1, 7);
    stepVisual(1, false);
    expect(getVisualChoice()).toBe("photo-veil");
  });
});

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
      "fireplace",
      "fireplace-festive",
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

  it("offers all three modes directly and keeps the last visual through keyboard mode changes", async () => {
    const user = userEvent.setup();
    vi.stubGlobal("WebGL2RenderingContext", class {});
    vi.stubGlobal("AudioContext", class {});
    vi.stubGlobal("ResizeObserver", class {});
    render(
      <I18nProvider initialLocale="en">
        <VisualControls />
      </I18nProvider>,
    );
    const modes = screen.getByRole("group", { name: "Listening mode" });
    const selected = (name: string) => screen.getByRole("button", { name, pressed: true });
    expect(modes.contains(selected("Artwork"))).toBe(true);
    expect(screen.queryByRole("button", { name: "Next visual" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Ambient" }));
    expect(getVisualChoice()).toBe("cover-drift");
    expect(document.activeElement).toBe(selected("Ambient"));
    await user.keyboard("{Tab}{Enter}");
    expect(document.activeElement).toBe(selected("Visualizer"));
    fireEvent.click(screen.getByRole("button", { name: "Next visual" }));
    expect(getVisualChoice()).toBe("ribbons");
    fireEvent.click(screen.getByRole("button", { name: "Previous visual" }));
    expect(getVisualChoice()).toBe("waveform");
    await user.click(screen.getByRole("button", { name: "Artwork" }));
    expect(getVisualChoice()).toBe("off");
    expect(screen.queryByRole("button", { name: "Next visual" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Visualizer" }));
    expect(getVisualChoice()).toBe("waveform");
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

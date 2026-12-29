import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { VisualSettings } from "../VisualSettings";
import { takeUpcoming } from "./Visualizer";
import { getVisualChoice, setVisualChoice } from "./visualChoice";
import { getVisualPrefs, setVisualPrefs } from "./visualPrefs";
import { bindVisualProfile, deviceOnly, putVisual, setDeviceOnly } from "./visualProfile";
import {
  allAutomatic,
  inRotation,
  nextInRotation,
  toggleRotation,
  visualById,
  visualFor,
  visualParameters,
} from "./visuals";

afterEach(() => {
  cleanup();
  bindVisualProfile("", []);
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("round trips settings via profile preferences and keeps an independent local copy", () => {
  const writes = new Map<string, string>();
  bindVisualProfile("A", [], (entries) => {
    for (const p of entries) writes.set(p.key, p.value);
  });
  setVisualChoice("rotate");
  setVisualPrefs({ rotate: "track", seconds: 2 });
  putVisual("rotation", '["disco-floor"]');
  putVisual("params.disco-floor", '{"glow":0.25}');
  const prefs = Array.from(writes, ([key, value]) => ({ key, value }));
  bindVisualProfile("B", []);
  expect(getVisualChoice()).toBe("off");
  expect(inRotation("disco-floor")).toBe(false);
  const save = vi.fn();
  bindVisualProfile("A", prefs, save);
  expect(getVisualChoice()).toBe("rotate");
  expect(getVisualPrefs().rotate).toBe("track");
  expect(visualFor("abc").id).toBe("disco-floor");
  expect(nextInRotation("disco-floor", false).id).toBe("disco-floor");
  expect(visualParameters(visualFor("abc"))[0]).toBe(0.25);
  setDeviceOnly(true);
  setVisualChoice("waveform");
  setVisualPrefs({ seconds: 1.2 });
  expect(save).not.toHaveBeenCalled();
  bindVisualProfile("B", []);
  expect(deviceOnly()).toBe(false);
  bindVisualProfile("A", prefs);
  expect(deviceOnly()).toBe(true);
  expect(getVisualChoice()).toBe("waveform");
  setDeviceOnly(false);
  expect(getVisualChoice()).toBe("rotate");
  expect(getVisualPrefs().seconds).toBe(2);
});
it("skips an excluded prepared effect, respects motion and artwork constraints, and validates tuning", () => {
  bindVisualProfile("example", []);
  putVisual("rotation", '["spectrum","photo-veil","unknown"]');
  expect(visualFor("key", true).calm).toBe(true);
  expect(nextInRotation(null, false).id).toBe("spectrum");
  expect(
    takeUpcoming(
      { rotating: true, played: 0, at: 10, upcoming: visualById("waveform") ?? null },
      null,
      false,
    ).id,
  ).toBe("spectrum");
  const v = visualFor("key");
  putVisual("params.spectrum", '{"perspective":-12,"reflection":"bad"}');
  expect(visualParameters(v)).toEqual(v.params);
  toggleRotation("spectrum");
  expect(inRotation("spectrum")).toBe(true);
  expect(allAutomatic().every((v) => !v.imageInput)).toBe(true);
});
it("selects and tunes a release effect through the settings panel", () => {
  vi.stubGlobal("WebGL2RenderingContext", class {});
  vi.stubGlobal("AudioContext", class {});
  vi.stubGlobal("ResizeObserver", class {});
  const save = vi.fn();
  bindVisualProfile("example", [{ key: "visuals.v1.choice", value: "rotate" }], save);
  render(
    <I18nProvider initialLocale="en">
      <VisualSettings />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByText(/In rotation/));
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "disco" } });
  fireEvent.click(screen.getByRole("switch", { name: /Disco Floor/i }));
  expect(inRotation("disco-floor")).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: /Disco Floor/i }));
  fireEvent.click(screen.getByText(/Adjust ·/));
  fireEvent.change(screen.getByRole("slider", { name: "Glow" }), { target: { value: "0.32" } });
  expect(getVisualChoice()).toBe("disco-floor");
  expect(visualParameters(visualById("disco-floor") ?? visualFor("fallback"))[0]).toBe(0.32);
  expect(save).toHaveBeenCalledWith([
    expect.objectContaining({ key: "visuals.v1.params.disco-floor" }),
  ]);
});

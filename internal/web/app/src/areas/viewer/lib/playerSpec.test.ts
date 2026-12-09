import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import {
  compiledPreset,
  normalizePlayerSpec,
  type PlayerSpecFacts,
  type PlayerSpecRender,
  playerSpecFor,
  renderPlayerSpec,
} from "./playerSpec";

// ADR-0246 §6: the web viewer renders a resolved Player Spec exactly as the
// reference renderer does. Every shared vector must pass unchanged.

const APP_ROOT = process.cwd();
const CONTRACT = resolve(APP_ROOT, "../../../contracts/player-spec/v1");
const VENDORED = resolve(APP_ROOT, "src/areas/viewer/lib/playerSpecPresets.json");

interface RenderVector {
  name: string;
  clientFacts: PlayerSpecFacts;
  spec: unknown;
  expect: PlayerSpecRender;
}

const vectors: RenderVector[] = JSON.parse(
  readFileSync(resolve(CONTRACT, "vectors-render.json"), "utf8"),
).vectors;

const facts: PlayerSpecFacts = {
  hasVideo: false,
  hasChapters: false,
  hasItems: false,
  hasLyrics: false,
  hasMultipleAudio: false,
  hasSubtitles: false,
  hasAudioDescription: false,
  hasMultipleVersions: false,
  hasNextItem: true,
  reduceMotion: false,
  seekable: true,
};

describe("Player Spec render vectors", () => {
  it("covers every vector", () => {
    expect(vectors.length).toBeGreaterThanOrEqual(9);
  });

  for (const vector of vectors) {
    it(vector.name, () => {
      const spec = normalizePlayerSpec(vector.spec, compiledPreset("audio-track"));
      expect(renderPlayerSpec(spec, vector.clientFacts)).toEqual(vector.expect);
    });
  }
});

describe("compiled presets", () => {
  it("are a byte-identical copy of contracts/player-spec/v1/presets.json", () => {
    expect(readFileSync(VENDORED, "utf8")).toBe(
      readFileSync(resolve(CONTRACT, "presets.json"), "utf8"),
    );
  });

  it("render with no playerSpec: the stream-shape preset", () => {
    expect(playerSpecFor(undefined, true).skip).toEqual({ back: 10, forward: 10 });
    const audio = renderPlayerSpec(playerSpecFor(null, false), facts);
    expect(audio.chromeHidden.left).toEqual({ action: "scrub-backward" });
    expect(audio.primary.map((c) => c.control)).toEqual([
      "previous-item",
      "play-pause",
      "next-item",
    ]);
  });
});

describe("normalizePlayerSpec (§3.4)", () => {
  const longForm = compiledPreset("audio-long-form");

  it("keeps the new vocabulary: skip-interval-scrubber and vertical queue", () => {
    const spec = normalizePlayerSpec(
      { ...longForm, inputs: { ...longForm.inputs, horizontal: "skip-interval-scrubber" } },
      compiledPreset("audio-track"),
    );
    const model = renderPlayerSpec(spec, facts);
    expect(model.scrubberFocused).toEqual({
      left: { action: "skip-back", seconds: 15 },
      right: { action: "skip-forward", seconds: 30 },
    });
    expect(model.chromeHidden.down).toEqual({ action: "open-queue" });
  });

  it("gives an unknown scalar the compiled preset's value", () => {
    const preset = compiledPreset("audio-track");
    const spec = normalizePlayerSpec(
      {
        ...longForm,
        stage: "hologram",
        inputs: {
          horizontal: "warp",
          nextPrevious: "chapter",
          vertical: "sideways",
          systemSkip: 7,
        },
        skip: { back: -5, forward: "30" },
      },
      preset,
    );
    expect(spec.stage).toBe(preset.stage);
    expect(spec.inputs).toEqual({ ...preset.inputs, nextPrevious: "chapter" });
    expect(spec.skip).toEqual(preset.skip);
  });

  it("skips unknown list entries and keeps plugin actions", () => {
    const spec = normalizePlayerSpec(
      {
        ...longForm,
        transport: {
          primary: ["skip-back", "teleport", "play-pause"],
          secondary: ["action:rate", 4],
        },
        sheet: {
          tabs: [{ tab: "info" }, { tab: "gossip" }, { tab: "chapters", when: "full-moon" }],
        },
        more: ["share", "summon", "action:refresh"],
      },
      compiledPreset("audio-track"),
    );
    expect(spec.transport).toEqual({
      primary: ["skip-back", "play-pause"],
      secondary: ["action:rate"],
    });
    expect(spec.sheet.tabs).toEqual([{ tab: "info" }]);
    expect(spec.more).toEqual(["share", "action:refresh"]);
  });

  it("takes the preset for a field that is missing or malformed", () => {
    const preset = compiledPreset("video");
    expect(normalizePlayerSpec({ schemaVersion: 2 }, preset)).toMatchObject({
      stage: preset.stage,
      transport: preset.transport,
      skip: preset.skip,
      inputs: preset.inputs,
      sheet: preset.sheet,
      more: preset.more,
    });
  });
});

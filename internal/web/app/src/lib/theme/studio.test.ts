import { describe, expect, it } from "vitest";
import { isThemeRejection } from "./resolver";
import {
  clampName,
  isEditable,
  MOODS,
  newThemeDocument,
  parseThemeDocument,
  resolveDraft,
  STUDIO_KNOBS,
  serializeThemeDocument,
  serverLayers,
  THEME_NAME_LIMIT,
  withKnob,
  withMood,
  withName,
  withSeedColor,
} from "./studio";
import { THEME_DEFAULT_ACCENT } from "./theme.generated";

describe("Theme Studio model (CORE-1185)", () => {
  it("starts a theme the resolver accepts", () => {
    const doc = newThemeDocument("Evening");
    expect(doc.seeds).toEqual({ accent: THEME_DEFAULT_ACCENT, mood: "balanced" });
    expect(isThemeRejection(resolveDraft([], doc))).toBe(false);
  });

  it("offers only values the resolver accepts, so the closed lists stay in step", () => {
    for (const [knob, values] of STUDIO_KNOBS) {
      for (const value of values) {
        const result = resolveDraft([], withKnob(newThemeDocument("K"), knob, value));
        expect(isThemeRejection(result), `${knob}=${value}`).toBe(false);
      }
      const rejected = resolveDraft([], withKnob(newThemeDocument("K"), knob, "free-form"));
      expect(isThemeRejection(rejected), `${knob} rejects other values`).toBe(true);
    }
    for (const mood of MOODS) {
      expect(isThemeRejection(resolveDraft([], withMood(newThemeDocument("M"), mood)))).toBe(false);
    }
  });

  it("edits seeds and keeps what the Studio does not edit", () => {
    const authored = parseThemeDocument(
      JSON.stringify({
        schema_version: 3,
        name: "Kept",
        color_overrides: { dark: { line: "#334455" } },
      }),
    );
    expect(isEditable(authored)).toBe(true);
    if (!authored) return;
    let doc = withSeedColor(authored, "neutral", "#AABBCC");
    expect(doc.seeds).toEqual({ neutral: "#aabbcc" });
    doc = withSeedColor(doc, "neutral", undefined);
    expect(doc.seeds).toBeUndefined();
    expect(doc.color_overrides).toEqual({ dark: { line: "#334455" } });
    expect(JSON.parse(serializeThemeDocument(withName(doc, "")))).not.toHaveProperty("name");
  });

  it("leaves an older Skin payload read-only and refuses junk", () => {
    expect(isEditable(parseThemeDocument('{"schema_version":2}'))).toBe(false);
    expect(parseThemeDocument("[1]")).toBeNull();
    expect(parseThemeDocument("not json")).toBeNull();
  });

  it("clamps names to the resolver's limit without splitting a character", () => {
    const long = "\u{1F3AC}".repeat(THEME_NAME_LIMIT + 5);
    expect(Array.from(clampName(long))).toHaveLength(THEME_NAME_LIMIT);
    expect(isThemeRejection(resolveDraft([], withName(newThemeDocument("x"), long)))).toBe(false);
  });

  it("builds the server-default layer as core does", () => {
    expect(serverLayers({ document: "", accentColor: " #00AA88 " })).toEqual([
      { schema_version: 3, seeds: { accent: "#00aa88" } },
    ]);
    expect(serverLayers({ document: "", accentColor: "teal" })).toEqual([]);
    expect(
      serverLayers({ document: '{"schema_version":3,"knobs":{"shape":"round"}}', accentColor: "" }),
    ).toEqual([{ schema_version: 3, knobs: { shape: "round" } }]);
  });

  it("reports each repair with its before and after values", () => {
    // A dark accent seed on the dark scheme fails contrast and is moved.
    const result = resolveDraft([], withSeedColor(newThemeDocument("Dim"), "accent", "#101010"));
    expect(isThemeRejection(result)).toBe(false);
    if (isThemeRejection(result)) return;
    expect(result.repairs.length).toBeGreaterThan(0);
    for (const repair of result.repairs) {
      expect(repair.from).not.toBe(repair.to);
    }
  });
});

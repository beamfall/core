// Theme Studio model (ADR-0231 D3, D4 and D8; CORE-1185). The Studio edits a schema 3 theme
// document through its seeds (accent, neutral tint, mood) and the bounded knobs only. Anything
// else the document carries (hand-set colour overrides, say) is kept as authored. There is no
// free-form CSS and no font upload: every value comes from the closed vocabularies below, which
// mirror the resolver's (src/lib/theme/resolver.ts, which stays byte-for-byte vendorable and so
// does not export them; studio.test.ts keeps the two in step).
//
// The live preview resolves the draft with the app's resolver over the same server-default layer
// core resolves it over (internal/graph/graph_theme.go serverThemeLayers), so the repairs shown
// before saving are the repairs core reports after.

import {
  basePalettesFromHex,
  type ResolvedTheme,
  resolveTheme,
  THEME_SCHEMA_VERSION,
  type ThemeRejection,
} from "./resolver";
import { THEME_BASE_HEX, THEME_DEFAULT_ACCENT } from "./theme.generated";

/** A schema 3 theme document as the Studio reads and writes it. */
export interface ThemeDocument {
  schema_version: number;
  name?: string;
  seeds?: { accent?: string; neutral?: string; mood?: string };
  knobs?: Partial<Record<StudioKnob, string>>;
  [key: string]: unknown;
}

export type SeedColor = "accent" | "neutral";

export const MOODS = ["muted", "balanced", "vivid"] as const;
export type Mood = (typeof MOODS)[number];
export const DEFAULT_MOOD: Mood = "balanced";

/** The D4 knobs in specification order, each with its closed vocabulary (default first). */
export const STUDIO_KNOBS = [
  ["shape", ["standard", "sharp", "round"]],
  ["density", ["standard", "compact", "comfortable"]],
  ["type_scale", ["standard", "small", "large", "larger"]],
  ["typeface", ["house", "system"]],
  ["motion", ["full", "reduced", "none"]],
  ["material", ["glass", "solid"]],
  ["artwork_tint", ["on", "off"]],
] as const;
export type StudioKnob = (typeof STUDIO_KNOBS)[number][0];

/** The longest theme name the resolver accepts, in Unicode scalars. */
export const THEME_NAME_LIMIT = 64;

const SEED_PATTERN = /^#[0-9a-fA-F]{6}$/;
const BASE = basePalettesFromHex(THEME_BASE_HEX);

export function isSeedColor(value: string): boolean {
  return SEED_PATTERN.test(value);
}

/** A new theme: the house accent at the balanced mood, every knob left to the layers below. */
export function newThemeDocument(name: string): ThemeDocument {
  return {
    schema_version: THEME_SCHEMA_VERSION,
    name: clampName(name),
    seeds: { accent: THEME_DEFAULT_ACCENT, mood: DEFAULT_MOOD },
  };
}

/** Parses a stored document; null when it is not a JSON object. */
export function parseThemeDocument(json: string): ThemeDocument | null {
  try {
    const value: unknown = JSON.parse(json);
    if (value === null || typeof value !== "object" || Array.isArray(value)) return null;
    return value as ThemeDocument;
  } catch {
    return null;
  }
}

/** Only schema 3 documents carry seeds and knobs; an older Skin payload is shown, not edited. */
export function isEditable(doc: ThemeDocument | null): doc is ThemeDocument {
  return doc !== null && doc.schema_version === THEME_SCHEMA_VERSION;
}

export function serializeThemeDocument(doc: ThemeDocument): string {
  return JSON.stringify(doc);
}

/** Truncates a name to the resolver's limit without splitting a surrogate pair. */
export function clampName(name: string): string {
  return Array.from(name).slice(0, THEME_NAME_LIMIT).join("");
}

export function withName(doc: ThemeDocument, name: string): ThemeDocument {
  const next = { ...doc };
  if (name === "") delete next.name;
  else next.name = clampName(name);
  return next;
}

/** Sets a seed colour, or removes it with `undefined`. Seeds are stored lowercase. */
export function withSeedColor(
  doc: ThemeDocument,
  key: SeedColor,
  value: string | undefined,
): ThemeDocument {
  const seeds = { ...doc.seeds };
  if (value === undefined) delete seeds[key];
  else seeds[key] = value.toLowerCase();
  return withSeeds(doc, seeds);
}

export function withMood(doc: ThemeDocument, mood: Mood): ThemeDocument {
  return withSeeds(doc, { ...doc.seeds, mood });
}

function withSeeds(doc: ThemeDocument, seeds: NonNullable<ThemeDocument["seeds"]>) {
  const next = { ...doc };
  if (Object.keys(seeds).length === 0) delete next.seeds;
  else next.seeds = seeds;
  return next;
}

export function withKnob(doc: ThemeDocument, knob: StudioKnob, value: string): ThemeDocument {
  return { ...doc, knobs: { ...doc.knobs, [knob]: value } };
}

/**
 * The server-default layer documents, earliest first, exactly as core builds them: the operator
 * accent as an accent seed (when it is a valid seed), then the owner's default theme.
 */
export function serverLayers(server: { document: string; accentColor: string }): unknown[] {
  const layers: unknown[] = [];
  const accent = server.accentColor.trim();
  if (isSeedColor(accent)) {
    layers.push({ schema_version: THEME_SCHEMA_VERSION, seeds: { accent: accent.toLowerCase() } });
  }
  if (server.document) {
    const doc = parseThemeDocument(server.document);
    if (doc) layers.push(doc);
  }
  return layers;
}

/**
 * Resolves a draft over the server-default layer with no device adjustments or accessibility
 * settings, as core does when it reports a theme's repairs.
 */
export function resolveDraft(
  layers: readonly unknown[],
  doc: ThemeDocument,
): ResolvedTheme | ThemeRejection {
  return resolveTheme([...layers, doc], {}, BASE);
}

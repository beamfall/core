// Run-time theme seam (ADR-0231 D7, CORE-1179). The generated tokens-preset.css carries the
// default preset's resolved roles as --theme-dark-* / --theme-light-*; this module resolves the
// chosen preset (or a theme document) with the app's resolver and writes the same custom properties
// inline on <html>, so the whole app re-skins without a reload. src/styles/theme.css maps them
// onto the role names the styles use.
//
// Device-local: the light/dark/system choice, and a cached copy of the Profile's choice (preset,
// accent and selected saved theme) so the first paint is already themed and an offline device keeps
// the last resolved theme. The choice itself roams through profile_client_prefs (theme.preset,
// theme.accent, theme.selected); see src/lib/theme/ThemePrefsSync.tsx.

import {
  basePalettesFromHex,
  type HexPalette,
  isThemeRejection,
  type ResolvedTheme,
  resolveTheme,
  THEME_ROLES,
  type ThemeRejection,
  type ThemeScheme,
} from "./resolver";
import { THEME_BASE_HEX, THEME_DEFAULT_PRESET, THEME_PRESETS } from "./theme.generated";

export type SchemePreference = "dark" | "light" | "system";

/** One of the Profile's saved themes (core's themes field): its ID and the document as authored. */
export interface SavedTheme {
  id: string;
  document: string;
}

export interface Appearance {
  scheme: SchemePreference;
  preset: string;
  /** An accent seed (#rrggbb) layered over the theme; absent means the theme's own accent. */
  accent?: string;
  /** A saved theme shown in place of the preset; absent means the preset. */
  saved?: SavedTheme;
}

/**
 * Per-Profile theme keys in profile_client_prefs (ADR-0231 D6/D10). theme.preset and theme.accent
 * are client-owned; theme.selected names one of the Profile's saved themes and core validates it.
 */
export const THEME_PREF_KEYS = {
  preset: "theme.preset",
  accent: "theme.accent",
  selected: "theme.selected",
} as const;

export const APPEARANCE_STORAGE_KEY = "beamfall.web.appearance.v1";
export const SCHEME_PREFERENCES: readonly SchemePreference[] = ["dark", "light", "system"];
export const DEFAULT_APPEARANCE: Appearance = { scheme: "dark", preset: THEME_DEFAULT_PRESET };

const BASE = basePalettesFromHex(THEME_BASE_HEX);

export const PLUGIN_SKIN_PREFIX = "bfp:";

export function isPresetId(value: unknown): value is string {
  return typeof value === "string" && THEME_PRESETS.some((preset) => preset.id === value);
}

export function isPluginSkinId(value: unknown): value is string {
  return (
    typeof value === "string" &&
    value.startsWith(PLUGIN_SKIN_PREFIX) &&
    value.length > PLUGIN_SKIN_PREFIX.length
  );
}

const isSchemePreference = (value: unknown): value is SchemePreference =>
  typeof value === "string" && (SCHEME_PREFERENCES as readonly string[]).includes(value);

const ACCENT_PATTERN = /^#[0-9a-f]{6}$/;

/** Whether `value` is an accent seed as stored: a lower-case, opaque #rrggbb. */
export function isAccent(value: unknown): value is string {
  return typeof value === "string" && ACCENT_PATTERN.test(value);
}

function isSavedTheme(value: unknown): value is SavedTheme {
  if (!value || typeof value !== "object") return false;
  const record = value as Record<string, unknown>;
  return typeof record.id === "string" && record.id !== "" && typeof record.document === "string";
}

/** The `name` a saved theme's document carries, or "" when it has none. */
export function savedThemeName(document: string): string {
  try {
    const name = (JSON.parse(document) as Record<string, unknown> | null)?.name;
    return typeof name === "string" ? name.trim() : "";
  } catch {
    return "";
  }
}

/** The stored device appearance; unknown or corrupt values fall back field by field. */
export function loadAppearance(storage: Storage | undefined = safeStorage()): Appearance {
  let raw: unknown = null;
  try {
    const text = storage?.getItem(APPEARANCE_STORAGE_KEY);
    raw = text ? JSON.parse(text) : null;
  } catch {
    raw = null;
  }
  const record = raw && typeof raw === "object" ? (raw as Record<string, unknown>) : {};
  return {
    scheme: isSchemePreference(record.scheme) ? record.scheme : DEFAULT_APPEARANCE.scheme,
    preset:
      isPresetId(record.preset) || isPluginSkinId(record.preset)
        ? record.preset
        : DEFAULT_APPEARANCE.preset,
    ...(isAccent(record.accent) ? { accent: record.accent } : {}),
    ...(isSavedTheme(record.saved)
      ? { saved: { id: record.saved.id, document: record.saved.document } }
      : {}),
  };
}

export function saveAppearance(
  appearance: Appearance,
  storage: Storage | undefined = safeStorage(),
): void {
  try {
    storage?.setItem(APPEARANCE_STORAGE_KEY, JSON.stringify(appearance));
  } catch {
    // Private mode or a full quota: the choice still applies for this session.
  }
}

function safeStorage(): Storage | undefined {
  try {
    return typeof window === "undefined" ? undefined : window.localStorage;
  } catch {
    return undefined;
  }
}

function matches(query: string): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function"
    ? window.matchMedia(query).matches
    : false;
}

export const SYSTEM_LIGHT_QUERY = "(prefers-color-scheme: light)";

/** The scheme a preference shows right now ("system" follows the OS). */
export function resolveScheme(preference: SchemePreference): ThemeScheme {
  if (preference === "system") return matches(SYSTEM_LIGHT_QUERY) ? "light" : "dark";
  return preference;
}

/** A shipped preset as a theme layer: its resolved roles, pinned as overrides for both schemes. */
export function presetLayer(id: string): unknown {
  const preset = THEME_PRESETS.find((p) => p.id === id) ?? THEME_PRESETS[0];
  return { schema_version: 3, color_overrides: { dark: preset.dark, light: preset.light } };
}

/** An accent seed as a theme layer: it claims the accent family of the layers under it. */
export function accentLayer(accent: string): unknown {
  return { schema_version: 3, seeds: { accent } };
}

/**
 * Resolves a preset, or a theme document in its place, then the accent seed over it, with the
 * device's accessibility settings (more contrast, reduced transparency) applied by the resolver.
 */
export function resolveAppearance(source: {
  preset: string;
  document?: unknown;
  accent?: string;
}): ResolvedTheme | ThemeRejection {
  const layer = source.document === undefined ? presetLayer(source.preset) : source.document;
  const layers = isAccent(source.accent) ? [layer, accentLayer(source.accent)] : [layer];
  return resolveTheme(
    layers,
    {
      highContrast: matches("(prefers-contrast: more)"),
      reduceTransparency: matches("(prefers-reduced-transparency: reduce)"),
    },
    BASE,
  );
}

/**
 * The Profile's theme: its saved theme when one is selected, else its preset, with the accent seed
 * over either. A saved theme this build cannot read or that the resolver rejects falls back to the
 * preset, so the screen is never left unthemed.
 */
export function resolveProfileTheme(
  appearance: Omit<Appearance, "scheme">,
): ResolvedTheme | ThemeRejection {
  const { preset, accent, saved } = appearance;
  if (saved) {
    try {
      const resolved = resolveAppearance({ preset, accent, document: JSON.parse(saved.document) });
      if (!isThemeRejection(resolved)) return resolved;
    } catch {
      // Not JSON: fall through to the preset.
    }
  }
  return resolveAppearance({ preset, accent });
}

/** Writes both schemes' resolved roles onto `root` as the --theme-<scheme>-<role> properties. */
export function applyPalettes(
  palettes: Record<ThemeScheme, HexPalette>,
  root: HTMLElement = document.documentElement,
): void {
  for (const scheme of ["dark", "light"] as const) {
    for (const role of THEME_ROLES) {
      root.style.setProperty(`--theme-${scheme}-${role}`, palettes[scheme][role]);
    }
  }
}

/** Shows `scheme` on `root`: light sets data-theme="light"; dark is the stylesheet default. */
export function applyScheme(scheme: ThemeScheme, root: HTMLElement = document.documentElement) {
  if (scheme === "light") root.dataset.theme = "light";
  else delete root.dataset.theme;
}

export { isThemeRejection };

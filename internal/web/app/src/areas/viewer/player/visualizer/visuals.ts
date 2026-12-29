// The web player uses a subset of the pinned Oscillux release, in listening mode
// order, with the default tuning Oscillux's preset tool derives from each one's manifest entry
// (tools/shader/preset.mjs at the pinned rev). Which one shows is host selection policy.
import manifest from "../../../../../vendor/oscillux/visuals.json";
import { putVisual, visualValue, watchVisuals } from "./visualProfile";

export interface Visual {
  id: string;
  /** The visual's name in the Oscillux catalog. */
  name: string;
  /** Oscillux marks it calm: suitable when the viewer prefers reduced motion. */
  calm: boolean;
  imageInput: boolean;
  /** Uniform values a default preset writes. */
  params: [number, number, number];
  /** Where the visual starts in Oscillux's vivid palette tour: its manifest palette index. */
  paletteOffset: number;
  trailDecay: number;
}

export const AMBIENT = "cover-drift";
const shortlist = [
  "waveform",
  "ribbons",
  "filament",
  "drift",
  "spectrum",
  "seismograph",
  "fireplace",
  "fireplace-festive",
  "photo-veil",
];

function fromRelease(id: string): Visual {
  const v = manifest.visuals.find((entry) => entry.id === id);
  if (!v) throw new Error(`Missing Oscillux visual ${id}`);
  const params: [number, number, number] = [0, 0, 0];
  for (const p of v.params ?? []) params[Number(p.uniform.slice("param".length))] = p.default;
  return {
    id: v.id,
    name: v.name,
    calm: v.calm,
    imageInput: v.imageInput,
    params,
    paletteOffset: v.palette[0],
    trailDecay: v.trailDecay,
  };
}
/** The whole curated list. offeredVisuals leaves out what is out of season. */
export const VISUALS = shortlist.map(fromRelease);
const automatic = VISUALS.filter((v) => !v.imageInput);
const catalogue = [
  ...automatic,
  ...manifest.visuals
    .filter((v) => !v.imageInput && !shortlist.includes(v.id))
    .map((v) => fromRelease(v.id)),
];
const BY_ID = new Map([...catalogue, ...VISUALS, fromRelease(AMBIENT)].map((v) => [v.id, v]));

/** The visual with this id, if the release has it. */
export function visualById(id: string): Visual | undefined {
  return BY_ID.get(id);
}

const FESTIVE = "fireplace-festive";
/** The Christmas season as [month, day], both ends included, by the viewer's local date (CORE-5030). */
const SEASON_START = [12, 1] as const;
const SEASON_END = [1, 6] as const;

/** Whether today is in the Christmas season. */
export function festiveSeason(now = new Date()): boolean {
  const day = (now.getMonth() + 1) * 100 + now.getDate();
  // The season spans New Year, so a day is in it on either side.
  return (
    day >= SEASON_START[0] * 100 + SEASON_START[1] || day <= SEASON_END[0] * 100 + SEASON_END[1]
  );
}

/** The id to use today: the festive fire gives way to the plain one out of season. */
export function inSeason(id: string, now = new Date()): string {
  return id === FESTIVE && !festiveSeason(now) ? "fireplace" : id;
}

/** The curated visuals offered today. */
export function offeredVisuals(now = new Date(), pinned?: string): Visual[] {
  return [
    ...VISUALS,
    ...catalogue.filter((v) => !shortlist.includes(v.id) && (inRotation(v.id) || v.id === pinned)),
  ].filter((v) => inSeason(v.id, now) === v.id);
}

/** Drift can tint with a cover, but only the two artwork effects require one.
 * Automatic choices still exclude every image input, including optional tint. */
export function requiresArtwork(id: string): boolean {
  return id === AMBIENT || id === "photo-veil";
}

const CALM = automatic.filter((v) => v.calm);

/**
 * The visual for a key: stable per key, so returning to it shows the same visual. With reduced
 * motion it is drawn from the calm visuals (CORE-2517). The pick is made from the whole list and
 * then swapped for the season, so the season changes no other key's visual.
 */
export function visualFor(key: string, reducedMotion = false): Visual {
  let h = 2166136261;
  for (let i = 0; i < key.length; i++) h = Math.imul(h ^ key.charCodeAt(i), 16777619);
  const base = reducedMotion && CALM.length > 0 ? CALM : automatic;
  const allowed = included
    ? allAutomatic().filter((v) => inRotation(v.id) && (!reducedMotion || v.calm))
    : base;
  const pool = allowed.length ? allowed : base;
  const pick = pool[(h >>> 0) % pool.length];
  return visualById(inSeason(pick.id)) ?? pick;
}

/**
 * The visual to show for a pinned or per-key pick. A pinned visual that is not calm gives way to
 * a calm one when the viewer prefers reduced motion (CORE-2517).
 */
export function chosenVisual(choice: string, key: string, reducedMotion: boolean): Visual {
  const pinned = visualById(inSeason(choice));
  if (pinned && (!reducedMotion || pinned.calm)) return pinned;
  return visualFor(key, reducedMotion);
}

/** Seconds of drawn time a rotating visual holds before the next one, at a downbeat. */
export const ROTATE_SECONDS = 40;
/** How long past ROTATE_SECONDS rotation waits for a downbeat before switching anyway. */
export const ROTATE_GRACE_SECONDS = 6;

/**
 * The next visual of a rotation: a random one other than `currentId`, drawn from the calm
 * visuals when the viewer prefers reduced motion.
 */
export function nextInRotation(
  currentId: string | null,
  reducedMotion: boolean,
  random: () => number = Math.random,
): Visual {
  const pool = offeredVisuals().filter(
    (v) => !v.imageInput && inRotation(v.id) && v.id !== currentId && (!reducedMotion || v.calm),
  );
  if (pool.length === 0) return visualFor("", reducedMotion);
  return pool[Math.min(pool.length - 1, Math.floor(random() * pool.length))];
}

/**
 * The visual `step` places away from `currentId` in catalog order, wrapping at the ends; only calm
 * visuals under reduced motion (CORE-2814). Without a current visual it is the first one, or
 * stepping back the last.
 */
export function steppedVisual(
  currentId: string | null,
  step: 1 | -1,
  reducedMotion: boolean,
): Visual {
  const visuals = offeredVisuals();
  const n = visuals.length;
  const current = currentId && inSeason(currentId);
  const at = visuals.findIndex((v) => v.id === current);
  const from = at >= 0 ? at : step > 0 ? -1 : n;
  const fits = (v: Visual) => !reducedMotion || CALM.length === 0 || v.calm;
  for (let i = 1; i <= n; i++) {
    const v = visuals[(((from + step * i) % n) + n) % n];
    if (fits(v) && v.id !== current) return v;
  }
  return visuals[at >= 0 ? at : 0];
}

export function controlsFor(id: string) {
  return manifest.visuals.find((v) => v.id === id)?.params ?? [];
}

function tuningFor(visual: Visual): Visual["params"] {
  const values: [number, number, number] = [...visual.params];
  try {
    const edits = JSON.parse(visualValue("params." + visual.id) ?? "{}");
    for (const p of controlsFor(visual.id)) {
      const value = edits?.[p.id];
      if (typeof value === "number" && Number.isFinite(value) && value >= p.min && value <= p.max)
        values[Number(p.uniform.slice(5))] = value;
    }
  } catch {
    /* Unknown settings leave the release defaults in place. */
  }
  return values;
}

let tuned = new Map<string, Visual["params"]>();
let included: Set<string> | null = null;
watchVisuals(() => {
  tuned = new Map([...BY_ID.values()].map((v) => [v.id, tuningFor(v)]));
  included = null;
  try {
    const ids: unknown = JSON.parse(visualValue("rotation") ?? "null");
    if (Array.isArray(ids) && catalogue.some((v) => v.id !== FESTIVE && ids.includes(v.id)))
      included = new Set(ids);
  } catch {
    /* Use the default rotation for unreadable preferences. */
  }
});
export function visualParameters(v: Visual) {
  return tuned.get(v.id) ?? v.params;
}
export function inRotation(id: string) {
  return included ? included.has(id) : shortlist.includes(id);
}
export function toggleRotation(id: string) {
  const ids = catalogue.filter((v) => inRotation(v.id) !== (v.id === id)).map((v) => v.id);
  if (catalogue.some((v) => v.id !== FESTIVE && ids.includes(v.id)))
    putVisual("rotation", JSON.stringify(ids));
}

export function allAutomatic() {
  return catalogue.filter((v) => inSeason(v.id) === v.id);
}

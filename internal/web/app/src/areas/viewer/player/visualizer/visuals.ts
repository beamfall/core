// The web player uses a subset of the pinned Oscillux release, in listening mode
// order, with the default tuning Oscillux's preset tool derives from each one's manifest entry
// (tools/shader/preset.mjs at the pinned rev). Which one shows is host selection policy.
import manifest from "../../../../../vendor/oscillux/visuals.json";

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
export const VISUALS = shortlist.map(fromRelease);
const automatic = VISUALS.filter((v) => !v.imageInput);
const BY_ID = new Map([...VISUALS, fromRelease(AMBIENT)].map((v) => [v.id, v]));

/** The visual with this id, if the release has it. */
export function visualById(id: string): Visual | undefined {
  return BY_ID.get(id);
}

/** Drift can tint with a cover, but only the two artwork effects require one.
 * Automatic choices still exclude every image input, including optional tint. */
export function requiresArtwork(id: string): boolean {
  return id === AMBIENT || id === "photo-veil";
}

const CALM = automatic.filter((v) => v.calm);

/**
 * The visual for a key: stable per key, so returning to it shows the same visual. With reduced
 * motion it is drawn from the calm visuals (CORE-2517).
 */
export function visualFor(key: string, reducedMotion = false): Visual {
  let h = 2166136261;
  for (let i = 0; i < key.length; i++) h = Math.imul(h ^ key.charCodeAt(i), 16777619);
  const pool = reducedMotion && CALM.length > 0 ? CALM : automatic;
  return pool[(h >>> 0) % pool.length];
}

/**
 * The visual to show for a pinned or per-key pick. A pinned visual that is not calm gives way to
 * a calm one when the viewer prefers reduced motion (CORE-2517).
 */
export function chosenVisual(choice: string, key: string, reducedMotion: boolean): Visual {
  const pinned = visualById(choice);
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
  const pool = automatic.filter((v) => v.id !== currentId && (!reducedMotion || v.calm));
  if (pool.length === 0) return VISUALS[0];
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
  const n = VISUALS.length;
  const at = VISUALS.findIndex((v) => v.id === currentId);
  const from = at >= 0 ? at : step > 0 ? -1 : n;
  const fits = (v: Visual) => !reducedMotion || CALM.length === 0 || v.calm;
  for (let i = 1; i <= n; i++) {
    const v = VISUALS[(((from + step * i) % n) + n) % n];
    if (fits(v) && v.id !== currentId) return v;
  }
  return VISUALS[at >= 0 ? at : 0];
}

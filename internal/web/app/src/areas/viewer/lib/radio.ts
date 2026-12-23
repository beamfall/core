import { useSyncExternalStore } from "react";
import { useExperienceLens } from "@/components/chrome/experienceLens";
import { getIdentityEpochSignal, graphql, graphqlErrorHasReason } from "@/lib/api";
import { addCollectionMedia, createCollection } from "@/lib/graphql";
import { useManifest } from "@/lib/sessionContext";
import { type PlayModes, type ShuffleMode, upcomingItems } from "../player/nowPlaying";

/** The plugin capability a Library's plugin declares when it offers audio stations. */
export const AUDIO_STATION_CAPABILITY = "audio-station";

interface LibraryRef {
  id: string;
  pluginID?: string | null;
}

interface PluginRef {
  id: string;
  capabilities?: string[];
}

/**
 * Whether a Library offers audio stations (CORE-3115): its bound plugin
 * declares the audio-station capability. An unknown or empty Library ID
 * returns false so callers fail closed and hide Start radio.
 */
export function libraryOffersStations(
  manifest: { libraries?: readonly LibraryRef[] | null } | null | undefined,
  plugins: readonly PluginRef[],
  libraryID: string | null | undefined,
): boolean {
  const id = libraryID?.trim();
  if (!id) return false;
  const library = (manifest?.libraries ?? []).find((entry) => entry.id === id);
  if (!library?.pluginID) return false;
  const plugin = plugins.find((entry) => entry.id === library.pluginID);
  return plugin?.capabilities?.includes(AUDIO_STATION_CAPABILITY) ?? false;
}

/** {@link libraryOffersStations} against the session manifest and the viewer's plugins. */
export function useLibraryOffersStations(libraryID: string | null | undefined): boolean {
  const manifest = useManifest();
  const { plugins } = useExperienceLens();
  return libraryOffersStations(manifest, plugins, libraryID);
}

/** What a Station starts from: one Media item, one Entity, a Collection, a Sonic seed, or an Auto-Curated Preset. */
export type RadioSeedKind = "media" | "entity" | "preset" | "sonic" | "collection";

export type RadioFamiliarity = "familiar" | "balanced" | "discovery";
export type RadioEnergy = "chill" | "balanced" | "energetic";
export type RadioSpread = "tight" | "balanced" | "wild";
export type RadioGuestDJ = "" | "stretch" | "twin" | "era" | "deep-cut" | "twofer";
export type RadioShuffleMode = ShuffleMode;

export interface RadioSeedRef {
  kind: RadioSeedKind;
  id: string;
  title?: string;
}

/** Hard Station rules: only Media from these decades, only Media credited to one of these Entities. */
export interface RadioRules {
  decades?: number[];
  anyEntityIDs?: string[];
  libraryID?: string;
}

interface ServerRules extends RadioRules {
  excludeQueued?: boolean;
  excludeMediaIDs?: string[];
}

/** Live Vibe Tuner, Multi-Seed Blend, Sonic Adventure, Guest DJ, and feedback tuning. */
export interface RadioTuning {
  preferRecent?: boolean;
  familiarity?: RadioFamiliarity;
  energy?: RadioEnergy;
  spread?: RadioSpread;
  extraSeeds?: RadioSeedRef[];
  destinationSeed?: RadioSeedRef | null;
  guestDJ?: RadioGuestDJ;
  shuffleMode?: RadioShuffleMode;
  preferMediaIDs?: string[];
  avoidMediaIDs?: string[];
  earlySkipMediaIDs?: string[];
  sessionDepth?: number;
  hourOfDay?: number;
}

export type SmartStationPresetID =
  "time-of-day" | "forgotten-favorites" | "deep-cuts" | "heavy-rotation" | "library-neighborhoods";

export interface SmartStationPreset {
  id: SmartStationPresetID;
  titleKey:
    | "radioPresetTimeOfDayTitle"
    | "radioPresetForgottenTitle"
    | "radioPresetDeepCutsTitle"
    | "radioPresetHeavyRotationTitle"
    | "radioPresetNeighborhoodsTitle";
  descriptionKey:
    | "radioPresetTimeOfDayDesc"
    | "radioPresetForgottenDesc"
    | "radioPresetDeepCutsDesc"
    | "radioPresetHeavyRotationDesc"
    | "radioPresetNeighborhoodsDesc";
}

export const SMART_STATION_PRESETS: readonly SmartStationPreset[] = [
  {
    id: "time-of-day",
    titleKey: "radioPresetTimeOfDayTitle",
    descriptionKey: "radioPresetTimeOfDayDesc",
  },
  {
    id: "forgotten-favorites",
    titleKey: "radioPresetForgottenTitle",
    descriptionKey: "radioPresetForgottenDesc",
  },
  {
    id: "deep-cuts",
    titleKey: "radioPresetDeepCutsTitle",
    descriptionKey: "radioPresetDeepCutsDesc",
  },
  {
    id: "heavy-rotation",
    titleKey: "radioPresetHeavyRotationTitle",
    descriptionKey: "radioPresetHeavyRotationDesc",
  },
  {
    id: "library-neighborhoods",
    titleKey: "radioPresetNeighborhoodsTitle",
    descriptionKey: "radioPresetNeighborhoodsDesc",
  },
];

export interface SavedStation {
  id: string;
  profileID: string;
  libraryID: string;
  name: string;
  seedJSON: string;
  rulesJSON: string;
  tuningJSON: string;
  createdAt?: string;
}

export interface RadioStation {
  profileID: string;
  seedKind: RadioSeedKind;
  seedID: string;
  libraryID?: string;
  rules: RadioRules;
  tuning?: RadioTuning;
  /** Titles of the Entities the rules name, for the player's tuning. */
  ruleTitles?: Record<string, string>;
  /** The server's reason for each Media it queued, by Media ID. */
  reasons: Record<string, string>;
  /** Tracks surfaced as discovery picks (kept/swapped via Discovery Shuffle controls). */
  discoveryIDs?: string[];
}

interface Candidate {
  mediaID: string;
  libraryID?: string;
  title: string;
  explanation: string;
}

const GENERATE = `query RadioGenerate($seedKind: String!, $seedID: String!, $seed: String, $rulesJSON: String, $tuningJSON: String) {
  stationGenerate(seedKind: $seedKind, seedID: $seedID, seed: $seed, rulesJSON: $rulesJSON, tuningJSON: $tuningJSON) {
    candidates { mediaID libraryID title explanation }
    explanation
  }
}`;
const START = `mutation RadioStart($seedKind: String!, $seedID: String!, $seed: String, $rulesJSON: String, $tuningJSON: String, $confirmReplace: Boolean, $expectedProfileID: String) {
  stationStart(seedKind: $seedKind, seedID: $seedID, seed: $seed, rulesJSON: $rulesJSON, tuningJSON: $tuningJSON, confirmReplace: $confirmReplace, expectedProfileID: $expectedProfileID) { id }
}`;
const ADD = `mutation RadioAdd($mediaID: String!, $expectedProfileID: String) {
  queueAdd(mediaID: $mediaID, expectedProfileID: $expectedProfileID) { id }
}`;
const REMOVE = `mutation RadioRemove($mediaID: String!, $expectedProfileID: String) {
  queueRemove(mediaID: $mediaID, expectedProfileID: $expectedProfileID) { id }
}`;
const ADD_MANY_NEXT = `mutation RadioQueueNext($mediaIDs: [String!]!, $expectedProfileID: String) {
  queueAddMany(mediaIDs: $mediaIDs, placement: "next", expectedProfileID: $expectedProfileID) { currentEntryID }
}`;
const STATIONS_QUERY = `query SavedStations($libraryID: String!) {
  stations(libraryID: $libraryID) { id profileID libraryID name seedJSON rulesJSON tuningJSON createdAt }
}`;
const STATION_SAVE = `mutation SaveStation($libraryID: String!, $name: String!, $seedJSON: String, $rulesJSON: String, $tuningJSON: String) {
  stationSave(libraryID: $libraryID, name: $name, seedJSON: $seedJSON, rulesJSON: $rulesJSON, tuningJSON: $tuningJSON) {
    id profileID libraryID name seedJSON rulesJSON tuningJSON createdAt
  }
}`;
const STATION_DELETE = `mutation DeleteStation($id: String!) {
  stationDelete(id: $id) { id }
}`;

/** At most this many Media are added per top-up, so one top-up stays bounded. */
export const RADIO_TOP_UP = 10;
/** A top-up starts when fewer than this many playable items remain after the current one. */
export const RADIO_LOW_WATER = 10;
/** Early skip threshold in seconds: skipping within < 20s feeds a negative cluster signal. */
export const RADIO_EARLY_SKIP_SECONDS = 20;

/**
 * Whether the queue runs low after `id`: fewer than RADIO_LOW_WATER playable
 * items still to play, counted in the order playback follows (the shuffled
 * order under shuffle, not the server's). Repeat all would count the whole
 * queue forever, so the count never wraps. False when `id` is not queued.
 */
export function radioNeedsTopUp<T extends { id: string }>(
  rows: readonly T[],
  id: string,
  modes: Pick<PlayModes, "shuffle" | "seed" | "anchor">,
  playable: (row: T) => boolean,
): boolean {
  if (!rows.some((row) => row.id === id)) return false;
  const order: PlayModes = { ...modes, repeat: "off" };
  return upcomingItems(rows, id, order, RADIO_LOW_WATER, playable).length < RADIO_LOW_WATER;
}

function randomSeed(): string {
  return Math.random().toString(36).slice(2);
}

function rulesJSON(rules: ServerRules): string {
  const cleaned: ServerRules = {};
  if (rules.decades?.length) cleaned.decades = rules.decades;
  if (rules.anyEntityIDs?.length) cleaned.anyEntityIDs = rules.anyEntityIDs;
  if (rules.libraryID) cleaned.libraryID = rules.libraryID;
  if (rules.excludeQueued) cleaned.excludeQueued = true;
  if (rules.excludeMediaIDs?.length) cleaned.excludeMediaIDs = rules.excludeMediaIDs;
  return JSON.stringify(cleaned);
}

export function serializeTuning(tuning?: RadioTuning): string {
  if (!tuning) return "";
  const cleaned: RadioTuning = {};
  if (tuning.preferRecent) cleaned.preferRecent = true;
  if (tuning.familiarity && tuning.familiarity !== "balanced") {
    cleaned.familiarity = tuning.familiarity;
  }
  if (tuning.energy && tuning.energy !== "balanced") {
    cleaned.energy = tuning.energy;
  }
  if (tuning.spread && tuning.spread !== "balanced") {
    cleaned.spread = tuning.spread;
  }
  if (tuning.extraSeeds?.length) {
    cleaned.extraSeeds = tuning.extraSeeds.slice(0, 3).map((s) => ({ kind: s.kind, id: s.id }));
  }
  if (tuning.destinationSeed?.id && tuning.destinationSeed?.kind) {
    cleaned.destinationSeed = {
      kind: tuning.destinationSeed.kind,
      id: tuning.destinationSeed.id,
    };
  }
  if (tuning.guestDJ) cleaned.guestDJ = tuning.guestDJ;
  if (tuning.shuffleMode && tuning.shuffleMode !== "off") {
    cleaned.shuffleMode = tuning.shuffleMode;
  }
  if (tuning.preferMediaIDs?.length) cleaned.preferMediaIDs = tuning.preferMediaIDs;
  if (tuning.avoidMediaIDs?.length) cleaned.avoidMediaIDs = tuning.avoidMediaIDs;
  if (tuning.earlySkipMediaIDs?.length) cleaned.earlySkipMediaIDs = tuning.earlySkipMediaIDs;
  if (tuning.sessionDepth && tuning.sessionDepth > 0) cleaned.sessionDepth = tuning.sessionDepth;
  if (typeof tuning.hourOfDay === "number") cleaned.hourOfDay = tuning.hourOfDay;
  if (Object.keys(cleaned).length === 0) return "";
  return JSON.stringify(cleaned);
}

type StationSeed = Pick<RadioStation, "seedKind" | "seedID"> & {
  rules: ServerRules;
  tuning?: RadioTuning;
};

async function generate(station: StationSeed, seed: string) {
  const tuningStr = serializeTuning(station.tuning);
  const vars: Record<string, unknown> = {
    seedKind: station.seedKind,
    seedID: station.seedID,
    seed,
    rulesJSON: rulesJSON(station.rules),
  };
  if (tuningStr) vars.tuningJSON = tuningStr;
  const data = await graphql<{ stationGenerate: { candidates: Candidate[]; explanation: string } }>(
    GENERATE,
    vars,
  );
  return data.stationGenerate;
}

export function previewPreset(libraryID: string, seedID: string, hourOfDay?: number) {
  return generate(
    { seedKind: "preset", seedID, rules: { libraryID }, tuning: { hourOfDay } },
    randomSeed(),
  );
}

// --- The active Station, one per browser tab, in memory only ---------------

interface Active {
  station: RadioStation;
  epoch: AbortSignal | undefined;
}

let active: Active | null = null;
let generation = 0;
let startSeq = 0;
let stops = 0;
let writes: Promise<unknown> = Promise.resolve();

function exclusive<T>(write: () => Promise<T>): Promise<T> {
  const run = writes.then(write, write);
  writes = run.catch(() => {});
  return run;
}
const listeners = new Set<() => void>();

function notify() {
  for (const listener of listeners) listener();
}

try {
  globalThis.sessionStorage?.removeItem("beamfall.radio");
} catch {
  // Storage blocked: nothing was kept there either.
}

function setActive(next: RadioStation | null, epoch = getIdentityEpochSignal()) {
  generation++;
  if (!next) {
    active = null;
  } else {
    const entry: Active = { station: next, epoch };
    active = entry;
    epoch?.addEventListener("abort", () => active === entry && setActive(null), {
      once: true,
    });
  }
  notify();
}

function current(): RadioStation | null {
  if (!active) return null;
  const epoch = getIdentityEpochSignal();
  if (active.epoch !== epoch || epoch?.aborted) return null;
  return active.station;
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** The Station playing for this Profile, or null. */
export function activeRadio(profileID: string | null | undefined): RadioStation | null {
  const station = current();
  return profileID && station?.profileID === profileID ? station : null;
}

export function useActiveRadio(profileID: string | null | undefined): RadioStation | null {
  const station = useSyncExternalStore(subscribe, current, () => null);
  return profileID && station?.profileID === profileID ? station : null;
}

/** Ends the Station: the queue keeps what it holds, and nothing more is added. */
export function stopRadio() {
  stops++;
  setActive(null);
}

// --- Start, top-up, and live steering --------------------------------------

export type RadioStartResult =
  | { status: "started"; firstMediaID: string; station: RadioStation }
  | { status: "needs-confirm" }
  | { status: "empty"; message: string }
  /** A stop, a newer start or an identity change overtook this start. */
  | { status: "cancelled" };

interface RadioStartInput {
  profileID: string;
  seedKind: RadioSeedKind;
  seedID: string;
  libraryID?: string;
  rules?: RadioRules;
  tuning?: RadioTuning;
  ruleTitles?: Record<string, string>;
  confirmReplace?: boolean;
}

function extractDiscoveryIDs(candidates: readonly Candidate[]): string[] {
  return candidates.filter((_, idx) => idx > 0 && idx % 3 === 2).map((c) => c.mediaID);
}

export async function startRadio(input: RadioStartInput): Promise<RadioStartResult> {
  const rules: RadioRules = {
    ...(input.rules ?? {}),
    ...(input.libraryID && !input.rules?.libraryID ? { libraryID: input.libraryID } : {}),
  };
  const station = {
    seedKind: input.seedKind,
    seedID: input.seedID,
    rules,
    tuning: input.tuning,
  };
  const mineStart = ++startSeq;
  const mineStop = stops;
  const epoch = getIdentityEpochSignal();
  const stopped = () =>
    stops !== mineStop || getIdentityEpochSignal() !== epoch || !!epoch?.aborted;
  const overtaken = () => startSeq !== mineStart || stopped();
  const seed = randomSeed();
  const preview = await generate(station, seed);
  if (overtaken()) return { status: "cancelled" };
  if (!preview.candidates.length) return { status: "empty", message: preview.explanation };
  return exclusive(async (): Promise<RadioStartResult> => {
    if (overtaken()) return { status: "cancelled" };
    let queued: { id: string }[];
    const tuningStr = serializeTuning(station.tuning);
    const startVars: Record<string, unknown> = {
      seedKind: station.seedKind,
      seedID: station.seedID,
      seed,
      rulesJSON: rulesJSON(station.rules),
      confirmReplace: input.confirmReplace ?? false,
      expectedProfileID: input.profileID,
    };
    if (tuningStr) startVars.tuningJSON = tuningStr;
    try {
      const data = await graphql<{ stationStart: { id: string }[] }>(START, startVars);
      queued = data.stationStart ?? [];
    } catch (error) {
      if (graphqlErrorHasReason(error, "QUEUE_REPLACE_UNCONFIRMED")) {
        return overtaken() ? { status: "cancelled" } : { status: "needs-confirm" };
      }
      if (!stopped()) setActive(null);
      throw error;
    }
    if (stopped()) return { status: "cancelled" };
    if (!queued.length) {
      setActive(null);
      return { status: "empty", message: preview.explanation };
    }
    const why = new Map(preview.candidates.map((c) => [c.mediaID, c.explanation]));
    const reasons = Object.fromEntries(queued.map(({ id }) => [id, why.get(id) ?? ""]));
    const libraryID = input.libraryID ?? preview.candidates.find((c) => c.libraryID)?.libraryID;
    const discoveryIDs =
      station.tuning?.shuffleMode === "discovery"
        ? extractDiscoveryIDs(preview.candidates)
        : undefined;
    const started: RadioStation = {
      seedKind: station.seedKind,
      seedID: station.seedID,
      libraryID,
      rules: station.rules,
      tuning: station.tuning,
      profileID: input.profileID,
      ruleTitles: input.ruleTitles,
      reasons,
      discoveryIDs,
    };
    setActive(started, epoch);
    return { status: "started", firstMediaID: queued[0].id, station: started };
  });
}

export async function topUpRadio(station: RadioStation, queued: ReadonlySet<string>) {
  const mine = generation;
  const live = () => generation === mine && current() === station;
  if (!live()) return 0;
  const nextDepth = (station.tuning?.sessionDepth ?? 0) + 1;
  const nextTuning: RadioTuning = {
    ...(station.tuning ?? {}),
    sessionDepth: nextDepth,
  };
  const { candidates } = await generate(
    { ...station, rules: { ...station.rules, excludeQueued: true }, tuning: nextTuning },
    randomSeed(),
  );
  const fresh = candidates
    .filter((c) => !queued.has(c.mediaID) && !(c.mediaID in station.reasons))
    .slice(0, RADIO_TOP_UP);
  const reasons = { ...station.reasons };
  let added = 0;
  for (const candidate of fresh) {
    const outcome = await exclusive(async () => {
      if (!live()) return "stopped";
      try {
        await graphql(ADD, { mediaID: candidate.mediaID, expectedProfileID: station.profileID });
        return "added";
      } catch {
        return "skipped";
      }
    });
    if (outcome === "stopped") break;
    if (outcome === "added") {
      reasons[candidate.mediaID] = candidate.explanation;
      added++;
    }
  }
  if (added && live() && active) {
    active.station = {
      ...station,
      tuning: nextTuning,
      reasons,
      discoveryIDs:
        nextTuning.shuffleMode === "discovery"
          ? [...(station.discoveryIDs ?? []), ...extractDiscoveryIDs(fresh)]
          : station.discoveryIDs,
    };
    notify();
  }
  return added;
}

function appendUniqueID(list: readonly string[] | undefined, id: string, cap = 20): string[] {
  const next = (list ?? []).filter((item) => item !== id);
  next.push(id);
  return next.slice(-cap);
}

/**
 * Re-ranks upcoming tracks in-place using live Vibe Tuner, Guest DJ, or
 * More/Less feedback without interrupting the currently playing item.
 */
export async function steerActiveRadio(
  station: RadioStation,
  patch: Partial<RadioTuning>,
  upcomingMediaIDs: readonly string[],
  currentMediaID: string,
): Promise<boolean> {
  const mine = generation;
  const live = () => generation === mine && current() === station;
  if (!live()) return false;

  const nextTuning: RadioTuning = { ...(station.tuning ?? {}), ...patch };
  const excludeMediaIDs = currentMediaID ? [currentMediaID] : undefined;
  const { candidates } = await generate(
    {
      ...station,
      rules: { ...station.rules, excludeQueued: false, excludeMediaIDs },
      tuning: nextTuning,
    },
    randomSeed(),
  );
  if (!live()) return false;

  const nextIDs = candidates
    .map((c) => c.mediaID)
    .filter((id) => id && id !== currentMediaID)
    .slice(0, 30);

  return exclusive(async () => {
    if (!live()) return false;
    for (const oldID of upcomingMediaIDs) {
      if (!oldID || oldID === currentMediaID) continue;
      try {
        await graphql(REMOVE, { mediaID: oldID, expectedProfileID: station.profileID });
      } catch {
        // Ignore items already removed concurrently.
      }
    }
    if (!live()) return false;
    if (nextIDs.length > 0) {
      await graphql(ADD_MANY_NEXT, { mediaIDs: nextIDs, expectedProfileID: station.profileID });
    }
    if (!live() || !active) return false;
    const reasons = { ...station.reasons };
    for (const c of candidates) {
      reasons[c.mediaID] = c.explanation;
    }
    active.station = {
      ...station,
      tuning: nextTuning,
      reasons,
      discoveryIDs:
        nextTuning.shuffleMode === "discovery" ? extractDiscoveryIDs(candidates) : undefined,
    };
    notify();
    return true;
  });
}

/** Marks a discovery track as kept (positive signal + removes swap badge). */
export function keepDiscoveryTrack(station: RadioStation, mediaID: string): void {
  if (!mediaID || current() !== station || !active) return;
  const preferMediaIDs = appendUniqueID(station.tuning?.preferMediaIDs, mediaID);
  const discoveryIDs = (station.discoveryIDs ?? []).filter((id) => id !== mediaID);
  active.station = {
    ...station,
    tuning: { ...(station.tuning ?? {}), preferMediaIDs },
    discoveryIDs,
  };
  notify();
}

/** Swaps out a discovery track (negative signal + re-ranks upcoming tracks). */
export async function swapDiscoveryTrack(
  station: RadioStation,
  mediaID: string,
  upcomingMediaIDs: readonly string[],
  currentMediaID: string,
): Promise<boolean> {
  if (!mediaID) return false;
  const avoidMediaIDs = appendUniqueID(station.tuning?.avoidMediaIDs, mediaID);
  return steerActiveRadio(station, { avoidMediaIDs }, upcomingMediaIDs, currentMediaID);
}

/** Records an early skip (< 20s) when skipping a track in an active Station. */
export async function recordEarlySkip(
  station: RadioStation,
  mediaID: string,
  elapsedSeconds: number,
  upcomingMediaIDs: readonly string[],
  currentMediaID: string,
): Promise<boolean> {
  if (!mediaID || elapsedSeconds <= 0 || elapsedSeconds >= RADIO_EARLY_SKIP_SECONDS) {
    return false;
  }
  const earlySkipMediaIDs = appendUniqueID(station.tuning?.earlySkipMediaIDs, mediaID);
  return steerActiveRadio(station, { earlySkipMediaIDs }, upcomingMediaIDs, currentMediaID);
}

// --- Saved Stations & Playlist Materialization ------------------------------

export async function fetchSavedStations(
  libraryID: string,
  signal?: AbortSignal,
): Promise<SavedStation[]> {
  if (!libraryID) return [];
  const data = await graphql<{ stations: SavedStation[] | null }>(
    STATIONS_QUERY,
    { libraryID },
    signal,
  );
  return data.stations ?? [];
}

export async function saveStation(input: {
  libraryID: string;
  name: string;
  seedKind: RadioSeedKind;
  seedID: string;
  rules?: RadioRules;
  tuning?: RadioTuning;
}): Promise<SavedStation> {
  const data = await graphql<{ stationSave: SavedStation }>(STATION_SAVE, {
    libraryID: input.libraryID,
    name: input.name.trim(),
    seedJSON: JSON.stringify({ kind: input.seedKind, id: input.seedID }),
    rulesJSON: rulesJSON(input.rules ?? {}),
    tuningJSON: serializeTuning(input.tuning) || "{}",
  });
  return data.stationSave;
}

export async function deleteSavedStation(id: string): Promise<void> {
  await graphql(STATION_DELETE, { id });
}

export async function saveStationPlaylist(
  libraryID: string,
  name: string,
  mediaIDs: readonly string[],
): Promise<string> {
  const created = await createCollection({ libraryID, name: name.trim() });
  if (mediaIDs.length > 0) {
    await addCollectionMedia(created.id, [...new Set(mediaIDs)]);
  }
  return created.id;
}

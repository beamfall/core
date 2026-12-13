import { useSyncExternalStore } from "react";
import { useExperienceLens } from "@/components/chrome/experienceLens";
import { getIdentityEpochSignal, graphql, graphqlErrorHasReason } from "@/lib/api";
import { useManifest } from "@/lib/sessionContext";
import { type PlayModes, upcomingItems } from "../player/nowPlaying";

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

// Radio (CORE-2772): a Station started from one Media or one Entity fills the
// Profile's Play Queue with related Media and keeps topping it up while it
// plays. The server's Station generator picks the Media and says why each was
// picked; this module starts a Station, remembers it for the Profile that
// started it, and adds more when the queue runs low. The queue itself stays the
// server's Play Queue, so the player walks it the usual way.
//
// The Station lives in memory only and belongs to the identity epoch that
// started it: a relock, Reveal change, Profile switch or reload drops it, so
// no title or reason outlives the access that produced it.

/** What a Station starts from: one Media item, or one Entity (a person, container or category). */
export type RadioSeedKind = "media" | "entity";

/** Hard Station rules: only Media from these decades, only Media credited to one of these Entities. */
export interface RadioRules {
  decades?: number[];
  anyEntityIDs?: string[];
}

interface ServerRules extends RadioRules {
  excludeQueued?: boolean;
}

export interface RadioStation {
  profileID: string;
  seedKind: RadioSeedKind;
  seedID: string;
  rules: RadioRules;
  /** Titles of the Entities the rules name, for the player's tuning. */
  ruleTitles?: Record<string, string>;
  /** The server's reason for each Media it queued, by Media ID. */
  reasons: Record<string, string>;
}

interface Candidate {
  mediaID: string;
  title: string;
  explanation: string;
}

const GENERATE = `query RadioGenerate($seedKind: String!, $seedID: String!, $seed: String, $rulesJSON: String) {
  stationGenerate(seedKind: $seedKind, seedID: $seedID, seed: $seed, rulesJSON: $rulesJSON) {
    candidates { mediaID title explanation }
    explanation
  }
}`;
const START = `mutation RadioStart($seedKind: String!, $seedID: String!, $seed: String, $rulesJSON: String, $confirmReplace: Boolean, $expectedProfileID: String) {
  stationStart(seedKind: $seedKind, seedID: $seedID, seed: $seed, rulesJSON: $rulesJSON, confirmReplace: $confirmReplace, expectedProfileID: $expectedProfileID) { id }
}`;
const ADD = `mutation RadioAdd($mediaID: String!, $expectedProfileID: String) {
  queueAdd(mediaID: $mediaID, expectedProfileID: $expectedProfileID) { id }
}`;

/** At most this many Media are added per top-up, so one top-up stays a few requests. */
export const RADIO_TOP_UP = 10;
/** A top-up starts when this few playable items remain after the current one. */
export const RADIO_LOW_WATER = 5;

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
  if (rules.excludeQueued) cleaned.excludeQueued = true;
  return JSON.stringify(cleaned);
}

type StationSeed = Pick<RadioStation, "seedKind" | "seedID"> & { rules: ServerRules };

async function generate(station: StationSeed, seed: string) {
  const data = await graphql<{ stationGenerate: { candidates: Candidate[]; explanation: string } }>(
    GENERATE,
    {
      seedKind: station.seedKind,
      seedID: station.seedID,
      seed,
      rulesJSON: rulesJSON(station.rules),
    },
  );
  return data.stationGenerate;
}

// --- The active Station, one per browser tab, in memory only ---------------

interface Active {
  station: RadioStation;
  epoch: AbortSignal | undefined;
}

let active: Active | null = null;
// Bumped whenever the active Station changes (start lands, stop, epoch end);
// a top-up or start that sees it change makes no further queue write.
let generation = 0;
// Bumped when a start is asked for; an older start that sees it change is overtaken.
let startSeq = 0;
let stops = 0;
// This tab's radio queue writes run one at a time, each checking it is still
// wanted when its turn comes: a start never interleaves with a top-up's add,
// and an overtaken start or a superseded top-up writes nothing.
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

// Builds before the Station moved to memory kept it in sessionStorage; clear
// what they left so no title outlives this tab's identity.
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
    // The identity that started the Station ended: forget it, fail closed.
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

// --- Start and top up -------------------------------------------------------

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
  rules?: RadioRules;
  ruleTitles?: Record<string, string>;
  confirmReplace?: boolean;
}

/**
 * Starts a Station into the Profile's Play Queue. A queue that already holds
 * the listener's own items is replaced only with confirmReplace; without it
 * the result asks for confirmation and nothing changes. The playing Station
 * keeps playing until this one lands, so a retune that needs confirming keeps
 * it. A stop, a newer start or an identity change first cancels this start:
 * it writes nothing. Once the server has answered the replace, the queue is
 * no longer the old Station's: it ends, and this one starts unless a stop or
 * an identity change came first.
 */
export async function startRadio(input: RadioStartInput): Promise<RadioStartResult> {
  const station = { seedKind: input.seedKind, seedID: input.seedID, rules: input.rules ?? {} };
  const mineStart = ++startSeq;
  const mineStop = stops;
  const epoch = getIdentityEpochSignal();
  const stopped = () =>
    stops !== mineStop || getIdentityEpochSignal() !== epoch || !!epoch?.aborted;
  const overtaken = () => startSeq !== mineStart || stopped();
  // The same seed makes the preview and the started window identical, so the
  // preview's reasons describe what was queued; the server's reply says which.
  const seed = randomSeed();
  const preview = await generate(station, seed);
  if (overtaken()) return { status: "cancelled" };
  if (!preview.candidates.length) return { status: "empty", message: preview.explanation };
  return exclusive(async (): Promise<RadioStartResult> => {
    if (overtaken()) return { status: "cancelled" };
    let queued: { id: string }[];
    try {
      const data = await graphql<{ stationStart: { id: string }[] }>(START, {
        seedKind: station.seedKind,
        seedID: station.seedID,
        seed,
        rulesJSON: rulesJSON(station.rules),
        confirmReplace: input.confirmReplace ?? false,
        expectedProfileID: input.profileID,
      });
      queued = data.stationStart ?? [];
    } catch (error) {
      if (graphqlErrorHasReason(error, "QUEUE_REPLACE_UNCONFIRMED")) {
        return overtaken() ? { status: "cancelled" } : { status: "needs-confirm" };
      }
      // The replace may have landed without its reply; fail closed.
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
    const started: RadioStation = {
      ...station,
      profileID: input.profileID,
      ruleTitles: input.ruleTitles,
      reasons,
    };
    // Inside the write turn, so the old Station's next add sees it ended. A
    // newer start still waiting does not undo this: the queue holds this one.
    setActive(started, epoch);
    return { status: "started", firstMediaID: queued[0].id, station: started };
  });
}

/**
 * Adds up to RADIO_TOP_UP related Media the queue does not hold yet, and
 * returns how many were added. The server leaves out what is already queued
 * before it samples, so each top-up reaches further than the last. A stop,
 * retune or identity change while this runs stops it before its next write,
 * and a retune's replace waits for an add already sent.
 */
export async function topUpRadio(station: RadioStation, queued: ReadonlySet<string>) {
  const mine = generation;
  const live = () => generation === mine && current() === station;
  if (!live()) return 0;
  const { candidates } = await generate(
    { ...station, rules: { ...station.rules, excludeQueued: true } },
    randomSeed(),
  );
  // Media the Station already queued count as queued even before the queue is read again.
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
        // A locked or removed item is skipped; the rest still join the queue.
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
    // The same Station, now naming why its new items were picked.
    active.station = { ...station, reasons };
    notify();
  }
  return added;
}

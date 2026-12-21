// Canonical per-Profile client preference keys and their value conventions
// (ADR-0082 viewer-resident self-service prefs over the generic
// profile_client_prefs seam, ADR-0014). This is the single source of truth for
// the key namespace so the Profile Settings page (writer) and any future client
// consumer (e.g. the web player reading auto-skip) agree byte-for-byte with the
// server conventions in graph_autoskip.go / graph_enrichment.go.
//
// Boolean values follow the server's existing convention (graph_autoskip.go):
// the string "on" means true; an absent key or any other value means false.
// Storing an empty value clears the key server-side (graph.setClientPref).
//
// ADR-0193 Decision 2/5 adds the fourth auto-skip key, autoskip.ad, for the `ad`
// skip-segment kind. It is keyed on the KIND ALONE, exactly like the other three:
// detection flavor (inserted / host-read) never reaches a client, so one `ad`
// kind means one `autoskip.ad` boolean.
//
// RESERVED, NOT IMPLEMENTED (ADR-0193 Decision 2): `sponsor` is a non-binding
// placeholder, not a live segment kind, so there is deliberately no
// autoskip.sponsor key here and no branch reading one. Its ANTICIPATED
// initialization — autoskip.sponsor resolving to the autoskip.ad value by
// READ-TIME FALLBACK when the key is absent, never a backfill write — is a
// recorded contract only, matching graph_autoskip.go. It is not code on either
// side of the seam.

import type { ClientPref } from "@/lib/graphql/types";
import { INTERFACE_LANGUAGE_PREF_KEY } from "@/lib/i18n";
import { THEME_PREF_KEYS } from "@/lib/theme/runtime";
import type { PlayerSpecSkip } from "./playerSpec";

/** Canonical clientPref keys. Mirror the server's namespaced keys exactly. */
export const PREF_KEYS = {
  channelAny: "web.channels.any",
  interfaceLanguage: INTERFACE_LANGUAGE_PREF_KEY, // CORE-2124: an offered locale tag.
  autoSkipIntro: "autoskip.intro",
  autoSkipRecap: "autoskip.recap",
  autoSkipCredits: "autoskip.credits",
  autoSkipAd: "autoskip.ad",
  recommendOptIn: "recommend.opt-in",
  playbackSpeedDefault: "playback.speed-default",
  trimSilence: "playback.trim-silence",
  gaplessPlayback: "playback.gapless",
  skipInterval: "playback.skip-interval", // Legacy symmetric choice and collection overrides.
  skipBack: "playback.skip-back",
  skipForward: "playback.skip-forward",
  smartRewind: "playback.smart-rewind",
  downstreamAudio: "playback.downstream-audio",
  reduceMotion: "a11y.reduce-motion",
  // Pre-play queue opt-in and suggested-item count (CORE-1701, graph_preplay.go).
  prePlayEnabled: "preplay.enabled",
  prePlayExtras: "preplay.extras",
  // Subtitle appearance (CORE-1681); values and defaults live in subtitleAppearance.ts.
  subtitleSize: "subtitle.size",
  subtitleBackground: "subtitle.background",
  subtitleFont: "subtitle.font",
  subtitleColor: "subtitle.color",
  subtitleOpacity: "subtitle.opacity",
  subtitleEdge: "subtitle.edge",
  subtitlePosition: "subtitle.position",
  stillWatchingAfter: "stillwatching.after",
  // Hide finished Media from catalog shelves and library browse (CORE-2836, profile_hide_watched.go).
  hideWatched: "profile.hide-watched",
  // Spoiler guard off (CORE-3057): "on" shows unplayed children's stills and
  // summaries; absent keeps them hidden. Per-container reveals add
  // ".container.<id>" (spoilerGuard.ts).
  showUnplayedDetails: "profile.show-unplayed-details",
  // Automatically reclaim watched Offline Packs for this profile.
  offlinePackReclaimWatched: "profile.offline-pack-reclaim-watched",
  // Theme preset, accent seed and selected saved theme (CORE-1179, CORE-1184, ADR-0231 D6/D10);
  // the scheme stays on the device.
  themePreset: THEME_PREF_KEYS.preset,
  themeAccent: THEME_PREF_KEYS.accent,
  themeSelected: THEME_PREF_KEYS.selected,
  // Experience Lens startup behavior and last active mode per Profile.
  experienceLaunch: "web.experience-launch",
  experienceLastMode: "web.experience-last-mode",
  // Track IDs marked "Always skip" for automatic queue skipping (per-Profile).
  alwaysSkipTracks: "player.alwaysSkipTracks",
} as const;

export type PrefKey = (typeof PREF_KEYS)[keyof typeof PREF_KEYS];

/** The "on"/absent boolean convention shared with graph_autoskip.go. */
export const PREF_ON = "on";

/** The playback-speed default options Profile Settings offers (advisory, client-owned). */
export const PLAYBACK_SPEEDS = ["1", "1.25", "1.5", "1.75", "2"] as const;
/**
 * A stored speed in canonical form: any multiple of 0.05 from 0.5 to 3
 * (CORE-2960), so a speed chosen on the audio stage's slider is honoured.
 */
export type PlaybackSpeed = string;
export const PLAYBACK_SPEED_DEFAULT: PlaybackSpeed = "1";
export const PLAYBACK_SPEED_MIN = 0.5;
export const PLAYBACK_SPEED_MAX = 3;

/** A stored speed in canonical form ("1.25", "2.5"), or "" when malformed or out of range. */
export function parsePlaybackSpeed(raw: string | undefined): PlaybackSpeed | "" {
  if (!raw || !/^\d+(\.\d+)?$/.test(raw)) return "";
  const value = Number(raw);
  if (!(value >= PLAYBACK_SPEED_MIN && value <= PLAYBACK_SPEED_MAX)) return "";
  return String(value);
}

/**
 * The speed override for one container Entity (an album, a series, a book):
 * a generic parent key, so every kind of collection shares it. "" when the
 * Entity id would push the key past the server's 200-character limit.
 */
export function containerSpeedKey(entityID: string): string {
  if (!entityID) return "";
  const key = `playback.speed.container.${encodeURIComponent(entityID)}`;
  return key.length <= 200 ? key : "";
}
/**
 * The speed one Profile keeps for one Media item, such as an audiobook
 * (CORE-3012): it outranks the container override and the Profile default, so
 * every client of the Profile resumes that item at the same speed. "" when the
 * Media id would push the key past the server's 200-character limit.
 */
export function mediaSpeedKey(mediaID: string): string {
  if (!mediaID) return "";
  const key = `playback.speed.media.${encodeURIComponent(mediaID)}`;
  return key.length <= 200 ? key : "";
}
/** The offset choices (seconds) the container skip menus offer; any stored 1..MAX is honoured. */
export const CONTAINER_SKIP_CHOICES = [0, 5, 10, 15, 30, 45, 60, 90] as const;
export const CONTAINER_SKIP_MAX = 600;
export type ContainerSkipEdge = "first" | "last";

/**
 * The seconds skipped at the start or end of every item of one container
 * Entity (CORE-3670), stored beside its speed in the Profile's own
 * preferences so it follows the listener across devices. "" when the Entity
 * id would push the key past the server's 200-character limit.
 */
export function containerSkipKey(edge: ContainerSkipEdge, entityID: string): string {
  if (!entityID) return "";
  const key = `playback.skip-${edge}.container.${encodeURIComponent(entityID)}`;
  return key.length <= 200 ? key : "";
}

/** A stored offset as whole seconds: 0 when absent, malformed or out of 1..MAX. */
export function parseContainerSkip(raw: string | undefined): number {
  if (!raw || !/^\d{1,4}$/.test(raw)) return 0;
  const value = Number(raw);
  return value >= 1 && value <= CONTAINER_SKIP_MAX ? value : 0;
}
export const SKIP_INTERVALS = ["10", "15", "30", "45", "60"] as const;
export type SkipInterval = (typeof SKIP_INTERVALS)[number];
export const SKIP_INTERVAL_DEFAULT = "default";
export type SkipChoice = SkipInterval | typeof SKIP_INTERVAL_DEFAULT;
export const DOWNSTREAM_AUDIO_MODES = ["stereo", "surround"] as const;
export type DownstreamAudioMode = (typeof DOWNSTREAM_AUDIO_MODES)[number];
export const DOWNSTREAM_AUDIO_DEFAULT: DownstreamAudioMode = "stereo";
/** Suggested pre-play item counts; the server clamps any stored value to 0..10. */
export const PRE_PLAY_EXTRAS = ["0", "1", "2", "3", "4", "5"] as const;
export type PrePlayExtras = (typeof PRE_PLAY_EXTRAS)[number];
export const PRE_PLAY_EXTRAS_DEFAULT: PrePlayExtras = "2";

// "Are you still watching?" (CORE-1689, docs/still-watching/README.md): ask
// after this many items in a row started by the Up Next countdown. The stored
// value is "1".."10" or "off"; absent or malformed means the default. Every
// client parses the same key the same way.
export const STILL_WATCHING_OFF = "off";
export const STILL_WATCHING_DEFAULT = 3;
export const STILL_WATCHING_MAX = 10;
/** The choices the settings page offers; any stored 1..10 is still honoured. */
export const STILL_WATCHING_OPTIONS = ["off", "1", "2", "3", "4", "5"] as const;

/** The resolved, typed self-service preference set for one Profile. */
export interface ViewerPreferences {
  autoSkipIntro: boolean;
  autoSkipRecap: boolean;
  autoSkipCredits: boolean;
  autoSkipAd: boolean;
  recommendOptIn: boolean;
  reduceMotion: boolean;
  /** Leave finished Media out of catalog shelves and library browse (CORE-2836). */
  hideWatched: boolean;
  /** Show unplayed children's stills and summaries: the spoiler guard is off (CORE-3057). */
  showUnplayedDetails: boolean;
  /** Automatically reclaim watched Offline Packs for this profile. */
  offlinePackReclaimWatched: boolean;
  playbackSpeed: PlaybackSpeed;
  trimSilence: boolean;
  gaplessPlayback: boolean;
  skipBack: SkipChoice;
  skipForward: SkipChoice;
  smartRewind: boolean;
  downstreamAudio: DownstreamAudioMode;
  /** Autoplayed items in a row before the prompt; 0 means never ask. */
  stillWatchingAfter: number;
  prePlayEnabled: boolean;
  prePlayExtras: PrePlayExtras;
}

function bool(map: Map<string, string>, key: string): boolean {
  return map.get(key) === PREF_ON;
}

function downstreamAudio(map: Map<string, string>): DownstreamAudioMode {
  const raw = map.get(PREF_KEYS.downstreamAudio);
  return (DOWNSTREAM_AUDIO_MODES as readonly string[]).includes(raw ?? "")
    ? (raw as DownstreamAudioMode)
    : DOWNSTREAM_AUDIO_DEFAULT;
}

/** Parse the stillwatching.after value: 0 for "off", 1..10, else the default. */
export function parseStillWatchingAfter(raw: string | undefined): number {
  if (raw === STILL_WATCHING_OFF) return 0;
  // Exactly "1".."10": no whitespace, sign or leading zero, as every client parses it.
  if (raw === undefined || !/^(10|[1-9])$/.test(raw)) return STILL_WATCHING_DEFAULT;
  return Number(raw);
}

function prePlayExtras(map: Map<string, string>): PrePlayExtras {
  const raw = map.get(PREF_KEYS.prePlayExtras)?.trim();
  return (PRE_PLAY_EXTRAS as readonly string[]).includes(raw ?? "")
    ? (raw as PrePlayExtras)
    : PRE_PLAY_EXTRAS_DEFAULT;
}

function speed(map: Map<string, string>): PlaybackSpeed {
  return parsePlaybackSpeed(map.get(PREF_KEYS.playbackSpeedDefault)) || PLAYBACK_SPEED_DEFAULT;
}

export type SkipDirection = "back" | "forward";

const SKIP_INTERVAL_STORAGE_PREFIX = "beamfall.skipInterval.";

function skipStorageKey(profileID: string, direction: SkipDirection): string {
  return `${SKIP_INTERVAL_STORAGE_PREFIX}${profileID || "default"}.${direction}`;
}

/** Loads the per-profile skip interval override cached in localStorage, or "" when absent/invalid. */
export function loadStoredSkipInterval(
  profileID: string,
  direction: SkipDirection,
): SkipInterval | "" {
  try {
    const raw = window.localStorage.getItem(skipStorageKey(profileID, direction));
    return parseSkipInterval(raw ?? undefined);
  } catch {
    return "";
  }
}

/** Persists a per-profile skip interval choice in localStorage ("10".."60", or "" to clear). */
export function saveStoredSkipInterval(
  profileID: string,
  direction: SkipDirection,
  value: SkipInterval | "",
): void {
  try {
    const key = skipStorageKey(profileID, direction);
    if (value) window.localStorage.setItem(key, value);
    else window.localStorage.removeItem(key);
  } catch {
    // Remembering the choice locally is optional.
  }
}

export function parseSkipInterval(value: string | undefined): SkipInterval | "" {
  return (SKIP_INTERVALS as readonly string[]).includes(value ?? "") ? (value as SkipInterval) : "";
}

function skipChoice(value: string | undefined, legacy: SkipInterval | ""): SkipChoice {
  if (value === SKIP_INTERVAL_DEFAULT) return value;
  return parseSkipInterval(value) || legacy || SKIP_INTERVAL_DEFAULT;
}

export function skipIntervalOverrideKey(showID: string): string {
  return `${PREF_KEYS.skipInterval}.show.${encodeURIComponent(showID)}`;
}

export function skipIntervalOverrideValue(prefs: ClientPref[], showID: string): SkipInterval | "" {
  return parseSkipInterval(
    prefs.find((pref) => pref.key === skipIntervalOverrideKey(showID))?.value,
  );
}

/**
 * resolvePreferences folds a raw clientPrefs list into the typed preference
 * set. Missing and unrecognized values use the default for each preference.
 */
export function resolvePreferences(prefs: ClientPref[]): ViewerPreferences {
  const map = new Map(prefs.map((p) => [p.key, p.value]));
  const legacySkip = parseSkipInterval(map.get(PREF_KEYS.skipInterval));
  return {
    autoSkipIntro: bool(map, PREF_KEYS.autoSkipIntro),
    autoSkipRecap: bool(map, PREF_KEYS.autoSkipRecap),
    autoSkipCredits: bool(map, PREF_KEYS.autoSkipCredits),
    autoSkipAd: bool(map, PREF_KEYS.autoSkipAd),
    recommendOptIn: bool(map, PREF_KEYS.recommendOptIn),
    reduceMotion: bool(map, PREF_KEYS.reduceMotion),
    hideWatched: bool(map, PREF_KEYS.hideWatched),
    showUnplayedDetails: bool(map, PREF_KEYS.showUnplayedDetails),
    offlinePackReclaimWatched: bool(map, PREF_KEYS.offlinePackReclaimWatched),
    playbackSpeed: speed(map),
    trimSilence: bool(map, PREF_KEYS.trimSilence),
    gaplessPlayback: map.get(PREF_KEYS.gaplessPlayback) !== "off",
    skipBack: skipChoice(map.get(PREF_KEYS.skipBack), legacySkip),
    skipForward: skipChoice(map.get(PREF_KEYS.skipForward), legacySkip),
    smartRewind: map.get(PREF_KEYS.smartRewind) !== "off",
    downstreamAudio: downstreamAudio(map),
    stillWatchingAfter: parseStillWatchingAfter(map.get(PREF_KEYS.stillWatchingAfter)),
    prePlayEnabled: bool(map, PREF_KEYS.prePlayEnabled),
    prePlayExtras: prePlayExtras(map),
  };
}

/**
 * Resolve both directions for the current item, honoring the existing collection override. A
 * direction left at "default" takes the item's Player Spec skip pair (ADR-0246), so the 15/30 s
 * podcast and audiobook defaults come from the spec, not from a constant here.
 */
export function resolveSkipIntervals(
  prefs: Pick<ViewerPreferences, "skipBack" | "skipForward">,
  specSkip: PlayerSpecSkip,
  collectionOverride: SkipInterval | "",
): { skipBack: number; skipForward: number } {
  const pick = (choice: string, specDefault: number) =>
    Number(collectionOverride || (choice === SKIP_INTERVAL_DEFAULT ? specDefault : choice));
  return {
    skipBack: pick(prefs.skipBack, specSkip.back),
    skipForward: pick(prefs.skipForward, specSkip.forward),
  };
}

/** Encode a boolean preference to its stored value ("on" or "" to clear). */
export function encodeBool(on: boolean): string {
  return on ? PREF_ON : "";
}

/** Encode an opt-out boolean preference ("off" when disabled, "" to clear at default true). */
export function encodeGaplessPlayback(on: boolean): string {
  return on ? "" : "off";
}

import type { PlaybackMarker } from "@/lib/graphql/types";
import type { StringKey } from "@/strings";
import { codecName } from "../player/streamTracks";
import {
  hdrName,
  type PlaybackInfo,
  type PlaybackNext,
  type PlaybackRendition,
  type PlaybackStream,
} from "./playback";

// Pure transport model helpers, ported faithfully from the vanilla
// internal/web/static/player-transport.js. These are the browser-free core of
// the custom transport (ADR-0007 transport spec): time formatting, the marker
// strip / skip-segment model, the trickplay tile lookup, resume position, and
// the Up Next trigger. The React player renders off these models.

const DEFAULT_TRICKPLAY_COLUMNS = 10;
const DEFAULT_TRICKPLAY_ROWS = 10;
const DEFAULT_TRICKPLAY_INTERVAL = 10;
const DEFAULT_TRICKPLAY_TILE_WIDTH = 320;
const DEFAULT_TRICKPLAY_TILE_HEIGHT = 180;

const SKIPPABLE_SEGMENT_KINDS = new Set([
  "intro",
  "recap",
  "credits",
  "ad",
  "commercial",
  "intermission",
]);

function finiteNumber(value: unknown, fallback = 0): number {
  const number = Number(value);
  return Number.isFinite(number) ? number : fallback;
}

// --- Trickplay sprite-sheet manifest (ADR-0033) ---------------------------

/** The trickplay sprite manifest shape the server serves (320w tiles, 10×10). */
export interface TrickplayManifest {
  intervalSeconds?: number;
  interval?: number;
  columns?: number;
  rows?: number;
  tileWidth?: number;
  tileHeight?: number;
  sheets?: string[];
}

export interface TrickplayTile {
  sheetIndex: number;
  sheet: string;
  index: number;
  cell: number;
  row: number;
  column: number;
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Resolves the sprite tile for a scrub position; null when out of range. */
// The trickplay manifest URL is usually root-relative (`/api/media/assets/<token>/trickplay.json`),
// so resolve it against the page first; sheet names are relative to the manifest.
export function resolveTrickplaySheetURL(sheet: string, manifestURL: string): string {
  try {
    const page = typeof window === "undefined" ? undefined : window.location.href;
    return new URL(sheet, new URL(manifestURL, page)).href;
  } catch {
    return sheet;
  }
}

export function resolveTrickplayTile(
  manifest: TrickplayManifest | null,
  timeSeconds: number,
): TrickplayTile | null {
  if (!manifest) {
    return null;
  }
  const interval = Math.max(
    1,
    finiteNumber(manifest.intervalSeconds || manifest.interval, DEFAULT_TRICKPLAY_INTERVAL),
  );
  const columns = Math.max(1, finiteNumber(manifest.columns, DEFAULT_TRICKPLAY_COLUMNS));
  const rows = Math.max(1, finiteNumber(manifest.rows, DEFAULT_TRICKPLAY_ROWS));
  const cellsPerSheet = columns * rows;
  const tileWidth = Math.max(1, finiteNumber(manifest.tileWidth, DEFAULT_TRICKPLAY_TILE_WIDTH));
  const tileHeight = Math.max(1, finiteNumber(manifest.tileHeight, DEFAULT_TRICKPLAY_TILE_HEIGHT));
  const sheets = Array.isArray(manifest.sheets) ? manifest.sheets : [];
  const index = Math.max(0, Math.floor(finiteNumber(timeSeconds) / interval));
  const sheetIndex = Math.floor(index / cellsPerSheet);
  const sheet = sheets[sheetIndex];
  if (!sheet) {
    return null;
  }
  const cell = index % cellsPerSheet;
  const row = Math.floor(cell / columns);
  const column = cell % columns;
  return {
    sheetIndex,
    sheet,
    index,
    cell,
    row,
    column,
    x: column * tileWidth,
    y: row * tileHeight,
    width: tileWidth,
    height: tileHeight,
  };
}

// --- Time formatting ------------------------------------------------------

export function formatClockTime(seconds: number): string {
  const total = Math.max(0, Math.floor(finiteNumber(seconds)));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const remainingSeconds = total % 60;
  const two = (value: number) => String(value).padStart(2, "0");
  if (hours > 0) {
    return `${hours}:${two(minutes)}:${two(remainingSeconds)}`;
  }
  return `${minutes}:${two(remainingSeconds)}`;
}

/**
 * playbackDurationSeconds is the length the transport shows and seeks within.
 * The server's probed duration wins when it is known: a live transcode's
 * `video.duration` only covers what has been encoded so far, so trusting it
 * makes the scrubber shrink and the remaining time collapse. The stream's
 * own duration is the fallback (and wins if it is somehow longer, so a seek
 * target is never clamped short of real media).
 */
export function playbackDurationSeconds(
  serverSeconds: number | undefined,
  streamSeconds: number,
): number {
  const server = finiteNumber(serverSeconds ?? 0);
  const stream = finiteNumber(streamSeconds);
  return Math.max(server > 0 ? server : 0, stream > 0 ? stream : 0);
}

/**
 * The remaining clock counts down whole seconds from the same position the elapsed clock and
 * the scrubber read, so the two labels always add up to the displayed duration: elapsed floors
 * and remaining is the floored duration minus the floored elapsed time. Flooring both sides
 * separately showed "0:01 / -0:00" at 1.5s into a 2s item (CORE-4510).
 */
export function formatRemainingTime(currentSeconds: number, durationSeconds: number): string {
  const duration = Math.max(0, Math.floor(finiteNumber(durationSeconds)));
  const elapsed = Math.max(0, Math.floor(finiteNumber(currentSeconds)));
  return `-${formatClockTime(Math.max(0, duration - elapsed))}`;
}

/**
 * scrubberPosition is the one source the scrubber's fill, thumb value and both
 * time labels read (CORE-4510): the position clamped into [0, duration], so a
 * position past a shrinking or not-yet-known duration cannot make the labels
 * and the bar disagree.
 */
export interface ScrubberPosition {
  seconds: number;
  percent: number;
  elapsedLabel: string;
  remainingLabel: string;
}

export function scrubberPosition(
  positionSeconds: number,
  durationSeconds: number,
): ScrubberPosition {
  const duration = Math.max(0, finiteNumber(durationSeconds));
  const seconds = Math.min(Math.max(0, finiteNumber(positionSeconds)), duration);
  return {
    seconds,
    percent: duration > 0 ? (seconds / duration) * 100 : 0,
    elapsedLabel: formatClockTime(seconds),
    remainingLabel: formatRemainingTime(seconds, duration),
  };
}

/** The catalog lookup the spoken time is built from (useT's signature). */
export type TransportTranslate = (
  key: StringKey,
  values?: Record<string, string | number>,
) => string;

function spokenDuration(seconds: number, t: TransportTranslate): string {
  const total = Math.max(0, Math.floor(finiteNumber(seconds)));
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const remainingSeconds = total % 60;
  const parts: string[] = [];
  if (hours) parts.push(t("playbackSpokenHours", { count: hours }));
  if (minutes) parts.push(t("playbackSpokenMinutes", { count: minutes }));
  if (remainingSeconds || !parts.length) {
    parts.push(t("playbackSpokenSeconds", { count: remainingSeconds }));
  }
  return parts.join(" ");
}

/** The screen-reader time announcement for the scrubber slider (a11y gate), in the viewer's language. */
export function formatAriaTime(
  currentSeconds: number,
  durationSeconds: number,
  t: TransportTranslate,
): string {
  return t("playbackSpokenPosition", {
    position: spokenDuration(currentSeconds, t),
    duration: spokenDuration(durationSeconds, t),
  });
}

// --- Marker strip + skip segment (ADR-0033 markers) -----------------------

export interface MarkerTick {
  title: string;
  segmentKind: string;
  startSeconds: number;
  leftPercent: number;
}

export interface MarkerRange {
  title: string;
  segmentKind: string;
  startSeconds: number;
  endSeconds: number;
  leftPercent: number;
  widthPercent: number;
  skippable: boolean;
}

export interface MarkerSkip {
  title: string;
  segmentKind: string;
  endSeconds: number;
}

export interface MarkerStripModel {
  ticks: MarkerTick[];
  ranges: MarkerRange[];
  skip: MarkerSkip | null;
}

function markerTitle(marker: PlaybackMarker): string {
  return marker.title || marker.segmentKind || "";
}

function markerPercent(seconds: number, durationSeconds: number): number {
  if (!durationSeconds) {
    return 0;
  }
  return Math.max(0, Math.min(100, (seconds / durationSeconds) * 100));
}

export function buildMarkerStripModel(
  markers: PlaybackMarker[],
  options: { durationSeconds?: number; currentTimeSeconds?: number } = {},
): MarkerStripModel {
  const durationSeconds = Math.max(0, finiteNumber(options.durationSeconds));
  const currentTimeSeconds = Math.max(0, finiteNumber(options.currentTimeSeconds));
  const ticks: MarkerTick[] = [];
  const ranges: MarkerRange[] = [];
  let skip: MarkerSkip | null = null;
  for (const marker of markers || []) {
    const startSeconds = finiteNumber(marker.startSeconds);
    const endSeconds =
      marker.endSeconds === undefined || marker.endSeconds === null
        ? 0
        : finiteNumber(marker.endSeconds);
    const segmentKind = marker.segmentKind || "";
    const hasSegmentKind = segmentKind.trim() !== "";
    const title = markerTitle(marker);
    if (hasSegmentKind && endSeconds > startSeconds) {
      const skippable = SKIPPABLE_SEGMENT_KINDS.has(segmentKind);
      ranges.push({
        title,
        segmentKind,
        startSeconds,
        endSeconds,
        leftPercent: markerPercent(startSeconds, durationSeconds),
        widthPercent:
          markerPercent(endSeconds, durationSeconds) - markerPercent(startSeconds, durationSeconds),
        skippable,
      });
      if (skippable && currentTimeSeconds >= startSeconds && currentTimeSeconds < endSeconds) {
        skip = { title, segmentKind, endSeconds };
      }
    } else if (
      hasSegmentKind ||
      (startSeconds > 0 && (durationSeconds <= 0 || startSeconds < durationSeconds))
    ) {
      ticks.push({
        title,
        segmentKind,
        startSeconds,
        leftPercent: markerPercent(startSeconds, durationSeconds),
      });
    }
  }
  return { ticks, ranges, skip };
}

// --- Auto-skip (ADR-0048 Decision 6, ADR-0193 Decision 2/5) ---------------

/** The four segment kinds the per-profile autoskip.* prefs cover. */
const AUTO_SKIP_SEGMENT_KINDS = new Set(["intro", "recap", "credits", "ad"]);

export interface AutoSkipPrefs {
  intro: boolean;
  recap: boolean;
  credits: boolean;
  ad?: boolean;
}

export interface AutoSkipSegment {
  segmentKind: string;
  startSeconds: number;
  endSeconds: number;
  title: string;
}

function autoSkipEnabled(segmentKind: string, prefs: AutoSkipPrefs): boolean {
  if (segmentKind === "intro") return prefs.intro;
  if (segmentKind === "recap") return prefs.recap;
  if (segmentKind === "credits") return prefs.credits;
  if (segmentKind === "ad") return Boolean(prefs.ad);
  return false;
}

/**
 * The skippable segment (if any) the playhead currently sits inside, gated by
 * the per-profile autoskip.intro/recap/credits prefs. Only "intro", "recap",
 * and "credits" markers are eligible — "commercial"/"intermission" segments
 * have no autoskip preference and stay manual-skip-only. `endSeconds` is
 * always the marker's own segment end (e.g. the true credits end), never the
 * media duration/EOF.
 */
export function autoSkipSegmentAt(
  markers: PlaybackMarker[],
  currentTimeSeconds: number,
  prefs: AutoSkipPrefs,
): AutoSkipSegment | null {
  const current = finiteNumber(currentTimeSeconds);
  for (const marker of markers || []) {
    const segmentKind = marker.segmentKind || "";
    if (!AUTO_SKIP_SEGMENT_KINDS.has(segmentKind) || !autoSkipEnabled(segmentKind, prefs)) {
      continue;
    }
    const startSeconds = finiteNumber(marker.startSeconds);
    const endSeconds =
      marker.endSeconds === undefined || marker.endSeconds === null
        ? 0
        : finiteNumber(marker.endSeconds);
    if (endSeconds <= startSeconds) continue;
    if (current >= startSeconds && current < endSeconds) {
      return {
        segmentKind,
        startSeconds,
        endSeconds,
        title: markerTitle(marker),
      };
    }
  }
  return null;
}

/** A stable identity for a segment instance, keyed by kind + start (ADR-0048
 * Decision 6's one-shot re-fire guard: Undo seeking back into the segment must
 * not immediately re-trigger the same skip). */
export function autoSkipSegmentKey(segment: AutoSkipSegment): string {
  return `${segment.segmentKind}:${segment.startSeconds}`;
}

export function chapterStartTimes(markers: PlaybackMarker[]): number[] {
  return Array.from(
    new Set(
      (markers || [])
        .map((marker) => finiteNumber(marker.startSeconds, -1))
        .filter((seconds) => seconds >= 0),
    ),
  ).sort((a, b) => a - b);
}

export function chapterSeekTarget(
  markers: PlaybackMarker[],
  currentTimeSeconds: number,
  direction: -1 | 1,
): number | null {
  const current = finiteNumber(currentTimeSeconds);
  const starts = chapterStartTimes(markers);
  if (direction < 0) {
    for (let i = starts.length - 1; i >= 0; i -= 1) {
      if (starts[i] < current - 1) return starts[i];
    }
    return null;
  }
  return starts.find((seconds) => seconds > current + 1) ?? null;
}

export interface ChapterEntry {
  startSeconds: number;
  /** Chapter duration in seconds when known (end time or distance to next chapter). */
  durationSeconds?: number | null;
  /** The Marker title; empty when the chapter has none (the UI numbers it). */
  title: string;
  /** The server's chapter thumbnail, or null when there is no thumbnail base. */
  thumbnailURL: string | null;
  current: boolean;
}

/** The server's marker thumbnail file name (internal/genassets MarkerThumbName). */
export function markerThumbnailName(startSeconds: number): string {
  return `marker-${Math.round(startSeconds * 1000)}.jpg`;
}

/** The chapter list: Markers without a segment kind (container chapters are
 * ranges, hand-added chapters points), sorted and de-duplicated by start. The
 * current chapter is the last one starting at or before the playhead. */
export function buildChapterList(
  markers: PlaybackMarker[],
  options: {
    thumbnailBase?: string | null;
    currentTimeSeconds?: number;
    durationSeconds?: number;
  } = {},
): ChapterEntry[] {
  const byStart = new Map<number, { title: string; endSeconds: number }>();
  for (const marker of markers || []) {
    if ((marker.segmentKind || "").trim() !== "") continue;
    const start = finiteNumber(marker.startSeconds, -1);
    if (start < 0) continue;
    const title = (marker.title || "").trim();
    const rawEnd =
      marker.endSeconds === undefined || marker.endSeconds === null
        ? 0
        : finiteNumber(marker.endSeconds);
    const endSeconds = rawEnd > start ? rawEnd : 0;
    const prev = byStart.get(start);
    if (!prev) {
      byStart.set(start, { title, endSeconds });
    } else {
      byStart.set(start, {
        title: prev.title || title,
        endSeconds: Math.max(prev.endSeconds, endSeconds),
      });
    }
  }
  const base = options.thumbnailBase || "";
  const current = finiteNumber(options.currentTimeSeconds);
  const totalDuration = finiteNumber(options.durationSeconds);
  const starts = Array.from(byStart.keys()).sort((a, b) => a - b);
  let currentIndex = -1;
  starts.forEach((start, index) => {
    if (start <= current) currentIndex = index;
  });
  return starts.map((start, index) => {
    const entry = byStart.get(start);
    const nextStart = starts[index + 1];
    const ownEnd = entry?.endSeconds ?? 0;
    const effectiveEnd =
      ownEnd > start
        ? ownEnd
        : nextStart !== undefined
          ? nextStart
          : totalDuration > start
            ? totalDuration
            : 0;
    return {
      startSeconds: start,
      durationSeconds: effectiveEnd > start ? effectiveEnd - start : null,
      title: entry?.title || "",
      thumbnailURL: base ? base + markerThumbnailName(start) : null,
      current: index === currentIndex,
    };
  });
}

// --- Up Next + resume -----------------------------------------------------

export interface CreditsRange {
  startSeconds: number;
  endSeconds: number;
}

export function episodeCreditsRanges(
  markers: readonly PlaybackMarker[],
  durationSeconds?: number,
): CreditsRange[] {
  return markers.flatMap(({ segmentKind, startSeconds, endSeconds }) =>
    segmentKind === "credits" &&
    Number.isFinite(startSeconds) &&
    startSeconds >= 0 &&
    typeof endSeconds === "number" &&
    Number.isFinite(endSeconds) &&
    endSeconds > startSeconds &&
    (durationSeconds === undefined || durationSeconds <= 0 || startSeconds < durationSeconds)
      ? [{ startSeconds, endSeconds }]
      : [],
  );
}

// A changed explicit queue can leave a stale issuance in the current playback
// response. Honor the issued item only while it matches that queue's successor.
export function playableUpNext(
  next: PlaybackNext | null | undefined,
  declaredNextID?: string,
): PlaybackNext | undefined {
  if (
    next?.mediaID &&
    next.streams?.length &&
    (declaredNextID === undefined || next.mediaID === declaredNextID)
  ) {
    return next;
  }
  return undefined;
}

export function shouldShowUpNext({
  next,
  duration,
  currentTime,
  credits = [],
  ended = false,
}: {
  next: PlaybackNext | null | undefined;
  duration: number;
  currentTime: number;
  credits?: readonly CreditsRange[];
  ended?: boolean;
}): boolean {
  if (!playableUpNext(next)) return false;
  if (ended) return true;
  if (!Number.isFinite(currentTime)) return false;
  if (credits.length) {
    return credits.some(
      ({ startSeconds, endSeconds }) => currentTime >= startSeconds && currentTime < endSeconds,
    );
  }
  return duration > 0 && Number.isFinite(duration) && duration - currentTime <= 15;
}

/**
 * The canonical resume position the player seeks to on loadedmetadata (ADR-0010
 * timeline): the playback-info timeline's positionSeconds, or 0 when there is no
 * saved position. Non-finite/negative values resolve to 0 (never seek backward
 * past the start).
 */
export function resumePositionFromInfo(info: PlaybackInfo): number {
  const position = info && info.timeline ? info.timeline.positionSeconds : 0;
  const seconds = finiteNumber(position, 0);
  return seconds > 0 ? seconds : 0;
}

export function playbackDecision(
  info: PlaybackInfo | null,
  stream: PlaybackStreamLike | null,
): string {
  if (info && info.decision) {
    return info.decision;
  }
  return stream && stream.kind ? stream.kind : "";
}

interface PlaybackStreamLike {
  kind?: string;
}

// --- Track menus (audio / subtitle) ---------------------------------------

/** One row in an audio/subtitle/quality menu (ADR-0010 multi-track selection). */
export interface TrackMenuOption {
  label: string;
  selected: boolean;
  disabled: boolean;
  reason: string;
}

/** Plain track data the menu model consumes (no DOM / hls.js objects). */
export interface TrackSource {
  label: string;
  selected: boolean;
}

export interface TrackMenuSources {
  hlsAudio?: TrackSource[];
  nativeAudio?: TrackSource[];
  hlsSubtitle?: TrackSource[];
  nativeSubtitle?: TrackSource[];
}

export interface TrackMenuLabels {
  audio?: string;
  subtitles?: string;
  subtitlesOff?: string;
}

// pickTrackSource implements the hls.js-over-native precedence: when the hls.js
// track set is non-empty it wins, otherwise the native set is used.
function pickTrackSource(
  hls: TrackSource[] | undefined,
  native: TrackSource[] | undefined,
): TrackSource[] {
  const hlsTracks = Array.isArray(hls) ? hls : [];
  if (hlsTracks.length) {
    return hlsTracks;
  }
  return Array.isArray(native) ? native : [];
}

/**
 * Turns the available tracks into the audio/subtitle menu option list the player
 * renders (ADR-0010), ported from buildTrackMenuModel (player-transport.js). The
 * hls.js track set takes precedence over the native set of the same kind; each
 * option carries its display label and whether it is the current selection. The
 * subtitle menu always leads with an "Off" entry, selected when no track shows.
 */
export function buildTrackMenuModel(
  kind: "audio" | "subtitle",
  sources: TrackMenuSources = {},
  labels: TrackMenuLabels = {},
): TrackMenuOption[] {
  const audioLabel = labels.audio || "Audio";
  const subtitleLabel = labels.subtitles || "Subtitles";
  const offLabel = labels.subtitlesOff || "Off";

  const option = (label: string, selected: boolean): TrackMenuOption => ({
    label,
    selected: !!selected,
    disabled: false,
    reason: "",
  });

  if (kind === "audio") {
    const tracks = pickTrackSource(sources.hlsAudio, sources.nativeAudio);
    return tracks.map((track, index) =>
      option(track.label || `${audioLabel} ${index + 1}`, track.selected),
    );
  }

  const tracks = pickTrackSource(sources.hlsSubtitle, sources.nativeSubtitle);
  const options = tracks.map((track, index) =>
    option(track.label || `${subtitleLabel} ${index + 1}`, track.selected),
  );
  // The "Off" choice leads the subtitle menu and is selected only when no real
  // track is currently showing (subtitles are off by default).
  return [option(offLabel, !options.some((entry) => entry.selected)), ...options];
}

// --- Quality menu + route detail (honest ABR, ADR-0010) -------------------

function renditionLabel(rendition: PlaybackRendition | undefined): string {
  if (rendition && rendition.resolution) {
    return rendition.resolution;
  }
  if (rendition && rendition.height) {
    return `${rendition.height}p`;
  }
  if (rendition && rendition.bandwidth) {
    return `${Math.round(rendition.bandwidth / 1_000_000)} Mbps`;
  }
  return "Unknown";
}

// Resolution classes are coarse (CORE-2485): on a 2160p source the 1440p and
// 1080p rungs are both "1080p". A label two menu rows share gains the rung's
// bitrate, else its height, so every quality choice reads differently.
function distinctRenditionLabel(
  rendition: PlaybackRendition,
  label: string,
  labels: readonly string[],
): string {
  if (labels.indexOf(label) === labels.lastIndexOf(label)) return label;
  if (rendition.bandwidth) return `${label} · ${formatBitrate(rendition.bandwidth)}`;
  if (rendition.height && label !== `${rendition.height}p`)
    return `${label} · ${rendition.height}p`;
  return label;
}

function formatBitrate(bandwidth: number | undefined): string {
  const mbps = finiteNumber(bandwidth) / 1_000_000;
  if (mbps >= 10) {
    return `${Math.round(mbps)} Mbps`;
  }
  return `${mbps.toFixed(1)} Mbps`;
}

/**
 * The one key a rendition is known by: the quality menu row id, the manual-pin
 * selection and the hls.js level lookup all use it. Empty when the rendition
 * carries no id, height or bandwidth, in which case it cannot be addressed.
 */
export function renditionKey(rendition: PlaybackRendition): string {
  for (const value of [rendition.id, rendition.height, rendition.bandwidth]) {
    if (value !== undefined && value !== null && value !== "") return String(value);
  }
  return "";
}

/** The index of the rendition with `key`, or -1 on a miss (callers must no-op). */
export function renditionIndex(renditions: PlaybackRendition[] | undefined, key: string): number {
  if (!key || !renditions) return -1;
  return renditions.findIndex((rendition) => renditionKey(rendition) === key);
}

/**
 * The index in hls.js's level list of `rendition`, or -1 on a miss. The server lists
 * renditions highest-first but hls.js orders levels by ascending bitrate, so a
 * rendition's list position is not its level index: match by height, else bitrate.
 */
export function hlsLevelIndex(
  levels: ReadonlyArray<{ height?: number; bitrate?: number }> | undefined,
  rendition: PlaybackRendition | undefined,
): number {
  if (!levels || !rendition) return -1;
  if (rendition.height) {
    const byHeight = levels.findIndex((level) => level.height === rendition.height);
    if (byHeight >= 0) return byHeight;
  }
  if (rendition.bandwidth) {
    return levels.findIndex((level) => level.bitrate === rendition.bandwidth);
  }
  return -1;
}

export interface RenditionMenuOption {
  id: string;
  label: string;
  selected: boolean;
  disabled: boolean;
  reason: string;
}

export interface RenditionMenuModel {
  manualPinActive: boolean;
  options: RenditionMenuOption[];
}

export interface RenditionMenuLabels {
  auto?: string;
  directPlay?: string;
}

/**
 * The quality menu model (ADR-0010 honest ABR), ported from
 * buildRenditionMenuModel (player-transport.js): a single "Direct play" row when
 * the stream has no renditions; otherwise a leading "Auto" plus one row per
 * rendition, with the manually-pinned rendition (if any) marked selected.
 * A remembered quality step (CORE-1971) is marked when no pin overrides it,
 * and direct play then offers Auto to forget it.
 */
export function buildRenditionMenuModel({
  stream,
  alternate = null,
  manualRenditionID = "",
  rememberedID = "",
  labels = {},
}: {
  stream: PlaybackStream | null;
  /** The HLS sibling of a direct-play stream: its renditions fill the menu so
   *  the viewer can step down from direct play (ADR-0010 section 8). */
  alternate?: PlaybackStream | null;
  manualRenditionID?: string;
  /** The quality step this browser remembers, as a rendition key. */
  rememberedID?: string;
  labels?: RenditionMenuLabels;
}): RenditionMenuModel {
  const renditions = stream && Array.isArray(stream.renditions) ? stream.renditions : [];
  const rows = (list: PlaybackRendition[], pinned: string) => {
    const addressable = list.filter((rendition) => renditionKey(rendition) !== "");
    const labels = addressable.map(renditionLabel);
    return addressable.map((rendition, index) => ({
      id: renditionKey(rendition),
      label: distinctRenditionLabel(rendition, labels[index], labels),
      selected: renditionKey(rendition) === pinned,
      disabled: false,
      reason: "",
    }));
  };
  const direct: RenditionMenuOption = {
    id: "direct",
    label: labels.directPlay || "Direct play",
    selected: true,
    disabled: false,
    reason: "",
  };
  const auto = (selected: boolean): RenditionMenuOption => ({
    id: "auto",
    label: labels.auto || "Auto",
    selected,
    disabled: false,
    reason: "",
  });
  if (!renditions.length) {
    const stepDown = alternate && Array.isArray(alternate.renditions) ? alternate.renditions : [];
    return {
      manualPinActive: false,
      options: [...(rememberedID ? [auto(false)] : []), direct, ...rows(stepDown, "")],
    };
  }
  const currentBandwidths = renditions
    .map((rendition) => rendition.bandwidth)
    .filter((bandwidth): bandwidth is number => typeof bandwidth === "number" && bandwidth > 0);
  const lowest = currentBandwidths.length ? Math.min(...currentBandwidths) : 0;
  const lowerStepDown =
    stream?.kind === "hls" &&
    alternate?.kind === "hls" &&
    Array.isArray(alternate.renditions) &&
    lowest > 0
      ? alternate.renditions.filter(
          (rendition) =>
            typeof rendition.bandwidth === "number" &&
            rendition.bandwidth > 0 &&
            rendition.bandwidth < lowest,
        )
      : [];
  const combined = [...renditions, ...lowerStepDown];
  const remembered = renditionIndex(combined, rememberedID) >= 0 ? rememberedID : "";
  const pinned = manualRenditionID || remembered;
  return {
    manualPinActive: !!manualRenditionID,
    options: [auto(!pinned), ...rows(combined, pinned)],
  };
}

export interface RouteDetailRow {
  /** A strings.js key (resolved by the caller). */
  labelKey: string;
  value: string;
}

export interface RouteDetailLabels {
  directPlay?: string;
  directStream?: string;
  serverTranscode?: string;
  auto?: string;
  upTo?: string;
  engineNative?: string;
  engineNativeHls?: string;
  engineHlsJs?: string;
  reasonRequiresTranscode?: string;
  reasonBitrateCeiling?: string;
  reasonPolicyBitrateCeiling?: string;
  reasonTranscodeDisallowed?: string;
}

/**
 * What the browser reports about the stream it is playing (CORE-1686): the
 * playing HLS level's RFC 6381 codecs and bitrate, and the video's dropped
 * frames. A field is absent when the browser cannot tell.
 */
export interface PlayingDetails {
  videoCodec?: string;
  audioCodec?: string;
  bitrate?: number;
  droppedFrames?: number;
}

// RFC 6381 sample entries to the codec names the server's file facts use.
const RFC6381_CODECS: Record<string, string> = {
  avc1: "h264",
  avc3: "h264",
  hvc1: "hevc",
  hev1: "hevc",
  dvh1: "hevc",
  dvhe: "hevc",
  av01: "av1",
  vp09: "vp9",
  "ac-3": "ac3",
  "ec-3": "eac3",
  "ac-4": "ac4",
  opus: "opus",
  flac: "flac",
  alac: "alac",
};

/** "avc1.640028" -> "H264", "mp4a.40.2" -> "AAC"; the first codec of a list. */
function manifestCodecName(codecs: string): string {
  const entry = (codecs.split(",")[0] ?? "").trim().toLowerCase();
  if (!entry) return "";
  const [fourcc = "", objectType = ""] = entry.split(".");
  if (fourcc === "mp4a")
    return codecName(objectType === "69" || objectType === "6b" ? "mp3" : "aac");
  return codecName(RFC6381_CODECS[fourcc] ?? fourcc);
}

function reasonLabel(reason: string, labels: RouteDetailLabels): string {
  if (reason === "requires-transcode") {
    return labels.reasonRequiresTranscode || "This device cannot direct play the source.";
  }
  // The viewer's own streaming quality limit (CORE-1674) kept it off direct play.
  if (reason === "bitrate-ceiling") {
    return labels.reasonBitrateCeiling || "The source is above the quality limit you chose.";
  }
  // The admin's remote bitrate cap, server-wide or per Profile (CORE-1717, CORE-1853).
  if (reason === "policy-bitrate-ceiling") {
    return (
      labels.reasonPolicyBitrateCeiling ||
      "The source is above the remote bitrate limit set for this server or profile."
    );
  }
  // Direct play with no converted stream offered: the Profile disallows converting (CORE-2181).
  if (reason === "transcode-disallowed") {
    return labels.reasonTranscodeDisallowed || "Converting is turned off for this profile.";
  }
  // Unknown machine token: render it verbatim rather than inventing copy.
  return reason;
}

/**
 * The ordered rows for the info drill-in overlay, ported from
 * buildRouteDetailModel (player-transport.js): route, engine (the actual
 * playback path the browser took), quality/bitrate, and the transcode reason
 * when the server attached one. Container and codecs (CORE-1686) come from
 * what the browser reports playing, or for direct play from the server's facts
 * about the file; a value neither can vouch for is left out, never guessed.
 */
export function buildRouteDetailModel({
  stream,
  info,
  manualRenditionID = "",
  hlsActive = false,
  labels = {},
  playing = {},
}: {
  stream: PlaybackStream | null;
  info: PlaybackInfo | null;
  manualRenditionID?: string;
  hlsActive?: boolean;
  labels?: RouteDetailLabels;
  playing?: PlayingDetails;
}): RouteDetailRow[] {
  const rows: RouteDetailRow[] = [];
  const decision = (info && info.decision) || (stream && stream.kind) || "";
  // Route.
  let routeLabel = labels.directPlay || "Direct play";
  if (decision === "transcode" || decision === "precomputed-rendition") {
    routeLabel = labels.serverTranscode || "Server transcode";
  } else if (decision === "direct-stream") {
    routeLabel = labels.directStream || "Direct stream";
  }
  rows.push({ labelKey: "infoRoute", value: routeLabel });
  // Engine: the actual playback path the browser took.
  const hlsStream = stream?.kind === "hls" || stream?.kind === "transcode";
  rows.push({
    labelKey: "infoEngine",
    value: hlsStream
      ? hlsActive
        ? labels.engineHlsJs || "hls.js"
        : labels.engineNativeHls || "Native HLS"
      : labels.engineNative || "Native player",
  });
  // Source: the original video's resolution class, HDR format and frame size.
  const source = info?.sourceVideo;
  if (source) {
    const size = source.width && source.height ? `${source.width}×${source.height}` : "";
    const value = [source.resolution ?? "", hdrName(source.hdr), size].filter(Boolean).join(" · ");
    if (value) {
      rows.push({ labelKey: "infoSource", value });
    }
  }
  // Container and codecs: the playing HLS level's, else the file's on direct play.
  const directPlay = decision === "direct-play" && !hlsStream;
  if (hlsStream) {
    rows.push({ labelKey: "infoContainer", value: "HLS" });
  }
  const fileVideo = directPlay ? (info?.versions?.find((v) => v.selected)?.videoCodec ?? "") : "";
  const videoCodec = playing.videoCodec
    ? manifestCodecName(playing.videoCodec)
    : codecName(fileVideo);
  if (videoCodec) {
    rows.push({ labelKey: "infoVideoCodec", value: videoCodec });
  }
  const fileAudio =
    directPlay || info?.audioQuality?.delivery === "direct"
      ? info?.audioTracks?.find((track) => track.selected)?.codec || info?.audioQuality?.codec || ""
      : "";
  const audioCodec = playing.audioCodec
    ? manifestCodecName(playing.audioCodec)
    : codecName(fileAudio);
  if (audioCodec) {
    rows.push({ labelKey: "infoAudioCodec", value: audioCodec });
  }
  // Quality: the active rendition for transcodes; honest direct otherwise.
  const renditions = stream && Array.isArray(stream.renditions) ? stream.renditions : [];
  if (renditions.length) {
    const pinned = renditions.find(
      (rendition) => manualRenditionID !== "" && renditionKey(rendition) === manualRenditionID,
    );
    if (pinned) {
      rows.push({ labelKey: "infoQuality", value: renditionLabel(pinned) });
      if (pinned.bandwidth) {
        rows.push({
          labelKey: "infoBitrate",
          value: formatBitrate(pinned.bandwidth),
        });
      }
    } else {
      rows.push({ labelKey: "infoQuality", value: labels.auto || "Auto" });
      const ceiling = renditions[renditions.length - 1];
      if (playing.bitrate && playing.bitrate > 0) {
        rows.push({ labelKey: "infoBitrate", value: formatBitrate(playing.bitrate) });
      } else if (ceiling && ceiling.bandwidth) {
        rows.push({
          labelKey: "infoBitrate",
          value: `${labels.upTo || "up to"} ${formatBitrate(ceiling.bandwidth)}`,
        });
      }
    }
  } else {
    rows.push({
      labelKey: "infoQuality",
      value: labels.directPlay || "Direct play",
    });
  }
  const dropped = playing.droppedFrames;
  if (typeof dropped === "number" && Number.isFinite(dropped) && dropped >= 0) {
    rows.push({ labelKey: "infoDroppedFrames", value: String(dropped) });
  }
  // Reason: only present when the server attached one (transcode rationale).
  const reason = info && info.reason;
  if (reason) {
    rows.push({ labelKey: "infoReason", value: reasonLabel(reason, labels) });
  }
  return rows;
}

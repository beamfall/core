// The resolved Player Spec (ADR-0246) as the web viewer renders it. The server
// resolves the spec into playback-info's `playerSpec`; this module normalizes
// it under the §3.4 client rules and renders it exactly as the reference
// renderer in internal/playerspec/render.go does. `playerSpec.test.ts` runs
// every case of contracts/player-spec/v1/vectors-render.json against it.
//
// The compiled presets are a byte-identical copy of
// contracts/player-spec/v1/presets.json (the test enforces the copy). The web
// viewer ships with the core that serves it, so its client-core wire always
// carries `playerSpec`; a response without one (an older server behind a
// cached bundle, or an error) renders the stream-shape preset (§4.3).
import presetsFile from "./playerSpecPresets.json";

export type PresetName = "video" | "audio-track" | "audio-long-form" | "live";

export interface PlayerSpecSkip {
  back: number;
  forward: number;
}

export interface PlayerSpecInputs {
  horizontal: string;
  nextPrevious: string;
  vertical: string;
  systemSkip: string;
}

export interface PlayerSpecTab {
  tab: string;
  when?: string;
}

/** The fields of a ResolvedPlayerSpec the web viewer renders. */
export interface PlayerSpec {
  schemaVersion?: number;
  ref?: {
    pluginId?: string;
    specId?: string;
    pluginVersion?: string;
    presetsVersion?: string;
    digest?: string;
  };
  stage: string;
  transport: { primary: string[]; secondary: string[] };
  skip: PlayerSpecSkip;
  inputs: PlayerSpecInputs;
  sheet: { tabs: PlayerSpecTab[] };
  more: string[];
  playbackOptions?: {
    speed?: { offered?: boolean };
    "sleep-timer"?: { offered?: boolean };
    "trim-silence"?: { offered?: boolean };
    "key-tempo"?: { offered?: boolean };
  };
  queue?: {
    upNext?: string;
    autoplayNext?: boolean;
    postPlay?: string;
  };
}

/** What the client knows about the item and itself when it renders (render.go ClientFacts). */
export interface PlayerSpecFacts {
  hasVideo: boolean;
  hasChapters: boolean;
  hasItems: boolean;
  hasLyrics: boolean;
  hasMultipleAudio: boolean;
  hasSubtitles: boolean;
  hasAudioDescription: boolean;
  hasMultipleVersions: boolean;
  hasNextItem: boolean;
  reduceMotion: boolean;
  seekable: boolean;
}

/** The semantic action an input performs; `seconds` is set for interval skips. */
export interface InputAction {
  action: string;
  seconds?: number;
}

export interface RenderedControl {
  control: string;
  enabled: boolean;
}

export interface PlayerSpecRender {
  primary: RenderedControl[];
  secondary: RenderedControl[];
  foldedControls: string[];
  moreEntries: string[];
  tabs: string[];
  initialFocus: string;
  focusOrder: string[];
  skip: PlayerSpecSkip;
  chromeHidden: { left: InputAction; right: InputAction; up: InputAction; down: InputAction };
  scrubberFocused: { left: InputAction; right: InputAction };
  commands: {
    nextTrack: InputAction;
    previousTrack: InputAction;
    fastForward: InputAction;
    rewind: InputAction;
    playPause: InputAction;
    exit: InputAction;
  };
  systemSkip: { mode: string; back?: number; forward?: number };
  invariants: {
    positionShown: boolean;
    scrubberSeekable: boolean;
    exitRebindable: boolean;
    visualizerAutoStart: boolean;
    audioSubtitlesShown: boolean;
  };
}

const MAX_PRIMARY = 5;
const MAX_SECONDARY = 8;

// The vocabulary this client knows (internal/playerspec/vocab.go, presets 1.2.0).
const STAGES = ["video", "audio", "auto"];
const CONTROLS = [
  "play-pause",
  "skip-back",
  "skip-forward",
  "previous-item",
  "next-item",
  "previous-chapter",
  "next-chapter",
  "restart",
  "live-edge",
  "speed",
  "sleep-timer",
  "chapters",
  "up-next",
  "lyrics",
  "visualizer",
  "favorite",
  "audio-subtitles",
  "key-tempo",
  "info",
  "more",
];
const HORIZONTAL = ["scrub", "skip-interval", "skip-interval-scrubber", "item", "chapter", "none"];
const NEXT_PREVIOUS = ["item", "chapter", "skip-interval"];
const VERTICAL = ["default", "queue", "none"];
const SYSTEM_SKIP = ["interval", "track"];
const TABS = [
  "info",
  "tech",
  "chapters",
  "items",
  "audio",
  "subtitles",
  "playback",
  "lyrics",
  "queue",
];
const WHENS = [
  "always",
  "has-chapters",
  "has-items",
  "has-video",
  "has-multiple-audio",
  "has-subtitles",
  "has-lyrics",
  "has-multiple-versions",
];
const HOST_MORE = ["mark-played", "go-to-container", "share", "add-to-playlist", "download"];
const ACTION_PREFIX = "action:";

interface PresetsFile {
  presetsVersion: string;
  presets: Record<PresetName, PlayerSpec>;
}

const PRESETS = (presetsFile as unknown as PresetsFile).presets;

/** The pinned presets version this client compiles in. */
export const PRESETS_VERSION = (presetsFile as unknown as PresetsFile).presetsVersion;

/** A compiled preset, copied so a caller may not edit the shared table. */
export function compiledPreset(name: PresetName): PlayerSpec {
  return clone(PRESETS[name]);
}

/** The preset a play gets with no spec: video for a stream with video, else audio-track. */
export function streamShapePreset(hasVideo: boolean): PresetName {
  return hasVideo ? "video" : "audio-track";
}

/**
 * The spec to render for a playback: the server's resolved `playerSpec`,
 * normalized under §3.4, or the stream-shape preset when there is none.
 */
export function playerSpecFor(playerSpec: unknown, hasVideo: boolean): PlayerSpec {
  const preset = compiledPreset(streamShapePreset(hasVideo));
  return playerSpec ? normalizePlayerSpec(playerSpec, preset) : preset;
}

/**
 * Normalize a wire spec under ADR-0246 §3.4: an unknown entry in a list is
 * skipped, and an unknown or malformed scalar takes the compiled preset's value.
 * A newer schemaVersion is rendered field by field under the same rule.
 */
export function normalizePlayerSpec(raw: unknown, preset: PlayerSpec): PlayerSpec {
  const wire = record(raw);
  const transport = record(wire.transport);
  const skip = record(wire.skip);
  const inputs = record(wire.inputs);
  const sheet = record(wire.sheet);
  const ref = record(wire.ref);
  const tabs = Array.isArray(sheet.tabs)
    ? sheet.tabs.flatMap((entry): PlayerSpecTab[] => {
        const tab = record(entry);
        if (!known(tab.tab, TABS)) return [];
        if (tab.when === undefined || tab.when === "") return [{ tab: tab.tab }];
        return known(tab.when, WHENS) ? [{ tab: tab.tab, when: tab.when }] : [];
      })
    : preset.sheet.tabs;
  const wireOptions = record(wire.playbackOptions);
  const presetOptions = preset.playbackOptions;
  const optionOffered = (key: "speed" | "sleep-timer" | "trim-silence" | "key-tempo") => {
    const rawOpt = record(wireOptions[key]);
    if (typeof rawOpt.offered === "boolean") return { offered: rawOpt.offered };
    const fallback = presetOptions?.[key];
    return typeof fallback?.offered === "boolean" ? { offered: fallback.offered } : undefined;
  };
  const wireQueue = record(wire.queue);
  const presetQueue = preset.queue;
  const upNext =
    typeof wireQueue.upNext === "string" && wireQueue.upNext
      ? wireQueue.upNext
      : presetQueue?.upNext;
  const autoplayNext =
    typeof wireQueue.autoplayNext === "boolean"
      ? wireQueue.autoplayNext
      : presetQueue?.autoplayNext;
  const postPlay =
    typeof wireQueue.postPlay === "string" && wireQueue.postPlay
      ? wireQueue.postPlay
      : presetQueue?.postPlay;
  return {
    ...(typeof wire.schemaVersion === "number" && { schemaVersion: wire.schemaVersion }),
    ref: {
      pluginId: text(ref.pluginId),
      specId: text(ref.specId),
      pluginVersion: text(ref.pluginVersion),
      presetsVersion: text(ref.presetsVersion),
      digest: text(ref.digest),
    },
    stage: scalar(wire.stage, STAGES, preset.stage),
    transport: {
      primary: list(transport.primary, preset.transport.primary, isControl),
      secondary: list(transport.secondary, preset.transport.secondary, isControl),
    },
    skip: {
      back: seconds(skip.back, preset.skip.back),
      forward: seconds(skip.forward, preset.skip.forward),
    },
    inputs: {
      horizontal: scalar(inputs.horizontal, HORIZONTAL, preset.inputs.horizontal),
      nextPrevious: scalar(inputs.nextPrevious, NEXT_PREVIOUS, preset.inputs.nextPrevious),
      vertical: scalar(inputs.vertical, VERTICAL, preset.inputs.vertical),
      systemSkip: scalar(inputs.systemSkip, SYSTEM_SKIP, preset.inputs.systemSkip),
    },
    sheet: { tabs },
    more: list(wire.more, preset.more, isMoreEntry),
    ...(presetOptions || wire.playbackOptions
      ? {
          playbackOptions: {
            ...(optionOffered("speed") ? { speed: optionOffered("speed") } : {}),
            ...(optionOffered("sleep-timer")
              ? { "sleep-timer": optionOffered("sleep-timer") }
              : {}),
            ...(optionOffered("trim-silence")
              ? { "trim-silence": optionOffered("trim-silence") }
              : {}),
            ...(optionOffered("key-tempo") ? { "key-tempo": optionOffered("key-tempo") } : {}),
          },
        }
      : {}),
    ...(upNext !== undefined || autoplayNext !== undefined || postPlay !== undefined
      ? {
          queue: {
            ...(upNext !== undefined ? { upNext } : {}),
            ...(autoplayNext !== undefined ? { autoplayNext } : {}),
            ...(postPlay !== undefined ? { postPlay } : {}),
          },
        }
      : {}),
  };
}

/** Render a spec for this client, as internal/playerspec Render does. */
export function renderPlayerSpec(source: PlayerSpec, facts: PlayerSpecFacts): PlayerSpecRender {
  const spec = clone(source);
  guarantees(spec, facts);
  const visible = (controls: string[]) =>
    controls.filter(
      (c) =>
        !(c === "lyrics" && !facts.hasLyrics) &&
        !(c === "visualizer" && facts.reduceMotion) &&
        !(c === "chapters" && !facts.hasChapters),
    );
  const primary = visible(spec.transport.primary);
  let secondary = visible(spec.transport.secondary);
  let foldedControls: string[] = [];
  if (secondary.length > MAX_SECONDARY) [secondary, foldedControls] = fold(secondary);
  const tabs = spec.sheet.tabs.filter((t) => whenHolds(t.when, facts)).map((t) => t.tab);
  const { chromeHidden, scrubberFocused, commands } = inputMap(spec, facts);
  return {
    primary: renderRow(primary, facts),
    secondary: renderRow(secondary, facts),
    foldedControls,
    moreEntries: [...spec.more],
    tabs: tabs.length > 0 ? tabs : ["info"],
    initialFocus: "play-pause",
    focusOrder: [...primary, ...secondary],
    skip: { ...spec.skip },
    chromeHidden,
    scrubberFocused,
    commands,
    systemSkip:
      spec.inputs.systemSkip === "interval"
        ? { mode: "interval", back: spec.skip.back, forward: spec.skip.forward }
        : { mode: spec.inputs.systemSkip },
    invariants: {
      positionShown: true,
      scrubberSeekable: facts.seekable,
      exitRebindable: false,
      visualizerAutoStart: false,
      audioSubtitlesShown:
        primary.includes("audio-subtitles") || secondary.includes("audio-subtitles"),
    },
  };
}

// guarantees mirrors resolve.go: play-pause sits in the primary row, and an
// item with subtitles, audio description or several audio tracks always offers
// the audio/subtitles control and both tabs.
function guarantees(spec: PlayerSpec, facts: PlayerSpecFacts) {
  const primary = spec.transport.primary;
  if (!primary.includes("play-pause")) {
    if (primary.length >= MAX_PRIMARY) primary.length = MAX_PRIMARY - 1;
    primary.splice(Math.floor(primary.length / 2), 0, "play-pause");
  }
  if (facts.hasSubtitles || facts.hasAudioDescription || facts.hasMultipleAudio) {
    if (
      !primary.includes("audio-subtitles") &&
      !spec.transport.secondary.includes("audio-subtitles")
    ) {
      spec.transport.secondary.push("audio-subtitles");
    }
    for (const tab of ["audio", "subtitles"]) {
      const declared = spec.sheet.tabs.find((t) => t.tab === tab);
      if (declared) declared.when = "always";
      else spec.sheet.tabs.push({ tab, when: "always" });
    }
  }
  if (spec.sheet.tabs.length === 0) spec.sheet.tabs = [{ tab: "info", when: "always" }];
}

// fold keeps at most MAX_SECONDARY entries, always keeping more and
// audio-subtitles, and moves the rest (from the end) into the More menu.
function fold(secondary: string[]): [string[], string[]] {
  const kept = [...secondary];
  const folded: string[] = [];
  if (!kept.includes("more")) kept.push("more");
  while (kept.length > MAX_SECONDARY) {
    const i = kept.findLastIndex((c) => c !== "more" && c !== "audio-subtitles");
    if (i < 0) break;
    folded.unshift(...kept.splice(i, 1));
  }
  return [kept, folded];
}

function renderRow(controls: string[], facts: PlayerSpecFacts): RenderedControl[] {
  return controls.map((control) => {
    let enabled = true;
    if (control === "previous-chapter" || control === "next-chapter") enabled = facts.hasChapters;
    else if (control === "next-item") enabled = facts.hasNextItem;
    else if (control === "skip-back" || control === "skip-forward" || control === "restart") {
      enabled = facts.seekable;
    }
    return { control, enabled };
  });
}

function whenHolds(when: string | undefined, f: PlayerSpecFacts): boolean {
  switch (when) {
    case undefined:
    case "":
    case "always":
      return true;
    case "has-chapters":
      return f.hasChapters;
    case "has-items":
      return f.hasItems;
    case "has-video":
      return f.hasVideo;
    case "has-multiple-audio":
      return f.hasMultipleAudio;
    case "has-subtitles":
      return f.hasSubtitles;
    case "has-lyrics":
      return f.hasLyrics;
    case "has-multiple-versions":
      return f.hasMultipleVersions;
  }
  return false;
}

function inputMap(spec: PlayerSpec, f: PlayerSpecFacts) {
  const back: InputAction = { action: "skip-back", seconds: spec.skip.back };
  const forward: InputAction = { action: "skip-forward", seconds: spec.skip.forward };
  const scrubBack: InputAction = { action: "scrub-backward" };
  const scrubForward: InputAction = { action: "scrub-forward" };
  const reveal: InputAction = { action: "reveal-chrome" };
  const none: InputAction = { action: "none" };
  const pair = (mode: string): [InputAction, InputAction] => {
    switch (mode) {
      case "scrub":
        if (f.seekable) return [scrubBack, scrubForward];
        break;
      case "skip-interval":
      case "skip-interval-scrubber":
        if (f.seekable) return [back, forward];
        break;
      case "item":
        return [{ action: "previous-item" }, { action: "next-item" }];
      case "chapter":
        if (f.hasChapters) return [{ action: "previous-chapter" }, { action: "next-chapter" }];
        if (f.seekable) return [back, forward];
        break;
    }
    return [reveal, reveal];
  };
  const [left, right] = pair(spec.inputs.horizontal);
  let [up, down] = [reveal, reveal];
  if (spec.inputs.vertical === "default")
    [up, down] = [{ action: "focus-controls" }, { action: "open-sheet" }];
  if (spec.inputs.vertical === "queue")
    [up, down] = [{ action: "focus-controls" }, { action: "open-queue" }];
  // The focused scrubber scrubs whatever horizontal says (§6.2), except under
  // skip-interval-scrubber, where Left/Right skip.
  let scrubberFocused = { left: none, right: none };
  if (f.seekable && spec.inputs.horizontal === "skip-interval-scrubber") {
    scrubberFocused = { left: back, right: forward };
  } else if (f.seekable) {
    scrubberFocused = { left: scrubBack, right: scrubForward };
  }
  const [previousTrack, nextTrack] = pair(spec.inputs.nextPrevious);
  let [rewind, fastForward] = [back, forward];
  if (!f.seekable) [rewind, fastForward] = [none, none];
  else if (spec.inputs.horizontal === "scrub") [rewind, fastForward] = [scrubBack, scrubForward];
  return {
    chromeHidden: { left, right, up, down },
    scrubberFocused,
    commands: {
      nextTrack,
      previousTrack,
      fastForward,
      rewind,
      playPause: { action: "toggle-play" },
      exit: { action: "exit" },
    },
  };
}

function isControl(value: string) {
  return CONTROLS.includes(value) || pluginAction(value);
}

function isMoreEntry(value: string) {
  return HOST_MORE.includes(value) || pluginAction(value);
}

function pluginAction(value: string) {
  return value.startsWith(ACTION_PREFIX) && value.length > ACTION_PREFIX.length;
}

function known(value: unknown, vocabulary: readonly string[]): value is string {
  return typeof value === "string" && vocabulary.includes(value);
}

function scalar(value: unknown, vocabulary: readonly string[], fallback: string): string {
  return known(value, vocabulary) ? value : fallback;
}

function list(value: unknown, fallback: string[], keep: (entry: string) => boolean): string[] {
  if (!Array.isArray(value)) return [...fallback];
  return value.filter((entry): entry is string => typeof entry === "string" && keep(entry));
}

function seconds(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isInteger(value) && value > 0 ? value : fallback;
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {};
}

function clone(spec: PlayerSpec): PlayerSpec {
  return {
    ...spec,
    ...(spec.ref && { ref: { ...spec.ref } }),
    transport: { primary: [...spec.transport.primary], secondary: [...spec.transport.secondary] },
    skip: { ...spec.skip },
    inputs: { ...spec.inputs },
    sheet: { tabs: spec.sheet.tabs.map((t) => ({ ...t })) },
    more: [...spec.more],
    ...(spec.playbackOptions && { playbackOptions: { ...spec.playbackOptions } }),
    ...(spec.queue && { queue: { ...spec.queue } }),
  };
}

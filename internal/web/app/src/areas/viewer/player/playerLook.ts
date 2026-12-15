import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { setClientPref } from "@/lib/graphql";
import type { ClientPref, MediaCredit } from "@/lib/graphql/types";
import type { PlayerSpec } from "../lib/playerSpec";

export const PLAYER_LIBRARY_TYPES = [
  "music",
  "audiobooks",
  "podcasts",
  "movies",
  "tv",
  "karaoke",
  "live",
  "archive",
  "default",
] as const;

export type PlayerLibraryType = (typeof PLAYER_LIBRARY_TYPES)[number];

export const PLAYER_LOOK_PRESET_IDS = ["studio", "minimal", "centered", "vinyl", "cinema"] as const;

export type PlayerLookPresetId = (typeof PLAYER_LOOK_PRESET_IDS)[number];
export type PlayerLookLayout = "side-by-side" | "artwork-right" | "centered" | "compact";
export type PlayerLookFieldOrder =
  | "artist-album-title"
  | "title-artist-album"
  | "album-artist-title";
export type PlayerLookVerticalAlign = "top" | "center" | "bottom";
export type PlayerLookTextAlign = "left" | "center" | "right";
export type PlayerLookArtworkSize = "sm" | "md" | "lg";
export type PlayerLookArtworkShape = "rounded" | "sharp" | "vinyl";
export type PlayerLookScrubberStyle = "waveform" | "bar" | "minimal";
export type PlayerLookTransportAlign = "spread" | "centered" | "compact";
export type PlayerLookChromeStyle = "bar" | "floating";
export type PlayerLookChromeBehavior = "auto-hide" | "always-visible";
export type PlayerLookAccent = "theme" | "gold" | "ice" | "emerald" | "rose" | "violet" | "mono";
export type PlayerLookBackdrop = "ambient" | "solid" | "oled";
export type PlayerLookTitleScale = "compact" | "normal" | "large";

export interface PlayerLookConfig {
  preset: PlayerLookPresetId | "custom";
  showArtwork: boolean;
  showQueueProgress: boolean;
  showArtist: boolean;
  showAlbum: boolean;
  showQualityBadge: boolean;
  showUpNextGlance: boolean;
  showSkipButtons: boolean;
  showQueueControls: boolean;
  showShuttleControls: boolean;
  showVisualizerStrip: boolean;
  showSleepTimer: boolean;
  showLyricsButton: boolean;
  showPlaylistButton: boolean;
  showCastButton: boolean;
  showWatchPartyButton: boolean;
  showPiPButton: boolean;
  showFloatingUpNext: boolean;
  layout: PlayerLookLayout;
  fieldOrder: PlayerLookFieldOrder;
  verticalAlign: PlayerLookVerticalAlign;
  textAlign: PlayerLookTextAlign;
  artworkSize: PlayerLookArtworkSize;
  artworkShape: PlayerLookArtworkShape;
  scrubberStyle: PlayerLookScrubberStyle;
  transportAlign: PlayerLookTransportAlign;
  chromeStyle: PlayerLookChromeStyle;
  chromeBehavior: PlayerLookChromeBehavior;
  accent: PlayerLookAccent;
  backdrop: PlayerLookBackdrop;
  titleScale: PlayerLookTitleScale;
}

export type PlayerLookPatch = Partial<Omit<PlayerLookConfig, "preset">> & {
  preset?: PlayerLookPresetId | "custom";
};

export interface PlayerLookCapabilities {
  supportsStageLayout: boolean;
  supportsArtwork: boolean;
  supportsQueueProgress: boolean;
  supportsArtist: boolean;
  supportsAlbum: boolean;
  supportsQualityBadge: boolean;
  supportsUpNextGlance: boolean;
  supportsWaveform: boolean;
  supportsVisualizer: boolean;
  supportsSkipButtons: boolean;
  supportsQueueControls: boolean;
  supportsShuttleControls: boolean;
  supportsSleepTimer: boolean;
  supportsLyricsButton: boolean;
  supportsPlaylistButton: boolean;
  supportsCastButton: boolean;
  supportsWatchPartyButton: boolean;
  supportsPiPButton: boolean;
  supportsFloatingUpNext: boolean;
}

export const PLAYER_LOOK_LAYOUTS: readonly PlayerLookLayout[] = [
  "side-by-side",
  "artwork-right",
  "centered",
  "compact",
];

export const PLAYER_LOOK_FIELD_ORDERS: readonly PlayerLookFieldOrder[] = [
  "artist-album-title",
  "title-artist-album",
  "album-artist-title",
];

export const PLAYER_LOOK_VERTICAL_ALIGNS: readonly PlayerLookVerticalAlign[] = [
  "top",
  "center",
  "bottom",
];

export const PLAYER_LOOK_TEXT_ALIGNS: readonly PlayerLookTextAlign[] = ["left", "center", "right"];

export const PLAYER_LOOK_ARTWORK_SIZES: readonly PlayerLookArtworkSize[] = ["sm", "md", "lg"];

export const PLAYER_LOOK_ARTWORK_SHAPES: readonly PlayerLookArtworkShape[] = [
  "rounded",
  "sharp",
  "vinyl",
];

export const PLAYER_LOOK_SCRUBBER_STYLES: readonly PlayerLookScrubberStyle[] = [
  "waveform",
  "bar",
  "minimal",
];

export const PLAYER_LOOK_TRANSPORT_ALIGNS: readonly PlayerLookTransportAlign[] = [
  "spread",
  "centered",
  "compact",
];

export const PLAYER_LOOK_CHROME_STYLES: readonly PlayerLookChromeStyle[] = ["bar", "floating"];

export const PLAYER_LOOK_CHROME_BEHAVIORS: readonly PlayerLookChromeBehavior[] = [
  "auto-hide",
  "always-visible",
];

export const PLAYER_LOOK_ACCENTS: readonly PlayerLookAccent[] = [
  "theme",
  "gold",
  "ice",
  "emerald",
  "rose",
  "violet",
  "mono",
];

export const PLAYER_LOOK_BACKDROPS: readonly PlayerLookBackdrop[] = ["ambient", "solid", "oled"];

export const PLAYER_LOOK_TITLE_SCALES: readonly PlayerLookTitleScale[] = [
  "compact",
  "normal",
  "large",
];

const STUDIO_DEFAULT: PlayerLookConfig = {
  preset: "studio",
  showArtwork: true,
  showQueueProgress: true,
  showArtist: true,
  showAlbum: true,
  showQualityBadge: true,
  showUpNextGlance: true,
  showSkipButtons: true,
  showQueueControls: true,
  showShuttleControls: true,
  showVisualizerStrip: true,
  showSleepTimer: true,
  showLyricsButton: true,
  showPlaylistButton: true,
  showCastButton: true,
  showWatchPartyButton: true,
  showPiPButton: true,
  showFloatingUpNext: true,
  layout: "side-by-side",
  fieldOrder: "artist-album-title",
  verticalAlign: "center",
  textAlign: "left",
  artworkSize: "md",
  artworkShape: "rounded",
  scrubberStyle: "waveform",
  transportAlign: "spread",
  chromeStyle: "bar",
  chromeBehavior: "auto-hide",
  accent: "theme",
  backdrop: "ambient",
  titleScale: "normal",
};

export const PLAYER_LOOK_PRESETS: Record<PlayerLookPresetId, PlayerLookConfig> = {
  studio: { ...STUDIO_DEFAULT },
  minimal: {
    ...STUDIO_DEFAULT,
    preset: "minimal",
    showQueueProgress: false,
    showAlbum: false,
    showQualityBadge: false,
    showUpNextGlance: false,
    showShuttleControls: false,
    showVisualizerStrip: false,
    showSleepTimer: false,
    showLyricsButton: false,
    showPlaylistButton: false,
    showCastButton: false,
    showWatchPartyButton: false,
    showPiPButton: false,
    showFloatingUpNext: false,
    layout: "compact",
    artworkSize: "sm",
    scrubberStyle: "minimal",
    transportAlign: "compact",
    chromeStyle: "floating",
    accent: "mono",
    backdrop: "solid",
    titleScale: "compact",
  },
  centered: {
    ...STUDIO_DEFAULT,
    preset: "centered",
    layout: "centered",
    fieldOrder: "title-artist-album",
    textAlign: "center",
    artworkSize: "lg",
    transportAlign: "centered",
    chromeStyle: "floating",
    titleScale: "large",
  },
  vinyl: {
    ...STUDIO_DEFAULT,
    preset: "vinyl",
    artworkSize: "lg",
    artworkShape: "vinyl",
    scrubberStyle: "bar",
    chromeBehavior: "always-visible",
    accent: "gold",
  },
  cinema: {
    ...STUDIO_DEFAULT,
    preset: "cinema",
    showQualityBadge: false,
    showUpNextGlance: false,
    showVisualizerStrip: false,
    showLyricsButton: false,
    showPlaylistButton: false,
    showWatchPartyButton: false,
    layout: "artwork-right",
    fieldOrder: "title-artist-album",
    verticalAlign: "bottom",
    artworkShape: "sharp",
    scrubberStyle: "bar",
    chromeStyle: "floating",
    accent: "ice",
    backdrop: "oled",
    titleScale: "large",
  },
};

const LOOK_STORAGE_PREFIX = "beamfall.player.look.";
const LOOK_PREF_PREFIX = "player.look.";

const LIBRARY_TYPE_ALIASES: Record<string, PlayerLibraryType> = {
  music: "music",
  audiobook: "audiobooks",
  audiobooks: "audiobooks",
  podcast: "podcasts",
  podcasts: "podcasts",
  movie: "movies",
  movies: "movies",
  film: "movies",
  films: "movies",
  filmtv: "movies",
  tv: "tv",
  tvshow: "tv",
  tvshows: "tv",
  "tv-shows": "tv",
  series: "tv",
  shows: "tv",
  karaoke: "karaoke",
  live: "live",
  livetv: "live",
  "live-tv": "live",
  archive: "archive",
  familyarchive: "archive",
  "family-archive": "archive",
  photos: "archive",
  homevideo: "archive",
  default: "default",
};

const ICON_TO_LIBRARY_TYPE: Record<string, PlayerLibraryType> = {
  note: "music",
  headphones: "audiobooks",
  book: "audiobooks",
  broadcast: "podcasts",
  mic: "karaoke",
  tv: "tv",
  film: "movies",
  people: "archive",
  camera: "archive",
  image: "archive",
};

export function normalizeLibraryType(raw?: string | null): PlayerLibraryType {
  if (!raw) return "default";
  const cleaned = raw.trim().toLowerCase();
  if (!cleaned) return "default";
  return LIBRARY_TYPE_ALIASES[cleaned] ?? "default";
}

export function resolvePlayerLibraryType({
  pluginID,
  libraryIcon,
  credits,
  isAudio,
}: {
  pluginID?: string | null;
  libraryIcon?: string | null;
  credits?: readonly MediaCredit[];
  isAudio?: boolean;
}): PlayerLibraryType {
  const normalizedPlugin = pluginID?.trim().toLowerCase() ?? "";
  if (normalizedPlugin === "filmtv") {
    if (libraryIcon?.trim().toLowerCase() === "tv") return "tv";
    if (
      credits?.some(
        (credit) => credit.archetype === "container" && /^(series|season|show)$/i.test(credit.kind),
      )
    ) {
      return "tv";
    }
    return "movies";
  }
  if (normalizedPlugin) {
    const mapped = normalizeLibraryType(normalizedPlugin);
    if (mapped !== "default") return mapped;
  }
  const normalizedIcon = libraryIcon?.trim().toLowerCase() ?? "";
  if (normalizedIcon && ICON_TO_LIBRARY_TYPE[normalizedIcon]) {
    return ICON_TO_LIBRARY_TYPE[normalizedIcon];
  }
  return isAudio ? "music" : normalizeLibraryType("video");
}

/**
 * Shared baseline config for every library type. Defaults preserve the exact
 * "studio" rendering so existing tests and uncustomized sessions match.
 */
export function defaultPlayerLookFor(libraryType?: string | null): PlayerLookConfig {
  void normalizeLibraryType(libraryType);
  return { ...PLAYER_LOOK_PRESETS.studio };
}

export function playerLookCapabilitiesFor(
  libraryType?: string | null,
  hasAudioStage = false,
): PlayerLookCapabilities {
  const normalized = normalizeLibraryType(libraryType);
  switch (normalized) {
    case "music":
      return {
        supportsStageLayout: hasAudioStage,
        supportsArtwork: hasAudioStage,
        supportsQueueProgress: hasAudioStage,
        supportsArtist: hasAudioStage,
        supportsAlbum: hasAudioStage,
        supportsQualityBadge: hasAudioStage,
        supportsUpNextGlance: hasAudioStage,
        supportsWaveform: hasAudioStage,
        supportsVisualizer: hasAudioStage,
        supportsSkipButtons: true,
        supportsQueueControls: hasAudioStage,
        supportsShuttleControls: true,
        supportsSleepTimer: true,
        supportsLyricsButton: hasAudioStage,
        supportsPlaylistButton: true,
        supportsCastButton: true,
        supportsWatchPartyButton: true,
        supportsPiPButton: true,
        supportsFloatingUpNext: true,
      };
    case "audiobooks":
    case "podcasts":
      return {
        supportsStageLayout: hasAudioStage,
        supportsArtwork: hasAudioStage,
        supportsQueueProgress: hasAudioStage,
        supportsArtist: hasAudioStage,
        supportsAlbum: hasAudioStage,
        supportsQualityBadge: hasAudioStage,
        supportsUpNextGlance: false,
        supportsWaveform: hasAudioStage,
        supportsVisualizer: false,
        supportsSkipButtons: true,
        supportsQueueControls: false,
        supportsShuttleControls: true,
        supportsSleepTimer: true,
        supportsLyricsButton: false,
        supportsPlaylistButton: true,
        supportsCastButton: true,
        supportsWatchPartyButton: false,
        supportsPiPButton: false,
        supportsFloatingUpNext: true,
      };
    case "karaoke":
      return {
        supportsStageLayout: hasAudioStage,
        supportsArtwork: hasAudioStage,
        supportsQueueProgress: false,
        supportsArtist: hasAudioStage,
        supportsAlbum: false,
        supportsQualityBadge: false,
        supportsUpNextGlance: false,
        supportsWaveform: false,
        supportsVisualizer: hasAudioStage,
        supportsSkipButtons: true,
        supportsQueueControls: hasAudioStage,
        supportsShuttleControls: false,
        supportsSleepTimer: false,
        supportsLyricsButton: hasAudioStage,
        supportsPlaylistButton: true,
        supportsCastButton: true,
        supportsWatchPartyButton: true,
        supportsPiPButton: true,
        supportsFloatingUpNext: true,
      };
    case "movies":
      return {
        supportsStageLayout: false,
        supportsArtwork: false,
        supportsQueueProgress: false,
        supportsArtist: false,
        supportsAlbum: false,
        supportsQualityBadge: false,
        supportsUpNextGlance: false,
        supportsWaveform: false,
        supportsVisualizer: false,
        supportsSkipButtons: true,
        supportsQueueControls: false,
        supportsShuttleControls: true,
        supportsSleepTimer: true,
        supportsLyricsButton: false,
        supportsPlaylistButton: false,
        supportsCastButton: true,
        supportsWatchPartyButton: true,
        supportsPiPButton: true,
        supportsFloatingUpNext: true,
      };
    case "tv":
      return {
        supportsStageLayout: false,
        supportsArtwork: false,
        supportsQueueProgress: false,
        supportsArtist: false,
        supportsAlbum: false,
        supportsQualityBadge: false,
        supportsUpNextGlance: false,
        supportsWaveform: false,
        supportsVisualizer: false,
        supportsSkipButtons: true,
        supportsQueueControls: false,
        supportsShuttleControls: true,
        supportsSleepTimer: true,
        supportsLyricsButton: false,
        supportsPlaylistButton: true,
        supportsCastButton: true,
        supportsWatchPartyButton: true,
        supportsPiPButton: true,
        supportsFloatingUpNext: true,
      };
    case "archive":
      return {
        supportsStageLayout: false,
        supportsArtwork: false,
        supportsQueueProgress: false,
        supportsArtist: false,
        supportsAlbum: false,
        supportsQualityBadge: false,
        supportsUpNextGlance: false,
        supportsWaveform: false,
        supportsVisualizer: false,
        supportsSkipButtons: true,
        supportsQueueControls: false,
        supportsShuttleControls: true,
        supportsSleepTimer: false,
        supportsLyricsButton: false,
        supportsPlaylistButton: true,
        supportsCastButton: true,
        supportsWatchPartyButton: true,
        supportsPiPButton: true,
        supportsFloatingUpNext: true,
      };
    case "live":
      return {
        supportsStageLayout: false,
        supportsArtwork: false,
        supportsQueueProgress: false,
        supportsArtist: false,
        supportsAlbum: false,
        supportsQualityBadge: false,
        supportsUpNextGlance: false,
        supportsWaveform: false,
        supportsVisualizer: false,
        supportsSkipButtons: false,
        supportsQueueControls: false,
        supportsShuttleControls: false,
        supportsSleepTimer: false,
        supportsLyricsButton: false,
        supportsPlaylistButton: false,
        supportsCastButton: true,
        supportsWatchPartyButton: false,
        supportsPiPButton: true,
        supportsFloatingUpNext: false,
      };
    default:
      if (hasAudioStage) {
        return playerLookCapabilitiesFor("music", true);
      }
      return playerLookCapabilitiesFor("movies", false);
  }
}

export interface ResolvePlayerLookCapabilitiesOptions {
  libraryType?: string | null;
  hasAudioStage?: boolean;
  playerSpec?: PlayerSpec | null;
  hasLyrics?: boolean;
  hasQueue?: boolean;
}

/**
 * Intersects the library-type baseline capabilities with live server/plugin
 * PlayerSpec availability and item-level features (lyrics, queue).
 */
export function resolvePlayerLookCapabilities({
  libraryType,
  hasAudioStage = false,
  playerSpec,
  hasLyrics,
  hasQueue,
}: ResolvePlayerLookCapabilitiesOptions): PlayerLookCapabilities {
  const base = playerLookCapabilitiesFor(libraryType, hasAudioStage);
  const controls = playerSpec
    ? new Set([...playerSpec.transport.primary, ...playerSpec.transport.secondary])
    : null;
  const tabs = playerSpec ? new Set(playerSpec.sheet.tabs.map((entry) => entry.tab)) : null;

  const specAllowsAudioStage = !playerSpec || playerSpec.stage !== "video";
  const specAllowsVisualizer = !controls || controls.has("visualizer");
  const specAllowsLyrics = !controls || !tabs || controls.has("lyrics") || tabs.has("lyrics");
  const specAllowsQueue =
    !playerSpec ||
    (playerSpec.queue?.upNext !== "none" &&
      (Boolean(controls?.has("up-next")) ||
        Boolean(controls?.has("previous-item")) ||
        Boolean(controls?.has("next-item")) ||
        Boolean(tabs?.has("queue")) ||
        Boolean(tabs?.has("items"))));
  const specAllowsSkip =
    !playerSpec ||
    !controls ||
    controls.has("skip-back") ||
    controls.has("skip-forward") ||
    (playerSpec.stage === "audio" && !controls.has("live-edge"));
  const specAllowsShuttle =
    !playerSpec ||
    !controls ||
    !tabs ||
    controls.has("previous-item") ||
    controls.has("next-item") ||
    controls.has("previous-chapter") ||
    controls.has("next-chapter") ||
    tabs.has("chapters") ||
    tabs.has("items") ||
    tabs.has("queue");
  const specAllowsSleepTimer =
    !playerSpec ||
    (playerSpec.playbackOptions?.["sleep-timer"]?.offered !== false &&
      (Boolean(controls?.has("sleep-timer")) ||
        Boolean(tabs?.has("playback")) ||
        playerSpec.playbackOptions?.["sleep-timer"]?.offered === true));
  const specAllowsPlaylist =
    !playerSpec ||
    (playerSpec.queue?.upNext !== "none" &&
      (Boolean(controls?.has("up-next")) ||
        Boolean(tabs?.has("queue")) ||
        Boolean(tabs?.has("items"))));
  const specAllowsFloatingUpNext =
    !playerSpec ||
    ((playerSpec.queue?.upNext !== "none" ||
      (playerSpec.queue?.postPlay !== undefined && playerSpec.queue.postPlay !== "none")) &&
      (Boolean(controls?.has("up-next")) ||
        Boolean(controls?.has("next-item")) ||
        Boolean(tabs?.has("queue")) ||
        Boolean(tabs?.has("items")) ||
        (playerSpec.queue?.postPlay !== undefined && playerSpec.queue.postPlay !== "none")));

  const queueAvailable = hasQueue !== false;

  return {
    ...base,
    supportsStageLayout: base.supportsStageLayout && specAllowsAudioStage,
    supportsArtwork: base.supportsArtwork && specAllowsAudioStage,
    supportsQueueProgress:
      base.supportsQueueProgress && specAllowsAudioStage && specAllowsQueue && queueAvailable,
    supportsArtist: base.supportsArtist && specAllowsAudioStage,
    supportsAlbum: base.supportsAlbum && specAllowsAudioStage,
    supportsQualityBadge: base.supportsQualityBadge && specAllowsAudioStage,
    supportsUpNextGlance:
      base.supportsUpNextGlance &&
      specAllowsAudioStage &&
      specAllowsFloatingUpNext &&
      queueAvailable,
    supportsWaveform: base.supportsWaveform && specAllowsAudioStage,
    supportsVisualizer: base.supportsVisualizer && specAllowsAudioStage && specAllowsVisualizer,
    supportsSkipButtons: base.supportsSkipButtons && specAllowsSkip,
    supportsQueueControls:
      base.supportsQueueControls && specAllowsAudioStage && specAllowsQueue && queueAvailable,
    supportsShuttleControls: base.supportsShuttleControls && specAllowsShuttle,
    supportsSleepTimer: base.supportsSleepTimer && specAllowsSleepTimer,
    supportsLyricsButton:
      base.supportsLyricsButton && specAllowsAudioStage && specAllowsLyrics && hasLyrics !== false,
    supportsPlaylistButton: base.supportsPlaylistButton && specAllowsPlaylist && queueAvailable,
    supportsFloatingUpNext: base.supportsFloatingUpNext && specAllowsFloatingUpNext,
  };
}

export function clampPlayerLook(
  look: PlayerLookConfig,
  capabilities: PlayerLookCapabilities,
): PlayerLookConfig {
  return {
    ...look,
    showArtwork: capabilities.supportsArtwork && look.showArtwork,
    showQueueProgress: capabilities.supportsQueueProgress && look.showQueueProgress,
    showArtist: capabilities.supportsArtist && look.showArtist,
    showAlbum: capabilities.supportsAlbum && look.showAlbum,
    showQualityBadge: capabilities.supportsQualityBadge && look.showQualityBadge,
    showUpNextGlance: capabilities.supportsUpNextGlance && look.showUpNextGlance,
    showSkipButtons: capabilities.supportsSkipButtons && look.showSkipButtons,
    showQueueControls: capabilities.supportsQueueControls && look.showQueueControls,
    showShuttleControls: capabilities.supportsShuttleControls && look.showShuttleControls,
    showVisualizerStrip: capabilities.supportsVisualizer && look.showVisualizerStrip,
    showSleepTimer: capabilities.supportsSleepTimer && look.showSleepTimer,
    showLyricsButton: capabilities.supportsLyricsButton && look.showLyricsButton,
    showPlaylistButton: capabilities.supportsPlaylistButton && look.showPlaylistButton,
    showCastButton: capabilities.supportsCastButton && look.showCastButton,
    showWatchPartyButton: capabilities.supportsWatchPartyButton && look.showWatchPartyButton,
    showPiPButton: capabilities.supportsPiPButton && look.showPiPButton,
    showFloatingUpNext: capabilities.supportsFloatingUpNext && look.showFloatingUpNext,
    layout: capabilities.supportsStageLayout ? look.layout : STUDIO_DEFAULT.layout,
    fieldOrder: capabilities.supportsStageLayout ? look.fieldOrder : STUDIO_DEFAULT.fieldOrder,
    verticalAlign: capabilities.supportsStageLayout
      ? look.verticalAlign
      : STUDIO_DEFAULT.verticalAlign,
    textAlign: capabilities.supportsStageLayout ? look.textAlign : STUDIO_DEFAULT.textAlign,
    artworkSize: capabilities.supportsArtwork ? look.artworkSize : STUDIO_DEFAULT.artworkSize,
    artworkShape: capabilities.supportsArtwork ? look.artworkShape : STUDIO_DEFAULT.artworkShape,
    backdrop: capabilities.supportsStageLayout ? look.backdrop : STUDIO_DEFAULT.backdrop,
    scrubberStyle:
      !capabilities.supportsWaveform && look.scrubberStyle === "waveform"
        ? "bar"
        : look.scrubberStyle,
  };
}

export function playerLookStorageKey(libraryType?: string | null): string {
  return `${LOOK_STORAGE_PREFIX}${normalizeLibraryType(libraryType)}`;
}

export function playerLookPrefKey(libraryType?: string | null): string {
  return `${LOOK_PREF_PREFIX}${normalizeLibraryType(libraryType)}`;
}

const CONFIG_KEYS = Object.keys(STUDIO_DEFAULT) as (keyof PlayerLookConfig)[];
const COMPARE_KEYS = CONFIG_KEYS.filter((k) => k !== "preset") as Exclude<
  keyof PlayerLookConfig,
  "preset"
>[];

function isOneOf<T extends string>(value: unknown, allowed: readonly T[]): value is T {
  return typeof value === "string" && (allowed as readonly string[]).includes(value);
}

function sanitizeLookPatch(raw: unknown): PlayerLookPatch {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const obj = raw as Record<string, unknown>;
  const out: PlayerLookPatch = {};

  if (typeof obj.showArtwork === "boolean") out.showArtwork = obj.showArtwork;
  if (typeof obj.showQueueProgress === "boolean") out.showQueueProgress = obj.showQueueProgress;
  if (typeof obj.showArtist === "boolean") out.showArtist = obj.showArtist;
  if (typeof obj.showAlbum === "boolean") out.showAlbum = obj.showAlbum;
  if (typeof obj.showQualityBadge === "boolean") out.showQualityBadge = obj.showQualityBadge;
  if (typeof obj.showUpNextGlance === "boolean") out.showUpNextGlance = obj.showUpNextGlance;
  if (typeof obj.showSkipButtons === "boolean") out.showSkipButtons = obj.showSkipButtons;
  if (typeof obj.showQueueControls === "boolean") out.showQueueControls = obj.showQueueControls;
  if (typeof obj.showShuttleControls === "boolean")
    out.showShuttleControls = obj.showShuttleControls;
  if (typeof obj.showVisualizerStrip === "boolean")
    out.showVisualizerStrip = obj.showVisualizerStrip;
  if (typeof obj.showSleepTimer === "boolean") out.showSleepTimer = obj.showSleepTimer;
  if (typeof obj.showLyricsButton === "boolean") out.showLyricsButton = obj.showLyricsButton;
  if (typeof obj.showPlaylistButton === "boolean") out.showPlaylistButton = obj.showPlaylistButton;
  if (typeof obj.showCastButton === "boolean") out.showCastButton = obj.showCastButton;
  if (typeof obj.showWatchPartyButton === "boolean") {
    out.showWatchPartyButton = obj.showWatchPartyButton;
  }
  if (typeof obj.showPiPButton === "boolean") out.showPiPButton = obj.showPiPButton;
  if (typeof obj.showFloatingUpNext === "boolean") out.showFloatingUpNext = obj.showFloatingUpNext;

  if (isOneOf(obj.layout, PLAYER_LOOK_LAYOUTS)) out.layout = obj.layout;
  if (isOneOf(obj.fieldOrder, PLAYER_LOOK_FIELD_ORDERS)) out.fieldOrder = obj.fieldOrder;
  if (isOneOf(obj.verticalAlign, PLAYER_LOOK_VERTICAL_ALIGNS)) {
    out.verticalAlign = obj.verticalAlign;
  }
  if (isOneOf(obj.textAlign, PLAYER_LOOK_TEXT_ALIGNS)) out.textAlign = obj.textAlign;
  if (isOneOf(obj.artworkSize, PLAYER_LOOK_ARTWORK_SIZES)) out.artworkSize = obj.artworkSize;
  if (isOneOf(obj.artworkShape, PLAYER_LOOK_ARTWORK_SHAPES)) out.artworkShape = obj.artworkShape;
  if (isOneOf(obj.scrubberStyle, PLAYER_LOOK_SCRUBBER_STYLES)) {
    out.scrubberStyle = obj.scrubberStyle;
  }
  if (isOneOf(obj.transportAlign, PLAYER_LOOK_TRANSPORT_ALIGNS)) {
    out.transportAlign = obj.transportAlign;
  }
  if (isOneOf(obj.chromeStyle, PLAYER_LOOK_CHROME_STYLES)) out.chromeStyle = obj.chromeStyle;
  if (isOneOf(obj.chromeBehavior, PLAYER_LOOK_CHROME_BEHAVIORS)) {
    out.chromeBehavior = obj.chromeBehavior;
  }
  if (isOneOf(obj.accent, PLAYER_LOOK_ACCENTS)) out.accent = obj.accent;
  if (isOneOf(obj.backdrop, PLAYER_LOOK_BACKDROPS)) out.backdrop = obj.backdrop;
  if (isOneOf(obj.titleScale, PLAYER_LOOK_TITLE_SCALES)) out.titleScale = obj.titleScale;

  if (isOneOf(obj.preset, PLAYER_LOOK_PRESET_IDS) || obj.preset === "custom") {
    out.preset = obj.preset;
  }

  return out;
}

function matchesConfigValues(a: PlayerLookConfig, b: PlayerLookConfig): boolean {
  return COMPARE_KEYS.every((key) => a[key] === b[key]);
}

function resolveMatchedPreset(config: PlayerLookConfig): PlayerLookConfig {
  for (const id of PLAYER_LOOK_PRESET_IDS) {
    if (matchesConfigValues(config, PLAYER_LOOK_PRESETS[id])) {
      return { ...config, preset: id };
    }
  }
  return { ...config, preset: "custom" };
}

export function diffPlayerLookFromDefault(
  config: PlayerLookConfig,
  libraryType?: string | null,
): PlayerLookPatch {
  const baseline = defaultPlayerLookFor(libraryType);
  const diff: Record<string, unknown> = {};
  for (const key of COMPARE_KEYS) {
    if (config[key] !== baseline[key]) diff[key] = config[key];
  }
  if (Object.keys(diff).length > 0 && config.preset !== "custom") {
    diff.preset = config.preset;
  }
  return diff as PlayerLookPatch;
}

export function parsePlayerLookPatch(raw: string | null | undefined): PlayerLookPatch | null {
  if (!raw) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    const sanitized = sanitizeLookPatch(parsed);
    return Object.keys(sanitized).length > 0 ? sanitized : null;
  } catch {
    return null;
  }
}

export function mergePlayerLook(
  libraryType: string | null | undefined,
  ...patches: Array<PlayerLookPatch | null | undefined>
): PlayerLookConfig {
  let merged: PlayerLookConfig = defaultPlayerLookFor(libraryType);
  for (const patch of patches) {
    if (!patch) continue;
    merged = { ...merged, ...patch };
  }
  return resolveMatchedPreset(merged);
}

function readStoredLookPatch(libraryType: PlayerLibraryType): PlayerLookPatch | null {
  if (typeof window === "undefined") return null;
  try {
    return parsePlayerLookPatch(window.localStorage.getItem(playerLookStorageKey(libraryType)));
  } catch {
    return null;
  }
}

function writeStoredLookPatch(libraryType: PlayerLibraryType, patch: PlayerLookPatch): void {
  if (typeof window === "undefined") return;
  const key = playerLookStorageKey(libraryType);
  try {
    if (Object.keys(patch).length === 0) {
      window.localStorage.removeItem(key);
    } else {
      window.localStorage.setItem(key, JSON.stringify(patch));
    }
  } catch {
    /* blocked storage: customization still applies in memory */
  }
}

export function playerLookAttributes(look: PlayerLookConfig) {
  return {
    "data-look-layout": look.layout,
    "data-look-valign": look.verticalAlign,
    "data-look-align": look.textAlign,
    "data-look-art-size": look.artworkSize,
    "data-look-art-shape": look.artworkShape,
    "data-look-accent": look.accent,
    "data-look-backdrop": look.backdrop,
    "data-look-scale": look.titleScale,
    "data-look-scrubber": look.scrubberStyle,
    "data-look-transport": look.transportAlign,
    "data-look-chrome": look.chromeStyle,
  } as const;
}

export function usePlayerLook(
  libraryType?: string | null,
  clientPrefs?: readonly ClientPref[] | null,
  onPersistPref?: (key: string, value: string) => void,
) {
  const normalizedType = normalizeLibraryType(libraryType);
  const prefKey = playerLookPrefKey(normalizedType);

  const [localPatches, setLocalPatches] = useState<
    Partial<Record<PlayerLibraryType, PlayerLookPatch>>
  >(() => {
    const stored = readStoredLookPatch(normalizedType);
    return stored ? { [normalizedType]: stored } : {};
  });
  const dirtyTypesRef = useRef<Set<PlayerLibraryType>>(new Set());

  useEffect(() => {
    if (dirtyTypesRef.current.has(normalizedType)) return;
    const stored = readStoredLookPatch(normalizedType);
    setLocalPatches((prev) => {
      if (stored && !prev[normalizedType]) return { ...prev, [normalizedType]: stored };
      return prev;
    });
  }, [normalizedType]);

  const serverRawPref = useMemo(
    () => clientPrefs?.find((pref) => pref.key === prefKey)?.value,
    [clientPrefs, prefKey],
  );
  const serverPatch = useMemo(() => parsePlayerLookPatch(serverRawPref), [serverRawPref]);

  useEffect(() => {
    if (dirtyTypesRef.current.has(normalizedType)) return;
    if (serverPatch) {
      writeStoredLookPatch(normalizedType, serverPatch);
    }
  }, [normalizedType, serverPatch]);

  const look = useMemo(() => {
    if (dirtyTypesRef.current.has(normalizedType)) {
      return mergePlayerLook(normalizedType, localPatches[normalizedType]);
    }
    const stored = localPatches[normalizedType] ?? readStoredLookPatch(normalizedType);
    return mergePlayerLook(normalizedType, serverPatch ?? stored);
  }, [normalizedType, localPatches, serverPatch]);

  const isCustomized = useMemo(
    () => !matchesConfigValues(look, defaultPlayerLookFor(normalizedType)),
    [look, normalizedType],
  );

  const persist = useCallback(
    (nextConfig: PlayerLookConfig) => {
      const diff = diffPlayerLookFromDefault(nextConfig, normalizedType);
      dirtyTypesRef.current.add(normalizedType);
      setLocalPatches((prev) => ({ ...prev, [normalizedType]: diff }));
      writeStoredLookPatch(normalizedType, diff);
      const serialized = Object.keys(diff).length > 0 ? JSON.stringify(diff) : "";
      if (onPersistPref) {
        onPersistPref(prefKey, serialized);
      } else {
        void setClientPref(prefKey, serialized).catch(() => {});
      }
    },
    [normalizedType, prefKey, onPersistPref],
  );

  const updateLook = useCallback(
    (patch: PlayerLookPatch) => {
      const sanitized = sanitizeLookPatch(patch);
      const next = resolveMatchedPreset({ ...look, ...sanitized });
      persist(next);
    },
    [look, persist],
  );

  const applyPreset = useCallback(
    (presetId: PlayerLookPresetId) => {
      persist({ ...PLAYER_LOOK_PRESETS[presetId] });
    },
    [persist],
  );

  const resetLook = useCallback(() => {
    persist(defaultPlayerLookFor(normalizedType));
  }, [normalizedType, persist]);

  return {
    look,
    libraryType: normalizedType,
    updateLook,
    applyPreset,
    resetLook,
    isCustomized,
  };
}

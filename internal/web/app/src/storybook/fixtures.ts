import type { LiveSchedule, LiveSource, ScheduleSlot } from "@/lib/graphql/live";
import type { FixMatchCurrentInfo, FixMatchSourceInfo } from "@/lib/graphql/manage";
import type { PartySession, PartyStage } from "@/lib/graphql/party";
import type {
  BackupHistoryEntry,
  BackupKeyStatusInfo,
  BackupStatusInfo,
  ClientPref,
  ConsoleConfigInfo,
  DeviceInfo,
  EntityFieldInfo,
  EntityInfo,
  FixMatchCandidateInfo,
  GenericMediaInfo,
  HostMetricsInfo,
  ItemStateInfo,
  LibraryHealthInfo,
  LibraryInfo,
  LiveSessionInfo,
  MediaCredit,
  MediaFileDetail,
  MySessionInfo,
  NavigationManifest,
  PlaybackAdjustmentRanges,
  PlaybackMarker,
  PlayerDisplayInfo,
  PluginActivationInfo,
  PluginCatalogResultInfo,
  PluginDiagnosticsInfo,
  PluginRegistryConfigInfo,
  PluginSummary,
  PluginSurfaceDescriptor,
  PluginSurfaceQueryResponse,
  ProfileAdminInfo,
  ProfileSummary,
  RemoteAccessInfo,
  SessionInfo,
  SourceItem,
  SubscriptionInfo,
  UnmatchedItemInfo,
} from "@/lib/graphql/types";

// ---------------------------------------------------------------------------
// Deterministic inline SVG artwork generators (zero network, zero 404s)
// ---------------------------------------------------------------------------

interface ArtPalette {
  bgStart: string;
  bgEnd: string;
  accent: string;
  accentSoft: string;
  ink: string;
  mutedInk: string;
}

const ART_PALETTES: readonly ArtPalette[] = [
  {
    bgStart: "#0f172a",
    bgEnd: "#1e293b",
    accent: "#38bdf8",
    accentSoft: "#0ea5e9",
    ink: "#f8fafc",
    mutedInk: "#94a3b8",
  },
  {
    bgStart: "#18181b",
    bgEnd: "#27272a",
    accent: "#f59e0b",
    accentSoft: "#d97706",
    ink: "#fafafa",
    mutedInk: "#a1a1aa",
  },
  {
    bgStart: "#141e27",
    bgEnd: "#1d3557",
    accent: "#2dd4bf",
    accentSoft: "#14b8a6",
    ink: "#f1f5f9",
    mutedInk: "#94a3b8",
  },
  {
    bgStart: "#23192d",
    bgEnd: "#3b1f4b",
    accent: "#fb7185",
    accentSoft: "#e11d48",
    ink: "#fdf2f8",
    mutedInk: "#cbd5e1",
  },
  {
    bgStart: "#16241c",
    bgEnd: "#1f3a2e",
    accent: "#4ade80",
    accentSoft: "#16a34a",
    ink: "#f0fdf4",
    mutedInk: "#9ca3af",
  },
];

function hashSeed(input: string): number {
  let hash = 2166136261;
  for (let i = 0; i < input.length; i++) {
    hash ^= input.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0;
}

function escapeXml(value: string): string {
  return value
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&apos;");
}

function splitTitleLines(title: string, maxChars: number, maxLines: number): string[] {
  const words = title.trim().split(/\s+/).filter(Boolean);
  if (words.length === 0) return [""];
  const lines: string[] = [];
  let current = "";
  for (const word of words) {
    const candidate = current ? `${current} ${word}` : word;
    if (candidate.length <= maxChars || current === "") {
      current = candidate;
    } else {
      lines.push(current);
      current = word;
      if (lines.length === maxLines - 1) break;
    }
  }
  if (current) lines.push(current);
  if (lines.length > maxLines) return lines.slice(0, maxLines);
  return lines;
}

function encodeSvgDataUri(svg: string): string {
  return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`;
}

/** Crisp 2:3 movie/series poster SVG data URI. */
export function createPosterSvgDataUri(title: string, subtitle = "", seed = title): string {
  const h = hashSeed(seed);
  const p = ART_PALETTES[h % ART_PALETTES.length];
  const lines = splitTitleLines(title, 15, 3);
  const cx = 190 + (h % 70);
  const cy = 140 + ((h >> 4) % 60);
  const r1 = 84 + ((h >> 8) % 36);
  const titleSvg = lines
    .map(
      (line, idx) =>
        `<text x="24" y="${336 + idx * 32}" font-family="system-ui, -apple-system, sans-serif" font-size="26" font-weight="700" fill="${p.ink}">${escapeXml(line)}</text>`,
    )
    .join("");
  const subSvg = subtitle
    ? `<text x="24" y="446" font-family="system-ui, -apple-system, sans-serif" font-size="13" font-weight="600" letter-spacing="1.2" fill="${p.mutedInk}">${escapeXml(subtitle.toUpperCase())}</text>`
    : "";

  return encodeSvgDataUri(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 480" width="320" height="480">` +
      `<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1">` +
      `<stop offset="0%" stop-color="${p.bgStart}"/><stop offset="100%" stop-color="${p.bgEnd}"/>` +
      `</linearGradient></defs>` +
      `<rect width="320" height="480" fill="url(#g)"/>` +
      `<circle cx="${cx}" cy="${cy}" r="${r1}" fill="${p.accent}" fill-opacity="0.18"/>` +
      `<circle cx="${cx - 42}" cy="${cy + 34}" r="${Math.round(r1 * 0.62)}" fill="${p.accentSoft}" fill-opacity="0.28"/>` +
      `<rect x="24" y="28" width="44" height="4" rx="2" fill="${p.accent}"/>` +
      `<path d="M0 280 L320 230 L320 480 L0 480 Z" fill="${p.bgStart}" fill-opacity="0.72"/>` +
      titleSvg +
      subSvg +
      `</svg>`,
  );
}

/** Crisp 1:1 square album/track artwork SVG data URI. */
export function createSquareArtSvgDataUri(title: string, subtitle = "", seed = title): string {
  const h = hashSeed(`sq:${seed}`);
  const p = ART_PALETTES[h % ART_PALETTES.length];
  const lines = splitTitleLines(title, 16, 2);
  const rings = [48, 76, 106]
    .map(
      (r, i) =>
        `<circle cx="160" cy="128" r="${r}" fill="none" stroke="${p.accent}" stroke-opacity="${(0.38 - i * 0.1).toFixed(2)}" stroke-width="2"/>`,
    )
    .join("");
  const titleSvg = lines
    .map(
      (line, idx) =>
        `<text x="22" y="${258 + idx * 24}" font-family="system-ui, -apple-system, sans-serif" font-size="20" font-weight="700" fill="${p.ink}">${escapeXml(line)}</text>`,
    )
    .join("");
  const subSvg = subtitle
    ? `<text x="22" y="298" font-family="system-ui, -apple-system, sans-serif" font-size="12" font-weight="500" fill="${p.mutedInk}">${escapeXml(subtitle)}</text>`
    : "";

  return encodeSvgDataUri(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 320" width="320" height="320">` +
      `<defs><linearGradient id="sq" x1="0" y1="0" x2="1" y2="1">` +
      `<stop offset="0%" stop-color="${p.bgStart}"/><stop offset="100%" stop-color="${p.bgEnd}"/>` +
      `</linearGradient></defs>` +
      `<rect width="320" height="320" fill="url(#sq)"/>` +
      rings +
      `<circle cx="160" cy="128" r="18" fill="${p.accent}" fill-opacity="0.85"/>` +
      `<rect x="0" y="220" width="320" height="100" fill="${p.bgStart}" fill-opacity="0.78"/>` +
      titleSvg +
      subSvg +
      `</svg>`,
  );
}

/** Crisp 16:9 widescreen backdrop SVG data URI. */
export function createBackdropSvgDataUri(title: string, subtitle = "", seed = title): string {
  const h = hashSeed(`bd:${seed}`);
  const p = ART_PALETTES[h % ART_PALETTES.length];
  const waveY = 240 + (h % 60);
  const subSvg = subtitle
    ? `<text x="48" y="458" font-family="system-ui, -apple-system, sans-serif" font-size="18" font-weight="600" letter-spacing="1.4" fill="${p.accent}">${escapeXml(subtitle.toUpperCase())}</text>`
    : "";

  return encodeSvgDataUri(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 540" width="960" height="540">` +
      `<defs><linearGradient id="bd" x1="0" y1="0" x2="1" y2="1">` +
      `<stop offset="0%" stop-color="${p.bgStart}"/><stop offset="100%" stop-color="${p.bgEnd}"/>` +
      `</linearGradient></defs>` +
      `<rect width="960" height="540" fill="url(#bd)"/>` +
      `<circle cx="720" cy="180" r="210" fill="${p.accent}" fill-opacity="0.14"/>` +
      `<circle cx="620" cy="240" r="130" fill="${p.accentSoft}" fill-opacity="0.18"/>` +
      `<path d="M0 ${waveY} Q260 ${waveY - 70} 520 ${waveY + 20} T960 ${waveY - 30} L960 540 L0 540 Z" fill="${p.bgStart}" fill-opacity="0.65"/>` +
      `<text x="48" y="424" font-family="system-ui, -apple-system, sans-serif" font-size="42" font-weight="700" fill="${p.ink}">${escapeXml(title)}</text>` +
      subSvg +
      `</svg>`,
  );
}

/** Crisp 1:1 person/profile avatar SVG data URI. */
export function createAvatarSvgDataUri(name: string, seed = name): string {
  const h = hashSeed(`av:${seed}`);
  const p = ART_PALETTES[h % ART_PALETTES.length];
  const parts = name.trim().split(/\s+/).filter(Boolean);
  const initials =
    parts.length >= 2
      ? `${parts[0][0] ?? ""}${parts[parts.length - 1][0] ?? ""}`.toUpperCase()
      : (parts[0] ?? "?").slice(0, 2).toUpperCase();

  return encodeSvgDataUri(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 160 160" width="160" height="160">` +
      `<defs><linearGradient id="av" x1="0" y1="0" x2="1" y2="1">` +
      `<stop offset="0%" stop-color="${p.bgStart}"/><stop offset="100%" stop-color="${p.bgEnd}"/>` +
      `</linearGradient></defs>` +
      `<rect width="160" height="160" rx="80" fill="url(#av)"/>` +
      `<circle cx="80" cy="80" r="68" fill="none" stroke="${p.accent}" stroke-opacity="0.45" stroke-width="3"/>` +
      `<text x="80" y="94" text-anchor="middle" font-family="system-ui, -apple-system, sans-serif" font-size="46" font-weight="700" fill="${p.ink}">${escapeXml(initials)}</text>` +
      `</svg>`,
  );
}

/** Deterministic audio waveform envelope in [0.08, 0.98] for lossless tracks. */
export function createWaveformPeaks(seed: string, length = 160): number[] {
  let state = hashSeed(`wf:${seed}`) || 1;
  const peaks: number[] = [];
  for (let i = 0; i < length; i++) {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    const rand = (state & 0xffff) / 0xffff;
    const envelope = Math.sin((i / Math.max(1, length - 1)) * Math.PI);
    const value = 0.14 + (0.25 + 0.6 * envelope) * rand;
    peaks.push(Number(Math.min(0.98, Math.max(0.08, value)).toFixed(3)));
  }
  return peaks;
}

// ---------------------------------------------------------------------------
// Core Session, Profiles & Manifest Fixtures
// ---------------------------------------------------------------------------

export const STORY_SESSION: SessionInfo = {
  deviceRole: "manager",
  profileID: "prof-russell",
  profile: "adult",
  revealed: true,
  revealPinSet: true,
  subtitleLanguages: ["en", "fr"],
};

export const STORY_PROFILES: ProfileSummary[] = [
  {
    id: "prof-russell",
    name: "Russell",
    kind: "adult",
    entryPinSet: false,
    pictureURL: createAvatarSvgDataUri("Russell Lewis"),
  },
  {
    id: "prof-elena",
    name: "Elena",
    kind: "adult",
    entryPinSet: true,
    pictureURL: createAvatarSvgDataUri("Elena Rostova"),
  },
  {
    id: "prof-kids",
    name: "Living Room Kids",
    kind: "managed",
    entryPinSet: false,
    pictureURL: createAvatarSvgDataUri("Kids"),
  },
];

export const STORY_ADMIN_PROFILES: ProfileAdminInfo[] = [
  {
    id: "prof-russell",
    name: "Russell",
    kind: "adult",
    disabled: false,
    entryPinSet: false,
    pictureURL: STORY_PROFILES[0].pictureURL,
  },
  {
    id: "prof-elena",
    name: "Elena",
    kind: "adult",
    disabled: false,
    entryPinSet: true,
    pictureURL: STORY_PROFILES[1].pictureURL,
  },
  {
    id: "prof-kids",
    name: "Living Room Kids",
    kind: "managed",
    disabled: false,
    entryPinSet: false,
    pictureURL: STORY_PROFILES[2].pictureURL,
  },
];

export const STORY_LIBRARIES: LibraryInfo[] = [
  {
    id: "lib-films",
    title: "Cinema",
    pluginID: "tmdb-metadata",
    previewClips: true,
    showOnHome: true,
    restricted: false,
    roots: ["/media/cinema"],
    icon: "film",
    defaultIcon: "film",
    mediaClasses: ["video"],
    capabilities: ["metadata", "artwork", "subtitles"],
    sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T04:10:00Z" },
  },
  {
    id: "lib-series",
    title: "Series",
    pluginID: "tmdb-metadata",
    previewClips: true,
    showOnHome: true,
    restricted: false,
    roots: ["/media/series"],
    icon: "tv",
    defaultIcon: "tv",
    mediaClasses: ["video"],
    capabilities: ["metadata", "artwork", "subtitles"],
    sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T04:12:00Z" },
  },
  {
    id: "lib-music",
    title: "Lossless Audio",
    pluginID: "musicbrainz-flac",
    previewClips: false,
    showOnHome: true,
    restricted: false,
    roots: ["/media/flac"],
    icon: "music",
    defaultIcon: "music",
    mediaClasses: ["audio"],
    capabilities: ["metadata", "artwork", "lyrics"],
    sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T03:55:00Z" },
  },
  {
    id: "lib-docs",
    title: "Field Archives",
    pluginID: null,
    previewClips: false,
    showOnHome: false,
    restricted: false,
    roots: ["/media/archives"],
    icon: "folder",
    defaultIcon: "folder",
    mediaClasses: ["video"],
    capabilities: [],
    sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T02:30:00Z" },
  },
];

export const STORY_LIBRARIES_DEGRADED: LibraryInfo[] = STORY_LIBRARIES.map((lib) =>
  lib.id === "lib-series"
    ? {
        ...lib,
        sourceHealth: { state: "notAnswering", lastSuccessAt: "2026-12-14T19:40:00Z" },
      }
    : lib,
);

// ---------------------------------------------------------------------------
// People / Cast Fixtures
// ---------------------------------------------------------------------------

export const STORY_PEOPLE: Record<string, EntityInfo> = {
  "person-elena": {
    id: "person-elena",
    kind: "person",
    kindDisplayName: "Person",
    title: "Elena Rostova",
    archetype: "person",
    artworkSlots: { poster: createAvatarSvgDataUri("Elena Rostova", "person-elena") },
    fields: [
      { name: "role", type: "text", value: "Director & Screenwriter", label: "Role" },
      { name: "origin", type: "text", value: "Reykjavik, Iceland", label: "Origin" },
    ],
  },
  "person-clara": {
    id: "person-clara",
    kind: "artist",
    kindDisplayName: "Artist",
    title: "Clara Vance",
    archetype: "person",
    artworkSlots: { poster: createAvatarSvgDataUri("Clara Vance", "person-clara") },
    fields: [
      { name: "instrument", type: "text", value: "Analog Tape & Modular Synth", label: "Primary" },
      { name: "origin", type: "text", value: "Bergen, Norway", label: "Origin" },
    ],
  },
  "person-marcus": {
    id: "person-marcus",
    kind: "person",
    kindDisplayName: "Person",
    title: "Marcus Thorne",
    archetype: "person",
    artworkSlots: { poster: createAvatarSvgDataUri("Marcus Thorne", "person-marcus") },
    fields: [{ name: "role", type: "text", value: "Actor", label: "Role" }],
  },
  "person-maya": {
    id: "person-maya",
    kind: "person",
    kindDisplayName: "Person",
    title: "Maya Lin",
    archetype: "person",
    artworkSlots: { poster: createAvatarSvgDataUri("Maya Lin", "person-maya") },
    fields: [{ name: "role", type: "text", value: "Actor", label: "Role" }],
  },
};

export const STORY_FILM_CREDITS: MediaCredit[] = [
  {
    entityID: "person-elena",
    title: "Elena Rostova",
    kind: "person",
    kindDisplayName: "Director",
    archetype: "person",
    relation: "Director",
    artworkSlots: { poster: createAvatarSvgDataUri("Elena Rostova", "person-elena") },
  },
  {
    entityID: "person-marcus",
    title: "Marcus Thorne",
    kind: "person",
    kindDisplayName: "Cast",
    archetype: "person",
    relation: "Actor",
    attributes: { role: "Dr. Aris Vance" },
    artworkSlots: { poster: createAvatarSvgDataUri("Marcus Thorne", "person-marcus") },
  },
  {
    entityID: "person-maya",
    title: "Maya Lin",
    kind: "person",
    kindDisplayName: "Cast",
    archetype: "person",
    relation: "Actor",
    attributes: { role: "Commander Sato" },
    artworkSlots: { poster: createAvatarSvgDataUri("Maya Lin", "person-maya") },
  },
  {
    entityID: "person-clara",
    title: "Clara Vance",
    kind: "artist",
    kindDisplayName: "Composer",
    archetype: "person",
    relation: "Composer",
    artworkSlots: { poster: createAvatarSvgDataUri("Clara Vance", "person-clara") },
  },
];

// ---------------------------------------------------------------------------
// Films & Shows & Episodes Fixtures
// ---------------------------------------------------------------------------

function makeFilmItem(input: {
  id: string;
  title: string;
  year: number;
  durationSeconds: number;
  certification: string;
  audienceScore: number;
  summary: string;
  byline: string[];
  engagement?: SourceItem["engagement"];
}): SourceItem {
  const poster = createPosterSvgDataUri(
    input.title,
    `${input.year} · ${input.certification}`,
    input.id,
  );
  const backdrop = createBackdropSvgDataUri(input.title, input.byline.join(" · "), input.id);
  return {
    id: input.id,
    kind: "media",
    mediaClass: "video",
    libraryID: "lib-films",
    title: input.title,
    year: input.year,
    durationSeconds: input.durationSeconds,
    certification: input.certification,
    audienceScore: input.audienceScore,
    audienceScoreVotes: 1420 + (hashSeed(input.id) % 3000),
    summary: input.summary,
    byline: input.byline,
    artwork: { poster, dominantColor: "var(--accent-primary)" },
    artworkSlots: { poster, backdrop },
    engagement: input.engagement,
  };
}

export const STORY_FILMS: SourceItem[] = [
  makeFilmItem({
    id: "film-meridian",
    title: "The Meridian Protocol",
    year: 2026,
    durationSeconds: 8340,
    certification: "PG-13",
    audienceScore: 8.7,
    summary:
      "When an orbital relay falls silent above the Arctic Circle, a deep-space cartographer races a solar storm to recover the last analog flight log.",
    byline: ["Elena Rostova"],
    engagement: { positionSeconds: 2940, durationSeconds: 8340 },
  }),
  makeFilmItem({
    id: "film-solstice",
    title: "Solstice Drift",
    year: 2026,
    durationSeconds: 7260,
    certification: "PG-13",
    audienceScore: 8.5,
    summary:
      "Two hydrographers aboard a research icebreaker trace an anomalous acoustic beacon drifting beneath the winter pack.",
    byline: ["Elena Rostova"],
    engagement: { completed: true, durationSeconds: 7260 },
  }),
  makeFilmItem({
    id: "film-harbor",
    title: "Harbor of Glass",
    year: 2024,
    durationSeconds: 6840,
    certification: "R",
    audienceScore: 8.9,
    summary:
      "In a fog-bound shipyard, a maritime archivist uncovers forged salvage manifests linking three vanished freighters.",
    byline: ["Soren Lindqvist"],
  }),
  makeFilmItem({
    id: "film-almanac",
    title: "Cartographer's Almanac",
    year: 2025,
    durationSeconds: 6180,
    certification: "PG",
    audienceScore: 8.2,
    summary:
      "A handwritten survey notebook leads a coastal postman across six tidal islands before the autumn equinox.",
    byline: ["Kaito Mori"],
  }),
  makeFilmItem({
    id: "film-telemetry",
    title: "A Quiet Telemetry",
    year: 2023,
    durationSeconds: 5940,
    certification: "PG-13",
    audienceScore: 7.9,
    summary:
      "During a 48-hour blackout at a mountain radio observatory, an engineer decodes an unscheduled calibration burst.",
    byline: ["Elena Rostova"],
    engagement: { positionSeconds: 1120, durationSeconds: 5940 },
  }),
  makeFilmItem({
    id: "film-station-nine",
    title: "Winter at Station Nine",
    year: 2025,
    durationSeconds: 7620,
    certification: "PG-13",
    audienceScore: 8.6,
    summary:
      "Cut off until spring thaw, a four-person weather crew restores an abandoned shortwave beacon on the ridge.",
    byline: ["Soren Lindqvist"],
    engagement: { completed: true, durationSeconds: 7620 },
  }),
  makeFilmItem({
    id: "film-sodium",
    title: "Sodium Lamps",
    year: 2022,
    durationSeconds: 6420,
    certification: "PG",
    audienceScore: 8.1,
    summary:
      "Over one rainy night shift, a municipal transit dispatcher guides the final commuter train around a flooded viaduct.",
    byline: ["Kaito Mori"],
  }),
  makeFilmItem({
    id: "film-fjord",
    title: "Fjord Signal",
    year: 2024,
    durationSeconds: 7080,
    certification: "PG",
    audienceScore: 8.4,
    summary:
      "An acoustic technician calibrates hydrophone arrays along a glacial inlet and records an uncharted migration.",
    byline: ["Elena Rostova"],
  }),
];

export const STORY_EPISODES: SourceItem[] = [
  {
    id: "ep-northern-101",
    kind: "media",
    mediaClass: "video",
    libraryID: "lib-series",
    title: "Cold Carrier",
    subtitle: { en: "Season 1 · Episode 1" },
    sequence: 1,
    index: 1,
    year: 2024,
    durationSeconds: 3120,
    certification: "TV-14",
    audienceScore: 8.8,
    summary:
      "The northern relay picks up a time-shifted distress call from a decommissioned ice station.",
    container: {
      id: "show-northern-array",
      title: "Northern Array",
      artwork: {
        poster: createPosterSvgDataUri("Northern Array", "Series · 2024", "show-northern-array"),
      },
    },
    artwork: {
      poster: createBackdropSvgDataUri("Cold Carrier", "S01E01", "ep-northern-101"),
    },
    artworkSlots: {
      poster: createBackdropSvgDataUri("Cold Carrier", "S01E01", "ep-northern-101"),
      backdrop: createBackdropSvgDataUri(
        "Cold Carrier",
        "Northern Array · S01E01",
        "ep-northern-101",
      ),
    },
    engagement: { completed: true, durationSeconds: 3120 },
  },
  {
    id: "ep-northern-102",
    kind: "media",
    mediaClass: "video",
    libraryID: "lib-series",
    title: "Drift Ice Telemetry",
    subtitle: { en: "Season 1 · Episode 2" },
    sequence: 1,
    index: 2,
    year: 2024,
    durationSeconds: 3240,
    certification: "TV-14",
    audienceScore: 9.0,
    summary: "A salvage helicopter lands before the squall and recovers three magnetic tape reels.",
    container: {
      id: "show-northern-array",
      title: "Northern Array",
      artwork: {
        poster: createPosterSvgDataUri("Northern Array", "Series · 2024", "show-northern-array"),
      },
    },
    artwork: {
      poster: createBackdropSvgDataUri("Drift Ice Telemetry", "S01E02", "ep-northern-102"),
    },
    artworkSlots: {
      poster: createBackdropSvgDataUri("Drift Ice Telemetry", "S01E02", "ep-northern-102"),
      backdrop: createBackdropSvgDataUri(
        "Drift Ice Telemetry",
        "Northern Array · S01E02",
        "ep-northern-102",
      ),
    },
    engagement: { positionSeconds: 1480, durationSeconds: 3240 },
  },
  {
    id: "ep-northern-201",
    kind: "media",
    mediaClass: "video",
    libraryID: "lib-series",
    title: "Station Four",
    subtitle: { en: "Season 2 · Episode 1" },
    sequence: 2,
    index: 1,
    year: 2025,
    durationSeconds: 3180,
    certification: "TV-14",
    audienceScore: 9.1,
    summary:
      "Telemetry from the outer buoy reveals an encrypted carrier wave repeating every twelve minutes.",
    container: {
      id: "show-northern-array",
      title: "Northern Array",
      artwork: {
        poster: createPosterSvgDataUri("Northern Array", "Series · 2024", "show-northern-array"),
      },
    },
    artwork: {
      poster: createBackdropSvgDataUri("Station Four", "S02E01", "ep-northern-201"),
    },
    artworkSlots: {
      poster: createBackdropSvgDataUri("Station Four", "S02E01", "ep-northern-201"),
      backdrop: createBackdropSvgDataUri(
        "Station Four",
        "Northern Array · S02E01",
        "ep-northern-201",
      ),
    },
  },
];

// ---------------------------------------------------------------------------
// Lossless FLAC Albums, Tracks, Waveform Peaks & Lyrics
// ---------------------------------------------------------------------------

const ALBUM_ART_TRAINS = createSquareArtSvgDataUri(
  "Tape Loops for Late Trains",
  "Clara Vance · 24-bit / 96 kHz",
  "album-trains",
);

const ALBUM_ART_NOCTURNES = createSquareArtSvgDataUri(
  "Nocturnes in Brass & Static",
  "Kaito Mori · 24-bit / 48 kHz",
  "album-nocturnes",
);

const TRACK_TITLES_TRAINS = [
  "Overture for Sodium Lamps",
  "Platform Nine at Dusk",
  "Signal Box 14",
  "Rain on the Overpass",
  "Last Freight East",
  "Amber Glass",
  "Telemetry Waltz",
  "Harbour Foghorn",
];

export const STORY_TRACKS: SourceItem[] = TRACK_TITLES_TRAINS.map((title, idx) => ({
  id: `trk-trains-${idx + 1}`,
  kind: "media",
  mediaClass: "audio",
  libraryID: "lib-music",
  title,
  sequence: 1,
  index: idx + 1,
  year: 2025,
  durationSeconds: 210 + idx * 27,
  byline: ["Clara Vance"],
  subtitle: { en: "24-bit / 96 kHz FLAC" },
  container: {
    id: "album-trains",
    title: "Tape Loops for Late Trains",
    artwork: { poster: ALBUM_ART_TRAINS },
  },
  artwork: { poster: ALBUM_ART_TRAINS },
  artworkSlots: { poster: ALBUM_ART_TRAINS },
}));

export const STORY_TRACK_PEAKS: Record<string, number[]> = Object.fromEntries(
  STORY_TRACKS.map((trk) => [trk.id, createWaveformPeaks(trk.id)]),
);

export const STORY_ALBUMS: Record<string, EntityInfo> = {
  "album-trains": {
    id: "album-trains",
    kind: "album",
    kindDisplayName: "Album",
    title: "Tape Loops for Late Trains",
    archetype: "container",
    audioForm: "long-form",
    artworkSlots: { poster: ALBUM_ART_TRAINS },
    fields: [
      { name: "artist", type: "text", value: "Clara Vance", label: "Artist" },
      { name: "year", type: "text", value: "2025", label: "Year" },
      { name: "format", type: "text", value: "FLAC 24-bit / 96 kHz · Lossless", label: "Format" },
      { name: "label", type: "text", value: "Fjord Magnetic", label: "Label" },
    ],
    relatedEntities: [
      {
        kind: "artist",
        direction: "parent",
        kindDisplayName: "Artist",
        archetype: "person",
        items: [
          {
            id: "person-clara",
            kind: "artist",
            title: "Clara Vance",
            artwork: { poster: createAvatarSvgDataUri("Clara Vance", "person-clara") },
            artworkSlots: { poster: createAvatarSvgDataUri("Clara Vance", "person-clara") },
          },
        ],
      },
    ],
  },
  "album-nocturnes": {
    id: "album-nocturnes",
    kind: "album",
    kindDisplayName: "Album",
    title: "Nocturnes in Brass & Static",
    archetype: "container",
    audioForm: "long-form",
    artworkSlots: { poster: ALBUM_ART_NOCTURNES },
    fields: [
      { name: "artist", type: "text", value: "Kaito Mori", label: "Artist" },
      { name: "year", type: "text", value: "2024", label: "Year" },
      { name: "format", type: "text", value: "FLAC 24-bit / 48 kHz · Lossless", label: "Format" },
    ],
  },
};

// ---------------------------------------------------------------------------
// Collections & Category Entities (for Entity Master-Detail Browse)
// ---------------------------------------------------------------------------

export const STORY_COLLECTIONS: Record<string, EntityInfo> = {
  "col-arctic-cinema": {
    id: "col-arctic-cinema",
    kind: "collection",
    kindDisplayName: "Collection",
    title: "Arctic & Orbital Cinema",
    archetype: "category",
    artworkSlots: {
      poster: createPosterSvgDataUri("Arctic & Orbital Cinema", "Curated Collection", "col-arctic"),
      backdrop: createBackdropSvgDataUri(
        "Arctic & Orbital Cinema",
        "8 Films · 4K HDR",
        "col-arctic",
      ),
    },
    fields: [
      {
        name: "summary",
        type: "text",
        value:
          "Slow-burn expeditions, telemetry mysteries, and winter chamber dramas curated for late-night screening.",
        label: "Overview",
      },
      { name: "curator", type: "text", value: "Household Cinema Club", label: "Curated by" },
    ],
  },
  "show-northern-array": {
    id: "show-northern-array",
    kind: "series",
    kindDisplayName: "Series",
    title: "Northern Array",
    archetype: "container",
    artworkSlots: {
      poster: createPosterSvgDataUri("Northern Array", "Series · 2024–2025", "show-northern-array"),
      backdrop: createBackdropSvgDataUri(
        "Northern Array",
        "2 Seasons · 3 Episodes",
        "show-northern-array",
      ),
    },
    fields: [
      {
        name: "summary",
        type: "text",
        value:
          "Acoustic engineers at an Arctic listening post investigate an unscheduled signal repeating from under the ice.",
        label: "Overview",
      },
      { name: "certification", type: "text", value: "TV-14", label: "Rating" },
      { name: "score", type: "text", value: "9.0 / 10", label: "Audience Score" },
    ],
  },
};

// ---------------------------------------------------------------------------
// Detailed Media Records, Tracks, Files, Markers & Item States
// ---------------------------------------------------------------------------

export const STORY_MEDIA_DETAILS: Record<string, GenericMediaInfo> = {
  ...Object.fromEntries(
    STORY_FILMS.map((film, index) => [
      film.id,
      {
        id: film.id,
        title: film.title,
        summary: film.summary,
        year: film.year,
        favorited: index === 0 || index === 2,
        durationSeconds: film.durationSeconds,
        mediaClass: "video",
        libraryID: "lib-films",
        artworkSlots: film.artworkSlots,
        videoWidth: 3840,
        videoHeight: 2160,
        classLabel: "Film",
        credits: STORY_FILM_CREDITS,
        metadataAttribution: {
          providerName: "TMDB",
          text: "Metadata via TMDB",
          url: "https://www.themoviedb.org/",
        },
      } satisfies GenericMediaInfo,
    ]),
  ),
  ...Object.fromEntries(
    STORY_EPISODES.map((ep) => [
      ep.id,
      {
        id: ep.id,
        title: ep.title,
        summary: ep.summary,
        year: ep.year,
        favorited: ep.id === "ep-northern-102",
        durationSeconds: ep.durationSeconds,
        mediaClass: "video",
        libraryID: "lib-series",
        sequence: ep.sequence,
        index: ep.index,
        headline: ep.title,
        classLabel: "Episode",
        artworkSlots: ep.artworkSlots,
        videoWidth: 3840,
        videoHeight: 2160,
        credits: [
          STORY_FILM_CREDITS[0],
          {
            entityID: "show-northern-array",
            title: "Northern Array",
            kind: "series",
            kindDisplayName: "Series",
            archetype: "container",
            relation: "series",
            artworkSlots: STORY_COLLECTIONS["show-northern-array"].artworkSlots,
          },
        ],
      } satisfies GenericMediaInfo,
    ]),
  ),
  ...Object.fromEntries(
    STORY_TRACKS.map((trk, idx) => [
      trk.id,
      {
        id: trk.id,
        title: trk.title,
        year: trk.year,
        favorited: idx === 0 || idx === 3,
        durationSeconds: trk.durationSeconds,
        mediaClass: "audio",
        libraryID: "lib-music",
        sequence: trk.sequence,
        index: trk.index,
        headline: trk.title,
        classLabel: "Track",
        artworkSlots: trk.artworkSlots,
        credits: [
          {
            entityID: "person-clara",
            title: "Clara Vance",
            kind: "artist",
            kindDisplayName: "Artist",
            archetype: "person",
            relation: "artist",
            artworkSlots: STORY_PEOPLE["person-clara"].artworkSlots,
          },
          {
            entityID: "album-trains",
            title: "Tape Loops for Late Trains",
            kind: "album",
            kindDisplayName: "Album",
            archetype: "container",
            relation: "album",
            artworkSlots: { poster: ALBUM_ART_TRAINS },
          },
        ],
      } satisfies GenericMediaInfo,
    ]),
  ),
};

export const STORY_MEDIA_FIELDS: Record<string, EntityFieldInfo[]> = {
  "film-meridian": [
    { name: "director", type: "text", value: "Elena Rostova", label: "Director" },
    { name: "studio", type: "text", value: "Northlight Pictures", label: "Studio" },
    { name: "audio", type: "text", value: "Dolby TrueHD Atmos 7.1", label: "Audio" },
    { name: "video", type: "text", value: "4K HEVC · HDR10+", label: "Video" },
  ],
  "film-solstice": [
    { name: "director", type: "text", value: "Elena Rostova", label: "Director" },
    { name: "video", type: "text", value: "4K HEVC · Dolby Vision", label: "Video" },
  ],
};

export const STORY_MEDIA_FILES: Record<string, MediaFileDetail[]> = {
  "film-meridian": [
    {
      mediaID: "film-meridian",
      path: "/media/cinema/The Meridian Protocol (2026)/The.Meridian.Protocol.2026.2160p.HDR10.mkv",
      contentFingerprint: "sha256:9f86d081884c7d65",
      versionLabel: "2160p HDR10+",
      partOrdinal: 1,
    },
  ],
  "unm-1": [
    {
      mediaID: "unm-1",
      path: "/media/cinema/Night.Ferry.1998.Directors.Cut/Night.Ferry.1998.1080p.mkv",
      contentFingerprint: "sha256:1b4f0e9851971998",
      versionLabel: "1080p",
      partOrdinal: 1,
    },
  ],
  "unm-2": [
    {
      mediaID: "unm-2",
      path: "/media/cinema/Night.Ferry.1998.Directors.Cut/Night.Ferry.1998.Commentary.mkv",
      contentFingerprint: "sha256:2c5e1f0962082009",
      versionLabel: "Commentary",
      partOrdinal: 1,
    },
  ],
  "unm-3": [
    {
      mediaID: "unm-3",
      path: "/media/series/Unknown.Archive.Tape.07.mp4",
      contentFingerprint: "sha256:3d6f2a1073193110",
      versionLabel: "Original",
      partOrdinal: 1,
    },
  ],
  "unm-4": [
    {
      mediaID: "unm-4",
      path: "/media/cinema/Aurora.Signal.2024.Remux/Aurora.Signal.2024.mkv",
      contentFingerprint: "sha256:4e7a3b2184204221",
      versionLabel: "Remux",
      partOrdinal: 1,
    },
  ],
};

export const STORY_INITIAL_ITEM_STATES: Record<string, ItemStateInfo> = {
  "film-meridian": {
    id: "film-meridian",
    kind: "media",
    watched: false,
    watchlisted: true,
    rating: 9,
  },
  "film-solstice": {
    id: "film-solstice",
    kind: "media",
    watched: true,
    watchlisted: false,
    rating: 8,
  },
  "film-harbor": { id: "film-harbor", kind: "media", watched: false, watchlisted: true, rating: 0 },
  "film-almanac": {
    id: "film-almanac",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 0,
  },
  "film-telemetry": {
    id: "film-telemetry",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 7,
  },
  "film-station-nine": {
    id: "film-station-nine",
    kind: "media",
    watched: true,
    watchlisted: false,
    rating: 9,
  },
  "film-sodium": {
    id: "film-sodium",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 0,
  },
  "film-fjord": { id: "film-fjord", kind: "media", watched: false, watchlisted: true, rating: 8 },
};

export const STORY_MARKERS: Record<string, PlaybackMarker[]> = {
  "ep-northern-102": [
    { startSeconds: 0, endSeconds: 42, segmentKind: "recap", title: "Recap" },
    { startSeconds: 42, endSeconds: 112, segmentKind: "intro", title: "Opening Titles" },
    { startSeconds: 3060, endSeconds: 3240, segmentKind: "credits", title: "End Credits" },
  ],
};

// ---------------------------------------------------------------------------
// Manifest Fixture
// ---------------------------------------------------------------------------

export const STORY_MANIFEST: NavigationManifest = {
  profileID: STORY_SESSION.profileID,
  revealed: true,
  generatedAt: "2026-12-15T04:00:00Z",
  libraries: STORY_LIBRARIES.map((lib) => ({
    id: lib.id,
    title: lib.title,
    pluginID: lib.pluginID,
    previewClips: lib.previewClips,
    ...(lib.pluginID ? { supportsPreviewClips: lib.mediaClasses?.includes("video") ?? false } : {}),
    icon: lib.icon,
  })),
  navigation: [
    { id: "home", title: { en: "Home" }, view: "layout", layoutID: "layout-home" },
    {
      id: "nav-films",
      title: { en: "Cinema" },
      view: "layout",
      layoutID: "layout-films",
      libraryID: "lib-films",
    },
    {
      id: "nav-series",
      title: { en: "Series" },
      view: "layout",
      layoutID: "layout-series",
      libraryID: "lib-series",
    },
    {
      id: "nav-music",
      title: { en: "Lossless Audio" },
      view: "layout",
      layoutID: "layout-music",
      libraryID: "lib-music",
    },
  ],
  layouts: [
    {
      id: "layout-home",
      sections: [
        {
          id: "home-hero",
          kind: "hero",
          title: { en: "Featured" },
          artworkSlot: "backdrop",
          source: { kind: "recent" },
        },
        {
          id: "home-continue",
          kind: "shelf",
          title: { en: "Continue Watching" },
          artworkSlot: "poster",
          source: { kind: "continue-watching" },
        },
      ],
    },
    {
      id: "layout-films",
      sections: [
        {
          id: "films-all",
          kind: "grid",
          title: { en: "All Films" },
          artworkSlot: "poster",
          source: { kind: "all-items" },
        },
      ],
    },
  ],
  theme: { accentColor: "gold" },
};

// ---------------------------------------------------------------------------
// Console Fixtures (Metrics, Live Sessions, Health, Devices, Plugins)
// ---------------------------------------------------------------------------

export function buildHostMetrics(degraded = false): HostMetricsInfo {
  const now = Date.parse("2026-12-15T04:20:00Z");
  const samples = Array.from({ length: 60 }, (_, idx) => {
    const at = new Date(now - (59 - idx) * 60_000).toISOString();
    const wave = Math.sin(idx * 0.35) * 6 + Math.cos(idx * 0.17) * 4;
    const cpuPercent = degraded
      ? Math.min(98, Math.max(76, 86 + wave + (idx > 45 ? 7 : 0)))
      : Math.min(68, Math.max(12, 28 + wave));
    const memoryTotalBytes = 32 * 1024 ** 3;
    const memoryUsedBytes = Math.round(
      memoryTotalBytes * (degraded ? 0.91 : 0.44 + (idx % 5) * 0.01),
    );
    return {
      at,
      cpuPercent: Number(cpuPercent.toFixed(1)),
      cpuKnown: true,
      memoryUsedBytes,
      memoryTotalBytes,
      sentBytesPerSecond: degraded ? 4_200_000 : 18_500_000 + (idx % 4) * 1_200_000,
      receivedBytesPerSecond: 640_000 + (idx % 3) * 120_000,
    };
  });
  return { intervalSeconds: 60, samples };
}

export const STORY_LIVE_SESSIONS: LiveSessionInfo[] = [
  {
    sessionID: "sess-1",
    deviceID: "dev-appletv",
    deviceName: "Living Room Apple TV",
    profileID: "prof-russell",
    profileName: "Russell",
    mediaID: "film-meridian",
    title: "The Meridian Protocol",
    transcoding: false,
    playMethod: "direct",
    playReason: "",
    bitrate: 24_800_000,
    positionSeconds: 2940,
    durationSeconds: 8340,
  },
  {
    sessionID: "sess-2",
    deviceID: "dev-phone",
    deviceName: "Elena's iPhone (Cellular)",
    profileID: "prof-elena",
    profileName: "Elena",
    mediaID: "ep-northern-102",
    title: "Northern Array · Drift Ice Telemetry",
    transcoding: true,
    playMethod: "transcode",
    playReason: "bitrate",
    bitrate: 4_200_000,
    positionSeconds: 1480,
    durationSeconds: 3240,
  },
  {
    sessionID: "sess-3",
    deviceID: "dev-studio",
    deviceName: "Studio Monitor DAC",
    profileID: "prof-russell",
    profileName: "Russell",
    mediaID: "trk-trains-1",
    title: "Overture for Sodium Lamps",
    transcoding: false,
    playMethod: "direct",
    playReason: "",
    bitrate: 3_120_000,
    positionSeconds: 94,
    durationSeconds: 210,
  },
];

export const STORY_MY_SESSIONS: MySessionInfo[] = [
  {
    id: "my-sess-1",
    deviceID: "dev-current",
    deviceName: "This Browser (MacBook Pro)",
    deviceRole: "manager",
    current: true,
  },
  {
    id: "my-sess-2",
    deviceID: "dev-appletv",
    deviceName: "Living Room Apple TV",
    deviceRole: "viewer",
    current: false,
  },
];

export const STORY_LIBRARY_HEALTH: LibraryHealthInfo[] = [
  {
    libraryID: "lib-films",
    title: "Cinema",
    counts: { broken: 0, duplicate: 0, unmatched: 2, "scrape-failure": 0, "missing-artwork": 0 },
  },
  {
    libraryID: "lib-series",
    title: "Series",
    counts: { broken: 0, duplicate: 1, unmatched: 1, "scrape-failure": 0, "missing-artwork": 1 },
  },
  {
    libraryID: "lib-music",
    title: "Lossless Audio",
    counts: { broken: 0, duplicate: 0, unmatched: 0, "scrape-failure": 0, "missing-artwork": 0 },
  },
  {
    libraryID: "lib-docs",
    title: "Field Archives",
    counts: { broken: 0, duplicate: 0 },
  },
];

export const STORY_LIBRARY_HEALTH_DEGRADED: LibraryHealthInfo[] = [
  {
    libraryID: "lib-films",
    title: "Cinema",
    counts: { broken: 2, duplicate: 1, unmatched: 4, "scrape-failure": 3, "missing-artwork": 2 },
  },
  {
    libraryID: "lib-series",
    title: "Series",
    counts: { broken: 1, duplicate: 2, unmatched: 6, "scrape-failure": 5, "missing-artwork": 4 },
  },
  {
    libraryID: "lib-music",
    title: "Lossless Audio",
    counts: { broken: 0, duplicate: 1, unmatched: 2, "scrape-failure": 1, "missing-artwork": 3 },
  },
];

export const STORY_DEVICES: DeviceInfo[] = [
  {
    deviceID: "dev-current",
    name: "MacBook Pro · Safari",
    role: "manager",
    revoked: false,
    current: true,
    signedIn: true,
  },
  {
    deviceID: "dev-appletv",
    name: "Living Room Apple TV 4K",
    role: "viewer",
    revoked: false,
    current: false,
    signedIn: true,
    playerProfileID: "prof-russell",
    playerDisplayName: "Living Room TV",
  },
  {
    deviceID: "dev-phone",
    name: "Elena's iPhone",
    role: "viewer",
    revoked: false,
    current: false,
    signedIn: true,
  },
  {
    deviceID: "dev-guest",
    name: "Guest Tablet (Revoked)",
    role: "viewer",
    revoked: true,
    current: false,
    signedIn: false,
  },
];

export const STORY_PLUGINS_LIST: PluginSummary[] = [
  {
    id: "tmdb-metadata",
    displayName: { en: "TMDB Film & Series" },
    capabilities: ["metadata", "artwork", "search"],
  },
  {
    id: "musicbrainz-flac",
    displayName: { en: "MusicBrainz Lossless" },
    capabilities: ["metadata", "artwork", "lyrics"],
  },
  {
    id: "opensubtitles",
    displayName: { en: "Subtitles & Captions" },
    capabilities: ["subtitles"],
  },
  {
    id: "oscillux-visuals",
    displayName: { en: "Oscillux Visuals" },
    capabilities: ["visualizer"],
  },
];

export function buildConsoleConfig(degraded = false): ConsoleConfigInfo {
  const plugins: PluginActivationInfo[] = [
    {
      id: "tmdb-metadata",
      displayName: { en: "TMDB Film & Series" },
      active: true,
      controlPolicy: "core-managed",
      config: [
        {
          name: "language",
          label: { en: "Metadata Language" },
          type: "select",
          value: "en-US",
          default: "en-US",
          configured: true,
          options: [
            { value: "en-US", label: { en: "English (US)" } },
            { value: "fr-FR", label: { en: "French" } },
          ],
          required: false,
        },
      ],
      permissions: [
        {
          kind: "network",
          label: { en: "Outbound TMDB API" },
          description: { en: "Fetch posters, synopses, and cast credits" },
          highRisk: false,
        },
      ],
      status: [
        {
          id: "api-reachability",
          label: { en: "Catalog API" },
          state: degraded ? "degraded" : "healthy",
          detail: degraded
            ? "Upstream rate limit hit; serving cached metadata"
            : "Connected (42 ms median)",
        },
      ],
      actions: [
        {
          id: "ping-upstream",
          label: { en: "Test Connection" },
          risk: "low",
          requiredPermissions: ["network"],
          inputFields: [],
        },
      ],
      scrapers: [
        {
          pluginID: "tmdb-metadata",
          scraperID: "tmdb-film",
          displayName: "TMDB Movies & TV",
          kind: "metadata",
          endpoint: "https://api.themoviedb.org/3",
          authRef: "tmdb-api-key",
          authStyle: "bearer",
          credentialRequired: true,
          credentialConfigured: true,
          credentialStatus: degraded ? "warning" : "configured",
          credentialError: degraded ? "Rate-limited by upstream API" : "",
        },
      ],
    },
    {
      id: "musicbrainz-flac",
      displayName: { en: "MusicBrainz Lossless" },
      active: true,
      controlPolicy: "core-managed",
      config: [],
      permissions: [],
      status: [
        {
          id: "mb-status",
          label: { en: "Acoustic Index" },
          state: "healthy",
          detail: "Ready · 2,410 lossless tracks indexed",
        },
      ],
      actions: [],
      scrapers: [],
    },
    {
      id: "oscillux-visuals",
      displayName: { en: "Oscillux Visuals" },
      active: true,
      controlPolicy: "core-managed",
      config: [],
      permissions: [],
      status: [
        {
          id: "osc-status",
          label: { en: "Shader Engine" },
          state: "healthy",
          detail: "Pinned v0.2.0 (AGPL-3.0-only)",
        },
      ],
      actions: [],
      scrapers: [],
    },
  ];

  return {
    backgroundWorkers: 4,
    updateCheckEnabled: true,
    updateCheckChannel: "stable",
    remoteEnrollmentEnabled: true,
    remoteMaxBitrate: 16_000_000,
    viewerPairingCodesDisabled: false,
    eventsRetentionDays: 30,
    sessionLifetimeDays: 30,
    adminSessionMinutes: 60,
    stripPhotoMetadata: true,
    lanViewerAutoJoin: true,
    plugins,
  };
}

export function buildPluginCatalog(degraded = false): PluginCatalogResultInfo {
  return {
    stale: degraded,
    offlineMode: degraded,
    entries: [
      {
        registryID: "official",
        pluginID: "tmdb-metadata",
        version: "2.4.1",
        sdkFloor: "1.0",
        sdkCeiling: "1.9",
        deliveryRef: "oci://registry.beamfall.dev/plugins/tmdb:2.4.1",
        artifactSHA256: "a8e9c100f2",
        license: "Apache-2.0",
        official: true,
        installed: true,
        installedVersion: "2.4.1",
        staged: false,
        stale: degraded,
      },
      {
        registryID: "official",
        pluginID: "musicbrainz-flac",
        version: "1.8.0",
        sdkFloor: "1.0",
        sdkCeiling: "1.9",
        deliveryRef: "oci://registry.beamfall.dev/plugins/musicbrainz:1.8.0",
        artifactSHA256: "b7c2d311e4",
        license: "MIT",
        official: true,
        installed: true,
        installedVersion: "1.8.0",
        staged: false,
        stale: degraded,
      },
      {
        registryID: "official",
        pluginID: "oscillux-visuals",
        version: "0.2.0",
        sdkFloor: "1.0",
        sdkCeiling: "1.9",
        deliveryRef: "oci://registry.beamfall.dev/plugins/oscillux:0.2.0",
        artifactSHA256: "c9f4e522d6",
        license: "AGPL-3.0-only",
        official: true,
        installed: true,
        installedVersion: "0.2.0",
        staged: false,
        stale: false,
      },
      {
        registryID: "official",
        pluginID: "podcast-feeds",
        version: "1.2.3",
        sdkFloor: "1.0",
        sdkCeiling: "1.9",
        deliveryRef: "oci://registry.beamfall.dev/plugins/podcast-feeds:1.2.3",
        artifactSHA256: "d1a3b544c8",
        license: "Apache-2.0",
        official: true,
        installed: false,
        staged: false,
        stale: false,
      },
    ],
  };
}

export const STORY_PLUGIN_REGISTRIES: PluginRegistryConfigInfo = {
  offlineMode: false,
  historyCount: 2,
  pendingRestart: false,
  registries: [
    {
      id: "official",
      name: "Beamfall Official Registry",
      baseURL: "https://plugins.beamfall.dev",
      publicKeys: [{ kid: "bf-2026-01", publicKey: "ed25519:beamfall-official-key" }],
      allowThirdParty: false,
      allowUnsigned: false,
      official: true,
      enabled: true,
    },
  ],
};

export const STORY_PLUGIN_DIAGNOSTICS: Record<string, PluginDiagnosticsInfo> = {
  "tmdb-metadata": {
    pluginID: "tmdb-metadata",
    runtime: "wasm-host",
    version: "2.4.1",
    loadedAt: "2026-12-15T01:00:00Z",
    capabilities: ["metadata", "artwork", "search"],
    callCount: 412,
    errorCount: 0,
    avgLatencyMS: 38,
    p95LatencyMS: 92,
    lastLatencyMS: 31,
    outboundCalls: 140,
    stateOps: 22,
    extensionCalls: 0,
    catalogOps: 250,
    playbackOps: 0,
    recentLogs: [
      {
        timestamp: "2026-12-15T04:18:10Z",
        level: "info",
        message: "Refreshed artwork slots for 12 titles",
      },
    ],
  },
};

export const STORY_REMOTE_ACCESS: RemoteAccessInfo = {
  plainHTTPPublicWarning: false,
  endpoints: [
    { kind: "lan", url: "https://beamfall.local:8443" },
    { kind: "direct-https", url: "https://home.beamfall.example" },
  ],
  directHTTPS: { enabled: true, domain: "home.beamfall.example", certState: "ready" },
  relay: { enabled: false, endpoint: "", publicHost: "", connectionState: "disabled" },
};

// ---------------------------------------------------------------------------
// Manage Fixtures (Unmatched Queue, Candidates, Subscriptions, Backups)
// ---------------------------------------------------------------------------

export const STORY_UNMATCHED_ITEMS: UnmatchedItemInfo[] = [
  {
    mediaID: "unm-1",
    title: "Night Ferry (1998) — Director's Cut",
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    confidence: 0.64,
    threshold: 0.78,
    candidateID: "tmdb-99104",
    candidateTitle: "Night Ferry (1998)",
    queuedAt: "2026-12-15T02:15:00Z",
    failureReason: "below-threshold",
  },
  {
    mediaID: "unm-2",
    title: "Night Ferry (1998) — Commentary Track",
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    confidence: 0.64,
    threshold: 0.78,
    candidateID: "tmdb-99104",
    candidateTitle: "Night Ferry (1998)",
    queuedAt: "2026-12-15T02:15:02Z",
    failureReason: "below-threshold",
  },
  {
    mediaID: "unm-3",
    title: "Unknown Archive Tape 07",
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    confidence: 0,
    threshold: 0.78,
    queuedAt: "2026-12-14T21:40:00Z",
    failureReason: "no-candidates",
  },
  {
    mediaID: "unm-4",
    title: "Aurora Signal (2024)",
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    confidence: 0.72,
    threshold: 0.78,
    candidateID: "tmdb-44021",
    candidateTitle: "Aurora Signal (2024)",
    queuedAt: "2026-12-15T03:05:00Z",
    failureReason: "ambiguous",
  },
];

export const STORY_FIX_MATCH_SOURCES: FixMatchSourceInfo[] = [
  {
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    label: "TMDB Movies & TV",
    supportsChildren: false,
    childLevels: [],
    acceptsPastedID: true,
    isDefault: true,
  },
];

export const STORY_FIX_MATCH_CURRENT: Record<string, FixMatchCurrentInfo> = {
  "unm-1": {
    pluginID: "tmdb-metadata",
    scraperID: "tmdb-film",
    candidateID: "tmdb-99104",
    title: "Night Ferry",
    year: 1998,
  },
};

export const STORY_FIX_MATCH_CANDIDATES: Record<string, FixMatchCandidateInfo[]> = {
  "unm-1": [
    {
      id: "tmdb-99104",
      title: "Night Ferry",
      summary: "A nocturnal harbour pilot uncovers smuggling aboard a Baltic ferry.",
      year: 1998,
      artwork: { poster: createPosterSvgDataUri("Night Ferry", "1998 · Candidate", "tmdb-99104") },
      pluginID: "tmdb-metadata",
      scraperID: "tmdb-film",
      confidence: 0.91,
      threshold: 0.78,
      scored: true,
      reason: "Title & year match",
    },
    {
      id: "tmdb-99109",
      title: "The Night Ferry Crossing",
      summary: "Short documentary on North Sea shipping lanes.",
      year: 1997,
      artwork: {
        poster: createPosterSvgDataUri("The Night Ferry Crossing", "1997", "tmdb-99109"),
      },
      pluginID: "tmdb-metadata",
      scraperID: "tmdb-film",
      confidence: 0.58,
      threshold: 0.78,
      scored: true,
      reason: "Partial title match",
    },
  ],
  "unm-4": [
    {
      id: "tmdb-44021",
      title: "Aurora Signal",
      summary: "Atmospheric observatory drama set during an Arctic solar storm.",
      year: 2024,
      artwork: { poster: createPosterSvgDataUri("Aurora Signal", "2024", "tmdb-44021") },
      pluginID: "tmdb-metadata",
      scraperID: "tmdb-film",
      confidence: 0.87,
      threshold: 0.78,
      scored: true,
      reason: "Exact title & year",
    },
  ],
};

export const STORY_SUBSCRIPTIONS: SubscriptionInfo[] = [
  {
    id: "sub-nordic-dispatches",
    libraryID: "lib-music",
    feedURL: "https://feeds.beamfall.example/nordic-dispatches.xml",
    title: "Nordic Tape Dispatches",
    root: "/media/flac/feeds",
    retentionKind: "latest",
    retentionN: 20,
    healthStatus: "healthy",
    lastPolledAt: "2026-12-15T03:00:00Z",
    entryCount: 42,
    downloadedCount: 20,
  },
];

export const STORY_BACKUP_STATUS: BackupStatusInfo = {
  backupFailedBanner: false,
  integrityFailedBanner: false,
  lastSuccess: {
    at: "2026-12-14T04:00:00Z",
    failureClass: "",
    set: "bak-20261214",
  },
  lastFailure: null,
  lastIntegrityFailure: null,
  upgradeGate: "soft",
  lastDrill: null,
};

export const STORY_BACKUP_KEY_STATUS: BackupKeyStatusInfo = {
  pending: false,
  expiresAt: "2027-01-14T04:00:00Z",
  daysLeft: 30,
};

export const STORY_BACKUP_HISTORY: BackupHistoryEntry[] = [
  {
    directory: "bak-20261214",
    createdAt: "2026-12-14T04:00:00Z",
    sizeBytes: 48_318_464,
    valid: true,
    keyState: "current",
  },
];

// ---------------------------------------------------------------------------
// Plugin Surface Fixtures
// ---------------------------------------------------------------------------

export const STORY_PLUGIN_SURFACES: PluginSurfaceDescriptor[] = [
  {
    pluginID: "tmdb-metadata",
    surfaceID: "discovery-queue",
    placement: "workflow",
    title: "TMDB Watchlist Sync & Discovery",
    navLabel: "Discovery Sync",
    description: "Inspect upstream catalog updates, pin editions, and queue metadata refreshes.",
    searchPlaceholder: "Filter catalog matches…",
    searchable: true,
    adminOnly: false,
    healthy: true,
    officialSigned: true,
    pluginProvenance: "First-Party",
    pluginTrustState: "Trusted",
  },
  {
    pluginID: "opensubtitles",
    surfaceID: "subtitle-sync",
    placement: "search",
    title: "Subtitle Acquisition",
    navLabel: "Subtitles",
    description: "Match hearing-impaired and multi-language subtitle tracks by content hash.",
    searchable: true,
    adminOnly: false,
    healthy: true,
    officialSigned: true,
    pluginProvenance: "First-Party",
    pluginTrustState: "Trusted",
  },
];

export function buildPluginSurfaceQuery(
  pluginID: string,
  surfaceID: string,
  degraded = false,
): PluginSurfaceQueryResponse {
  if (pluginID === "opensubtitles" && surfaceID === "subtitle-sync") {
    return {
      title: "Subtitle Acquisition",
      emptyMessage: "No subtitle matches found for this filter.",
      filters: [
        { id: "all", label: "All Languages" },
        { id: "en", label: "English" },
        { id: "fr", label: "French" },
      ],
      items: [
        {
          id: "sub-meridian-en",
          title: "The Meridian Protocol (2026) — English SDH",
          subtitle: "Hash match · 23.976 fps · SRT",
          description: "Verified timing against 2160p HDR10+ master.",
          imageURL: createPosterSvgDataUri("The Meridian Protocol", "EN · SDH", "film-meridian"),
          badgeLabel: degraded ? "Fallback Mirror" : "Exact Hash",
          badgeTone: degraded ? "warning" : "success",
          mediaID: "film-meridian",
          meta: [
            { label: "Language", value: "English (SDH)" },
            { label: "Downloads", value: "4,812" },
          ],
          actions: [{ id: "attach-subtitle", label: "Attach Track", tone: "primary" }],
        },
      ],
    };
  }

  return {
    title: "TMDB Watchlist Sync & Discovery",
    emptyMessage: "No discovery items match your current filter.",
    workflowSurfaceID: "discovery-queue",
    filters: [
      { id: "all", label: "All Updates" },
      { id: "ready", label: "Ready to Sync" },
      { id: "pinned", label: "Pinned" },
    ],
    headerToggles: [
      {
        id: "auto-artwork",
        label: "Auto-refresh high-res posters",
        description: "Update missing poster slots during nightly catalog sync",
        checked: !degraded,
        actionID: "toggle-auto-artwork",
      },
    ],
    headerActions: [
      {
        id: "sync-all",
        label: "Sync Catalog Now",
        tone: "primary",
        confirmMessage: "Run an immediate metadata sync across Cinema and Series?",
      },
    ],
    items: [
      {
        id: "surf-meridian",
        title: "The Meridian Protocol",
        subtitle: "2026 · 4K HDR10+ · Cinema",
        description: "New director commentary metadata and 6 cast portraits available upstream.",
        imageURL: createPosterSvgDataUri("The Meridian Protocol", "2026 · PG-13", "film-meridian"),
        badgeLabel: degraded ? "Stale Cache" : "Update Ready",
        badgeTone: degraded ? "warning" : "accent",
        mediaID: "film-meridian",
        meta: [
          { label: "TMDB ID", value: "842109" },
          { label: "Confidence", value: "99%" },
        ],
        actions: [
          { id: "apply-update", label: "Apply Update", tone: "primary" },
          {
            id: "pin-note",
            label: "Pin Note",
            tone: "default",
            promptLabel: "Editorial note to attach to this edition",
          },
        ],
      },
      {
        id: "surf-northern",
        title: "Northern Array — Season 2",
        subtitle: "2025 · TV-14 · Series",
        description: "Episode air dates and guest cast credits synchronized with library index.",
        imageURL: createPosterSvgDataUri("Northern Array", "Season 2", "show-northern-array"),
        badgeLabel: "Synced",
        badgeTone: "success",
        meta: [
          { label: "TMDB ID", value: "219404" },
          { label: "Episodes", value: "10" },
        ],
        actions: [{ id: "recheck-item", label: "Recheck", tone: "default" }],
      },
      {
        id: "surf-harbor",
        title: "Harbor of Glass",
        subtitle: "2024 · R · Cinema",
        description: "Alternate theatrical poster artwork detected in upstream feed.",
        imageURL: createPosterSvgDataUri("Harbor of Glass", "2024 · R", "film-harbor"),
        badgeLabel: "Artwork Pending",
        badgeTone: "neutral",
        mediaID: "film-harbor",
        meta: [
          { label: "TMDB ID", value: "718290" },
          { label: "Resolution", value: "2000×3000" },
        ],
        actions: [{ id: "apply-update", label: "Fetch Poster", tone: "primary" }],
      },
    ],
  };
}

export const STORY_CLIENT_PREFS: ClientPref[] = [
  { key: "hide_watched", value: "off" },
  { key: "recommend.opt-in", value: "on" },
];

// ---------------------------------------------------------------------------
// Wave 10: Inline SVG Photo Artwork & Feature Fixtures
// (Karaoke, Watch Party & Party Stage, Live TV, Remote/Cast & Slideshow)
// ---------------------------------------------------------------------------

/** Crisp landscape or portrait photographic study SVG data URI for Slideshow & Ambient Remote. */
export function createPhotoSvgDataUri(
  title: string,
  location: string,
  orientation: "landscape" | "portrait",
  seed = title,
): string {
  const h = hashSeed(`photo:${orientation}:${seed}`);
  const p = ART_PALETTES[h % ART_PALETTES.length];
  const width = orientation === "landscape" ? 1280 : 853;
  const height = orientation === "landscape" ? 853 : 1280;
  const horizonY = orientation === "landscape" ? 520 + (h % 60) : 760 + (h % 80);
  const sunX = orientation === "landscape" ? 260 + (h % 720) : 220 + (h % 410);
  const sunY = orientation === "landscape" ? 190 + ((h >> 3) % 120) : 260 + ((h >> 3) % 160);
  const ridgeMid = Math.round(width * 0.45);
  const ridgePeak = horizonY - (orientation === "landscape" ? 140 : 190);
  const ridgeRight = horizonY - (orientation === "landscape" ? 70 : 110);

  return encodeSvgDataUri(
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}">` +
      `<defs>` +
      `<linearGradient id="sky" x1="0" y1="0" x2="0.2" y2="1">` +
      `<stop offset="0%" stop-color="${p.bgStart}"/>` +
      `<stop offset="65%" stop-color="${p.bgEnd}"/>` +
      `<stop offset="100%" stop-color="${p.accentSoft}" stop-opacity="0.45"/>` +
      `</linearGradient>` +
      `<radialGradient id="glow" cx="50%" cy="50%" r="50%">` +
      `<stop offset="0%" stop-color="${p.accent}" stop-opacity="0.72"/>` +
      `<stop offset="100%" stop-color="${p.accent}" stop-opacity="0"/>` +
      `</radialGradient>` +
      `</defs>` +
      `<rect width="${width}" height="${height}" fill="url(#sky)"/>` +
      `<circle cx="${sunX}" cy="${sunY}" r="${orientation === "landscape" ? 210 : 180}" fill="url(#glow)"/>` +
      `<circle cx="${sunX}" cy="${sunY}" r="${orientation === "landscape" ? 42 : 36}" fill="${p.ink}" fill-opacity="0.88"/>` +
      `<path d="M0 ${horizonY + 24} L${Math.round(width * 0.24)} ${horizonY - 82} L${ridgeMid} ${ridgePeak} L${Math.round(width * 0.72)} ${ridgeRight} L${width} ${horizonY - 40} L${width} ${height} L0 ${height} Z" fill="${p.bgStart}" fill-opacity="0.78"/>` +
      `<path d="M0 ${horizonY + 60} Q${Math.round(width * 0.35)} ${horizonY + 12} ${Math.round(width * 0.68)} ${horizonY + 54} T${width} ${horizonY + 30} L${width} ${height} L0 ${height} Z" fill="${p.bgEnd}" fill-opacity="0.86"/>` +
      `<line x1="0" y1="${horizonY + 86}" x2="${width}" y2="${horizonY + 86}" stroke="${p.accent}" stroke-opacity="0.22" stroke-width="2"/>` +
      `<text x="48" y="${height - 88}" font-family="system-ui, -apple-system, sans-serif" font-size="${orientation === "landscape" ? 34 : 30}" font-weight="600" fill="${p.ink}">${escapeXml(title)}</text>` +
      `<text x="48" y="${height - 48}" font-family="system-ui, -apple-system, sans-serif" font-size="18" font-weight="500" letter-spacing="0.8" fill="${p.mutedInk}">${escapeXml(location.toUpperCase())}</text>` +
      `</svg>`,
  );
}

export const STORY_KARAOKE_RANGES: PlaybackAdjustmentRanges = {
  pitchShiftSemitonesMin: -6,
  pitchShiftSemitonesMax: 6,
  tempoMin: 0.75,
  tempoMax: 1.25,
};

function makeKaraokeSong(input: {
  id: string;
  title: string;
  artist: string;
  durationSeconds: number;
  formatTag: string;
  locked?: boolean;
}): SourceItem {
  const artwork = createSquareArtSvgDataUri(
    input.title,
    `${input.artist} · ${input.formatTag}`,
    input.id,
  );
  return {
    id: input.id,
    kind: "media",
    mediaClass: "audio",
    libraryID: "lib-karaoke",
    title: input.title,
    subtitle: { en: input.artist },
    durationSeconds: input.durationSeconds,
    locked: input.locked,
    artwork: { poster: artwork, dominantColor: "var(--accent-primary)" },
    artworkSlots: { poster: artwork },
  };
}

export const STORY_KARAOKE_SONGS: SourceItem[] = [
  makeKaraokeSong({
    id: "kar-amber-wave",
    title: "Amber Wave",
    artist: "Clara Vance",
    durationSeconds: 214,
    formatTag: "CD+G",
  }),
  makeKaraokeSong({
    id: "kar-bergen-ferry",
    title: "Bergen Night Ferry",
    artist: "Clara Vance",
    durationSeconds: 238,
    formatTag: "LRC · Guide",
  }),
  makeKaraokeSong({
    id: "kar-channel-fourteen",
    title: "Channel Fourteen",
    artist: "Harbour Collective",
    durationSeconds: 196,
    formatTag: "Duet · UltraStar",
  }),
  makeKaraokeSong({
    id: "kar-dockside-choir",
    title: "Dockside Choir",
    artist: "Harbour Collective",
    durationSeconds: 245,
    formatTag: "Duet · Video",
  }),
  makeKaraokeSong({
    id: "kar-fjord-echo",
    title: "Fjord Echo",
    artist: "Maren Lind",
    durationSeconds: 202,
    formatTag: "CD+G · Guide",
  }),
  makeKaraokeSong({
    id: "kar-midnight-relay",
    title: "Midnight Relay",
    artist: "Nordic Signal",
    durationSeconds: 229,
    formatTag: "LRC",
  }),
  makeKaraokeSong({
    id: "kar-sodium-lamps",
    title: "Sodium Lamps",
    artist: "Nordic Signal",
    durationSeconds: 251,
    formatTag: "UltraStar · Duet",
  }),
  makeKaraokeSong({
    id: "kar-winter-frequency",
    title: "Winter Frequency",
    artist: "Soren Halvorsen",
    durationSeconds: 218,
    formatTag: "Video",
  }),
];

export const STORY_KARAOKE_FACETS: { field: string; values: string[]; counts: number[] }[] = [
  { field: "singers", values: ["duet"], counts: [3] },
  { field: "vocals", values: ["guide"], counts: [2] },
  { field: "class", values: ["cdg", "lrc", "video", "ultrastar"], counts: [2, 2, 2, 2] },
];

/**
 * Compute A–Z rail index entries (`{ letter, offset, count }`) over a sorted
 * list of fixture items, matching `LibraryItemsLetter`.
 */
export function buildStoryLetterIndex(
  items: readonly SourceItem[],
  getLabel: (item: SourceItem) => string,
): { letter: string; offset: number; count: number }[] {
  const letters: { letter: string; offset: number; count: number }[] = [];
  for (let offset = 0; offset < items.length; offset++) {
    const item = items[offset];
    const source = getLabel(item) || item.title;
    const ch = source.trim().charAt(0).toUpperCase();
    const letter = /[A-Z]/.test(ch) ? ch : "#";
    const last = letters[letters.length - 1];
    if (last && last.letter === letter) {
      last.count += 1;
    } else {
      letters.push({ letter, offset, count: 1 });
    }
  }
  return letters;
}

/** Tiny 1-second offline VP8 WebM data URI for story `<video>` elements (zero network). */
export const STORY_STAGE_WEBM_DATA_URI =
  "data:video/webm;base64," +
  "GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQJChYECGFOAZwH/////////EU2bdKtNu4tTq4QVSalmU6yBoU27i1OrhBZUrmtTrIHNTbuMU6uEElTDZ1OsggEa7AEAAAAAAABoAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmpyrXsYMPQkBNgI1MYXZmNjMuMTYuMTAwV0GNTGF2ZjYzLjE2LjEwMBZUrmvIrgEAAAAAAAA/14EBc8WI34VtUAxqvICcgQAitZyDdW5kiIEAhoVWX1ZQOIOBASPjg4QO5rKA4JCwgaC6gVqagQJVsIRVuYEBElTDZ9hzc6BjwIBnyJpFo4dFTkNPREVSRIeNTGF2ZjYzLjE2LjEwMHNzsmPAi2PFiN+FbVAMaryAZ8ihRaOHRU5DT0RFUkSHlExhdmM2My4yNC4xMDAgbGlidnB4H0O2dULG54EAo0GTgQAAgNAKAJ0BKqAAWgAARwiFhYiFhIgCAhvnfVhIXPEO+GAKOk9/1vsyEs2K26uR9cwPuSs53+3iilTpwR+KVE8b6yQ3NxWu/izmegF2uulKKi0jTv4g5h5JHvJf16rN+vfggP7/dguhWcOK/a7wh50sIyxbwdU8ROW1ukt7RmkZ+TKq5cohG+qBitiMYK9sAADn1dOGBWwLvCcAbQUHW4lOE2JLsOudIBXR9PgLHTASjwsIXkGpeXq53HS745HssPWUIEx1AAK8LTzAAoFP7UR7wq7udmEb8pSqAeTidUpQAAP8g9GiAJTZkBSUoTHbQC89uTvZhFpoG6s724NM4BJy3oGv2WEB4G4milAAOgIAAGTyJJSNts6dAABCidpKACrPRqiAAB2AAAkS2QAp6IAAFLQAAAqwTGQLQ/qpFAGFwAAAJFQLyNapm2nGIy5oDCAnZCj88tBSrIzRslqG5MUokDxGPw2EGuBYvDOWdgGoRTzrAEMBfJZAAA3kAqAW4AAHLtkZwBU++VAAGw+pNgAA7KP7gQD6ABEFAAUQEAAYbDoWzhIWoRJOGAaQKwUn4uNbAfcOIZnBfE6XVRFPH0yQgADkQLAppQkmKMIiuy7W5ifftLIA+jIbk+bC6R1o5ANLJIOiYAA2FCk0NB4+IzhyOkAAsLKkkX0HSdGlPmvClvPqJwzy9rkomxWxUOsAo9uBAfQAMQQACRAQABiJLcPgIbknPOuCMqQbfuoYaF5w+56rlaG84qAAiQln4K+Ovcf10Po1M+WXe4esYEecXCKz7c0PGZvJlYkCPEvrKCCbqgkk9Rnl5F9XSrwAo9GBAu4AEQMACRAQABgAJ3AvJ+gCD27Vb4kv1cgpnHgAiQln4K+Ovcf10N+JSSLjl+CQZZDcLeHu+E/NBvJlYkCPEvrKCCbqgkk9Rnl5F9XSrwA=";

export function buildStoryPartySession(nowMs = Date.now()): PartySession {
  const startedAt = new Date(nowMs - 42 * 60_000).toISOString();
  const expiresAt = new Date(nowMs + 5 * 3600_000).toISOString();
  const currentArtwork = createBackdropSvgDataUri(
    "Sodium Lamps",
    "Nordic Signal · Sung by Russell",
    "kar-sodium-lamps",
  );
  const currentEntry = {
    id: "pe-current",
    mediaID: "kar-sodium-lamps",
    title: "Sodium Lamps",
    subtitle: "Nordic Signal",
    durationSeconds: 251,
    artworkURL: currentArtwork,
    participantID: "pp-russell",
    participantName: "Russell",
    state: "current" as const,
    pinned: false,
    position: 0,
    etaSeconds: 0,
    pitchSemitones: 1,
    addedAt: new Date(nowMs - 8 * 60_000).toISOString(),
    lastPlayedAt: "",
  };

  return {
    id: "party-1",
    joinCode: "K7M4P2",
    joinPath: "/web/join/K7M4P2",
    fairness: "round-robin",
    autoAdd: false,
    joinOpen: true,
    libraryIDs: ["lib-karaoke"],
    startedAt,
    expiresAt,
    changeoverSeconds: 8,
    current: currentEntry,
    playback: {
      entryID: "pe-current",
      state: "playing",
      positionMS: 74_000,
      anchorAtMS: nowMs,
      tempo: 1,
      pitchSemitones: 1,
    },
    entries: [
      {
        id: "pe-next-1",
        mediaID: "kar-amber-wave",
        title: "Amber Wave",
        subtitle: "Clara Vance",
        durationSeconds: 214,
        artworkURL: createSquareArtSvgDataUri("Amber Wave", "Clara Vance", "kar-amber-wave"),
        participantID: "pp-elena",
        participantName: "Elena",
        state: "waiting",
        pinned: true,
        position: 1,
        etaSeconds: 180,
        pitchSemitones: -1,
        addedAt: new Date(nowMs - 6 * 60_000).toISOString(),
        lastPlayedAt: "",
      },
      {
        id: "pe-next-2",
        mediaID: "kar-channel-fourteen",
        title: "Channel Fourteen",
        subtitle: "Harbour Collective",
        durationSeconds: 196,
        artworkURL: createSquareArtSvgDataUri(
          "Channel Fourteen",
          "Harbour Collective",
          "kar-channel-fourteen",
        ),
        participantID: "pp-marcus",
        participantName: "Marcus",
        state: "waiting",
        pinned: false,
        position: 2,
        etaSeconds: 394,
        pitchSemitones: 0,
        addedAt: new Date(nowMs - 4 * 60_000).toISOString(),
        lastPlayedAt: "",
      },
      {
        id: "pe-next-3",
        mediaID: "kar-fjord-echo",
        title: "Fjord Echo",
        subtitle: "Maren Lind",
        durationSeconds: 202,
        artworkURL: createSquareArtSvgDataUri("Fjord Echo", "Maren Lind", "kar-fjord-echo"),
        participantID: "pp-maya",
        participantName: "Maya",
        state: "waiting",
        pinned: false,
        position: 3,
        etaSeconds: 590,
        pitchSemitones: 2,
        addedAt: new Date(nowMs - 2 * 60_000).toISOString(),
        lastPlayedAt: "",
      },
    ],
    requests: [
      {
        id: "pe-req-1",
        mediaID: "kar-bergen-ferry",
        title: "Bergen Night Ferry",
        subtitle: "Clara Vance",
        durationSeconds: 238,
        artworkURL: createSquareArtSvgDataUri(
          "Bergen Night Ferry",
          "Clara Vance",
          "kar-bergen-ferry",
        ),
        participantID: "pp-maya",
        participantName: "Maya (Guest)",
        state: "pending",
        pinned: false,
        position: 0,
        etaSeconds: 0,
        pitchSemitones: 0,
        addedAt: new Date(nowMs - 45_000).toISOString(),
        lastPlayedAt: "",
      },
    ],
    recent: [],
    removed: [],
    participants: [
      {
        id: "pp-russell",
        name: "Russell",
        guest: false,
        waiting: 0,
        lastTurnAt: new Date(nowMs - 3 * 60_000).toISOString(),
      },
      {
        id: "pp-elena",
        name: "Elena",
        guest: false,
        waiting: 1,
        lastTurnAt: new Date(nowMs - 10 * 60_000).toISOString(),
      },
      {
        id: "pp-marcus",
        name: "Marcus",
        guest: true,
        waiting: 1,
        lastTurnAt: new Date(nowMs - 14 * 60_000).toISOString(),
      },
      {
        id: "pp-maya",
        name: "Maya",
        guest: true,
        waiting: 1,
        lastTurnAt: new Date(nowMs - 18 * 60_000).toISOString(),
      },
    ],
    screens: [
      {
        id: "scr-popout",
        name: "Stage Display (Living Room TV)",
        kind: "popout",
        carrier: "local",
        lead: true,
        ticker: true,
        qrCorner: "bottom-right",
        muted: false,
        offsetMS: 4,
        rttMS: 3,
        reportedAt: new Date(nowMs - 4_000).toISOString(),
      },
      {
        id: "scr-tablet",
        name: "Kitchen iPad Stage",
        kind: "joined",
        carrier: "local",
        lead: false,
        ticker: true,
        qrCorner: "off",
        muted: true,
        offsetMS: 18,
        rttMS: 9,
        reportedAt: new Date(nowMs - 3_000).toISOString(),
      },
    ],
    skipped: [],
    availableDisplays: [
      {
        handle: "disp-living-room",
        displayName: "Living Room OLED",
        presence: "ready",
        joined: false,
        coversLibraries: true,
        missingLibraryIDs: [],
      },
      {
        handle: "disp-projector",
        displayName: "Bedroom Projector",
        presence: "offline",
        joined: false,
        coversLibraries: true,
        missingLibraryIDs: [],
      },
    ],
  };
}

export function buildStoryPartyStage(
  nowMs = Date.now(),
  session?: PartySession | null,
): PartyStage {
  const s = session ?? buildStoryPartySession(nowMs);
  return {
    sessionID: s.id,
    serverNowMS: nowMs,
    current: s.current,
    playback: s.playback,
    upNext: s.entries.slice(0, 3),
    ticker: true,
    qrCorner: "bottom-right",
    muted: false,
    lead: true,
    joinCode: s.joinCode,
    joinPath: s.joinPath,
  };
}

export function buildStoryLiveSources(nowMs = Date.now()): LiveSource[] {
  const hourFloor = Math.floor(nowMs / 3_600_000) * 3_600_000;
  const iso = (offsetMin: number) => new Date(hourFloor + offsetMin * 60_000).toISOString();

  return [
    {
      id: "live-ch-10",
      libraryID: "lib-live",
      number: "10.1",
      title: "Nordic Cinema HD",
      artworkURL: createSquareArtSvgDataUri("Nordic Cinema", "10.1 HD", "live-ch-10"),
      now: {
        liveSourceID: "live-ch-10",
        start: iso(-15),
        end: iso(75),
        title: "The Meridian Protocol",
        subtitle: "Director's Commentary Broadcast",
        summary: "Widescreen archival presentation with live score notes.",
        rating: "PG-13",
        artworkURL: createBackdropSvgDataUri(
          "The Meridian Protocol",
          "10.1 · Live Cinema",
          "live-ch-10-now",
        ),
      },
      next: {
        liveSourceID: "live-ch-10",
        start: iso(75),
        end: iso(165),
        title: "Harbor of Glass",
        subtitle: "Restored 4K Master",
        rating: "R",
      },
    },
    {
      id: "live-ch-12",
      libraryID: "lib-live",
      number: "12.1",
      title: "Meridian News 24",
      artworkURL: createSquareArtSvgDataUri("Meridian News", "12.1 LIVE", "live-ch-12"),
      now: {
        liveSourceID: "live-ch-12",
        start: iso(0),
        end: iso(60),
        title: "North Sea Weather & Maritime Bulletin",
        subtitle: "Hourly Desk",
        summary: "Shipping lane updates, coastal telemetry, and harbour dispatches.",
        rating: "TV-G",
        artworkURL: createBackdropSvgDataUri(
          "Meridian News 24",
          "12.1 · Live Desk",
          "live-ch-12-now",
        ),
      },
      next: {
        liveSourceID: "live-ch-12",
        start: iso(60),
        end: iso(120),
        title: "European Rail Infrastructure Report",
        rating: "TV-G",
      },
    },
    {
      id: "live-ch-14",
      libraryID: "lib-live",
      number: "14.2",
      title: "Coastal Jazz & Arts",
      now: {
        liveSourceID: "live-ch-14",
        start: iso(-30),
        end: iso(90),
        title: "Bergen Acoustic Sessions",
        subtitle: "Clara Vance Ensemble",
        summary: "Live studio performance recorded at Grieghallen.",
        rating: "TV-PG",
        artworkURL: createBackdropSvgDataUri(
          "Bergen Acoustic Sessions",
          "14.2 · Live Music",
          "live-ch-14-now",
        ),
      },
      next: {
        liveSourceID: "live-ch-14",
        start: iso(90),
        end: iso(150),
        title: "Tape Loops & Modular Architectures",
        rating: "TV-G",
      },
    },
    {
      id: "live-ch-18",
      libraryID: "lib-live",
      number: "18.1",
      title: "Archive Documentary",
      artworkURL: createSquareArtSvgDataUri("Archive Doc", "18.1", "live-ch-18"),
      now: null,
      next: {
        liveSourceID: "live-ch-18",
        start: iso(60),
        end: iso(150),
        title: "Lighthouses of the High Arctic",
        rating: "TV-G",
      },
    },
    {
      id: "live-ch-21",
      libraryID: "lib-live",
      number: "21.0",
      title: "Late Night Vault",
      locked: true,
      now: {
        liveSourceID: "live-ch-21",
        start: iso(0),
        end: iso(90),
        withheld: true,
        rating: "TV-MA",
      },
      next: {
        liveSourceID: "live-ch-21",
        start: iso(90),
        end: iso(180),
        withheld: true,
        rating: "TV-MA",
      },
    },
  ];
}

export function buildStoryLiveSchedule(
  _libraryID: string,
  fromMs: number,
  toMs: number,
): LiveSchedule {
  const halfHour = 30 * 60_000;
  const base = Math.floor(fromMs / halfHour) * halfHour;
  const iso = (offsetMin: number) => new Date(base + offsetMin * 60_000).toISOString();
  const slots: ScheduleSlot[] = [
    // Channel 10.1
    {
      liveSourceID: "live-ch-10",
      start: iso(-30),
      end: iso(15),
      title: "Short Films of the North",
      subtitle: "Archival Anthology",
      rating: "PG",
    },
    {
      liveSourceID: "live-ch-10",
      start: iso(15),
      end: iso(105),
      title: "The Meridian Protocol",
      subtitle: "Director's Commentary Broadcast",
      summary: "Widescreen archival presentation with live score notes.",
      rating: "PG-13",
      artworkURL: createBackdropSvgDataUri(
        "The Meridian Protocol",
        "10.1 · Live Cinema",
        "live-ch-10-now",
      ),
    },
    {
      liveSourceID: "live-ch-10",
      start: iso(105),
      end: iso(210),
      title: "Harbor of Glass",
      subtitle: "Restored 4K Master",
      summary: "Nocturnal Baltic thriller restored from 35mm camera negative.",
      rating: "R",
      artworkURL: createBackdropSvgDataUri(
        "Harbor of Glass",
        "10.1 · Coming Next",
        "live-ch-10-next",
      ),
    },
    // Channel 12.1
    {
      liveSourceID: "live-ch-12",
      start: iso(-30),
      end: iso(30),
      title: "Morning Maritime Wire",
      rating: "TV-G",
    },
    {
      liveSourceID: "live-ch-12",
      start: iso(30),
      end: iso(90),
      title: "North Sea Weather & Maritime Bulletin",
      subtitle: "Hourly Desk",
      summary: "Shipping lane updates, coastal telemetry, and harbour dispatches.",
      rating: "TV-G",
      artworkURL: createBackdropSvgDataUri(
        "Meridian News 24",
        "12.1 · Live Desk",
        "live-ch-12-now",
      ),
    },
    {
      liveSourceID: "live-ch-12",
      start: iso(90),
      end: iso(150),
      title: "European Rail Infrastructure Report",
      rating: "TV-G",
    },
    {
      liveSourceID: "live-ch-12",
      start: iso(150),
      end: iso(240),
      title: "Evening World Ledger",
      rating: "TV-G",
    },
    // Channel 14.2
    {
      liveSourceID: "live-ch-14",
      start: iso(0),
      end: iso(120),
      title: "Bergen Acoustic Sessions",
      subtitle: "Clara Vance Ensemble",
      summary: "Live studio performance recorded at Grieghallen.",
      rating: "TV-PG",
      artworkURL: createBackdropSvgDataUri(
        "Bergen Acoustic Sessions",
        "14.2 · Live Music",
        "live-ch-14-now",
      ),
    },
    {
      liveSourceID: "live-ch-14",
      start: iso(120),
      end: iso(210),
      title: "Tape Loops & Modular Architectures",
      rating: "TV-G",
    },
    // Channel 18.1
    {
      liveSourceID: "live-ch-18",
      start: iso(90),
      end: iso(180),
      title: "Lighthouses of the High Arctic",
      subtitle: "Episode 3 · Barents Watch",
      summary: "Photographic survey of winter keepers and coastal beacons.",
      rating: "TV-G",
    },
    // Channel 21.0 (Withheld / locked)
    {
      liveSourceID: "live-ch-21",
      start: iso(0),
      end: iso(120),
      withheld: true,
      rating: "TV-MA",
    },
    {
      liveSourceID: "live-ch-21",
      start: iso(120),
      end: iso(240),
      withheld: true,
      rating: "TV-MA",
    },
  ];

  return {
    from: new Date(fromMs).toISOString(),
    to: new Date(toMs).toISOString(),
    truncated: false,
    slots,
  };
}

export const STORY_PLAYER_DISPLAYS: PlayerDisplayInfo[] = [
  {
    handle: "disp-living-room",
    sessionID: "disp-sess-living-room",
    playerProfileID: "prof-russell",
    displayName: "Living Room OLED",
    presence: "ready",
    lastSeenAt: "2026-12-15T04:19:30Z",
    inParty: false,
  },
  {
    handle: "disp-studio",
    sessionID: "disp-sess-studio",
    playerProfileID: "prof-russell",
    displayName: "Studio Reference Monitor",
    presence: "playing",
    lastSeenAt: "2026-12-15T04:19:55Z",
    inParty: false,
    currentItem: {
      mediaID: "film-meridian",
      title: "The Meridian Protocol",
      libraryID: "lib-films",
      privateItem: false,
      positionSeconds: 1840,
      durationSeconds: 8340,
    },
  },
  {
    handle: "disp-bedroom",
    sessionID: "",
    playerProfileID: "prof-russell",
    displayName: "Bedroom Projector",
    presence: "offline",
    lastSeenAt: "2026-12-14T22:10:00Z",
    inParty: false,
  },
];

export const STORY_SLIDESHOW_PHOTOS: SourceItem[] = [
  {
    id: "photo-lofoten-dawn",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Lofoten Harbour at Dawn",
    subtitle: { en: "Reine, Lofoten Islands" },
    year: 2026,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Lofoten Harbour at Dawn",
        "Reine, Lofoten Islands",
        "landscape",
        "photo-lofoten-dawn",
      ),
    },
  },
  {
    id: "photo-bergen-rain",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Bergen Rain Reflections",
    subtitle: { en: "Bryggen, Bergen" },
    year: 2026,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Bergen Rain Reflections",
        "Bryggen, Bergen",
        "portrait",
        "photo-bergen-rain",
      ),
    },
  },
  {
    id: "photo-timber-pier",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Timber Pier Study",
    subtitle: { en: "Svolvær Harbour" },
    year: 2026,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Timber Pier Study",
        "Svolvær Harbour",
        "portrait",
        "photo-timber-pier",
      ),
    },
  },
  {
    id: "photo-arctic-ridge",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Arctic Observatory Ridge",
    subtitle: { en: "Tromsø Plateau" },
    year: 2025,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Arctic Observatory Ridge",
        "Tromsø Plateau",
        "landscape",
        "photo-arctic-ridge",
      ),
    },
  },
  {
    id: "photo-sodium-lamp",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Sodium Streetlamp in Fog",
    subtitle: { en: "Trondheim Quay" },
    year: 2025,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Sodium Streetlamp in Fog",
        "Trondheim Quay",
        "portrait",
        "photo-sodium-lamp",
      ),
    },
  },
  {
    id: "photo-fjord-crossing",
    kind: "media",
    mediaClass: "image",
    libraryID: "lib-photos",
    title: "Fjord Ferry Crossing",
    subtitle: { en: "Hardangerfjord" },
    year: 2025,
    artworkSlots: {
      poster: createPhotoSvgDataUri(
        "Fjord Ferry Crossing",
        "Hardangerfjord",
        "landscape",
        "photo-fjord-crossing",
      ),
    },
  },
];

export const STORY_PHOTO_MEDIA_DETAILS: Record<string, GenericMediaInfo> = Object.fromEntries(
  STORY_SLIDESHOW_PHOTOS.map((photo) => [
    photo.id,
    {
      id: photo.id,
      title: photo.title,
      summary: typeof photo.subtitle === "string" ? photo.subtitle : (photo.subtitle?.en ?? ""),
      year: photo.year,
      mediaClass: "image",
      libraryID: "lib-photos",
      favorited: photo.id === "photo-lofoten-dawn",
      artworkSlots: photo.artworkSlots,
    },
  ]),
);

export const STORY_PHOTO_MEDIA_FIELDS: Record<string, EntityFieldInfo[]> = {
  "photo-lofoten-dawn": [
    { name: "takenAt", type: "date", value: "2026-11-14", label: "Captured" },
    { name: "camera", type: "text", value: "Leica Q3 · 28mm f/2.8", label: "Camera" },
  ],
  "photo-bergen-rain": [
    { name: "takenAt", type: "date", value: "2026-10-22", label: "Captured" },
    { name: "camera", type: "text", value: "Fujifilm X-Pro3 · 35mm f/2", label: "Camera" },
  ],
  "photo-timber-pier": [{ name: "takenAt", type: "date", value: "2026-10-19", label: "Captured" }],
  "photo-arctic-ridge": [{ name: "takenAt", type: "date", value: "2025-12-03", label: "Captured" }],
  "photo-sodium-lamp": [{ name: "takenAt", type: "date", value: "2025-11-08", label: "Captured" }],
  "photo-fjord-crossing": [
    { name: "takenAt", type: "date", value: "2025-09-27", label: "Captured" },
  ],
};

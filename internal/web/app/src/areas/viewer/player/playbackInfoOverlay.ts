import { hdrName, type PlaybackInfo } from "../lib/playback";
import { channelLayout, codecName } from "./streamTracks";

// Brief playback-info overlay shown at the start of video playback (CORE-4551).
// Pure formatting and device-level opt-out storage so the overlay and settings
// row share one source of truth and stay trivially unit-testable.

export const INFO_OVERLAY_MS = 3000;
export const INFO_OVERLAY_STORAGE_KEY = "beamfall.player.infoOverlay.v1";

export interface PlaybackInfoOverlayLabels {
  directPlay: string;
  directStream: string;
  preparedStream: string;
  transcode: string;
  mono: string;
  stereo: string;
  channels: (count: number) => string;
}

const DECISION_LABELS = {
  "direct-play": "directPlay",
  "direct-stream": "directStream",
  "precomputed-rendition": "preparedStream",
  transcode: "transcode",
} as const satisfies Record<string, keyof PlaybackInfoOverlayLabels>;

function routeLabel(decision: string | undefined, labels: PlaybackInfoOverlayLabels): string {
  const key = decision?.trim();
  if (!key || !Object.hasOwn(DECISION_LABELS, key)) return "";
  return labels[DECISION_LABELS[key as keyof typeof DECISION_LABELS]];
}

/**
 * The ordered summary parts for the start-of-playback overlay:
 * resolution, HDR (omitted when SDR/empty), audio ("CODEC 5.1"), and route.
 * Any part the server omitted is left out; audio-only items yield [].
 */
export function buildPlaybackInfoParts(
  info: PlaybackInfo | null | undefined,
  labels: PlaybackInfoOverlayLabels,
): string[] {
  if (!info || info.mediaClass === "audio") return [];

  const parts: string[] = [];

  const resolution = info.sourceVideo?.resolution?.trim();
  if (resolution) parts.push(resolution);

  const hdr = hdrName(info.sourceVideo?.hdr?.trim());
  if (hdr && hdr.toUpperCase() !== "SDR") parts.push(hdr);

  const tracks = info.audioTracks ?? [];
  const audio = tracks.find((track) => track.selected) ?? tracks[0];
  if (audio) {
    const codec = audio.codec?.trim() ? codecName(audio.codec.trim()) : "";
    const channels =
      audio.channels && audio.channels > 0 ? channelLayout(audio.channels, labels) : "";
    const audioText = [codec, channels].filter(Boolean).join(" ");
    if (audioText) parts.push(audioText);
  }

  const route = routeLabel(info.decision, labels);
  if (route) parts.push(route);

  return parts;
}

/** Formats the start-of-playback summary joined by " · ", or "" when nothing applies. */
export function formatPlaybackInfoOverlay(
  info: PlaybackInfo | null | undefined,
  labels: PlaybackInfoOverlayLabels,
): string {
  return buildPlaybackInfoParts(info, labels).join(" · ");
}

/** Whether the brief start-of-playback overlay is enabled on this device (default on). */
export function loadPlaybackInfoOverlayEnabled(): boolean {
  try {
    return window.localStorage.getItem(INFO_OVERLAY_STORAGE_KEY) !== "off";
  } catch {
    return true;
  }
}

/** Persists the device's start-of-playback overlay choice ("on" | "off"). */
export function savePlaybackInfoOverlayEnabled(enabled: boolean): void {
  try {
    window.localStorage.setItem(INFO_OVERLAY_STORAGE_KEY, enabled ? "on" : "off");
  } catch {
    // A blocked store only forgets the choice.
  }
}

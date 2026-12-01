// The one seam between the live player and core's tune (ADR-0244 D4,
// CORE-3775): a Live Source is a file-less Media, and Playback Info on it
// answers with a server-proxied live HLS sliding window. Everything the
// player needs from a tune comes through requestLiveTune, so a change to the
// tune endpoint is a change to this file only. The origin never reaches the
// client: the URL is always core's own playlist.

import { ApiError, postJSON } from "@/lib/api";
import { probeCapabilityProfile } from "../lib/capabilityProfile";
import { endPlayback, hlsStreamOf, type PlaybackInfo } from "../lib/playback";
import { withQualityCeiling } from "../lib/qualityChoice";

/** A tuned Live Source: core's live playlist for it. */
export interface LiveTune {
  liveSourceID: string;
  /** Core's live HLS playlist (a sliding window, never a seekable file). */
  url: string;
}

/**
 * Why a tune was refused. `locked`: the Profile's ceiling refuses this Live
 * Source; `busy`: the source's concurrent-tune or the server's stream limit is
 * reached (try again later); `gone`: the source is no longer in the lineup;
 * `unavailable`: anything else.
 */
export type LiveTuneFailure = "locked" | "busy" | "gone" | "unavailable";

export class LiveTuneError extends Error {
  readonly failure: LiveTuneFailure;
  constructor(failure: LiveTuneFailure) {
    super(`live tune refused: ${failure}`);
    this.name = "LiveTuneError";
    this.failure = failure;
  }
}

// Playback-info reason tokens a live refusal can carry (CORE-3775 sends
// `live-tune-limit` and `live-source-unavailable`). Unknown tokens read as
// "unavailable"; nothing here depends on a provider.
const FAILURE_BY_REASON: Record<string, LiveTuneFailure> = {
  "stream-limit-reached": "busy",
  "transcode-capacity-reached": "busy",
  "live-tune-limit": "busy",
  "live-tune-limit-reached": "busy",
  "tune-limit-reached": "busy",
  "live-source-busy": "busy",
  "media-unavailable": "gone",
  // Also sent for a transient tune failure, so it stays retryable.
  "live-source-unavailable": "unavailable",
  "media-locked": "locked",
  "certification-locked": "locked",
  locked: "locked",
};

/** The failure a playback-info `reason` token stands for. */
export function liveTuneFailure(reason: string | undefined): LiveTuneFailure {
  return (
    (reason && Object.hasOwn(FAILURE_BY_REASON, reason) && FAILURE_BY_REASON[reason]) ||
    "unavailable"
  );
}

function failureForStatus(err: ApiError): LiveTuneFailure {
  if (err.status === 403) return "locked";
  if (err.status === 404 || err.status === 410) return "gone";
  if (err.status === 429 || err.status === 503) return "busy";
  return "unavailable";
}

/**
 * Tunes a Live Source and resolves core's live playlist for it, or rejects
 * with a {@link LiveTuneError}. A network failure rejects with the original
 * error so the caller can wait for the network.
 */
export async function requestLiveTune(
  liveSourceID: string,
  signal?: AbortSignal,
): Promise<LiveTune> {
  const capabilityProfile = withQualityCeiling(await probeCapabilityProfile());
  let info: PlaybackInfo;
  try {
    info = await postJSON<PlaybackInfo>(
      "/api/playback-info",
      { mediaID: liveSourceID, capabilityProfile },
      signal,
    );
  } catch (err) {
    if (err instanceof ApiError) {
      const reason =
        err.payload && typeof err.payload === "object"
          ? Reflect.get(err.payload, "reason")
          : undefined;
      const fromReason = typeof reason === "string" ? liveTuneFailure(reason) : "unavailable";
      throw new LiveTuneError(fromReason !== "unavailable" ? fromReason : failureForStatus(err));
    }
    throw err;
  }
  const stream = hlsStreamOf(info.streams);
  if (!stream?.url) throw new LiveTuneError(liveTuneFailure(info.reason));
  return { liveSourceID, url: stream.url };
}

/** Leaves a tuned Live Source, so core can stop the session once no one watches. */
export function releaseLiveTune(liveSourceID: string, profile?: string | null): void {
  endPlayback(liveSourceID, profile);
}

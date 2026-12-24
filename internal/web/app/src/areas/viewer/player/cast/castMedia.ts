// What the web sender asks the server for, and what it hands the Cast receiver
// (CORE-1679, CORE-2567).
//
// The receiver is Google's Default Media Receiver (or a custom receiver once
// registered), so the sender declares the receiver's capability profile to
// /api/playback-info and lets the server choose a route the receiver can play.
// A `chromecast-` client marks the Stream Token as receiver-bound
// (ADR-0194 §6): the server serves the bytes only when a quirks-DB selector
// resolves the receiver. The shipped baseline resolves
// `chromecast-default-receiver` (CORE-2563) and per-model 4K selectors
// (`chromecast-ultra`, `chromecast-google-tv`, `chromecast-google-tv-streamer`,
// CORE-2567); any other id is refused.
import { postJSON } from "@/lib/api";
import type { CapabilityProfile } from "../../lib/capabilityProfile";
import type { PlaybackCaptionTrack, PlaybackInfo, PlaybackStream } from "../../lib/playback";
import type { CastLoadRequestLike, ChromeCastLike } from "./castSdk";

/**
 * The Default Media Receiver floor every Cast device plays (CORE-2563 quirks
 * baseline): 720p H.264 up to High 4.1, stereo AAC, WebVTT.
 * Source: Google Cast "Supported Media for Google Cast" / Cast device specs
 * (developers.google.com/cast/docs/media).
 */
export const CAST_RECEIVER_PROFILE: CapabilityProfile = {
  client: "chromecast-default-receiver",
  containers: ["mp4"],
  directCodecs: ["h264"],
  videoCodecs: [
    {
      codec: "h264",
      profiles: ["Constrained Baseline", "Baseline", "Main", "High"],
      maxHeight: 720,
      maxLevel: 41,
    },
  ],
  audioCodecs: [{ codec: "aac", maxChannels: 2 }],
  hdrFormats: ["sdr"],
  subtitleFormats: ["webvtt"],
  downstreamAudio: "stereo",
};

const CAST_4K_BASE_VIDEO_CODECS: CapabilityProfile["videoCodecs"] = [
  { codec: "hevc", profiles: ["Main", "Main 10"], maxHeight: 2160 },
  {
    codec: "h264",
    profiles: ["Constrained Baseline", "Baseline", "Main", "High"],
    maxHeight: 2160,
    maxLevel: 51,
  },
  { codec: "vp9", profiles: ["Profile 0", "Profile 2"], maxHeight: 2160 },
];

const CAST_6CH_AUDIO_CODECS: CapabilityProfile["audioCodecs"] = [
  { codec: "aac", maxChannels: 6 },
  { codec: "ac3", maxChannels: 6 },
  { codec: "eac3", maxChannels: 6 },
];

/**
 * Chromecast Ultra receiver capability profile: up to 2160p HEVC (Main/Main 10),
 * H.264 High 5.1, VP9; HDR10 and Dolby Vision p5/p8; AAC/AC-3/E-AC-3 up to 6 ch.
 * Source: Google Cast "Supported Media for Google Cast" / Cast device specs
 * (developers.google.com/cast/docs/media).
 */
export const CAST_ULTRA_PROFILE: CapabilityProfile = {
  client: "chromecast-ultra",
  containers: ["mp4"],
  directCodecs: ["hevc", "h264", "vp9"],
  videoCodecs: CAST_4K_BASE_VIDEO_CODECS,
  audioCodecs: CAST_6CH_AUDIO_CODECS,
  hdrFormats: ["hdr10", "dolby-vision-p5", "dolby-vision-p8"],
  subtitleFormats: ["webvtt"],
};

/**
 * Chromecast with Google TV (4K) receiver capability profile: up to 2160p HEVC
 * (Main/Main 10), H.264 High 5.1, VP9 (no AV1); HDR10, HDR10+, HLG and Dolby
 * Vision p5/p8; AAC/AC-3/E-AC-3 up to 6 ch.
 * Source: Google Cast "Supported Media for Google Cast" / Cast device specs
 * (developers.google.com/cast/docs/media).
 */
export const CAST_GOOGLE_TV_PROFILE: CapabilityProfile = {
  client: "chromecast-google-tv",
  containers: ["mp4"],
  directCodecs: ["hevc", "h264", "vp9"],
  videoCodecs: CAST_4K_BASE_VIDEO_CODECS,
  audioCodecs: CAST_6CH_AUDIO_CODECS,
  hdrFormats: ["hdr10", "hdr10plus", "hlg", "dolby-vision-p5", "dolby-vision-p8"],
  subtitleFormats: ["webvtt"],
};

/**
 * Google TV Streamer receiver capability profile: up to 2160p HEVC (Main/Main 10),
 * H.264 High 5.1, VP9 and AV1; HDR10, HDR10+, HLG and Dolby Vision p5/p8;
 * AAC/AC-3/E-AC-3 up to 6 ch.
 * Source: Google Cast "Supported Media for Google Cast" / Cast device specs
 * (developers.google.com/cast/docs/media).
 */
export const CAST_GOOGLE_TV_STREAMER_PROFILE: CapabilityProfile = {
  client: "chromecast-google-tv-streamer",
  containers: ["mp4"],
  directCodecs: ["hevc", "h264", "vp9", "av1"],
  videoCodecs: [
    ...CAST_4K_BASE_VIDEO_CODECS,
    { codec: "av1", profiles: ["Main"], maxHeight: 2160 },
  ],
  audioCodecs: CAST_6CH_AUDIO_CODECS,
  hdrFormats: ["hdr10", "hdr10plus", "hlg", "dolby-vision-p5", "dolby-vision-p8"],
  subtitleFormats: ["webvtt"],
};

/**
 * Map a reported Cast receiver model name (or canonical client id) to its
 * per-model CapabilityProfile. Unrecognised, ambiguous (such as bare
 * "Chromecast", shared by Gen 1-3 H.264-only hardware) or missing model names
 * return the safe CAST_RECEIVER_PROFILE floor.
 */
export function castProfileForModel(modelName?: string): CapabilityProfile {
  const normalized = modelName
    ?.trim()
    .toLowerCase()
    .replace(/[\s_-]+/g, " ");
  if (!normalized) return CAST_RECEIVER_PROFILE;
  if (
    normalized === "google tv streamer" ||
    normalized === "google tv streamer (4k)" ||
    normalized === "google tv streamer 4k" ||
    normalized === "chromecast google tv streamer"
  ) {
    return CAST_GOOGLE_TV_STREAMER_PROFILE;
  }
  if (normalized === "chromecast ultra") {
    return CAST_ULTRA_PROFILE;
  }
  if (
    normalized === "chromecast with google tv" ||
    normalized === "chromecast with google tv (4k)" ||
    normalized === "chromecast with google tv 4k" ||
    normalized === "chromecast google tv"
  ) {
    return CAST_GOOGLE_TV_PROFILE;
  }
  return CAST_RECEIVER_PROFILE;
}

/** One caption track of a playback-info response; every URL serves WebVTT unless it ends otherwise. */
export type CastCaptionTrack = PlaybackCaptionTrack;

/** The server's subtitle pre-selection: a language and role identity, not a track id. */
export interface CastSelectedSubtitle {
  track?: { language?: string; kind?: string; roles?: { forced?: boolean; sdh?: boolean } };
}

/** Playback info as the receiver reads it: the subtitle pre-selection may be absent or null. */
export type CastPlaybackInfo = Omit<PlaybackInfo, "selectedSubtitleTrack"> & {
  selectedSubtitleTrack?: CastSelectedSubtitle | null;
};

/** Negotiates the receiver's route for one Media with the receiver's capability profile. */
export type CastInfoFetcher = (request: {
  mediaID: string;
  capabilityProfile: ReturnType<typeof castProfileForModel>;
}) => Promise<CastPlaybackInfo>;

const fetchWithSession: CastInfoFetcher = (request) =>
  postJSON<CastPlaybackInfo>("/api/playback-info", request);

/**
 * Ask the server for the receiver's route. A new playback session, separate from the local one.
 * A guest link (CORE-5112) passes its own `fetchInfo`, as it has no device session.
 */
export function fetchCastPlaybackInfo(
  mediaID: string,
  modelName?: string,
  fetchInfo: CastInfoFetcher = fetchWithSession,
): Promise<CastPlaybackInfo> {
  return fetchInfo({ mediaID, capabilityProfile: castProfileForModel(modelName) });
}

/** A text track the receiver side-loads. Ids are 1-based, as the Cast SDK expects. */
export interface CastTextTrack {
  trackId: number;
  url: string;
  language: string;
  captions: boolean;
}

/** Everything the receiver is told, before it becomes Cast SDK objects. */
export interface CastLoad {
  contentId: string;
  contentType: string;
  hls: boolean;
  title: string;
  startSeconds: number;
  tracks: CastTextTrack[];
  activeTrackIds: number[];
}

export type CastLoadProblem = "no-route";

// A receiver needs only the signed media path on this server. Never pass
// account credentials, a foreign host or an arbitrary API route to Cast.
function receiverURL(path: string, origin: string): string | null {
  try {
    const url = new URL(path, origin);
    if (
      url.origin !== origin ||
      url.username ||
      url.password ||
      url.hash ||
      !/^\/api\/media\/(direct|hls|live|proxy|subtitle|sidecar|assets)\//.test(url.pathname)
    )
      return null;
    return url.href;
  } catch {
    return null;
  }
}

function isWebVTT(track: CastCaptionTrack): boolean {
  if (!track.url) return false;
  const path = track.url.split("?")[0] ?? "";
  return path.endsWith(".vtt");
}

function selectedTrackIndex(
  tracks: CastCaptionTrack[],
  selected: CastSelectedSubtitle | null | undefined,
): number {
  const ref = selected?.track;
  if (!ref || !ref.language) return -1;
  const forced = !!ref.roles?.forced;
  const sdh = !!ref.roles?.sdh;
  const exact = tracks.findIndex(
    (track) => track.language === ref.language && !!track.forced === forced && !!track.sdh === sdh,
  );
  if (exact >= 0) return exact;
  return tracks.findIndex((track) => track.language === ref.language && !!track.forced === forced);
}

/**
 * Build the receiver load from the server's answer. The route is the server's
 * first stream (its choice for the declared profile). The start is the local
 * position when playback already moved, else the server's resume point.
 */
export function buildCastLoad(
  info: CastPlaybackInfo,
  options: { origin: string; title: string; localSeconds?: number },
): CastLoad | CastLoadProblem {
  const stream: PlaybackStream | undefined = (info.streams ?? [])[0];
  if (!stream?.url) return "no-route";
  const contentId = receiverURL(stream.url, options.origin);
  if (!contentId) return "no-route";
  const hls = stream.kind === "hls" || /\.m3u8(\?|$)/.test(stream.url);
  const vtt = (info.captionTracks ?? []).filter(isWebVTT);
  const tracks: CastTextTrack[] = [];
  for (const [index, track] of vtt.entries()) {
    const url = receiverURL(track.url ?? "", options.origin);
    if (!url) return "no-route";
    tracks.push({
      trackId: index + 1,
      url,
      language: track.language ?? "",
      captions: !!track.sdh,
    });
  }
  const selected = selectedTrackIndex(vtt, info.selectedSubtitleTrack);
  const local = options.localSeconds ?? 0;
  const resume = info.timeline?.positionSeconds ?? 0;
  return {
    contentId,
    contentType: hls ? "application/x-mpegurl" : "video/mp4",
    hls,
    title: options.title,
    startSeconds: Math.max(0, local >= 1 ? local : resume),
    tracks,
    activeTrackIds: selected >= 0 ? [selected + 1] : [],
  };
}

/** Turn a load into the Cast SDK's LoadRequest. */
export function toLoadRequest(chromeCast: ChromeCastLike, load: CastLoad): CastLoadRequestLike {
  const media = new chromeCast.media.MediaInfo(load.contentId, load.contentType);
  media.streamType = chromeCast.media.StreamType.BUFFERED;
  if (load.hls) {
    // The server's HLS ladder writes fragmented-MP4 segments.
    media.hlsSegmentFormat = chromeCast.media.HlsSegmentFormat.FMP4;
    media.hlsVideoSegmentFormat = chromeCast.media.HlsVideoSegmentFormat.FMP4;
  }
  const metadata = new chromeCast.media.GenericMediaMetadata();
  metadata.title = load.title;
  media.metadata = metadata;
  media.tracks = load.tracks.map((entry) => {
    const track = new chromeCast.media.Track(entry.trackId, chromeCast.media.TrackType.TEXT);
    track.trackContentId = entry.url;
    track.trackContentType = "text/vtt";
    track.subtype = entry.captions
      ? chromeCast.media.TextTrackType.CAPTIONS
      : chromeCast.media.TextTrackType.SUBTITLES;
    track.language = entry.language;
    track.name = entry.language;
    return track;
  });
  const request = new chromeCast.media.LoadRequest(media);
  request.autoplay = true;
  request.currentTime = load.startSeconds;
  request.activeTrackIds = load.activeTrackIds;
  return request;
}

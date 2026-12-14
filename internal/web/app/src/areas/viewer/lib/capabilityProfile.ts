interface VideoCodecCandidate {
  codec: string;
  profiles: string[];
  codecString: string;
  codecString4k: string;
}

interface AudioCodecCandidate {
  codec: string;
  contentType: string;
  maxChannels: number;
  /**
   * Lower channel counts tried, in order, when Media Capabilities refuses
   * {@link maxChannels} (7.1 first, then 5.1). Without Media Capabilities the
   * lowest step is declared, never more than the browser is known to decode.
   */
  fallbackChannels?: number[];
  /**
   * How the codec reaches the decoder: "media-source" (inside an MSE-fed
   * video stream) by default, or "file" for codecs the browser plays only as a
   * direct audio file (a bare mp3 track).
   */
  source?: "file";
  /**
   * The bare audio file this codec arrives in when a music track direct-plays
   * (CORE-1143). An audio element plays it when canPlayType says so, whatever
   * Media Capabilities answers: Safari reports a bare FLAC or mp3 file as
   * unsupported there while playing both.
   */
  file?: string;
}

interface ContainerCandidate {
  container: string;
  contentType: string;
}

export interface VideoCodecCap {
  codec: string;
  profiles?: string[];
  maxHeight?: number;
  maxBitrate?: number;
  maxLevel?: number;
}

export interface AudioCodecCap {
  codec: string;
  maxChannels?: number;
}

export interface CapabilityProfile {
  client: string;
  containers: string[];
  directCodecs: string[];
  videoCodecs: VideoCodecCap[];
  audioCodecs: AudioCodecCap[];
  hdrFormats?: string[];
  subtitleFormats: string[];
  downstreamAudio?: string;
  /** The viewer's quality step in bit/s (CORE-1971); absent means Auto. */
  maxStreamingBitrate?: number;
}

interface ProbeDeps {
  client?: string;
  document?: Pick<Document, "createElement"> | null;
  navigator?: Pick<Navigator, "mediaCapabilities"> | null;
  video?: Pick<HTMLVideoElement, "canPlayType"> | null;
  mediaCapabilities?: MediaCapabilities | null;
  clientPrefs?: ClientPref[] | null;
}

const VIDEO_CANDIDATES: VideoCodecCandidate[] = [
  {
    codec: "h264",
    profiles: ["Constrained Baseline", "Baseline", "Main", "High"],
    codecString: "avc1.640028",
    codecString4k: "avc1.64002a",
  },
  {
    codec: "hevc",
    profiles: ["Main", "Main 10"],
    codecString: "hev1.2.4.L120.B0",
    codecString4k: "hev1.2.4.L153.B0",
  },
  {
    codec: "vp9",
    profiles: ["Profile 0", "Profile 2"],
    codecString: "vp09.00.10.08",
    codecString4k: "vp09.00.50.08",
  },
  {
    codec: "av1",
    profiles: ["Main"],
    codecString: "av01.0.05M.08",
    codecString4k: "av01.0.13M.08",
  },
];

const AUDIO_CANDIDATES: AudioCodecCandidate[] = [
  { codec: "aac", contentType: 'audio/mp4; codecs="mp4a.40.2"', maxChannels: 2 },
  { codec: "ac3", contentType: 'audio/mp4; codecs="ac-3"', maxChannels: 6 },
  {
    codec: "eac3",
    contentType: 'audio/mp4; codecs="ec-3"',
    maxChannels: 8,
    fallbackChannels: [6],
  },
  { codec: "truehd", contentType: 'audio/mp4; codecs="mlpa"', maxChannels: 8 },
  { codec: "opus", contentType: 'audio/webm; codecs="opus"', maxChannels: 2 },
  {
    codec: "flac",
    contentType: 'audio/mp4; codecs="flac"',
    maxChannels: 8,
    fallbackChannels: [2],
    file: "audio/flac",
  },
  { codec: "mp3", contentType: "audio/mpeg", maxChannels: 2, source: "file", file: "audio/mpeg" },
  // Lossless codecs Safari plays as bare files; without them an ALAC or PCM
  // track is transcoded even where the audio element could play it (CORE-1636).
  {
    codec: "alac",
    contentType: 'audio/mp4; codecs="alac"',
    maxChannels: 2,
    source: "file",
    file: 'audio/mp4; codecs="alac"',
  },
  { codec: "pcm", contentType: "audio/wav", maxChannels: 2, source: "file", file: "audio/wav" },
  {
    codec: "vorbis",
    contentType: 'audio/ogg; codecs="vorbis"',
    maxChannels: 2,
    source: "file",
    file: 'audio/ogg; codecs="vorbis"',
  },
];

const CONTAINER_CANDIDATES: ContainerCandidate[] = [
  { container: "mp4", contentType: 'video/mp4; codecs="avc1.640028"' },
  { container: "webm", contentType: 'video/webm; codecs="vp9"' },
  // Audio-only containers: a music track direct-plays as a file when the
  // browser can open it (CORE-1143). The server matches the file's container
  // name exactly, so each extension is its own entry.
  { container: "mp3", contentType: "audio/mpeg" },
  { container: "m4a", contentType: 'audio/mp4; codecs="mp4a.40.2"' },
  { container: "flac", contentType: "audio/flac" },
  { container: "ogg", contentType: "audio/ogg" },
  { container: "wav", contentType: "audio/wav" },
  { container: "aiff", contentType: "audio/aiff" },
];

const PROBE_HEIGHT_1080 = 1080;
const PROBE_HEIGHT_4K = 2160;

function canPlayTypeSupported(
  video: Pick<HTMLVideoElement, "canPlayType"> | null,
  contentType: string,
): boolean {
  if (!video) return false;
  return video.canPlayType(contentType) !== "";
}

async function mediaCapabilitiesSupports(
  mediaCapabilities: MediaCapabilities | null,
  configuration: MediaDecodingConfiguration,
): Promise<boolean | null> {
  if (typeof mediaCapabilities?.decodingInfo !== "function") {
    return null;
  }
  try {
    const info = await mediaCapabilities.decodingInfo(configuration);
    return Boolean(info.supported && info.smooth);
  } catch {
    return null;
  }
}

async function probeVideoCodec(
  candidate: VideoCodecCandidate,
  video: Pick<HTMLVideoElement, "canPlayType"> | null,
  mediaCapabilities: MediaCapabilities | null,
): Promise<VideoCodecCap | null> {
  const config4k: MediaDecodingConfiguration = {
    type: "media-source",
    video: {
      contentType: `video/mp4; codecs="${candidate.codecString4k}"`,
      width: 3840,
      height: PROBE_HEIGHT_4K,
      bitrate: 20_000_000,
      framerate: 30,
    },
  };
  const config1080: MediaDecodingConfiguration = {
    type: "media-source",
    video: {
      contentType: `video/mp4; codecs="${candidate.codecString}"`,
      width: 1920,
      height: PROBE_HEIGHT_1080,
      bitrate: 8_000_000,
      framerate: 30,
    },
  };

  const mc4k = await mediaCapabilitiesSupports(mediaCapabilities, config4k);
  const mc1080 = await mediaCapabilitiesSupports(mediaCapabilities, config1080);

  let maxHeight = 0;
  if (mc4k === true) {
    maxHeight = PROBE_HEIGHT_4K;
  } else if (mc1080 === true) {
    maxHeight = PROBE_HEIGHT_1080;
  } else if (
    mc1080 === null &&
    canPlayTypeSupported(video, `video/mp4; codecs="${candidate.codecString}"`)
  ) {
    maxHeight = PROBE_HEIGHT_1080;
  }

  if (maxHeight === 0) {
    return null;
  }
  return { codec: candidate.codec, profiles: candidate.profiles.slice(), maxHeight };
}

async function probeAudioCodec(
  candidate: AudioCodecCandidate,
  video: Pick<HTMLVideoElement, "canPlayType"> | null,
  mediaCapabilities: MediaCapabilities | null,
): Promise<AudioCodecCap | null> {
  const steps = [candidate.maxChannels, ...(candidate.fallbackChannels ?? [])];
  let unanswered = false;
  for (const channels of steps) {
    const supported = await mediaCapabilitiesSupports(mediaCapabilities, {
      type: candidate.source ?? "media-source",
      audio: { contentType: candidate.contentType, channels: String(channels) },
    });
    if (supported === true) return { codec: candidate.codec, maxChannels: channels };
    if (supported === null) unanswered = true;
  }
  const lowest = steps[steps.length - 1] ?? candidate.maxChannels;
  if (
    (unanswered && canPlayTypeSupported(video, candidate.contentType)) ||
    (candidate.file && video && canPlayTypeSupported(video, candidate.file))
  ) {
    return { codec: candidate.codec, maxChannels: lowest };
  }
  return null;
}

interface HDRCheck {
  format: string;
  contentType: string;
  transferFunction?: "pq" | "hlg";
  hdrMetadataType?: string;
}

const HEVC_HDR = 'video/mp4; codecs="hev1.2.4.L120.B0"';

// The closed HDR vocabulary of ADR-0017 §4. Dolby Vision is probed per
// profile: dvh1.05 (P5, no HDR10 base) and dvhe.08 (P8, HDR10-compatible).
const HDR_CHECKS: HDRCheck[] = [
  { format: "hdr10", contentType: HEVC_HDR, transferFunction: "pq" },
  { format: "hlg", contentType: HEVC_HDR, transferFunction: "hlg" },
  {
    format: "hdr10plus",
    contentType: HEVC_HDR,
    transferFunction: "pq",
    hdrMetadataType: "smpteSt2094-40",
  },
  {
    format: "dolby-vision-p5",
    contentType: 'video/mp4; codecs="dvh1.05.06"',
    transferFunction: "pq",
    hdrMetadataType: "smpteSt2094-10",
  },
  {
    format: "dolby-vision-p8",
    contentType: 'video/mp4; codecs="dvhe.08.06"',
    transferFunction: "pq",
    hdrMetadataType: "smpteSt2094-10",
  },
];

async function probeHDR(mediaCapabilities: MediaCapabilities | null): Promise<string[]> {
  const results = await Promise.all(
    HDR_CHECKS.map((check) =>
      mediaCapabilitiesSupports(mediaCapabilities, {
        type: "media-source",
        video: {
          contentType: check.contentType,
          width: 1920,
          height: PROBE_HEIGHT_1080,
          bitrate: 8_000_000,
          framerate: 30,
          ...(check.transferFunction ? { transferFunction: check.transferFunction } : {}),
          ...(check.hdrMetadataType ? { hdrMetadataType: check.hdrMetadataType } : {}),
        } as VideoConfiguration,
      }),
    ),
  );
  return HDR_CHECKS.filter((_, i) => results[i] === true).map((check) => check.format);
}

async function downstreamAudioHint(clientPrefs: ClientPref[] | null | undefined): Promise<string> {
  let prefs = clientPrefs;
  if (prefs === undefined) {
    try {
      prefs = await fetchClientPrefs();
    } catch {
      prefs = [];
    }
  }
  return resolvePreferences(prefs ?? []).downstreamAudio === "surround" ? "passthrough" : "stereo";
}

interface DeviceProbe {
  containers: string[];
  videoCodecs: VideoCodecCap[];
  directCodecs: string[];
  audioCodecs: AudioCodecCap[];
  hdrFormats: string[];
}

async function probeDevice(
  video: Pick<HTMLVideoElement, "canPlayType"> | null,
  mediaCapabilities: MediaCapabilities | null,
): Promise<DeviceProbe> {
  const containers = CONTAINER_CANDIDATES.filter((candidate) =>
    canPlayTypeSupported(video, candidate.contentType),
  ).map((candidate) => candidate.container);

  // No media element means nothing can be played: probe no codec, even when
  // mediaCapabilities would report decode support.
  const [videoCaps, audioCaps, hdrFormats] = await Promise.all([
    Promise.all(
      (video ? VIDEO_CANDIDATES : []).map((c) => probeVideoCodec(c, video, mediaCapabilities)),
    ),
    Promise.all(
      (video ? AUDIO_CANDIDATES : []).map((c) => probeAudioCodec(c, video, mediaCapabilities)),
    ),
    probeHDR(mediaCapabilities),
  ]);
  const videoCodecs = videoCaps.filter((cap): cap is VideoCodecCap => cap !== null);
  return {
    containers,
    videoCodecs,
    directCodecs: videoCodecs.map((cap) => cap.codec),
    audioCodecs: audioCaps.filter((cap): cap is AudioCodecCap => cap !== null),
    hdrFormats,
  };
}

// The device's codec support does not change during a session, and the probe is
// about a dozen decodingInfo calls, so the page's own probe runs once and every
// later play reuses it. A failed probe is dropped so the next play retries.
// Injected dependencies (tests) always probe fresh.
let pageDeviceProbe: Promise<DeviceProbe> | null = null;

/** Forgets the page's memoized device probe (tests). */
export function resetCapabilityProbeCache(): void {
  pageDeviceProbe = null;
}

export async function probeCapabilityProfile(deps: ProbeDeps = {}): Promise<CapabilityProfile> {
  const injected =
    deps.document !== undefined ||
    deps.navigator !== undefined ||
    deps.video !== undefined ||
    deps.mediaCapabilities !== undefined;
  const doc =
    deps.document !== undefined ? deps.document : typeof document !== "undefined" ? document : null;
  const nav =
    deps.navigator !== undefined
      ? deps.navigator
      : typeof navigator !== "undefined"
        ? navigator
        : null;
  const client = deps.client ?? "beamfall-web";
  const video = deps.video !== undefined ? deps.video : (doc?.createElement("video") ?? null);
  const mediaCapabilities =
    deps.mediaCapabilities !== undefined
      ? deps.mediaCapabilities
      : (nav?.mediaCapabilities ?? null);

  let devicePromise: Promise<DeviceProbe>;
  if (injected) {
    devicePromise = probeDevice(video, mediaCapabilities);
  } else {
    const started = pageDeviceProbe ?? probeDevice(video, mediaCapabilities);
    pageDeviceProbe = started;
    started.catch(() => {
      if (pageDeviceProbe === started) pageDeviceProbe = null;
    });
    devicePromise = started;
  }
  const [device, downstreamAudio] = await Promise.all([
    devicePromise,
    downstreamAudioHint(deps.clientPrefs),
  ]);

  const profile: CapabilityProfile = {
    client,
    containers: device.containers.slice(),
    directCodecs: device.directCodecs.slice(),
    videoCodecs: device.videoCodecs.map((cap) => ({ ...cap })),
    audioCodecs: device.audioCodecs.map((cap) => ({ ...cap })),
    subtitleFormats: ["srt", "webvtt", "ass"],
    downstreamAudio,
  };
  if (device.hdrFormats.length > 0) {
    profile.hdrFormats = device.hdrFormats.slice();
  }
  return profile;
}

import { fetchClientPrefs } from "@/lib/graphql";
import type { ClientPref } from "@/lib/graphql/types";
import { resolvePreferences } from "./preferences";

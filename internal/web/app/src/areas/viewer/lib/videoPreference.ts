import { local, peers } from "@/lib/circleDirectory";
import type { MediaTrackVersion } from "./mediaDetail";

// This is a display preference only. It must never authorize a stream or a relay.
export function distance(source: string, configured = peers): number {
  if (source === local) return 0;
  const target = configured.find((p) => p.name === source);
  if (!target) return 2;
  if (target.proximity) return target.proximity === "lan" ? 1 : 2;
  try {
    const host = new URL(target.direct).hostname.toLowerCase().replace(/\.$/, "");
    if (
      host.endsWith(".local") ||
      host === "localhost" ||
      /^\[(?:f[cd][a-f0-9]{2}:|fe[89ab][a-f0-9]:|::1\])/.test(host)
    )
      return 1;
    if (!/^\d+\.\d+\.\d+\.\d+$/.test(host)) return 2;
    const [a, b] = host.split(".").map(Number);
    if (
      a === 10 ||
      a === 127 ||
      (a === 192 && b === 168) ||
      (a === 172 && b >= 16 && b <= 31) ||
      (a === 169 && b === 254)
    )
      return 1;
  } catch {
    /* A missing direct route is not evidence of proximity. */
  }
  return 2;
}

export function qualityKey(versions?: MediaTrackVersion[]) {
  if (versions?.length !== 1) return;
  const v = versions[0];
  const audio = v.audioTracks.find((a) => a.default) ?? v.audioTracks[0];
  if (!v.resolution || !v.videoCodec || !audio?.codec || !audio.channels) return;
  return JSON.stringify([
    v.resolution,
    v.videoCodec,
    v.hdr ?? "",
    audio.codec,
    audio.channels,
  ]).toLowerCase();
}

// Sort only within the positions occupied by the same reported quality.
// A comparator returning zero for unlike qualities would be non-transitive.
export function preferNearby<T>(
  choices: T[],
  quality: (c: T) => string | undefined,
  rank: (c: T) => number,
) {
  const slots = new Map<string, number[]>();
  choices.forEach((c, index) => {
    const key = quality(c);
    if (key) slots.set(key, [...(slots.get(key) ?? []), index]);
  });
  const ordered = choices.slice();
  for (const indices of slots.values()) {
    if (indices.length < 2) continue;
    const sorted = indices.map((i) => choices[i]).sort((a, b) => rank(a) - rank(b));
    indices.forEach((index, i) => {
      ordered[index] = sorted[i];
    });
  }
  return ordered;
}

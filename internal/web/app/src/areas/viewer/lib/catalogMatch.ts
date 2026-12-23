import type { Entry } from "@/lib/circleDirectory";

const normalize = (s: string) => s.trim().normalize("NFC").replace(/\s+/g, " ").toLowerCase();

// Display equivalence only. Never use these keys for grants, progress or play requests.
export function sampleKey(item: Entry) {
  if (!/^media-sample1-[0-9a-f]{17}$/.test(item.id)) return;
  return JSON.stringify([
    "sample",
    item.id,
    item.mediaClass,
    normalize(item.title),
    item.durationSeconds,
    item.sequence ?? 0,
    item.index ?? 0,
  ]);
}
export function alternateKey(item: Entry) {
  const title = normalize(item.title);
  if (!title || !item.durationSeconds || item.durationSeconds <= 0) return;
  const parent = normalize(item.container?.title ?? "");
  const creators = item.byline?.map(normalize).filter(Boolean);
  if (item.mediaClass === "audio") {
    if (!creators?.length) return;
  } else if (item.mediaClass === "video") {
    if (!parent || item.sequence == null || !item.index || !item.year) return;
  } else return;
  return JSON.stringify([
    "alternate",
    item.mediaClass,
    title,
    parent,
    item.year,
    item.sequence ?? 0,
    item.index ?? 0,
    item.durationSeconds,
    item.mediaClass === "audio" ? creators : null,
  ]);
}

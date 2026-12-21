import { useEffect, useState } from "react";
import { type Entry, local, peer } from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";
import { fetchMediaTracks, type MediaTrackVersion } from "../lib/mediaDetail";
import { streamFacts } from "../lib/streamFacts";
import { qualityKey } from "../lib/videoPreference";

async function readQuality(source: string, item: Entry, signal: AbortSignal) {
  if (source === local) return (await fetchMediaTracks(item.id, signal)).slice(0, 1);
  if (!item.hasSpecs) return [];
  const response = await fetch(peer(source).prefix + "/specs/" + encodeURIComponent(item.id), {
    signal,
    cache: "no-store",
  });
  if (!response.ok) return [];
  const data = await response.json();
  if (data.id !== item.id || !Array.isArray(data.versions)) return [];
  return data.versions.map((v: MediaTrackVersion) => ({ ...v, audioTracks: v.audioTracks ?? [] }));
}

export function SourceQuality({
  source,
  item,
  version,
  preferred,
  onQuality,
  id,
}: {
  source: string;
  item: Entry;
  version?: MediaTrackVersion;
  id: string;
  preferred?: boolean;
  onQuality?: (id: string, quality?: string) => void;
}) {
  const t = useT();
  const [versions, set] = useState<MediaTrackVersion[]>();
  useEffect(() => {
    if (version) return;
    const controller = new AbortController();
    void readQuality(source, item, controller.signal)
      .catch(() => [])
      .then((value) => {
        if (!controller.signal.aborted) set(value);
      });
    return () => controller.abort();
  }, [source, item.id, item.hasSpecs, version]);
  const available = version ? [version] : versions;
  const quality = item.mediaClass === "video" ? qualityKey(available) : undefined;
  useEffect(() => {
    if (!quality || !onQuality) return;
    onQuality(id, quality);
    return () => onQuality(id);
  }, [id, quality, onQuality]);
  const facts = available
    ?.map((v) => {
      const badges = streamFacts(v, {
        mono: t("trackChannelsMono"),
        stereo: t("trackChannelsStereo"),
        channels: (count) => t("trackChannelsCount", { count }),
      });
      const codec = v.videoCodec?.toUpperCase();
      return [
        badges.find((b) => b.key === "resolution")?.text,
        codec === "H264" ? "H.264" : codec,
        ...badges.filter((b) => b.key !== "resolution").map((b) => b.text),
      ]
        .filter(Boolean)
        .join(" · ");
    })
    .filter(Boolean);
  return (
    <span
      id={id}
      className={
        "text-xs font-normal whitespace-normal text-left" +
        (preferred ? "" : " text-muted-foreground")
      }
    >
      {available ? [...new Set(facts)].join(" / ") || t("circleSpecsUnknown") : t("loading")}
    </span>
  );
}

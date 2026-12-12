import { useDisplayLocale, useT } from "@/lib/i18n";
import type { AudioQuality } from "../lib/playback";
import { audioQualityLabel } from "./nowPlaying";

export interface UpNextItem {
  id: string;
  title: string;
}

// Under the audio stage's words (CORE-1637): the quality badge and the next
// items of the queue already driving playback. Choosing an item plays it
// through the player's own advance, so the queue stays the one queue. With
// onSeeAll the list is only a glance (the next few) and its heading opens the
// Up next drawer, the one full queue view (CORE-3233).
export const UP_NEXT_GLANCE = 3;

export function NowPlayingDetails({
  quality,
  upNext,
  onPlay,
  onSeeAll,
}: {
  quality?: AudioQuality | null;
  upNext: readonly UpNextItem[];
  /** Absent while a Watch Party leads: the items show but do not play. */
  onPlay?: (item: UpNextItem) => void;
  /** Opens the full queue drawer; present only when the drawer is available. */
  onSeeAll?: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const rate = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const label = quality
    ? audioQualityLabel(quality, {
        direct: t("audioQualityDirect"),
        transcode: t("audioQualityTranscode"),
        bits: (bits) => t("audioQualityBits", { bits }),
        rate: (kHz) => t("audioQualityRate", { rate: rate.format(kHz) }),
      })
    : "";
  const titled = upNext.filter((item) => item.title);
  const items = onSeeAll ? titled.slice(0, UP_NEXT_GLANCE) : titled;
  if (!label && items.length === 0) return null;
  return (
    <>
      {label && (
        <p className="bf-audio-quality">
          <span className="sr-only">{t("nowPlayingQuality", { quality: label })}</span>
          <span aria-hidden="true">{label}</span>
        </p>
      )}
      {items.length > 0 && (
        <section className="bf-audio-upnext" aria-labelledby="bf-audio-upnext-heading">
          <h3 id="bf-audio-upnext-heading">
            {onSeeAll ? (
              <button type="button" className="bf-audio-upnext-all" onClick={onSeeAll}>
                {t("nowPlayingUpNext")}
              </button>
            ) : (
              t("nowPlayingUpNext")
            )}
          </h3>
          <ol>
            {items.map((item) => (
              <li key={item.id}>
                {onPlay ? (
                  <button
                    type="button"
                    onClick={() => onPlay(item)}
                    aria-label={t("nowPlayingPlayItem", { title: item.title })}
                  >
                    {item.title}
                  </button>
                ) : (
                  item.title
                )}
              </li>
            ))}
          </ol>
        </section>
      )}
    </>
  );
}

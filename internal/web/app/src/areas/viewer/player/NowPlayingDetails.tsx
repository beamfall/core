import { Play } from "lucide-react";
import { type CSSProperties, memo, useEffect, useState } from "react";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { AudioQuality } from "../lib/playback";
import { audioQualityLabel } from "./nowPlaying";
import { PLAYER_LOOK_PRESETS, type PlayerLookConfig } from "./playerLook";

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
const PROMOTE_RESET_MS = 320;

export const NowPlayingDetails = memo(function NowPlayingDetails({
  quality,
  upNext,
  look = PLAYER_LOOK_PRESETS.studio,
  onPlay,
  onSeeAll,
}: {
  quality?: AudioQuality | null;
  upNext: readonly UpNextItem[];
  /** Per-library-type appearance configuration. */
  look?: PlayerLookConfig;
  /** Absent while a Watch Party leads: the items show but do not play. */
  onPlay?: (item: UpNextItem) => void;
  /** Opens the full queue drawer; present only when the drawer is available. */
  onSeeAll?: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const [promotingId, setPromotingId] = useState<string | null>(null);

  useEffect(() => {
    if (!promotingId) return;
    const timer = window.setTimeout(() => setPromotingId(null), PROMOTE_RESET_MS);
    return () => window.clearTimeout(timer);
  }, [promotingId]);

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
  const showQuality = look.showQualityBadge && Boolean(label);
  const showUpNext = look.showUpNextGlance && items.length > 0;
  if (!showQuality && !showUpNext) return null;

  const handlePlay = (item: UpNextItem) => {
    setPromotingId(item.id);
    onPlay?.(item);
  };

  return (
    <>
      {showQuality && (
        <p key={label} className="bf-audio-quality">
          <span className="sr-only">{t("nowPlayingQuality", { quality: label })}</span>
          <span aria-hidden="true">{label}</span>
        </p>
      )}
      {showUpNext && (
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
            {items.map((item, index) => (
              <li key={item.id} style={{ "--bf-upnext-index": index } as CSSProperties}>
                {onPlay ? (
                  <button
                    type="button"
                    className={`bf-audio-upnext-item${promotingId === item.id ? " is-promoting" : ""}`}
                    onClick={() => handlePlay(item)}
                    aria-label={t("nowPlayingPlayItem", { title: item.title })}
                  >
                    <Play aria-hidden="true" className="bf-audio-upnext-play" fill="currentColor" />
                    <span className="bf-audio-upnext-title">{item.title}</span>
                  </button>
                ) : (
                  <span className="bf-audio-upnext-title">{item.title}</span>
                )}
              </li>
            ))}
          </ol>
        </section>
      )}
    </>
  );
});

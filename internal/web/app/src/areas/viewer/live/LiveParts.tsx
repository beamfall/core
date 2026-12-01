// Small pieces the lineup, guide and player share (CORE-3778).
import { useMemo } from "react";
import type { LiveSource, ScheduleSlot } from "@/lib/graphql/live";
import { useDisplayLocale } from "@/lib/i18n";

/** Formats a slot time in the display locale. */
export function useSlotTime(): (at: number) => string {
  const locale = useDisplayLocale();
  return useMemo(() => {
    const format = new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "2-digit" });
    return (at: number) => format.format(at);
  }, [locale]);
}

/** A Live Source's artwork, or its number on a quiet tile. */
export function LiveSourceMark({ source }: { source: LiveSource }) {
  return (
    <span className="bf-live-mark" aria-hidden>
      {source.artworkURL ? (
        <img src={source.artworkURL} alt="" loading="lazy" />
      ) : (
        <span>{source.number || source.title.slice(0, 2)}</span>
      )}
    </span>
  );
}

/** A slot's title, or the generic withheld label: a withheld slot never shows its own text. */
export function slotTitle(slot: ScheduleSlot, withheld: string): string {
  if (slot.withheld) return withheld;
  return slot.title || "";
}

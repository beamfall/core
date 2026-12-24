import { useCallback, useEffect, useRef, useState } from "react";
import { EmptyLine, ErrorLine, ManageSection, StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { isRelativePreviewURL, candidateProvenance as provenance } from "@/lib/artworkCandidate";
import { fetchArtworkCandidates, pinArtworkCandidate, setMediaFieldLock } from "@/lib/graphql";
import type { ArtworkCandidate } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import type { ItemPanelProps } from "./types";

const SLOTS: { slot: string; lock: string; key: StringKey; landscape: boolean }[] = [
  { slot: "poster", lock: "artworkPoster", key: "artworkSlotPoster", landscape: false },
  { slot: "backdrop", lock: "artworkBackdrop", key: "artworkSlotBackdrop", landscape: true },
  { slot: "thumb", lock: "artworkThumb", key: "artworkSlotThumb", landscape: true },
];

// Artwork tab (ADR-0009): the candidate artwork per Media slot, across the
// three core slots (poster / backdrop / thumb). pinArtworkCandidate marks one
// as applied and locks the slot, so a metadata refresh keeps the choice.
export function ArtworkPanel({ mediaID, onWritten }: ItemPanelProps) {
  const t = useT();
  // undefined = loading, null = unavailable, array = candidates.
  const [slots, setSlots] = useState<Record<string, ArtworkCandidate[] | null | undefined>>({});
  const [pinningID, setPinningID] = useState("");
  const [error, setError] = useState("");
  // Only slots from the newest load may land, so a slow earlier pick cannot
  // fill the grid under a different item.
  const loadSeq = useRef(0);

  const loadSlot = useCallback(async (id: string, slot: string) => {
    const seq = loadSeq.current;
    try {
      const candidates = await fetchArtworkCandidates(id, slot);
      if (seq === loadSeq.current) setSlots((prev) => ({ ...prev, [slot]: candidates }));
    } catch {
      if (seq !== loadSeq.current) return;
      setSlots((prev) => ({ ...prev, [slot]: null }));
    }
  }, []);

  useEffect(() => {
    loadSeq.current++;
    setError("");
    setSlots({}); // every slot reads as undefined → "loading" until each lands
    if (mediaID) for (const { slot } of SLOTS) void loadSlot(mediaID, slot);
    return () => {
      loadSeq.current++;
    };
  }, [mediaID, loadSlot]);

  const onPin = async (slot: string, lock: string, candidate: ArtworkCandidate) => {
    setError("");
    setPinningID(candidate.id);
    try {
      await pinArtworkCandidate(mediaID, slot, candidate.id);
      if (typeof setMediaFieldLock === "function") {
        await setMediaFieldLock(mediaID, lock, true).catch(() => {});
      }
      onWritten?.();
      // Re-read the slot so `applied` reflects the server's confirmed state.
      await loadSlot(mediaID, slot);
    } catch {
      setError(t("couldNotPinArtworkCandidate"));
    } finally {
      setPinningID("");
    }
  };

  return (
    <ManageSection lead={t("manageArtworkLead")}>
      <ErrorLine message={error} />

      {!mediaID ? (
        <EmptyLine message={t("manageSelectMediaPrompt")} />
      ) : (
        <div className="space-y-6">
          {SLOTS.map(({ slot, lock, key, landscape }) => (
            <ArtworkSlot
              key={`${mediaID}:${slot}`}
              title={t(key)}
              landscape={landscape}
              candidates={slots[slot]}
              pinningID={pinningID}
              onPin={(candidate) => void onPin(slot, lock, candidate)}
            />
          ))}
        </div>
      )}
    </ManageSection>
  );
}

function ArtworkSlot({
  title,
  landscape,
  candidates,
  pinningID,
  onPin,
}: {
  title: string;
  landscape: boolean;
  candidates: ArtworkCandidate[] | null | undefined;
  pinningID: string;
  onPin: (candidate: ArtworkCandidate) => void;
}) {
  const t = useT();
  const [broken, setBroken] = useState<ReadonlySet<string>>(() => new Set());
  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">{title}</h3>
      {candidates === undefined ? (
        <EmptyLine message={t("loading")} />
      ) : candidates === null ? (
        <EmptyLine message={t("artworkCandidatesUnavailable")} />
      ) : candidates.length === 0 ? (
        <EmptyLine message={t("artworkCandidatesEmpty")} />
      ) : (
        <div
          role="list"
          className={
            landscape
              ? "grid grid-cols-[repeat(auto-fill,minmax(14rem,1fr))] gap-3"
              : "grid grid-cols-[repeat(auto-fill,minmax(8rem,1fr))] gap-3"
          }
        >
          {candidates.map((candidate) => (
            <div role="listitem" key={candidate.id} className="space-y-1">
              <div
                data-applied={candidate.applied ? "true" : "false"}
                className={`manage-art-tile flex ${landscape ? "aspect-video" : "aspect-[2/3]"} items-center justify-center overflow-hidden`}
              >
                {isRelativePreviewURL(candidate.previewURL) && !broken.has(candidate.id) ? (
                  <img
                    src={candidate.previewURL}
                    alt=""
                    className="h-full w-full object-cover"
                    onError={() => setBroken((prev) => new Set(prev).add(candidate.id))}
                  />
                ) : (
                  <span className="px-2 text-center text-xs leading-4 text-[var(--text-muted)]">
                    {t("artworkPreviewUnavailable")}
                  </span>
                )}
              </div>
              <p
                className="truncate text-xs leading-4 text-[var(--text-muted)]"
                title={provenance(candidate)}
              >
                {provenance(candidate) || t("none")}
              </p>
              {candidate.applied ? (
                <StatusBadge state="green">{t("artworkApplied")}</StatusBadge>
              ) : (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  className="w-full"
                  disabled={pinningID !== ""}
                  onClick={() => onPin(candidate)}
                >
                  {pinningID === candidate.id ? t("loading") : t("pinArtworkCandidate")}
                </Button>
              )}
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

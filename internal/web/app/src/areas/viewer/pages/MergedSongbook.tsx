import { useMemo, useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { local, type Member } from "@/lib/circleDirectory";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useHideChanges } from "../actions";
import { KaraokeLibraryView } from "../components/KaraokeLibraryView";
import { type SongCopy, songCatalog } from "../lib/mergedSongbook";
import { mutedCopies } from "../lib/nativeMatches";
import { Player } from "./CirclesPage";

export function MergedSongbook({
  members,
  hostIDs,
  compatible,
}: {
  members: Member[];
  hostIDs: string[];
  /** Members a linked copy can be matched against here; none when nothing can match. */
  compatible?: Member[];
}) {
  const locale = useDisplayLocale(),
    t = useT();
  const [playing, play] = useState<SongCopy>();
  const [failed, setFailed] = useState<string[]>([]);
  const [attempt, retry] = useState(0);
  // A song hidden or shown again can change any page, so the catalog starts over.
  const hides = useHideChanges();
  const scope = JSON.stringify([members, compatible]);
  const catalog = useMemo(
    () =>
      songCatalog(
        members,
        locale,
        play,
        setFailed,
        compatible && ((copies, signal) => mutedCopies(copies, compatible, signal)),
      ),
    [scope, locale, attempt, hides],
  );
  return (
    <>
      {playing && (
        <Player
          choice={{ item: playing.item, source: playing.member.source }}
          close={() => play(undefined)}
        />
      )}
      {!!failed.length && (
        <InlineAlert tone="danger">
          {t("circleUnavailable", { source: failed.join(", ") })}
          <Button variant="ghost" onClick={() => retry((x) => x + 1)}>
            {t("circleRetry")}
          </Button>
        </InlineAlert>
      )}
      <KaraokeLibraryView
        key={attempt}
        libraryID={hostIDs[0] ?? ""}
        hostIDs={hostIDs}
        catalog={
          members.length === 1 && members[0].source === local && members[0].id === hostIDs[0]
            ? undefined
            : catalog
        }
      />
    </>
  );
}

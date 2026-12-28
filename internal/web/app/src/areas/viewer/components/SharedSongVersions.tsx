import { Play } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { local, memberKey } from "@/lib/circleDirectory";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { SongCatalog, SongCopy } from "../lib/mergedSongbook";
import { formatClockTime } from "../lib/transport";

export function groupSharedRecordings(items: SourceItem[], artistOf: (item: SourceItem) => string) {
  const groups = new Map<string, SourceItem[]>();
  const byItem = new Map<SourceItem, SourceItem[]>();
  const normalize = (value: string) => value.normalize().trim().replace(/\s+/g, " ").toLowerCase();
  for (const item of items) {
    const artist = normalize(artistOf(item));
    const title = normalize(item.title);
    const key = JSON.stringify([artist, title]);
    const recordings = artist && title ? (groups.get(key) ?? []) : [];
    if (artist && title) groups.set(key, recordings);
    recordings.push(item);
    byItem.set(item, recordings);
  }
  return byItem;
}

export function SharedSongVersions({
  catalog,
  recordings,
}: {
  catalog: Pick<SongCatalog, "copy" | "play"> & { choices?: (item: SourceItem) => SongCopy[] };
  recordings: SourceItem[];
}) {
  const t = useT();
  const caption = t("karaokeSharedVersions", { count: recordings.length });
  return (
    <Dialog>
      <DialogTrigger render={<Button variant="outline" size="sm" />}>{caption}</DialogTrigger>
      <DialogContent className="max-h-[80vh] overflow-auto">
        <DialogTitle>
          {recordings[0]?.title} · {caption}
        </DialogTitle>
        <ul className="flex flex-col gap-2">
          {recordings.flatMap((recording, index) => {
            const selected = catalog.copy(recording);
            return (catalog.choices?.(recording) ?? (selected ? [selected] : [])).map(
              ({ member, item }) => {
                const source = member.source === local ? t("circleDevelopment") : member.source;
                const label = [
                  source,
                  item.durationSeconds ? formatClockTime(item.durationSeconds) : undefined,
                ]
                  .filter(Boolean)
                  .join(" · ");
                return (
                  <li key={JSON.stringify([memberKey(member), item.id, index])}>
                    <DialogClose
                      render={<Button variant="outline" size="sm" />}
                      disabled={
                        item.locked ||
                        (member.source !== local &&
                          member.mode !== "direct" &&
                          member.mode !== "fallback")
                      }
                      aria-label={t("circlePlayFrom", { title: item.title, source: label })}
                      onClick={() => catalog.play(item)}
                    >
                      <Play aria-hidden />
                      {label}
                    </DialogClose>
                  </li>
                );
              },
            );
          })}
        </ul>
      </DialogContent>
    </Dialog>
  );
}

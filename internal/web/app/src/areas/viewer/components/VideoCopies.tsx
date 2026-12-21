import { Play } from "lucide-react";
import { type ComponentProps, type ReactNode, useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { local } from "@/lib/circleDirectory";
import type { GenericMediaInfo, SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { DEFAULT_BROWSE_STATE, fetchLibraryItems, LIBRARY_BROWSE_PAGE } from "../lib/libraryBrowse";
import type { MediaTrackVersion } from "../lib/mediaDetail";
import { formatDuration } from "../lib/trackList";
import { longestFirst, videoKey } from "../lib/videoCopies";
import { SourceQuality } from "./SourceQuality";

// Resolve from the active library again so bookmarks work and a hidden or
// revoked file is never offered from stale navigation state.
export function useVideoCopies(media?: GenericMediaInfo) {
  const [matches, set] = useState<{ media: GenericMediaInfo; items: SourceItem[] }>();
  useEffect(() => {
    if (!media?.libraryID || media.locked || media.mediaClass !== "video" || !media.year) return;
    const controller = new AbortController();
    const { libraryID, title, year, id } = media;
    const resolve = async () => {
      const items: SourceItem[] = [];
      let offset = 0;
      while (!controller.signal.aborted) {
        const page = await fetchLibraryItems(
          {
            libraryID,
            state: {
              ...DEFAULT_BROWSE_STATE,
              query: title,
              yearFrom: year ?? 0,
              yearTo: year ?? 0,
            },
            limit: LIBRARY_BROWSE_PAGE,
            offset,
          },
          controller.signal,
        );
        if (controller.signal.aborted) return;
        items.push(
          ...page.items.filter(
            (item) =>
              (!item.libraryID || item.libraryID === libraryID) &&
              item.title.normalize("NFC").trim().replace(/\s+/g, " ").toLowerCase() ===
                title.normalize("NFC").trim().replace(/\s+/g, " ").toLowerCase(),
          ),
        );
        offset += page.items.length;
        if (!page.items.length || offset >= page.total) break;
      }
      const current = items.find((i) => i.id === id);
      const key = current && videoKey(current);
      if (!key) return;
      const copies = items.filter((i) => videoKey(i) === key).sort(longestFirst);
      if (copies.length > 1) set({ media, items: copies });
    };
    void resolve().catch(() => {
      /* A failed optional lookup keeps the ordinary Play action. */
    });
    return () => controller.abort();
  }, [media]);
  return media && matches?.media === media ? matches.items : undefined;
}

export function VideoCopies({
  items,
  current,
  version,
  onPlay,
}: {
  items: SourceItem[];
  current: string;
  version?: MediaTrackVersion;
  onPlay: (id: string) => void;
}) {
  const t = useT();
  return (
    <div className="flex flex-wrap gap-3">
      {items.map((item, index) => {
        const id = "copy-" + encodeURIComponent(item.id);
        const resume = item.engagement?.positionSeconds && !item.engagement.completed;
        return (
          <CopyButton
            key={item.id}
            preferred={index === 0}
            onClick={() => onPlay(item.id)}
            quality={{
              id,
              item,
              source: local,
              preferred: index === 0,
              version: item.id === current ? version : undefined,
            }}
          >
            {resume ? t("mediaDetailResume") : t("play")} {formatDuration(item.durationSeconds)}
          </CopyButton>
        );
      })}
    </div>
  );
}

export function CopyButton({
  preferred,
  quality,
  children,
  ...props
}: {
  preferred: boolean;
  quality?: ComponentProps<typeof SourceQuality>;
  children: ReactNode;
} & Pick<ComponentProps<typeof Button>, "disabled" | "onClick" | "aria-label">) {
  return (
    <Button
      {...props}
      variant={preferred ? "default" : "outline"}
      className="h-auto max-w-full flex-col items-start gap-1 px-3 py-2"
      aria-describedby={quality?.id}
    >
      <span className="inline-flex items-center gap-2">
        {!props.disabled && <Play aria-hidden fill="currentColor" />}
        {children}
      </span>
      {quality && <SourceQuality {...quality} />}
    </Button>
  );
}

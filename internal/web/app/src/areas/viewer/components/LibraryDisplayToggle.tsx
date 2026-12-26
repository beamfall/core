import { GalleryHorizontal, LayoutGrid, List, MonitorPlay, Table2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ActionTooltip } from "@/components/ui/tooltip";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import {
  LIBRARY_VIEW_MODES,
  type LibraryViewMode,
  readLibraryViewMode,
  writeLibraryViewMode,
} from "../lib/libraryBrowse";
import { useLibraryChoice } from "../lib/useLibraryChoice";

const MODE_LABELS: Record<LibraryViewMode, StringKey> = {
  poster: "libraryBrowseViewPoster",
  thumbnail: "libraryBrowseViewThumbnail",
  list: "libraryBrowseViewList",
  table: "libraryBrowseViewTable",
};

const MODE_ICONS = {
  poster: LayoutGrid,
  thumbnail: GalleryHorizontal,
  list: List,
  table: Table2,
} as const;

/**
 * The display a Library's items are drawn in (CORE-2386), remembered per
 * Library in this browser and shared by its all-titles and folder views.
 */
export function useLibraryViewMode(
  libraryID: string,
): [LibraryViewMode, (mode: LibraryViewMode) => void] {
  return useLibraryChoice(libraryID, readLibraryViewMode, writeLibraryViewMode);
}

/**
 * The poster / thumbnail / list / table icon chips for a Library's items, plus
 * the Folders view's watch layout where the page offers it (CORE-4977).
 */
export function LibraryDisplayToggle({
  mode,
  onChange,
  watching = false,
  onWatch,
  className = "",
}: {
  mode: LibraryViewMode;
  onChange: (mode: LibraryViewMode) => void;
  /** The watch layout is on, so no display chip is pressed. */
  watching?: boolean;
  /** Turns the watch layout on; its chip shows only with this. */
  onWatch?: () => void;
  className?: string;
}) {
  const t = useT();
  return (
    <div
      role="group"
      aria-label={t("libraryBrowseViewLabel")}
      className={cn("bf-view-switch", className)}
    >
      {LIBRARY_VIEW_MODES.map((option) => {
        const Icon = MODE_ICONS[option];
        const label = t(MODE_LABELS[option]);
        return (
          <ActionTooltip key={option} label={label}>
            <button
              type="button"
              className="bf-chip bf-chip-square"
              aria-label={label}
              aria-pressed={!watching && mode === option}
              onClick={() => onChange(option)}
            >
              <Icon aria-hidden className="size-4" />
            </button>
          </ActionTooltip>
        );
      })}
      {onWatch && (
        <ActionTooltip label={t("libraryFoldersWatch")}>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="bf-chip bf-chip-square"
            aria-label={t("libraryFoldersWatch")}
            aria-pressed={watching}
            onClick={onWatch}
          >
            <MonitorPlay aria-hidden className="size-4" />
          </Button>
        </ActionTooltip>
      )}
    </div>
  );
}

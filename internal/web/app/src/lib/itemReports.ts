import type { ItemReportCategory } from "@/lib/graphql/types";
import type { StringKey } from "@/strings";

/** The closed problem-report categories, in the order the dialog offers them
 * (store.ItemReportCategory, CORE-4256). */
export const ITEM_REPORT_CATEGORIES: readonly ItemReportCategory[] = [
  "video",
  "audio",
  "subtitles",
  "metadata",
  "other",
];

export const ITEM_REPORT_CATEGORY_LABEL: Record<ItemReportCategory, StringKey> = {
  video: "itemReportCategoryVideo",
  audio: "itemReportCategoryAudio",
  subtitles: "itemReportCategorySubtitles",
  metadata: "itemReportCategoryMetadata",
  other: "itemReportCategoryOther",
};

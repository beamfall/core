import { audiobookHealthStrings } from "./audiobook-health";
import { consoleFoldsStrings } from "./console-folds";
import { consoleOperationsStrings } from "./console-operations";
import { consoleOperationsCacheStrings } from "./console-operations-cache";
import { consoleOperationsJobsStrings } from "./console-operations-jobs";
import { consoleOperationsOpsStrings } from "./console-operations-ops";
import { itemReportStrings } from "./item-reports";
import { libraryHealthStrings } from "./library-health";
import { playbackStallStrings } from "./playback-stalls";

// Console › Monitor and Operations shards, grouped so catalog.ts stays within
// its size budget.
export const consoleMonitorStrings = {
  en: {
    ...libraryHealthStrings.en,
    ...audiobookHealthStrings.en,
    ...consoleFoldsStrings.en,
    ...playbackStallStrings.en,
    ...itemReportStrings.en,
    ...consoleOperationsStrings.en,
    ...consoleOperationsCacheStrings.en,
    ...consoleOperationsOpsStrings.en,
    ...consoleOperationsJobsStrings.en,
  },
  fr: {
    ...libraryHealthStrings.fr,
    ...audiobookHealthStrings.fr,
    ...consoleFoldsStrings.fr,
    ...playbackStallStrings.fr,
    ...itemReportStrings.fr,
    ...consoleOperationsStrings.fr,
    ...consoleOperationsCacheStrings.fr,
    ...consoleOperationsOpsStrings.fr,
    ...consoleOperationsJobsStrings.fr,
  },
  de: {
    ...libraryHealthStrings.de,
    ...audiobookHealthStrings.de,
    ...consoleFoldsStrings.de,
    ...playbackStallStrings.de,
    ...itemReportStrings.de,
    ...consoleOperationsStrings.de,
    ...consoleOperationsCacheStrings.de,
    ...consoleOperationsOpsStrings.de,
    ...consoleOperationsJobsStrings.de,
  },
  es: {
    ...libraryHealthStrings.es,
    ...audiobookHealthStrings.es,
    ...consoleFoldsStrings.es,
    ...playbackStallStrings.es,
    ...itemReportStrings.es,
    ...consoleOperationsStrings.es,
    ...consoleOperationsCacheStrings.es,
    ...consoleOperationsOpsStrings.es,
    ...consoleOperationsJobsStrings.es,
  },
  pt: {
    ...libraryHealthStrings.pt,
    ...audiobookHealthStrings.pt,
    ...consoleFoldsStrings.pt,
    ...playbackStallStrings.pt,
    ...itemReportStrings.pt,
    ...consoleOperationsStrings.pt,
    ...consoleOperationsCacheStrings.pt,
    ...consoleOperationsOpsStrings.pt,
    ...consoleOperationsJobsStrings.pt,
  },
} as const;

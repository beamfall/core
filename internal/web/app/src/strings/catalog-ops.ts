// Backup and Console string shards, grouped so catalog.ts stays within the registry
// source size limit (strings.sources.test.ts). Spread once per locale in catalog.ts.
import { backupDrillStrings } from "./backup-drill";
import { backupKeyStrings } from "./backup-key";
import { backupOpsStrings } from "./backup-ops";
import { backupRetentionStrings } from "./backup-retention";
import { backupRetentionExportStrings } from "./backup-retention-export";
import { backupRetentionHistoryStrings } from "./backup-retention-history";
import { consoleAccessStrings } from "./console-access";
import { consoleAccessLockStrings } from "./console-access-lock";
import { consoleMonitorStrings } from "./console-monitor";
import { consoleOverviewAttentionStrings } from "./console-overview-attention";

export const opsStrings = {
  en: {
    ...consoleAccessStrings.en,
    ...consoleAccessLockStrings.en,
    ...consoleMonitorStrings.en,
    ...consoleOverviewAttentionStrings.en,
    ...backupRetentionStrings.en,
    ...backupRetentionHistoryStrings.en,
    ...backupRetentionExportStrings.en,
    ...backupKeyStrings.en,
    ...backupOpsStrings.en,
    ...backupDrillStrings.en,
  },
  fr: {
    ...consoleAccessStrings.fr,
    ...consoleAccessLockStrings.fr,
    ...consoleMonitorStrings.fr,
    ...consoleOverviewAttentionStrings.fr,
    ...backupRetentionStrings.fr,
    ...backupRetentionHistoryStrings.fr,
    ...backupRetentionExportStrings.fr,
    ...backupKeyStrings.fr,
    ...backupOpsStrings.fr,
    ...backupDrillStrings.fr,
  },
  de: {
    ...consoleAccessStrings.de,
    ...consoleAccessLockStrings.de,
    ...consoleMonitorStrings.de,
    ...consoleOverviewAttentionStrings.de,
    ...backupRetentionStrings.de,
    ...backupRetentionHistoryStrings.de,
    ...backupRetentionExportStrings.de,
    ...backupKeyStrings.de,
    ...backupOpsStrings.de,
    ...backupDrillStrings.de,
  },
  es: {
    ...consoleAccessStrings.es,
    ...consoleAccessLockStrings.es,
    ...consoleMonitorStrings.es,
    ...consoleOverviewAttentionStrings.es,
    ...backupRetentionStrings.es,
    ...backupRetentionHistoryStrings.es,
    ...backupRetentionExportStrings.es,
    ...backupKeyStrings.es,
    ...backupOpsStrings.es,
    ...backupDrillStrings.es,
  },
  pt: {
    ...consoleAccessStrings.pt,
    ...consoleAccessLockStrings.pt,
    ...consoleMonitorStrings.pt,
    ...consoleOverviewAttentionStrings.pt,
    ...backupRetentionStrings.pt,
    ...backupRetentionHistoryStrings.pt,
    ...backupRetentionExportStrings.pt,
    ...backupKeyStrings.pt,
    ...backupOpsStrings.pt,
    ...backupDrillStrings.pt,
  },
} as const;

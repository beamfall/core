import {
  Activity,
  ChevronRight,
  FolderPlus,
  KeyRound,
  type LucideIcon,
  RefreshCw,
  SearchCheck,
  Users,
} from "lucide-react";
import type { ReactNode } from "react";
import { Link } from "react-router";
import { RescanAllButton, useAnyRescanActive } from "@/components/beamfall/LibraryRescan";
import { StatusChip } from "@/components/beamfall/workbench";
import {
  fetchConsoleConfig,
  fetchLibraries,
  fetchLibraryHealth,
  fetchUnmatchedQueue,
  fetchWatcherStatus,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { groupProviderKeys, keyNeededForLibraries, libraryPluginIDs } from "@/lib/providerKeys";
import { unmatchedTotal } from "./lib/overviewAttention";
import { Section } from "./Section";
import { useAsync } from "./useAsync";

// Console home task list (CORE-1131): the owner's common jobs as rows with
// live status. Each status line is best-effort; a failed read just leaves the
// row without one.

function TaskText({ title, lead }: { title: string; lead: string }) {
  return (
    <span className="console-task-text">
      <span className="console-task-title">{title}</span>
      <span className="console-task-lead">{lead}</span>
    </span>
  );
}

function TaskLink({
  to,
  icon: Icon,
  title,
  lead,
  status,
}: {
  to: string;
  icon: LucideIcon;
  title: string;
  lead: string;
  status?: ReactNode;
}) {
  return (
    <Link to={to} className="console-task">
      <Icon className="console-task-icon" aria-hidden />
      <TaskText title={title} lead={lead} />
      <span className="console-task-end">
        {status}
        <ChevronRight className="size-4" aria-hidden />
      </span>
    </Link>
  );
}

export function OwnerTasks() {
  const t = useT();
  const scanning = useAnyRescanActive();
  const libraries = useAsync(fetchLibraries);
  const unmatched = useAsync(fetchUnmatchedQueue);
  const health = useAsync(fetchLibraryHealth);
  const config = useAsync(fetchConsoleConfig);
  const watchers = useAsync(fetchWatcherStatus);
  const allWatched =
    (watchers.data ?? []).length > 0 &&
    (watchers.data ?? []).every((watcher) => watcher.state === "watching");

  // Keys count only for plugins some Library uses: an unused plugin's key is
  // not a setup step (CORE-2311). Unknown until the Library read answers or
  // fails, so a slow answer never opens this section for a key nobody needs.
  const pluginIDs = libraryPluginIDs(libraries.data);
  const neededKeys =
    config.data && (libraries.data || libraries.failed)
      ? config.data.plugins
          .filter((plugin) => plugin.active)
          .flatMap((plugin) => groupProviderKeys(plugin.scrapers ?? []))
          .filter((key) => keyNeededForLibraries(key, pluginIDs)).length
      : null;
  // The unmatched queue read is capped, so the count comes from Library health
  // when that answers (CORE-2310); the queue length is the fallback.
  const unmatchedCount = unmatchedTotal(health.data) ?? unmatched.data?.length ?? null;

  return (
    <Section
      heading="ownerTasksHeading"
      lead="ownerTasksLead"
      collapsible
      defaultOpen={(neededKeys ?? 0) > 0 || scanning}
    >
      <div className="console-task-list">
        <div className="console-task">
          <RefreshCw className="console-task-icon" aria-hidden />
          <TaskText
            title={t("taskRescan")}
            lead={allWatched ? t("autoScanAll") : t("taskRescanLead")}
          />
          <span className="console-task-end">
            {scanning ? (
              <StatusChip tone="cyan">{t("rescanScanning")}</StatusChip>
            ) : (
              libraries.data && (
                <span className="hidden text-[12.5px] sm:inline">
                  {t("taskRescanCount", { count: libraries.data.length })}
                </span>
              )
            )}
            <RescanAllButton libraries={libraries.data ?? []} variant="outline" />
          </span>
        </div>
        <TaskLink
          to="/console/libraries"
          icon={FolderPlus}
          title={t("taskAddLibrary")}
          lead={t("taskAddLibraryLead")}
        />
        <TaskLink
          to="/manage/unmatched"
          icon={SearchCheck}
          title={t("fixUnmatched")}
          lead={t("taskUnmatchedLead")}
          status={
            unmatchedCount !== null && (
              <StatusChip tone={unmatchedCount > 0 ? "amber" : "green"}>
                {t("taskUnmatchedCount", { count: unmatchedCount })}
              </StatusChip>
            )
          }
        />
        <TaskLink
          to="/console/plugins"
          icon={KeyRound}
          title={t("taskProviderKeys")}
          lead={t("taskProviderKeysLead")}
          status={
            neededKeys !== null && (
              <StatusChip tone={neededKeys > 0 ? "amber" : "green"}>
                {neededKeys > 0
                  ? t("taskProviderKeysNeeded", { count: neededKeys })
                  : t("taskProviderKeysOk")}
              </StatusChip>
            )
          }
        />
        <TaskLink
          to="/console/access"
          icon={Users}
          title={t("taskPeople")}
          lead={t("taskPeopleLead")}
        />
        <TaskLink
          to="/console/operations"
          icon={Activity}
          title={t("taskActivity")}
          lead={t("taskActivityLead")}
          status={scanning ? <StatusChip tone="cyan">{t("rescanScanning")}</StatusChip> : undefined}
        />
      </div>
    </Section>
  );
}

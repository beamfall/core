import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { DEFAULT_LATEST_N, isRateLimited } from "@/areas/viewer/lib/feeds";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  HelpTip,
  ManageSection,
  ManageTable,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import { Button, buttonVariants } from "@/components/ui/button";
import { TableBody, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import {
  fetchFeedSettings,
  fetchSubscriptions,
  refreshAllSubscriptions,
  refreshSubscription,
  removeSubscription,
  setSubscriptionDownloadPolicy,
  setSubscriptionRetention,
} from "@/lib/graphql";
import type { FeedSettingsInfo, SubscriptionInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { AddFeedDialog } from "./AddFeedDialog";
import type { FeedEdit } from "./EditFeedDialog";
import { FeedSubscriptionRow, type RefreshOutcome } from "./FeedSubscriptionRow";
import { SeedFolderSection } from "./SeedFolderSection";

const COLUMNS = 11;

// Feeds (ADR-0030, CORE-2962): every feed in every Library in one table, with
// each feed's downloads, retention, size and health. The household feed settings
// are read here only for what a new feed starts with. Feed URLs can carry private-feed credentials, so error text is
// always a fixed client string and the URL is never echoed outside the row.
export function SubscriptionsPage() {
  const t = useT();
  const { manifest } = useSession();
  const libraries = useMemo(() => manifest?.libraries ?? [], [manifest]);
  const libraryKey = libraries.map((lib) => lib.id).join(",");

  const [subscriptions, setSubscriptions] = useState<SubscriptionInfo[]>([]);
  const [settings, setSettings] = useState<FeedSettingsInfo | null>(null);
  const [loading, setLoading] = useState(libraries.length > 0);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const [settingsFailed, setSettingsFailed] = useState(false);
  const [settingsAttempt, setSettingsAttempt] = useState(0);
  const [notice, setNotice] = useState("");
  const [adding, setAdding] = useState(false);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [now, setNow] = useState(() => new Date());
  const loadGeneration = useRef(0);

  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    setLoadFailed(false);
    setError("");
    if (libraries.length === 0) {
      setSubscriptions([]);
      setLoading(false);
      return;
    }
    try {
      const lists = await Promise.all(libraries.map((lib) => fetchSubscriptions(lib.id)));
      if (loadGeneration.current !== generation) return;
      setSubscriptions(
        lists.flatMap((list, i) => list.map((sub) => ({ ...sub, libraryID: libraries[i].id }))),
      );
      setNow(new Date());
    } catch {
      if (loadGeneration.current === generation) setLoadFailed(true);
    } finally {
      if (loadGeneration.current === generation) setLoading(false);
    }
  }, [libraryKey, t]);

  useEffect(() => {
    void load();
    return () => {
      loadGeneration.current += 1;
    };
  }, [load]);

  useEffect(() => {
    let live = true;
    setSettingsFailed(false);
    fetchFeedSettings()
      .then((next) => live && setSettings(next))
      .catch(() => live && setSettingsFailed(true));
    return () => {
      live = false;
    };
  }, [settingsAttempt]);

  const libraryTitle = (id: string | undefined) =>
    libraries.find((lib) => lib.id === id)?.title ?? "";

  const onRefresh = async (sub: SubscriptionInfo): Promise<RefreshOutcome> => {
    try {
      await refreshSubscription(sub.id);
      return "queued";
    } catch (err) {
      return isRateLimited(err) ? "rate-limited" : "failed";
    }
  };

  const onRefreshAll = async () => {
    setNotice("");
    setError("");
    setRefreshingAll(true);
    try {
      const count = await refreshAllSubscriptions();
      setNotice(t("feedsManageRefreshAllDone", { count }));
    } catch {
      setError(t("feedsManageRefreshAllFailed"));
    } finally {
      setRefreshingAll(false);
    }
  };

  const onSave = async (sub: SubscriptionInfo, edit: FeedEdit): Promise<boolean> => {
    const policyChanged =
      edit.downloadPolicy !== (sub.downloadPolicy || "latest") ||
      (edit.downloadPolicy === "latest" &&
        edit.latestN !== (sub.downloadLatestN || DEFAULT_LATEST_N));
    const retentionChanged =
      edit.retentionKind !== (sub.retentionKind || "keep-all") ||
      (edit.retentionKind === "keep-last-n" && edit.retentionN !== sub.retentionN);
    try {
      if (policyChanged) {
        await setSubscriptionDownloadPolicy(sub.id, edit.downloadPolicy, {
          latestN: edit.downloadPolicy === "latest" ? edit.latestN : undefined,
          confirmEverything: edit.confirmEverything || undefined,
        });
      }
      if (retentionChanged) {
        await setSubscriptionRetention(sub.id, edit.retentionKind, edit.retentionN);
      }
    } catch {
      return false;
    }
    if (policyChanged || retentionChanged) await load();
    return true;
  };

  const onRemove = async (sub: SubscriptionInfo) => {
    setError("");
    try {
      await removeSubscription(sub.id);
      await load();
    } catch {
      setError(t("couldNotRemoveSubscription"));
    }
  };

  const onExport = async () => {
    setError("");
    setExporting(true);
    try {
      const response = await fetch("/api/subscriptions/export.opml", {
        credentials: "same-origin",
      });
      if (!response.ok) {
        setError(
          t(
            response.status === 401
              ? "subscriptionsExportSessionExpired"
              : "subscriptionsExportFailed",
          ),
        );
        return;
      }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement("a");
      link.href = url;
      link.download = "subscriptions.opml";
      try {
        link.click();
      } finally {
        URL.revokeObjectURL(url);
      }
    } catch {
      setError(t("subscriptionsExportFailed"));
    } finally {
      setExporting(false);
    }
  };

  const hasFeeds = subscriptions.length > 0;

  return (
    <div className="space-y-4">
      <ManageSection
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              data-setting="manage.subscriptions.add"
              disabled={libraries.length === 0}
              onClick={() => setAdding(true)}
            >
              {t("feedsManageAdd")}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={refreshingAll || !hasFeeds}
              onClick={() => void onRefreshAll()}
            >
              {refreshingAll ? t("feedsRefreshing") : t("feedsManageRefreshAll")}
            </Button>
            {!isBeamfallAppStoreHost() && (
              <Link to="/console/migrate" className={buttonVariants({ variant: "outline" })}>
                {t("feedsManageImport")}
              </Link>
            )}
            <Button
              type="button"
              variant="outline"
              onClick={() => void onExport()}
              disabled={exporting}
            >
              {t("exportSubscriptionsOpml")}
            </Button>
          </div>
        }
      >
        <div data-setting="manage.subscriptions.list">
          {libraries.length === 0 ? (
            <EmptyLine message={t("manageNoLibraries")} />
          ) : !loading && !hasFeeds ? (
            <EmptyLine message={t("feedsManageEmpty")} />
          ) : (
            <ManageTable>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("feedsManageColFeed")}</TableHead>
                  <TableHead>{t("feedsManageColLibrary")}</TableHead>
                  <TableHead>{t("feedsManageColFollowers")}</TableHead>
                  <TableHead>{t("feedsManageColEntries")}</TableHead>
                  <TableHead>{t("feedsManageColSize")}</TableHead>
                  <TableHead>{t("feedsPolicyLabel")}</TableHead>
                  <TableHead>
                    <span className="bf-label-with-tip">
                      {t("feedsManageColRetention")}
                      <HelpTip
                        label={t("manageSubKeepDownloads")}
                        text="manageSubKeepDownloadsHelp"
                      />
                    </span>
                  </TableHead>
                  <TableHead>{t("feedsManageColLastChecked")}</TableHead>
                  <TableHead>{t("feedsManageColNextCheck")}</TableHead>
                  <TableHead>{t("feedsManageColStatus")}</TableHead>
                  <TableHead className="text-right">
                    <span className="sr-only">{t("feedsManageColActions")}</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading ? (
                  <TableSkeletonRows columns={COLUMNS} />
                ) : (
                  subscriptions.map((sub) => (
                    <FeedSubscriptionRow
                      key={sub.id}
                      subscription={sub}
                      libraryTitle={libraryTitle(sub.libraryID)}
                      now={now}
                      onRefresh={onRefresh}
                      onSave={onSave}
                      onRemove={onRemove}
                    />
                  ))
                )}
              </TableBody>
            </ManageTable>
          )}
        </div>
        {notice && (
          <p role="status" className="text-sm text-muted-foreground">
            {notice}
          </p>
        )}
        {loadFailed && (
          <ErrorState message="subscriptionsUnavailable" onRetry={() => void load()} />
        )}
        {settingsFailed && (
          <ErrorState
            message="feedsManageSettingsLoadFailed"
            onRetry={() => setSettingsAttempt((n) => n + 1)}
          />
        )}
        <ErrorLine message={error} />
      </ManageSection>

      {libraries.length > 0 && (
        <SeedFolderSection key={libraryKey} libraries={libraries} onAccepted={() => void load()} />
      )}

      {adding && (
        <AddFeedDialog
          libraries={libraries}
          defaultPolicy={settings?.defaultDownloadPolicy ?? "latest"}
          defaultLatestN={settings?.defaultLatestN ?? DEFAULT_LATEST_N}
          onClose={() => setAdding(false)}
          onAdded={() => load()}
        />
      )}
    </div>
  );
}

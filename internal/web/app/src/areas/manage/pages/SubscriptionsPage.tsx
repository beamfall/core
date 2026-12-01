import { useCallback, useEffect, useRef, useState } from "react";
import {
  EmptyLine,
  ErrorLine,
  HelpTip,
  ManageField,
  ManageInlineForm,
  ManageSection,
  ManageTable,
  PathPickerField,
  PresetSelect,
  StatusBadge,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  addSubscription,
  fetchSubscriptions,
  refreshAllSubscriptions,
  refreshSubscription,
  removeSubscription,
  setSubscriptionDownloadPolicy,
  setSubscriptionRetention,
} from "@/lib/graphql";
import type { SubscriptionInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { SubscriptionsSettingsSection } from "./SubscriptionsSettingsSection";

const RETENTION_KINDS = [
  { value: "keep-all", key: "retentionKeepAll" as const },
  { value: "keep-last-n", key: "manageSubKeepNewest" as const },
  { value: "delete-after-played", key: "retentionDeleteAfterPlayed" as const },
];

const DOWNLOAD_POLICIES = [
  { value: "latest", key: "feedsPolicyLatest" as const },
  { value: "new-only", key: "feedsPolicyNewOnly" as const },
  { value: "everything", key: "feedsPolicyEverything" as const },
  { value: "stream-only", key: "feedsPolicyStreamOnly" as const },
];

// How many downloads "Keep only the newest" keeps (CORE-2445): a few named
// counts instead of a free number, 10 when nothing is saved yet. The server
// needs at least 1.
const KEEP_COUNT_PRESETS = [1, 3, 5, 10, 25, 50].map((n) => ({ value: n, label: String(n) }));
const LATEST_N_PRESETS = [1, 3, 5, 10, 25].map((n) => ({ value: n, label: String(n) }));
const DEFAULT_KEEP_COUNT = 10;
const DEFAULT_LATEST_N = 3;

const ERROR_CLASS_KEYS: Record<string, StringKey> = {
  dns: "feedsErrorDNS",
  tls: "feedsErrorTLS",
  "http-4xx": "feedsErrorHTTP4xx",
  "http-5xx": "feedsErrorHTTP5xx",
  parse: "feedsErrorParse",
  "ssrf-blocked": "feedsErrorSSRF",
  auth: "feedsErrorAuth",
  network: "feedsErrorNetwork",
};

function formatBytes(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return unit === 0 ? `${Math.round(value)} ${units[unit]}` : `${value.toFixed(1)} ${units[unit]}`;
}

function formatShortDate(iso: string | null | undefined, fallback: string): string {
  if (!iso) return fallback;
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return fallback;
  return parsed.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function formatDateTime(iso: string | null | undefined, fallback: string): string {
  if (!iso) return fallback;
  const parsed = new Date(iso);
  if (Number.isNaN(parsed.getTime())) return fallback;
  return parsed.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

// Subscriptions (ADR-0030, ADR-0238, CORE-2962 W7): Library-level feed
// Subscriptions with operational columns, health status, Refresh all,
// household defaults, viewer-follow toggle, write-only directory credentials,
// and auto-derived download folder with optional override. Feed URLs can carry
// private-feed credentials, so error text is always a fixed client string.
export function SubscriptionsPage() {
  const t = useT();
  const { manifest } = useSession();
  const libraries = manifest?.libraries ?? [];

  const [libraryID, setLibraryID] = useState("");
  const [subscriptions, setSubscriptions] = useState<SubscriptionInfo[]>([]);
  const [loading, setLoading] = useState(libraries.length > 0);
  const [adding, setAdding] = useState(false);
  const [refreshingAll, setRefreshingAll] = useState(false);
  const [refreshAllStatus, setRefreshAllStatus] = useState("");
  const [error, setError] = useState("");
  const [addError, setAddError] = useState("");
  const [exportError, setExportError] = useState("");
  const [exporting, setExporting] = useState(false);
  const [feedURL, setFeedURL] = useState("");
  const [overrideRoot, setOverrideRoot] = useState(false);
  const [root, setRoot] = useState("");
  const [authHeader, setAuthHeader] = useState("");
  const loadGeneration = useRef(0);
  const libraryIDRef = useRef(libraryID);
  libraryIDRef.current = libraryID;

  // Default the picker to the first Library once the manifest arrives.
  useEffect(() => {
    if (!libraryID && libraries.length > 0) setLibraryID(libraries[0].id);
  }, [libraries, libraryID]);

  const load = useCallback(
    async (id: string) => {
      const generation = ++loadGeneration.current;
      setError("");
      if (!id) {
        setSubscriptions([]);
        setLoading(false);
        return;
      }
      setLoading(true);
      try {
        const next = await fetchSubscriptions(id);
        if (loadGeneration.current === generation) setSubscriptions(next);
      } catch {
        if (loadGeneration.current === generation) setError(t("subscriptionsUnavailable"));
      } finally {
        if (loadGeneration.current === generation) setLoading(false);
      }
    },
    [t],
  );

  useEffect(() => {
    void load(libraryID);
    return () => {
      loadGeneration.current += 1;
    };
  }, [libraryID, load]);

  const refreshMutationLibrary = useCallback(
    async (mutationLibraryID: string) => {
      if (libraryIDRef.current !== mutationLibraryID) return false;
      await load(mutationLibraryID);
      return true;
    },
    [load],
  );

  const onAdd = async () => {
    setAddError("");
    const trimmedFeed = feedURL.trim();
    const mutationLibraryID = libraryID;
    if (!mutationLibraryID || !trimmedFeed) {
      setAddError(t("pickLibraryFeedRoot"));
      return;
    }
    setAdding(true);
    try {
      await addSubscription({
        libraryID: mutationLibraryID,
        feedURL: trimmedFeed,
        root: overrideRoot ? root.trim() || null : null,
        authHeader: authHeader.trim() || null,
      });
      if (libraryIDRef.current !== mutationLibraryID) return;
      setFeedURL("");
      setRoot("");
      setOverrideRoot(false);
      setAuthHeader("");
      await refreshMutationLibrary(mutationLibraryID);
    } catch {
      if (libraryIDRef.current === mutationLibraryID) {
        // Fixed message: the feed URL may carry credentials.
        setAddError(t("couldNotAddSubscription"));
      }
    } finally {
      setAdding(false);
    }
  };

  const onRefreshAll = async () => {
    const mutationLibraryID = libraryID;
    setError("");
    setRefreshAllStatus("");
    setRefreshingAll(true);
    try {
      const result = await refreshAllSubscriptions();
      setRefreshAllStatus(t("manageSubRefreshAllResult", { count: result.refreshed }));
      await refreshMutationLibrary(mutationLibraryID);
    } catch {
      setError(t("manageSubRefreshAllFailed"));
    } finally {
      setRefreshingAll(false);
    }
  };

  const onRefreshOne = async (sub: SubscriptionInfo): Promise<boolean> => {
    const mutationLibraryID = libraryID;
    setError("");
    try {
      await refreshSubscription(sub.id);
      await refreshMutationLibrary(mutationLibraryID);
      return true;
    } catch (err) {
      if (libraryIDRef.current === mutationLibraryID) {
        const msg = err instanceof Error ? err.message : "";
        setError(
          msg.toLowerCase().includes("recently")
            ? t("feedsRefreshRateLimited")
            : t("feedsRefreshFailed"),
        );
      }
      return false;
    }
  };

  const onSavePolicy = async (
    sub: SubscriptionInfo,
    policy: string,
    latestN: number,
    confirmEverything: boolean,
  ): Promise<boolean> => {
    const mutationLibraryID = libraryID;
    setError("");
    try {
      await setSubscriptionDownloadPolicy(sub.id, policy, {
        latestN: policy === "latest" ? latestN : undefined,
        confirmEverything: policy === "everything" ? confirmEverything : undefined,
      });
      await refreshMutationLibrary(mutationLibraryID);
      return true;
    } catch {
      if (libraryIDRef.current === mutationLibraryID) {
        setError(t("feedsPolicyFailed"));
      }
      return false;
    }
  };

  const onSaveRetention = async (
    sub: SubscriptionInfo,
    kind: string,
    n: number | null,
  ): Promise<boolean> => {
    const mutationLibraryID = libraryID;
    setError("");
    try {
      await setSubscriptionRetention(sub.id, kind, kind === "keep-last-n" ? n : null);
      await refreshMutationLibrary(mutationLibraryID);
      return true;
    } catch {
      if (libraryIDRef.current === mutationLibraryID) {
        setError(t("couldNotUpdateRetention"));
      }
      return false;
    }
  };

  const onRemove = async (sub: SubscriptionInfo) => {
    const mutationLibraryID = libraryID;
    setError("");
    try {
      await removeSubscription(sub.id);
      await refreshMutationLibrary(mutationLibraryID);
    } catch {
      if (libraryIDRef.current === mutationLibraryID) setError(t("couldNotRemoveSubscription"));
    }
  };

  const onExport = async () => {
    setExportError("");
    setExporting(true);
    try {
      const response = await fetch("/api/subscriptions/export.opml", {
        credentials: "same-origin",
      });
      if (!response.ok) {
        setExportError(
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
      setExportError(t("subscriptionsExportFailed"));
    } finally {
      setExporting(false);
    }
  };

  const libraryTitleById = new Map(libraries.map((lib) => [lib.id, lib.title]));

  return (
    <div className="space-y-4">
      <ManageSection
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Label htmlFor="subscription-library" className="sr-only">
              {t("library")}
            </Label>
            <Select value={libraryID} onValueChange={setLibraryID}>
              <SelectTrigger id="subscription-library" className="w-56">
                <SelectValue placeholder={t("library")} />
              </SelectTrigger>
              <SelectContent>
                {libraries.map((lib) => (
                  <SelectItem key={lib.id} value={lib.id}>
                    {lib.title}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              type="button"
              variant="outline"
              onClick={() => void onRefreshAll()}
              disabled={refreshingAll || libraries.length === 0}
            >
              {refreshingAll ? t("feedsRefreshing") : t("manageSubRefreshAll")}
            </Button>
            <Button type="button" variant="outline" onClick={onExport} disabled={exporting}>
              {t("exportSubscriptionsOpml")}
            </Button>
          </div>
        }
      >
        {refreshAllStatus && (
          <p role="status" className="mb-2 text-xs text-muted-foreground">
            {refreshAllStatus}
          </p>
        )}
        <div data-setting="manage.subscriptions.list" className="overflow-x-auto">
          {libraries.length === 0 ? (
            <EmptyLine message={t("manageNoLibraries")} />
          ) : !loading && subscriptions.length === 0 ? (
            <EmptyLine message={t("noSubscriptions")} />
          ) : (
            <ManageTable>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("title")}</TableHead>
                  <TableHead>{t("library")}</TableHead>
                  <TableHead>{t("manageSubColFollowers")}</TableHead>
                  <TableHead>{t("manageSubColEntries")}</TableHead>
                  <TableHead>{t("manageSubColSize")}</TableHead>
                  <TableHead>{t("manageSubColPolicy")}</TableHead>
                  <TableHead>
                    <span className="bf-label-with-tip">
                      {t("manageSubKeepDownloads")}
                      <HelpTip
                        label={t("manageSubKeepDownloads")}
                        text="manageSubKeepDownloadsHelp"
                      />
                    </span>
                  </TableHead>
                  <TableHead>{t("manageSubColLastChecked")}</TableHead>
                  <TableHead>{t("manageSubColNextCheck")}</TableHead>
                  <TableHead>{t("manageSubColStatus")}</TableHead>
                  <TableHead className="text-right">{t("manageSubColActions")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading ? (
                  <TableSkeletonRows columns={11} />
                ) : (
                  subscriptions.map((sub) => (
                    <SubscriptionRow
                      key={sub.id}
                      subscription={sub}
                      libraryTitle={
                        libraryTitleById.get(sub.libraryID || libraryID) ??
                        sub.libraryID ??
                        libraryID
                      }
                      onRefresh={onRefreshOne}
                      onSavePolicy={onSavePolicy}
                      onSaveRetention={onSaveRetention}
                      onRemove={onRemove}
                    />
                  ))
                )}
              </TableBody>
            </ManageTable>
          )}
        </div>
        <ErrorLine message={error} />
        <ErrorLine message={exportError} />
      </ManageSection>

      <ManageSection title={t("addSubscription")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void onAdd();
          }}
        >
          <div className="space-y-3">
            <ManageInlineForm>
              <ManageField id="subscription-feed" label={t("feedURL")}>
                <Input
                  id="subscription-feed"
                  value={feedURL}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => setFeedURL(e.target.value)}
                  className="w-72"
                />
              </ManageField>
              <ManageField
                id="subscription-auth"
                label={t("authorizationHeader")}
                tip="manageSubAuthHeaderHelp"
                setting="manage.subscriptions.authorizationHeader"
              >
                <Input
                  id="subscription-auth"
                  type="password"
                  value={authHeader}
                  autoComplete="off"
                  onChange={(e) => setAuthHeader(e.target.value)}
                />
              </ManageField>
              <Button type="submit" disabled={adding || libraries.length === 0}>
                {adding ? t("loading") : t("addSubscription")}
              </Button>
            </ManageInlineForm>

            <div className="space-y-2" data-setting="manage.subscriptions.downloadFolder">
              <div className="flex flex-wrap items-center gap-3">
                <span className="text-xs text-muted-foreground">{t("manageSubAutoRootHint")}</span>
                <label className="inline-flex items-center gap-2 text-xs font-medium">
                  <Checkbox
                    id="subscription-override-root"
                    checked={overrideRoot}
                    onCheckedChange={(checked) => setOverrideRoot(checked === true)}
                  />
                  <span>{t("manageSubOverrideFolder")}</span>
                </label>
              </div>
              {overrideRoot && (
                <PathPickerField
                  id="subscription-root"
                  label={t("downloadFolder")}
                  role="downloadDestination"
                  value={root}
                  onChange={setRoot}
                  suppressAppStoreDownload
                  actions={
                    <HelpTip label={t("downloadFolder")} text="manageSubDownloadFolderHelp" />
                  }
                />
              )}
            </div>
          </div>
          <ErrorLine message={addError} />
        </form>
      </ManageSection>

      <SubscriptionsSettingsSection />
    </div>
  );
}

function SubscriptionStatusBadge({ subscription }: { subscription: SubscriptionInfo }) {
  const t = useT();
  const status = subscription.healthStatus || "ok";
  // Amber is strictly reserved for failing (failing / warning) or moved feeds (CORE-2962).
  if (status === "failing" || status === "warning") {
    const causeKey =
      (subscription.lastErrorClass && ERROR_CLASS_KEYS[subscription.lastErrorClass]) ||
      "feedsErrorUnknown";
    const cause = t(causeKey);
    const label = subscription.failingSince
      ? t("manageSubStatusFailingSince", {
          date: formatShortDate(subscription.failingSince, ""),
          cause,
        })
      : t("manageSubStatusFailing", { cause });
    return <StatusBadge state="amber">{label}</StatusBadge>;
  }
  if (status === "retired") {
    return <StatusBadge state="neutral">{t("manageSubStatusRetired")}</StatusBadge>;
  }
  if (subscription.movedAt) {
    return <StatusBadge state="amber">{t("manageSubStatusMoved")}</StatusBadge>;
  }
  return <StatusBadge state="neutral">{t("manageSubStatusOK")}</StatusBadge>;
}

function SubscriptionRow({
  subscription,
  libraryTitle,
  onRefresh,
  onSavePolicy,
  onSaveRetention,
  onRemove,
}: {
  subscription: SubscriptionInfo;
  libraryTitle: string;
  onRefresh: (sub: SubscriptionInfo) => Promise<boolean>;
  onSavePolicy: (
    sub: SubscriptionInfo,
    policy: string,
    latestN: number,
    confirmEverything: boolean,
  ) => Promise<boolean>;
  onSaveRetention: (sub: SubscriptionInfo, kind: string, n: number | null) => Promise<boolean>;
  onRemove: (sub: SubscriptionInfo) => Promise<void>;
}) {
  const t = useT();
  const savedKind = subscription.retentionKind || "keep-all";
  const savedN = subscription.retentionN ?? DEFAULT_KEEP_COUNT;
  const savedPolicy = subscription.downloadPolicy || "latest";
  const savedLatestN = subscription.downloadLatestN || DEFAULT_LATEST_N;

  const [kind, setKind] = useState(savedKind);
  const [n, setN] = useState(savedN);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);

  const [editingPolicy, setEditingPolicy] = useState(false);
  const [policy, setPolicy] = useState(savedPolicy);
  const [latestN, setLatestN] = useState(savedLatestN);
  const [savingPolicy, setSavingPolicy] = useState(false);
  const [confirmEverythingOpen, setConfirmEverythingOpen] = useState(false);

  const [refreshing, setRefreshing] = useState(false);
  const [removing, setRemoving] = useState(false);

  useEffect(() => {
    setKind(savedKind);
    setN(savedN);
  }, [savedKind, savedN]);

  useEffect(() => {
    setPolicy(savedPolicy);
    setLatestN(savedLatestN);
  }, [savedPolicy, savedLatestN]);

  const dirty = kind !== savedKind || (kind === "keep-last-n" && n !== savedN);
  const policyDirty = policy !== savedPolicy || (policy === "latest" && latestN !== savedLatestN);

  const handleSave = async () => {
    setSaving(true);
    setSaved(false);
    try {
      const ok = await onSaveRetention(subscription, kind, n);
      if (ok) setSaved(true);
    } finally {
      setSaving(false);
    }
  };

  const handleSavePolicy = async (confirmEverything: boolean) => {
    if (policy === "everything" && !confirmEverything) {
      setConfirmEverythingOpen(true);
      return;
    }
    setSavingPolicy(true);
    try {
      const ok = await onSavePolicy(subscription, policy, latestN, confirmEverything);
      if (ok) {
        setEditingPolicy(false);
        setConfirmEverythingOpen(false);
      }
    } finally {
      setSavingPolicy(false);
    }
  };

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await onRefresh(subscription);
    } finally {
      setRefreshing(false);
    }
  };

  const handleRemove = async () => {
    setRemoving(true);
    try {
      await onRemove(subscription);
    } finally {
      setRemoving(false);
    }
  };

  const policySummary =
    savedPolicy === "latest"
      ? t("feedsPolicyLatest", { count: savedLatestN })
      : t(DOWNLOAD_POLICIES.find((p) => p.value === savedPolicy)?.key ?? "feedsPolicyNewOnly");

  return (
    <TableRow>
      <TableCell>
        <div className="flex items-center gap-2">
          <span className="manage-cell-primary">{subscription.title || subscription.feedURL}</span>
          {subscription.hasAuth && (
            <StatusBadge state="neutral">{t("manageSubPrivateBadge")}</StatusBadge>
          )}
        </div>
        {subscription.title && (
          <div className="break-all font-mono text-xs text-muted-foreground">
            {subscription.feedURL}
          </div>
        )}
        {subscription.root && (
          <div className="break-all font-mono text-xs text-muted-foreground">
            {subscription.root}
          </div>
        )}
      </TableCell>
      <TableCell className="whitespace-nowrap text-sm">{libraryTitle}</TableCell>
      <TableCell className="tabular-nums text-sm">{subscription.followerCount ?? 0}</TableCell>
      <TableCell className="whitespace-nowrap tabular-nums text-sm">
        {subscription.downloadedCount ?? 0} / {subscription.entryCount ?? 0}
      </TableCell>
      <TableCell className="whitespace-nowrap tabular-nums text-sm">
        {formatBytes(subscription.catalogBytes)}
      </TableCell>
      <TableCell>
        {editingPolicy ? (
          <div className="flex items-center gap-2">
            <Select value={policy} onValueChange={setPolicy}>
              <SelectTrigger
                size="sm"
                className="w-40"
                aria-label={t("feedsPolicyFor", {
                  title: subscription.title || subscription.feedURL,
                })}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {DOWNLOAD_POLICIES.map((p) => (
                  <SelectItem key={p.value} value={p.value}>
                    {p.value === "latest" ? t("feedsPolicyLatest", { count: latestN }) : t(p.key)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {policy === "latest" && (
              <PresetSelect
                value={latestN}
                presets={LATEST_N_PRESETS}
                onChange={setLatestN}
                aria-label={t("manageSubDefaultLatestN")}
                className="min-w-16"
              />
            )}
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={savingPolicy || !policyDirty}
              onClick={() => void handleSavePolicy(false)}
            >
              {savingPolicy ? t("loading") : t("save")}
            </Button>
          </div>
        ) : (
          <span className="whitespace-nowrap text-sm">{policySummary}</span>
        )}
        <AlertDialog open={confirmEverythingOpen} onOpenChange={setConfirmEverythingOpen}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{t("feedsEverythingTitle")}</AlertDialogTitle>
              <AlertDialogDescription>
                {subscription.catalogBytes
                  ? t("feedsEverythingBody", {
                      title: subscription.title || subscription.feedURL,
                      size: formatBytes(subscription.catalogBytes),
                    })
                  : t("feedsEverythingUnknownSize", {
                      title: subscription.title || subscription.feedURL,
                    })}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
              <AlertDialogAction onClick={() => void handleSavePolicy(true)}>
                {t("feedsEverythingConfirm")}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </TableCell>
      <TableCell>
        <div className="flex items-center gap-2" data-setting="manage.subscriptions.keepDownloads">
          <Select
            value={kind}
            onValueChange={(v) => {
              setKind(v);
              setSaved(false);
            }}
          >
            <SelectTrigger
              size="sm"
              className="w-48"
              title={t("manageSubKeepDownloads")}
              aria-label={t("manageSubKeepDownloads")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {RETENTION_KINDS.map((r) => (
                <SelectItem key={r.value} value={r.value}>
                  {t(r.key)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          {kind === "keep-last-n" && (
            <span data-setting="manage.subscriptions.downloadsToKeep">
              <PresetSelect
                value={n}
                presets={KEEP_COUNT_PRESETS}
                onChange={(val) => {
                  setN(val);
                  setSaved(false);
                }}
                aria-label={t("manageSubDownloadsToKeep")}
                className="min-w-20"
              />
            </span>
          )}
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={saving || !dirty}
            onClick={() => void handleSave()}
          >
            {saving ? t("loading") : t("save")}
          </Button>
          {saved && !dirty && (
            <span role="status" className="text-xs text-muted-foreground">
              {t("manageSaved")}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell className="whitespace-nowrap text-xs text-muted-foreground">
        {formatDateTime(subscription.lastPolledAt, t("manageSubNever"))}
      </TableCell>
      <TableCell className="whitespace-nowrap text-xs text-muted-foreground">
        {formatDateTime(subscription.nextPollAt, "—")}
      </TableCell>
      <TableCell className="whitespace-nowrap">
        <SubscriptionStatusBadge subscription={subscription} />
      </TableCell>
      <TableCell className="text-right">
        <div className="flex items-center justify-end gap-1.5">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={refreshing}
            onClick={() => void handleRefresh()}
            aria-label={t("feedsRefreshLabel", {
              title: subscription.title || subscription.feedURL,
            })}
          >
            {refreshing ? t("feedsRefreshing") : t("feedsRefresh")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setEditingPolicy((prev) => !prev)}
          >
            {editingPolicy ? t("manageSubDone") : t("manageSubEdit")}
          </Button>
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button type="button" variant="danger" size="sm" disabled={removing}>
                {removing ? t("loading") : t("remove")}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t("remove")}</AlertDialogTitle>
                <AlertDialogDescription>
                  {subscription.title || subscription.feedURL}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                <AlertDialogAction onClick={() => void handleRemove()}>
                  {t("remove")}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </div>
      </TableCell>
    </TableRow>
  );
}

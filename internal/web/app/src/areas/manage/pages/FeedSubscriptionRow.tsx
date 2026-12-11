import { useState } from "react";
import {
  DEFAULT_LATEST_N,
  errorClassKey,
  formatBytes,
  healthTone,
  parseWireTime,
  policyLabelKey,
} from "@/areas/viewer/lib/feeds";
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
import { TableCell, TableRow } from "@/components/ui/table";
import { formatLocalTime, formatRelativeTime } from "@/lib/activityDisplay";
import type { SubscriptionInfo } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { EditFeedDialog, type FeedEdit } from "./EditFeedDialog";

// A move stays flagged for a month, long enough for a Manager to notice it.
const MOVED_FLAG_MS = 30 * 86_400_000;

export type RefreshOutcome = "queued" | "rate-limited" | "failed";

export function FeedSubscriptionRow({
  subscription: sub,
  libraryTitle,
  now,
  onRefresh,
  onSave,
  onRemove,
}: {
  subscription: SubscriptionInfo;
  libraryTitle: string;
  now: Date;
  onRefresh: (sub: SubscriptionInfo) => Promise<RefreshOutcome>;
  onSave: (sub: SubscriptionInfo, edit: FeedEdit) => Promise<boolean>;
  onRemove: (sub: SubscriptionInfo) => Promise<void>;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const [refreshing, setRefreshing] = useState(false);
  const [refreshNote, setRefreshNote] = useState<StringKey | "">("");
  const [editing, setEditing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const title = sub.title || sub.feedURL;
  const lastPolled = parseWireTime(sub.lastPolledAt);
  const nextPoll = parseWireTime(sub.nextPollAt);
  const policy = sub.downloadPolicy || "latest";
  const latestN = sub.downloadLatestN || DEFAULT_LATEST_N;

  const handleRefresh = async () => {
    setRefreshing(true);
    setRefreshNote("");
    try {
      const outcome = await onRefresh(sub);
      setRefreshNote(
        outcome === "queued"
          ? "feedsRefreshQueued"
          : outcome === "rate-limited"
            ? "feedsRefreshRateLimited"
            : "feedsRefreshFailed",
      );
    } finally {
      setRefreshing(false);
    }
  };

  const handleRemove = async () => {
    setRemoving(true);
    try {
      await onRemove(sub);
    } finally {
      setRemoving(false);
    }
  };

  return (
    <TableRow data-feed-id={sub.id}>
      <TableCell>
        <div className="manage-cell-primary">{title}</div>
        {sub.root && (
          <div className="break-all font-mono text-xs text-muted-foreground">{sub.root}</div>
        )}
      </TableCell>
      <TableCell>{libraryTitle}</TableCell>
      <TableCell className="tabular-nums">{sub.followers ?? 0}</TableCell>
      <TableCell className="whitespace-nowrap text-sm">
        {t("feedsManageEntries", {
          downloaded: sub.downloadedCount ?? 0,
          entries: sub.entryCount ?? 0,
        })}
      </TableCell>
      <TableCell className="whitespace-nowrap tabular-nums">
        {formatBytes(sub.catalogBytes ?? 0, locale) || "—"}
      </TableCell>
      <TableCell className="whitespace-nowrap">
        {t(policyLabelKey(policy), { count: latestN })}
      </TableCell>
      <TableCell className="whitespace-nowrap">{retentionLabel(t, sub)}</TableCell>
      <TableCell className="whitespace-nowrap text-sm text-muted-foreground">
        {lastPolled ? (
          <time dateTime={sub.lastPolledAt ?? ""} title={formatLocalTime(lastPolled, locale)}>
            {formatRelativeTime(lastPolled, now, locale)}
          </time>
        ) : (
          t("feedsManageNever")
        )}
      </TableCell>
      <TableCell className="whitespace-nowrap text-sm text-muted-foreground">
        {nextPoll && !sub.retiredAt ? formatRelativeTime(nextPoll, now, locale) : "—"}
      </TableCell>
      <TableCell>
        <FeedStatus subscription={sub} now={now} />
      </TableCell>
      <TableCell className="text-right">
        <div className="flex items-center justify-end gap-1">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={refreshing || Boolean(sub.retiredAt)}
            aria-label={t("feedsRefreshLabel", { title })}
            onClick={() => void handleRefresh()}
          >
            {refreshing ? t("feedsRefreshing") : t("feedsRefresh")}
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-label={t("feedsManageEditLabel", { title })}
            onClick={() => setEditing(true)}
          >
            {t("feedsManageEdit")}
          </Button>
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button
                type="button"
                variant="danger"
                size="sm"
                disabled={removing}
                aria-label={t("feedsManageRemoveLabel", { title })}
              >
                {removing ? t("loading") : t("remove")}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t("feedsManageRemoveTitle", { title })}</AlertDialogTitle>
                <AlertDialogDescription>{t("feedsManageRemoveBody")}</AlertDialogDescription>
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
        {refreshNote && (
          <div role="status" className="text-xs text-muted-foreground">
            {t(refreshNote)}
          </div>
        )}
        {editing && (
          <EditFeedDialog
            subscription={sub}
            onClose={() => setEditing(false)}
            onSave={(edit) => onSave(sub, edit)}
          />
        )}
      </TableCell>
    </TableRow>
  );
}

function retentionLabel(t: ReturnType<typeof useT>, sub: SubscriptionInfo): string {
  switch (sub.retentionKind) {
    case "keep-last-n":
      return t("feedsManageKeepNewest", { count: sub.retentionN ?? 0 });
    case "delete-after-played":
      return t("retentionDeleteAfterPlayed");
    default:
      return t("retentionKeepAll");
  }
}

/** Quiet when healthy; amber with the cause while failing; muted once retired. */
function FeedStatus({ subscription: sub, now }: { subscription: SubscriptionInfo; now: Date }) {
  const t = useT();
  const locale = useDisplayLocale();
  if (sub.retiredAt || sub.healthStatus === "retired") {
    return <span className="text-sm text-muted-foreground">{t("feedsManageStatusRetired")}</span>;
  }
  const tone = healthTone(sub);
  if (tone === "failing" || tone === "warning") {
    const since = parseWireTime(sub.failingSince);
    const cause = t(errorClassKey(sub.lastErrorClass));
    return (
      <span className="text-sm" style={{ color: "var(--state-warning)" }} data-health={tone}>
        {since
          ? t("feedsManageStatusFailing", { date: formatLocalTime(since, locale), cause })
          : cause}
      </span>
    );
  }
  const moved = parseWireTime(sub.movedAt);
  if (moved && now.getTime() - moved.getTime() < MOVED_FLAG_MS) {
    return (
      <span className="text-sm" title={t("feedsManageStatusMovedHint")}>
        {t("feedsManageStatusMoved")}
      </span>
    );
  }
  return (
    <span className="text-sm text-muted-foreground">
      {sub.lastPolledAt ? t("feedsManageStatusOK") : t("feedsManageStatusPending")}
    </span>
  );
}

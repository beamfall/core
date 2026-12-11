import { useState } from "react";
import { EmptyState, ErrorState, StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Textarea } from "@/components/ui/textarea";
import { commentItemReport, fetchItemReports, setItemReportStatus } from "@/lib/graphql";
import type { ItemReportInfo, ItemReportStatus } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { ITEM_REPORT_CATEGORY_LABEL } from "@/lib/itemReports";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// Problem reports (CORE-4256): what Profiles reported on items they can see.
// An admin comments, resolves or reopens; a comment or a resolve lands in the
// reporter's notifications. The list is reveal-filtered by the server like
// every other read, so an item this session cannot see never shows up here.

type Filter = ItemReportStatus | "";

const FILTERS: { value: Filter; label: StringKey }[] = [
  { value: "open", label: "itemReportsFilterOpen" },
  { value: "resolved", label: "itemReportsFilterResolved" },
  { value: "", label: "itemReportsFilterAll" },
];

function when(at: string, locale: string): string {
  return new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
}

function ReportCard({
  report,
  onChanged,
}: {
  report: ItemReportInfo;
  onChanged: (next: ItemReportInfo) => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const open = report.status === "open";
  const commentID = `item-report-comment-${report.id}`;

  async function run(action: () => Promise<ItemReportInfo>, after?: () => void) {
    setBusy(true);
    setFailed(false);
    try {
      onChanged(await action());
      after?.();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <li className="console-card console-card-pad space-y-3" aria-label={report.mediaTitle}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">{report.mediaTitle || report.mediaID}</h3>
        <div className="flex gap-2">
          <StatusChip tone="neutral">
            {ITEM_REPORT_CATEGORY_LABEL[report.category]
              ? t(ITEM_REPORT_CATEGORY_LABEL[report.category])
              : report.category}
          </StatusChip>
          <StatusChip tone={open ? "iris" : "cyan"}>
            {t(open ? "itemReportsStatusOpen" : "itemReportsStatusResolved")}
          </StatusChip>
        </div>
      </div>
      <p className="m-0 text-sm text-muted-foreground">
        {t("itemReportsReporter")}: {report.reporterName || t("itemReportsUnknownReporter")} ·{" "}
        {t("itemReportsReported")}: {when(report.createdAt, locale)}
      </p>
      <p className="m-0 text-sm">{report.comment || t("itemReportsNoComment")}</p>
      {report.comments.length > 0 && (
        <ol className="m-0 list-none space-y-2 border-l border-[var(--border-subtle)] p-0 pl-3">
          {report.comments.map((c) => (
            <li key={c.id} className="text-sm">
              <span className="text-muted-foreground">
                {c.authorName} · {when(c.createdAt, locale)}
              </span>
              <p className="m-0">{c.body}</p>
            </li>
          ))}
        </ol>
      )}
      <div className="flex flex-col gap-1">
        <Label htmlFor={commentID}>{t("itemReportsCommentLabel")}</Label>
        <Textarea
          id={commentID}
          value={draft}
          maxLength={2000}
          disabled={busy}
          onChange={(e) => setDraft(e.target.value)}
          className="min-h-16"
        />
      </div>
      {failed && (
        <p role="alert" className="m-0 text-sm text-[var(--state-danger)]">
          {t("itemReportsActionFailed")}
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          disabled={busy || draft.trim() === ""}
          onClick={() =>
            void run(
              () => commentItemReport(report.id, draft.trim()),
              () => setDraft(""),
            )
          }
        >
          {t("itemReportsCommentSend")}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void run(() => setItemReportStatus(report.id, open ? "resolved" : "open"))}
        >
          {t(open ? "itemReportsResolve" : "itemReportsReopen")}
        </Button>
      </div>
    </li>
  );
}

export function ItemReports() {
  const t = useT();
  const [filter, setFilter] = useState<Filter>("open");
  const { data, loading, failed, mutate } = useAsync(
    (signal) => fetchItemReports(filter, signal),
    [filter],
  );
  const reports = data ?? [];

  function replaceReport(next: ItemReportInfo) {
    mutate(reports.map((r) => (r.id === next.id ? next : r)));
  }

  return (
    <Section
      heading="itemReportsHeading"
      lead="itemReportsLead"
      actions={
        <label className="flex items-center gap-2 text-sm">
          <span>{t("itemReportsFilterLabel")}</span>
          <NativeSelect value={filter} onValueChange={(value) => setFilter(value as Filter)}>
            {FILTERS.map((f) => (
              <option key={f.value || "all"} value={f.value}>
                {t(f.label)}
              </option>
            ))}
          </NativeSelect>
        </label>
      }
    >
      {loading && !data ? (
        <Skeleton className="h-40 w-full" />
      ) : failed && !data ? (
        <ErrorState message="itemReportsUnavailable" />
      ) : reports.length === 0 ? (
        <EmptyState message="itemReportsEmpty" />
      ) : (
        <ul className="m-0 list-none space-y-3 p-0">
          {reports.map((report) => (
            <ReportCard key={report.id} report={report} onChanged={replaceReport} />
          ))}
        </ul>
      )}
    </Section>
  );
}

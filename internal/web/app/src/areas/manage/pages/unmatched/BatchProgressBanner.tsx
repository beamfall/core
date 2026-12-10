import { Check, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";

export interface BatchProgressState {
  kind: "match" | "hide";
  done: number;
  total: number;
  matched: number;
  failed: number;
}

export interface BatchFailure {
  mediaID: string;
  title: string;
  error: string;
}

export interface BatchTargetSummary {
  title: string;
  matched: number;
  failed: number;
}

export interface BatchSummaryState {
  kind: "match" | "hide";
  targets: BatchTargetSummary[];
  /** Files matched (or hidden, for kind "hide"). */
  matched: number;
  failed: number;
  /** Files the batch set out to write. */
  total: number;
  failures: BatchFailure[];
  /** True when the owner stopped the batch before it reached every file. */
  interrupted: boolean;
}

export type BatchSummaryTone = "success" | "warning" | "neutral";

/**
 * batchSummaryTone is success only when something was written and a stopped
 * batch did not also fail; failures warn, and a batch that wrote nothing is
 * neutral.
 */
export function batchSummaryTone(summary: BatchSummaryState): BatchSummaryTone {
  if (summary.matched > 0 && !(summary.interrupted && summary.failed > 0)) return "success";
  return summary.failed > 0 ? "warning" : "neutral";
}

/** batchSummaryText is the sentence the summary shows and the live region announces. */
export function batchSummaryText(t: ReturnType<typeof useT>, summary: BatchSummaryState): string {
  const stopped = summary.interrupted
    ? t(summary.kind === "match" ? "unmatchedMatchInterrupted" : "unmatchedHideInterrupted", {
        done: summary.matched,
        total: summary.total,
      })
    : "";
  return [stopped, batchResultText(t, summary)].filter(Boolean).join(" ");
}

function batchResultText(t: ReturnType<typeof useT>, summary: BatchSummaryState): string {
  if (summary.kind === "hide") {
    if (summary.interrupted && summary.failed === 0) return "";
    return summary.failed > 0
      ? t("unmatchedSummaryHiddenWithFailures", {
          count: summary.matched,
          failed: summary.failed,
        })
      : t("unmatchedSummaryHidden", { count: summary.matched });
  }
  return summary.targets
    .map((target) =>
      target.failed > 0
        ? t("unmatchedSummaryMatchedWithFailures", {
            count: target.matched,
            title: target.title,
            failed: target.failed,
          })
        : t("unmatchedSummaryMatched", { count: target.matched, title: target.title }),
    )
    .join(" ");
}

export function BatchProgressBanner({
  progress,
  summary,
  onStop,
}: {
  progress: BatchProgressState | null;
  summary: BatchSummaryState | null;
  onStop?: () => void;
}) {
  const t = useT();
  const [showFailures, setShowFailures] = useState(false);

  if (progress) {
    const pct = progress.total > 0 ? Math.round((progress.done / progress.total) * 100) : 0;
    const label =
      progress.kind === "match"
        ? t("unmatchedMatching", { done: progress.done, total: progress.total })
        : t("unmatchedHiding", { done: progress.done, total: progress.total });
    const counts =
      progress.kind === "match"
        ? t("unmatchedProgressCounts", { matched: progress.matched, failed: progress.failed })
        : t("unmatchedHideProgressCounts", {
            matched: progress.matched,
            failed: progress.failed,
          });
    return (
      <div className="grid gap-2 rounded-lg border border-border bg-card p-3">
        <div className="flex items-center justify-between gap-2">
          <span className="text-sm font-semibold text-foreground">{label}</span>
          {onStop && (
            <Button size="sm" variant="ghost" onClick={onStop}>
              {t("unmatchedStop")}
            </Button>
          )}
        </div>
        <div
          role="progressbar"
          aria-valuemin={0}
          aria-valuemax={progress.total}
          aria-valuenow={progress.done}
          aria-valuetext={`${label} ${counts}`}
          aria-label={label}
          className="h-2 overflow-hidden rounded-full bg-muted"
        >
          <div className="h-full bg-primary transition-[width]" style={{ width: `${pct}%` }} />
        </div>
        <span className="text-xs text-muted-foreground">{counts}</span>
      </div>
    );
  }

  if (!summary) return null;

  // The page announces the summary through its own always-mounted live
  // region, so this box carries no role of its own.
  const tone = batchSummaryTone(summary);
  return (
    <div
      data-tone={tone}
      className="manage-unmatched-summary grid gap-2 rounded-lg border border-border bg-card px-3 py-2.5"
    >
      <div className="flex flex-wrap items-center gap-2">
        {tone === "success" && (
          <Check className="size-4 shrink-0 text-[var(--state-direct)]" aria-hidden />
        )}
        {tone === "warning" && (
          <TriangleAlert className="size-4 shrink-0 text-[var(--state-warning)]" aria-hidden />
        )}
        <span className="min-w-0 flex-1 text-sm text-foreground">
          {batchSummaryText(t, summary)}
        </span>
        {summary.failures.length > 0 && (
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={showFailures}
            onClick={() => setShowFailures((open) => !open)}
          >
            {t(showFailures ? "unmatchedHideFailures" : "unmatchedShowFailures")}
          </Button>
        )}
      </div>
      {showFailures && summary.failures.length > 0 && (
        <ul className="grid gap-1 border-t border-border pt-2 text-xs text-muted-foreground">
          {summary.failures.map((failure) => (
            <li key={failure.mediaID}>
              <span className="font-medium text-foreground">{failure.title}</span>
              {`: ${failure.error}`}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

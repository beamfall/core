import { History, RotateCcw } from "lucide-react";
import { StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import type { RecentBatchInfo } from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { fileKindLabel } from "../../lib/fileKinds";

export interface UndoHistoryBarProps {
  batches: RecentBatchInfo[];
  undoingBatchID?: string | null;
  onUndo: (batchID: string) => void | Promise<void>;
  className?: string;
}

function formatBatchTime(iso: string, locale: string): string {
  if (!iso) return "";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
}

export function UndoHistoryBar({
  batches,
  undoingBatchID = null,
  onUndo,
  className = "",
}: UndoHistoryBarProps) {
  const t = useT();
  const locale = useDisplayLocale();
  const reversibleBatches = batches.filter((b) => b.reversible && !b.undoneAt);
  if (reversibleBatches.length === 0) return null;

  return (
    <div
      data-testid="undo-history-bar"
      role="region"
      aria-label={t("undoBatchesLabel")}
      className={`flex flex-wrap items-center gap-2 rounded-md border bg-muted/30 px-3 py-2 text-xs ${className}`}
    >
      <div className="flex items-center gap-1.5 font-semibold text-muted-foreground">
        <History className="h-3.5 w-3.5 shrink-0" />
        <span>{t("undoBatchesHeading")}</span>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        {reversibleBatches.map((batch) => {
          const isUndoing = undoingBatchID === batch.batchID;
          return (
            <div
              key={batch.batchID}
              data-testid={`undo-batch-${batch.batchID}`}
              className="flex items-center gap-1.5 rounded border bg-background px-2 py-1"
            >
              <StatusBadge state="neutral">{fileKindLabel(batch.kind, t)}</StatusBadge>
              <span className="tabular-nums font-medium">
                {t("undoBatchItems", { count: batch.affected })}
              </span>
              {batch.createdAt && (
                <span className="tabular-nums text-muted-foreground">
                  {formatBatchTime(batch.createdAt, locale)}
                </span>
              )}
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={Boolean(undoingBatchID)}
                aria-label={t("undoBatchAction", {
                  kind: fileKindLabel(batch.kind, t),
                  batch: batch.batchID,
                })}
                onClick={() => void onUndo(batch.batchID)}
                className="h-6 px-2 text-xs"
              >
                <RotateCcw className="mr-1 h-3 w-3" />
                {isUndoing ? t("undoBatchBusy") : t("renameUndo")}
              </Button>
            </div>
          );
        })}
      </div>
    </div>
  );
}

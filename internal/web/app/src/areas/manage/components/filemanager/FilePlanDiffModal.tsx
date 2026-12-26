import { useEffect, useMemo, useState } from "react";
import { StatusBadge } from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { CollisionPolicy, FilePlanPreviewInfo } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { fileKindLabel } from "../../lib/fileKinds";
import { unresolvedConflicts } from "../../lib/planConflicts";

export interface FilePlanDiffModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  plan: FilePlanPreviewInfo | null;
  expectedPlanHash?: string;
  collisionPolicy: CollisionPolicy;
  onCollisionPolicyChange?: (policy: CollisionPolicy) => void;
  busy?: boolean;
  onApply: (opts: {
    planHash: string;
    excludedActionIDs: string[];
    collisionPolicy: CollisionPolicy;
  }) => void | Promise<void>;
}

const COLLISION_POLICIES: Array<{ value: CollisionPolicy; label: StringKey }> = [
  { value: "fail", label: "filePlanCollisionFail" },
  { value: "skip", label: "filePlanCollisionSkip" },
  { value: "suffix", label: "filePlanCollisionSuffix" },
  { value: "trash-existing", label: "filePlanCollisionTrash" },
];

export function FilePlanDiffModal({
  open,
  onOpenChange,
  plan,
  expectedPlanHash,
  collisionPolicy,
  onCollisionPolicyChange,
  busy = false,
  onApply,
}: FilePlanDiffModalProps) {
  const t = useT();
  const [excludedIDs, setExcludedIDs] = useState<ReadonlySet<string>>(() => new Set());

  useEffect(() => {
    setExcludedIDs(new Set());
  }, [plan?.planHash]);

  // Skipped rows report items that keep their names; they are not changes.
  const changes = useMemo(() => (plan?.actions ?? []).filter((a) => a.kind !== "skip"), [plan]);
  const skippedCount = (plan?.actions.length ?? 0) - changes.length;

  const includedActions = useMemo(
    () => changes.filter((a) => !excludedIDs.has(a.id)),
    [changes, excludedIDs],
  );

  const conflictIDs = useMemo(
    () => unresolvedConflicts(plan?.actions ?? [], excludedIDs),
    [plan, excludedIDs],
  );

  const totalSidecars = useMemo(
    () => includedActions.reduce((acc, a) => acc + (a.sidecarCount ?? a.sidecars?.length ?? 0), 0),
    [includedActions],
  );

  const hashMatches = Boolean(
    plan?.planHash && (!expectedPlanHash || plan.planHash === expectedPlanHash),
  );

  // A companion collision may be reported only on the plan, without a row to exclude.
  const unlocatedConflict = plan?.hasConflicts && !plan.actions.some((a) => a.conflict);
  const canApply =
    Boolean(plan) &&
    !unlocatedConflict &&
    !busy &&
    hashMatches &&
    conflictIDs.size === 0 &&
    includedActions.length > 0;

  const toggleRow = (actionID: string, included: boolean) => {
    setExcludedIDs((prev) => {
      const next = new Set(prev);
      if (included) next.delete(actionID);
      else next.add(actionID);
      return next;
    });
  };

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent className="max-w-2xl" data-testid="file-plan-diff-modal">
        <AlertDialogHeader>
          <AlertDialogTitle>
            {plan?.kind
              ? t("filePlanTitleKind", { kind: fileKindLabel(plan.kind, t) })
              : t("filePlanTitle")}
          </AlertDialogTitle>
          <AlertDialogDescription>{t("filePlanLead")}</AlertDialogDescription>
        </AlertDialogHeader>

        <div className="space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <StatusBadge state="neutral">
                {t("filePlanActionCount", {
                  included: includedActions.length,
                  total: changes.length,
                })}
              </StatusBadge>
              {skippedCount > 0 && (
                <span data-testid="plan-skip-count">
                  <StatusBadge state="amber">
                    {t("filePlanSkippedCount", { count: skippedCount })}
                  </StatusBadge>
                </span>
              )}
              <span data-testid="plan-sidecar-count">
                <StatusBadge state="neutral">
                  {t("filePlanSidecarTotal", { count: totalSidecars })}
                </StatusBadge>
              </span>
              {unlocatedConflict && (
                <StatusBadge state="red">{t("filePlanFileConflict")}</StatusBadge>
              )}
              {conflictIDs.size > 0 && (
                <span data-testid="plan-conflict-count">
                  <StatusBadge state="amber">
                    {t("filePlanConflictCount", { count: conflictIDs.size })}
                  </StatusBadge>
                </span>
              )}
              {!hashMatches && plan && (
                <span data-testid="plan-hash-mismatch">
                  <StatusBadge state="red">{t("filePlanHashMismatch")}</StatusBadge>
                </span>
              )}
            </div>

            {onCollisionPolicyChange && (
              <div className="flex items-center gap-2">
                <Label htmlFor="file-plan-collision-policy" className="text-xs">
                  {t("filePlanCollisionPolicy")}
                </Label>
                <Select
                  value={collisionPolicy}
                  onValueChange={(v) => onCollisionPolicyChange(v as CollisionPolicy)}
                >
                  <SelectTrigger id="file-plan-collision-policy" className="h-8 w-44 text-xs">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {COLLISION_POLICIES.map((p) => (
                      <SelectItem key={p.value} value={p.value}>
                        {t(p.label)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            )}
          </div>

          {plan && (
            <div className="max-h-72 space-y-2 overflow-y-auto rounded border p-2">
              {plan.actions.map((action) => {
                const skipped = action.kind === "skip";
                const included = !skipped && !excludedIDs.has(action.id);
                const sidecarCount = action.sidecarCount ?? action.sidecars?.length ?? 0;
                const trashed = action.trashedPaths ?? [];
                const conflict = included ? conflictIDs.has(action.id) : action.conflict;
                return (
                  <div
                    key={action.id}
                    data-testid={`plan-action-${action.id}`}
                    className={`space-y-1 rounded border p-2 ${
                      !included && !skipped
                        ? "opacity-50"
                        : conflict
                          ? "border-[var(--state-warn)] bg-[var(--state-warn)]/10"
                          : ""
                    }`}
                  >
                    <div className="flex items-start gap-2">
                      {!skipped && (
                        <Checkbox
                          aria-label={t("filePlanIncludeAction", { name: action.id })}
                          checked={included}
                          onCheckedChange={(v) => toggleRow(action.id, Boolean(v))}
                        />
                      )}
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <StatusBadge state={conflict ? "amber" : "neutral"}>
                            {fileKindLabel(action.kind, t)}
                          </StatusBadge>
                          {sidecarCount > 0 && (
                            <StatusBadge state="neutral">
                              {t("filePlanSidecarExtra", { count: sidecarCount })}
                            </StatusBadge>
                          )}
                          {skipped && action.conflictReason && (
                            <StatusBadge state="amber">{action.conflictReason}</StatusBadge>
                          )}
                          {conflict && (
                            <StatusBadge state="red">
                              {action.conflictReason || t("filePlanCollision")}
                            </StatusBadge>
                          )}
                        </div>

                        {(action.oldPath || action.newPath) && (
                          <div className="space-y-0.5 font-mono">
                            {!trashed.includes(action.oldPath) && (
                              <div className="break-all text-muted-foreground">
                                {action.oldPath}
                              </div>
                            )}
                            {action.newPath && !skipped && (
                              <div className="break-all font-medium">→ {action.newPath}</div>
                            )}
                            {action.sidecars
                              ?.filter((path) => !trashed.includes(path))
                              .map((path) => (
                                <div key={path} className="break-all">
                                  + {path}
                                </div>
                              ))}
                            {trashed.map((path) => (
                              <div key={path} className="break-all font-medium">
                                {t("filePlanGoesToTrash", { path })}
                              </div>
                            ))}
                          </div>
                        )}

                        {action.tagDiffs && action.tagDiffs.length > 0 && (
                          <div className="space-y-0.5 rounded bg-muted/40 p-1.5 font-mono">
                            {action.tagDiffs.map((diff) => (
                              <div key={`${action.id}-${diff.field}`} className="break-all">
                                <span className="font-semibold">{diff.field}:</span>{" "}
                                <span className="text-muted-foreground">
                                  {diff.oldValue || "∅"}
                                </span>{" "}
                                → <span>{diff.newValue || "∅"}</span>
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {plan?.planHash && (
            <div className="text-right font-mono text-xs text-muted-foreground">
              {t("filePlanHash", { hash: plan.planHash })}
            </div>
          )}
        </div>

        <AlertDialogFooter>
          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
          <AlertDialogAction
            disabled={!canApply}
            onClick={(e) => {
              e.preventDefault();
              if (!plan || !canApply) return;
              void onApply({
                planHash: plan.planHash,
                excludedActionIDs: Array.from(excludedIDs),
                collisionPolicy,
              });
            }}
          >
            {busy ? t("filePlanApplying") : t("filePlanApply", { count: includedActions.length })}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

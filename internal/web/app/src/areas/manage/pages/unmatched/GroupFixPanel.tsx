import { type Ref, useId, useState } from "react";
import { Link } from "react-router";
import { AssignPanel } from "@/components/assign/AssignPanel";
import { percent } from "@/components/assign/matchLabels";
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
import type { UnmatchedItemInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { FolderHint, UnmatchedGroup } from "./groups";
import { groupProblem } from "./reasons";

/** The scraper id the queue records for a source with no catalog to search. */
const MANUAL_SCRAPER_ID = "manual";

export function GroupFixPanel({
  group,
  hint,
  path,
  locked,
  panelRef,
  onRun,
  onWriteStart,
  onFinished,
  onError,
}: {
  group: UnmatchedGroup;
  hint: FolderHint | undefined;
  path: string | undefined;
  /** True while any write on the page runs or its reload is pending. */
  locked: boolean;
  /** The panel section, focused when the operator presses Enter in the list. */
  panelRef?: Ref<HTMLElement>;
  /**
   * Runs a page batch with progress and a summary (CORE-4051): "match" applies
   * each item's recorded best candidate, "hide" dismisses each queue row.
   */
  onRun: (op: "match" | "hide", items: UnmatchedItemInfo[]) => void;
  /**
   * Called before a write starts. The page holds the panel on this group until
   * onFinished, so a second panel for the same items cannot start a competing
   * batch while the first is still writing.
   */
  onWriteStart: () => void;
  /** Called after any write so the page reloads from the server. */
  onFinished: (message: string) => void;
  onError: (message: string) => void;
}) {
  const t = useT();
  const hideNoteID = useId();
  const [first, ...rest] = group.items;
  const manual = group.scraperID === MANUAL_SCRAPER_ID;
  const [panelBusy, setPanelBusy] = useState(false);
  const blocked = locked || panelBusy;
  const [lastSearchYear, setLastSearchYear] = useState<number | undefined | null>(null);
  const problem = groupProblem(
    t,
    group,
    lastSearchYear === null || !hint ? hint : { ...hint, year: lastSearchYear },
  );
  const count = group.items.length;
  const best = !manual && group.candidateID ? group.candidateTitle || group.candidateID : "";
  const folder = hint?.folder || path || "";

  return (
    <section
      ref={panelRef}
      tabIndex={-1}
      aria-label={best || first?.title || group.key}
      className="min-w-0 self-start rounded-md border border-border bg-card focus-visible:outline-2 focus-visible:outline-ring"
    >
      <div className="space-y-1 border-b px-3 py-2">
        <p className="text-sm text-foreground">{problem.why}</p>
        {problem.hint && <p className="text-xs text-muted-foreground">{problem.hint}</p>}
      </div>

      <div className="space-y-3 p-3">
        {best && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-3 py-2">
            <div className="min-w-0">
              <p className="text-xs text-muted-foreground">{t("unmatchedBestCandidate")}</p>
              <p className="break-words font-medium text-foreground">
                {best}
                {group.confidence > 0 && (
                  <span className="ml-2 text-xs font-normal text-muted-foreground">
                    {percent(group.confidence)}
                  </span>
                )}
              </p>
            </div>
            <Button size="sm" disabled={blocked} onClick={() => onRun("match", group.items)}>
              {t("unmatchedMatchAll", { count })}
            </Button>
          </div>
        )}
        {manual ? (
          <p className="text-xs text-muted-foreground">{t("unmatchedManualNoCatalog")}</p>
        ) : (
          first && (
            <details open={!best} className="group/more rounded-md border border-border">
              <summary className="cursor-pointer px-3 py-2 text-sm font-medium text-foreground">
                {t("unmatchedMoreWays")}
              </summary>
              <div className="border-t p-3">
                <AssignPanel
                  items={[first, ...rest]}
                  sources={[
                    {
                      pluginID: group.pluginID,
                      scraperID: group.scraperID,
                      label: group.scraperID,
                      acceptsPastedID: true,
                    },
                  ]}
                  initialQuery={hint?.title || group.candidateTitle || first.title}
                  initialYear={hint?.year}
                  unmatched={{
                    threshold: group.threshold,
                    onSearchYear: setLastSearchYear,
                    onError,
                  }}
                  blocked={locked}
                  onActivityChange={setPanelBusy}
                  onWriteChange={(writing) => {
                    if (writing) onWriteStart();
                  }}
                  onFinished={(results, interrupted) => {
                    if (interrupted !== undefined) {
                      onFinished(t("assignInterrupted", { done: interrupted, total: count }));
                      return;
                    }
                    const failed = results.filter((result) => result.error);
                    const titles = failed.map(
                      ({ mediaID }) =>
                        group.items.find((item) => item.mediaID === mediaID)?.title || mediaID,
                    );
                    onFinished(
                      failed.length
                        ? t("unmatchedMatchedSome", {
                            done: count - failed.length,
                            total: count,
                            titles: titles.join(", "),
                          })
                        : "",
                    );
                  }}
                />
              </div>
            </details>
          )
        )}

        <div className="grid gap-2 border-t pt-3">
          <h4 className="text-sm font-semibold text-foreground">{t("unmatchedExitsHeading")}</h4>
          <div className="flex flex-wrap items-center gap-2">
            <ConfirmHide
              label={t("unmatchedKeepPersonal")}
              body={t("unmatchedKeepPersonalBody")}
              disabled={blocked}
              onConfirm={() => onRun("hide", group.items)}
            />
            <Button size="sm" variant="outline" asChild>
              <Link to="/manage/libraries">{t("unmatchedMoveLibrary")}</Link>
            </Button>
            <ConfirmHide
              label={t("unmatchedIgnoreFolder")}
              body={t("unmatchedIgnoreFolderBody", { folder: folder || group.key })}
              disabled={blocked}
              onConfirm={() => onRun("hide", group.items)}
            />
          </div>
        </div>

        <div className="grid gap-2 border-t pt-3">
          <h4 className="text-sm font-semibold text-foreground">{t("unmatchedNamingHeading")}</h4>
          {!manual && <p className="text-xs text-muted-foreground">{t("unmatchedNamingLead")}</p>}
          <code className="break-all rounded bg-muted px-2 py-1 text-xs text-foreground">
            {path || t("unmatchedNoPath")}
          </code>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="outline" asChild>
              <Link to="/manage/libraries">{t("unmatchedOpenLibraries")}</Link>
            </Button>
            <Button size="sm" variant="outline" asChild>
              <Link to="/manage/rename">{t("unmatchedOpenRename")}</Link>
            </Button>
          </div>
        </div>

        <details className="border-t pt-3">
          <summary className="cursor-pointer text-sm font-semibold text-foreground">
            {t("unmatchedFilesHeading")} ({count})
          </summary>
          <p id={hideNoteID} className="mt-2 text-xs text-muted-foreground">
            {t("unmatchedHideBody")}
          </p>
          <ul className="mt-2 divide-y rounded-md border">
            {group.items.map((item) => (
              <li
                key={item.mediaID}
                className="flex items-center justify-between gap-2 px-3 py-1.5"
              >
                <span className="min-w-0 break-words text-sm text-foreground">
                  {item.title || item.mediaID}
                </span>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={blocked}
                  aria-label={`${t("unmatchedHide")}: ${item.title || item.mediaID}`}
                  aria-describedby={hideNoteID}
                  onClick={() => onRun("hide", [item])}
                >
                  {t("unmatchedHide")}
                </Button>
              </li>
            ))}
          </ul>
        </details>
      </div>
    </section>
  );
}

/** A button that hides the group's rows after a confirmation saying nothing is deleted. */
function ConfirmHide({
  label,
  body,
  disabled,
  onConfirm,
}: {
  label: string;
  body: string;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const t = useT();
  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button size="sm" variant="outline" disabled={disabled}>
          {label}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{label}</AlertDialogTitle>
          <AlertDialogDescription>{body}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
          <AlertDialogAction onClick={onConfirm}>{label}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

import { useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router";
import { percent, reasonLabel } from "@/components/assign/matchLabels";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { getIdentityEpochSignal } from "@/lib/api";
import { fixMatchCandidates, fixMatchPreview, identifyLookup } from "@/lib/graphql";
import type {
  FixMatchCandidateInfo,
  FixMatchFieldDiff,
  UnmatchedItemInfo,
} from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import {
  candidateLabel,
  type FolderHint,
  type GroupSearchResult,
  groupBestCandidate,
  groupDisplayTitle,
  MANUAL_SCRAPER_ID,
  type MatchCandidateTarget,
  toMatchTarget,
  type UnmatchedGroup,
} from "./groups";
import { groupProblem } from "./reasons";

/** How long the panel waits after opening before it searches the catalog. */
const SEARCH_DEBOUNCE_MS = 250;

/** What the panel's catalog search has found so far; done once a search has settled. */
export interface PanelSearchState extends GroupSearchResult {
  done: boolean;
}

const PREVIEW_FIELD_LABELS: Record<string, StringKey> = {
  title: "itemMetadataTitle",
  summary: "itemMetadataOverview",
  year: "itemMetadataYear",
};

export function GroupFixPanel({
  group,
  hint,
  path,
  locked,
  onMatchItems,
  onHideItems,
  onSearchChange,
  onError,
}: {
  group: UnmatchedGroup;
  hint: FolderHint | undefined;
  path: string | undefined;
  /** True while any write on the page runs or its reload is pending. */
  locked: boolean;
  /** Matches files; the page confirms first when more than one file would be written. */
  onMatchItems: (items: readonly UnmatchedItemInfo[], candidate: MatchCandidateTarget) => void;
  onHideItems: (items: readonly UnmatchedItemInfo[]) => void;
  /** Reports the search so the row, Enter and bulk "Match best" share the panel's best. */
  onSearchChange?: (search: PanelSearchState) => void;
  onError: (message: string) => void;
}) {
  const t = useT();
  const hideNoteID = useId();
  const first = group.items[0];
  const manual = group.scraperID === MANUAL_SCRAPER_ID;
  const count = group.items.length;
  const displayTitle = groupDisplayTitle(group, hint);

  const [query, setQuery] = useState(hint?.title || group.candidateTitle || first?.title || "");
  const [year, setYear] = useState(hint?.year ? String(hint.year) : "");
  const [candidates, setCandidates] = useState<FixMatchCandidateInfo[]>([]);
  const [topID, setTopID] = useState("");
  const [searching, setSearching] = useState(false);
  const [searchDone, setSearchDone] = useState(false);
  const [suggestedYear, setSuggestedYear] = useState<number>();
  const [lastSearchYear, setLastSearchYear] = useState<number | undefined | null>(null);
  const [pastedID, setPastedID] = useState("");

  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewDiffs, setPreviewDiffs] = useState<
    FixMatchFieldDiff[] | "loading" | "error" | null
  >(null);

  const searchAbort = useRef<AbortController | null>(null);
  const previewSeq = useRef(0);
  const live = useRef(true);

  const blocked = locked || searching;
  const problem = groupProblem(
    t,
    group,
    lastSearchYear === null || !hint ? hint : { ...hint, year: lastSearchYear },
  );

  const resetPreview = () => {
    previewSeq.current++;
    setPreviewOpen(false);
    setPreviewDiffs(null);
  };

  const setTop = (id: string) => {
    setTopID(id);
    resetPreview();
  };

  const runSearch = async (searchQuery = query, searchYearText = year) => {
    if (manual || !first || !searchQuery.trim()) return;
    const parsedYear = Number(searchYearText) || undefined;
    searchAbort.current?.abort();
    const controller = new AbortController();
    searchAbort.current = controller;
    setTop("");
    setCandidates([]);
    setSearching(true);
    try {
      const scored = await fixMatchCandidates(
        {
          mediaID: first.mediaID,
          pluginID: group.pluginID,
          scraperID: group.scraperID,
          query: searchQuery.trim(),
          ...(parsedYear ? { year: parsedYear } : {}),
        },
        controller.signal,
      );
      if (!live.current || controller.signal.aborted) return;
      setCandidates(scored);
      setSearchDone(true);
      setSuggestedYear(parsedYear);
      setLastSearchYear(parsedYear);
      const preferred = parsedYear
        ? scored.find((candidate) => candidate.year === parsedYear)
        : undefined;
      setTop((preferred ?? scored[0])?.id ?? "");
    } catch {
      if (!live.current || controller.signal.aborted) return;
      setSearchDone(true);
      onError(t("unmatchedUnavailable"));
    } finally {
      if (live.current && searchAbort.current === controller) {
        searchAbort.current = null;
        setSearching(false);
      }
    }
  };

  useEffect(() => {
    live.current = true;
    return () => {
      previewSeq.current++;
      live.current = false;
      searchAbort.current?.abort();
    };
  }, []);

  // The panel is keyed by group, so this runs once per group; the short delay
  // keeps arrowing through the list from firing a search for every row.
  useEffect(() => {
    if (manual) return;
    const timer = setTimeout(() => void runSearch(), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, []);

  const fetchByID = async () => {
    const candidateID = pastedID.trim();
    if (!candidateID || !first || manual) return;
    setSearching(true);
    try {
      const fetched = await identifyLookup({
        mediaID: first.mediaID,
        pluginID: group.pluginID,
        scraperID: group.scraperID,
        candidateID,
      });
      if (!live.current) return;
      setSuggestedYear(undefined);
      const id = fetched.id || candidateID;
      setCandidates([
        {
          ...fetched,
          id,
          pluginID: group.pluginID,
          scraperID: group.scraperID,
          confidence: 0,
          threshold: group.threshold,
          scored: false,
          reason: "unscored",
        },
      ]);
      setSearchDone(true);
      setTop(id);
    } catch {
      if (live.current) onError(t("unmatchedPasteIDFailed"));
    } finally {
      if (live.current) setSearching(false);
    }
  };

  const bestCandidate = groupBestCandidate(group, { results: candidates, topID });
  const otherCandidates = bestCandidate
    ? candidates.filter((candidate) => candidate.id !== bestCandidate.id)
    : [];
  const bestTarget = bestCandidate ? toMatchTarget(group, bestCandidate) : null;
  // Without a pipeline candidate the best is the search's top result, so it
  // cannot be matched until that search has settled.
  const bestBlocked = blocked || (!group.candidateID && !searchDone);

  useEffect(() => {
    onSearchChange?.({ results: candidates, topID, done: searchDone && !searching });
  }, [candidates, topID, searchDone, searching, onSearchChange]);

  const togglePreview = async () => {
    if (!bestCandidate || !first) return;
    if (previewOpen) {
      resetPreview();
      return;
    }
    const asked = ++previewSeq.current;
    const epoch = getIdentityEpochSignal();
    setPreviewOpen(true);
    setPreviewDiffs("loading");
    try {
      const diffs = await fixMatchPreview({
        mediaID: first.mediaID,
        pluginID: bestCandidate.pluginID || group.pluginID,
        scraperID: bestCandidate.scraperID || group.scraperID,
        candidateID: bestCandidate.id,
      });
      if (!live.current || asked !== previewSeq.current || epoch?.aborted) return;
      setPreviewDiffs(diffs);
    } catch {
      if (!live.current || asked !== previewSeq.current || epoch?.aborted) return;
      setPreviewDiffs("error");
    }
  };

  const matchButtonLabel = count === 1 ? t("unmatchedApplyPin") : t("unmatchedMatchAll", { count });

  const confidencePct = bestCandidate
    ? Math.max(0, Math.min(100, Math.round(bestCandidate.confidence * 100)))
    : 0;
  const thresholdPct = bestCandidate
    ? Math.max(0, Math.min(100, Math.round(bestCandidate.threshold * 100)))
    : 75;
  const meetsThreshold = bestCandidate
    ? bestCandidate.confidence >= bestCandidate.threshold
    : false;

  return (
    <section className="min-w-0 space-y-4">
      <div className="space-y-1">
        <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
          {t("unmatchedGroupFilesHeader", { name: displayTitle, count })}
        </p>
        <p className="text-sm text-foreground">{problem.why}</p>
        {problem.hint && <p className="text-xs text-muted-foreground">{problem.hint}</p>}
      </div>

      {manual ? (
        <p className="text-xs text-muted-foreground">{t("unmatchedManualNoCatalog")}</p>
      ) : bestCandidate ? (
        <div className="space-y-2">
          <div className="grid grid-cols-[56px_minmax(0,1fr)] items-center gap-3.5 rounded-lg border border-primary bg-card p-3.5 sm:grid-cols-[56px_minmax(0,1fr)_auto]">
            {bestCandidate.artwork?.poster ? (
              <img
                className="h-[84px] w-[56px] rounded object-cover"
                src={bestCandidate.artwork.poster}
                alt={bestCandidate.title}
                loading="lazy"
                referrerPolicy="no-referrer"
              />
            ) : (
              <div
                aria-hidden="true"
                className="h-[84px] w-[56px] rounded border border-border bg-muted"
              />
            )}
            <div className="min-w-0 space-y-1">
              <div className="text-[11px] font-medium uppercase tracking-wider text-muted-foreground">
                {t("unmatchedBestCandidate")}
              </div>
              <h3 className="break-words text-base font-semibold text-foreground">
                {bestCandidate.title}{" "}
                <span className="font-normal text-muted-foreground">
                  {bestCandidate.year ? `(${bestCandidate.year}) · ` : ""}
                  {bestCandidate.scraperID}
                </span>
              </h3>
              {bestCandidate.summary && (
                <p className="line-clamp-2 text-xs text-muted-foreground">
                  {bestCandidate.summary}
                </p>
              )}
              {bestCandidate.scored ? (
                <div className="flex flex-wrap items-center gap-2 pt-0.5">
                  <div className="manage-unmatched-meter" aria-hidden="true">
                    <span
                      className="manage-unmatched-meter-fill"
                      data-pass={meetsThreshold}
                      style={{ width: `${confidencePct}%` }}
                    />
                    <span
                      className="manage-unmatched-meter-threshold"
                      style={{ left: `${thresholdPct}%` }}
                    />
                  </div>
                  <span className="text-xs text-muted-foreground">
                    {t("unmatchedMatchScoreNeeded", {
                      confidence: percent(bestCandidate.confidence),
                      threshold: percent(bestCandidate.threshold),
                    })}
                  </span>
                </div>
              ) : (
                <Badge variant="outline">{t("unmatchedCandidateUnscored")}</Badge>
              )}
            </div>
            <div className="col-span-full grid gap-1.5 sm:col-span-1 sm:justify-items-stretch">
              <Button
                size="sm"
                disabled={bestBlocked}
                onClick={() => bestTarget && onMatchItems(group.items, bestTarget)}
              >
                {matchButtonLabel}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                aria-expanded={previewOpen}
                disabled={blocked}
                onClick={() => void togglePreview()}
              >
                {t("unmatchedPreview")}
              </Button>
            </div>
          </div>

          {previewOpen && (
            <div className="space-y-2 border-l-2 border-border pl-3 text-xs text-muted-foreground">
              <p className="text-foreground">
                {t("unmatchedPreviewLine", {
                  count,
                  title: candidateLabel(bestCandidate),
                })}
              </p>
              {previewDiffs === "loading" && <p role="status">{t("loading")}</p>}
              {previewDiffs === "error" && (
                <p role="alert" className="text-destructive">
                  {t("assignPreviewFailed")}
                </p>
              )}
              {Array.isArray(previewDiffs) && (
                <dl className="grid gap-1">
                  {previewDiffs.map((change) => (
                    <div key={change.field} className="flex flex-wrap gap-1.5">
                      <dt className="text-muted-foreground">
                        {Object.hasOwn(PREVIEW_FIELD_LABELS, change.field)
                          ? t(PREVIEW_FIELD_LABELS[change.field])
                          : change.field}
                        :
                      </dt>
                      <dd className="break-words text-foreground">
                        {change.changed ? (
                          <>
                            <span className="text-muted-foreground line-through">
                              {change.current || "—"}
                            </span>
                            {" → "}
                            <span className="font-medium">{change.proposed}</span>
                          </>
                        ) : (
                          <span className="text-muted-foreground">
                            {t("unmatchedPreviewUnchanged")}
                          </span>
                        )}
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </div>
          )}
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">
          {searching ? t("loading") : searchDone ? t("unmatchedNoCandidates") : ""}
        </p>
      )}

      {!manual && otherCandidates.length > 0 && (
        <div className="space-y-2">
          <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            {t("unmatchedOtherCandidates")}
          </p>
          <ul className="grid gap-1.5">
            {otherCandidates.map((candidate) => (
              <li
                key={candidate.id}
                className="grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-2.5 rounded-lg border border-border bg-card px-3 py-2"
              >
                <div className="min-w-0">
                  <span className="break-words text-sm font-medium text-foreground">
                    {candidate.title}
                  </span>{" "}
                  {candidate.year ? (
                    <span className="text-xs text-muted-foreground">({candidate.year})</span>
                  ) : null}
                  {candidate.reason && (
                    <span className="ml-1.5 text-xs text-muted-foreground">
                      · {reasonLabel(t, candidate.reason)}
                    </span>
                  )}
                </div>
                <span className="flex shrink-0 items-center gap-1">
                  {suggestedYear !== undefined && candidate.year === suggestedYear && (
                    <Badge>{t("unmatchedSuggested")}</Badge>
                  )}
                  <Badge variant={candidate.scored ? "secondary" : "outline"}>
                    {candidate.scored
                      ? percent(candidate.confidence)
                      : t("unmatchedCandidateUnscored")}
                  </Badge>
                </span>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={blocked}
                  onClick={() => onMatchItems(group.items, toMatchTarget(group, candidate))}
                >
                  {matchButtonLabel}
                </Button>
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="space-y-2">
        <p className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
          {t("unmatchedNotCatalogHeading")}
        </p>
        <div className="flex flex-wrap gap-2">
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button size="sm" variant="outline" disabled={blocked}>
                {t("unmatchedIgnoreFolder")}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t("unmatchedHideTitle")}</AlertDialogTitle>
                <AlertDialogDescription>
                  {t("unmatchedGroupItems", { count })}. {t("unmatchedHideBody")}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                <AlertDialogAction onClick={() => onHideItems(group.items)}>
                  {t("unmatchedHideAll", { count })}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </div>
      </div>

      {!manual && (
        <details className="rounded-lg border border-border bg-card px-3 py-2">
          <summary className="cursor-pointer text-sm text-muted-foreground">
            {t("unmatchedSearchCatalog")}
          </summary>
          <div className="mt-3 space-y-3">
            <form
              className="flex flex-wrap gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                if (!blocked) void runSearch();
              }}
            >
              <Input
                className="min-w-0 flex-1 basis-48"
                aria-label={t("unmatchedSearchLabel")}
                value={query}
                disabled={blocked}
                onChange={(event) => setQuery(event.target.value)}
              />
              <Input
                className="w-24"
                aria-label={t("unmatchedYearLabel")}
                inputMode="numeric"
                placeholder={t("unmatchedYearPlaceholder")}
                value={year}
                disabled={blocked}
                onChange={(event) => setYear(event.target.value.replace(/\D/g, "").slice(0, 4))}
              />
              <Button type="submit" size="sm" variant="outline" disabled={blocked || !query.trim()}>
                {t("unmatchedSearch")}
              </Button>
            </form>

            <form
              className="flex flex-wrap items-center gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                if (!blocked) void fetchByID();
              }}
            >
              <Input
                className="min-w-0 flex-1 basis-40"
                aria-label={t("unmatchedPasteIDLabel")}
                placeholder={t("unmatchedKnowID")}
                value={pastedID}
                disabled={blocked}
                onChange={(event) => setPastedID(event.target.value)}
              />
              <Button
                type="submit"
                size="sm"
                variant="outline"
                disabled={blocked || !pastedID.trim()}
              >
                {t("unmatchedPasteIDFetch")}
              </Button>
            </form>
          </div>
        </details>
      )}

      <details className="rounded-lg border border-border bg-card px-3 py-2">
        <summary className="cursor-pointer text-sm text-muted-foreground">
          {t("unmatchedFixFilesOneByOne", { count })}
        </summary>
        <div className="mt-3 space-y-3">
          <div className="grid gap-2">
            <h4 className="text-xs font-semibold text-foreground">{t("unmatchedNamingHeading")}</h4>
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

          <p id={hideNoteID} className="text-xs text-muted-foreground">
            {t("unmatchedHideBody")}
          </p>
          <ul className="divide-y rounded-md border">
            {group.items.map((item) => (
              <li
                key={item.mediaID}
                className="flex flex-wrap items-center justify-between gap-2 px-3 py-1.5"
              >
                <span className="min-w-0 flex-1 break-words text-sm text-foreground">
                  {item.title || item.mediaID}
                </span>
                <div className="flex shrink-0 items-center gap-1">
                  {!manual && bestTarget && (
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={bestBlocked}
                      aria-label={`${t("unmatchedApplyPin")}: ${item.title || item.mediaID}`}
                      onClick={() => onMatchItems([item], bestTarget)}
                    >
                      {t("unmatchedApplyPin")}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={blocked}
                    aria-label={`${t("unmatchedHide")}: ${item.title || item.mediaID}`}
                    aria-describedby={hideNoteID}
                    onClick={() => onHideItems([item])}
                  >
                    {t("unmatchedHide")}
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        </div>
      </details>
    </section>
  );
}

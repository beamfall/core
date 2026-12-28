import { Search } from "lucide-react";
import {
  type ReactNode,
  startTransition,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useSearchParams } from "react-router";
import { IconHeading } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import {
  type ExperienceMode,
  itemMatchesLens,
  useExperienceLens,
  useExperienceModeLabel,
} from "@/components/chrome/experienceLens";
import { ModeLensPill } from "@/components/chrome/ModeLensPill";
import { InlineAlert, PageContainer } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { fetchClientPrefs, fetchMediaForEntity, fetchSemanticCapability } from "@/lib/graphql";
import { fetchPluginSurfaces, isPluginSurfaceAllowedForHost } from "@/lib/graphql/pluginSurfaces";
import type {
  ClientPref,
  PluginSurfaceDescriptor,
  SearchMode,
  SearchResultItem,
  SemanticCapabilityInfo,
  SourceItem,
} from "@/lib/graphql/types";
import { useDisplayLocale, useI18n } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { MediaItemCard } from "../components/MediaItemCard";
import { PluginSurfaceRenderer } from "../components/PluginSurfaceRenderer";
import { ViewerActions } from "../components/ViewerActions";
import { availableModes } from "../lib/searchModes";
import {
  exactPersonResult,
  groupSearchRows,
  nestUnderContainers,
  searchCountLabel,
  searchRowDetail,
} from "../lib/searchRows";
import { useLiveSearch, useSearchShortcut } from "../lib/useLiveSearch";
import { playQueueOf } from "../lib/watchQueue";
import { SharedResults, usePeerSearch } from "./SharedLibraryPage";

const MODE_LABEL: Record<SearchMode, StringKey> = {
  keyword: "searchModeKeyword",
  semantic: "searchModeSemantic",
  recommend: "searchModeRecommend",
  // auto is never user-selectable; it degrades to keyword/semantic and is only
  // ever echoed back in a response — labeled as keyword if it ever surfaced.
  auto: "searchModeKeyword",
};

// Viewer search (/search), mode-aware (ADR-0083 §30). The query lives in `?q=`
// so a search can be reloaded, shared and reached from the header field, and
// results update as the user types. Keyword is the always-available FTS floor;
// semantic and recommend appear in the toggle ONLY when the server reports them
// available to this reveal-filtered session (semanticAvailable over
// semanticCapability; recommend over the recommend.opt-in clientPref). When a
// non-keyword mode is requested but the server serves keyword (plugin absent or
// index empty), we say so honestly without failing. Restricted-result hints are
// ignored here: no-access must collapse into the same empty state as no matches.
export function SearchPage() {
  const { t, locale } = useI18n();
  const displayLocale = useDisplayLocale();
  const {
    mode: lensMode,
    activeLens,
    showModePill,
    libraryIDFilter,
    setMode: setLensMode,
  } = useExperienceLens();
  const modeLabel = useExperienceModeLabel();
  const [params, setParams] = useSearchParams();
  const query = params.get("q") ?? "";
  const [mode, setMode] = useState<SearchMode>("keyword");
  const [caps, setCaps] = useState<SemanticCapabilityInfo[]>([]);
  const [prefs, setPrefs] = useState<ClientPref[]>([]);
  const [searchSurfaces, setSearchSurfaces] = useState<PluginSurfaceDescriptor[]>([]);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const live = useLiveSearch(query, mode, libraryIDFilter);
  useSearchShortcut(inputRef);

  // Probe availability once. Either probe failing simply leaves that mode out of
  // the toggle (keyword stays available), so the surface degrades gracefully.
  useEffect(() => {
    let alive = true;
    void Promise.allSettled([fetchSemanticCapability(), fetchClientPrefs()]).then(([c, p]) => {
      if (!alive) return;
      if (c.status === "fulfilled") setCaps(c.value);
      if (p.status === "fulfilled") setPrefs(p.value);
    });
    const appStore = isBeamfallAppStoreHost();
    void fetchPluginSurfaces("search", displayLocale)
      .then((surfaces) => {
        if (alive) {
          setSearchSurfaces(surfaces.filter((s) => isPluginSurfaceAllowedForHost(s, appStore)));
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [displayLocale]);

  const modes = availableModes(caps, prefs);
  // If the selected mode is no longer offered (caps/prefs changed), fall back to
  // keyword so the toggle and the request never disagree.
  useEffect(() => {
    if (!modes.includes(mode)) setMode("keyword");
  }, [modes, mode]);

  function setQuery(next: string) {
    // Replace, so Back leaves the search instead of undoing it a letter at a time,
    // while keeping active `?mode=` lens parameters intact.
    const nextParams = new URLSearchParams(params);
    nextParams.delete("shared");
    if (next) nextParams.set("q", next);
    else nextParams.delete("q");
    setParams(nextParams, { replace: true });
  }

  function clear() {
    setQuery("");
    inputRef.current?.focus();
  }

  const deferredItems = useDeferredValue(live.items);
  const deferredResultTerm = useDeferredValue(live.resultTerm);
  const scopedItems = useMemo(
    () =>
      deferredItems ? deferredItems.filter((item) => itemMatchesLens(item, activeLens)) : null,
    [deferredItems, activeLens],
  );

  const featuredPerson =
    mode === "keyword" && deferredResultTerm === query.trim()
      ? exactPersonResult(scopedItems ?? [], deferredResultTerm)
      : undefined;

  // Rows found only through a container that is itself a result fold under it (CORE-2525).
  const { rows, nested } = useMemo(
    () => nestUnderContainers(scopedItems ?? [], deferredResultTerm, displayLocale),
    [scopedItems, deferredResultTerm, displayLocale],
  );
  const groups = useMemo(
    () =>
      groupSearchRows(
        rows.filter((row) => row.id !== featuredPerson?.id),
        t,
        [displayLocale, locale],
      ),
    [rows, featuredPerson?.id, t, displayLocale, locale],
  );
  // Playable results are the player's queue in the order they are shown (CORE-1143).
  const queue = useMemo(
    () =>
      playQueueOf(
        groups.flatMap((group) =>
          group.rows.flatMap((row) => [row, ...(nested.get(row.id) ?? [])]),
        ),
      ),
    [groups, nested],
  );
  const total = scopedItems?.length ?? 0;
  const answered = scopedItems !== null && !live.failed;
  // 4-state honesty: requested non-keyword but keyword was served → the plugin
  // is absent or the index is empty; say so without failing.
  // Only once the current query and mode have been answered, not while they load.
  const fellBack = answered && !live.loading && mode !== "keyword" && live.servedMode === "keyword";
  const remote = usePeerSearch(mode === "keyword" && lensMode === "all" ? live.term : "");
  const noResults =
    Boolean(live.term) && answered && total === 0 && !remote.pending && !remote.hits.length;

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="medium" className="max-w-3xl gap-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <IconHeading icon={Search} title={t("search")} />
          {showModePill && <ModeLensPill variant="inline" />}
        </div>
        {lensMode !== "all" && (
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--text-secondary)]">
            <span>
              {t("lensSearchScopedTo", {
                mode: modeLabel(activeLens),
                count: activeLens.libraryIDs.length,
                libraries: activeLens.libraryIDs.length === 1 ? t("library") : t("libraries"),
              })}
            </span>
            <button
              type="button"
              className="underline hover:text-[var(--text-primary)]"
              onClick={() => startTransition(() => setLensMode("all"))}
            >
              {t("lensSearchAllLibraries")}
            </button>
          </div>
        )}
        <form onSubmit={(e) => e.preventDefault()} className="flex flex-wrap gap-2">
          <Input
            ref={inputRef}
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("searchPlaceholder")}
            aria-label={t("search")}
            aria-keyshortcuts="/ Control+K Meta+K"
            autoFocus
            className="min-w-48 flex-1"
          />
          {modes.length > 1 && (
            <Select
              value={mode}
              onValueChange={(v) => startTransition(() => setMode(v as SearchMode))}
            >
              <SelectTrigger className="w-40" aria-label={t("searchModeLabel")}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {modes.map((m) => (
                  <SelectItem key={m} value={m}>
                    {t(MODE_LABEL[m])}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
          {/* The no-results state carries its own Clear; a second one beside the field made three
              clear controls for one query (CORE-4511). */}
          {query && !noResults && (
            <Button type="button" variant="outline" onClick={clear}>
              {t("searchClear")}
            </Button>
          )}
        </form>
        {(remote.hits.length > 0 || remote.pending || remote.failed.length > 0) && (
          <section className="space-y-3">
            <h2 className="text-lg font-semibold">{t("circleSharedLibraries")}</h2>
            <SharedResults
              compact
              key={live.term + params.get("shared")}
              results={remote}
              initial={params.get("shared") ?? undefined}
            />
          </section>
        )}
        {remote.hits.length > 0 && total > 0 && (
          <h2 className="text-lg font-semibold">{t("circleDevelopment")}</h2>
        )}
        {live.failed && <InlineAlert tone="danger">{t("searchUnavailable")}</InlineAlert>}
        {fellBack && (
          <p className="text-sm text-[var(--text-secondary)]" role="status">
            {t("searchModeFellBackToKeyword")}
          </p>
        )}
        {!live.term && <SearchEmpty title={t("searchPrompt")} lead={t("searchPromptLead")} />}
        {noResults && (
          <SearchEmpty
            title={t("searchNoResultsFor", { query: live.resultTerm })}
            lead={t("searchNoResultsLead")}
            action={
              <Button type="button" variant="outline" onClick={clear}>
                {t("searchClear")}
              </Button>
            }
          />
        )}
        {live.term && answered && total > 0 && (
          <section aria-labelledby="search-results-heading" className="flex flex-col gap-4">
            <div>
              <h2 id="search-results-heading" className="sr-only">
                {t("searchResults")}
              </h2>
              <p className="text-sm text-[var(--text-secondary)]" role="status">
                {searchCountLabel(t, total, live.resultTerm, live.hasMore)}
              </p>
            </div>
            {live.moreFailed && <InlineAlert tone="danger">{t("searchUnavailable")}</InlineAlert>}
            {featuredPerson && (
              <SearchPersonCredits
                key={featuredPerson.id}
                person={featuredPerson}
                lens={activeLens}
              />
            )}
            {groups.map((group, groupIndex) => (
              <section key={group.key} aria-label={group.label} className="flex flex-col gap-2">
                <h3 className="text-base font-semibold text-[var(--text-primary)]">
                  {group.label}
                </h3>
                <ul className="bf-grid">
                  {group.rows.map((item, index) => (
                    <MediaItemCard
                      key={`${item.kind}:${item.id}`}
                      // The card's second line carries the year and Library so
                      // same-titled results can be told apart.
                      item={{
                        ...item,
                        summary: searchRowDetail(item) || item.summary,
                      }}
                      posInSet={index + 1}
                      setSize={group.rows.length}
                      queue={queue}
                      priority={groupIndex === 0 && index < 6}
                    />
                  ))}
                </ul>
                {group.rows.map((row) => {
                  const held = nested.get(row.id);
                  if (!held) return null;
                  return (
                    <details key={`nested:${row.id}`} className="flex flex-col gap-2">
                      <summary className="cursor-pointer text-sm text-[var(--text-secondary)]">
                        {t("searchContainerMatches", {
                          count: held.length,
                          title: row.title,
                        })}
                      </summary>
                      <ul className="bf-grid mt-2">
                        {held.map((item, index) => (
                          <MediaItemCard
                            key={`${item.kind}:${item.id}`}
                            item={{
                              ...item,
                              summary: searchRowDetail(item) || item.summary,
                            }}
                            posInSet={index + 1}
                            setSize={held.length}
                            queue={queue}
                            nameContainer={false}
                          />
                        ))}
                      </ul>
                    </details>
                  );
                })}
              </section>
            ))}
            {live.hasMore && answered && (
              <Button
                type="button"
                variant="outline"
                onClick={live.loadMore}
                disabled={live.loading || live.loadingMore}
              >
                {live.loadingMore ? t("loading") : t("loadMore")}
              </Button>
            )}
          </section>
        )}
        {live.term.trim().length >= 2 &&
          searchSurfaces.map((surface) => (
            <PluginSurfaceRenderer
              key={`${surface.pluginID}:${surface.surfaceID}`}
              surface={surface}
              query={live.term}
              showWorkflowLink
            />
          ))}
      </PageContainer>
    </AppShell>
  );
}

/** A featured credit card gets its library label from all visible credits. */
function SearchPersonCredits({ person, lens }: { person: SearchResultItem; lens: ExperienceMode }) {
  const { t, locale } = useI18n();
  const { manifest } = useSession();
  const [credits, setCredits] = useState<SourceItem[]>([]);
  useEffect(() => {
    const request = new AbortController();
    void fetchMediaForEntity(person.id, request.signal, { rollUp: true })
      .then((items) => {
        if (!request.signal.aborted) setCredits(items);
      })
      .catch(() => {
        // The person card still links to the full credits when this preview fails.
      });
    return () => request.abort();
  }, [person.id]);

  const visible = credits.filter((item) => itemMatchesLens(item, lens));
  const libraryIDs = new Set(visible.map((item) => item.libraryID));
  const libraries = manifest?.libraries ?? [];
  const libraryTitles = [
    ...new Set(
      libraries.filter((library) => libraryIDs.has(library.id)).map((library) => library.title),
    ),
  ].sort((a, b) => a.localeCompare(b, locale));
  const preview = visible.slice(0, 8);

  return (
    <section aria-label={person.title} className="flex flex-col gap-3">
      <ul className="bf-grid">
        <MediaItemCard
          item={{ ...person, summary: libraryTitles.join(" & ") || undefined }}
          posInSet={1}
          setSize={1}
          priority
        />
      </ul>
      {preview.length > 0 && (
        <section aria-label={t("personAppearsIn")} className="flex flex-col gap-2">
          <h3 className="text-base font-semibold text-[var(--text-primary)]">
            {t("personAppearsIn")}
          </h3>
          <ul className="bf-grid">
            {preview.map((item, index) => (
              <MediaItemCard
                key={item.id}
                item={item}
                compactCaption={[
                  libraries.find((library) => library.id === item.libraryID)?.title,
                  item.year || undefined,
                ]
                  .filter(Boolean)
                  .join(" · ")}
                posInSet={index + 1}
                setSize={preview.length}
              />
            ))}
          </ul>
        </section>
      )}
    </section>
  );
}

// A calm centered zero-state for the search surface — reuses the Viewer's
// `.bf-empty` card (chrome.css, "never a grey void") so the pre-query and
// no-matches states read as intentional rather than a floating box over black.
function SearchEmpty({ title, lead, action }: { title: string; lead: string; action?: ReactNode }) {
  return (
    <div className="bf-empty flex flex-col gap-2">
      {/* The action stays outside the live region so its label is not announced as status text. */}
      <div className="flex flex-col gap-2" role="status">
        <p className="text-lg font-semibold text-[var(--text-primary)]">{title}</p>
        <p className="text-sm text-[var(--text-secondary)]">{lead}</p>
      </div>
      {action}
    </div>
  );
}

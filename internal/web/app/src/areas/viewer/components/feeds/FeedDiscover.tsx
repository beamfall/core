import { ChevronDown } from "lucide-react";
import { type ReactNode, useEffect, useId, useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Popover } from "@/components/ui/astryx-primitives";
import { Button } from "@/components/ui/button";
import {
  type FeedCategory,
  type FeedSuggestion,
  type FeedSuggestionGroup,
  type FeedTrendingResult,
  fetchCategoryFeeds,
  fetchFeedCategories,
  fetchFollowSuggestions,
  fetchSourceItems,
  fetchTrendingFeeds,
  type SourceItem,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { discoveryPicks } from "./discoveryRanking";

type CategoryState =
  | { kind: "none" }
  | { kind: "loading"; category: FeedCategory }
  | { kind: "failed"; category: FeedCategory }
  | { kind: "results"; category: FeedCategory; results: FeedTrendingResult[] };

// The Discover layout of the follow panel (CORE-2966), in order: Trending
// (only when the operator enabled a source and it answered), "because you
// follow" rows built on this server, the Editions slot, then directory
// categories. Every section is best-effort: an empty answer or a failure
// renders nothing, so a server with no directory shows only on-box rows.
export function FeedDiscover({
  discover = false,
  libraryID,
  follows = [],
  personalize = false,
  hidden = () => false,
  reveal = false,
  query = "",
  onCategory,
  language,
  region,
  renderResults,
  renderSuggestions,
}: {
  discover?: boolean;
  libraryID?: string;
  follows?: string[];
  personalize?: boolean;
  hidden?: (value: string) => boolean;
  reveal?: boolean;
  query?: string;
  onCategory?: () => void;
  language?: string;
  region?: string;
  renderResults: (results: ReadonlyArray<FeedTrendingResult>) => ReactNode;
  renderSuggestions: (items: ReadonlyArray<FeedSuggestion>) => ReactNode;
}) {
  const t = useT();
  const id = useId();
  const [trending, setTrending] = useState<FeedTrendingResult[]>([]);
  const [suggestions, setSuggestions] = useState<FeedSuggestionGroup[]>([]);
  const [categories, setCategories] = useState<FeedCategory[]>([]);
  const [category, setCategory] = useState<CategoryState>({ kind: "none" });

  useEffect(() => {
    let live = true;
    fetchTrendingFeeds(region, language)
      .then((results) => live && setTrending(results))
      .catch(() => live && setTrending([]));
    fetchFeedCategories(language)
      .then((results) => live && setCategories(results))
      .catch(() => live && setCategories([]));
    setCategory({ kind: "none" });
    return () => {
      live = false;
    };
  }, [language, region]);

  useEffect(() => {
    let live = true;
    fetchFollowSuggestions()
      .then((groups) => live && setSuggestions(groups.filter((group) => group.items.length > 0)))
      .catch(() => live && setSuggestions([]));
    return () => {
      live = false;
    };
  }, []);

  // The last category picked wins: a slower answer for an earlier pick is
  // dropped by comparing the category still showing.
  async function browse(next: FeedCategory) {
    onCategory?.();
    setCategory({ kind: "loading", category: next });
    try {
      const results = await fetchCategoryFeeds(next.id, region, language);
      setCategory((current) =>
        current.kind !== "none" && current.category.id === next.id
          ? { kind: "results", category: next, results }
          : current,
      );
    } catch {
      setCategory((current) =>
        current.kind !== "none" && current.category.id === next.id
          ? { kind: "failed", category: next }
          : current,
      );
    }
  }

  const [history, setHistory] = useState<SourceItem[]>([]);
  useEffect(() => {
    if (!personalize || !libraryID) {
      setHistory([]);
      return;
    }
    const controller = new AbortController();
    fetchSourceItems(
      {
        kind: "recently-played",
        libraryID,
        entityID: "",
        fieldFilters: null,
        limit: 40,
        offset: 0,
      },
      controller.signal,
    )
      .then((rows) => {
        if (!controller.signal.aborted) setHistory(rows);
      })
      .catch(() => {
        if (!controller.signal.aborted) setHistory([]);
      });
    return () => controller.abort();
  }, [libraryID, personalize]);
  const [showChart, setShowChart] = useState(false);
  const [open, setOpen] = useState(false);
  if (query) {
    const normalize = (value: string) =>
      value.normalize("NFD").replace(/\p{M}/gu, "").toLocaleLowerCase();
    const terms = normalize(query).split(/\s+/);
    const matches = (title: string) => terms.every((term) => normalize(title).includes(term));
    const pool = category.kind === "results" ? [...category.results, ...trending] : trending;
    const shows = [
      ...new Map(
        pool.filter((item) => matches(item.title)).map((item) => [item.feedURL, item]),
      ).values(),
    ];
    const topics = categories.filter((item) => matches(item.label));
    const local = suggestions.flatMap((group) => group.items).filter((item) => matches(item.title));
    return (
      <section className="flex flex-col gap-4">
        {topics.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {topics.map((item) => (
              <Button key={item.id} size="sm" variant="outline" onClick={() => void browse(item)}>
                {item.label}
              </Button>
            ))}
          </div>
        )}
        <p className="text-sm text-[var(--text-secondary)]">{t("discoverSearchHint", { query })}</p>
        {shows.length > 0 && renderResults(shows)}
        {local.length > 0 &&
          renderSuggestions([
            ...new Map(local.map((item) => [item.subscriptionID, item])).values(),
          ])}
      </section>
    );
  }
  const picks =
    discover && !reveal && category.kind === "none"
      ? discoveryPicks(trending, suggestions, follows, personalize ? history : [], hidden)
      : null;
  const hasPicks = !!picks && (picks.ranked.length > 0 || picks.related.length > 0);
  const canChoose = hasPicks && trending.length > 0;
  const showingPicks = hasPicks && (!canChoose || !showChart);
  const choices = (
    <ul className="m-0 flex list-none gap-2 flex-wrap p-0">
      <li>
        <Button
          size="sm"
          variant={category.kind === "none" ? "default" : "outline"}
          aria-pressed={category.kind === "none"}
          onClick={() => {
            onCategory?.();
            setCategory({ kind: "none" });
            setOpen(false);
          }}
        >
          {t("listenCategories")}
        </Button>
      </li>
      {categories.map((entry) => {
        const selected = category.kind !== "none" && category.category.id === entry.id;
        return (
          <li key={entry.id}>
            <Button
              type="button"
              size="sm"
              variant={selected ? "default" : "outline"}
              aria-pressed={selected}
              onClick={() => {
                void browse(entry);
                setOpen(false);
              }}
            >
              {entry.label}
            </Button>
          </li>
        );
      })}
    </ul>
  );
  const switcher = canChoose && (
    <div className="flex items-center gap-2">
      <Button
        variant={showChart ? "ghost" : "secondary"}
        aria-pressed={!showChart}
        onClick={() => {
          setShowChart(false);
          onCategory?.();
        }}
      >
        {t("discoverPicks")}
      </Button>
      <Button
        variant={showChart ? "secondary" : "ghost"}
        aria-pressed={showChart}
        onClick={() => {
          setShowChart(true);
          onCategory?.();
        }}
      >
        {t("feedsTrendingHeading")}
      </Button>
    </div>
  );
  return (
    <>
      {!categories.length && switcher}
      {categories.length > 0 && (
        <section aria-labelledby={`${id}-categories`} className="flex flex-col gap-2">
          <h3 id={`${id}-categories`} className="sr-only">
            {t("feedsCategoriesHeading")}
          </h3>
          {discover ? (
            <div className="flex flex-wrap items-center justify-between gap-2">
              {switcher || (
                <h3
                  className="bf-section-title m-0"
                  id={category.kind === "none" ? id + "-trending" : id + "-category"}
                >
                  {category.kind !== "none"
                    ? category.category.label
                    : showingPicks
                      ? t("discoverPicks")
                      : trending.length
                        ? t("feedsTrendingHeading")
                        : t("feedsCategoriesHeading")}
                </h3>
              )}
              <Popover.Root open={open} onOpenChange={setOpen}>
                <Popover.Trigger render={<Button variant="ghost" size="sm" />}>
                  {category.kind === "none" ? t("listenCategories") : t("feedsCategoriesHeading")}{" "}
                  <ChevronDown aria-hidden className="size-4" />
                </Popover.Trigger>
                <Popover.Portal>
                  <Popover.Positioner sideOffset={6} align="end" className="bf-card-menu-layer">
                    <Popover.Popup className="bf-filter-popover" data-register="viewer">
                      <Popover.Title className="bf-filter-popover-title">
                        {t("feedsCategoriesHeading")}
                      </Popover.Title>
                      {choices}
                    </Popover.Popup>
                  </Popover.Positioner>
                </Popover.Portal>
              </Popover.Root>
            </div>
          ) : (
            choices
          )}
          {category.kind !== "none" && (
            <section aria-labelledby={`${id}-category`} className="flex flex-col gap-2">
              {!discover && (
                <h4 id={`${id}-category`} className="m-0 text-sm font-semibold">
                  {category.category.label}
                </h4>
              )}
              <div aria-live="polite">
                {category.kind === "loading" && (
                  <p className="m-0 text-sm text-[var(--text-muted)]">
                    {t("feedsCategoryLoading")}
                  </p>
                )}
                {category.kind === "failed" && (
                  <InlineAlert tone="danger">{t("feedsCategoryFailed")}</InlineAlert>
                )}
                {category.kind === "results" && category.results.length === 0 && (
                  <p className="m-0 text-sm text-[var(--text-muted)]">{t("feedsCategoryEmpty")}</p>
                )}
              </div>
              {category.kind === "results" &&
                category.results.length > 0 &&
                renderResults(category.results)}
            </section>
          )}
        </section>
      )}
      {picks && showingPicks && (
        <section className="flex flex-col gap-3" aria-labelledby={id + "-picks"}>
          <h3
            id={id + "-picks"}
            className={canChoose || categories.length ? "sr-only" : "bf-section-title m-0"}
          >
            {t("discoverPicks")}
          </h3>
          <p className="text-sm text-[var(--text-secondary)]">
            {t(personalize ? "discoverWhy" : "discoverWhyFollows")}
          </p>
          {picks.ranked.length > 0 && renderResults(picks.ranked)}
          {picks.related.map((group, index) => (
            <div key={group.anchorTitle + index}>
              <h4 className="text-sm font-medium">
                {t("feedsBecauseYouFollow", { title: group.anchorTitle })}
              </h4>
              {group.via.length > 0 && (
                <p className="text-xs text-[var(--text-muted)]">
                  {t("feedsSuggestionVia", { names: group.via.join(", ") })}
                </p>
              )}
              {renderSuggestions(group.items)}
            </div>
          ))}
        </section>
      )}
      {category.kind === "none" && !showingPicks && (
        <>
          {trending.length > 0 && (
            <section aria-label={t("feedsTrendingHeading")} className="flex flex-col gap-2">
              {(!discover || !categories.length) && !hasPicks && (
                <h3 id={`${id}-trending`} className="bf-section-title m-0">
                  {t("feedsTrendingHeading")}
                </h3>
              )}
              {renderResults(trending)}
            </section>
          )}
          {(!picks || (!hasPicks && !trending.length)) &&
            suggestions.map((group, index) => (
              <section
                key={`${group.anchorTitle}-${index}`}
                aria-labelledby={`${id}-suggest-${index}`}
                className="flex flex-col gap-2"
              >
                <h3 id={`${id}-suggest-${index}`} className="bf-section-title m-0">
                  {t("feedsBecauseYouFollow", { title: group.anchorTitle })}
                </h3>
                {group.via.length > 0 && (
                  <p className="m-0 text-sm text-[var(--text-muted)]">
                    {t("feedsSuggestionVia", { names: group.via.join(", ") })}
                  </p>
                )}
                {renderSuggestions(group.items)}
              </section>
            ))}
          <EditionsSlot />
        </>
      )}
    </>
  );
}

// The Editions shelf (curated collections) has its place in the layout but no
// content source yet: it renders nothing until one exists (podcasts design
// §8.2, NEW-PC14).
function EditionsSlot(): null {
  return null;
}

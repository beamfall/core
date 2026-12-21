import { type ReactNode, useEffect, useId, useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  type FeedCategory,
  type FeedSuggestion,
  type FeedSuggestionGroup,
  type FeedTrendingResult,
  fetchCategoryFeeds,
  fetchFeedCategories,
  fetchFollowSuggestions,
  fetchTrendingFeeds,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";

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
  language,
  region,
  renderResults,
  renderSuggestions,
}: {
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

  return (
    <>
      {categories.length > 0 && (
        <section aria-labelledby={`${id}-categories`} className="flex flex-col gap-2">
          <h3 id={`${id}-categories`} className="sr-only">
            {t("feedsCategoriesHeading")}
          </h3>
          <ul className="m-0 flex list-none gap-2 overflow-x-auto px-1 py-2 [scrollbar-width:thin]">
            <li>
              <Button
                size="sm"
                variant={category.kind === "none" ? "default" : "outline"}
                aria-pressed={category.kind === "none"}
                onClick={() => setCategory({ kind: "none" })}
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
                    onClick={() => void browse(entry)}
                  >
                    {entry.label}
                  </Button>
                </li>
              );
            })}
          </ul>
          {category.kind !== "none" && (
            <section aria-labelledby={`${id}-category`} className="flex flex-col gap-2">
              <h4 id={`${id}-category`} className="m-0 text-sm font-semibold">
                {category.category.label}
              </h4>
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
      {category.kind === "none" && (
        <>
          {trending.length > 0 && (
            <section aria-labelledby={`${id}-trending`} className="flex flex-col gap-2">
              <h3 id={`${id}-trending`} className="bf-section-title m-0">
                {t("feedsTrendingHeading")}
              </h3>
              {renderResults(trending)}
            </section>
          )}
          {suggestions.map((group, index) => (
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

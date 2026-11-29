import { type FormEvent, useId, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { graphqlErrorCode } from "@/lib/api";
import {
  type FeedSearchResult,
  type FeedSubscription,
  type FeedSuggestion,
  type FeedTrendingResult,
  followFeed,
  searchFeeds,
  setFollow,
} from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import {
  asFeedURL,
  canDiscoverFeedURL,
  DEFAULT_LATEST_N,
  errorClassKey,
  FOLLOW_POLICIES,
  feedSearchErrorMessage,
  followErrorClass,
  policyHintKey,
  policyLabelKey,
} from "../../lib/feeds";
import { FeedDiscover } from "./FeedDiscover";

type SearchState =
  | { kind: "idle" }
  | { kind: "searching" }
  | { kind: "failed"; message?: string }
  | { kind: "results"; query: string; results: FeedSearchResult[] }
  | { kind: "address"; feedURL: string };

/** The language and region subtags of a BCP 47 tag ("zh-Hant-TW" is zh and tw). */
function localeSubtags(locale: string): { language?: string; region?: string } {
  try {
    const parsed = new Intl.Locale(locale);
    return { language: parsed.language.toLowerCase(), region: parsed.region?.toLowerCase() };
  } catch {
    const [language, region] = locale.split("-");
    return { language: language?.toLowerCase(), region: region?.toLowerCase() };
  }
}

// Follow a feed (CORE-2957): search the plugins' feed directories or paste a
// feed address, pick how entries download (Latest 3 by default), then Follow.
// Everything is not offered here: it needs the catalogue size, which the
// followed feed's row shows before confirming.
export function FeedFollowPanel({
  libraryID,
  onFollowed,
}: {
  libraryID: string;
  onFollowed: (subscription: FeedSubscription) => void;
}) {
  const t = useT();
  const id = useId();
  const locale = useDisplayLocale();
  const [input, setInput] = useState("");
  const [state, setState] = useState<SearchState>({ kind: "idle" });
  // Bumped by each search and each clear, so a search answered after the
  // field changed cannot replace what is showing now.
  const searchSeq = useRef(0);
  const [policy, setPolicy] = useState<string>("latest");
  const [following, setFollowing] = useState<string | null>(null);
  const [followed, setFollowed] = useState<Set<string>>(() => new Set());
  // null: no failure; "" a failure without a classified cause.
  const [followFailed, setFollowFailed] = useState<string | null>(null);

  const { language, region } = localeSubtags(locale);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const value = input.trim();
    const seq = ++searchSeq.current;
    setFollowFailed(null);
    if (!value) {
      setState({ kind: "idle" });
      return;
    }
    const feedURL = asFeedURL(value);
    if (feedURL && !canDiscoverFeedURL(feedURL)) {
      setState({ kind: "address", feedURL });
      return;
    }
    setState({ kind: "searching" });
    try {
      const results = await searchFeeds(feedURL ?? value);
      if (seq !== searchSeq.current) return;
      if (feedURL && results.length === 0) {
        setState({ kind: "address", feedURL });
        return;
      }
      setState({ kind: "results", query: value, results });
    } catch (err) {
      if (seq !== searchSeq.current) return;
      if (feedURL && (graphqlErrorCode(err) !== "INVALID" || hasOpaqueQuery(feedURL))) {
        // Keep direct Follow available when discovery fails on quota (THROTTLED),
        // the 1 MiB discovery cap, an upstream error, or an opaque query that
        // followFeed still accepts for a valid HTTPS feed URL.
        setState({ kind: "address", feedURL });
        return;
      }
      setState({ kind: "failed", message: feedSearchErrorMessage(err) });
    }
  }

  // key names the row in `following` and `followed`: a feed address, or
  // "sub:<id>" for a suggestion, which is followed by its Subscription id.
  async function runFollow(key: string, action: () => Promise<void>) {
    setFollowing(key);
    setFollowFailed(null);
    try {
      await action();
      setFollowed((prev) => new Set(prev).add(key));
    } catch (err) {
      setFollowFailed(followErrorClass(err));
    } finally {
      setFollowing(null);
    }
  }

  function follow(feedURL: string) {
    return runFollow(feedURL, async () => {
      onFollowed(
        await followFeed(feedURL, {
          libraryID,
          downloadPolicy: policy,
          latestN: policy === "latest" ? DEFAULT_LATEST_N : undefined,
        }),
      );
    });
  }

  // A suggestion is already on this server: follow its Subscription for this
  // profile instead of adding the feed again.
  function followSuggestion(subscriptionID: string) {
    return runFollow(`sub:${subscriptionID}`, async () => {
      await setFollow(subscriptionID, true);
    });
  }

  function followButton(key: string, title: string, onFollow: () => Promise<void>) {
    const done = followed.has(key);
    return (
      <Button
        type="button"
        size="sm"
        disabled={done || following !== null}
        aria-label={done ? undefined : t("feedsFollowLabel", { title })}
        onClick={() => void onFollow()}
      >
        {done ? t("feedsFollowingNow") : t("feedsFollow")}
      </Button>
    );
  }

  // Every Discover result says where it came from (provenance, CORE-2966).
  function trendingSourceKey(source: string) {
    switch (source) {
      case "directory-index":
        return "feedsTrendingSourceIndex";
      case "directory-chart":
        return "feedsTrendingSourceChart";
      case "directory-search":
        return "feedsTrendingSourceSearch";
      case "local":
        return "feedsSuggestionSourceLocal";
      default:
        return null;
    }
  }

  function resultRow(row: {
    key: string;
    title: string;
    artworkURL?: string | null;
    source?: string;
    description?: string | null;
    onFollow: () => Promise<void>;
  }) {
    const title = row.title || t("feedsUntitled");
    const sourceKey = row.source ? trendingSourceKey(row.source) : null;
    return (
      <li key={row.key} className="flex items-center gap-3">
        <FeedArtwork title={title} src={row.artworkURL} />
        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex flex-wrap items-baseline gap-2">
            <span className="font-medium">{title}</span>
            {sourceKey && <span className="text-xs text-[var(--text-muted)]">{t(sourceKey)}</span>}
          </div>
          {row.description && (
            <span className="break-words text-sm text-[var(--text-muted)]">
              {brief(row.description)}
            </span>
          )}
        </div>
        {followButton(row.key, title, row.onFollow)}
      </li>
    );
  }

  function resultList(results: ReadonlyArray<FeedSearchResult | FeedTrendingResult>) {
    return (
      <ul className="m-0 flex list-none flex-col gap-2 p-0">
        {results.map((result) =>
          resultRow({
            key: result.feedURL,
            title: result.title,
            artworkURL: result.artworkURL,
            source: "source" in result ? result.source : undefined,
            description: result.description,
            onFollow: () => follow(result.feedURL),
          }),
        )}
      </ul>
    );
  }

  function suggestionList(items: ReadonlyArray<FeedSuggestion>) {
    return (
      <ul className="m-0 flex list-none flex-col gap-2 p-0">
        {items.map((item) =>
          resultRow({
            key: `sub:${item.subscriptionID}`,
            title: item.title,
            artworkURL: item.artworkURL,
            source: item.source,
            onFollow: () => followSuggestion(item.subscriptionID),
          }),
        )}
      </ul>
    );
  }

  return (
    <section aria-labelledby={`${id}-heading`} className="flex flex-col gap-4">
      <h2 id={`${id}-heading`} className="bf-section-title m-0 text-lg font-semibold">
        {t("feedsFollowHeading")}
      </h2>
      <form role="search" className="flex flex-wrap items-center gap-2" onSubmit={submit}>
        <label htmlFor={`${id}-query`} className="sr-only">
          {t("feedsSearchLabel")}
        </label>
        <Input
          id={`${id}-query`}
          type="search"
          data-unsaved-until-submit
          className="max-w-xl flex-1"
          placeholder={t("feedsSearchLabel")}
          value={input}
          onChange={(event) => {
            const next = event.target.value;
            setInput(next);
            if (!next.trim()) {
              // Clearing the field leaves any search and shows Trending again.
              searchSeq.current++;
              setState({ kind: "idle" });
            }
          }}
        />
        <Button type="submit" variant="outline" disabled={state.kind === "searching"}>
          {t("feedsSearchButton")}
        </Button>
      </form>

      <fieldset className="m-0 flex flex-col gap-1 border-0 p-0">
        <legend className="mb-1 text-sm font-medium">{t("feedsPolicyLabel")}</legend>
        <div className="flex flex-wrap gap-x-5 gap-y-1">
          {FOLLOW_POLICIES.map((value) => (
            <label key={value} className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name={`${id}-policy`}
                value={value}
                checked={policy === value}
                onChange={() => setPolicy(value)}
              />
              {t(policyLabelKey(value), { count: DEFAULT_LATEST_N })}
            </label>
          ))}
        </div>
        <p className="m-0 text-sm text-[var(--text-muted)]">{t(policyHintKey(policy))}</p>
      </fieldset>

      <div aria-live="polite" className="flex flex-col gap-2">
        {state.kind === "searching" && (
          <p className="m-0 text-sm text-[var(--text-muted)]">{t("feedsSearching")}</p>
        )}
        {state.kind === "failed" && (
          <p role="alert" className="m-0 text-sm text-[var(--state-danger)]">
            {state.message || t("feedsSearchFailed")}
          </p>
        )}
        {state.kind === "results" && state.results.length === 0 && (
          <p className="m-0 text-sm text-[var(--text-muted)]">
            {t("feedsNoResults", { query: state.query })}
          </p>
        )}
        {followFailed !== null && (
          <p role="alert" className="m-0 text-sm text-[var(--state-danger)]">
            {t("feedsFollowFailed")}
            {followFailed && <> {t(errorClassKey(followFailed))}.</>}
          </p>
        )}
      </div>

      {state.kind === "address" && (
        <ul className="m-0 flex list-none flex-col gap-2 p-0">
          <li className="flex items-center gap-3">
            <FeedArtwork title={t("feedsPastedURL")} />
            <div className="flex min-w-0 flex-1 flex-col">
              <span className="font-medium">{t("feedsPastedURL")}</span>
              <span className="break-all text-sm text-[var(--text-muted)]">{state.feedURL}</span>
            </div>
            {followButton(state.feedURL, t("feedsPastedURL"), () => follow(state.feedURL))}
          </li>
        </ul>
      )}
      {state.kind === "results" && state.results.length > 0 && resultList(state.results)}
      {/* Kept mounted while a search shows, so clearing the field returns to
          Discover without fetching it again. */}
      <div
        hidden={state.kind !== "idle"}
        className={state.kind === "idle" ? "flex flex-col gap-4" : "hidden"}
      >
        <FeedDiscover
          language={language}
          region={region}
          renderResults={resultList}
          renderSuggestions={suggestionList}
        />
      </div>
    </section>
  );
}

// The page's content policy admits only same-origin images, so a directory's
// remote artwork shows as a lettered tile until the server proxies it.
function FeedArtwork({ title, src }: { title: string; src?: string | null }) {
  if (src?.startsWith("/")) {
    return <img src={src} alt="" className="size-12 shrink-0 rounded-md object-cover" />;
  }
  return (
    <span
      aria-hidden
      className="flex size-12 shrink-0 items-center justify-center rounded-md bg-[var(--bg-raised)] text-lg font-semibold text-[var(--text-secondary)]"
    >
      {title.trim().charAt(0).toUpperCase()}
    </span>
  );
}

function hasOpaqueQuery(feedURL: string): boolean {
  try {
    return new URL(feedURL).search.includes(";");
  } catch {
    return false;
  }
}

/** A search result's description cut to a few lines' worth at a word break,
 * so a long publisher blurb does not push the next result off screen. */
function brief(text: string, limit = 240): string {
  const flat = text.replace(/\s+/g, " ").trim();
  if (flat.length <= limit) return flat;
  const cut = flat.slice(0, limit);
  const space = cut.lastIndexOf(" ");
  return `${(space > limit / 2 ? cut.slice(0, space) : cut).trimEnd()}…`;
}

import { ListMusic, Play, Search } from "lucide-react";
import { type FormEvent, type ReactNode, useId, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { graphqlErrorCode } from "@/lib/api";
import {
  type FeedPreview,
  type FeedSearchResult,
  type FeedSubscription,
  type FeedSuggestion,
  type FeedTrendingResult,
  followFeed,
  previewFeed,
  searchFeeds,
  setFollow,
} from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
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
import { mediaPath } from "../../lib/mediaAddress";
import { playState } from "../../lib/trackList";
import { preloadPlayer } from "../../player/preload";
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
  beforeDiscovery,
  discover = false,
}: {
  beforeDiscovery?: ReactNode;
  discover?: boolean;
  libraryID: string;
  onFollowed: (subscription: FeedSubscription) => void;
}) {
  const t = useT();
  const identity = useViewerIdentity();
  const navigate = useNavigate();
  const [previewOpen, setPreviewOpen] = useState<string | null>(null);
  const [previews, setPreviews] = useState<Record<string, FeedPreview>>({});
  const [previewError, setPreviewError] = useState<
    "feedsPreviewFailed" | "feedsPreviewPlayFailed" | null
  >(null);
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

  async function togglePreview(feedURL: string) {
    if (previewOpen === feedURL) {
      setPreviewOpen(null);
      return;
    }
    setPreviewOpen(feedURL);
    setPreviewError(null);
    if (previews[feedURL]) return;
    try {
      const preview = await previewFeed(feedURL, { libraryID });
      setPreviews((prev) => ({ ...prev, [feedURL]: preview }));
    } catch {
      setPreviewError("feedsPreviewFailed");
    }
  }

  // The server registers the episode's stream and answers with the Media it
  // plays as; the ordinary player takes it from there. No Subscription exists.
  async function playPreview(feedURL: string, entryID: string, title: string) {
    setPreviewError(null);
    try {
      const preview = await previewFeed(feedURL, { libraryID, entryID });
      if (!preview.mediaID) throw new Error("no media");
      navigate(mediaPath("watch", preview.mediaID), {
        state: playState(identity, [], { id: preview.mediaID, title }),
      });
    } catch {
      setPreviewError("feedsPreviewPlayFailed");
    }
  }

  function previewPanel(feedURL: string, title: string) {
    if (previewOpen !== feedURL) return null;
    const preview = previews[feedURL];
    return (
      <div className="flex flex-col gap-1" data-preview={feedURL}>
        {!preview && !previewError && (
          <span role="status" className="text-sm text-[var(--text-muted)]">
            {t("feedsPreviewLoading")}
          </span>
        )}
        {previewError && (
          <span role="alert" className="text-sm text-[var(--text-muted)]">
            {t(previewError)}
          </span>
        )}
        {preview && (
          <ul className="m-0 flex list-none flex-col gap-1 p-0">
            {preview.entries.map((entry) => {
              const entryTitle = entry.title || t("feedsUntitled");
              return (
                <li key={entry.entryID} className="flex items-center gap-3 py-1">
                  <button
                    type="button"
                    className="bf-row-play"
                    aria-label={t("feedsPreviewPlay", { title: entryTitle })}
                    onClick={() => void playPreview(feedURL, entry.entryID, entryTitle)}
                    onPointerEnter={preloadPlayer}
                    onFocus={preloadPlayer}
                  >
                    <Play aria-hidden />
                  </button>
                  <span className="min-w-0 flex-1 break-words text-sm">{entryTitle}</span>
                </li>
              );
            })}
          </ul>
        )}
        <span className="sr-only">{title}</span>
      </div>
    );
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
    // A feed address the row can preview before following (CORE-3672).
    // Suggestions have none: they never expose a feed address (CORE-2966).
    previewURL?: string;
  }) {
    const title = row.title || t("feedsUntitled");
    const sourceKey = row.source ? trendingSourceKey(row.source) : null;
    const previewURL = row.previewURL;
    return (
      <li
        key={row.key}
        className="bf-directory-result flex min-w-0 flex-col gap-2 border-b border-[var(--border-hairline)] py-4"
      >
        <div className="bf-directory-body grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-2">
          {discover && previewURL && state.kind === "idle" ? (
            <button
              className="bf-directory-cover overflow-hidden"
              type="button"
              aria-label={t("feedsPreviewShow") + " · " + title}
              aria-expanded={previewOpen === previewURL}
              onClick={() => void togglePreview(previewURL)}
            >
              <FeedArtwork title={title} src={row.artworkURL} />
            </button>
          ) : (
            <FeedArtwork title={title} src={row.artworkURL} />
          )}
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="flex flex-col gap-1 break-words">
              <span className="bf-directory-title font-medium" title={title}>
                {title}
              </span>
              {sourceKey && (
                <span className="text-xs text-[var(--text-muted)]">{t(sourceKey)}</span>
              )}
            </div>
            {row.description && (
              <span className="break-words text-sm text-[var(--text-muted)]">
                {brief(row.description)}
              </span>
            )}
          </div>
          <div className="bf-directory-actions col-start-2 flex flex-wrap items-center gap-2">
            {previewURL && (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-auto max-w-full whitespace-normal py-2"
                title={previewOpen === previewURL ? t("feedsPreviewHide") : t("feedsPreviewShow")}
                aria-expanded={previewOpen === previewURL}
                onClick={() => void togglePreview(previewURL)}
              >
                {discover && state.kind === "idle" && <ListMusic aria-hidden className="size-4" />}
                <span className={discover && state.kind === "idle" ? "sr-only" : undefined}>
                  {previewOpen === previewURL ? t("feedsPreviewHide") : t("feedsPreviewShow")}
                </span>
              </Button>
            )}
            {followButton(row.key, title, row.onFollow)}
          </div>
        </div>
        {previewURL && previewPanel(previewURL, title)}
      </li>
    );
  }

  function resultList(results: ReadonlyArray<FeedSearchResult | FeedTrendingResult>) {
    return (
      <ul
        className={
          discover && state.kind === "idle"
            ? "bf-directory m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(min(100%,9.5rem),1fr))] gap-x-5 gap-y-7 p-0"
            : "m-0 grid list-none grid-cols-[repeat(auto-fit,minmax(min(100%,22rem),1fr))] items-start gap-x-8 p-0"
        }
      >
        {results.map((result) =>
          resultRow({
            key: result.feedURL,
            title: result.title,
            artworkURL: result.artworkURL,
            source: "source" in result ? result.source : undefined,
            description: result.description,
            onFollow: () => follow(result.feedURL),
            previewURL: result.feedURL,
          }),
        )}
      </ul>
    );
  }

  function suggestionList(items: ReadonlyArray<FeedSuggestion>) {
    return (
      <ul className="m-0 grid list-none grid-cols-[repeat(auto-fit,minmax(min(100%,22rem),1fr))] items-start gap-x-8 p-0">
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
      <h2
        id={`${id}-heading`}
        className={discover ? "sr-only" : "bf-section-title m-0 text-lg font-semibold"}
      >
        {t(discover ? "listenDiscover" : "feedsFollowHeading")}
      </h2>
      <form role="search" className="flex flex-wrap items-center gap-2" onSubmit={submit}>
        <label htmlFor={`${id}-query`} className="sr-only">
          {t("feedsSearchLabel")}
        </label>
        <div className="relative min-w-36 flex-1">
          <Search
            aria-hidden
            className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-[var(--text-muted)]"
          />
          <Input
            id={`${id}-query`}
            type="search"
            data-unsaved-until-submit
            className="ps-10"
            placeholder={t("feedsSearchShort")}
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
        </div>
        <Button type="submit" variant="outline" disabled={state.kind === "searching"}>
          {t("feedsSearchButton")}
        </Button>
      </form>

      <details open={!discover} className="text-sm">
        <summary className={discover ? "cursor-pointer text-[var(--text-secondary)]" : "hidden"}>
          {t("feedsPolicyLabel")} · {t(policyLabelKey(policy), { count: DEFAULT_LATEST_N })}
        </summary>
        <fieldset className="m-0 flex flex-col gap-1 border-0 p-0">
          <legend className="mb-1 text-sm font-medium">{t("feedsPolicyLabel")}</legend>
          <div className="flex flex-wrap gap-2">
            {FOLLOW_POLICIES.map((value) => (
              <label
                key={value}
                className="flex cursor-pointer items-center gap-2 rounded-full border border-[var(--border-hairline)] px-3 py-2 text-sm has-checked:border-[var(--accent)] has-checked:bg-[var(--bg-raised)]"
              >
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
      </details>

      <div aria-live="polite" className="flex flex-col gap-2 empty:hidden">
        {state.kind === "searching" && (
          <p className="m-0 text-sm text-[var(--text-muted)]">{t("feedsSearching")}</p>
        )}
        {state.kind === "failed" && (
          <InlineAlert tone="danger">{state.message || t("feedsSearchFailed")}</InlineAlert>
        )}
        {state.kind === "results" && state.results.length === 0 && (
          <p className="m-0 text-sm text-[var(--text-muted)]">
            {t("feedsNoResults", { query: state.query })}
          </p>
        )}
        {followFailed !== null && (
          <InlineAlert tone="danger">
            {t("feedsFollowFailed")}
            {followFailed && <> {t(errorClassKey(followFailed))}.</>}
          </InlineAlert>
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
      {beforeDiscovery}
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
    return (
      <img
        src={src}
        alt=""
        className="row-span-2 size-20 self-start rounded-lg sm:size-24 object-cover"
      />
    );
  }
  return (
    <span
      aria-hidden
      className="row-span-2 flex size-20 self-start sm:size-24 items-center justify-center rounded-md bg-[var(--bg-raised)] text-lg font-semibold text-[var(--text-secondary)]"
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

import {
  Check,
  Download,
  Eye,
  EyeOff,
  LayoutGrid,
  List,
  ListEnd,
  Play,
  Plus,
  Search,
  X,
} from "lucide-react";
import {
  type FormEvent,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router";
import { InlineAlert } from "@/components/layout";
import { Popover } from "@/components/ui/astryx-primitives";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { ActionTooltip } from "@/components/ui/tooltip";
import { getIdentityEpochSignal, graphqlErrorCode } from "@/lib/api";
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
import { useSession, useViewerIdentity } from "@/lib/session";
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
import { formatDuration, playState } from "../../lib/trackList";
import { preloadPlayer } from "../../player/preload";
import { FeedDiscover } from "./FeedDiscover";
import { PreviewDivider, previewRatio } from "./PreviewDivider";
import { queueEpisode } from "./queueEpisode";
import { useHiddenFeeds } from "./useHiddenFeeds";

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
export function FeedFollowPanel(props: React.ComponentProps<typeof FeedFollowContent>) {
  const identity = useViewerIdentity();
  return (
    <FeedFollowContent
      key={JSON.stringify([identity, props.libraryID, props.discover])}
      {...props}
    />
  );
}

function FeedFollowContent({
  libraryID,
  onFollowed,
  beforeDiscovery,
  discover = false,
  follows = [],
}: {
  beforeDiscovery?: ReactNode;
  discover?: boolean;
  follows?: string[];
  libraryID: string;
  onFollowed: (subscription: FeedSubscription) => void;
}) {
  const t = useT();
  const identity = useViewerIdentity();
  const profile = useSession().session?.profileID;
  const hidden = useHiddenFeeds(discover ? profile : undefined);
  const navigate = useNavigate();
  const [expanded, setExpanded] = useState(false);
  const [selected, setSelected] = useState<FeedSearchResult | null>(null);
  const previewOpen = selected?.feedURL;
  const [size, setSize] = useState(() => {
    try {
      const value = Number(localStorage.getItem("beamfall.discover.coverSize"));
      if (value >= 88 && value <= 200) return value;
    } catch {}
    return 128;
  });
  const [list, setList] = useState(false);
  const host = useRef<HTMLElement>(null);
  const [width, setWidth] = useState(0);
  const [ratio, setRatio] = useState(previewRatio);
  const wide = width >= 660;
  const pane = Math.max(300, Math.min(width - 340, Math.round(ratio * width)));
  const previewSeq = useRef(0);
  useLayoutEffect(
    () => () => {
      // The viewer or page can change while the server prepares a stream.
      previewSeq.current++;
    },
    [],
  );
  useLayoutEffect(() => {
    if (wide && previewOpen) {
      host.current
        ?.querySelector<HTMLElement>('.bf-directory-cover[aria-expanded="true"]')
        ?.scrollIntoView?.({ block: "nearest" });
    }
  }, [wide, previewOpen]);
  useEffect(() => {
    if (!discover || !host.current || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setWidth(Math.floor(entry.contentRect.width));
    });
    observer.observe(host.current);
    return () => observer.disconnect();
  }, [discover]);
  function closePreview() {
    previewSeq.current++;
    setSelected(null);
  }
  const [previews, setPreviews] = useState<Record<string, FeedPreview>>({});
  const [previewError, setPreviewError] = useState<string | null>(null);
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
    closePreview();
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

  async function togglePreview(
    feedURL: string,
    title: string,
    artworkURL?: string | null,
    description?: string | null,
    retry = false,
  ) {
    if (!retry && previewOpen === feedURL) {
      closePreview();
      return;
    }
    const request = ++previewSeq.current;
    setExpanded(false);
    setSelected({ feedURL, title, artworkURL, description });
    setPendingEntry(null);
    setQueued(null);
    setPreviewError(null);
    if (previews[feedURL]) return;
    try {
      const preview = await previewFeed(feedURL, { libraryID });
      if (request !== previewSeq.current) return;
      setPreviews((prev) => ({ ...prev, [feedURL]: preview }));
    } catch (err) {
      const reason = followErrorClass(err);
      if (request === previewSeq.current)
        setPreviewError(
          t("feedsPreviewFailed") +
            (reason
              ? " " + t(reason === "parse" ? "discoverReadLimit" : errorClassKey(reason))
              : ""),
        );
    }
  }

  // The server registers the episode's stream and answers with the Media it
  // plays as; the ordinary player takes it from there. No Subscription exists.
  const [pendingEntry, setPendingEntry] = useState<string | null>(null);
  const [queued, setQueued] = useState<string | null>(null);

  async function playPreview(feedURL: string, entryID: string, title: string, enqueue = false) {
    const epoch = getIdentityEpochSignal();
    setPendingEntry(entryID);
    setQueued(null);
    const request = ++previewSeq.current;
    setPreviewError(null);
    try {
      const preview = await previewFeed(feedURL, { libraryID, entryID });
      // Queue intent survives browsing away, but never a profile change.
      if (!enqueue && request !== previewSeq.current) return;
      if (!preview.mediaID) throw new Error("no media");
      if (epoch?.aborted || epoch !== getIdentityEpochSignal()) return;
      if (enqueue) {
        await queueEpisode({ id: preview.mediaID, title }, identity, "end", epoch);
        if (!epoch?.aborted && request === previewSeq.current) setQueued(entryID);
        return;
      }
      navigate(mediaPath("watch", preview.mediaID), {
        state: playState(identity, [], { id: preview.mediaID, title }),
      });
    } catch {
      if (request === previewSeq.current)
        setPreviewError(t(enqueue ? "feedsActionFailed" : "feedsPreviewPlayFailed"));
    } finally {
      if (request === previewSeq.current) setPendingEntry(null);
    }
  }

  const dates = new Intl.DateTimeFormat(locale, { dateStyle: "medium" });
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
            {previewError}
          </span>
        )}
        {previewError && !preview && selected && (
          <Button
            variant="outline"
            size="sm"
            className="self-start"
            onClick={() =>
              void togglePreview(feedURL, title, selected.artworkURL, selected.description, true)
            }
          >
            {t("tryAgain")}
          </Button>
        )}
        {discover && preview && preview.entries.length > 0 && (
          <h4 className="m-0 text-base font-semibold">{t("discoverRecent")}</h4>
        )}
        {preview && !preview.entries.length && <p>{t("discoverEmpty")}</p>}
        {preview && preview.entries.length > 0 && (
          <span className="text-xs text-[var(--text-muted)]">{t("listenPreviewExpiry")}</span>
        )}
        {preview && (
          <ul className="m-0 flex list-none flex-col gap-1 p-0">
            {preview.entries.map((entry) => {
              const entryTitle = entry.title || t("feedsUntitled");
              const date = entry.publishedAt ? Date.parse(entry.publishedAt) : NaN;
              return (
                <li key={entry.entryID} className="flex items-center gap-3 py-1">
                  <button
                    type="button"
                    className="inline-grid size-9 shrink-0 place-items-center rounded-full bg-[var(--bg-raised)] text-[var(--accent-text)] hover:bg-[var(--bg-hover)]"
                    aria-label={t("feedsPreviewPlay", { title: entryTitle })}
                    disabled={pendingEntry !== null}
                    onClick={() => void playPreview(feedURL, entry.entryID, entryTitle)}
                    onPointerEnter={preloadPlayer}
                    onFocus={preloadPlayer}
                  >
                    <Play aria-hidden className="size-4" />
                  </button>
                  <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="break-words text-sm">{entryTitle}</span>
                    {Number.isFinite(date) && (
                      <time
                        dateTime={entry.publishedAt ?? undefined}
                        className="text-xs text-[var(--text-muted)]"
                      >
                        {dates.format(date)}
                      </time>
                    )}
                  </div>
                  {entry.durationSeconds > 0 && (
                    <span className="text-xs tabular-nums text-[var(--text-muted)]">
                      {formatDuration(entry.durationSeconds)}
                    </span>
                  )}
                  <ActionTooltip label={t("listenAdd", { title: entryTitle })}>
                    <button
                      type="button"
                      className="bf-row-play shrink-0"
                      aria-label={t("listenAdd", { title: entryTitle })}
                      disabled={pendingEntry !== null}
                      aria-busy={pendingEntry === entry.entryID}
                      onClick={() => void playPreview(feedURL, entry.entryID, entryTitle, true)}
                    >
                      {queued === entry.entryID ? <Check aria-hidden /> : <ListEnd aria-hidden />}
                    </button>
                  </ActionTooltip>
                  {queued === entry.entryID && (
                    <span role="status" className="sr-only">
                      {t("cardQueuedEnd", { title: entryTitle })}
                    </span>
                  )}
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

  const chart = discover && state.kind === "idle";
  function followButton(
    key: string,
    title: string,
    onFollow: () => Promise<void>,
    compact = false,
  ) {
    const done = followed.has(key);
    return (
      <Button
        type="button"
        size="sm"
        variant={compact ? "ghost" : "default"}
        className={
          compact
            ? "size-9 shrink-0 rounded-full bg-[var(--bg-raised)] p-0 text-[var(--accent-text)]"
            : undefined
        }
        title={
          compact ? (done ? t("feedsFollowingNow") : t("feedsFollowLabel", { title })) : undefined
        }
        disabled={done || following !== null}
        aria-label={done ? t("feedsFollowingNow") : t("feedsFollowLabel", { title })}
        onClick={() => void onFollow()}
      >
        {compact ? done ? <Check /> : <Plus /> : done ? t("feedsFollowingNow") : t("feedsFollow")}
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
    const dismissed = chart && hidden.has(row.key);
    if (dismissed && !hidden.reveal) return null;
    const action = t(dismissed ? "discoverRestore" : "discoverHide", { title });
    const hideButton = chart && profile && (
      <Button
        type="button"
        variant="ghost"
        size="icon"
        disabled={hidden.busy || hidden.failed}
        title={action}
        aria-label={action}
        className={
          previewURL
            ? "bf-dismiss absolute end-2 top-2 rounded-full bg-[var(--bg-raised)] text-[var(--text)]"
            : undefined
        }
        onClick={() => {
          if (previewURL && previewURL === previewOpen) closePreview();
          void hidden.toggle(row.key);
        }}
      >
        {dismissed ? <Eye /> : <EyeOff />}
      </Button>
    );
    return (
      <li
        key={row.key}
        className="bf-directory-result relative flex min-w-0 flex-col gap-2 border-b border-[var(--border-hairline)] py-4"
      >
        <div className="bf-directory-body grid grid-cols-[auto_minmax(0,1fr)] items-center gap-x-4 gap-y-2">
          {discover && previewURL ? (
            <button
              className={
                dismissed
                  ? "bf-directory-cover overflow-hidden opacity-40"
                  : "bf-directory-cover overflow-hidden"
              }
              type="button"
              aria-label={t("feedsPreviewShow") + " · " + title}
              aria-expanded={previewOpen === previewURL}
              onClick={() => void togglePreview(previewURL, title, row.artworkURL, row.description)}
            >
              <FeedArtwork title={title} src={row.artworkURL} />
            </button>
          ) : (
            <FeedArtwork title={title} src={row.artworkURL} />
          )}
          {discover && previewURL ? (
            <div className="flex items-start gap-1">
              <button
                type="button"
                className="min-w-0 flex-1 text-start hover:underline"
                aria-expanded={previewOpen === previewURL}
                onClick={() =>
                  void togglePreview(previewURL, title, row.artworkURL, row.description)
                }
              >
                <span className="bf-directory-title font-medium" title={title}>
                  {title}
                </span>
                {sourceKey && (
                  <span className="text-xs text-[var(--text-muted)]">{t(sourceKey)}</span>
                )}
              </button>
              {followButton(row.key, title, row.onFollow, true)}
              {hideButton}
            </div>
          ) : (
            <>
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
                    title={
                      previewOpen === previewURL ? t("feedsPreviewHide") : t("feedsPreviewShow")
                    }
                    aria-expanded={previewOpen === previewURL}
                    onClick={() =>
                      void togglePreview(previewURL, title, row.artworkURL, row.description)
                    }
                  >
                    <span>
                      {previewOpen === previewURL ? t("feedsPreviewHide") : t("feedsPreviewShow")}
                    </span>
                  </Button>
                )}
                {followButton(row.key, title, row.onFollow)}
                {hideButton}
              </div>
            </>
          )}
        </div>
        {!discover && previewURL && previewPanel(previewURL, title)}
      </li>
    );
  }

  function resultList(results: ReadonlyArray<FeedSearchResult | FeedTrendingResult>) {
    if (
      chart &&
      !hidden.reveal &&
      results.length &&
      results.every((item) => hidden.has(item.feedURL))
    )
      return <p>{t("discoverAllHidden")}</p>;
    const first = results[0];
    const source =
      chart &&
      first &&
      "source" in first &&
      results.every((item) => "source" in item && item.source === first.source)
        ? trendingSourceKey(first.source)
        : null;
    return (
      <>
        <ul
          style={
            discover && !list
              ? {
                  gridTemplateColumns: `repeat(auto-fill,min(100%,${size}px))`,
                  columnGap: size < 120 ? 12 : 18,
                }
              : undefined
          }
          className={
            discover
              ? list
                ? "bf-directory bf-directory-list m-0 grid list-none p-0"
                : "bf-directory m-0 grid list-none gap-y-5 p-0"
              : "m-0 grid list-none grid-cols-[repeat(auto-fit,minmax(min(100%,22rem),1fr))] items-start gap-x-8 p-0"
          }
        >
          {results.map((result) =>
            resultRow({
              key: result.feedURL,
              title: result.title,
              artworkURL: result.artworkURL,
              source: !source && "source" in result ? result.source : undefined,
              description: result.description,
              onFollow: () => follow(result.feedURL),
              previewURL: result.feedURL,
            }),
          )}
        </ul>
        {source && <p className="m-0 text-xs text-[var(--text-muted)]">{t(source)}</p>}
      </>
    );
  }

  function suggestionList(items: ReadonlyArray<FeedSuggestion>) {
    if (chart && !hidden.reveal && items.every((item) => hidden.has("sub:" + item.subscriptionID)))
      return <p>{t("discoverAllHidden")}</p>;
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

  const metadata = selected ? previews[selected.feedURL] : undefined;
  const about = metadata?.description?.trim() || selected?.description?.trim() || "";
  const excerpt = brief(about, 180);
  const durations = (metadata?.entries ?? [])
    .map((entry) => entry.durationSeconds)
    .filter((seconds) => seconds > 0)
    .sort((a, b) => a - b);
  const typical = durations.length >= 3 ? durations[Math.floor(durations.length / 2)] : undefined;
  const detail = discover && selected && (
    <>
      <div className="flex gap-4 pe-7">
        <FeedArtwork title={selected.title} src={selected.artworkURL} />
        <div className="flex min-w-0 flex-col items-start gap-3">
          {wide ? (
            <h3 className="bf-section-title break-words">{selected.title}</h3>
          ) : (
            <DialogTitle className="break-words">{selected.title}</DialogTitle>
          )}
          {metadata?.author && (
            <p className="text-sm break-words text-[var(--text-secondary)]">{metadata.author}</p>
          )}
          {followButton(selected.feedURL, selected.title, () => follow(selected.feedURL))}
        </div>
      </div>
      {metadata?.entryCount || typical ? (
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs font-medium text-[var(--text-secondary)]">
          {!!metadata?.entryCount && (
            <span>
              {t("episodeHeading")} · {metadata.entryCount.toLocaleString(locale)}
            </span>
          )}
          {typical && <span>{t("discoverTypical", { time: formatDuration(typical) })}</span>}
        </div>
      ) : null}
      {about && (
        <p className="m-0 break-words text-sm leading-relaxed text-[var(--text-secondary)]">
          {expanded ? about : excerpt}
          {about.replace(/\s+/g, " ") !== excerpt && (
            <>
              {" "}
              <button
                className="font-medium text-[var(--accent-text)] hover:underline"
                type="button"
                aria-expanded={expanded}
                onClick={() => setExpanded(!expanded)}
              >
                {t(expanded ? "discoverLess" : "discoverMore")}
              </button>
            </>
          )}
        </p>
      )}
      {followFailed !== null && <InlineAlert tone="danger">{t("feedsFollowFailed")}</InlineAlert>}
      <div className="border-t border-[var(--border-hairline)] pt-3">
        {previewPanel(selected.feedURL, selected.title)}
      </div>
    </>
  );
  const policies = (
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
  );
  return (
    <section ref={host} aria-labelledby={`${id}-heading`} className="flex flex-col gap-4">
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
              if (discover || !next.trim()) {
                closePreview();
                // Clearing the field leaves any search and shows Trending again.
                searchSeq.current++;
                setState({ kind: "idle" });
              }
            }}
          />
        </div>
        <Button type="submit" variant="outline" disabled={state.kind === "searching"}>
          <Search aria-hidden className="sm:hidden" />
          <span className="max-sm:sr-only">{t("feedsSearchButton")}</span>
        </Button>
        {discover && (
          <Popover.Root>
            <Popover.Trigger
              render={<Button type="button" variant="outline" size="icon" />}
              aria-label={t("feedsPolicyLabel")}
              title={
                t("feedsPolicyLabel") +
                " · " +
                t(policyLabelKey(policy), { count: DEFAULT_LATEST_N })
              }
            >
              <Download aria-hidden />
            </Popover.Trigger>
            <Popover.Portal>
              <Popover.Positioner align="end" sideOffset={6} className="bf-card-menu-layer">
                <Popover.Popup
                  aria-label={t("feedsPolicyLabel")}
                  className="bf-filter-popover"
                  data-register="viewer"
                >
                  {policies}
                </Popover.Popup>
              </Popover.Positioner>
            </Popover.Portal>
          </Popover.Root>
        )}
        {discover && (
          <Button
            type="button"
            variant="ghost"
            size="icon"
            title={t(list ? "discoverGrid" : "discoverList")}
            aria-label={t(list ? "discoverGrid" : "discoverList")}
            onClick={() => setList(!list)}
          >
            {list ? <LayoutGrid /> : <List />}
          </Button>
        )}
      </form>

      {discover && (!list || (chart && hidden.count > 0)) && (
        <div className="flex flex-wrap items-center justify-between gap-2">
          {!list && (
            <label className="flex items-center gap-3 text-sm text-[var(--text-secondary)]">
              {t("discoverSize")}
              <input
                type="range"
                min={88}
                max={200}
                step={8}
                value={size}
                className="w-28 cursor-pointer accent-[var(--accent)]"
                onChange={(event) => {
                  const value = event.currentTarget.valueAsNumber;
                  setSize(value);
                  try {
                    localStorage.setItem("beamfall.discover.coverSize", String(value));
                  } catch {}
                }}
              />
            </label>
          )}
          {chart && hidden.count > 0 && (
            <div className="flex flex-wrap items-center gap-2">
              <Button
                size="sm"
                variant="outline"
                aria-pressed={hidden.reveal}
                onClick={hidden.flip}
              >
                <EyeOff aria-hidden />
                {t("discoverHidden", { count: hidden.count })}
              </Button>
              {hidden.reveal && (
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={hidden.busy || hidden.failed}
                  onClick={() => void hidden.toggle()}
                >
                  {t("discoverReset")}
                </Button>
              )}
            </div>
          )}
        </div>
      )}
      {discover && hidden.failed && (
        <InlineAlert tone="danger">
          {t("discoverSyncFailed")}{" "}
          <Button variant="outline" size="sm" disabled={hidden.busy} onClick={hidden.retry}>
            {t("tryAgain")}
          </Button>
        </InlineAlert>
      )}
      {!discover && policies}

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
      <div
        style={
          discover && selected && wide
            ? { gridTemplateColumns: `minmax(0,1fr) 24px ${pane}px` }
            : undefined
        }
        className={discover && selected && wide ? "grid items-start" : "min-w-0"}
      >
        <div className="min-w-0">
          {state.kind === "results" && state.results.length > 0 && resultList(state.results)}
          {beforeDiscovery}
          {/* Kept mounted while a search shows, so clearing the field returns to
          Discover without fetching it again. */}
          <div
            hidden={state.kind !== "idle"}
            className={state.kind === "idle" ? "flex flex-col gap-4" : "hidden"}
          >
            <FeedDiscover
              discover={discover}
              libraryID={libraryID}
              follows={follows}
              personalize={hidden.personalize}
              hidden={hidden.has}
              reveal={hidden.reveal}
              query={chart && !asFeedURL(input.trim()) ? input.trim() : ""}
              onCategory={() => {
                setInput("");
                closePreview();
              }}
              language={language}
              region={region}
              renderResults={state.kind === "idle" ? resultList : () => null}
              renderSuggestions={state.kind === "idle" ? suggestionList : () => null}
            />
          </div>
        </div>
        {detail &&
          (wide ? (
            <>
              <PreviewDivider
                width={width}
                pane={pane}
                resize={setRatio}
                controls={id + "-detail"}
              />
              <aside
                id={id + "-detail"}
                key={previewOpen}
                aria-label={selected?.title}
                className="sticky top-20 flex max-h-[calc(100dvh-11rem)] flex-col gap-4 overflow-y-auto rounded-2xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5"
              >
                <Button
                  size="icon"
                  variant="ghost"
                  className="absolute end-2 top-2"
                  aria-label={t("dialogClose")}
                  onClick={closePreview}
                >
                  <X />
                </Button>
                {detail}
              </aside>
            </>
          ) : (
            <Dialog
              open
              onOpenChange={(open) => {
                if (!open) closePreview();
              }}
            >
              <DialogContent data-register="viewer" className="max-h-[85dvh] overflow-y-auto">
                {detail}
              </DialogContent>
            </Dialog>
          ))}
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

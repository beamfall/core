import { Check, ListEnd, ListPlus, Play, RotateCcw } from "lucide-react";
import { useDeferredValue, useEffect, useId, useMemo, useState } from "react";
import { Link, useNavigate } from "react-router";
import { Badge } from "@/components/ui/badge";
import { NativeSelect } from "@/components/ui/select";
import { ActionTooltip } from "@/components/ui/tooltip";
import { getExpectedIdentity, getIdentityEpochSignal } from "@/lib/api";
import { type SubscriptionEntry, setWatched } from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import type { StringKey } from "@/strings";
import {
  CATALOGUE_FILTERS,
  CATALOGUE_SORTS,
  type CatalogueFilter,
  type CatalogueSort,
  catalogueView,
  entryAvailabilityKey,
  formatBytes,
  parseWireTime,
} from "../../lib/feeds";
import { mediaPath } from "../../lib/mediaAddress";
import { feedEntryLinkState, mediaLinkState } from "../../lib/mediaDetail";
import { editServerQueue } from "../../lib/musicQueue";
import { playState } from "../../lib/trackList";
import {
  dispatchAddToQueueToActivePlayer,
  dispatchPlayNextToActivePlayer,
  getActivePlayingMediaID,
  type PlayQueueItem,
  stagePlayNext,
  unstagePlayNext,
  useActivePlayingMediaID,
} from "../../lib/watchQueue";
import { preloadPlayer } from "../../player/preload";
import { EpisodeSearch } from "./EpisodeBrowser";

const FILTER_KEYS: Record<CatalogueFilter, StringKey> = {
  all: "feedsFilterAll",
  unplayed: "feedsFilterUnplayed",
  downloaded: "feedsFilterDownloaded",
};
const SORT_KEYS: Record<CatalogueSort, StringKey> = {
  newest: "feedsSortNewest",
  oldest: "feedsSortOldest",
};

type Notice = { kind: "status" | "alert"; text: string } | null;

// A followed feed's catalogue (CORE-2957, CORE-2959): every entry with its
// date, size, availability and whether this Profile played it, filtered and
// sorted. Play goes through the ordinary watch path for the entry's Media id,
// downloaded or not (a not-downloaded entry streams), with the visible list as
// the queue; Mark played toggles the Profile's played state.
export function FeedCatalogue({
  entries,
  subscriptionID,
  showTitle,
  showPath,
}: {
  entries: readonly SubscriptionEntry[];
  subscriptionID?: string;
  showTitle?: string;
  showPath?: string;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const identity = useViewerIdentity();
  const navigate = useNavigate();
  const active = useActivePlayingMediaID();
  const filterID = useId();
  const sortID = useId();
  const [items, setItems] = useState<readonly SubscriptionEntry[]>(entries);
  const [filter, setFilter] = useState<CatalogueFilter>("all");
  const [sort, setSort] = useState<CatalogueSort>("newest");
  const [pending, setPending] = useState<ReadonlySet<string>>(() => new Set());
  const [notice, setNotice] = useState<Notice>(null);
  useEffect(() => setItems(entries), [entries]);

  const [query, setQuery] = useState("");
  const search = useDeferredValue(query.trim().toLowerCase());
  const shown = useMemo(
    () =>
      catalogueView(items, filter, sort).filter((entry) =>
        (entry.title || t("feedsUntitled")).toLowerCase().includes(search),
      ),
    [items, filter, sort, search, t],
  );
  const queue = useMemo<PlayQueueItem[]>(
    () => shown.map((entry) => ({ id: entry.mediaID, title: entry.title || t("feedsUntitled") })),
    [shown, t],
  );
  const dates = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: "medium" }), [locale]);

  function play(item: PlayQueueItem) {
    navigate(mediaPath("watch", item.id), {
      state: playState(identity, queue, item, { consumeStaged: true }),
    });
  }

  async function queueItem(item: PlayQueueItem, placement: "next" | "end") {
    const epoch = getIdentityEpochSignal();
    const expectedIdentity = getExpectedIdentity();
    if (pending.has(item.id)) return;
    settle(item.id, true);
    try {
      const nextItem: PlayQueueItem = { ...item, mediaClass: "audio" };
      const handled =
        placement === "next"
          ? await dispatchPlayNextToActivePlayer(nextItem, identity)
          : await dispatchAddToQueueToActivePlayer(nextItem, identity);
      if (epoch?.aborted) return;
      if (!handled) {
        await editServerQueue({
          mediaID: item.id,
          placement,
          expectedProfileID: expectedIdentity?.profileID,
          expectedIdentity,
          currentPlayingMediaID: getActivePlayingMediaID,
          signal: epoch,
        });
        if (epoch?.aborted) return;
        if (placement === "next") stagePlayNext(identity, nextItem);
        else unstagePlayNext(identity, nextItem.id);
      }
      setNotice({
        kind: "status",
        text: t(placement === "next" ? "feedsQueuedNext" : "cardQueuedEnd", { title: item.title }),
      });
    } catch {
      setNotice({ kind: "alert", text: t("feedsActionFailed") });
    } finally {
      settle(item.id, false);
    }
  }

  // Each row tracks its own request, so acting on another row never
  // re-enables one still in flight.
  function settle(id: string, on: boolean) {
    setPending((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  }

  async function togglePlayed(entry: SubscriptionEntry) {
    if (pending.has(entry.mediaID)) return;
    const played = !entry.played;
    settle(entry.mediaID, true);
    try {
      await setWatched({ mediaID: entry.mediaID }, played);
      setItems((prev) =>
        prev.map((item) => (item.mediaID === entry.mediaID ? { ...item, played } : item)),
      );
      setNotice(null);
    } catch {
      setNotice({ kind: "alert", text: t("feedsActionFailed") });
    } finally {
      settle(entry.mediaID, false);
    }
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <EpisodeSearch value={query} onChange={setQuery} />
        <label htmlFor={filterID} className="flex items-center gap-2 text-sm">
          {t("feedsFilterLabel")}
          <NativeSelect
            id={filterID}
            size="sm"
            value={filter}
            onChange={(event) => setFilter(event.target.value as CatalogueFilter)}
          >
            {CATALOGUE_FILTERS.map((value) => (
              <option key={value} value={value}>
                {t(FILTER_KEYS[value])}
              </option>
            ))}
          </NativeSelect>
        </label>
        <label htmlFor={sortID} className="flex items-center gap-2 text-sm">
          {t("feedsSortLabel")}
          <NativeSelect
            id={sortID}
            size="sm"
            value={sort}
            onChange={(event) => setSort(event.target.value as CatalogueSort)}
          >
            {CATALOGUE_SORTS.map((value) => (
              <option key={value} value={value}>
                {t(SORT_KEYS[value])}
              </option>
            ))}
          </NativeSelect>
        </label>
      </div>
      {notice && (
        <p
          role={notice.kind}
          className="m-0 text-sm text-[var(--text-secondary)]"
          data-notice={notice.kind}
        >
          {notice.text}
        </p>
      )}
      {shown.length === 0 ? (
        <p className="bf-empty m-0 text-sm text-[var(--text-muted)]">
          {t(search ? "episodeEmpty" : "feedsFilterEmpty")}
        </p>
      ) : (
        <ol className="m-0 flex list-none flex-col p-0" aria-label={t("episodeHeading")}>
          {shown.map((entry, index) => {
            const item = queue[index];
            const published = parseWireTime(entry.publishedAt);
            const size = formatBytes(entry.enclosureLength, locale);
            const availability = entryAvailabilityKey(entry);
            const busy = pending.has(entry.mediaID);
            return (
              <li
                key={entry.mediaID}
                data-entry={entry.mediaID}
                data-played={entry.played ? "true" : undefined}
                className="flex flex-wrap items-center gap-x-3 gap-y-2 border-b border-[var(--border-hairline)] py-2"
              >
                <ActionTooltip label={t("feedsPlayEntry", { title: item.title })}>
                  <button
                    type="button"
                    className="bf-row-play"
                    aria-label={t("feedsPlayEntry", { title: item.title })}
                    onClick={() => play(item)}
                    onPointerEnter={preloadPlayer}
                    onFocus={preloadPlayer}
                  >
                    <Play aria-hidden />
                  </button>
                </ActionTooltip>
                {/* The title keeps at least 10rem; on a narrow phone the badge and buttons
                    wrap to a second line, right-aligned (CORE-4075). */}
                <div
                  className={`flex min-w-0 flex-[1_1_10rem] flex-col ${entry.played ? "opacity-60" : ""}`}
                >
                  <Link
                    to={mediaPath("media", entry.mediaID)}
                    state={{
                      ...mediaLinkState(
                        {
                          id: entry.mediaID,
                          kind: "media",
                          title: item.title,
                          mediaClass: "audio",
                          engagement: { completed: entry.played },
                        },
                        identity,
                      ),
                      ...playState(identity, queue, item),
                      ...feedEntryLinkState(
                        {
                          mediaID: entry.mediaID,
                          subscriptionID,
                          showTitle,
                          showPath,
                          availability: entry.availability,
                          downloadState: entry.downloadState,
                        },
                        identity,
                      ),
                    }}
                    className="break-words font-medium hover:underline"
                  >
                    {item.title}
                  </Link>
                  <span className="text-sm text-[var(--text-muted)]">
                    {[published && dates.format(published), size, entry.played && t("feedsPlayed")]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                </div>
                <Badge
                  className="ml-auto"
                  variant={availability === "feedsDownloaded" ? "secondary" : "outline"}
                  data-availability={entry.availability}
                >
                  {t(availability)}
                </Badge>
                <ActionTooltip label={t("feedsPlayNextEntry", { title: item.title })}>
                  <button
                    type="button"
                    className="bf-row-play"
                    aria-label={t("feedsPlayNextEntry", { title: item.title })}
                    disabled={busy || active === item.id}
                    onClick={() => void queueItem(item, "next")}
                  >
                    <ListPlus aria-hidden />
                  </button>
                </ActionTooltip>
                <ActionTooltip label={t("listenAdd", { title: item.title })}>
                  <button
                    type="button"
                    className="bf-row-play"
                    aria-label={t("listenAdd", { title: item.title })}
                    disabled={busy || active === item.id}
                    onClick={() => void queueItem(item, "end")}
                  >
                    <ListEnd aria-hidden />
                  </button>
                </ActionTooltip>
                <ActionTooltip
                  label={t(entry.played ? "feedsMarkUnplayed" : "feedsMarkPlayed", {
                    title: item.title,
                  })}
                >
                  <button
                    type="button"
                    className="bf-row-play"
                    aria-label={t(entry.played ? "feedsMarkUnplayed" : "feedsMarkPlayed", {
                      title: item.title,
                    })}
                    aria-pressed={entry.played}
                    disabled={busy}
                    onClick={() => togglePlayed(entry)}
                  >
                    {entry.played ? <RotateCcw aria-hidden /> : <Check aria-hidden />}
                  </button>
                </ActionTooltip>
              </li>
            );
          })}
        </ol>
      )}
    </div>
  );
}

import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router";
import { itemMatchesLens, useExperienceLens } from "@/components/chrome/experienceLens";
import { Button } from "@/components/ui/button";
import { getIdentityEpochSignal, isAuthRejection } from "@/lib/api";
import { displayString } from "@/lib/display";
import type { FieldFilters, HomeMediaView, Section, SourceItem } from "@/lib/graphql/types";
import { fetchHomeLibraries, type HomeLibrary } from "@/lib/graphql/viewer";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import {
  clearViewerCache,
  deleteViewerCache,
  readViewerCache,
  writeViewerCache,
} from "@/lib/viewerCache";
import { useEngagementEpoch } from "../actions/engagementSync";
import { artworkSlotURL } from "../lib/artwork";
import { foldNewShelf, groupByContainer, useMultiItemContainers } from "../lib/containerGroups";
import { fetchSectionItems } from "../lib/sections";
import { isSpoilerCandidate, useSpoilerGuard } from "../lib/spoilerGuard";
import {
  SECTION_LOAD_TIMEOUT_MS,
  type SectionHydrationState,
  SectionSkeleton,
} from "./HydratedSection";
import { SectionHeading, SectionView, type SeeAllTarget } from "./SectionView";

interface HomeRecentData {
  libraries: readonly HomeLibrary[];
  shelves: ReadonlyMap<string, SourceItem[]>;
  fallbackItems: SourceItem[];
}

interface HomeRecentFeed {
  data: HomeRecentData;
  pending: number;
  failed: boolean;
}

type HomeRecentSnapshot = { scope: string; data: HomeRecentData };

const EMPTY_DATA: HomeRecentData = {
  libraries: [],
  shelves: new Map(),
  fallbackItems: [],
};

// Keep one snapshot per identity so a new visibility or authorization result
// supersedes earlier Home data, including data for a different filter.
const HOME_RECENT_CACHE_KEY = "home-recent";

export function invalidateHomeRecentCache(identity: string | null): void {
  deleteViewerCache(identity, HOME_RECENT_CACHE_KEY);
}

export function reconcileHomeRecentCache(
  identity: string | null,
  visibleLibraries: readonly HomeLibrary[],
): HomeRecentSnapshot | undefined {
  const cached = readViewerCache<HomeRecentSnapshot>(identity, HOME_RECENT_CACHE_KEY);
  if (!cached) return undefined;

  const cachedIDs = new Set(cached.data.libraries.map(({ id }) => id));
  const visibleIDs = new Set(visibleLibraries.map(({ id }) => id));
  if (cachedIDs.size === visibleIDs.size && [...cachedIDs].every((id) => visibleIDs.has(id))) {
    return cached;
  }
  invalidateHomeRecentCache(identity);
  return undefined;
}

function cachedRecentData(identity: string | null, scope: string): HomeRecentData {
  const cached = readViewerCache<HomeRecentSnapshot>(identity, HOME_RECENT_CACHE_KEY);
  return cached?.scope === scope ? cached.data : EMPTY_DATA;
}

function heroCandidates(
  items: SourceItem[],
  multiItemContainers?: ReadonlySet<string>,
): SourceItem[] {
  const unlocked = items.filter((item) => !item.locked);
  // The shelf can show a container poster even when its individual items lack art.
  return [...unlocked, ...groupByContainer(unlocked, () => "", { multiItemContainers })];
}

export function useHomeRecent(
  section: Section | undefined,
  extraFilters: FieldFilters | null,
  attempt: number,
  onConnectionLost: () => void,
  libraryIDFilter?: string[],
  mediaView: HomeMediaView = "all",
) {
  const identity = useViewerIdentity();
  const engagementEpoch = useEngagementEpoch();
  const { activeLens } = useExperienceLens();
  const scopeParts: unknown[] = [section, extraFilters];
  if (libraryIDFilter !== undefined) scopeParts.push(libraryIDFilter);
  if (mediaView !== "all") scopeParts.push(mediaView);
  const scope = JSON.stringify(scopeParts);
  // Revalidate on engagement changes without remounting the current hero.
  const epoch = JSON.stringify([identity, scope, attempt]);
  const request = useMemo(
    () => ({ section, extraFilters, libraryIDFilter, epoch }),
    // scope already serializes libraryIDFilter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [section, extraFilters, epoch],
  );
  const [result, setResult] = useState<{ request: typeof request; feed: HomeRecentFeed }>();

  useEffect(() => {
    const { section, libraryIDFilter: lensIDs } = request;
    if (!section) return;
    const controller = new AbortController();
    const identitySignal = getIdentityEpochSignal();
    const signal = identitySignal
      ? AbortSignal.any([controller.signal, identitySignal])
      : controller.signal;
    const context = {
      libraryID: "",
      entityID: "",
      extraFilters: request.extraFilters,
      home: true,
      ...(lensIDs !== undefined ? { libraryIDs: lensIDs } : {}),
    };
    let feed = { data: EMPTY_DATA, pending: 1, failed: false };
    let hasCurrentData = false;
    const publish = (next: HomeRecentFeed) => {
      feed = next;
      setResult({ request, feed });
    };
    const connectionFailure = () => ({
      ...feed,
      data: hasCurrentData ? feed.data : cachedRecentData(identity, scope),
      failed: true,
    });
    const stop = () => {
      window.clearTimeout(timeout);
      controller.abort();
    };
    const timeout = window.setTimeout(() => {
      if (signal.aborted) return;
      stop();
      publish({ ...connectionFailure(), pending: 0 });
      onConnectionLost();
    }, SECTION_LOAD_TIMEOUT_MS);
    const settle = (next: HomeRecentFeed, pending = feed.pending - 1) => {
      if (!pending) window.clearTimeout(timeout);
      publish({ ...next, pending });
    };
    const cache = (data: HomeRecentData) => {
      writeViewerCache(identity, HOME_RECENT_CACHE_KEY, { scope, data });
    };
    const save = (data: HomeRecentData, pending?: number) => {
      hasCurrentData = true;
      cache(data);
      settle({ ...feed, data }, pending);
    };
    const fail = (error: unknown) => {
      if (signal.aborted) return;
      if (isAuthRejection(error)) {
        stop();
        clearViewerCache();
        publish({ data: EMPTY_DATA, pending: 0, failed: true });
      } else {
        settle(connectionFailure());
      }
      onConnectionLost();
    };
    fetchHomeLibraries(signal).then((libraries) => {
      if (signal.aborted) return;
      if (libraries === null) {
        // Drop scoped data and wait for the server-filtered aggregate read.
        const { fallbackItems } = cachedRecentData(identity, scope);
        cache({ ...EMPTY_DATA, fallbackItems });
        publish(feed);
        fetchSectionItems(section, context, signal).then((rawFallback) => {
          const fallbackItems =
            lensIDs !== undefined
              ? rawFallback.filter((item) => itemMatchesLens(item, activeLens))
              : rawFallback;
          if (!signal.aborted) save({ ...EMPTY_DATA, fallbackItems });
        }, fail);
        return;
      }
      const allowedSet = lensIDs ? new Set(lensIDs) : null;
      const visible = libraries.filter(
        (library) => library.showOnHome !== false && (!allowedSet || allowedSet.has(library.id)),
      );
      const cached = reconcileHomeRecentCache(identity, visible);
      const shelves = cached?.scope === scope ? cached.data.shelves : EMPTY_DATA.shelves;
      save({ ...EMPTY_DATA, libraries: visible, shelves }, visible.length);
      for (const { id } of visible) {
        fetchSectionItems(section, { ...context, libraryID: id }, signal).then((items) => {
          if (signal.aborted) return;
          const shelves = new Map(feed.data.shelves);
          if (items.length) shelves.set(id, items);
          else shelves.delete(id);
          save({ ...feed.data, shelves });
        }, fail);
      }
    }, fail);
    return stop;
  }, [request, identity, scope, engagementEpoch, onConnectionLost]);

  const heroRaw = useMemo(() => {
    const { data } = result?.request === request ? result.feed : { data: EMPTY_DATA };
    return data.fallbackItems.length
      ? data.fallbackItems
      : data.libraries.flatMap(({ id }) => data.shelves.get(id) ?? []);
  }, [request, result]);
  const heroMulti = useMultiItemContainers(heroRaw, Boolean(section && heroRaw.length > 0));

  return useMemo(() => {
    const { data, pending, failed } =
      result?.request === request
        ? result.feed
        : {
            data: EMPTY_DATA,
            pending: Number(Boolean(section)),
            failed: false,
          };
    const { libraries, shelves, fallbackItems } = data;
    const state: SectionHydrationState =
      shelves.size || fallbackItems.length
        ? "visible"
        : pending
          ? "loading"
          : failed
            ? "failed"
            : "empty";
    return {
      state,
      libraries,
      shelves,
      fallbackItems,
      heroItems: fallbackItems.length
        ? heroCandidates(fallbackItems, heroMulti)
        : libraries.flatMap(({ id }) => heroCandidates(shelves.get(id) ?? [], heroMulti)),
      pending: Boolean(pending),
      epoch: request.epoch,
    };
  }, [request, result, section, heroMulti]);
}

export function HomeRecentShelves({
  section,
  libraries,
  shelves,
  fallbackItems,
  pending,
  maxShelves,
  buildSeeAll,
  navigationID,
}: {
  section: Section;
  libraries: readonly HomeLibrary[];
  shelves: ReadonlyMap<string, SourceItem[]>;
  fallbackItems: SourceItem[];
  pending: boolean;
  maxShelves: number;
  buildSeeAll?: (section: Section, homeShelfLibraryID?: string) => SeeAllTarget | undefined;
  navigationID?: string;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const navigate = useNavigate();
  const [requestedPage, setPage] = useState(0);
  const populated = libraries.filter(({ id }) => (shelves.get(id)?.length ?? 0) > 0);
  const lastPage = Math.max(0, Math.ceil(populated.length / maxShelves) - 1);
  const page = Math.min(requestedPage, lastPage);
  if (!pending && requestedPage !== page) setPage(page);
  const pageLibraries = populated.slice(page * maxShelves, (page + 1) * maxShelves);
  const seeAll = buildSeeAll?.(section);
  const shelfItems = useMemo(
    () =>
      fallbackItems.length
        ? fallbackItems
        : pageLibraries.flatMap(({ id }) => shelves.get(id) ?? []),
    [fallbackItems, pageLibraries, shelves],
  );
  const multiItemContainers = useMultiItemContainers(shelfItems, shelfItems.length > 0);
  const groupItems = (items: SourceItem[]) =>
    foldNewShelf(items, (count) => t("cardNewCount", { count }), { multiItemContainers });
  if (fallbackItems.length) {
    const grouped = groupItems(fallbackItems);
    if (!grouped.length) return null;
    return (
      <SectionView
        section={section}
        items={grouped}
        seeAll={seeAll}
        navigationID={navigationID}
        intrinsicArtwork
      />
    );
  }
  if (!populated.length) return pending ? <SectionSkeleton hero={false} /> : null;
  const visibleShelves = pageLibraries
    .map((library) => {
      const items = shelves.get(library.id);
      const grouped = items?.length ? groupItems(items) : [];
      return grouped.length ? { library, grouped } : null;
    })
    .filter((entry): entry is { library: HomeLibrary; grouped: SourceItem[] } => entry !== null);
  if (!visibleShelves.length) return pending ? <SectionSkeleton hero={false} /> : null;
  return (
    <section className="flex flex-col gap-6">
      <SectionHeading
        title={displayString(section.title, locale)}
        onSeeAll={seeAll ? () => navigate(seeAll.href, { state: seeAll.state }) : undefined}
      />
      {lastPage > 0 && (
        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            aria-disabled={pending || page === 0}
            className="aria-disabled:opacity-50"
            onClick={() => {
              if (!pending && page > 0) setPage(page - 1);
            }}
          >
            {t("homePreviousShelves")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="sm"
            aria-disabled={pending || page === lastPage}
            className="aria-disabled:opacity-50"
            onClick={() => {
              if (!pending && page < lastPage) setPage(page + 1);
            }}
          >
            {t("homeNextShelves")}
          </Button>
        </div>
      )}
      {visibleShelves.map(({ library, grouped }) => {
        const shelf = { ...section, id: `${section.id}:${library.id}`, title: library.title };
        return (
          <SectionView
            key={library.id}
            section={shelf}
            items={grouped}
            seeAll={buildSeeAll?.(shelf, library.id)}
            navigationID={navigationID}
            headingLevel="h3"
            intrinsicArtwork
          />
        );
      })}
    </section>
  );
}

const HOME_ARTWORK_TIMEOUT_MS = 3000;
const HERO_SLOTS = ["backdrop", "poster", "thumb", "banner"] as const;

interface ArtworkAttempt {
  itemID: string;
  url: string;
}

export function useHomeArtwork(items: readonly SourceItem[], epoch: string) {
  // A guarded child's own art may be a frame of it: the feature skips that
  // item's art and uses another item's, or none (CORE-3057).
  const spoiler = useSpoilerGuard(
    items.some((item) => isSpoilerCandidate(item, item.container?.id)),
  );
  const slotsOf = (item: SourceItem) =>
    spoiler.state(item, item.container?.id) === "hidden" ? [] : HERO_SLOTS;
  const [images, setImages] = useState<{
    epoch: string;
    failed: ReadonlySet<string>;
    attempt?: ArtworkAttempt;
    ready: boolean;
  }>(() => ({ epoch, failed: new Set(), ready: false }));
  const { attempt, ready } = images;
  useEffect(() => {
    if (!attempt || ready) return;
    const timeout = window.setTimeout(() => reject(attempt, "timeout"), HOME_ARTWORK_TIMEOUT_MS);
    return () => window.clearTimeout(timeout);
  }, [attempt, ready]);

  function reject(candidate: ArtworkAttempt, reason: "timeout" | "error") {
    setImages((current) =>
      current.attempt !== candidate || (reason === "timeout" && current.ready)
        ? current
        : {
            epoch: current.epoch,
            failed: new Set(current.failed).add(candidate.url),
            ready: false,
          },
    );
  }

  if (images.epoch !== epoch) {
    setImages({ epoch, failed: new Set(), ready: false });
    return;
  }
  if (attempt) {
    // Keep the same image and action while earlier shelves settle. Match
    // against live candidates so hidden, locked, and removed items drop out.
    const item = items.find(
      (item) =>
        item.id === attempt.itemID &&
        slotsOf(item).some((slot) => artworkSlotURL(item, slot) === attempt.url),
    );
    if (item) {
      return {
        item,
        artwork: {
          url: attempt.url,
          ready,
          onLoad: () =>
            setImages((current) =>
              current.attempt === attempt ? { ...current, ready: true } : current,
            ),
          onError: () => reject(attempt, "error"),
        },
      };
    }
  }
  for (const item of items) {
    for (const slot of slotsOf(item)) {
      const url = artworkSlotURL(item, slot);
      if (url && !images.failed.has(url)) {
        setImages({ ...images, attempt: { itemID: item.id, url }, ready: false });
        return;
      }
    }
  }
  if (attempt) setImages({ ...images, attempt: undefined, ready: false });
}

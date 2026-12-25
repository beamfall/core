import { ArrowLeft, Play, Shuffle } from "lucide-react";
import {
  Fragment,
  startTransition,
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { DetailHeroLayout } from "@/components/layout";
import { buttonVariants } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { isAuthRejection } from "@/lib/api";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { displayString } from "@/lib/display";
import {
  type FollowInfo,
  fetchEntity,
  fetchMediaForEntity,
  fetchSubscriptionEntries,
  fetchSubscriptionFollow,
  type SubscriptionEntry,
  setFollow,
  setFollowNewEntryRoute,
} from "@/lib/graphql";
import { fetchPluginSurfaces, isPluginSurfaceAllowedForHost } from "@/lib/graphql/pluginSurfaces";
import type {
  EntityInfo,
  Layout,
  PluginSurfaceDescriptor,
  Section,
  SourceItem,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import {
  clearViewerCache,
  deleteViewerCache,
  readViewerCache,
  writeViewerCache,
} from "@/lib/viewerCache";
import { withViewTransition } from "@/lib/viewTransitions";
import { ItemActions } from "../actions";
import { useEngagementEpoch } from "../actions/engagementSync";
import { CastRow } from "../components/CastRow";
import { ContainerMediaRows } from "../components/ContainerMediaRows";
import { DetailBackdrop, DetailOverview } from "../components/DetailStage";
import { EntityChildSearch } from "../components/EntityChildSearch";
import {
  EntityMasterDetailBrowse,
  usesMasterDetailBrowse,
} from "../components/EntityMasterDetailBrowse";
import { EntityMediaBrowse } from "../components/EntityMediaBrowse";
import { FeedNotificationToggle } from "../components/FeedNotificationToggle";
import { FeedRouteSelect } from "../components/feeds/FeedRouteSelect";
import { findCachedSectionItem } from "../components/HydratedSection";
import { LayoutView } from "../components/LayoutView";
import { MediaItemCard } from "../components/MediaItemCard";
import { NotAvailable } from "../components/NotAvailable";
import { PluginSurfaceRenderer } from "../components/PluginSurfaceRenderer";
import type { SeeAllTarget } from "../components/SectionView";
import { StartRadioButton } from "../components/StartRadio";
import { useListingRows } from "../components/useListingRows";
import { useRelationProbe } from "../components/useRelationProbe";
import { ViewerActions } from "../components/ViewerActions";
import { artworkBucketURL, artworkSrcSet, withFallbackPoster } from "../lib/artwork";
import { hasSquareArt } from "../lib/cardArt";
import {
  childContainerCandidates,
  nextUpChild,
  nextUpFinished,
  rolledContainerCandidates,
  rolledContainerLeft,
} from "../lib/containerChildren";
import {
  ancestorOf,
  confirmedEmptyCopies,
  groupHeading,
  groupSections,
  nextUpName,
  nextUpOrdinal,
  siblingContainers,
  similarContainers,
  similarityGroups,
  textOverview,
  withoutItem,
} from "../lib/containerPage";
import { entityIdFromAddress, entityPath, useCanonicalEntityAddress } from "../lib/entityAddress";
import {
  entityFacts,
  entityOffersWatchActions,
  entitySummary,
  groupCredits,
  heroFields,
  heroGroups,
  unwatchedCount,
  withItemCount,
} from "../lib/entityHero";
import { entityLinkState, readEntityPreview } from "../lib/entityPreview";
import { catalogueView } from "../lib/feeds";
import {
  entityPeople,
  layoutListsOnlyMedia,
  listensOverLayout,
  shuffled,
} from "../lib/listeningLayout";
import { mediaPath } from "../lib/mediaAddress";
import { seeAllTargetFor } from "../lib/seeall";
import {
  audioQueue,
  containerTrackRows,
  formatDuration,
  isAudioListing,
  playState,
} from "../lib/trackList";
import { fieldDisplayValue, formatScore, runtimeParts } from "../lib/viewerFields";
import {
  listsPlaysAlone,
  navTitleState,
  newStartID,
  type PlayerNavState,
  playQueueOf,
  queueWindow,
  rememberFullCatalogQueue,
} from "../lib/watchQueue";
import { nextUnskippedIndex, useAlwaysSkipTracks } from "../player/alwaysSkip";
import { usePlayerHost } from "../player/PlayerHost";
import { preloadPlayer } from "../player/preload";
import "./media-detail.css";
import "./entity-detail.css";

const NO_ITEMS: SourceItem[] = [];
const entityCacheKey = (id: string) => `entity:${id}`;
const entityMediaCacheKey = (id: string) => `entity-media:${id}`;
/** How many person Entities a similar-container search reads through. */
const SIMILAR_PEOPLE = 6;
/** The most similar containers the rail lists. */
const SIMILAR_LIMIT = 20;

// Entity detail (/entity/:entityId, a bare ID or a readable address naming one,
// CORE-2511), ported from the vanilla openEntity
// (app.js). The header shows the Entity's declared fields (server-stringified
// values). When the manifest carries a detail Layout for this Entity's Kind
// (role: "detail", matching entityKind), its Sections render through the same
// LayoutView as browse, with entityID riding the variables for entity-media
// Sources. Otherwise the hand-rolled mediaForEntity list renders, laid out by
// archetype and Media class (EntityMediaBrowse: track list, person). Related
// Entities (either relation direction, grouped by kind) render before both,
// so an Entity linked only to other Entities never opens empty. `kind` is a
// plugin display label, rendered as text only (invariant #1 / #5).
//
// Container lockup (CORE-1786): the header is the media detail stage (title,
// a kind chip, viewer-facing fields only) with one accent-filled action that
// plays or resumes the next-up child of the ordered Media list, and the list
// itself renders as ContainerChildren, grouped by kind in order (list rows on
// a phone). Related Entities stay cards, so a container's own containers read
// as one card each.
//
// Instant paint: an entity (and its related list) already loaded for the bound
// identity renders from the identity-scoped viewer cache and revalidates
// behind it; otherwise the header paints a title from identity-matched
// navigation state or from a section item already hydrated for this identity.
// Requests that do not depend on the entity result start alongside it: the
// detail Layout's sections once its Kind is known from a preview, and the
// related list whenever the manifest has no detail Layout at all.
export function EntityPage() {
  const { entityId: address = "" } = useParams();
  const entityId = entityIdFromAddress(address);
  const location = useLocation();
  const { manifest, revealed } = useSession();
  const identity = useViewerIdentity();
  const { skippedIDs } = useAlwaysSkipTracks(identity);
  const displayLocale = useDisplayLocale();
  const t = useT();
  const navigate = useNavigate();
  const host = usePlayerHost();
  const [entity, setEntity] = useState<EntityInfo | null>(
    () => readViewerCache<EntityInfo>(identity, entityCacheKey(entityId)) ?? null,
  );
  const [emptyCopies, setEmptyCopies] = useState<ReadonlySet<string>>();
  const [loading, setLoading] = useState(!entity);
  const [notFound, setNotFound] = useState(false);
  const [fallback, setFallback] = useState<SourceItem[] | null>(
    () => readViewerCache<SourceItem[]>(identity, entityMediaCacheKey(entityId)) ?? null,
  );
  const [entityDetailSurfaces, setEntityDetailSurfaces] = useState<PluginSurfaceDescriptor[]>([]);

  useEffect(() => {
    let alive = true;
    const appStore = isBeamfallAppStoreHost();
    void fetchPluginSurfaces("entity-detail", displayLocale)
      .then((surfaces) => {
        if (alive) {
          setEntityDetailSurfaces(
            surfaces.filter((s) => isPluginSurfaceAllowedForHost(s, appStore)),
          );
        }
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [displayLocale]);

  // Media of the next-up child container, read only when this Entity has no
  // playable Media of its own (a container of containers).
  // Matches of the in-container search; null while the search box is empty.
  const [searchResults, setSearchResults] = useState<SourceItem[] | null>(null);
  const [searchPending, setSearchPending] = useState(false);
  const deferredSearchResults = useDeferredValue(searchResults);
  const handleSearchResults = useCallback(
    (items: SourceItem[] | null) => startTransition(() => setSearchResults(items)),
    [],
  );
  useEffect(() => {
    setSearchResults(null);
    setSearchPending(false);
  }, [entityId]);
  const [fallbackRefreshing, setFallbackRefreshing] = useState(false);
  const fallbackRef = useRef(fallback);
  fallbackRef.current = fallback;
  const fallbackEntityRef = useRef(entityId);
  const [childMedia, setChildMedia] = useState<{ id: string; items: SourceItem[] } | null>(null);

  const navPreview = readEntityPreview(location.state, identity, entityId);
  const cachedSectionItem = findCachedSectionItem(identity, entityId);
  const previewTitle = navPreview?.title ?? cachedSectionItem?.title ?? "";
  const kindHint = entity?.kind ?? navPreview?.kind;
  const kindLabel = displayString(entity?.kindDisplayName, displayLocale) || kindHint;
  // The hero (CORE-2441): backdrop, poster, facts, overview and the fields
  // left over, all from what the Entity declares.
  const facts = entityFacts(entity);
  // Without a summary, a free-text field reads as the clamped overview (CORE-2522).
  const { overview: summary, fields } = textOverview(
    entitySummary(entity),
    heroFields(entity, facts.year),
  );
  const backdrop = entity?.artworkSlots?.backdrop ?? "";
  // A person's headshot is its poster (CORE-2406).
  const photo = entity?.artworkSlots?.poster ?? cachedSectionItem?.artworkSlots?.poster ?? "";
  const heroGrouped = heroGroups(entity?.relatedEntities);
  const layouts = manifest?.layouts || [];
  const detailLayout: Layout | null =
    (kindHint && layouts.find((l) => l.role === "detail" && l.entityKind === kindHint)) || null;
  // The related list is needed when the known Kind has no detail Layout, or
  // when no Kind could ever match one — that request does not wait on fetchEntity.
  const needsFallback =
    !notFound && !detailLayout && (!!kindHint || !layouts.some((l) => l.role === "detail"));
  // An audio container or person lists its Media the listening way over a
  // detail Layout that only lists them (CORE-2362); null while that is unknown.
  const listens = notFound
    ? false
    : listensOverLayout(detailLayout, entity, fallback, navPreview?.mediaClass);
  // The primary action reads the Entity's own Media whether or not a detail
  // Layout renders them (CORE-1786: one accent action on every container).
  const needsDirectMedia = !notFound;
  // A person or category lists its Media rolled up to their containers
  // (CORE-3058), so a detail Layout that only lists its Media gives way to
  // that list.
  const rollsOverLayout =
    !!detailLayout &&
    listens === false &&
    !!entity &&
    entity.archetype !== "container" &&
    layoutListsOnlyMedia(detailLayout);

  // The listed Media's rows, read once for the track list and this page's
  // Play action, so both start and queue an audio container's tracks in the
  // order the list shows (grouped and numbered by stored position, CORE-1635).
  const listedItems = needsFallback || listens || rollsOverLayout ? fallback : null;
  const listing = useListingRows(entity, listedItems ?? NO_ITEMS);
  // A listing whose relation sequences or credits its Media by role (CORE-3014)
  // keeps the server's order and hands the player no queue: each Media is
  // started on its own, so finishing one never starts the next (ADR-0055 §2.4).
  const probe = useRelationProbe(entity, listedItems ?? NO_ITEMS);
  // Media whose plugin declares it plays alone is started on its own too (CORE-3147).
  const relationOrdered =
    probe.sequenced || probe.roles !== null || listsPlaysAlone(fallback ?? NO_ITEMS);
  const albumTracks = useMemo(
    () =>
      relationOrdered
        ? null
        : (containerTrackRows(entity, listedItems ?? NO_ITEMS, listing.rows) ?? null),
    [entity, listedItems, listing.rows, relationOrdered],
  );
  const trackOrder = useMemo(() => albumTracks?.map((track) => track.item) ?? null, [albumTracks]);
  // Until an audio container's order is known, offer no Play action that could
  // start the wrong track.
  const orderPending =
    probe.pending || (listing.wanted && listing.rows === null && entity?.archetype === "container");
  const ordered = trackOrder ?? fallback;
  // A Media item of its own plays first unless all are finished and a rolled-up
  // container card still has children left (CORE-3058).
  const ownNext = useMemo(
    () => (!ordered || orderPending ? null : nextUpChild(ordered)),
    [ordered, orderPending],
  );
  const directNext =
    ownNext && nextUpFinished(ownNext) && rolledContainerLeft(ordered ?? NO_ITEMS) ? null : ownNext;
  // Otherwise play on through the rolled-up container cards, else the child
  // containers: the ids of the containers to try in turn, as a JSON key.
  const childContainerKey = useMemo(() => {
    if (!fallback || orderPending || directNext) return "";
    const rolled = rolledContainerCandidates(fallback);
    const candidates =
      rolled.length > 0 ? rolled : childContainerCandidates(entity?.relatedEntities);
    return candidates.length > 0 ? JSON.stringify(candidates.map((item) => item.id)) : "";
  }, [fallback, orderPending, directNext, entity]);
  const childItems =
    childContainerKey && childMedia?.id === childContainerKey ? childMedia.items : null;
  const childNext = childItems ? nextUpChild(childItems) : null;
  // A finished item of its own plays again when the containers hold nothing.
  const playsOwn = !!directNext || (!!childItems && !childNext);
  const fallbackQueue = useMemo(() => {
    if (relationOrdered) return undefined;
    if (playsOwn && trackOrder) return audioQueue(trackOrder);
    const queueSource = playsOwn ? fallback : childItems;
    return queueSource ? playQueueOf(queueSource) : undefined;
  }, [relationOrdered, playsOwn, trackOrder, fallback, childItems]);
  const nextUp = playsOwn ? ownNext : childNext;
  // The listed Media once known to be all audio: what Shuffle plays, and for a
  // container the sign to name its people under the title.
  const isAudio = isAudioListing(fallback ?? NO_ITEMS, listing.rows ?? {});
  // Listening artwork is square (CORE-2362): an album, artist, playlist or
  // podcast hero frames its art 1:1, a film or show keeps the 2:3 poster
  // (CORE-4032). The card that opened the page says so first; else the
  // Entity's own listing, all audio Media or all square-art containers.
  const squareArt =
    hasSquareArt(navPreview ?? undefined) ||
    !!entity?.audioForm ||
    isAudio ||
    (!!fallback && fallback.length > 0 && fallback.every((item) => hasSquareArt(item)));
  // The primary action names the child it plays by its plugin ordinal
  // (CORE-2826); a listening page keeps the plain label.
  const nextUpOrdinalText = nextUp && !isAudio ? nextUpOrdinal(nextUp.item, displayLocale) : "";
  const listeningTracks = useMemo(() => {
    if (relationOrdered) return null;
    if (trackOrder) return trackOrder;
    if (entity?.archetype !== "person" || !listedItems || !listing.rows || !isAudio) return null;
    return listedItems.filter((item) => item.kind === "media");
  }, [relationOrdered, trackOrder, entity, listedItems, listing.rows, isAudio]);
  const people = trackOrder ? entityPeople(entity) : [];
  const unwatched = unwatchedCount(fallback);
  const remainingLabel = t(isAudio ? "cardUnplayed" : "entityDetailUnwatched", {
    count: unwatched,
  });
  const isPersonHeader = entity?.archetype === "person";
  const isAlbumHero = Boolean(
    entity?.archetype === "container" && isAudio && !entity?.subscriptionID && !relationOrdered,
  );
  const albumDateField = isAlbumHero ? facts.date?.name : undefined;
  const visibleFields = albumDateField
    ? fields.filter((field) => field.name !== albumDateField)
    : fields;
  const albumYear =
    facts.year ??
    (facts.date ? Number(facts.date.value.trim().slice(0, 4)) || undefined : undefined);
  const albumTrackCount = albumTracks?.length ?? 0;
  const albumDurationSeconds =
    albumTracks?.reduce(
      (sum, track) =>
        sum + (track.durationSeconds && track.durationSeconds > 0 ? track.durationSeconds : 0),
      0,
    ) ?? 0;
  const albumDurationText =
    albumDurationSeconds >= 60
      ? (() => {
          const { hours, minutes } = runtimeParts(albumDurationSeconds);
          return hours > 0
            ? t("mediaDetailRuntimeHours", { hours, minutes })
            : t("mediaDetailRuntimeMinutes", { minutes });
        })()
      : albumDurationSeconds > 0
        ? formatDuration(albumDurationSeconds)
        : "";
  const compactHeader =
    !!entity &&
    !isPersonHeader &&
    entity.archetype !== "container" &&
    (entity.archetype === "category" ||
      (!summary &&
        (/^(genre|studio|tag|collection)$/i.test(entity.kind) ||
          (!!entity.archetype && fields.length === 0))));
  const albumMetaItems = isAlbumHero
    ? [
        ...(kindLabel ? [{ key: "kind", text: kindLabel, className: "bf-entity-kind" }] : []),
        ...(albumYear ? [{ key: "year", text: String(albumYear) }] : []),
        ...(albumTrackCount > 0
          ? [{ key: "tracks", text: t("playlistTrackCount", { count: albumTrackCount }) }]
          : []),
        ...(albumDurationText ? [{ key: "duration", text: albumDurationText }] : []),
        ...(facts.rating
          ? [{ key: "rating", text: facts.rating, variant: "rating" as const }]
          : []),
        ...(facts.score
          ? [
              {
                key: "score",
                text: `\u2605 ${formatScore(facts.score.value, displayLocale)}`,
                variant: "score" as const,
                spoken: t("mediaDetailScoreLabel", {
                  label: displayString(facts.score.label, displayLocale) || t("mediaDetailScore"),
                  score: formatScore(facts.score.value, displayLocale),
                  votes: facts.score.votes,
                }),
              },
            ]
          : []),
      ].filter((item) => item.text !== "")
    : [];
  const albumCategories = isAlbumHero
    ? facts.categories.filter((group) => group.shown.length > 0)
    : [];
  const factItems = [
    ...(compactHeader || isPersonHeader
      ? []
      : [{ key: "kind", text: kindLabel ?? "", className: "bf-entity-kind" }]),
    { key: "year", text: facts.year ? String(facts.year) : "" },
    { key: "rating", text: facts.rating ?? "", variant: "rating" as const },
    ...(facts.score
      ? [
          {
            key: "score",
            text: `\u2605 ${formatScore(facts.score.value, displayLocale)}`,
            variant: "score" as const,
            spoken: t("mediaDetailScoreLabel", {
              label: displayString(facts.score.label, displayLocale) || t("mediaDetailScore"),
              score: formatScore(facts.score.value, displayLocale),
              votes: facts.score.votes,
            }),
          },
        ]
      : []),
    // Category chips link to their Entity, with "+N" for the rest of a kind (CORE-2504).
    ...facts.categories.flatMap((group) => [
      ...group.shown.map((credit) => ({
        key: `category:${group.kind}:${credit.entityID || credit.title}`,
        text: credit.title,
        ...(credit.entityID
          ? { variant: "link" as const, to: `/entity/${encodeURIComponent(credit.entityID)}` }
          : {}),
      })),
      ...(group.more > 0
        ? [
            {
              key: `category:${group.kind}:more`,
              text: `+${group.more}`,
              spoken: t("mediaDetailMoreCount", { count: group.more }),
            },
          ]
        : []),
    ]),
    // Without a poster to carry it, the unwatched count is a chip.
    ...(!photo && !isAudio && unwatched > 0 ? [{ key: "unwatched", text: remainingLabel }] : []),
  ].filter((item) => item.text !== "");
  const itemCount = (count: number) => t("entityDetailItemCount", { count });
  // A middle-level parent heads its own children with their count; an audio
  // container's track list and a person's Media keep their own headings.
  const childCount =
    entity?.archetype === "container" && !trackOrder && fallback
      ? fallback.filter((item) => item.kind === "media").length
      : 0;
  // A container with Media of its own names the container it sits under and
  // drops that container's one-card rail (CORE-2510).
  const ancestor = useMemo(
    () =>
      ancestorOf(entity, fallback ? fallback.filter((item) => item.kind === "media").length : 0),
    [entity, fallback],
  );
  const groups = { ...heroGrouped, containers: withoutItem(heroGrouped.containers, ancestor?.id) };
  const containerCardCount = groups.containers.reduce(
    (sum, group) => sum + group.items.filter((item) => !emptyCopies?.has(item.id)).length,
    0,
  );
  const directMediaCount = fallback ? withoutShownCards(fallback, groups.containers).length : null;
  const listedMediaCount =
    directMediaCount !== null || containerCardCount > 0
      ? (directMediaCount ?? 0) + containerCardCount
      : null;
  // Whether the ancestor (and so the readable address) is settled.
  const ancestorKnown = !!entity && (entity.archetype !== "container" || fallback !== null);
  // The spoiler guard keys a container's children on its outermost ancestor (CORE-3057).
  const guardContainerID =
    ancestorKnown && entity?.archetype === "container" ? (ancestor?.id ?? entity.id) : undefined;
  useCanonicalEntityAddress(entity, ancestor?.title, ancestorKnown);
  const [ancestorEntity, setAncestorEntity] = useState<EntityInfo | null>(null);
  const siblings = siblingContainers(
    ancestorEntity?.id === ancestor?.id ? ancestorEntity : null,
    entity,
  );
  const [similar, setSimilar] = useState<{ id: string; items: SourceItem[] } | null>(null);
  const similarItems = similar?.id === entityId ? similar.items : [];
  // The Entity read carries related-Entity engagement, so it reloads with it.
  const engagementEpoch = useEngagementEpoch();
  const feedSubscriptionID =
    entity?.id === entityId
      ? entity?.audioForm === "feed"
        ? (entity.subscriptionID ?? "")
        : (entity?.subscriptionID ?? "")
      : "";
  const [feedFollow, setFeedFollow] = useState<{ id: string; info: FollowInfo } | null>(null);
  const [feedEntries, setFeedEntries] = useState<{
    id: string;
    items: SubscriptionEntry[];
  } | null>(null);
  const [followingFeed, setFollowingFeed] = useState(false);
  const currentFollow =
    feedSubscriptionID && feedFollow?.id === feedSubscriptionID ? feedFollow.info : null;
  const currentFeedEntries =
    feedSubscriptionID && feedEntries?.id === feedSubscriptionID ? feedEntries.items : null;
  const feedSortedEntries = useMemo(
    () => (currentFeedEntries ? catalogueView(currentFeedEntries, "all", "newest") : []),
    [currentFeedEntries],
  );
  const feedLatestEntry = useMemo(
    () => feedSortedEntries.find((entry) => !entry.played) ?? feedSortedEntries[0] ?? null,
    [feedSortedEntries],
  );
  useEffect(() => {
    if (!feedSubscriptionID) return;
    let alive = true;
    Promise.resolve(fetchSubscriptionFollow(feedSubscriptionID))
      .then((info) => {
        if (alive && info) setFeedFollow({ id: feedSubscriptionID, info });
      })
      .catch(() => {});
    Promise.resolve(fetchSubscriptionEntries?.(feedSubscriptionID))
      .then((items) => {
        if (alive && Array.isArray(items)) setFeedEntries({ id: feedSubscriptionID, items });
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [feedSubscriptionID, identity, engagementEpoch]);

  async function followShow() {
    if (!feedSubscriptionID || followingFeed) return;
    setFollowingFeed(true);
    try {
      const updated = await setFollow?.(feedSubscriptionID, true);
      const refreshed = await Promise.resolve(fetchSubscriptionFollow(feedSubscriptionID)).catch(
        () => null,
      );
      setFeedFollow({
        id: feedSubscriptionID,
        info: refreshed ??
          updated ?? {
            id: feedSubscriptionID,
            title: entity?.title ?? previewTitle,
            followed: true,
            newEntryRoute: "new",
          },
      });
    } catch {
      // Follow state remains unfollowed so the listener can try again.
    } finally {
      setFollowingFeed(false);
    }
  }

  function playFeedLatest() {
    if (feedLatestEntry) {
      const queue = feedSortedEntries.map((entry) => ({
        id: entry.mediaID,
        title: entry.title || t("feedsUntitled"),
      }));
      const target = {
        id: feedLatestEntry.mediaID,
        title: feedLatestEntry.title || t("feedsUntitled"),
      };
      const state = playState(identity, queue, target);
      if (host?.playDocked) {
        host.playDocked({
          mediaId: target.id,
          state: { ...state, startID: newStartID() },
          search: "",
          titleSelectionEpoch: Date.now(),
        });
        return;
      }
      navigate(mediaPath("watch", target.id), { state });
      return;
    }
    playNext();
  }
  // A detail Layout that only lists a container's own video Media renders as
  // rows that open each item's detail page (CORE-2510).
  const listsOwnMedia = !!detailLayout && layoutListsOnlyMedia(detailLayout) && listens === false;
  const mediaRows = listsOwnMedia && entity?.archetype === "container";
  const rowsTitle = detailLayout
    ? displayString(detailLayout.sections[0]?.title, displayLocale)
    : "";

  useEffect(() => {
    if (!entityId) return;
    let alive = true;
    const controller = new AbortController();
    const key = entityCacheKey(entityId);
    const cached = readViewerCache<EntityInfo>(identity, key);
    setEntity(cached ?? null);
    setEmptyCopies(undefined);
    setLoading(!cached);
    setNotFound(false);
    fetchEntity(entityId, controller.signal)
      .then((e) => {
        if (!alive) return;
        if (!e) {
          deleteViewerCache(identity, key);
          setEntity(null);
          setNotFound(true);
          return;
        }
        writeViewerCache(identity, key, e);
        setEntity(e);
        void confirmedEmptyCopies(
          e.relatedEntities ?? [],
          (id) => fetchMediaForEntity(id, controller.signal),
          (id) => fetchEntity(id, controller.signal),
          controller.signal,
        ).then((empty) => {
          if (alive && empty.size) setEmptyCopies(empty);
        });
      })
      .catch((err: unknown) => {
        if (!alive) return;
        if (isAuthRejection(err)) clearViewerCache();
        // A failed revalidation keeps the entity already shown for this
        // identity; anything else fails closed to the not-available surface.
        if (cached && !isAuthRejection(err)) return;
        setEntity(null);
        setNotFound(true);
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [identity, entityId, engagementEpoch]);

  // The Entity's own Media: the hand-rolled list when no detail Layout renders
  // them, and the primary action's next-up child either way. Reloads whenever
  // watched, watchlist or rating state changes under it.
  useEffect(() => {
    if (!entityId || !needsDirectMedia) return;
    let alive = true;
    const controller = new AbortController();
    const key = entityMediaCacheKey(entityId);
    const cached = readViewerCache<SourceItem[]>(identity, key);
    const sameEntity = fallbackEntityRef.current === entityId;
    fallbackEntityRef.current = entityId;
    if (cached !== undefined) {
      setFallback(cached);
      setFallbackRefreshing(false);
    } else if (sameEntity && fallbackRef.current && fallbackRef.current.length > 0) {
      setFallbackRefreshing(true);
    } else {
      setFallback(null);
      setFallbackRefreshing(false);
    }
    fetchMediaForEntity(entityId, controller.signal, { rollUp: true })
      .then((items) => {
        if (!alive) return;
        writeViewerCache(identity, key, items);
        setFallback(items);
        setFallbackRefreshing(false);
      })
      .catch((err: unknown) => {
        if (!alive) return;
        setFallbackRefreshing(false);
        if (isAuthRejection(err)) clearViewerCache();
        else if (cached) return;
        setFallback([]);
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [identity, entityId, needsDirectMedia, engagementEpoch]);

  useEffect(() => {
    if (!childContainerKey) return;
    let alive = true;
    const controller = new AbortController();
    const ids = JSON.parse(childContainerKey) as string[];
    playThroughMedia(ids, entityId ?? "", controller.signal)
      .then((items) => {
        if (alive) setChildMedia({ id: childContainerKey, items });
      })
      .catch((err: unknown) => {
        if (!alive) return;
        // An expired session is not an empty search: offer nothing to play.
        if (isAuthRejection(err)) {
          clearViewerCache();
          setChildMedia(null);
          return;
        }
        setChildMedia({ id: childContainerKey, items: [] });
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [childContainerKey, entityId, engagementEpoch]);

  // The ancestor's own read lists this container's siblings (CORE-2522).
  const ancestorID = ancestor?.id ?? "";
  useEffect(() => {
    if (!ancestorID) return;
    let alive = true;
    const controller = new AbortController();
    fetchEntity(ancestorID, controller.signal)
      .then((read) => {
        if (alive) setAncestorEntity(read);
      })
      .catch((err: unknown) => {
        if (alive && isAuthRejection(err)) clearViewerCache();
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [ancestorID]);

  // A top-level container finds similar ones through its category and person
  // Entities (CORE-2512). Each read may fail on its own; the rail shows what
  // the rest found.
  const similarFrom =
    entity?.archetype === "container" && entity.id === entityId && ancestorKnown && !ancestor
      ? entity
      : null;
  useEffect(() => {
    if (!similarFrom) return;
    const through = similarityGroups(similarFrom);
    const ids = [
      ...through.filter((g) => g.archetype === "category").flatMap((g) => g.items),
      ...through
        .filter((g) => g.archetype === "person")
        .flatMap((g) => g.items)
        .slice(0, SIMILAR_PEOPLE),
    ].map((item) => item.id);
    const unique = [...new Set(ids)];
    if (unique.length === 0) return;
    let alive = true;
    const controller = new AbortController();
    Promise.allSettled(unique.map((id) => fetchEntity(id, controller.signal))).then(
      async (reads) => {
        if (!alive) return;
        const found = reads.map((read) => (read.status === "fulfilled" ? read.value : null));
        setSimilar({
          id: similarFrom.id,
          items: similarContainers(similarFrom, found, SIMILAR_LIMIT),
        });
        const empty = await confirmedEmptyCopies(
          found.flatMap((e) => e?.relatedEntities ?? []).filter((g) => g.kind === similarFrom.kind),
          (id) => fetchMediaForEntity(id, controller.signal),
          (id) => fetchEntity(id, controller.signal),
          controller.signal,
        );
        if (!alive || !empty.size) return;
        setSimilar({
          id: similarFrom.id,
          items: similarContainers(similarFrom, found, SIMILAR_LIMIT, empty),
        });
      },
    );
    return () => {
      alive = false;
      controller.abort();
    };
  }, [similarFrom]);

  // Plays or resumes the next-up child with the container's order as the queue.
  function playNext() {
    if (!nextUp) return;
    // A relation-ordered listing's Media plays alone; the one-item queue also
    // ends an earlier Play all queue, so it never runs on (ADR-0055 §2.4).
    const queue = relationOrdered ? playQueueOf([nextUp.item]) : fallbackQueue;
    let target: { id: string; title: string } = nextUp.item;
    if (isAudio && !relationOrdered && queue && queue.length > 0 && skippedIDs.has(target.id)) {
      const startIdx = Math.max(
        0,
        queue.findIndex((entry) => entry.id === target.id),
      );
      const unskippedIdx = nextUnskippedIndex(queue, startIdx, 1, skippedIDs);
      if (unskippedIdx >= 0) target = queue[unskippedIdx]!;
    }
    const state: PlayerNavState = { ...navTitleState(identity, target.title) };
    if (identity && queue && queue.length > 0) {
      const windowed = queueWindow(queue, target.id);
      const catalogKey = rememberFullCatalogQueue(identity, windowed, queue);
      state.queue = windowed;
      state.queueIdentity = identity;
      if (!relationOrdered) state.explicitQueue = true;
      if (catalogKey) state.catalogKey = catalogKey;
    }
    if ((isAudio || nextUp.item.mediaClass === "audio") && host?.playDocked) {
      host.playDocked({
        mediaId: target.id,
        state: {
          ...state,
          startID: newStartID(),
          ...(skippedIDs.has(target.id) ? { allowSkipped: true } : {}),
        },
        search: "",
        titleSelectionEpoch: Date.now(),
      });
      return;
    }
    navigate(mediaPath("watch", target.id), { state });
  }

  // Plays every listed track in a fresh random order (CORE-2362).
  function shuffleAll() {
    if (!listeningTracks || listeningTracks.length === 0) return;
    const order = shuffled(listeningTracks);
    const firstIdx = nextUnskippedIndex(order, 0, 1, skippedIDs);
    const first = firstIdx >= 0 ? order[firstIdx]! : order[0]!;
    const state: PlayerNavState = {
      ...playState(identity, audioQueue(order), first),
      ...(skippedIDs.has(first.id) ? { allowSkipped: true } : {}),
    };
    if (host?.playDocked) {
      host.playDocked({
        mediaId: first.id,
        state: { ...state, startID: newStartID() },
        search: "",
        titleSelectionEpoch: Date.now(),
      });
      return;
    }
    navigate(mediaPath("watch", first.id), { state });
  }

  // The same way back the media detail page offers (CORE-2322).
  function goBack() {
    withViewTransition(
      () => {
        // "default" is the entry the app was loaded on: nothing in-app to return to.
        if (location.key !== "default") navigate(-1);
        else navigate("/");
      },
      { direction: "backward" },
    );
  }

  function buildSeeAll(section: Section): SeeAllTarget {
    return seeAllTargetFor({
      section,
      libraryID: "",
      entityID: entityId || "",
      returnTo: `/entity/${encodeURIComponent(entityId || "")}`,
    });
  }

  const backButton = (
    <button type="button" className="bf-detail-back" onClick={goBack}>
      <ArrowLeft aria-hidden />
      {t("back")}
    </button>
  );

  const actionSize = compactHeader || isPersonHeader ? "sm" : "lg";
  const detailControls = (feedSubscriptionID || nextUp || entity) && (
    <div className="bf-detail-controls">
      {feedSubscriptionID
        ? currentFollow && (
            <div className="bf-detail-actions">
              {currentFollow.followed ? (
                <>
                  <button
                    type="button"
                    className={`${buttonVariants({ size: actionSize })} bf-detail-play`}
                    disabled={!feedLatestEntry && !nextUp}
                    onClick={playFeedLatest}
                    onPointerEnter={preloadPlayer}
                    onFocus={preloadPlayer}
                  >
                    <Play aria-hidden />
                    {t("feedsPlayLatestUnplayed")}
                  </button>
                  <FeedRouteSelect
                    route={currentFollow.newEntryRoute || "new"}
                    onChange={async (route) => {
                      const saved = await setFollowNewEntryRoute(currentFollow.id, route);
                      setFeedFollow((prev) =>
                        prev?.id === feedSubscriptionID && prev.info.id === saved.id
                          ? {
                              ...prev,
                              info: {
                                ...prev.info,
                                newEntryRoute: saved.newEntryRoute,
                              },
                            }
                          : prev,
                      );
                    }}
                  />
                  <FeedNotificationToggle
                    key={currentFollow.id}
                    follow={currentFollow}
                    onSaved={(saved) =>
                      setFeedFollow((prev) =>
                        prev?.id === feedSubscriptionID && prev.info.id === saved.id
                          ? {
                              ...prev,
                              info: {
                                ...prev.info,
                                newEntryNotifications: saved.newEntryNotifications,
                              },
                            }
                          : prev,
                      )
                    }
                  />
                  {(feedLatestEntry || nextUp) && (
                    <p className="bf-entity-next">
                      <span className="bf-entity-ondeck">{t("entityDetailUpNext")}</span>
                      <span>
                        {feedLatestEntry
                          ? feedLatestEntry.title || t("feedsUntitled")
                          : nextUp
                            ? nextUpName(nextUp.item, displayLocale)
                            : ""}
                      </span>
                    </p>
                  )}
                </>
              ) : (
                <button
                  type="button"
                  className={`${buttonVariants({ size: actionSize })} bf-detail-play`}
                  disabled={followingFeed}
                  onClick={() => void followShow()}
                >
                  {t("feedsFollow")}
                </button>
              )}
            </div>
          )
        : nextUp && (
            <div className="bf-detail-actions">
              {/* The one accent-filled action: the next-up child. */}
              <button
                type="button"
                className={`${buttonVariants({ size: actionSize })} bf-detail-play`}
                // The name starts with the visible label, so voice control
                // finds the button by what it shows in every locale, then
                // adds the title it plays.
                aria-label={
                  nextUpOrdinalText
                    ? `${t(nextUp.resume ? "mediaDetailResumeLabel" : "mediaDetailPlayLabel", { title: nextUpOrdinalText })}, ${nextUp.item.title}`
                    : t(nextUp.resume ? "mediaDetailResumeLabel" : "mediaDetailPlayLabel", {
                        title: nextUp.item.title,
                      })
                }
                onClick={playNext}
                onPointerEnter={preloadPlayer}
                onFocus={preloadPlayer}
              >
                <Play aria-hidden />
                {nextUpOrdinalText
                  ? t(nextUp.resume ? "mediaDetailResumeLabel" : "mediaDetailPlayLabel", {
                      title: nextUpOrdinalText,
                    })
                  : nextUp.resume
                    ? t("mediaDetailResume")
                    : t("play")}
              </button>
              {listeningTracks && listeningTracks.length > 1 && (
                <button
                  type="button"
                  className={`${buttonVariants({ variant: "ghost", size: actionSize })} bf-detail-secondary`}
                  onClick={shuffleAll}
                  onPointerEnter={preloadPlayer}
                  onFocus={preloadPlayer}
                >
                  <Shuffle aria-hidden />
                  {t("libraryBrowseShuffle")}
                </button>
              )}
              {/* Radio plays on from this Entity with related music (CORE-2772). */}
              {isAudio && entity && <StartRadioButton entityID={entity.id} />}
              {!(isAlbumHero && !nextUp.resume && nextUp.item.id === ordered?.[0]?.id) && (
                <p className="bf-entity-next">
                  {!compactHeader && !isPersonHeader && (
                    <span className="bf-entity-ondeck">
                      {t(isAudio ? "entityDetailUpNext" : "entityDetailOnDeck")}
                    </span>
                  )}
                  <span>
                    {isAudio
                      ? nextUpName(nextUp.item, displayLocale)
                      : t("entityDetailNextUp", {
                          title: nextUpName(nextUp.item, displayLocale),
                        })}
                  </span>
                </p>
              )}
            </div>
          )}
      {entity && (
        <ItemActions
          target={{ entityID: entityId }}
          isAudio={isAudio}
          bulk={isAudio}
          season={entity.kind === "season"}
          hideTitle={entity.title}
          watchActions={entityOffersWatchActions(entity.archetype)}
          className="bf-detail-item-actions"
        />
      )}
    </div>
  );

  const showInitialSkeleton = useDelayedLoading(loading && !entity && !previewTitle);
  const showMetaSkeleton = useDelayedLoading(loading && !entity);
  const childrenPending = searchPending || fallbackRefreshing;
  const albumWash =
    isAlbumHero && cachedSectionItem?.artwork?.dominantColor
      ? ({ "--bf-album-wash": cachedSectionItem.artwork.dominantColor } as React.CSSProperties)
      : undefined;
  const tracksSearchNode =
    isAlbumHero && entity?.archetype === "container" && fallback && fallback.length > 1 ? (
      <EntityChildSearch
        entityId={entityId}
        title={entity.title}
        onResults={handleSearchResults}
        onPendingChange={setSearchPending}
      />
    ) : undefined;

  return (
    <AppShell actions={<ViewerActions />}>
      {loading && !entity && !previewTitle && (
        <div className="bf-detail bf-entity-detail">
          {backButton}
          {showInitialSkeleton && (
            <div aria-hidden className="flex flex-col gap-4">
              <div className="flex flex-col gap-1">
                <Skeleton className="bf-shimmer h-9 w-72 max-w-full" />
                <Skeleton className="bf-shimmer h-[22px] w-28" />
              </div>
              <Skeleton className="bf-shimmer h-10 w-80 max-w-full" />
            </div>
          )}
        </div>
      )}
      {/* fetchEntity returns null for an inaccessible OR a missing entity (the
          server fails closed with no oracle). A direct deep link to either
          resolves to the same leak-safe terminal surface — never "No results",
          which would mislead and could hint that the id is merely empty. */}
      {notFound && !loading && (
        <div className="bf-detail bf-entity-detail">
          {backButton}
          <NotAvailable />
        </div>
      )}
      {!notFound && (entity || previewTitle) && (
        <div
          className={`bf-detail bf-entity-detail flex flex-col ${isAlbumHero ? "gap-6" : "gap-8"}`}
        >
          {isAlbumHero && photo && (
            <div className="bf-album-background" aria-hidden="true">
              <img src={artworkBucketURL(photo, "w320")} alt="" />
            </div>
          )}
          <DetailHeroLayout
            as="header"
            compact={compactHeader}
            backdrop={
              !compactHeader && backdrop ? (
                <DetailBackdrop key={backdrop} url={backdrop} />
              ) : undefined
            }
            hasBackdrop={!compactHeader && Boolean(backdrop)}
            data-compact-header={compactHeader ? "true" : undefined}
            data-person-header={isPersonHeader ? "true" : undefined}
            data-album-hero={isAlbumHero ? "true" : undefined}
            style={albumWash}
            back={backButton}
            compactContent={
              compactHeader ? (
                <div className="bf-entity-compact-row">
                  <div className="bf-entity-compact-lead">
                    {photo && (
                      <img
                        className="bf-entity-compact-thumb"
                        src={artworkBucketURL(photo, "w320")}
                        srcSet={artworkSrcSet(photo, ["w320", "w640"])}
                        sizes="48px"
                        alt=""
                      />
                    )}
                    <div className="bf-entity-compact-heading">
                      <h1 className="bf-page-title">{entity?.title ?? previewTitle}</h1>
                      {(kindLabel || (listedMediaCount !== null && listedMediaCount > 0)) && (
                        <p className="bf-entity-compact-meta">
                          {kindLabel && <span className="bf-entity-kind">{kindLabel}</span>}
                          {kindLabel && listedMediaCount !== null && listedMediaCount > 0 && (
                            <span aria-hidden="true"> · </span>
                          )}
                          {listedMediaCount !== null && listedMediaCount > 0 && (
                            <span>{listedMediaCount}</span>
                          )}
                        </p>
                      )}
                    </div>
                  </div>
                  {detailControls}
                </div>
              ) : undefined
            }
            lockupClassName={`bf-entity-lockup${photo ? " bf-entity-has-photo" : ""}`}
            artwork={
              photo ? (
                <div className="bf-entity-poster">
                  <img
                    className={`bf-detail-poster bf-entity-photo${squareArt ? " bf-entity-photo-square" : ""}`}
                    src={artworkBucketURL(photo, "w320")}
                    srcSet={artworkSrcSet(photo, ["w320", "w640"])}
                    sizes={
                      isPersonHeader
                        ? "(max-width: 640px) 120px, 132px"
                        : "(max-width: 640px) 120px, 240px"
                    }
                    alt=""
                  />
                  {!isAudio && unwatched > 0 && (
                    <span className="bf-card-badge bf-entity-unwatched">
                      <span aria-hidden="true">{unwatched}</span>
                      <span className="sr-only">{remainingLabel}</span>
                    </span>
                  )}
                </div>
              ) : undefined
            }
            eyebrow={
              ancestor ? (
                <p className="bf-entity-parent">
                  <Link
                    to={entityPath(ancestor.id, revealed ? undefined : { title: ancestor.title })}
                    state={entityLinkState(ancestor, identity)}
                  >
                    {ancestor.title}
                  </Link>
                </p>
              ) : undefined
            }
            title={entity?.title ?? previewTitle}
            subtitle={
              siblings || people.length > 0 ? (
                <>
                  {siblings && (
                    <nav
                      className="bf-entity-siblings"
                      aria-label={groupHeading(siblings.group, displayLocale)}
                    >
                      <ul>
                        {siblings.items.map((item) => (
                          <li key={item.id}>
                            <Link
                              to={entityPath(
                                item.id,
                                revealed
                                  ? undefined
                                  : { title: item.title, parent: ancestor?.title },
                              )}
                              state={entityLinkState(item, identity)}
                              aria-current={item.id === entityId ? "page" : undefined}
                            >
                              {item.title}
                            </Link>
                          </li>
                        ))}
                      </ul>
                    </nav>
                  )}
                  {people.length > 0 && (
                    <p className="bf-entity-people">
                      {people.map((person, index) => (
                        <Fragment key={person.id}>
                          {index > 0 && ", "}
                          <Link
                            to={`/entity/${encodeURIComponent(person.id)}`}
                            state={entityLinkState(person, identity)}
                          >
                            {person.title}
                          </Link>
                        </Fragment>
                      ))}
                    </p>
                  )}
                </>
              ) : undefined
            }
            meta={
              isAlbumHero ? (
                albumMetaItems.length > 0 ||
                albumCategories.length > 0 ||
                (!entity && showMetaSkeleton) ? (
                  <>
                    {albumMetaItems.length > 0 && (
                      <ul
                        className="bf-detail-meta bf-album-meta"
                        aria-label={t("mediaDetailFacts")}
                      >
                        {albumMetaItems.map((item) => (
                          <li
                            key={item.key}
                            className={"className" in item ? item.className : undefined}
                            data-variant={"variant" in item ? item.variant : undefined}
                          >
                            {"spoken" in item ? (
                              <>
                                <span aria-hidden="true">{item.text}</span>
                                <span className="sr-only">{item.spoken}</span>
                              </>
                            ) : (
                              item.text
                            )}
                          </li>
                        ))}
                      </ul>
                    )}
                    {albumCategories.length > 0 && (
                      <p className="bf-detail-categories">
                        {albumCategories.map((group, groupIndex) => (
                          <span key={group.kind}>
                            {groupIndex > 0 && (
                              <span className="bf-detail-sep" aria-hidden="true">
                                {" · "}
                              </span>
                            )}
                            {group.shown.map((credit, index) => (
                              <span key={credit.entityID || credit.title}>
                                {index > 0 && ", "}
                                {credit.entityID ? (
                                  <Link to={`/entity/${encodeURIComponent(credit.entityID)}`}>
                                    {credit.title}
                                  </Link>
                                ) : (
                                  credit.title
                                )}
                              </span>
                            ))}
                          </span>
                        ))}
                      </p>
                    )}
                    {!entity && showMetaSkeleton && (
                      <Skeleton aria-hidden className="bf-shimmer h-10 w-80 max-w-full" />
                    )}
                  </>
                ) : undefined
              ) : factItems.length > 0 || (!entity && showMetaSkeleton) ? (
                <>
                  {factItems.length > 0 && (
                    <ul className="bf-detail-facts" aria-label={t("mediaDetailFacts")}>
                      {factItems.map((item) => (
                        <li
                          key={item.key}
                          className={`bf-detail-fact${"className" in item ? ` ${item.className}` : ""}`}
                          data-variant={"variant" in item ? item.variant : undefined}
                        >
                          {"to" in item && item.to ? (
                            <Link to={item.to}>{item.text}</Link>
                          ) : "spoken" in item ? (
                            <>
                              <span aria-hidden="true">{item.text}</span>
                              <span className="sr-only">{item.spoken}</span>
                            </>
                          ) : (
                            item.text
                          )}
                        </li>
                      ))}
                    </ul>
                  )}
                  {!entity && showMetaSkeleton && (
                    <Skeleton aria-hidden className="bf-shimmer h-10 w-80 max-w-full" />
                  )}
                </>
              ) : undefined
            }
            body={
              summary || visibleFields.length > 0 ? (
                <>
                  {summary && <DetailOverview text={summary} id="bf-entity-overview" />}
                  {visibleFields.length > 0 && (
                    <dl className="bf-metadata">
                      {visibleFields.map((field, i) => (
                        <div key={`${field.name}-${i}`} className="contents">
                          <dt>{displayString(field.label, displayLocale)}</dt>
                          <dd>{fieldDisplayValue(field, displayLocale)}</dd>
                        </div>
                      ))}
                    </dl>
                  )}
                </>
              ) : undefined
            }
            actions={detailControls}
          />

          {/* Child containers first, each card counting its items; a kind the
              plugin splits by a field (a release type) heads each run (CORE-2769). */}
          {groups.containers.flatMap((group) => {
            const sections = groupSections(group, displayLocale, emptyCopies);
            return sections.map((section) => {
              const sectionItems = section.items.map((item) =>
                withFallbackPoster(withItemCount(item, itemCount, displayLocale), photo),
              );
              if (!isAudio && usesMasterDetailBrowse(entity, sectionItems)) {
                return (
                  <EntityMasterDetailBrowse
                    key={section.key}
                    entity={entity}
                    items={sectionItems}
                    label={section.title}
                    heading={section.title}
                    headingCount={section.count}
                  />
                );
              }
              return (
                <RelatedGroup
                  key={section.key}
                  title={section.title}
                  count={section.count}
                  items={sectionItems}
                />
              );
            });
          })}

          {mediaRows ? (
            fallback &&
            (fallback.some((item) => item.kind === "media") ? (
              <section className="bf-section flex flex-col gap-3">
                {rowsTitle && (
                  <h2 className="bf-section-title">
                    <span>{rowsTitle}</span>
                  </h2>
                )}
                <ContainerMediaRows
                  items={fallback}
                  containerID={guardContainerID}
                  containerArt={backdrop || photo || undefined}
                  label={
                    rowsTitle ||
                    t("entityDetailChildrenLabel", { title: entity?.title ?? previewTitle })
                  }
                />
              </section>
            ) : (
              <LayoutView
                layout={detailLayout}
                libraryID=""
                entityID={entityId || ""}
                buildSeeAll={buildSeeAll}
                navigationID={`entity:${entityId || ""}`}
              />
            ))
          ) : listsOwnMedia && !entity ? null : detailLayout &&
            listens === false &&
            !rollsOverLayout ? (
            <LayoutView
              layout={detailLayout}
              libraryID=""
              entityID={entityId || ""}
              buildSeeAll={buildSeeAll}
              navigationID={`entity:${entityId || ""}`}
            />
          ) : (
            (needsFallback || listens || rollsOverLayout) &&
            fallback && (
              <>
                {childCount > 0 && (
                  <h2 className="bf-section-title bf-entity-children-count">
                    {itemCount(childCount)}
                  </h2>
                )}
                {!isAlbumHero && entity?.archetype === "container" && fallback.length > 1 && (
                  <EntityChildSearch
                    entityId={entityId}
                    title={entity.title}
                    onResults={handleSearchResults}
                    onPendingChange={setSearchPending}
                  />
                )}
                <div
                  aria-busy={childrenPending || undefined}
                  className={
                    childrenPending ? "opacity-60 transition-opacity" : "transition-opacity"
                  }
                >
                  {!probe.pending &&
                  !(listing.wanted && listing.rows === null) &&
                  !probe.sequenced &&
                  !probe.roles &&
                  !isAudio &&
                  usesMasterDetailBrowse(
                    entity,
                    deferredSearchResults ?? withoutShownCards(fallback, groups.containers),
                  ) ? (
                    <EntityMasterDetailBrowse
                      entity={entity}
                      items={
                        deferredSearchResults ?? withoutShownCards(fallback, groups.containers)
                      }
                      label={t("entityDetailChildrenLabel", {
                        title: entity?.title ?? previewTitle,
                      })}
                    />
                  ) : (
                    <EntityMediaBrowse
                      entity={entity}
                      guardContainerID={guardContainerID}
                      items={
                        deferredSearchResults ?? withoutShownCards(fallback, groups.containers)
                      }
                      listing={listing}
                      probe={probe}
                      label={t("entityDetailChildrenLabel", {
                        title: entity?.title ?? previewTitle,
                      })}
                      tracksSearch={tracksSearchNode}
                      tracksSearchActive={searchResults !== null}
                    />
                  )}
                </div>
              </>
            )
          )}

          {/* An audio container names its people under the title instead. */}
          {people.length === 0 && <CastRow credits={groupCredits(groups.people, displayLocale)} />}

          {/* Similar containers, ranked by shared categories and people (CORE-2512). */}
          {similarItems.length > 0 && (
            <RelatedGroup title={t("mediaDetailRelated")} items={similarItems} />
          )}

          {groups.other.map((group) => (
            <RelatedGroup
              key={`${group.kind}:${group.direction ?? ""}:${group.items[0]?.id ?? ""}`}
              title={groupHeading(group, displayLocale)}
              items={group.items}
            />
          ))}

          {entity &&
            entityId &&
            entityDetailSurfaces.map((s) => (
              <PluginSurfaceRenderer
                key={`${s.pluginID}:${s.surfaceID}:${entityId}`}
                surface={s}
                entityID={entityId}
                showWorkflowLink
              />
            ))}
        </div>
      )}
    </AppShell>
  );
}

/** How many containers deep play-through looks for Media (identify.MaxContainerDepth). */
const MAX_CONTAINER_DEPTH = 8;
/** How many containers play-through reads before it settles for what it found. */
const PLAY_THROUGH_READS = 12;

/**
 * The Media a page plays through its container cards (CORE-3058): a
 * depth-first search through the given containers and their child containers
 * (a rolled-up card can stand several containers above its Media), in turn,
 * for the first with an unfinished item to play, else the first with anything
 * to play again. Visited containers and `from`, the page's own Entity, are
 * skipped. A
 * failed read counts as an empty container; cancellation and authorization
 * failures end the search.
 */
async function playThroughMedia(
  ids: readonly string[],
  from: string,
  signal: AbortSignal,
): Promise<SourceItem[]> {
  // The shallowest depth each container was searched at: a container first
  // met deep down is searched again when a shorter path reaches it.
  const searchedAt = new Map<string, number>([[from, -1]]);
  const searchedBy = (depth: number) =>
    new Set([...searchedAt].filter(([, at]) => at <= depth).map(([id]) => id));
  let reads = 0;
  let replay: SourceItem[] = [];
  const soft = async <T,>(read: Promise<T>, empty: T): Promise<T> => {
    try {
      return await read;
    } catch (err) {
      if (signal.aborted || isAuthRejection(err)) throw err;
      return empty;
    }
  };
  // A container searched again only expands its children, from the detail
  // read already made, so a shorter path costs no reads.
  const details = new Map<string, EntityInfo | null>();
  async function search(id: string, depth: number): Promise<SourceItem[] | null> {
    const at = searchedAt.get(id);
    if ((at !== undefined && at <= depth) || depth >= MAX_CONTAINER_DEPTH) return null;
    let entity = details.get(id);
    if (entity === undefined) {
      if (reads >= PLAY_THROUGH_READS) return null;
      reads++;
      searchedAt.set(id, depth);
      const items = await soft(fetchMediaForEntity(id, signal), []);
      const next = nextUpChild(items);
      if (next && !nextUpFinished(next)) return items;
      if (next && replay.length === 0) replay = items;
      entity = await soft(fetchEntity(id, signal), null);
      details.set(id, entity);
    }
    searchedAt.set(id, depth);
    for (const child of childContainerCandidates(entity?.relatedEntities, searchedBy(depth + 1))) {
      const found = await search(child.id, depth + 1);
      if (found) return found;
    }
    return null;
  }
  for (const id of ids) {
    const found = await search(id, 0);
    if (found) return found;
  }
  return replay;
}

/**
 * The listed items without the container cards a related-container row above
 * already shows, so a container credited both itself and through its Media
 * appears once (CORE-3058).
 */
function withoutShownCards(
  items: SourceItem[],
  groups: readonly { items: readonly SourceItem[] }[],
): SourceItem[] {
  const shown = new Set(groups.flatMap((group) => group.items.map((item) => item.id)));
  return shown.size === 0
    ? items
    : items.filter((item) => item.kind !== "entity" || !shown.has(item.id));
}

/** One related group as a poster grid under its heading. */
function RelatedGroup({
  title,
  count,
  items,
}: {
  title: string;
  /** The run's size, shown beside a heading that splits a kind. */
  count?: number;
  items: readonly SourceItem[];
}) {
  return (
    <section className="bf-section flex flex-col gap-3">
      <h2 className="bf-section-title">
        <span>{title}</span>
        {count !== undefined && <span className="bf-section-count">{count}</span>}
      </h2>
      <ul className="bf-grid bf-related-artwork">
        {items.map((item, index) => (
          <MediaItemCard
            key={`${item.id}-${index}`}
            item={item}
            posInSet={index + 1}
            setSize={items.length}
            nameContainer={false}
          />
        ))}
      </ul>
    </section>
  );
}

import { ArrowLeft, ChevronRight, ImageUp, Play, RotateCcw } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { AssignDialog } from "@/components/assign/AssignDialog";
import { AppShell } from "@/components/chrome/AppShell";
import { DetailHeroLayout } from "@/components/layout";
import { buttonVariants } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { ActionTooltip } from "@/components/ui/tooltip";
import { isAuthRejection } from "@/lib/api";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { local, useDirectory } from "@/lib/circleDirectory";
import { displayString } from "@/lib/display";
import { fetchSourceItems, fetchSubscriptionEntries, fetchSubscriptionFollow } from "@/lib/graphql";
import { fetchPluginSurfaces, isPluginSurfaceAllowedForHost } from "@/lib/graphql/pluginSurfaces";
import type {
  EntityFieldInfo,
  GenericMediaInfo,
  PluginSurfaceDescriptor,
  SourceItem,
  SubscriptionEntry,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { plainText } from "@/lib/plainText";
import { useServerRecoveryEpoch } from "@/lib/serverConnection";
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
import { PersonalControls, usePersonal } from "../actions/SourceActions";
import { AccessRequestControl } from "../components/AccessRequestControl";
import { CastRow } from "../components/CastRow";
import { findCachedSectionItem } from "../components/HydratedSection";
import { MediaBookmarks } from "../components/MediaBookmarks";
import { MediaChapters } from "../components/MediaChapters";
import { MediaDetailMoreMenu } from "../components/MediaDetailMoreMenu";
import { MediaMoreRows } from "../components/MediaMoreRows";
import { MediaRelationRows } from "../components/MediaRelationRows";
import {
  hasTrackChoices,
  MediaTrackPickers,
  shownVersion,
  useMediaTracks,
  versionFileFacts,
} from "../components/MediaTrackPickers";
import { NotAvailable } from "../components/NotAvailable";
import { PluginSurfaceRenderer } from "../components/PluginSurfaceRenderer";
import { PosterGlyph } from "../components/PosterGlyph";
import { PosterPickerDialog } from "../components/PosterPickerDialog";
import { RefreshMetadataButton } from "../components/RefreshMetadataButton";
import { SectionView } from "../components/SectionView";
import { ContainerTracks } from "../components/TrackList";
import { useListingRows } from "../components/useListingRows";
import { useVideoCopies, VideoCopies } from "../components/VideoCopies";
import { ViewerActions } from "../components/ViewerActions";
import { WatchTogetherButton } from "../components/WatchTogetherButton";
import { artworkBucketURL, artworkSlotURL, artworkSrcSet } from "../lib/artwork";
import { artFrameClass, hasSquareArt } from "../lib/cardArt";
import { timeLeftLabel } from "../lib/cardState";
import { useMatchingCard } from "../lib/circleHistory";
import {
  audioPeople,
  type ContainerLink,
  containerCredits,
  sequenceNext,
  useContainerContext,
} from "../lib/containerContext";
import { entryAvailabilityKey } from "../lib/feeds";
import { mediaPath } from "../lib/mediaAddress";
import {
  fetchMedia,
  fetchMediaDetailFields,
  type MediaDetail,
  type MediaTrackVersion,
  mediaDetailCacheKey,
  mediaLinkState,
  readFeedEntryPreview,
  readMediaPreview,
  resumeProgress,
} from "../lib/mediaDetail";
import { castHasDetail, creditsWithJob } from "../lib/people";
import { prewarmPlayback } from "../lib/playback";
import { secondsLeft, sequenceLabel, sequencePosition } from "../lib/relationOrder";
import { streamFacts } from "../lib/streamFacts";
import { containerTrackRows } from "../lib/trackList";
import { useCanonicalMediaAddress, useMediaAddress } from "../lib/useCanonicalMediaAddress";
import {
  type DetailScore,
  detailCreditRows,
  detailFacts,
  fieldDisplayValue,
  formatScore,
  runtimeParts,
  viewerFacingFields,
} from "../lib/viewerFields";
import {
  navTitleState,
  newStartID,
  type PlayerNavState,
  readPlayerNavState,
  type StartTracks,
} from "../lib/watchQueue";
import { usePlayerHost } from "../player/PlayerHost";
import { preloadPlayer } from "../player/preload";
import { PlayOnButton } from "../remote/PlayOnButton";
import { castCrewPath } from "./CastCrewPage";
import "./media-detail.css";

const POSTER_BUCKETS = ["w320", "w640"] as const;
const POSTER_SIZES = "(max-width: 640px) 120px, 240px";
/** A wide still (an ordered item's thumb) fills more of the lockup (CORE-2469). */
const STILL_SIZES = "(max-width: 640px) 320px, 400px";
const BACKDROP_BUCKETS = ["w640", "w1280"] as const;
const TITLE_ID = "bf-media-detail-title";
/** An overview longer than this is clamped with a More toggle. */
const OVERVIEW_CLAMP_CHARS = 240;

type Status = "loading" | "ready" | "missing" | "failed";

/** People shown in the detail page's People row before "See all" (CORE-2503). */
const CAST_PREVIEW_MAX = 20;
/** The credit jobs named on the detail page's director and writer lines (CORE-2503). */
const DIRECTOR_JOBS = ["Director"];
const WRITER_JOBS = ["Writer", "Screenplay"];

// One Media item (/media/:mediaId, CORE-1144, CORE-1785). Generic by
// invariant #1: an artwork-led lockup of the item's title, facts and one
// filled Play/Resume, then the fields a viewer reads under the plugin's own
// labels. Bookkeeping fields (undeclared positions, the class discriminant,
// flag markers) stay in Manage. Container credits link up to the parent
// Entity, and the next item in the container's order is one step away.
//
// media(id) carries artwork slots but no playback position, so progress comes
// only from the card that opened the page (identity-bound navigation state, or
// the same item already hydrated into a section for this identity).
//
// Instant paint: a detail already loaded for this identity renders from the
// viewer cache and revalidates behind it. "Unknown media" (missing or hidden,
// no oracle) ends on the leak-safe NotAvailable surface; any other failure
// with nothing to show offers a retry.
export function MediaDetailPage({
  shared,
}: {
  shared?: {
    card: SourceItem;
    nativeCard?: SourceItem;
    audioSiblings?: ReactNode;
    /** No local media address is valid for a projection from another owner. */
    external?: { artwork: ReactNode; byline: ReactNode; rows: ReactNode };
    actions: (
      version: MediaTrackVersion | undefined,
      playLocal: () => void,
      picks: StartTracks | null,
    ) => ReactNode;
    /** An explicit null keeps markers readable on browse-only shares. */
    playAt?: ((seconds: number) => void) | null;
    back: () => void;
  };
} = {}) {
  // A readable address (CORE-2329) or a bare ID: the token names the item.
  const address = useMediaAddress({ cachedDetail: true });
  const {
    id: addressID,
    confirmed,
    pendingID,
  } = shared
    ? { id: shared.external ? "" : shared.card.id, confirmed: false, pendingID: undefined }
    : address;
  const mediaId = addressID ?? "";
  const location = useLocation();
  const navigate = useNavigate();
  const host = usePlayerHost();
  const identity = useViewerIdentity();
  const t = useT();
  const locale = useDisplayLocale();
  const cacheKey = mediaDetailCacheKey(mediaId);
  const [detail, setDetail] = useState<MediaDetail | null>(
    () => readViewerCache<MediaDetail>(identity, cacheKey) ?? null,
  );
  const [detailStatus, setStatus] = useState<Status>(detail ? "ready" : "loading");
  const status = shared?.external
    ? "ready"
    : addressID === null
      ? "loading"
      : addressID === ""
        ? "missing"
        : detailStatus;
  const [attempt, setAttempt] = useState(0);
  const [entityDetailSurfaces, setEntityDetailSurfaces] = useState<PluginSurfaceDescriptor[]>([]);
  const recoveryEpoch = useServerRecoveryEpoch();
  const seenRecoveryEpochRef = useRef(recoveryEpoch);

  const isExternalShared = Boolean(shared?.external);
  useEffect(() => {
    if (isExternalShared) {
      setEntityDetailSurfaces([]);
      return;
    }
    let alive = true;
    const appStore = isBeamfallAppStoreHost();
    void fetchPluginSurfaces("entity-detail", locale)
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
  }, [locale, isExternalShared]);

  useEffect(() => {
    if (seenRecoveryEpochRef.current === recoveryEpoch) return;
    seenRecoveryEpochRef.current = recoveryEpoch;
    if (status === "failed") setAttempt((n) => n + 1);
  }, [recoveryEpoch, status]);

  const previewID = pendingID ?? mediaId;
  const preview = readMediaPreview(location.state, identity, previewID);
  const feedPreview = readFeedEntryPreview(location.state, identity, previewID);
  const card: SourceItem | undefined =
    shared?.card ?? preview?.item ?? findCachedSectionItem(identity, previewID);

  // `attempt` is a dependency so that Try again re-runs the request.
  useEffect(() => {
    if (!mediaId) return;
    let alive = true;
    const controller = new AbortController();
    const cached = readViewerCache<MediaDetail>(identity, cacheKey);
    setDetail(cached ?? null);
    setStatus(cached ? "ready" : "loading");
    // The fields are secondary: their failure keeps whatever was cached.
    const fields = fetchMediaDetailFields(mediaId, controller.signal).catch(
      (): EntityFieldInfo[] | null => null,
    );
    fetchMedia(mediaId, controller.signal)
      .then(async (media) => {
        if (!alive) return;
        if (!media) {
          deleteViewerCache(identity, cacheKey);
          setDetail(null);
          setStatus("missing");
          return;
        }
        const next = { media, fields: (await fields) ?? cached?.fields ?? [] };
        if (!alive) return;
        writeViewerCache(identity, cacheKey, next);
        setDetail(next);
        setStatus("ready");
      })
      .catch((err: unknown) => {
        if (!alive) return;
        if (isAuthRejection(err)) {
          clearViewerCache();
          setDetail(null);
          setStatus("missing");
          return;
        }
        // A failed revalidation keeps the detail already shown for this identity.
        if (!cached) setStatus("failed");
      });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [identity, mediaId, cacheKey, attempt]);

  // Between a route change and the effect, state still holds the previous item.
  const current = !shared?.external && detail?.media.id === mediaId ? detail : null;
  const media = current?.media;
  // Only a confirmed, unlocked local content ID can read the viewer's
  // earlier guest record. Provisional IDs stay scoped to their source.
  const { members } = useDirectory();
  const home =
    media && !media.locked && /^media-sha256-[a-f0-9]{16,64}$/.test(media.id)
      ? members.find((m) => m.source === local && m.id === media.libraryID)
      : undefined;
  const copy =
    home && media && (media.mediaClass === "audio" || media.mediaClass === "video")
      ? {
          source: local,
          libraryTitle: home.title,
          item: {
            id: media.id,
            title: media.title,
            libraryID: home.id,
            mediaClass: media.mediaClass,
          },
        }
      : undefined;
  const personal = usePersonal(home?.pluginID, copy ? [copy] : undefined);
  const guest = copy && personal?.get(copy);
  const lookup = useMatchingCard(!shared && guest?.engagement ? copy : undefined);
  const nativeCard = shared?.nativeCard ?? lookup.card;
  const guestProgress =
    nativeCard && !nativeCard.engagement && guest?.engagement && !guest.watched
      ? resumeProgress({ ...nativeCard, engagement: guest.engagement })
      : null;
  const copies = useVideoCopies(shared ? undefined : (media ?? undefined));
  useCanonicalMediaAddress("media", media ?? null, confirmed);

  // Trigger 1: speculatively warm file metadata immediately on mount for
  // playable non-locked media, and warm transcode after a 1500ms dwell timer.
  const canPrewarmOnMount = !!mediaId && !!media && !media.locked && media.mediaClass !== "image";
  useEffect(() => {
    if (!canPrewarmOnMount) return;
    prewarmPlayback(mediaId, "metadata");
    const timer = window.setTimeout(() => {
      prewarmPlayback(mediaId, "transcode");
    }, 1500);
    return () => window.clearTimeout(timer);
  }, [canPrewarmOnMount, mediaId]);

  const playPrewarmTimerRef = useRef<number | null>(null);
  useEffect(
    () => () => {
      if (playPrewarmTimerRef.current !== null) {
        window.clearTimeout(playPrewarmTimerRef.current);
        playPrewarmTimerRef.current = null;
      }
    },
    [],
  );
  const schedulePlayPrewarm = useCallback(() => {
    const mediaClass = media?.mediaClass ?? card?.mediaClass;
    const isLocked = media ? media.locked === true : card?.locked === true;
    if (!mediaId || isLocked || mediaClass === "image") return;
    if (playPrewarmTimerRef.current !== null) {
      window.clearTimeout(playPrewarmTimerRef.current);
    }
    playPrewarmTimerRef.current = window.setTimeout(() => {
      playPrewarmTimerRef.current = null;
      prewarmPlayback(mediaId, "transcode");
    }, 150);
  }, [mediaId, media, card]);
  const context = useContainerContext(media, mediaId);
  const feedSubscriptionID =
    feedPreview?.subscriptionID ||
    (context.entity?.audioForm === "feed"
      ? (context.entity.subscriptionID ?? "")
      : (context.entity?.subscriptionID ?? ""));
  const [loadedFeedEntry, setLoadedFeedEntry] = useState<{
    mediaID: string;
    entry: SubscriptionEntry;
  } | null>(null);
  const [loadedFeedShowTitle, setLoadedFeedShowTitle] = useState<{
    subscriptionID: string;
    title: string;
  } | null>(null);

  useEffect(() => {
    if (!feedSubscriptionID || !mediaId) return;
    let alive = true;
    if (!feedPreview) {
      Promise.resolve(fetchSubscriptionEntries?.(feedSubscriptionID))
        .then((items) => {
          if (!alive || !Array.isArray(items)) return;
          const found = items.find((item) => item.mediaID === mediaId);
          if (found) setLoadedFeedEntry({ mediaID: mediaId, entry: found });
        })
        .catch(() => {});
    }
    if (!feedPreview?.showTitle && context.parents.length === 0) {
      Promise.resolve(fetchSubscriptionFollow?.(feedSubscriptionID))
        .then((info) => {
          if (alive && info?.title) {
            setLoadedFeedShowTitle({ subscriptionID: feedSubscriptionID, title: info.title });
          }
        })
        .catch(() => {});
    }
    return () => {
      alive = false;
    };
  }, [feedSubscriptionID, mediaId, feedPreview, context.parents.length]);
  // The rows that decide whether the container's items list as numbered rows.
  const siblingRows = useListingRows(context.entity, context.items);
  // Audio names its people under the title, unless a credit carries a headshot
  // or a part (an audio drama's cast): then the cast row shows them instead, so
  // no one is named twice.
  const castRow = !!media && (media.mediaClass !== "audio" || castHasDetail(media.credits));
  const people = castRow ? [] : audioPeople(media);
  const crewLines = [
    {
      key: "directors",
      label: "mediaDetailDirectors" as const,
      people: creditsWithJob(media?.credits, DIRECTOR_JOBS),
    },
    {
      key: "writers",
      label: "mediaDetailWriters" as const,
      people: creditsWithJob(media?.credits, WRITER_JOBS),
    },
  ].filter((line) => line.people.length > 0);
  // Version, audio and subtitle picks made here before playback (CORE-2442), for one Media.
  const [trackPicks, setTrackPicks] = useState<StartTracks | null>(null);
  // Read alongside the item, once, for the pickers, the facts row's stream
  // badges (CORE-2469) and Details (CORE-2509).
  // A subtitle downloaded from the More menu (CORE-1690) re-reads the tracks only;
  // both counters only grow, so either bump changes the key.
  const [tracksRefresh, setTracksRefresh] = useState(0);
  const versions = useMediaTracks(mediaId, attempt + tracksRefresh);
  const { session, isManager } = useSession();
  const profileID = session?.profileID;
  // The same edit gate as the metadata editor: a manager device on an adult
  // Profile (CORE-2905, CORE-2933).
  const canEditArtwork = isManager && session?.profile === "adult";

  function goBack() {
    if (shared) return shared.back();
    withViewTransition(
      () => {
        // "default" is the entry the app was loaded on: nothing in-app to return to.
        if (location.key !== "default") navigate(-1);
        else navigate("/");
      },
      { direction: "backward" },
    );
  }

  const title = media?.title || card?.title || "";

  // A book in a relation-sequenced series (CORE-3014): the next one is offered,
  // never queued, so finishing it never starts another (ADR-0055 §2.4).
  const series = sequencePosition(media);
  // The Profile's watched state as the item actions read and change it, so
  // Mark played offers Next in series at once (and a direct link knows it).
  const [watched, setWatched] = useState<{ id: string; watched: boolean } | null>(null);
  const onWatched = useCallback(
    (value: boolean) => setWatched({ id: mediaId, watched: value }),
    [mediaId],
  );
  const engagementEpoch = useEngagementEpoch();
  const [standaloneItem, setStandaloneItem] = useState<SourceItem | null>(null);

  const hasCardProgress = Boolean(resumeProgress(card) || card?.engagement?.completed);
  const hasContextProgress = Boolean(resumeProgress(context.current));
  const standaloneAudio =
    media?.id === mediaId && media.mediaClass === "audio" && containerCredits(media).length === 0;
  const markedWatched = watched?.id === mediaId && watched.watched === true;

  useEffect(() => {
    setStandaloneItem(null);
    if (!mediaId || !standaloneAudio || hasCardProgress || hasContextProgress || markedWatched) {
      return;
    }
    let alive = true;
    const controller = new AbortController();
    const PAGE_SIZE = 200;
    const MAX_RESUME_SCAN = 2000;
    (async () => {
      for (let offset = 0; offset < MAX_RESUME_SCAN && alive; offset += PAGE_SIZE) {
        const items = await fetchSourceItems(
          {
            kind: "resume-progress",
            value: "in-progress",
            libraryID: media?.libraryID ?? "",
            entityKind: "",
            entityID: "",
            fieldFilters: null,
            entityFilter: null,
            limit: PAGE_SIZE,
            offset,
          },
          controller.signal,
        );
        if (!alive || !Array.isArray(items)) return;
        const found = items.find((item) => item.id === mediaId);
        if (found) {
          setStandaloneItem(found);
          return;
        }
        if (items.length < PAGE_SIZE) return;
      }
    })().catch(() => {});
    return () => {
      alive = false;
      controller.abort();
    };
  }, [
    mediaId,
    standaloneAudio,
    media?.libraryID,
    hasCardProgress,
    hasContextProgress,
    markedWatched,
    attempt,
    engagementEpoch,
  ]);

  function watch(fromStart: boolean) {
    // Forward the queue the opening card carried (CORE-1143), still bound to
    // the viewer identity it was listed for. An item whose plugin declares it
    // plays alone (CORE-3147) or a sequenced book plays alone, and so does any
    // item whose detail has not loaded yet, since it decides whether it is
    // one; the one-item queue also ends an earlier Play all.
    const alone = !media || !!media.playsAlone || !!series;
    const { queue, catalogKey, explicitQueue, queueScope, allowSkipped } = alone
      ? {
          queue: [{ id: previewID, title }],
          catalogKey: undefined,
          explicitQueue: undefined,
          queueScope: undefined,
          allowSkipped: undefined,
        }
      : readPlayerNavState(location.state, identity);
    // When opened directly (or with a single-item queue) on an item belonging to
    // a multi-item container such as an album, queue the full container so
    // playback continues through the album, and allow playing the chosen track
    // even if it is marked Always skip.
    const albumQueue =
      !alone &&
      (!queue || queue.length <= 1) &&
      context.items.length > 1 &&
      context.items.some((item) => item.id === mediaId)
        ? context.items.map((item) => ({
            id: item.id,
            title: item.title,
            ...(item.mediaClass ? { mediaClass: item.mediaClass } : {}),
          }))
        : undefined;
    const effectiveQueue = albumQueue ?? queue;
    // Every Play or Start over is its own start, so pressing one while the
    // mini player already plays this Media starts it again with these picks.
    const state: PlayerNavState = { ...navTitleState(identity, title), startID: newStartID() };
    if (identity && effectiveQueue) {
      state.queue = effectiveQueue;
      state.queueIdentity = identity;
      if (catalogKey) state.catalogKey = catalogKey;
      if (explicitQueue) state.explicitQueue = true;
      if (queueScope) state.queueScope = queueScope;
    }
    if ((identity && albumQueue) || allowSkipped) {
      state.allowSkipped = true;
    }
    if (
      trackPicks?.mediaID === mediaId &&
      (trackPicks.versionID !== undefined ||
        trackPicks.audioIndex !== undefined ||
        trackPicks.captionID !== undefined)
    ) {
      state.tracks = trackPicks;
    }
    // ?t=0 is the player's "from the beginning" (it also skips pre-play).
    const suffix = fromStart
      ? "?t=0"
      : guestProgress && !finished && progress?.positionSeconds === guestProgress.positionSeconds
        ? "?t=" + guestProgress.positionSeconds
        : "";
    const mediaClass = media?.mediaClass ?? card?.mediaClass;
    if (mediaClass === "image") {
      // A still has nothing to play: Play opens it in the image viewer.
      navigate(mediaPath("view", previewID), { state });
      return;
    }
    if (mediaClass === "audio" && host?.playDocked) {
      host.playDocked({
        mediaId: previewID,
        state,
        search: suffix,
        titleSelectionEpoch: Date.now(),
      });
      return;
    }
    navigate(`${mediaPath("watch", previewID)}${suffix}`, { state });
  }

  const back = (
    <button type="button" className="bf-detail-back" onClick={goBack}>
      <ArrowLeft aria-hidden />
      {t("back")}
    </button>
  );

  const retry = (
    <div className="bf-detail-error" role="alert">
      <p className="bf-detail-summary">{t("mediaDetailLoadFailed")}</p>
      <button type="button" className="bf-detail-back" onClick={() => setAttempt((n) => n + 1)}>
        {t("tryAgain")}
      </button>
    </div>
  );

  const showInitialSkeleton = useDelayedLoading(!title && status !== "failed");

  if (status === "missing") {
    return (
      <AppShell actions={<ViewerActions />}>
        <div className="bf-detail">
          {back}
          <NotAvailable />
        </div>
      </AppShell>
    );
  }

  if (!title) {
    return (
      <AppShell actions={<ViewerActions />}>
        {status === "failed" ? (
          <div className="bf-detail">
            {back}
            {retry}
          </div>
        ) : (
          // Back sits where the loaded stage puts it, so it does not move when the item paints.
          <div className="bf-detail bf-media-detail">
            {showInitialSkeleton ? (
              <DetailSkeleton label={t("loading")} back={back} square={hasSquareArt(card)} />
            ) : (
              <div className="bf-detail-stage" data-backdrop="">
                {back}
              </div>
            )}
          </div>
        )}
      </AppShell>
    );
  }

  const art = { ...(card ?? {}), artworkSlots: { ...card?.artworkSlots, ...media?.artworkSlots } };
  // A book's place in its series outranks its Part's index in its own grouping.
  const ordered = series ? null : orderedPosition(media, context.container, locale, t);
  // An ordered item's own still frames it better than the poster it shares
  // with its whole grouping (CORE-2469).
  const still = ordered ? artworkSlotURL(art as SourceItem, "thumb") : "";
  const poster =
    still ||
    artworkSlotURL(art as SourceItem, "poster") ||
    artworkSlotURL(art as SourceItem, "thumb");
  const heading = (ordered && displayString(media?.headline, locale)) || title;
  const backdrop = artworkSlotURL(art as SourceItem, "backdrop");
  // The opening card's progress, else the container listing's, else the
  // standalone audio resume lookup (CORE-3148), unless finished.
  const mediaClass = media?.mediaClass ?? card?.mediaClass;
  const isAudio = mediaClass === "audio";
  const showMarkers = media && (isAudio || mediaClass === "video");
  const finished =
    watched?.id === mediaId
      ? watched.watched
      : (context.current?.engagement?.completed ?? card?.engagement?.completed) === true;
  const progress =
    resumeProgress(nativeCard) ??
    (nativeCard?.engagement
      ? null
      : (resumeProgress(card) ??
        (card?.engagement?.completed ? null : resumeProgress(context.current)) ??
        (finished ? null : (resumeProgress(standaloneItem) ?? guestProgress))));
  // The fresh media(id) read decides lock state; a browse card's flag only
  // stands in until it arrives (CORE-3790). A managed Profile never plays a
  // locked item, nor starts any other action that would play it.
  const locked = media ? media.locked === true : card?.locked === true;
  const askOnly = locked && session?.profile === "managed";
  const summary = plainText(media?.summary || card?.summary || "");
  const allFields = current?.fields ?? [];
  // The probed length first (CORE-2314); a card's engagement duration is what
  // a player last reported and may be short of the real one.
  const facts = detailFacts(
    media,
    allFields,
    media?.durationSeconds ||
      card?.engagement?.durationSeconds ||
      context.current?.engagement?.durationSeconds ||
      standaloneItem?.engagement?.durationSeconds,
  );
  const fields = viewerFacingFields(allFields, {
    title: media?.title || card?.title,
    year: facts.year,
    runtimeSeconds: facts.runtimeSeconds,
    dateField: facts.date?.name,
  });
  // One quiet meta line (CORE-2930): text facts, then the shown Version's
  // stream badges, each once.
  const activeFeedEntry =
    feedPreview ?? (loadedFeedEntry?.mediaID === mediaId ? loadedFeedEntry.entry : null);
  const feedAvailabilityKey = activeFeedEntry
    ? entryAvailabilityKey(activeFeedEntry as SubscriptionEntry)
    : context.entity?.audioForm === "feed" && versions !== null
      ? versions.length > 0
        ? "feedsDownloaded"
        : "feedsNotDownloaded"
      : null;
  const metaItems: FactItem[] = [
    {
      key: "year",
      text: facts.date
        ? fieldDisplayValue(facts.date, locale)
        : facts.year
          ? String(facts.year)
          : "",
    },
    { key: "runtime", text: facts.runtimeSeconds ? formatRuntime(facts.runtimeSeconds, t) : "" },
    { key: "rating", text: facts.rating ?? "", variant: "rating" as const },
    ...scoreFact(facts.score, locale, t),
    ...(feedAvailabilityKey ? [{ key: "availability", text: t(feedAvailabilityKey) }] : []),
  ].filter((item) => item.text !== "");
  const version = shownVersion(versions, trackPicks, profileID, mediaId);
  const showTrackPickers = !!media && hasTrackChoices(versions, trackPicks, profileID, mediaId);
  const streamBadges =
    shared || copies
      ? []
      : streamFacts(version, {
          mono: t("trackChannelsMono"),
          stereo: t("trackChannelsStereo"),
          channels: (count) => t("trackChannelsCount", { count }),
        });
  const categories = facts.categories.filter((group) => group.shown.length > 0);
  const creditRows = media ? detailCreditRows(media.credits) : [];
  // CORE-4726: the local file may not belong to any of the displayed sources.
  const fileFacts = media && !shared && !copies ? versionFileFacts(version, t, locale) : [];
  const hasDetails = creditRows.length > 0 || fields.length > 0 || fileFacts.length > 0;
  // Until the item arrives, the stage keeps the space its backdrop, facts
  // and overview will take, so they do not push the page down (CORE-2509).
  const reserving = !media && status === "loading";
  const progressText = progress ? t("mediaDetailProgress", { percent: progress.percent }) : "";
  // A sequenced book offers the next one only once it is finished.
  const next = series ? (finished ? sequenceNext(series, context) : null) : context.next;
  // The grouping is linked above; the nearest container is in the position line.
  const positioned = ordered?.container.id ?? series?.id;
  const parents = positioned
    ? context.parents.filter((parent) => parent.id !== positioned)
    : context.parents;
  const feedShowTitle =
    feedPreview?.showTitle ||
    (loadedFeedShowTitle?.subscriptionID === feedSubscriptionID ? loadedFeedShowTitle.title : "") ||
    "";
  const feedShowPath =
    feedPreview?.showPath ||
    (feedSubscriptionID && media?.libraryID
      ? `/n/library-${encodeURIComponent(media.libraryID)}/feeds/${encodeURIComponent(feedSubscriptionID)}`
      : feedSubscriptionID
        ? `/feeds/${encodeURIComponent(feedSubscriptionID)}`
        : "");
  const feedShowLink =
    parents.length === 0 && !ordered && !series && feedShowTitle && feedShowPath
      ? { title: feedShowTitle, to: feedShowPath }
      : null;
  // The nearest container's other items, in its order (CORE-2469).
  const moreIn = context.items.filter((item) => item.id !== mediaId);
  // A container the Entity page lists as numbered rows is listed the same way
  // here, this item's row marked (CORE-3065); others keep the poster row.
  // While the rows that decide it load, neither shows.
  const siblingTracks = containerTrackRows(context.entity, context.items, siblingRows.rows);
  const siblingsPending = siblingRows.wanted && siblingRows.rows === null;

  const meta = metaItems.length > 0 || streamBadges.length > 0;

  const article = (
    <article className="bf-detail bf-media-detail" aria-labelledby={TITLE_ID}>
      <DetailHeroLayout
        as="section"
        backdrop={backdrop ? <DetailBackdrop key={backdrop} url={backdrop} /> : undefined}
        hasBackdrop={Boolean(backdrop || reserving)}
        back={back}
        wideArtwork={Boolean(still)}
        artwork={
          shared?.external?.artwork ?? (
            <DetailPoster
              url={poster}
              mediaClass={media?.mediaClass ?? card?.mediaClass}
              placeholderIcon={card?.placeholderIcon ?? media?.placeholderIcon}
              wide={Boolean(still)}
              edit={
                canEditArtwork && !still && mediaId
                  ? { mediaID: mediaId, title, onChanged: () => setAttempt((n) => n + 1) }
                  : undefined
              }
            />
          )
        }
        eyebrow={
          <>
            {shared?.external?.byline}
            {parents.length > 0 && (
              <nav className="bf-detail-parents" aria-label={t("mediaDetailPartOf")}>
                <ol>
                  {parents.map((parent) => (
                    <li key={parent.id}>
                      <Link to={`/entity/${encodeURIComponent(parent.id)}`}>{parent.title}</Link>
                    </li>
                  ))}
                </ol>
              </nav>
            )}
            {feedShowLink && (
              <nav className="bf-detail-parents" aria-label={t("mediaDetailPartOf")}>
                <ol>
                  <li>
                    <Link to={feedShowLink.to}>{feedShowLink.title}</Link>
                  </li>
                </ol>
              </nav>
            )}
            {ordered && (
              <p className="bf-detail-position">
                <Link to={`/entity/${encodeURIComponent(ordered.container.id)}`}>
                  {ordered.containerText}
                </Link>
                {ordered.itemText && <span>{` · ${ordered.itemText}`}</span>}
              </p>
            )}
            {series && (
              <p className="bf-detail-position">
                <Link to={`/entity/${encodeURIComponent(series.id)}`} dir="auto">
                  {series.title}
                </Link>
                <span>{` · ${t("mediaDetailSequenceNumber", {
                  number: sequenceLabel(series.sequence, locale),
                })}`}</span>
              </p>
            )}
          </>
        }
        title={heading}
        titleId={TITLE_ID}
        subtitle={
          people.length > 0 ? (
            <p className="bf-detail-people">
              {people.map((person, index) => (
                <span key={person.id}>
                  {index > 0 && ", "}
                  <Link to={`/entity/${encodeURIComponent(person.id)}`} dir="auto">
                    {person.title}
                  </Link>
                </span>
              ))}
            </p>
          ) : undefined
        }
        meta={
          <>
            {reserving && !meta && <FactsPlaceholder />}
            {meta && (
              <ul className="bf-detail-meta" aria-label={t("mediaDetailFacts")}>
                {metaItems.map((item) => (
                  <li key={item.key} data-variant={item.variant}>
                    {item.spoken ? (
                      <>
                        <span aria-hidden="true">{item.text}</span>
                        <span className="sr-only">{item.spoken}</span>
                      </>
                    ) : (
                      item.text
                    )}
                  </li>
                ))}
                {streamBadges.map((badge) => (
                  <li key={badge.key} data-variant="stream">
                    {badge.text}
                  </li>
                ))}
              </ul>
            )}
            {categories.length > 0 && (
              <p className="bf-detail-categories">
                {categories.map((group, groupIndex) => (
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
          </>
        }
        body={
          <>
            {summary && <DetailOverview key={summary} text={summary} />}
            {reserving && !summary && <OverviewPlaceholder />}
            {crewLines.length > 0 && (
              <dl className="bf-detail-crew">
                {crewLines.map((line) => (
                  <div key={line.key}>
                    <dt>{t(line.label, { count: line.people.length })}</dt>
                    <dd>
                      {line.people.map((person, index) => (
                        <span key={person.entityID}>
                          {index > 0 && ", "}
                          <Link to={`/entity/${encodeURIComponent(person.entityID)}`}>
                            {person.title}
                          </Link>
                        </span>
                      ))}
                    </dd>
                  </div>
                ))}
              </dl>
            )}
          </>
        }
        actions={
          <div className="bf-detail-controls">
            <div className="bf-detail-actions">
              {askOnly ? (
                <AccessRequestControl
                  mediaID={mediaId}
                  request={media?.accessRequest}
                  onSettled={() => setAttempt((n) => n + 1)}
                />
              ) : shared ? (
                shared.actions(version, () => watch(false), trackPicks)
              ) : copies ? (
                <VideoCopies
                  items={copies}
                  current={mediaId}
                  version={version}
                  onPlay={(id) => {
                    if (id === mediaId) watch(false);
                    else
                      navigate(mediaPath("watch", id), {
                        state: { ...navTitleState(identity, title), startID: newStartID() },
                      });
                  }}
                />
              ) : (
                <>
                  {/* The one accent-filled action on the page; Resume carries
                    the progress along its bottom edge (CORE-2930). */}
                  <span className="bf-detail-resume" data-progress={progress ? "" : undefined}>
                    <button
                      type="button"
                      className={`${buttonVariants({ size: "lg" })} bf-detail-play`}
                      aria-label={t(progress ? "mediaDetailResumeLabel" : "mediaDetailPlayLabel", {
                        title,
                      })}
                      onClick={() => watch(false)}
                      onPointerEnter={preloadPlayer}
                      onMouseEnter={schedulePlayPrewarm}
                      onFocus={() => {
                        preloadPlayer();
                        schedulePlayPrewarm();
                      }}
                    >
                      <Play aria-hidden />
                      {progress
                        ? isAudio
                          ? t("mediaDetailResumeLeft", {
                              left: timeLeftLabel(secondsLeft(progress), t),
                            })
                          : t("mediaDetailResume")
                        : t("play")}
                    </button>
                    {progress && (
                      <span
                        className="bf-detail-progress-track"
                        role="progressbar"
                        aria-label={progressText}
                        aria-valuemin={0}
                        aria-valuemax={100}
                        aria-valuenow={progress.percent}
                        aria-valuetext={progressText}
                      >
                        <span
                          className="bf-detail-progress-fill"
                          style={{ width: `${progress.percent}%` }}
                        />
                      </span>
                    )}
                  </span>
                </>
              )}
              {progress && !askOnly && !shared && (
                <ActionTooltip label={t("mediaDetailStartOver")}>
                  <button
                    type="button"
                    className={buttonVariants({ variant: "ghost", size: "icon-sm" })}
                    aria-label={t("mediaDetailStartOverLabel", { title })}
                    title={t("mediaDetailStartOver")}
                    onClick={() => watch(true)}
                  >
                    <RotateCcw aria-hidden />
                  </button>
                </ActionTooltip>
              )}
              {next && !askOnly && (
                <Link
                  to={mediaPath("media", next.id)}
                  state={mediaLinkState(next, identity)}
                  className={`${buttonVariants({ variant: "ghost", size: "lg" })} bf-detail-secondary`}
                  aria-label={t(series ? "mediaDetailNextInSeriesLabel" : "mediaDetailNextLabel", {
                    title: next.title,
                  })}
                >
                  {t(series ? "mediaDetailNextInSeries" : "mediaDetailNext")}
                  <ChevronRight aria-hidden />
                </Link>
              )}
              {mediaId && !askOnly && (
                <WatchTogetherButton
                  mediaID={mediaId}
                  title={title}
                  positionSeconds={progress?.positionSeconds}
                  iconOnly
                />
              )}
              {mediaId && !askOnly && (
                <PlayOnButton
                  mediaID={mediaId}
                  title={title}
                  positionSeconds={progress?.positionSeconds}
                  iconOnly
                />
              )}
              {mediaId && (
                <MediaDetailMoreMenu
                  mediaID={mediaId}
                  title={title}
                  artwork={{
                    poster: artworkSlotURL(art as SourceItem, "poster"),
                    backdrop,
                    thumb: artworkSlotURL(art as SourceItem, "thumb"),
                  }}
                  onSubtitleAdded={() => setTracksRefresh((n) => n + 1)}
                  onEdited={() => setAttempt((n) => n + 1)}
                />
              )}
            </div>
            {copy &&
              personal &&
              guest &&
              Object.keys(guest).some((key) => key !== "engagement") &&
              !askOnly && (
                <details>
                  <summary>{t("circleSharedLibraries")}</summary>
                  <PersonalControls key={copy.item.id} store={personal} copy={copy} />
                </details>
              )}
            {(mediaId || showTrackPickers || (canEditArtwork && media)) && (
              <div className="bf-detail-secondary-row flex flex-wrap items-center gap-2">
                {/* The Profile's own state for this item (CORE-2436), keyed so a
                      route change to another item starts from that item's state. */}
                {mediaId && (
                  <ItemActions
                    key={mediaId}
                    target={{ mediaID: mediaId }}
                    isAudio={(media?.mediaClass ?? card?.mediaClass) === "audio"}
                    className="bf-detail-item-actions"
                    favorite={!!media}
                    favorited={media?.favorited}
                    onWatched={onWatched}
                  />
                )}
                {mediaId && showTrackPickers && (
                  <span aria-hidden className="mx-1 h-4 w-px bg-border/50" />
                )}
                {media && (
                  <MediaTrackPickers
                    mediaID={mediaId}
                    versions={versions}
                    picks={trackPicks}
                    onPick={setTrackPicks}
                  />
                )}
                {(mediaId || showTrackPickers) && canEditArtwork && media && (
                  <span aria-hidden className="mx-1 h-4 w-px bg-border/50" />
                )}
                {canEditArtwork && media && (
                  <div className="flex flex-wrap items-center gap-1">
                    <AssignDialog
                      key={mediaId}
                      selection={[{ mediaID: mediaId, title, year: media.year }]}
                      iconOnly
                      onChanged={() => setAttempt((n) => n + 1)}
                    />
                    <RefreshMetadataButton
                      key={`refresh-${mediaId}`}
                      mediaID={mediaId}
                      iconOnly
                      onRefreshed={() => setAttempt((n) => n + 1)}
                    />
                  </div>
                )}
              </div>
            )}
          </div>
        }
        footer={status === "failed" && !media ? retry : undefined}
      />

      {media && castRow && (
        <CastRow
          credits={media.credits}
          preview={{ max: CAST_PREVIEW_MAX, to: castCrewPath(mediaId) }}
        />
      )}

      {/* Details renders with the item, before the rows that load on their
            own, so their arrival does not move it (CORE-2509). */}
      {hasDetails && (
        <section className="bf-section flex flex-col gap-3" aria-labelledby="bf-media-fields">
          <h2 id="bf-media-fields" className="bf-section-title">
            <span>{t("mediaDetailDetails")}</span>
          </h2>
          <dl className="bf-metadata">
            {creditRows.map((row) => (
              <div key={row.key} className="contents">
                <dt>{displayString(row.label, locale)}</dt>
                <dd className="bf-detail-credits">
                  {row.credits.map((credit, index) => (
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
                </dd>
              </div>
            ))}
            {fields.map((field, i) => (
              <div key={`${field.name}-${i}`} className="contents">
                <dt>{displayString(field.label, locale)}</dt>
                <dd>{fieldDisplayValue(field, locale)}</dd>
              </div>
            ))}
            {fileFacts.map((fact) => (
              <div key={`file:${fact.key}`} className="contents">
                <dt>{fact.label}</dt>
                <dd>{fact.value}</dd>
              </div>
            ))}
          </dl>
        </section>
      )}

      {showMarkers && (
        <MediaChapters
          mediaID={mediaId}
          positionSeconds={progress?.positionSeconds}
          playable={!askOnly && shared?.playAt !== null}
          onPlayAt={shared?.playAt ?? undefined}
        />
      )}

      {showMarkers && (
        <MediaBookmarks
          mediaID={mediaId}
          playable={!askOnly && shared?.playAt !== null}
          onPlayAt={shared?.playAt ?? undefined}
        />
      )}

      {media && <MediaRelationRows mediaID={mediaId} />}

      {shared?.audioSiblings}
      {shared?.audioSiblings === undefined &&
        context.container &&
        siblingTracks &&
        siblingTracks.length > 0 && (
          <ContainerTracks
            tracks={siblingTracks}
            currentID={mediaId}
            sequenced={Boolean(series) || Boolean(media?.playsAlone)}
            title={
              <Link to={`/entity/${encodeURIComponent(context.container.id)}`}>
                {context.container.title}
              </Link>
            }
          />
        )}

      {shared?.audioSiblings === undefined &&
        context.container &&
        !siblingTracks &&
        !siblingsPending &&
        moreIn.length > 0 && (
          <SectionView
            section={{
              id: "media-more-in",
              kind: "shelf",
              title: t("mediaDetailMoreIn", { title: context.container.title }),
              artworkSlot: "poster",
              source: { kind: "more-in" },
            }}
            items={moreIn}
            navigationID={`media:${mediaId}`}
          />
        )}

      {media && (
        <MediaMoreRows
          mediaID={mediaId}
          credits={media.credits}
          mediaClass={media.mediaClass}
          exclude={context.items}
        />
      )}
      {media &&
        mediaId &&
        !shared?.external &&
        entityDetailSurfaces.map((s) => (
          <PluginSurfaceRenderer
            key={`${s.pluginID}:${s.surfaceID}:${mediaId}`}
            surface={s}
            mediaID={mediaId}
            showWorkflowLink
          />
        ))}
      {shared?.external?.rows}
    </article>
  );
  return shared ? article : <AppShell actions={<ViewerActions />}>{article}</AppShell>;
}

/** The position line of an ordered item: "Part 2" (its container) and "Chapter 5" (itself). */
interface OrderedPosition {
  container: ContainerLink;
  containerText: string;
  itemText: string;
}

/**
 * An item with a container and an index reads by its place (CORE-2469): the
 * container's kind name and the item's sequence, then the item's class label
 * and index, each from plugin display names. Without a kind name or sequence
 * the container shows its title; without a class label the index stands alone.
 */
function orderedPosition(
  media: GenericMediaInfo | undefined,
  container: ContainerLink | null,
  locale: string,
  t: ReturnType<typeof useT>,
): OrderedPosition | null {
  if (!media || !container || media.index === undefined) return null;
  const number = (value: number) => value.toLocaleString(locale);
  const kind = displayString(container.kindLabel, locale);
  const containerText =
    kind && media.sequence !== undefined
      ? t("mediaDetailOrdinal", { label: kind, number: number(media.sequence) })
      : container.title;
  const label = displayString(media.classLabel, locale);
  const itemText = label
    ? t("mediaDetailOrdinal", { label, number: number(media.index) })
    : number(media.index);
  return { container, containerText, itemText };
}

/** One fact of the meta line; `spoken` replaces `text` for assistive technology. */
interface FactItem {
  key: string;
  text: string;
  variant?: "rating" | "score";
  spoken?: string;
}

/** The community score chip (CORE-2399): "★ 7.3", spoken with its source and vote count. */
function scoreFact(
  score: DetailScore | undefined,
  locale: string,
  t: ReturnType<typeof useT>,
): FactItem[] {
  if (!score) return [];
  const formatted = formatScore(score.value, locale);
  return [
    {
      key: "score",
      text: `\u2605 ${formatted}`,
      variant: "score",
      spoken: t("mediaDetailScoreLabel", {
        label: displayString(score.label, locale) || t("mediaDetailScore"),
        score: formatted,
        votes: score.votes,
      }),
    },
  ];
}

function formatRuntime(seconds: number, t: ReturnType<typeof useT>): string {
  const { hours, minutes } = runtimeParts(seconds);
  return hours > 0
    ? t("mediaDetailRuntimeHours", { hours, minutes })
    : t("mediaDetailRuntimeMinutes", { minutes });
}

function DetailBackdrop({ url }: { url: string }) {
  const [loaded, setLoaded] = useState(false);
  const [failed, setFailed] = useState(false);
  if (failed) return null;
  return (
    <div className="bf-detail-backdrop" aria-hidden>
      <img
        alt=""
        decoding="async"
        src={artworkBucketURL(url, "w1280")}
        srcSet={artworkSrcSet(url, BACKDROP_BUCKETS)}
        sizes="100vw"
        data-loaded={loaded ? "" : undefined}
        ref={(img) => {
          // A cached image can finish before React attaches onLoad.
          if (img?.complete && img.naturalWidth > 0 && !loaded) setLoaded(true);
        }}
        onLoad={() => setLoaded(true)}
        onError={() => setFailed(true)}
      />
      <div className="bf-detail-scrim" />
    </div>
  );
}

function DetailOverview({ text }: { text: string }) {
  const t = useT();
  const [expanded, setExpanded] = useState(false);
  const clampable = text.length > OVERVIEW_CLAMP_CHARS;
  return (
    <div className="bf-detail-overview">
      <p
        id="bf-media-detail-overview"
        className="bf-detail-summary"
        data-clamped={clampable && !expanded ? "" : undefined}
      >
        {text}
      </p>
      {clampable && (
        <button
          type="button"
          className="bf-detail-more"
          aria-expanded={expanded}
          aria-controls="bf-media-detail-overview"
          onClick={() => setExpanded((open) => !open)}
        >
          {expanded ? t("mediaDetailOverviewLess") : t("mediaDetailOverviewMore")}
        </button>
      )}
    </div>
  );
}

function DetailPoster({
  url,
  mediaClass,
  placeholderIcon,
  wide = false,
  edit,
}: {
  url: string;
  mediaClass?: string;
  /** The plugin-declared icon for an artless item (CORE-3336). */
  placeholderIcon?: string;
  wide?: boolean;
  /** Offered to viewers who may edit metadata (CORE-2933). */
  edit?: { mediaID: string; title: string; onChanged: () => void };
}) {
  const t = useT();
  const [picking, setPicking] = useState(false);
  const editRef = useRef<HTMLButtonElement>(null);
  const frame = wide ? "bf-poster bf-poster-wide" : artFrameClass({ mediaClass });
  return (
    <div className={`${frame} bf-detail-poster`}>
      {/* Keyed by URL so a new poster resets the failed state, while the
          edit control keeps its focus across the reload a pin triggers. */}
      <PosterArt key={url} url={url} mediaClass={mediaClass} icon={placeholderIcon} wide={wide} />
      {edit && (
        <>
          <button
            ref={editRef}
            type="button"
            className="bf-detail-poster-edit"
            aria-label={t("mediaDetailChangePosterLabel", { title: edit.title })}
            aria-haspopup="dialog"
            aria-expanded={picking}
            onClick={() => setPicking(true)}
          >
            <ImageUp aria-hidden />
            <span>{t("mediaDetailChangePoster")}</span>
          </button>
          {picking && (
            <PosterPickerDialog
              mediaID={edit.mediaID}
              title={edit.title}
              square={hasSquareArt({ mediaClass })}
              returnFocus={editRef}
              onChanged={edit.onChanged}
              onClose={() => setPicking(false)}
            />
          )}
        </>
      )}
    </div>
  );
}

function PosterArt({
  url,
  mediaClass,
  icon,
  wide,
}: {
  url: string;
  mediaClass?: string;
  icon?: string;
  wide: boolean;
}) {
  const [failed, setFailed] = useState(false);
  return url && !failed ? (
    <img
      alt=""
      decoding="async"
      src={artworkBucketURL(url, wide ? "w640" : "w320")}
      srcSet={artworkSrcSet(url, POSTER_BUCKETS)}
      sizes={wide ? STILL_SIZES : POSTER_SIZES}
      onError={() => setFailed(true)}
    />
  ) : (
    // The same glyph a card draws when it has no artwork.
    <PosterGlyph mediaClass={mediaClass} icon={icon} />
  );
}

/** The meta line's space while the item loads. */
function FactsPlaceholder() {
  return (
    <div className="bf-detail-meta" aria-hidden>
      <Skeleton className="h-5 w-12" />
      <Skeleton className="h-5 w-16" />
      <Skeleton className="h-5 w-20" />
    </div>
  );
}

/** The overview's space while the item loads: three summary lines. */
function OverviewPlaceholder() {
  return (
    <div className="bf-detail-overview" aria-hidden>
      <Skeleton className="h-4 w-full max-w-xl" />
      <Skeleton className="h-4 w-full max-w-xl" />
      <Skeleton className="h-4 w-2/3 max-w-md" />
    </div>
  );
}

/**
 * The page before anything is known, in the stage's shape (CORE-2509):
 * backdrop space, poster, title, meta line, overview, actions and item actions,
 * so the stage does not grow when the item paints.
 */
function DetailSkeleton({
  label,
  back,
  square = false,
}: {
  label: string;
  back?: ReactNode;
  /** Listening artwork is square (CORE-4032). */
  square?: boolean;
}) {
  return (
    <div className="bf-detail-stage" data-backdrop="">
      {back}
      <div className="bf-detail-lockup" role="status" aria-busy="true" aria-label={label}>
        <Skeleton
          aria-hidden
          className={`bf-detail-poster ${square ? "aspect-square" : "aspect-[2/3]"}`}
        />
        <div className="bf-detail-copy" aria-hidden>
          <Skeleton className="h-9 w-3/4" />
          <FactsPlaceholder />
          <OverviewPlaceholder />
          <Skeleton className="h-11 w-28" />
          <Skeleton className="h-9 w-48" />
        </div>
      </div>
    </div>
  );
}

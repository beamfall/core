import { Check, Play } from "lucide-react";
import type { CSSProperties, MouseEvent, PointerEvent, ReactNode } from "react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { useCardImageSizes } from "@/components/chrome/posterSize";
import { ActionTooltip } from "@/components/ui/tooltip";
import type { SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { plainText, plainTextLine } from "@/lib/plainText";
import { useViewerIdentity } from "@/lib/session";
import { useManifest } from "@/lib/sessionContext";
import { supportsViewTransitions, withViewTransition } from "@/lib/viewTransitions";
import { itemTargetFor } from "../actions";
import { activateLink } from "../lib/activateLink";
import { artworkBucketURL, artworkSlotURL, artworkSrcSet } from "../lib/artwork";
import {
  deleteCachedArtworkURL,
  getCachedArtworkURL,
  loadArtworkBlobURL,
  shouldPrefetchArtwork,
} from "../lib/artworkCache";
import { artFrameClass } from "../lib/cardArt";
import { cardPreviewAllowed } from "../lib/cardPreview";
import { cardAccessibleName, cardRating, cardState, viewerSummary } from "../lib/cardState";
import { cardHeading, cardSubline, showsAudioEntityDetails } from "../lib/cardTitles";
import { entityLinkState } from "../lib/entityPreview";
import type { LibraryViewMode } from "../lib/libraryBrowse";
import { mediaPath } from "../lib/mediaAddress";
import { mediaLinkState } from "../lib/mediaDetail";
import { fetchPreviewInfo } from "../lib/playback";
import { prefetchEntityDetail, prefetchMediaDetail } from "../lib/prefetch";
import { type RenderFocusAnchor, rememberRenderFocus } from "../lib/renderFocus";
import { isSpoilerCandidate, revealItem, useSpoilerGuard } from "../lib/spoilerGuard";
import { formatDuration } from "../lib/trackList";
import { serverDurationSummary } from "../lib/viewerFields";
import {
  navTitleState,
  type PlayerNavState,
  type PlayQueueItem,
  playQueueOf,
  queueWindow,
  rememberFullCatalogQueue,
} from "../lib/watchQueue";
import { preloadPlayer } from "../player/preload";
import { LibraryStage, type Stage } from "./LibraryStage";
import { MediaItemCardMenu } from "./MediaItemCardMenu";
import { PosterGlyph } from "./PosterGlyph";
import { SpoilerRevealButton } from "./SpoilerGuard";

export const PREVIEW_DWELL_MS = 400;
export const DETAIL_PREFETCH_DELAY_MS = 90;
const POINTER_PREVIEW_QUERY = "(hover: hover) and (pointer: fine)";
const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";
// Shelf cards are 150px and grid cells (minmax(150px, 1fr)) reach ~300px, so a
// 300px slot picks w320 at 1x and w640 on 2x screens instead of upscaling w320.
const CARD_BUCKETS = ["w320", "w640"] as const;

// One catalog card, ported from the vanilla renderItem (app.js). Generic by
// invariant #1: the wire entity is Media and `kind` is a plugin display
// discriminant — a "media" item plays, anything else opens entity detail. The
// poster uses a 2:3 or square frame (cardArt.ts) until its artwork loads.
// Home cards then fit the artwork's natural ratio. A tinted glyph fallback
// shows when artwork is absent or fails to load. Titles and
// summaries render as React text only (invariant #5 / ADR-0012 §5).
//
// The card link is the only control that carries the item's name: its
// accessible name is the title plus the acting Profile's state, and the same
// state is drawn on the artwork (progress bar, finished mark, remaining count).
// It is an anchor with an href (CORE-2511), so a modifier or middle click opens
// the page in a new tab. Play and More are sibling controls outside the link.
export function MediaItemCard({
  stage,
  item,
  destination,
  posInSet,
  setSize,
  focusAnchor,
  queue,
  explicitQueue = false,
  playOnActivate,
  showPlayButton = false,
  showYear = false,
  compactCaption,
  display = "poster",
  nameContainer = true,
  intrinsicArtwork = false,
  quickPlay = true,
  continueWatching = false,
  priority = false,
  onPlay,
  current = false,
}: {
  item: SourceItem;
  stage?: Stage;
  /** A scoped navigation target supplies artwork and playback without treating its ID as local. */
  destination?: {
    spoilerScope?: string;
    to: string;
    artwork: ReactNode;
    play?: () => void;
    menu?: ReactNode;
  };
  /** 1-based aria-posinset for grid a11y; omit outside a grid. */
  posInSet?: number;
  setSize?: number;
  /** Stable renderer identity used for initial focus and Reveal/relock restore. */
  focusAnchor?: RenderFocusAnchor;
  /** The playable siblings this card is shown with, handed to the player as its queue. */
  queue?: PlayQueueItem[];
  /** True when `queue` is an explicit playlist or collection rather than a discovery shelf. */
  explicitQueue?: boolean;
  /** A list row plays at once; a poster opens the Media detail page (CORE-1144). */
  playOnActivate?: boolean;
  /** Child Media have a Play button alongside the detail link. */
  showPlayButton?: boolean;
  /** The title repeats in this list, so the card shows its year (CORE-2320). */
  showYear?: boolean;
  /** A compact poster uses a single caption in place of the standard details. */
  compactCaption?: string;
  /**
   * How the Library draws its items (CORE-2386): a poster, a landscape
   * thumbnail (the thumb slot, else the poster), a compact list row with
   * the item's ordinal and runtime, or a dense table row without artwork that
   * also states the year (CORE-2443).
   */
  display?: LibraryViewMode;
  /**
   * Head the card with the container holding the item (CORE-2524); false
   * inside a container's own page, where it goes without saying.
   */
  nameContainer?: boolean;
  intrinsicArtwork?: boolean;
  /**
   * Offer the poster's one-click Play (CORE-2826). Off for a stacked list or
   * info row, which is already a row of its own (CORE-2881).
   */
  quickPlay?: boolean;
  /** The card is on the Continue Watching row: its menu offers to leave it (CORE-2017). */
  continueWatching?: boolean;
  /** Prioritize above-the-fold poster loading with `fetchPriority="high"` and `loading="eager"`. */
  priority?: boolean;
  /**
   * Plays the item on the page the card is on (CORE-4977). A plain click calls
   * this; a modifier click still opens the card's own link.
   */
  onPlay?: (item: SourceItem) => void;
  /** The item is the one playing on this page. */
  current?: boolean;
}) {
  const navigate = useNavigate();
  const cardImageSizes = useCardImageSizes();
  const identity = useViewerIdentity();
  const manifest = useManifest();
  const t = useT();
  const displayLocale = useDisplayLocale();
  const location = useLocation();
  const [failedPoster, setFailedPoster] = useState("");
  const [previewClip, setPreviewClip] = useState("");
  const isMedia = item.kind === "media";
  const hasPlayButton = showPlayButton && isMedia && !item.locked;
  const state = cardState(item, t);
  const rating = isMedia ? cardRating(item, displayLocale, t) : undefined;
  const isTable = display === "table";
  const { heading, lead } = cardHeading(item, nameContainer, displayLocale);
  // An unplayed child draws its container's poster, or the glyph, instead of
  // its own art, drops its summary and never plays a hover preview (spoiler
  // guard, CORE-3057).
  const scope = destination?.spoilerScope;
  const scopedID = (id: string) => (scope ? JSON.stringify([scope, id]) : id);
  const revealID = scopedID(item.id);
  const containerID = item.container?.id ? scopedID(item.container.id) : undefined;
  const spoiler = useSpoilerGuard(isSpoilerCandidate(item, containerID));
  const spoilerState = spoiler.state(scope ? { ...item, id: revealID } : item, containerID);
  const spoilerHidden = spoilerState === "hidden";
  const subline = cardSubline(
    { ...item, summary: spoilerHidden ? undefined : viewerSummary(item, t) },
    showYear || isTable,
    displayLocale,
    lead,
  );
  const featureAudioDetails = showsAudioEntityDetails(item);
  const isRow = display === "list" || isTable;
  const wide = display === "thumbnail";
  // A poster or thumbnail of playable Media gets a one-click Play beside More
  // (CORE-2826). Rows and play-on-activate cards already play, and a child
  // card's own Play button covers the rest.
  const hasQuickPlay =
    quickPlay && isMedia && !item.locked && !isRow && !playOnActivate && !hasPlayButton;
  const labelTitle = cardLabelTitle(
    item,
    heading,
    showYear && !featureAudioDetails,
    compactCaption ?? (featureAudioDetails ? subline : lead),
  );
  // An image opens straight in the image viewer (CORE-0542): it has no
  // playback for a detail page to start.
  const isImage = isMedia && item.mediaClass === "image";
  // A video among images is a camera-roll clip (CORE-2977): it opens in the
  // viewer with its neighbours and shows its length on the frame.
  const isClip =
    isMedia && item.mediaClass === "video" && !!queue?.some((q) => q.mediaClass === "image");
  const opensViewer = isImage || isClip;
  // The page the card's own activation opens (and the More menu's copied link).
  const path =
    destination?.to ??
    `/${isMedia ? (opensViewer ? "view" : playOnActivate ? "watch" : "media") : "entity"}/${encodeURIComponent(item.id)}`;
  const primaryLabel = isMedia
    ? t(state.progressPercent === undefined ? "play" : "cardResume")
    : t("cardOpen");
  const poster = spoilerHidden
    ? scope
      ? ""
      : (item.container?.artwork?.poster ?? "")
    : wide
      ? artworkSlotURL(item, "thumb") || artworkSlotURL(item, "poster")
      : artworkSlotURL(item, "poster") ||
        artworkSlotURL(item, "thumb") ||
        (intrinsicArtwork
          ? artworkSlotURL(item, "backdrop") || artworkSlotURL(item, "banner")
          : "");
  const frameClass = wide ? "bf-poster bf-poster-wide" : artFrameClass(item);
  const showArtwork = poster && failedPoster !== poster;
  const dominantColor = spoilerHidden
    ? item.container?.artwork?.dominantColor
    : item.artwork?.dominantColor;
  const posterTint = showArtwork && dominantColor ? dominantColor : undefined;
  const viewTransition = supportsViewTransitions();
  const targetBucket =
    typeof window !== "undefined" && window.devicePixelRatio > 1 ? "w640" : "w320";
  const cacheableArtworkURL = poster ? artworkBucketURL(poster, targetBucket) : "";
  const browserArtworkCache = shouldPrefetchArtwork();
  const cacheKey =
    showArtwork && !isTable && browserArtworkCache && cacheableArtworkURL
      ? cacheableArtworkURL
      : "";
  const [cachedSrcState, setCachedSrcState] = useState<{
    key: string;
    src: string | undefined;
  }>(() => ({
    key: cacheKey,
    src: cacheKey ? getCachedArtworkURL(cacheKey) : undefined,
  }));
  if (cachedSrcState.key !== cacheKey) {
    setCachedSrcState({
      key: cacheKey,
      src: cacheKey ? getCachedArtworkURL(cacheKey) : undefined,
    });
  }
  const cachedSrc = cachedSrcState.src;
  const setCachedSrc = (src: string | undefined) => setCachedSrcState({ key: cacheKey, src });
  const activePosterSrc = cachedSrc ?? (showArtwork ? artworkBucketURL(poster, "w320") : "");
  const [loadedPosterSrc, setLoadedPosterSrc] = useState("");
  const isImageLoaded =
    Boolean(cachedSrc) || (activePosterSrc !== "" && loadedPosterSrc === activePosterSrc);
  const imgRef = useCallback(
    (img: HTMLImageElement | null) => {
      if (img && img.complete && img.naturalWidth > 0) {
        img.setAttribute("data-loaded", "true");
        if (activePosterSrc) {
          setLoadedPosterSrc((prev) => (prev === activePosterSrc ? prev : activePosterSrc));
        }
      }
    },
    [activePosterSrc],
  );
  const previewTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const prefetchTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const posterRef = useRef<HTMLDivElement>(null);
  const previewVideoRef = useRef<HTMLVideoElement | null>(null);
  const previewRequestRef = useRef(0);

  const clearPreviewTimer = useCallback(() => {
    if (previewTimerRef.current !== null) {
      clearTimeout(previewTimerRef.current);
      previewTimerRef.current = null;
    }
  }, []);

  const clearPrefetchTimer = useCallback(() => {
    if (prefetchTimerRef.current !== null) {
      clearTimeout(prefetchTimerRef.current);
      prefetchTimerRef.current = null;
    }
  }, []);

  const stopPreview = useCallback(() => {
    clearPrefetchTimer();
    clearPreviewTimer();
    previewRequestRef.current += 1;
    setPreviewClip("");
  }, [clearPrefetchTimer, clearPreviewTimer]);

  useEffect(() => {
    if (!cacheKey || cachedSrc) {
      return;
    }
    void loadArtworkBlobURL(cacheKey);
  }, [cacheKey, cachedSrc]);

  useEffect(() => {
    return () => {
      stopPreview();
    };
  }, [location.key, stopPreview]);

  // A card that becomes guarded (its progress was cleared) drops any preview.
  useEffect(() => {
    if (spoilerHidden) stopPreview();
  }, [spoilerHidden, stopPreview]);

  useEffect(() => {
    function stopOnVisibilityLoss() {
      if (document.visibilityState === "hidden") {
        stopPreview();
      }
    }

    window.addEventListener("blur", stopPreview);
    document.addEventListener("visibilitychange", stopOnVisibilityLoss);
    return () => {
      window.removeEventListener("blur", stopPreview);
      document.removeEventListener("visibilitychange", stopOnVisibilityLoss);
    };
  }, [stopPreview]);

  useEffect(() => {
    if (!previewClip) {
      return;
    }
    const video = previewVideoRef.current;
    if (!video) {
      return;
    }
    video.currentTime = 0;
    const playPromise = video.play();
    if (playPromise && typeof playPromise.catch === "function") {
      playPromise.catch(() => setPreviewClip(""));
    }
    return () => {
      video.pause();
      video.removeAttribute("src");
      video.load();
    };
  }, [previewClip]);

  // The siblings as the player's queue (previous/next and the pre-minted next
  // stream), bound to the viewer identity. A one-item queue still goes, so it
  // ends an earlier Play all queue. The detail page forwards it to its Play.
  function queueState(): Pick<
    PlayerNavState,
    "queue" | "queueIdentity" | "catalogKey" | "explicitQueue" | "queueScope"
  > {
    const effectiveQueue =
      !explicitQueue && item.kind === "media" && item.mediaClass === "video" && !item.container
        ? playQueueOf([item])
        : queue;
    if (!identity || !effectiveQueue || effectiveQueue.length === 0) return {};
    const windowed = queueWindow(effectiveQueue, item.id);
    const catalogKey = rememberFullCatalogQueue(identity, windowed, effectiveQueue);
    return {
      queue: windowed,
      queueIdentity: identity,
      ...(catalogKey ? { catalogKey } : {}),
      ...(explicitQueue ? { explicitQueue: true } : { queueScope: "shelf" as const }),
    };
  }

  // Carry the title forward so the player's info overlay can name the Media
  // (the playback-info wire does not report it).
  function playState(): PlayerNavState {
    return { ...navTitleState(identity, item.title), ...queueState() };
  }

  const opensDetail = !isMedia || (!playOnActivate && !opensViewer);

  function play() {
    if (destination) return destination.play?.();
    if (onPlay) {
      onPlay(item);
      return;
    }
    withViewTransition(
      () =>
        navigate(opensViewer ? mediaPath("view", item.id) : mediaPath("watch", item.id), {
          state: playState(),
        }),
      { direction: "forward" },
    );
  }

  // The navigation state the card's link carries to the page it opens.
  function linkState(): unknown {
    if (destination) return undefined;
    if (isMedia && (playOnActivate || opensViewer)) return playState();
    if (isMedia) {
      const link = mediaLinkState(item, identity, focusAnchor?.section);
      return link ? { ...link, ...queueState() } : undefined;
    }
    return entityLinkState(item, identity);
  }

  function open() {
    withViewTransition(
      () =>
        navigate(path, {
          state: linkState(),
        }),
      {
        direction: "forward",
        heroPoster: opensDetail ? posterRef.current : null,
      },
    );
  }

  function beginPreviewDwell() {
    const requestVersion = previewRequestRef.current + 1;
    previewRequestRef.current = requestVersion;
    previewTimerRef.current = setTimeout(() => {
      previewTimerRef.current = null;
      void fetchPreviewInfo(item.id)
        .then((info) => {
          if (previewRequestRef.current === requestVersion) {
            setPreviewClip(info.assets?.previewClip ?? "");
          }
        })
        .catch(() => {
          if (previewRequestRef.current === requestVersion) {
            setPreviewClip("");
          }
        });
    }, PREVIEW_DWELL_MS);
  }

  function scheduleDetailPrefetch() {
    clearPrefetchTimer();
    if (destination || !identity || !item.id) return;
    prefetchTimerRef.current = setTimeout(() => {
      prefetchTimerRef.current = null;
      if (isMedia) {
        prefetchMediaDetail(identity, item.id);
      } else {
        prefetchEntityDetail(identity, item.id);
      }
    }, DETAIL_PREFETCH_DELAY_MS);
  }

  function handlePointerEnter(event: PointerEvent<HTMLAnchorElement>) {
    if (isMedia) preloadPlayer();
    scheduleDetailPrefetch();
    clearPreviewTimer();
    if (previewClip || !canStartPreview(event)) {
      return;
    }
    beginPreviewDwell();
  }

  // Keyboard-focus dwell mirrors pointer hover (ASSET-1-CLIENT-DESIGN mockup,
  // Web Viewer row: "Trigger: hover or keyboard focus after 400 ms") so
  // keyboard-only navigation gets the same preview affordance as a mouse.
  function handleFocus() {
    if (focusAnchor) {
      rememberRenderFocus(focusAnchor);
    }
    if (isMedia) preloadPlayer();
    scheduleDetailPrefetch();
    clearPreviewTimer();
    if (previewClip || !canStartPreview()) {
      return;
    }
    beginPreviewDwell();
  }

  // A click on guarded art reveals the item instead of opening or playing it;
  // the reveal button or the More menu is the keyboard path.
  function revealFromArt(event: MouseEvent) {
    event.preventDefault();
    event.stopPropagation();
    revealItem(revealID);
  }

  // Cards whose actions sit beside them (child rows) get the reveal toggle
  // there too, including a locked child that has no More menu.
  const reveal = (showPlayButton || destination) && isMedia && spoilerState !== "none" && (
    <SpoilerRevealButton itemID={revealID} title={item.title} state={spoilerState} />
  );

  function canStartPreview(event?: PointerEvent<HTMLAnchorElement>) {
    // Films and TV, and items whose Library cannot be told, stay still
    // artwork (CORE-0391, the CORE-3407 rule the Apple clients share).
    if (destination || !isMedia || spoilerHidden || !cardPreviewAllowed(manifest, item)) {
      return false;
    }
    if (event?.pointerType && event.pointerType !== "mouse") {
      return false;
    }
    return mediaQueryMatches(POINTER_PREVIEW_QUERY) && !mediaQueryMatches(REDUCED_MOTION_QUERY);
  }

  const menu = destination
    ? destination.menu
    : !(showPlayButton && isMedia && item.locked) && (
        <MediaItemCardMenu
          // The actions target this item, not the container its card is headed by.
          title={item.title}
          primaryLabel={primaryLabel}
          isMedia={isMedia}
          isAudio={item.mediaClass === "audio"}
          mediaClass={item.mediaClass}
          lockState={item.locked ? "locked" : "unlocked"}
          containerID={item.container?.id}
          libraryID={item.libraryID}
          playsAlone={item.playsAlone}
          href={new URL(`${import.meta.env.BASE_URL}${path.slice(1)}`, window.location.origin).href}
          target={itemTargetFor(item)}
          continueWatching={continueWatching}
          onPrimary={isMedia ? play : open}
          onDetails={
            isMedia
              ? () =>
                  withViewTransition(
                    () =>
                      navigate(mediaPath("media", item.id), {
                        state: {
                          ...mediaLinkState(item, identity, focusAnchor?.section),
                          ...queueState(),
                        },
                      }),
                    {
                      direction: "forward",
                      heroPoster: posterRef.current,
                    },
                  )
              : undefined
          }
          onReveal={spoilerHidden ? () => revealItem(revealID) : undefined}
        />
      );

  if (stage && !item.locked) {
    const landscape =
      stage.kind === "archive" || stage.kind === "filmtv" || stage.kind === "photos";
    const art =
      !spoilerHidden && landscape
        ? artworkSlotURL(item, "backdrop") || artworkSlotURL(item, "thumb") || poster
        : poster;
    const facts = [
      lead,
      item.byline?.join(", "),
      item.year,
      isMedia && item.durationSeconds ? formatDuration(item.durationSeconds) : "",
    ].filter(Boolean);
    return (
      <li>
        <LibraryStage
          stage={stage}
          title={heading}
          byline={Array.from(new Set(facts)).join(" · ")}
          description={
            !spoilerHidden &&
            item.summary !== serverDurationSummary(item.durationSeconds ?? 0) &&
            plainTextLine(viewerSummary(item, t) ?? "") !== subline &&
            !facts.includes(item.summary)
              ? plainText(viewerSummary(item, t) ?? "") || undefined
              : undefined
          }
          art={art}
          progress={spoilerHidden ? undefined : state.progressPercent}
          open={open}
          play={isMedia && !opensViewer ? play : undefined}
        />
      </li>
    );
  }
  return (
    <li
      className={`bf-card-shell list-none${hasPlayButton ? " bf-card-shell-with-play" : ""}`}
      aria-posinset={posInSet}
      aria-setsize={setSize}
    >
      <Link
        to={path}
        state={showPlayButton ? undefined : linkState()}
        onClick={
          onPlay
            ? (event) => activateLink(event, () => onPlay(item))
            : showPlayButton || viewTransition
              ? (event) => activateLink(event, open)
              : undefined
        }
        aria-current={current ? "true" : undefined}
        aria-label={cardAccessibleName({ ...item, title: labelTitle }, state, rating)}
        onBlur={stopPreview}
        onPointerCancel={stopPreview}
        onPointerEnter={handlePointerEnter}
        onPointerLeave={stopPreview}
        onFocus={handleFocus}
        data-focus-item={focusAnchor ? "" : undefined}
        data-focus-navigation={focusAnchor?.navigation}
        data-focus-section={focusAnchor?.section}
        data-focus-id={focusAnchor?.item}
        className="bf-card"
      >
        {isRow && item.index !== undefined && item.index > 0 && (
          <span aria-hidden="true" className="bf-card-ordinal">
            {item.index}
          </span>
        )}
        {!isTable && (
          <div
            ref={posterRef}
            className={
              intrinsicArtwork && showArtwork ? `${frameClass} bf-poster-intrinsic` : frameClass
            }
            data-dominant-color={posterTint ? "" : undefined}
            style={posterTint ? ({ "--bf-poster-tint": posterTint } as CSSProperties) : undefined}
            onClick={spoilerHidden ? revealFromArt : undefined}
          >
            {destination && !spoilerHidden ? (
              destination.artwork
            ) : showArtwork ? (
              <img
                ref={imgRef}
                key={poster}
                alt=""
                loading={priority ? "eager" : "lazy"}
                fetchPriority={priority ? "high" : undefined}
                decoding="async"
                data-loaded={isImageLoaded ? "true" : "false"}
                src={cachedSrc ?? artworkBucketURL(poster, "w320")}
                srcSet={cachedSrc ? undefined : artworkSrcSet(poster, CARD_BUCKETS)}
                sizes={cachedSrc ? undefined : cardImageSizes}
                onLoad={() => {
                  if (activePosterSrc) setLoadedPosterSrc(activePosterSrc);
                }}
                onError={() => {
                  if (cachedSrc) {
                    deleteCachedArtworkURL(cacheableArtworkURL);
                    setCachedSrc(undefined);
                    return;
                  }
                  setFailedPoster(poster);
                }}
              />
            ) : (
              <PosterGlyph mediaClass={item.mediaClass} clip={isClip} icon={item.placeholderIcon} />
            )}
            {isClip && (item.durationSeconds ?? 0) > 0 && (
              <span
                aria-hidden="true"
                className="bf-card-badge"
                data-badge="duration"
                style={{ top: "auto", left: "auto", right: 6, bottom: 6 }}
              >
                {formatDuration(item.durationSeconds ?? 0)}
              </span>
            )}
            {previewClip && !spoilerHidden && (
              <video
                ref={previewVideoRef}
                aria-hidden="true"
                className="bf-preview-clip"
                loop
                muted
                playsInline
                preload="metadata"
                src={previewClip}
              />
            )}
            <CardStateOverlay
              finished={state.finished}
              remainingCount={state.remainingCount}
              remainingLabel={state.label}
              progressPercent={state.progressPercent}
            />
            {/* The pill names what activating the card does, so it shows only when that plays. */}
            {isMedia && playOnActivate && (
              <span aria-hidden="true" className="bf-card-play">
                <Play size={16} fill="currentColor" />
                {primaryLabel}
              </span>
            )}
          </div>
        )}
        {compactCaption === undefined ? (
          <CardCopy
            heading={heading}
            subline={subline}
            rating={rating}
            isRow={isRow}
            durationSeconds={isMedia && (isRow || !isClip) ? item.durationSeconds : undefined}
          />
        ) : (
          <div className="bf-card-copy">
            <span className="bf-card-title block! min-h-0! truncate" dir="auto">
              {heading}
            </span>
            {compactCaption && (
              <span className="bf-card-sub" dir="auto">
                {compactCaption}
              </span>
            )}
          </div>
        )}
      </Link>
      {hasPlayButton ? (
        <div className="bf-child-actions">
          {reveal}
          <ActionTooltip label={t("mediaDetailPlayLabel", { title: item.title })}>
            <button
              type="button"
              className="bf-row-play"
              aria-label={t("mediaDetailPlayLabel", { title: item.title })}
              onClick={play}
              onPointerEnter={preloadPlayer}
              onFocus={preloadPlayer}
            >
              <Play aria-hidden />
            </button>
          </ActionTooltip>
          {menu}
        </div>
      ) : (
        <>
          {!menu && reveal && <div className="bf-child-actions">{reveal}</div>}
          {hasQuickPlay && (
            <ActionTooltip
              label={t(
                state.progressPercent === undefined
                  ? "mediaDetailPlayLabel"
                  : "mediaDetailResumeLabel",
                { title: quickPlayTitle(labelTitle, heading, lead, item.title) },
              )}
            >
              <button
                type="button"
                className="bf-card-quickplay"
                aria-label={t(
                  state.progressPercent === undefined
                    ? "mediaDetailPlayLabel"
                    : "mediaDetailResumeLabel",
                  { title: quickPlayTitle(labelTitle, heading, lead, item.title) },
                )}
                onClick={play}
                onPointerEnter={preloadPlayer}
                onFocus={preloadPlayer}
              >
                <Play aria-hidden size={14} fill="currentColor" />
              </button>
            </ActionTooltip>
          )}
          {menu}
        </>
      )}
    </li>
  );
}

// The title a card's accessible name starts with: its heading, with the year
// when the title repeats in the list (CORE-2320), then the line that leads under
// it, so siblings that share a heading are told apart by ear as by eye
// (CORE-1226, CORE-2524).
function cardLabelTitle(
  item: SourceItem,
  heading: string,
  showYear: boolean,
  lead: string,
): string {
  const title = showYear && item.year ? `${heading} (${item.year})` : heading;
  return lead ? `${title}, ${lead}` : title;
}

// The name Play speaks: the card's title plus the item's own title when the
// heading and lead leave it out ("Orbit, S1 · E3, Reunion"), so a quick Play
// names what it plays (CORE-2826).
// An item titled by its episode code ("S01E01 · Part 1") adds nothing when the
// lead already gives that code as an ordinal ("S1 · E1 · Part 1", CORE-3082).
const EPISODE_CODE_TITLE = /^S\d+E\d+\b/i;
const EPISODE_ORDINAL_LEAD = /^S\d+ · E\d+\b/i;

function quickPlayTitle(labelTitle: string, heading: string, lead: string, title: string): string {
  const repeatsLead = EPISODE_CODE_TITLE.test(title) && EPISODE_ORDINAL_LEAD.test(lead);
  return title && heading !== title && lead !== title && !repeatsLead
    ? `${labelTitle}, ${title}`
    : labelTitle;
}

// The state drawn on the artwork. Decorative for assistive technology: the
// card link's accessible name already says the same thing in words.
export function CardStateOverlay({
  finished,
  remainingCount,
  remainingLabel,
  progressPercent,
}: {
  finished: boolean;
  remainingCount?: number;
  /** The count in words ("3 unplayed"): a bare number says nothing (CORE-2322). */
  remainingLabel?: string;
  progressPercent?: number;
}) {
  return (
    <>
      {finished && (
        <span aria-hidden="true" className="bf-card-badge bf-card-badge-finished">
          <Check size={13} strokeWidth={3} />
        </span>
      )}
      {remainingCount !== undefined && (
        <span aria-hidden="true" className="bf-card-badge">
          {remainingLabel || remainingCount}
        </span>
      )}
      {progressPercent !== undefined && (
        <span aria-hidden="true" className="bf-card-progress">
          <span style={{ width: `${progressPercent}%` }} />
        </span>
      )}
    </>
  );
}

function mediaQueryMatches(query: string): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia(query).matches;
}

export function CardCopy({
  heading,
  subline,
  rating,
  isRow,
  durationSeconds,
}: {
  heading: string;
  subline?: string;
  rating: ReturnType<typeof cardRating>;
  isRow: boolean;
  durationSeconds?: number;
}) {
  return (
    <>
      <div className="bf-card-copy">
        <span className="bf-card-title" dir="auto">
          {heading}
        </span>
        {subline && (
          <span className="bf-card-sub" dir="auto">
            {subline}
          </span>
        )}
        {!isRow && (durationSeconds ?? 0) > 0 && (
          <span aria-hidden="true" className="bf-card-sub bf-card-runtime">
            {formatDuration(durationSeconds ?? 0)}
          </span>
        )}
        {rating && (
          <span aria-hidden="true" className="bf-card-rating">
            {rating.text && <span className="bf-card-cert">{rating.text}</span>}
            {rating.score && <span>{`\u2605 ${rating.score}`}</span>}
          </span>
        )}
      </div>
      {isRow && durationSeconds ? (
        <span aria-hidden="true" className="bf-card-runtime">
          {formatDuration(durationSeconds)}
        </span>
      ) : null}
    </>
  );
}

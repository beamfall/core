import { Music } from "lucide-react";
import {
  type CSSProperties,
  memo,
  type ReactNode,
  type PointerEvent as ReactPointerEvent,
  type RefObject,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { Link, useInRouterContext } from "react-router";
import type { MediaCredit } from "@/lib/graphql/types";
import { mediaPath } from "../lib/mediaAddress";
import type { PlaybackStream } from "../lib/playback";
import type { PlayQueueItem } from "../lib/watchQueue";
import { PLAYER_LOOK_PRESETS, type PlayerLookConfig, playerLookAttributes } from "./playerLook";
import {
  type ChangeMotion,
  motionForChange,
  usePrefersReducedMotion,
  useTrackChangeMotion,
  type WordStyle,
} from "./trackChangeMotion";
import { useAmbientMotion } from "./useAmbient";
import { type Layer, useLayers } from "./useLayers";
import { Visualizer } from "./visualizer/Visualizer";
import { useVisualChoice } from "./visualizer/visualChoice";
import { requiresArtwork } from "./visualizer/visuals";

// The audio surface (CORE-1143): an audio item has no picture, so the stage
// shows its artwork, title and linked Entities instead of a black <video>.
// Generic by invariant #1 — credits are grouped by the kind's fixed archetype,
// never by domain names: "person" credits form one line, "container" credits
// another, everything else a third, each in plugin declaration order. The
// artwork frame keeps its square footprint with a quiet fallback when the item
// has no artwork or it fails to load, so the layout never shifts.
// Now Playing (CORE-1637): inside a router the title links to the item's page
// and each credit to its Entity page; `children` (Up Next, the quality badge)
// sit under the words.
export const AudioStage = memo(function AudioStage({
  title,
  artworkURL,
  credits,
  queuePosition,
  queueIndex,
  queueTotal,
  queueItems,
  onPickQueueItem,
  videoRef,
  stream = null,
  trackKey = "",
  ambient = false,
  ambientIdle = false,
  lyrics = null,
  reason = "",
  mediaID = "",
  playlistPinned = false,
  look = PLAYER_LOOK_PRESETS.studio,
  words,
  children,
}: {
  title: string;
  artworkURL: string;
  credits: readonly MediaCredit[];
  /** "3 of 12" when the item plays from a queue. */
  queuePosition?: string;
  /** Zero-based position in the queue, when known. */
  queueIndex?: number;
  /** Total items in the queue, when known. */
  queueTotal?: number;
  /** Queue items for interactive segment scrubbing, when available. */
  queueItems?: readonly PlayQueueItem[];
  /** Called when the listener picks a track from the segment bar. */
  onPickQueueItem?: (item: PlayQueueItem) => void;
  /** The playing element and its stream, which the visualizer analyses. */
  videoRef?: RefObject<HTMLVideoElement | null>;
  stream?: PlaybackStream | null;
  /** Stable per item: picks the visual. */
  trackKey?: string;
  /** Ambient (OLED-safe) mode: black stage, no visual (CORE-3216). */
  ambient?: boolean;
  /** Ambient and idle: the card dims and drifts. */
  ambientIdle?: boolean;
  /** The lyrics view (CORE-1638): when set, the artwork moves left and the lyrics fill the right. */
  lyrics?: ReactNode;
  /** Why radio picked this item (CORE-2772), shown under its credits. */
  reason?: string;
  /** The playing item, whose page the title links to. */
  mediaID?: string;
  /** Whether the right-side Playlist drawer is pinned open beside the stage. */
  playlistPinned?: boolean;
  /** Per-library-type appearance configuration. */
  look?: PlayerLookConfig;
  /** Override track-change word animation mode (use "none" for static stories). */
  words?: WordStyle | "fade" | "none";
  /** Shown under the words: Up Next and the quality badge. */
  children?: ReactNode;
}) {
  const [failedURL, setFailedURL] = useState("");
  const showArtwork = !!artworkURL && failedURL !== artworkURL;
  const people = credits.filter((c) => c.archetype === "person" && c.title);
  const collections = credits.filter((c) => c.archetype === "container" && c.title);
  const others = credits.filter(
    (c) => c.archetype !== "person" && c.archetype !== "container" && c.title,
  );
  const linked = useInRouterContext();

  const changeKey = trackKey || title;
  const reducedMotion = usePrefersReducedMotion();
  const baseMotion = motionForChange(changeKey, useTrackChangeMotion(), reducedMotion);
  const wordsMode = words ?? baseMotion.words;
  const staticRender = wordsMode === "none";
  const motion: ChangeMotion = staticRender
    ? { words: "fade", art: "fade" }
    : { words: wordsMode, art: baseMotion.art };
  const cardRef = useRef<HTMLDivElement>(null);
  const artworkRef = useRef<HTMLDivElement>(null);
  useAmbientMotion(cardRef, ambient && ambientIdle, reducedMotion);

  const handleArtworkPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (e.pointerType !== "mouse" || reducedMotion) return;
    const el = artworkRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const nx = Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width));
    const ny = Math.min(1, Math.max(0, (e.clientY - rect.top) / rect.height));
    el.style.setProperty("--bf-tilt-x", `${((0.5 - ny) * 14).toFixed(2)}deg`);
    el.style.setProperty("--bf-tilt-y", `${((nx - 0.5) * 14).toFixed(2)}deg`);
    el.style.setProperty("--bf-tilt-x-n", ((0.5 - ny) * 7).toFixed(2));
    el.style.setProperty("--bf-tilt-y-n", ((nx - 0.5) * 7).toFixed(2));
    el.style.setProperty("--bf-glint-x", `${(nx * 100).toFixed(1)}%`);
    el.style.setProperty("--bf-glint-y", `${(ny * 100).toFixed(1)}%`);
    el.setAttribute("data-hovering", "true");
  };

  const handleArtworkPointerLeave = () => {
    const el = artworkRef.current;
    if (!el) return;
    el.removeAttribute("data-hovering");
    el.style.removeProperty("--bf-tilt-x");
    el.style.removeProperty("--bf-tilt-y");
    el.style.removeProperty("--bf-tilt-x-n");
    el.style.removeProperty("--bf-tilt-y-n");
    el.style.removeProperty("--bf-glint-x");
    el.style.removeProperty("--bf-glint-y");
  };

  const position = queuePosition ?? "";
  const queueProgress = resolveQueueProgress(position, queueIndex, queueTotal);
  const interactiveSegments = Boolean(
    queueProgress &&
      queueProgress.total <= 24 &&
      queueItems &&
      onPickQueueItem &&
      queueItems.length === queueProgress.total,
  );
  const peopleKey = creditGroupKey(people);
  const collectionsKey = creditGroupKey(collections);
  const othersKey = creditGroupKey(others);

  // Key artist, album/categories and title independently so unchanged
  // Artist and Album lines stay rock-steady across tracks in the same album.
  const peopleLayers = useLayers(peopleKey, people, META_LEAVE_MS, undefined, 1);
  const collectionsLayers = useLayers(collectionsKey, collections, META_LEAVE_MS, undefined, 1);
  const othersLayers = useLayers(othersKey, others, META_LEAVE_MS, undefined, 1);
  const titleLayers = useLayers(changeKey, { title, mediaID, reason }, META_LEAVE_MS, undefined, 1);
  const art = showArtwork ? artworkURL : "";
  // Share successfully decoded images by album key, but pass the current URL
  // so another track can recover from a failed request.
  const artKey = artworkKey(art);
  const visualChoice = useVisualChoice();

  return (
    <div
      className={
        "bf-audio-stage" +
        (ambient ? " is-ambient" : "") +
        (ambient && ambientIdle ? " is-ambient-idle" : "")
      }
      data-playlist-pinned={playlistPinned ? "true" : undefined}
      data-words={staticRender ? "none" : undefined}
      {...playerLookAttributes(look)}
    >
      <div aria-hidden="true" className="bf-audio-backdrop">
        <ArtworkLayers url={art} leaveMs={BACKDROP_LEAVE_MS} immediate={staticRender} />
      </div>
      {/* The pinned Oscillux visualizer (CORE-1309). Visual effects come only
          from Oscillux (ADR-0228); the slot stays empty where it cannot draw,
          and when the viewer turns it off (CORE-2814). */}
      <div aria-hidden="true" className="bf-audio-visualizer" data-visualizer-slot="">
        {videoRef &&
          visualChoice !== "off" &&
          !ambient &&
          !reducedMotion &&
          (art || !requiresArtwork(visualChoice)) && (
            <Visualizer
              videoRef={videoRef}
              stream={stream}
              trackKey={trackKey || title}
              visualKey={artKey || trackKey || title}
              choice={visualChoice}
              artworkURL={art}
            />
          )}
      </div>
      <div ref={cardRef} className={`bf-audio-card${lyrics ? " has-lyrics" : ""}`}>
        {look.showArtwork && (
          <div
            ref={artworkRef}
            className="bf-audio-artwork"
            data-art={motion.art}
            onPointerMove={handleArtworkPointerMove}
            onPointerLeave={handleArtworkPointerLeave}
          >
            <ArtworkLayers
              url={art}
              leaveMs={ART_LEAVE_MS}
              onError={setFailedURL}
              placeholder
              immediate={staticRender}
            />
            <span className="bf-audio-art-sheen" aria-hidden="true" />
          </div>
        )}
        <div className="bf-audio-info">
          {/* One polite region: each incoming item is announced once, as whole
            words; leaving words and per-letter pieces are hidden from it. */}
          <div className="bf-audio-meta" data-words={wordsMode} aria-live="polite">
            {look.showQueueProgress && (position || queueProgress) && (
              <div className="bf-audio-position-row flex items-center gap-2.5">
                {position && (
                  <Line
                    beat={0}
                    wrapperClassName={interactiveSegments ? "sr-only" : undefined}
                    className={`bf-audio-position${interactiveSegments ? " sr-only" : ""}`}
                  >
                    {position}
                  </Line>
                )}
                {queueProgress && (
                  <QueueProgressBar
                    index={queueProgress.index}
                    total={queueProgress.total}
                    label={position}
                    items={queueItems}
                    onPick={onPickQueueItem}
                  />
                )}
              </div>
            )}
            {renderOrderedMetaSlots({
              fieldOrder: look.fieldOrder,
              artistNode:
                look.showArtist && peopleLayers.length > 0 ? (
                  <MetaSlot key="artist" layers={peopleLayers}>
                    {(list, leaving) =>
                      list.length > 0 ? (
                        <Line beat={1} className="bf-audio-people">
                          <Credits credits={list} separator=", " linked={linked && !leaving} />
                        </Line>
                      ) : null
                    }
                  </MetaSlot>
                ) : null,
              albumNode:
                (look.showAlbum && collectionsLayers.length > 0) || othersLayers.length > 0 ? (
                  <div key="album" className="contents">
                    {look.showAlbum && collectionsLayers.length > 0 && (
                      <MetaSlot layers={collectionsLayers}>
                        {(list, leaving) =>
                          list.length > 0 ? (
                            <Line beat={2} className="bf-audio-collections">
                              <Credits credits={list} separator=" · " linked={linked && !leaving} />
                            </Line>
                          ) : null
                        }
                      </MetaSlot>
                    )}
                    {othersLayers.length > 0 && (
                      <MetaSlot layers={othersLayers}>
                        {(list, leaving) =>
                          list.length > 0 ? (
                            <Line beat={2} className="bf-audio-others">
                              <Credits credits={list} separator=" · " linked={linked && !leaving} />
                            </Line>
                          ) : null
                        }
                      </MetaSlot>
                    )}
                  </div>
                ) : null,
              titleNode: (
                <MetaSlot key="title" layers={titleLayers} layerClass="bf-audio-meta-layer">
                  {(m, leaving) => (
                    <>
                      <Line
                        beat={3}
                        className="bf-audio-title"
                        spoken={
                          !leaving && !staticRender && splitsLetters(m.title, motion)
                            ? m.title
                            : undefined
                        }
                        // A held title never links to the next item, and an empty one is no link.
                        to={
                          linked && !leaving && m.mediaID && m.title
                            ? mediaPath("media", m.mediaID)
                            : undefined
                        }
                      >
                        {leaving || staticRender ? (
                          m.title
                        ) : (
                          <Letters text={m.title} motion={motion} />
                        )}
                      </Line>
                      {m.reason && (
                        <Line beat={3} className="bf-audio-reason">
                          {m.reason}
                        </Line>
                      )}
                    </>
                  )}
                </MetaSlot>
              ),
            })}
          </div>
          {children && <div className="bf-audio-details">{children}</div>}
        </div>
        {lyrics && <div className="bf-audio-lyrics">{lyrics}</div>}
      </div>
    </div>
  );
});

function renderOrderedMetaSlots({
  fieldOrder,
  artistNode,
  albumNode,
  titleNode,
}: {
  fieldOrder: PlayerLookConfig["fieldOrder"];
  artistNode: ReactNode;
  albumNode: ReactNode;
  titleNode: ReactNode;
}) {
  switch (fieldOrder) {
    case "title-artist-album":
      return (
        <>
          {titleNode}
          {artistNode}
          {albumNode}
        </>
      );
    case "album-artist-title":
      return (
        <>
          {albumNode}
          {artistNode}
          {titleNode}
        </>
      );
    default:
      return (
        <>
          {artistNode}
          {albumNode}
          {titleNode}
        </>
      );
  }
}

// Track-change motion (CORE-2218). The durations match the CSS transitions in
// player-deferred.css; the outgoing layer is dropped once its animation ends.
const ART_LEAVE_MS = 700;
const BACKDROP_LEAVE_MS = 900;
const META_LEAVE_MS = 320;

function creditGroupKey(credits: readonly MediaCredit[]): string {
  return credits.map((credit) => `${credit.entityID}\0${credit.title}`).join("\n");
}

function resolveQueueProgress(
  queuePosition: string,
  queueIndex?: number,
  queueTotal?: number,
): { index: number; total: number } | null {
  if (
    typeof queueIndex === "number" &&
    typeof queueTotal === "number" &&
    queueTotal >= 2 &&
    queueIndex >= 0 &&
    queueIndex < queueTotal
  ) {
    return { index: queueIndex, total: queueTotal };
  }
  const match = /^(\d+)\D+(\d+)$/.exec(queuePosition.trim());
  if (!match) return null;
  const index = Number(match[1]) - 1;
  const total = Number(match[2]);
  if (!Number.isInteger(index) || !Number.isInteger(total) || total < 2) return null;
  if (index < 0 || index >= total) return null;
  return { index, total };
}

const MAX_QUEUE_SEGMENTS = 60;
const DENSE_QUEUE_SEGMENTS_AFTER = 24;
const MIN_SEGMENT_WIDTH = 24; // Matches the button minimum in player-deferred.css.

// The mean gets one share, so a missing runtime uses the default flex-grow
// of 1. Flexbox gives short tracks their minimum before sharing the rest.
function segmentWeights(items: readonly PlayQueueItem[]) {
  const durations = items.map(({ durationSeconds: seconds }) =>
    seconds && seconds > 0 && Number.isFinite(seconds) ? seconds : 0,
  );
  const known = durations.filter((seconds) => seconds > 0);
  if (!known.length) return undefined;
  const mean = known.reduce((sum, seconds) => sum + seconds, 0) / known.length;
  return durations.map((seconds) => (seconds ? seconds / mean : undefined));
}

function QueueProgressBar({
  index,
  total,
  label,
  items,
  onPick,
}: {
  index: number;
  total: number;
  label?: string;
  items?: readonly PlayQueueItem[];
  onPick?: (item: PlayQueueItem) => void;
}) {
  const [hoverIndex, setHoverIndex] = useState<number | null>(null);
  const barRef = useRef<HTMLDivElement>(null);

  const interactive = Boolean(items && onPick && items.length === total);
  const [available, setAvailable] = useState<number | null>(null);
  const restoreFocus = useRef(false);
  // Both interactive views fill the same flex slot. Measuring that slot keeps
  // opening the drawer from squeezing individual controls below 24 CSS px.
  useEffect(() => {
    const bar = barRef.current;
    if (!interactive || !bar || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (!entry?.contentRect.width) return;
      const willSegment =
        total <= MAX_QUEUE_SEGMENTS && total * MIN_SEGMENT_WIDTH <= entry.contentRect.width;
      restoreFocus.current =
        willSegment !== (bar.getAttribute("role") === "group") &&
        bar.contains(document.activeElement);
      setAvailable(entry.contentRect.width);
    });
    observer.observe(bar);
    return () => observer.disconnect();
  }, [interactive, total]);

  const segmented =
    total <= MAX_QUEUE_SEGMENTS &&
    (!interactive || available === null || total * MIN_SEGMENT_WIDTH <= available);
  useLayoutEffect(() => {
    const bar = barRef.current;
    if (!restoreFocus.current || !bar) return;
    restoreFocus.current = false;
    if (document.activeElement !== document.body && document.activeElement !== bar) return;
    const target = segmented ? bar.querySelector<HTMLButtonElement>("button:enabled") : bar;
    target?.focus({ preventScroll: true });
  }, [segmented]);

  if (segmented) {
    const dense = total > DENSE_QUEUE_SEGMENTS_AFTER ? "true" : undefined;
    const weights = items?.length === total ? segmentWeights(items) : undefined;
    if (interactive && items && onPick) {
      return (
        <div
          ref={barRef}
          className="bf-audio-queue-segments"
          data-dense={dense}
          role="group"
          aria-label={label || undefined}
        >
          {items.map((item, i) => {
            const state = i < index ? "before" : i === index ? "now" : "next";
            const tip = `${i + 1} · ${item.title}`;
            return (
              <button
                key={`${item.id}-${i}`}
                type="button"
                className="bf-audio-queue-segment-btn"
                style={{ flexGrow: weights?.[i] }}
                data-state={state}
                aria-label={tip}
                aria-current={state === "now" ? "true" : undefined}
                disabled={state === "now"}
                onClick={() => {
                  if (state !== "now") onPick(item);
                }}
              >
                <span className="bf-audio-queue-segment" data-state={state} />
                <span className="bf-audio-queue-tip" aria-hidden="true">
                  {tip}
                </span>
              </button>
            );
          })}
        </div>
      );
    }
    return (
      <div className="bf-audio-queue-segments" data-dense={dense} aria-hidden="true">
        {Array.from({ length: total }, (_, i) => (
          <span
            key={i}
            className="bf-audio-queue-segment"
            style={{ flexGrow: weights?.[i] }}
            data-state={i < index ? "before" : i === index ? "now" : "next"}
          />
        ))}
      </div>
    );
  }

  const pct = ((index + 1) / total) * 100;
  if (!interactive || !items || !onPick) {
    return (
      <div className="bf-audio-queue-bar" aria-hidden="true">
        <div className="bf-audio-queue-bar-fill" style={{ width: `${pct}%` }} />
      </div>
    );
  }

  const activeHoverIndex =
    hoverIndex !== null && hoverIndex >= 0 && hoverIndex < total ? hoverIndex : null;
  const hoveredItem = activeHoverIndex !== null ? items[activeHoverIndex] : undefined;
  const hoverLeft =
    activeHoverIndex !== null ? `${((activeHoverIndex + 0.5) / total) * 100}%` : undefined;

  const indexFromClientX = (clientX: number): number | null => {
    if (!Number.isFinite(clientX)) return null;
    const el = barRef.current;
    if (!el) return null;
    const rect = el.getBoundingClientRect();
    if (!(rect.width > 0)) return null;
    return Math.max(
      0,
      Math.min(total - 1, Math.floor(((clientX - rect.left) / rect.width) * total)),
    );
  };

  return (
    <div
      ref={barRef}
      className="bf-audio-queue-bar-interactive"
      role="slider"
      tabIndex={0}
      aria-label={label || "Queue position"}
      aria-valuemin={1}
      aria-valuemax={total}
      aria-valuenow={index + 1}
      aria-valuetext={`${index + 1} · ${items[index]?.title ?? ""}`}
      onPointerMove={(e) => {
        const next = indexFromClientX(e.clientX);
        if (next !== null) setHoverIndex(next);
      }}
      onPointerLeave={() => setHoverIndex(null)}
      onClick={(e) => {
        const fromPointer =
          e.detail === 0 && e.clientX === 0 && e.clientY === 0 && activeHoverIndex !== null
            ? activeHoverIndex
            : indexFromClientX(e.clientX);
        const pickedIndex = fromPointer ?? activeHoverIndex;
        if (pickedIndex !== null && pickedIndex !== index) {
          const item = items[pickedIndex];
          if (item) onPick(item);
        }
      }}
      onKeyDown={(e) => {
        if (e.key === "ArrowLeft") {
          e.preventDefault();
          if (index > 0) {
            const item = items[index - 1];
            if (item) onPick(item);
          }
        } else if (e.key === "ArrowRight") {
          e.preventDefault();
          if (index < total - 1) {
            const item = items[index + 1];
            if (item) onPick(item);
          }
        }
      }}
    >
      <div className="bf-audio-queue-bar" aria-hidden="true">
        <div className="bf-audio-queue-bar-fill" style={{ width: `${pct}%` }} />
        {hoveredItem && hoverLeft && (
          <div className="bf-audio-queue-bar-hover" style={{ left: hoverLeft }} />
        )}
      </div>
      {hoveredItem && activeHoverIndex !== null && hoverLeft && (
        <span className="bf-audio-queue-tip" aria-hidden="true" style={{ left: hoverLeft }}>
          {`${activeHoverIndex + 1} · ${hoveredItem.title}`}
        </span>
      )}
    </div>
  );
}

function MetaSlot<T>({
  layers,
  layerClass = "bf-audio-slot-layer",
  children,
}: {
  layers: readonly Layer<T>[];
  layerClass?: string;
  children: (value: T, leaving: boolean) => ReactNode;
}) {
  return (
    <div className="bf-audio-slot">
      {layers.map(({ id, value, leaving }) => (
        <div
          key={id}
          className={layerClass}
          data-state={leaving ? "out" : "in"}
          aria-hidden={leaving || undefined}
        >
          {children(value, leaving)}
        </div>
      ))}
    </div>
  );
}

// One line of words. Its wrapper is the mask a wipe sweeps and the frame a
// flap rolls in; the beat orders the arrival top-to-bottom: queue position,
// who made it, what it belongs to, and the song title (CORE-2331).
// A line drawn letter by letter is read from `spoken`, a visually hidden copy,
// and its letters are hidden from assistive technology. A linked line keeps
// the spoken copy inside its link, so the link has a name.
function Line({
  beat,
  className,
  wrapperClassName,
  spoken,
  to,
  children,
}: {
  beat: number;
  className: string;
  wrapperClassName?: string;
  spoken?: string;
  to?: string;
  children: ReactNode;
}) {
  const lineClass = wrapperClassName ? `bf-audio-line ${wrapperClassName}` : "bf-audio-line";
  if (to) {
    return (
      <div className={lineClass} style={{ "--bf-line": beat } as CSSProperties}>
        <p className={className}>
          <Link to={to} className="bf-audio-link" aria-label={spoken}>
            <span aria-hidden={spoken ? true : undefined}>{children}</span>
          </Link>
        </p>
      </div>
    );
  }
  return (
    <div className={lineClass} style={{ "--bf-line": beat } as CSSProperties}>
      {spoken && <span className="sr-only">{spoken}</span>}
      <p className={className} aria-hidden={spoken ? true : undefined}>
        {children}
      </p>
    </div>
  );
}

// A credit line: each credit links to its Entity page when it names one.
function Credits({
  credits,
  separator,
  linked,
}: {
  credits: readonly MediaCredit[];
  separator: string;
  linked: boolean;
}) {
  if (!linked) return credits.map((credit) => credit.title).join(separator);
  return credits.map((credit, index) => (
    <span key={`${credit.entityID}-${index}`}>
      {index > 0 && separator}
      {credit.entityID ? (
        <Link to={`/entity/${encodeURIComponent(credit.entityID)}`} className="bf-audio-link">
          {credit.title}
        </Link>
      ) : (
        credit.title
      )}
    </span>
  ));
}

/** Titles longer than this rise as one line; per-letter motion would cost frames. */
const MAX_LETTERS = 80;

/** Whether the title is drawn letter by letter for this change. */
function splitsLetters(text: string, motion: ChangeMotion): boolean {
  return (
    (motion.words === "rise" || motion.words === "flap") && graphemes(text).length <= MAX_LETTERS
  );
}

// The title split into letters for the per-letter styles; words stay unbroken
// so the title wraps where the plain text would.
function Letters({ text, motion }: { text: string; motion: ChangeMotion }) {
  if (!splitsLetters(text, motion)) return text;
  let index = 0;
  return (
    <span className="bf-audio-letters">
      {text.split(/(\s+)/).map((word, w) => {
        if (!word) return null;
        if (/^\s+$/.test(word)) return word;
        return (
          <span key={w} className="bf-audio-word">
            {graphemes(word).map((letter, l) => (
              <span
                key={l}
                className="bf-audio-char"
                style={{ "--bf-char": index++ } as CSSProperties}
              >
                {letter}
              </span>
            ))}
          </span>
        );
      })}
    </span>
  );
}

function graphemes(text: string): string[] {
  if (typeof Intl !== "undefined" && "Segmenter" in Intl) {
    return [...new Intl.Segmenter(undefined, { granularity: "grapheme" }).segment(text)].map(
      (s) => s.segment,
    );
  }
  return Array.from(text);
}

// The artwork transition: the incoming image waits, hidden, until it has
// loaded and decoded, then settles in over the outgoing one, which stays
// underneath until then so the frame never flashes empty. With `placeholder`
// an item without artwork transitions to the audio placeholder the same way
// (CORE-2332); without it, no artwork fades the old one out.
function ArtworkLayers({
  url,
  leaveMs,
  onError,
  placeholder = false,
  immediate = false,
}: {
  url: string;
  leaveMs: number;
  onError?: (url: string) => void;
  placeholder?: boolean;
  immediate?: boolean;
}) {
  // Tracks of one album carry their own artwork URLs for the same picture; the
  // ?v= token is a content hash, so the same picture keeps its layer (and its
  // first URL, so nothing reloads) instead of crossfading to itself.
  const key = artworkKey(url) || (placeholder ? PLACEHOLDER_KEY : "");
  const [first, setFirst] = useState({ key, url });
  if (first.key !== key) setFirst({ key, url });
  const src = first.key === key ? first.url : url;
  const [shown, setShown] = useState<ReadonlySet<number>>(() => new Set());
  // A further change cancels an unfinished one: only the latest outgoing picture stays.
  const layers = useLayers(key, src, leaveMs, (id) => immediate || shown.has(id), 1);
  // A cached image can load before the hidden starting state is painted;
  // revealing it a frame later keeps the settle-in animation.
  const reveal = (id: number) =>
    requestAnimationFrame(() => requestAnimationFrame(() => setShown((s) => new Set(s).add(id))));
  // The swap waits for the decoded picture, so it never paints half-decoded.
  const loaded = (id: number, img: HTMLImageElement) => {
    if (immediate) return;
    if (typeof img.decode !== "function") return reveal(id);
    img.decode().then(
      () => reveal(id),
      () => reveal(id),
    );
  };
  const ready = immediate || layers.every((l) => l.leaving || shown.has(l.id));
  return layers.map(({ id, value, leaving }) => {
    // A layer that never loaded has nothing to show on its way out.
    if (leaving && !immediate && !shown.has(id)) return null;
    let state = immediate || shown.has(id) ? "in" : "pending";
    if (leaving) state = ready ? "out" : "under";
    if (!value) {
      return <PlaceholderLayer key={id} state={state} onMount={() => reveal(id)} />;
    }
    return (
      <img
        key={id}
        className="bf-audio-art-layer"
        src={value}
        alt=""
        data-state={state}
        onLoad={(event) => loaded(id, event.currentTarget)}
        onError={() => !leaving && onError?.(value)}
      />
    );
  });
}

const PLACEHOLDER_KEY = "placeholder";

// The quiet frame an item without artwork shows: nothing to load, so it is
// ready as soon as it is drawn.
function PlaceholderLayer({ state, onMount }: { state: string; onMount: () => void }) {
  useEffect(() => {
    onMount();
  }, []);
  return (
    <div className="bf-audio-art-layer bf-audio-art-placeholder" data-state={state}>
      <Music aria-hidden="true" strokeWidth={1.5} className="bf-audio-art-glyph" />
    </div>
  );
}

// The picture an artwork URL names: its slot and content token when it has one
// (/api/media/artwork/<media>/<slot>?v=<hash>), else the URL itself.
export function artworkKey(url: string): string {
  if (!url) return "";
  try {
    const parsed = new URL(url, "http://local");
    const v = parsed.searchParams.get("v");
    return v ? `${parsed.pathname.split("/").pop()}?v=${v}` : url;
  } catch {
    return url;
  }
}

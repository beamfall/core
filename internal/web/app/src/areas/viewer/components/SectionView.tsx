import { ChevronLeft, ChevronRight } from "lucide-react";
import {
  type ReactNode,
  type Ref,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link } from "react-router";
import { displayString } from "@/lib/display";
import type { Section, SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import { isRankedShelf, rankShelfItems } from "../lib/containerPage";
import { SECTION_GRID_CAP } from "../lib/sections";
import type { HomeLibrarySeeAllState, SeeAllContext } from "../lib/seeall";
import { playQueueOf, sectionQueue } from "../lib/watchQueue";
import { MediaItemCard } from "./MediaItemCard";
import { useVirtualGrid, VIRTUAL_GRID_MIN_ITEMS } from "./useVirtualGrid";

/** A See-All target: the route plus the navigation state carrying the Source context. */
export interface SeeAllTarget {
  href: string;
  state: SeeAllContext | HomeLibrarySeeAllState | null;
}

// One rendered Section (shelf / grid / list / info), ported from the vanilla
// buildSection (app.js). Hero and filter-bar are handled elsewhere (Hero.tsx /
// FilterBar.tsx). A heading plus a row/grid of item cards; shelves carry a
// trailing "See all" affordance that opens the full Source as a paged grid.
//
// A large `grid` Section is windowed (useVirtualGrid) — only the rows
// intersecting the viewport mount, padded above/below with spacer rows so the
// scroll height stays correct. Windowing engages only past VIRTUAL_GRID_MIN_ITEMS
// (the vanilla threshold); smaller grids and shelves/stacks render plainly. No
// virtualization dependency is added — the hook measures the live grid geometry.
export function SectionView({
  section,
  items: served,
  libraryStyle,
  spotlight,
  seeAll,
  navigationID,
  playOnActivate = section.kind === "list",
  showPlayButton = false,
  nameContainer = true,
  intrinsicArtwork = false,
  headingLevel = "h2",
  controls,
  gridStatus,
  sectionRef,
  priorityCount = 0,
  busy = false,
}: {
  section: Section;
  items: SourceItem[];
  libraryStyle?: import("./LibraryStage").LibraryKind;
  spotlight?: boolean;
  /** When set (shelves), renders the See-All affordance to this target. */
  seeAll?: SeeAllTarget;
  navigationID?: string;
  /** Cards start playback on activation, which is the default for list Sections. */
  playOnActivate?: boolean;
  /** Child Media open detail and have a separate Play button. */
  showPlayButton?: boolean;
  /** Cards name the container holding their item; false inside a container's page (CORE-2524). */
  nameContainer?: boolean;
  intrinsicArtwork?: boolean;
  headingLevel?: "h2" | "h3";
  controls?: ReactNode;
  gridStatus?: string;
  sectionRef?: Ref<HTMLElement>;
  /** Number of leading cards in this section to mark high-priority (`fetchPriority="high"` + `loading="eager"`). */
  priorityCount?: number;
  /** Keep previous items dimmed while a filter/sort/lens refetch is in flight. */
  busy?: boolean;
}) {
  const displayLocale = useDisplayLocale();
  const gridRef = useRef<HTMLUListElement | null>(null);
  // A catalog shelf reads in progress first, never in plain title order
  // (CORE-2512); grids and See All keep the server's order.
  const ranked = isRankedShelf(section);
  const items = useMemo(() => (ranked ? rankShelfItems(served) : served), [ranked, served]);

  // Layout per kind (the design-system Section renderers): shelf is a horizontal
  // scroll rail; grid is a responsive poster grid; list/info are dense vertical
  // stacked rows. The treatments live in chrome.css under [data-register].
  const isGrid = section.kind !== "shelf" && section.kind !== "list" && section.kind !== "info";
  const containerClass =
    section.kind === "shelf"
      ? "bf-shelf"
      : section.kind === "list" || section.kind === "info"
        ? "bf-stack"
        : "bf-grid";

  const virtualize = isGrid && items.length > VIRTUAL_GRID_MIN_ITEMS;
  const window = useVirtualGrid({
    gridRef,
    itemCount: items.length,
    enabled: virtualize,
    variableRows: isGrid ? items : undefined,
  });

  // The visible slice: the whole set unless windowing produced a range.
  const start = window ? window.startIndex : 0;
  const end = window ? window.endIndex : items.length;
  const visible = window ? items.slice(start, end) : items;
  const sourceKind = section.source?.kind;
  const queue = useMemo(() => sectionQueue(sourceKind, items), [sourceKind, items]);
  const repeated = useMemo(() => repeatedTitles(items), [items]);
  const title = displayString(section.title, displayLocale);
  const [selected, setSelected] = useState("");
  const picks = useMemo(() => {
    const choices: SourceItem[] = [];
    if (spotlight && libraryStyle) {
      for (const item of items) {
        if (!item.locked && (item.kind === "media" || item.kind === "entity")) choices.push(item);
        if (choices.length === 8) break;
      }
    }
    return choices;
  }, [spotlight, libraryStyle, items]);
  const chosen = picks.findIndex((item) => item.id === selected);
  useEffect(() => {
    if (!busy && selected && chosen < 0) setSelected("");
  }, [busy, selected, chosen]);
  const listening =
    libraryStyle === "music" || libraryStyle === "audiobook" || libraryStyle === "podcasts";
  const resume =
    listening || libraryStyle === "filmtv"
      ? picks.findIndex(
          (item) => !item.engagement?.completed && (item.engagement?.positionSeconds ?? 0) > 0,
        )
      : -1;
  const index = chosen >= 0 ? chosen : Math.max(resume, 0);
  const pick = picks[index];

  return (
    <section ref={sectionRef} className="bf-section flex flex-col gap-3">
      {pick && libraryStyle && (
        <ul className="mb-3 list-none" aria-label={title}>
          <MediaItemCard
            item={pick}
            queue={queue ?? playQueueOf([pick])}
            priority
            stage={{
              focus: navigationID
                ? { navigation: navigationID, section: `spotlight:${section.id}`, item: pick.id }
                : undefined,
              kind: libraryStyle,
              label: title,
              index,
              total: picks.length,
              move: (offset) =>
                setSelected(picks[(index + offset + picks.length) % picks.length].id),
            }}
          />
        </ul>
      )}
      <SectionHeading
        title={title}
        level={headingLevel}
        seeAll={section.kind === "shelf" || items.length >= SECTION_GRID_CAP ? seeAll : undefined}
      />
      {controls}
      <ShelfFrame enabled={section.kind === "shelf"} railRef={gridRef}>
        <ul
          ref={gridRef}
          className={cn(containerClass, busy && "opacity-60 transition-opacity")}
          aria-busy={busy || undefined}
          aria-label={title}
        >
          {window && window.topPad > 0 && (
            <li
              aria-hidden
              role="presentation"
              className="bf-grid-spacer"
              style={{ gridColumn: "1 / -1", height: `${window.topPad}px` }}
            />
          )}
          {visible.map((item, offset) => {
            const index = start + offset;
            return (
              <MediaItemCard
                key={`${item.id}-${index}`}
                item={item}
                display={
                  (libraryStyle === "archive" || libraryStyle === "photos") && !isGrid
                    ? "thumbnail"
                    : undefined
                }
                posInSet={index + 1}
                setSize={items.length}
                queue={queue ?? playQueueOf([item])}
                playOnActivate={!showPlayButton && playOnActivate}
                showPlayButton={showPlayButton}
                showYear={showsYear(item, repeated)}
                nameContainer={nameContainer}
                intrinsicArtwork={intrinsicArtwork}
                quickPlay={containerClass !== "bf-stack"}
                continueWatching={section.source?.kind === "continue-watching"}
                priority={index < priorityCount}
                focusAnchor={
                  navigationID
                    ? {
                        navigation: navigationID,
                        section: section.id,
                        item: item.id,
                      }
                    : undefined
                }
              />
            );
          })}
          {window && window.bottomPad > 0 && (
            <li
              aria-hidden
              role="presentation"
              className="bf-grid-spacer"
              style={{ gridColumn: "1 / -1", height: `${window.bottomPad}px` }}
            />
          )}
        </ul>
      </ShelfFrame>
      {gridStatus && (
        <p role="status" className="text-sm text-[var(--text-secondary)]">
          {gridStatus}
        </p>
      )}
    </section>
  );
}

// The See-All link sits beside the heading, not in it, so the heading reads as its
// title alone. The link is named with that title: a page has one per shelf.
export function SectionHeading({
  title,
  level: Heading = "h2",
  seeAll,
}: {
  title: string;
  level?: "h2" | "h3";
  seeAll?: SeeAllTarget;
}) {
  const t = useT();
  const id = useId();
  return (
    <div className="bf-section-title">
      <Heading id={`${id}-title`}>{title}</Heading>
      {seeAll && (
        <Link
          id={`${id}-all`}
          to={seeAll.href}
          state={seeAll.state}
          aria-labelledby={`${id}-all ${id}-title`}
          className="bf-see-all"
        >
          {t("seeAll")}
          <ChevronRight aria-hidden className="size-4" />
        </Link>
      )}
    </div>
  );
}

// A shelf's edge fade and arrow buttons (CWEB-12): the rail clips at the viewport
// edge, so each overflowing side fades out and offers a button that scrolls by
// nearly one rail width. Pointer affordance only; keyboard users already move
// through the cards, so the buttons stay out of the tab order.
export function ShelfFrame({
  enabled,
  railRef,
  children,
}: {
  enabled: boolean;
  railRef: React.RefObject<HTMLUListElement | null>;
  children: ReactNode;
}) {
  const t = useT();
  const [more, setMore] = useState({ prev: false, next: false });
  const measure = useCallback(() => {
    const rail = railRef.current;
    if (!rail) return;
    // scrollLeft runs negative from the inline start in a right-to-left document (CORE-2106).
    const offset = Math.abs(rail.scrollLeft);
    const prev = offset > 4;
    const next = offset + rail.clientWidth < rail.scrollWidth - 4;
    setMore((m) => (m.prev === prev && m.next === next ? m : { prev, next }));
  }, [railRef]);
  useEffect(() => {
    const rail = railRef.current;
    if (!enabled || !rail) return;
    measure();
    rail.addEventListener("scroll", measure, { passive: true });
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(measure);
    observer?.observe(rail);
    return () => {
      rail.removeEventListener("scroll", measure);
      observer?.disconnect();
    };
  }, [enabled, railRef, measure]);
  if (!enabled) return <>{children}</>;
  const scroll = (dir: 1 | -1) => {
    const rail = railRef.current;
    if (!rail) return;
    const inline = getComputedStyle(rail).direction === "rtl" ? -1 : 1;
    rail.scrollBy({ left: inline * dir * rail.clientWidth * 0.85, behavior: "smooth" });
  };
  return (
    <div className="bf-shelf-frame" data-more-prev={more.prev} data-more-next={more.next}>
      {children}
      <button
        type="button"
        tabIndex={-1}
        className="bf-shelf-arrow"
        data-dir="prev"
        aria-label={t("shelfScrollPrev")}
        hidden={!more.prev}
        onClick={() => scroll(-1)}
      >
        <ChevronLeft aria-hidden className="size-5" />
      </button>
      <button
        type="button"
        tabIndex={-1}
        className="bf-shelf-arrow"
        data-dir="next"
        aria-label={t("shelfScrollNext")}
        hidden={!more.next}
        onClick={() => scroll(1)}
      >
        <ChevronRight aria-hidden className="size-5" />
      </button>
    </div>
  );
}

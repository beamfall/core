import type { ReactNode } from "react";
import { useEffect, useMemo, useRef } from "react";
import { NavLink, useLocation } from "react-router";
import { useT } from "@/lib/i18n";
import { type LibraryPivotPath, pivotOfPath, writeLibraryPivot } from "@/lib/libraryPivot";
import { nodePath } from "@/lib/nodePath";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { useLibraryHasFavorites } from "../lib/favorites";
import { useIsFeedLibrary, useLibraryHasFeeds } from "../lib/feeds";
import { useIsKaraokeLibrary } from "../lib/karaoke";
import { useIsPlacesLibrary } from "../lib/places";
import { useTimelineField } from "../lib/timeline";
import { LibraryMark, libraryKind } from "./LibraryStage";

// The pivots under a Library's name (CORE-2437): Recommended (the plugin's hub
// Layout), Library (the full browse), Collections and Categories. Each is a
// link with its own address, so a pivot can be shared and reached with Back;
// NavLink marks the open one with aria-current="page", which also drives its
// selected look. The pivot shown is remembered per Library (CORE-2826), so the
// sidebar can reopen it.
const PIVOTS: { path: LibraryPivotPath; label: StringKey }[] = [
  { path: "", label: "libraryPivotRecommended" },
  { path: "/all", label: "libraryPivotLibrary" },
  { path: "/collections", label: "libraryPivotCollections" },
  { path: "/categories", label: "libraryPivotCategories" },
];

// A karaoke Library opens on its Songbook (CORE-3362): search, the singers and
// the rotation in one place, in place of Recommended and the full browse.
// Collections and Categories stay as the secondary ways in.
const KARAOKE_PIVOTS: { path: LibraryPivotPath; label: StringKey }[] = [
  { path: "", label: "karaokeSongbookPivot" },
  { path: "/collections", label: "libraryPivotCollections" },
  { path: "/categories", label: "libraryPivotCategories" },
];

// A Library with a Timeline (CORE-2985), Photos among them, leads with it:
// the full browse opens on the Timeline there, so its pivot is named for it
// and comes before Recommended.
const TIMELINE_PIVOTS: { path: LibraryPivotPath; label: StringKey }[] = [
  { path: "/all", label: "libraryBrowseSortTimeline" },
  { path: "", label: "libraryPivotRecommended" },
  { path: "/collections", label: "libraryPivotCollections" },
  { path: "/categories", label: "libraryPivotCategories" },
];

// Following (CORE-2957) lists the Library's followed feeds. It shows in a
// podcast Library from the start, so a fresh household can reach the follow
// form (CORE-3036), and in any other Library once it has a followed feed. The
// wire has no per-Library "can follow feeds" signal yet, so the plugin stands
// in for it.
const FEEDS_PIVOT: { path: LibraryPivotPath; label: StringKey } = {
  path: "/feeds",
  label: "feedsPivot",
};

// Favorites (CORE-2992) lists what the viewer favourited in this Library, the
// Photos "Favourites" album among them. It shows once there is one, the same
// way Following does, so a Library with none keeps its pivot row unchanged.
const FAVORITES_PIVOT: { path: LibraryPivotPath; label: StringKey } = {
  path: "/favorites",
  label: "libraryPivotFavorites",
};

// Places (CORE-2993) lists a Photos Library's places by country and city. Only
// the photos plugin declares places, so only its Libraries show the pivot.
const PLACES_PIVOT: { path: LibraryPivotPath; label: StringKey } = {
  path: "/places",
  label: "libraryPivotPlaces",
};

export function LibraryPivots({ nodeID, libraryID }: { nodeID: string; libraryID: string }) {
  const { pathname } = useLocation();
  const hasFeeds = useLibraryHasFeeds(libraryID);
  const feedLibrary = useIsFeedLibrary(libraryID);
  const onFeeds = pivotOfPath(pathname) === FEEDS_PIVOT.path;
  const karaoke = useIsKaraokeLibrary(libraryID);
  const timeline = !!useTimelineField(libraryID);
  const base = karaoke ? KARAOKE_PIVOTS : timeline ? TIMELINE_PIVOTS : PIVOTS;
  const hasFavorites = useLibraryHasFavorites(libraryID);
  const onFavorites = pivotOfPath(pathname) === FAVORITES_PIVOT.path;
  const hasPlaces = useIsPlacesLibrary(libraryID);
  const pivots = useMemo(
    () => [
      ...base.slice(0, 1),
      ...(feedLibrary ? [FEEDS_PIVOT] : []),
      ...base.slice(1),
      ...(hasPlaces ? [PLACES_PIVOT] : []),
      ...(hasFavorites || onFavorites ? [FAVORITES_PIVOT] : []),
      ...(!feedLibrary && (hasFeeds || onFeeds) ? [FEEDS_PIVOT] : []),
    ],
    [base, hasPlaces, hasFavorites, onFavorites, hasFeeds, feedLibrary, onFeeds],
  );
  useEffect(() => {
    writeLibraryPivot(libraryID, pivotOfPath(pathname));
  }, [libraryID, pathname]);
  return <LibraryPivotLinks pivots={pivots} href={(path) => nodePath(nodeID, path, libraryID)} />;
}

export function LibraryPivotLinks({
  pivots,
  href,
  songbook = false,
}: {
  pivots?: typeof PIVOTS;
  href: (path: LibraryPivotPath) => string;
  songbook?: boolean;
}) {
  const t = useT();
  const links = pivots ?? (songbook ? KARAOKE_PIVOTS : PIVOTS);
  const { pathname } = useLocation();
  const rail = useRef<HTMLElement>(null);
  useEffect(() => {
    const nav = rail.current;
    if (!nav) return;
    // Direct links and viewport changes can put the selected tab beyond the rail.
    // Scroll only this row, preserving the player's and page's positions.
    function reveal() {
      const current =
        nav?.querySelector<HTMLElement>("a:focus") ??
        nav?.querySelector<HTMLElement>('[aria-current="page"]');
      if (!nav || !current) return;
      const bounds = nav.getBoundingClientRect();
      const tab = current.getBoundingClientRect();
      if (tab.left < bounds.left) nav.scrollLeft += tab.left - bounds.left;
      else if (tab.right > bounds.right) nav.scrollLeft += tab.right - bounds.right;
    }
    // Fade the side with more tabs, or a tab cut off at the edge reads as the last one.
    function markOverflow() {
      if (!nav) return;
      const offset = Math.abs(nav.scrollLeft);
      nav.dataset.morePrev = String(offset > 4);
      nav.dataset.moreNext = String(offset + nav.clientWidth < nav.scrollWidth - 4);
    }
    function layout() {
      reveal();
      markOverflow();
    }
    layout();
    nav.addEventListener("scroll", markOverflow, { passive: true });
    const stop = () => nav.removeEventListener("scroll", markOverflow);
    if (typeof ResizeObserver === "undefined") return stop;
    const observer = new ResizeObserver(layout);
    observer.observe(nav);
    links.forEach((_, index) => {
      const tab = nav.children.item(index);
      if (tab) observer.observe(tab);
    });
    return () => {
      stop();
      observer.disconnect();
    };
  }, [pathname, links]);
  return (
    <nav ref={rail} aria-label={t("libraryPivotsLabel")} className="bf-pivots">
      {links.map((pivot) => (
        <NavLink
          key={pivot.path}
          to={href(pivot.path)}
          // Recommended lives at the Library's own address, which every other
          // pivot's address starts with.
          end={pivot.path === ""}
          className="bf-pivot"
        >
          {t(pivot.label)}
        </NavLink>
      ))}
    </nav>
  );
}

/** A Library page's heading block: its name, a status or actions beside it, then the pivots. */
export function LibraryHeader({
  nodeID,
  libraryID,
  heading,
  aside,
  pivots = true,
}: {
  nodeID: string;
  /** The Library behind the node, for the pivots that depend on its contents. */
  libraryID: string;
  heading: string;
  /** Shown on the heading's row: a count, actions. */
  aside?: ReactNode;
  pivots?: boolean;
}) {
  const { manifest } = useSession();
  const kind = libraryKind(manifest?.libraries?.find((l) => l.id === libraryID)?.pluginID);
  return (
    <LibraryHeading kind={kind} heading={heading} aside={aside}>
      {pivots && <LibraryPivots nodeID={nodeID} libraryID={libraryID} />}
    </LibraryHeading>
  );
}
export function LibraryHeading({
  heading,
  aside,
  children,
  kind,
}: {
  heading: string;
  aside?: ReactNode;
  children: ReactNode;
  kind?: ReturnType<typeof libraryKind>;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-3" data-library={kind}>
      <div className="flex w-full flex-wrap items-center gap-x-3 gap-y-3">
        <h1 className="bf-page-title flex min-w-0 items-center gap-3">
          {kind && <LibraryMark kind={kind} />}
          <span dir="auto" className="wrap-anywhere">
            {heading}
          </span>
        </h1>
        {aside}
      </div>
      {children}
    </div>
  );
}

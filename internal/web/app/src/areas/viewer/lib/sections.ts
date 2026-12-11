import { graphqlErrorCode } from "@/lib/api";
import { fetchSourceItems } from "@/lib/graphql";
import type { FieldFilters, Section, SourceItem } from "@/lib/graphql/types";
import { groupsShelfByContainer, NEW_SHELF_FETCH } from "./containerGroups";
import type { GridChoices } from "./gridChoices";

// The six renderable Section kinds (manifest.Section.kind), copied exactly from
// the vanilla app.js SECTION_KINDS set. Unknown kinds are skipped, with one
// UnknownSectionKind diagnostic each (LayoutView), and empty sections hidden
// (ADR-0014).
// biome-ignore format: conformance requires one static string literal per line.
export const SECTION_KINDS = new Set([
  "hero",
  "shelf",
  "grid",
  "list",
  "info",
  "filter-bar",
]);

// The vanilla MAX_RENDERED_SECTIONS cap (app.js): a Layout renders at most this
// many known Sections; the rest are dropped (a diagnostic in the original).
export const MAX_RENDERED_SECTIONS = 24;

export function findHomeRecentSection(sections: Section[]): Section | undefined {
  return sections.find(
    (section) => section.kind === "shelf" && section.source?.kind === "recently-added",
  );
}

// See All fetches bounded pages and accumulates them into the windowed grid;
// only its viewport slice mounts even as multiple pages are retained.
export const SEEALL_PAGE = 60;

// A grid or list Section hydrates at most this many items in place; one that
// fills the cap offers See All, which pages through the whole Source.
export const SECTION_GRID_CAP = 100;

/** An addressed grid can be removed, sealed, or changed after the manifest was read. */
export function isGridSourceRejection(error: unknown): boolean {
  const code = graphqlErrorCode(error);
  return code === "NOT_FOUND" || code === "INVALID";
}

export interface SectionFetchContext {
  libraryID: string;
  /** Optional multi-library scope filter (used by Experience Lens views). */
  libraryIDs?: string[];
  /** The context entity for entity-media Sources; "" elsewhere (server ignores it). */
  entityID: string;
  /** A filter-bar selection merged over the Source's declared fieldFilters; null when none. */
  extraFilters?: FieldFilters | null;
  /** Overrides the per-kind default limit (See All pages SEEALL_PAGE). */
  paging?: { limit: number; offset: number } | null;
  /** Hydrating Home: Libraries hidden from Home stay out of aggregate Sources (CORE-2360). */
  home?: boolean;
  homeFocus?: boolean;
  /** Plugin grid to resolve on the server, with any explicit view-time choices. */
  grid?: { layoutID: string } & GridChoices;
  /**
   * The Library Layout holding a hero Section: the hero reads addressed
   * (libraryID, layoutID, sectionID) so Core drops the items its sibling
   * shelves already show (CORE-0219).
   */
  heroLayoutID?: string;
}

/**
 * Hydrate one Section through its Source. Ported from the vanilla
 * fetchSectionItems (app.js): the Source's declared fieldFilters echo back
 * verbatim with a view-time filter-bar selection merged over them; entityID
 * rides the variables for entity-media Sources; shelves stay shallow (20) while
 * grids/lists page deeper (100), and hero takes the single feature item.
 */
export async function fetchSectionItems(
  section: Section,
  ctx: SectionFetchContext,
  signal?: AbortSignal,
): Promise<SourceItem[]> {
  const source = section.source || { kind: "" };
  const merged: FieldFilters = {
    ...(source.fieldFilters || {}),
    ...(ctx.extraFilters || {}),
  };
  const limit = ctx.paging
    ? ctx.paging.limit
    : section.kind === "hero"
      ? 1
      : groupsShelfByContainer(section)
        ? NEW_SHELF_FETCH
        : section.kind === "shelf"
          ? source.kind === "home-shelf"
            ? 50
            : 20
          : SECTION_GRID_CAP;
  const scope = {
    libraryID: ctx.libraryID || "",
    ...(ctx.libraryIDs !== undefined ? { libraryIDs: ctx.libraryIDs } : {}),
    entityID: ctx.entityID || "",
    limit,
    offset: ctx.paging ? ctx.paging.offset : 0,
    ...(ctx.home ? { home: true } : {}),
    ...(ctx.homeFocus ? { homeFocus: true } : {}),
  };
  if (ctx.grid) {
    const { layoutID, progressFilter, sort } = ctx.grid;
    return fetchSourceItems(
      {
        ...scope,
        layoutID,
        sectionID: section.id,
        fieldFilters: ctx.extraFilters ?? null,
        ...(progressFilter ? { progressFilter } : {}),
        ...(sort ? { sortKey: sort.sortKey } : {}),
        ...(sort?.sortCreditRole ? { sortCreditRole: sort.sortCreditRole } : {}),
      },
      signal,
    );
  }
  if (ctx.heroLayoutID && section.kind === "hero" && ctx.libraryID) {
    return fetchSourceItems(
      {
        ...scope,
        layoutID: ctx.heroLayoutID,
        sectionID: section.id,
        fieldFilters: ctx.extraFilters ?? null,
      },
      signal,
    );
  }
  return fetchSourceItems(
    {
      ...scope,
      kind: source.kind || "",
      entityKind: source.entityKind || "",
      fieldFilters: Object.keys(merged).length ? merged : null,
      entityFilter: source.entityFilter || null,
      ...(source.creditRole ? { creditRole: source.creditRole } : {}),
      ...(section.progressFilter ? { progressFilter: section.progressFilter } : {}),
      ...(section.sortKey ? { sortKey: section.sortKey } : {}),
      ...(section.sortCreditRole ? { sortCreditRole: section.sortCreditRole } : {}),
      // A random Source's seed and a valued Source's band echo back like the
      // other Source parameters (CORE-0203); a Source that declares neither
      // sends neither.
      ...(source.seed ? { seed: source.seed } : {}),
      ...(source.value ? { value: source.value } : {}),
    },
    signal,
  );
}

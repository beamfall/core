import type { NavigationManifest, Section } from "@/lib/graphql/types";
import { HOME_NODE_ID, nodePath } from "@/lib/nodePath";
import { gridLayoutID } from "./gridChoices";

// See-All routing context. The vanilla openSeeAll (app.js) re-queries the same
// Source the shelf queried, so the full Section + its Source scope (libraryID /
// entityID) must travel to the See-All page. The route is /seeall/:sourceId
// (sourceId = the Section.id, a stable URL anchor); the rich context that can't
// fit a path param rides react-router navigation state. See All is a link, so it
// also opens without that state (a new tab, a bookmark): the address names the
// Library or entity, and seeAllFromAddress finds the Section again.
export interface SeeAllContext {
  section: Section;
  libraryID: string;
  /** "" on browse; the context entity id for a detail-Layout shelf. */
  entityID: string;
  /** Address of a plugin grid whose choices are kept in the app session. */
  layoutID?: string;
  /** The route See-All's Back returns to (browse, or an entity detail). */
  returnTo: string;
  /** Opened from Home: keeps Libraries hidden from Home out of the full list (CORE-2360). */
  home?: boolean;
}

/** Home library shelves resolve their title and Source again when opened. */
export interface HomeLibrarySeeAllState {
  libraryID: string;
}

/** The /seeall/:sourceId target (href + navigation state) for one Section. */
export function seeAllTargetFor(ctx: SeeAllContext): {
  href: string;
  state: SeeAllContext;
} {
  const scope = new URLSearchParams();
  if (ctx.entityID) scope.set("entity", ctx.entityID);
  else if (ctx.libraryID) scope.set("library", ctx.libraryID);
  const query = scope.size ? `?${scope}` : "";
  return {
    href: `/seeall/${encodeURIComponent(ctx.section.id)}${query}`,
    state: ctx,
  };
}

/**
 * The state for an address opened without any, read from the manifest: a Home
 * library shelf, a Library's shelf, or a Home shelf. Null when nothing the
 * profile can see matches. An entity's shelves are not in the manifest.
 */
export function seeAllFromAddress(
  manifest: Pick<NavigationManifest, "navigation" | "layouts" | "libraries"> | null | undefined,
  sourceID: string,
  libraryID: string,
): SeeAllContext | HomeLibrarySeeAllState | null {
  if (!manifest) return null;
  const nodes = manifest.navigation.filter(({ view }) => view === "layout");
  for (const node of nodes) {
    const home = node.id === HOME_NODE_ID;
    if (libraryID ? node.libraryID !== libraryID : !home) continue;
    const layout = manifest.layouts.find(({ id }) => id === node.layoutID);
    const section = layout?.sections.find(({ id }) => id === sourceID);
    if (!layout || !section) continue;
    return {
      section,
      libraryID,
      entityID: "",
      returnTo: node === nodes[0] ? "/" : nodePath(node.id, "", node.libraryID),
      home,
      layoutID: home ? undefined : gridLayoutID(section, layout.id, libraryID),
    };
  }
  if (libraryID) return null;
  const shelfLibrary = manifest.libraries.find(({ id }) => sourceID.endsWith(`:${id}`));
  return shelfLibrary ? { libraryID: shelfLibrary.id } : null;
}

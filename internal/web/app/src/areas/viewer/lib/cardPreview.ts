import type { SourceItem } from "@/lib/graphql/types";

/**
 * Library plugins whose cards never play a hover or focus preview clip: films
 * and TV stay still artwork (owner decision 2026-11-23, CORE-3407). Clips,
 * music videos, ambient, karaoke and home videos keep their preview.
 */
const STILL_ARTWORK_PLUGINS: ReadonlySet<string> = new Set(["filmtv"]);

type ManifestLibraries =
  | { libraries?: { id: string; pluginID?: string | null }[] | null }
  | null
  | undefined;

/**
 * Whether a browse card may play its preview clip (CORE-0391). The same rule
 * as the Apple clients' FocusPreviewPolicy: only Media previews, its Library
 * is found in the manifest, and that Library's plugin is not a films-and-TV
 * one. An item whose Library cannot be told never previews, so a film from an
 * unknown Library never starts a clip.
 */
export function cardPreviewAllowed(
  manifest: ManifestLibraries,
  item: Pick<SourceItem, "kind" | "libraryID">,
): boolean {
  if (item.kind !== "media") return false;
  const libraryID = item.libraryID?.trim();
  if (!libraryID) return false;
  const library = (manifest?.libraries ?? []).find((entry) => entry.id === libraryID);
  const plugin = library?.pluginID?.trim().toLowerCase();
  if (!plugin) return false;
  return !STILL_ARTWORK_PLUGINS.has(plugin);
}

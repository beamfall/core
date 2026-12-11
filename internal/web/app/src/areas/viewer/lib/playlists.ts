import {
  addCollectionMedia,
  createCollection,
  deleteCollection,
  fetchCollections,
  fetchTagAssignments,
  removeCollectionMedia,
  reorderCollectionMedia,
  updateCollection,
} from "@/lib/graphql";
import type { CollectionInfo } from "@/lib/graphql/types";

// Playlists in the viewer (CORE-1635) are the server's Collections (ADR-0098):
// one list per Library, member order kept by the server. These wrap the
// Collection reads and mutations the viewer uses; the server enforces that a
// member belongs to the playlist's Library and that the caller may change it.

/** Every live playlist across the given Libraries, Library by Library, in server order. */
export async function loadPlaylists(libraryIDs: readonly string[]): Promise<CollectionInfo[]> {
  const lists = await Promise.all(
    libraryIDs.map((id) => fetchCollections(id).catch(() => [] as CollectionInfo[])),
  );
  return lists.flat().filter((playlist) => !playlist.trashedAt);
}

/**
 * The Library a Media item belongs to, which decides the playlists it can join:
 * the server keeps a Collection's members in the Collection's own Library
 * (CORE-1877). The Media read carries no Library, so this uses the
 * visibility-filtered assignment read, which needs a manager device just as
 * the playlist mutations do.
 */
export async function mediaLibraryID(mediaID: string): Promise<string> {
  const assignment = await fetchTagAssignments("media", mediaID);
  return assignment.libraryID;
}

/** The playlist's member ids in its stored order. */
export function memberOrder(playlist: CollectionInfo): string[] {
  return [...playlist.members]
    .sort((a, b) => a.sortOrder - b.sortOrder)
    .map((member) => member.mediaID);
}

/** `order` with the entry at `index` moved by `delta`; unchanged when it would leave the list. */
export function moved(order: readonly string[], index: number, delta: number): string[] {
  const target = index + delta;
  if (index < 0 || index >= order.length || target < 0 || target >= order.length) {
    return [...order];
  }
  const next = [...order];
  const [entry] = next.splice(index, 1);
  next.splice(target, 0, entry);
  return next;
}

/** The device and Profile a playlist edit is judged against. */
export type PlaylistEditor = {
  isManager: boolean;
  /** The signed-in Profile's kind, "adult" or "managed". */
  profile?: string;
  profileID?: string;
};

/**
 * Whether the caller may create playlists. A manager device creates household
 * ones; an adult Profile on any other device creates its own private ones; a
 * managed Profile keeps the manager-device rule (CORE-3728).
 */
export function canCreatePlaylist(editor: PlaylistEditor): boolean {
  return editor.isManager || editor.profile === "adult";
}

/**
 * Whether the caller may change `playlist`, mirroring the server's Collection
 * write gate: a household playlist needs a manager device, a private one needs
 * its owner Profile (an adult one on a non-manager device).
 */
export function canEditPlaylist(playlist: CollectionInfo, editor: PlaylistEditor): boolean {
  if (!playlist.private) return editor.isManager;
  if (playlist.sharedWithMe || !editor.profileID || playlist.ownerProfileID !== editor.profileID) {
    return false;
  }
  return editor.isManager || editor.profile === "adult";
}

/** Creates a household playlist on a manager device, otherwise a private one. */
export function createPlaylist(
  libraryID: string,
  name: string,
  isManager = true,
): Promise<CollectionInfo> {
  return createCollection({ libraryID, name: name.trim(), private: !isManager });
}

export function renamePlaylist(id: string, name: string): Promise<CollectionInfo> {
  return updateCollection({ id, name: name.trim() });
}

/** Moves the playlist to its Library's trash (restorable from Manage). */
export function deletePlaylist(id: string): Promise<CollectionInfo> {
  return deleteCollection(id);
}

export function addMediaToPlaylist(id: string, mediaID: string): Promise<CollectionInfo> {
  return addCollectionMedia(id, [mediaID]);
}

export function removeMediaFromPlaylist(id: string, mediaID: string): Promise<CollectionInfo> {
  return removeCollectionMedia(id, [mediaID]);
}

/** Moves one member up or down and stores the whole new order. */
export function moveInPlaylist(
  playlist: CollectionInfo,
  index: number,
  delta: number,
): Promise<CollectionInfo> {
  return reorderCollectionMedia(playlist.id, moved(memberOrder(playlist), index, delta));
}

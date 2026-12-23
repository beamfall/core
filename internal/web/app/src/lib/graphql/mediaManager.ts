import { ApiError, CSRF_HEADER, graphql, profileHeaders } from "@/lib/api";
import type { TagInfo } from "./types";

export interface FolderMetadataInfo {
  libraryID: string;
  path: string;
  relativePath: string;
  title: string;
  sortTitle: string;
  summary: string;
  year: number;
  tags: string[];
  fieldLocks: string[];
  coverURL: string;
  updatedAt?: string;
}

export interface ManagedFolderNodeInfo {
  name: string;
  path: string;
  relativePath: string;
  size: number;
  modifiedAt: string;
  itemCount: number;
  unmatchedCount: number;
  missingArtworkCount: number;
  metadata?: FolderMetadataInfo;
  children?: ManagedFolderNodeInfo[];
}

export type MediaManagerFilter =
  | "all"
  | "unmatched"
  | "missing-artwork"
  | "tag-drift"
  | "non-standard-paths"
  | "duplicates"
  | "trash";

export interface DiskTagEntryInfo {
  field: string;
  catalogValue: string;
  diskValue: string;
  source?: string;
  drifted: boolean;
  writable?: boolean;
  locked?: boolean;
}

export interface CompanionSidecarInfo {
  ext: string;
  relPath: string;
  fileName?: string;
  kind?: string;
  sizeBytes?: number;
  writable?: boolean;
}

export interface MediaManagerItemInfo {
  id: string;
  libraryID: string;
  title: string;
  sortTitle: string;
  year: number;
  summary: string;
  kind: string;
  mediaClass: string;
  filePath: string;
  fileName: string;
  folderPath: string;
  sizeBytes: number;
  artworkURL: string;
  unmatched: boolean;
  missingArtwork: boolean;
  trashedAt?: string;
  tags: TagInfo[];
  lockedFields: string[];
  /** Optional on-disk tag comparison entries (ADR-0258). */
  diskTags?: DiskTagEntryInfo[];
  /** Optional coupled companion sidecars for this media item (ADR-0258). */
  sidecars?: CompanionSidecarInfo[];
}

export interface MediaManagerItemsResultInfo {
  total: number;
  items: MediaManagerItemInfo[];
}

export interface ManagedMovePlanItemInfo {
  sourcePath: string;
  destinationPath: string;
  kind: "file" | "folder" | "sidecar";
  mediaID?: string;
  conflict: boolean;
  conflictReason?: string;
}

export interface ManagedMovePlanInfo {
  sourceLibraryID: string;
  destinationLibraryID: string;
  destinationFolder: string;
  items: ManagedMovePlanItemInfo[];
  sidecarCount: number;
  hasConflicts: boolean;
}

export interface ManagedMoveResultInfo {
  movedCount: number;
  sidecarCount: number;
  items: ManagedMovePlanItemInfo[];
}

const FOLDER_META_FIELDS =
  "libraryID path relativePath title sortTitle summary year tags fieldLocks coverURL updatedAt";

const FOLDER_NODE_FIELDS = `name path relativePath size modifiedAt itemCount unmatchedCount missingArtworkCount metadata { ${FOLDER_META_FIELDS} }`;

const MEDIA_MANAGER_TREE_QUERY = `query MediaManagerFolderTree($libraryID: String!, $root: String, $depth: Int) {
  mediaManagerFolderTree(libraryID: $libraryID, root: $root, depth: $depth) {
    ${FOLDER_NODE_FIELDS}
    children {
      ${FOLDER_NODE_FIELDS}
      children {
        ${FOLDER_NODE_FIELDS}
        children {
          ${FOLDER_NODE_FIELDS}
          children {
            ${FOLDER_NODE_FIELDS}
          }
        }
      }
    }
  }
}`;

export async function fetchMediaManagerFolderTree(
  libraryID: string,
  root?: string,
  depth = 4,
): Promise<ManagedFolderNodeInfo> {
  const data = await graphql<{ mediaManagerFolderTree: ManagedFolderNodeInfo }>(
    MEDIA_MANAGER_TREE_QUERY,
    {
      libraryID,
      root: root || null,
      depth,
    },
  );
  return data.mediaManagerFolderTree;
}

const MEDIA_MANAGER_ITEMS_QUERY = `query MediaManagerItems($libraryID: String!, $folderPath: String, $includeSubfolders: Boolean, $filter: String, $search: String, $limit: Int, $offset: Int) {
  mediaManagerItems(libraryID: $libraryID, folderPath: $folderPath, includeSubfolders: $includeSubfolders, filter: $filter, search: $search, limit: $limit, offset: $offset) {
    total
    items {
      id libraryID title sortTitle year summary kind mediaClass filePath fileName folderPath sizeBytes artworkURL unmatched missingArtwork trashedAt
      tags { id name parentTagID trashedAt createdAt updatedAt assignmentCount }
      lockedFields
      diskTags { field catalogValue diskValue source drifted writable locked }
      sidecars { ext relPath fileName kind sizeBytes writable }
    }
  }
}`;

export async function fetchMediaManagerItems(vars: {
  libraryID: string;
  folderPath?: string;
  includeSubfolders?: boolean;
  filter?: MediaManagerFilter;
  search?: string;
  limit?: number;
  offset?: number;
}): Promise<MediaManagerItemsResultInfo> {
  const data = await graphql<{ mediaManagerItems: MediaManagerItemsResultInfo }>(
    MEDIA_MANAGER_ITEMS_QUERY,
    {
      libraryID: vars.libraryID,
      folderPath: vars.folderPath || null,
      includeSubfolders: vars.includeSubfolders ?? false,
      filter: vars.filter ?? "all",
      search: vars.search || null,
      limit: vars.limit ?? 100,
      offset: vars.offset ?? 0,
    },
  );
  return data.mediaManagerItems;
}

const PREVIEW_MANAGED_MOVE_QUERY = `query PreviewManagedMediaMove($sourceLibraryID: String!, $paths: [String!]!, $destinationLibraryID: String, $destinationFolderPath: String!) {
  previewManagedMediaMove(sourceLibraryID: $sourceLibraryID, paths: $paths, destinationLibraryID: $destinationLibraryID, destinationFolderPath: $destinationFolderPath) {
    sourceLibraryID destinationLibraryID destinationFolder sidecarCount hasConflicts
    items { sourcePath destinationPath kind mediaID conflict conflictReason }
  }
}`;

export async function previewManagedMediaMove(vars: {
  sourceLibraryID: string;
  paths: string[];
  destinationLibraryID?: string;
  destinationFolderPath: string;
}): Promise<ManagedMovePlanInfo> {
  const data = await graphql<{ previewManagedMediaMove: ManagedMovePlanInfo }>(
    PREVIEW_MANAGED_MOVE_QUERY,
    {
      sourceLibraryID: vars.sourceLibraryID,
      paths: vars.paths,
      destinationLibraryID: vars.destinationLibraryID || vars.sourceLibraryID,
      destinationFolderPath: vars.destinationFolderPath,
    },
  );
  return data.previewManagedMediaMove;
}

const MOVE_MANAGED_MEDIA_MUTATION = `mutation MoveManagedMedia($sourceLibraryID: String!, $paths: [String!]!, $destinationLibraryID: String, $destinationFolderPath: String!) {
  moveManagedMedia(sourceLibraryID: $sourceLibraryID, paths: $paths, destinationLibraryID: $destinationLibraryID, destinationFolderPath: $destinationFolderPath) {
    movedCount sidecarCount
    items { sourcePath destinationPath kind mediaID conflict conflictReason }
  }
}`;

export async function moveManagedMedia(vars: {
  sourceLibraryID: string;
  paths: string[];
  destinationLibraryID?: string;
  destinationFolderPath: string;
}): Promise<ManagedMoveResultInfo> {
  const data = await graphql<{ moveManagedMedia: ManagedMoveResultInfo }>(
    MOVE_MANAGED_MEDIA_MUTATION,
    {
      sourceLibraryID: vars.sourceLibraryID,
      paths: vars.paths,
      destinationLibraryID: vars.destinationLibraryID || vars.sourceLibraryID,
      destinationFolderPath: vars.destinationFolderPath,
    },
  );
  return data.moveManagedMedia;
}

const FOLDER_METADATA_QUERY = `query FolderMetadata($libraryID: String!, $folderPath: String!) {
  folderMetadata(libraryID: $libraryID, folderPath: $folderPath) { ${FOLDER_META_FIELDS} }
}`;

export async function fetchFolderMetadata(
  libraryID: string,
  folderPath: string,
): Promise<FolderMetadataInfo> {
  const data = await graphql<{ folderMetadata: FolderMetadataInfo }>(FOLDER_METADATA_QUERY, {
    libraryID,
    folderPath,
  });
  return data.folderMetadata;
}

const SET_FOLDER_METADATA_MUTATION = `mutation SetFolderMetadata($libraryID: String!, $folderPath: String!, $title: String, $sortTitle: String, $summary: String, $year: Int, $tags: [String!], $fieldLocks: [String!]) {
  setFolderMetadata(libraryID: $libraryID, folderPath: $folderPath, title: $title, sortTitle: $sortTitle, summary: $summary, year: $year, tags: $tags, fieldLocks: $fieldLocks) {
    ${FOLDER_META_FIELDS}
  }
}`;

export async function setFolderMetadata(vars: {
  libraryID: string;
  folderPath: string;
  title?: string;
  sortTitle?: string;
  summary?: string;
  year?: number;
  tags?: string[];
  fieldLocks?: string[];
}): Promise<FolderMetadataInfo> {
  const data = await graphql<{ setFolderMetadata: FolderMetadataInfo }>(
    SET_FOLDER_METADATA_MUTATION,
    vars,
  );
  return data.setFolderMetadata;
}

const TRASH_MEDIA_MUTATION =
  "mutation TrashMedia($mediaID: String!) { trashMedia(mediaID: $mediaID) { id } }";

export async function trashMedia(mediaID: string): Promise<void> {
  await graphql<{ trashMedia: unknown }>(TRASH_MEDIA_MUTATION, { mediaID });
}

export async function uploadFolderArtwork(
  libraryID: string,
  folderPath: string,
  file: File,
): Promise<{ uploaded: boolean; coverURL: string; metadata: FolderMetadataInfo }> {
  const form = new FormData();
  form.set("libraryID", libraryID);
  form.set("folderPath", folderPath);
  form.set("file", file);
  const response = await fetch("/api/media/folder-artwork/upload", {
    method: "POST",
    credentials: "same-origin",
    headers: { ...profileHeaders(), [CSRF_HEADER]: "1" },
    body: form,
  });
  if (!response.ok) {
    throw new ApiError("POST /api/media/folder-artwork/upload failed", response.status);
  }
  return (await response.json()) as {
    uploaded: boolean;
    coverURL: string;
    metadata: FolderMetadataInfo;
  };
}

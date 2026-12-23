import { graphql } from "@/lib/api";

export type CollisionPolicy = "fail" | "skip" | "suffix" | "trash-existing";

export type FilePlanKind =
  | "rename"
  | "organize"
  | "move"
  | "tag-writeback"
  | "tag-readback"
  | "trash"
  | "hygiene"
  | string;

export interface FilePlanTagDiffInfo {
  field: string;
  oldValue: string;
  newValue: string;
  source?: string;
}

export interface FilePlanActionInfo {
  id: string;
  mediaID?: string;
  kind: string;
  oldPath: string;
  newPath: string;
  sidecars?: string[];
  sidecarCount?: number;
  tagDiffs?: FilePlanTagDiffInfo[];
  conflict: boolean;
  conflictReason?: string;
}

export interface FilePlanSummaryInfo {
  totalActions: number;
  moveCount: number;
  renameCount: number;
  tagWriteCount: number;
  sidecarCount: number;
  conflictCount: number;
}

export interface FilePlanPreviewInfo {
  planHash: string;
  kind: FilePlanKind;
  libraryID: string;
  collisionPolicy?: CollisionPolicy;
  actions: FilePlanActionInfo[];
  summary: FilePlanSummaryInfo;
  hasConflicts: boolean;
}

export interface FilePlanApplyResultInfo {
  batchID: string;
  planHash: string;
  kind: FilePlanKind;
  appliedCount: number;
  skippedCount: number;
  sidecarCount: number;
  reversible: boolean;
}

export type TagWritebackMode = "off" | "manual-only" | "on-edit";

export interface FileManagementPolicyInfo {
  libraryID: string;
  tagWritebackMode: TagWritebackMode;
  defaultCollisionPolicy: CollisionPolicy;
  defaultPresetID?: string;
  customTemplate?: string;
  pruneEmptyDirs: boolean;
  coupleSidecars: boolean;
}

export interface DiskHygieneFindingInfo {
  mediaID?: string;
  path: string;
  ruleID: string;
  category: string;
  message: string;
  suggestedPath?: string;
}

export interface DiskHygieneAuditInfo {
  libraryID: string;
  auditedAt: string;
  tagDriftCount: number;
  nonStandardPathCount: number;
  duplicateCount: number;
  orphanSidecarCount: number;
  findings: DiskHygieneFindingInfo[];
}

export interface RecentBatchInfo {
  batchID: string;
  libraryID?: string;
  kind: string;
  affected: number;
  createdAt: string;
  reversible: boolean;
  undoneAt?: string | null;
  summary?: string;
}

export interface ParsedFilenameFieldInfo {
  field: string;
  value: string;
  existingValue?: string;
  locked?: boolean;
}

export interface ParsedFilenameRowInfo {
  mediaID: string;
  fileName: string;
  filePath: string;
  matched: boolean;
  ambiguous: boolean;
  reason?: string;
  fields: ParsedFilenameFieldInfo[];
}

export interface ParseFilenamesPreviewInfo {
  libraryID: string;
  mask: string;
  matchedCount: number;
  unmatchedCount: number;
  ambiguousCount: number;
  rows: ParsedFilenameRowInfo[];
}

export interface ParseFilenamesApplyResultInfo {
  batchID: string;
  updatedCount: number;
  lockedCount: number;
}

const FILE_PLAN_PREVIEW_QUERY = `query FilePlanPreview(
  $libraryID: String!,
  $kind: String!,
  $mediaIDs: [String!],
  $paths: [String!],
  $template: String,
  $organizeSubfolders: Boolean,
  $destinationLibraryID: String,
  $destinationFolder: String,
  $collisionPolicy: String,
  $tagDirection: String,
  $fields: [String!],
  $renames: [FilePlanRenameInput!]
) {
  filePlanPreview(
    libraryID: $libraryID,
    kind: $kind,
    mediaIDs: $mediaIDs,
    paths: $paths,
    template: $template,
    organizeSubfolders: $organizeSubfolders,
    destinationLibraryID: $destinationLibraryID,
    destinationFolder: $destinationFolder,
    collisionPolicy: $collisionPolicy,
    tagDirection: $tagDirection,
    fields: $fields,
    renames: $renames
  ) {
    planHash kind libraryID collisionPolicy hasConflicts
    summary { totalActions moveCount renameCount tagWriteCount sidecarCount conflictCount }
    actions {
      id mediaID kind oldPath newPath sidecars sidecarCount conflict conflictReason
      tagDiffs { field oldValue newValue source }
    }
  }
}`;

export async function previewFilePlan(vars: {
  libraryID: string;
  kind: FilePlanKind;
  mediaIDs?: string[];
  paths?: string[];
  template?: string;
  organizeSubfolders?: boolean;
  destinationLibraryID?: string;
  destinationFolder?: string;
  collisionPolicy?: CollisionPolicy;
  tagDirection?: "read" | "write";
  fields?: string[];
  renames?: Array<{ path: string; name: string }>;
}): Promise<FilePlanPreviewInfo> {
  const data = await graphql<{ filePlanPreview: FilePlanPreviewInfo }>(
    FILE_PLAN_PREVIEW_QUERY,
    vars,
  );
  return data.filePlanPreview;
}

const FILE_PLAN_APPLY_MUTATION = `mutation FilePlanApply(
  $libraryID: String!,
  $planHash: String!,
  $excludedActionIDs: [String!],
  $collisionPolicy: String
) {
  filePlanApply(
    libraryID: $libraryID,
    planHash: $planHash,
    excludedActionIDs: $excludedActionIDs,
    collisionPolicy: $collisionPolicy
  ) {
    batchID planHash kind appliedCount skippedCount sidecarCount reversible
  }
}`;

export async function applyFilePlan(vars: {
  libraryID: string;
  planHash: string;
  excludedActionIDs?: string[];
  collisionPolicy?: CollisionPolicy;
}): Promise<FilePlanApplyResultInfo> {
  const data = await graphql<{ filePlanApply: FilePlanApplyResultInfo }>(
    FILE_PLAN_APPLY_MUTATION,
    vars,
  );
  return data.filePlanApply;
}

const FILE_MANAGEMENT_POLICY_QUERY = `query FileManagementPolicy($libraryID: String!) {
  fileManagementPolicy(libraryID: $libraryID) {
    libraryID tagWritebackMode defaultCollisionPolicy defaultPresetID customTemplate pruneEmptyDirs coupleSidecars
  }
}`;

export async function fetchFileManagementPolicy(
  libraryID: string,
): Promise<FileManagementPolicyInfo> {
  const data = await graphql<{ fileManagementPolicy: FileManagementPolicyInfo }>(
    FILE_MANAGEMENT_POLICY_QUERY,
    { libraryID },
  );
  return data.fileManagementPolicy;
}

const SET_FILE_MANAGEMENT_POLICY_MUTATION = `mutation SetFileManagementPolicy(
  $libraryID: String!,
  $tagWritebackMode: String,
  $defaultCollisionPolicy: String,
  $defaultPresetID: String,
  $customTemplate: String,
  $pruneEmptyDirs: Boolean,
  $coupleSidecars: Boolean
) {
  setFileManagementPolicy(
    libraryID: $libraryID,
    tagWritebackMode: $tagWritebackMode,
    defaultCollisionPolicy: $defaultCollisionPolicy,
    defaultPresetID: $defaultPresetID,
    customTemplate: $customTemplate,
    pruneEmptyDirs: $pruneEmptyDirs,
    coupleSidecars: $coupleSidecars
  ) {
    libraryID tagWritebackMode defaultCollisionPolicy defaultPresetID customTemplate pruneEmptyDirs coupleSidecars
  }
}`;

export async function setFileManagementPolicy(
  vars: Partial<FileManagementPolicyInfo> & { libraryID: string },
): Promise<FileManagementPolicyInfo> {
  const data = await graphql<{ setFileManagementPolicy: FileManagementPolicyInfo }>(
    SET_FILE_MANAGEMENT_POLICY_MUTATION,
    vars,
  );
  return data.setFileManagementPolicy;
}

const AUDIT_LIBRARY_DISK_HYGIENE_QUERY = `query AuditLibraryDiskHygiene($libraryID: String!) {
  auditLibraryDiskHygiene(libraryID: $libraryID) {
    libraryID auditedAt tagDriftCount nonStandardPathCount duplicateCount orphanSidecarCount
    findings { mediaID path ruleID category message suggestedPath }
  }
}`;

export async function auditLibraryDiskHygiene(libraryID: string): Promise<DiskHygieneAuditInfo> {
  const data = await graphql<{ auditLibraryDiskHygiene: DiskHygieneAuditInfo }>(
    AUDIT_LIBRARY_DISK_HYGIENE_QUERY,
    { libraryID },
  );
  return data.auditLibraryDiskHygiene;
}

const RECENT_BATCHES_QUERY = `query RecentBatches($libraryID: String, $limit: Int) {
  recentBatches(libraryID: $libraryID, limit: $limit) {
    batchID libraryID kind affected createdAt reversible undoneAt summary
  }
}`;

export async function fetchRecentBatches(
  libraryID?: string,
  limit = 10,
): Promise<RecentBatchInfo[]> {
  const data = await graphql<{ recentBatches: RecentBatchInfo[] | null }>(RECENT_BATCHES_QUERY, {
    libraryID: libraryID || null,
    limit,
  });
  return data.recentBatches ?? [];
}

const PARSE_FILENAMES_PREVIEW_QUERY = `query ParseFilenamesPreview($libraryID: String!, $mediaIDs: [String!]!, $mask: String!) {
  parseFilenamesPreview(libraryID: $libraryID, mediaIDs: $mediaIDs, mask: $mask) {
    libraryID mask matchedCount unmatchedCount ambiguousCount
    rows {
      mediaID fileName filePath matched ambiguous reason
      fields { field value existingValue locked }
    }
  }
}`;

export async function previewParseFilenames(vars: {
  libraryID: string;
  mediaIDs: string[];
  mask: string;
}): Promise<ParseFilenamesPreviewInfo> {
  const data = await graphql<{ parseFilenamesPreview: ParseFilenamesPreviewInfo }>(
    PARSE_FILENAMES_PREVIEW_QUERY,
    vars,
  );
  return data.parseFilenamesPreview;
}

const PARSE_FILENAMES_APPLY_MUTATION = `mutation ParseFilenamesApply($libraryID: String!, $mediaIDs: [String!]!, $mask: String!, $lockOnApply: Boolean) {
  parseFilenamesApply(libraryID: $libraryID, mediaIDs: $mediaIDs, mask: $mask, lockOnApply: $lockOnApply) {
    batchID updatedCount lockedCount
  }
}`;

export async function applyParseFilenames(vars: {
  libraryID: string;
  mediaIDs: string[];
  mask: string;
  lockOnApply?: boolean;
}): Promise<ParseFilenamesApplyResultInfo> {
  const data = await graphql<{ parseFilenamesApply: ParseFilenamesApplyResultInfo }>(
    PARSE_FILENAMES_APPLY_MUTATION,
    vars,
  );
  return data.parseFilenamesApply;
}

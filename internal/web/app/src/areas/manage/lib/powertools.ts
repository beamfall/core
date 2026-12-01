// POWERTOOLS-3 — the Manage→Convert / Manage→Rename wire seam.
//
// Conversion (apple ADR-0003 §2) and batch rename are server-authoritative: this
// module only drives the existing GraphQL surface (POWERTOOLS-1 convert job kind,
// POWERTOOLS-2 journaled BatchRenameManagedPaths + UndoBatch). It lives inside the
// manage area (Allowed Paths) rather than the shared lib/graphql so the powertools
// wiring stays self-contained.
//
// Core serves no mutation that enqueues a conversion (CORE-3810), so the convert
// side only monitors jobs on the existing job substrate.
import { graphql } from "@/lib/api";
import { fetchJobs } from "@/lib/graphql";
import type { BatchResultInfo, JobInfo } from "@/lib/graphql/types";

/** The convert-managed-file job kind registered server-side (internal/convert). */
export const CONVERT_JOB_KIND = "convert-managed-file";

/** The convert jobs filtered out of the shared job substrate. */
export async function fetchConvertJobs(): Promise<JobInfo[]> {
  const jobs = await fetchJobs();
  return jobs.filter((job) => job.kind === CONVERT_JOB_KIND);
}

/** One file targeted by a batch rename: its managed path and proposed new basename. */
export interface ManagedPathRename {
  path: string;
  name: string;
}

const BATCH_RENAME_MUTATION =
  "mutation BatchRenameManagedPaths($libraryID: String!, $renames: [ManagedPathRenameInput!]!) { batchRenameManagedPaths(libraryID: $libraryID, renames: $renames) { batchID kind affected } }";

/**
 * BatchRenameManagedPaths — POWERTOOLS-2's journaled, reversible batch rename.
 * Returns the batch id the caller keeps so an Undo can target it.
 */
export async function batchRenameManagedPaths(
  libraryID: string,
  renames: ManagedPathRename[],
): Promise<BatchResultInfo> {
  const data = await graphql<{ batchRenameManagedPaths: BatchResultInfo }>(BATCH_RENAME_MUTATION, {
    libraryID,
    renames,
  });
  return data.batchRenameManagedPaths;
}

const UNDO_BATCH_MUTATION =
  "mutation UndoBatch($batchID: String!) { undoBatch(batchID: $batchID) { batchID kind affected } }";

/** UndoBatch — roll back a journaled batch (rename) by its batch id. */
export async function undoBatchRename(batchID: string): Promise<BatchResultInfo> {
  const data = await graphql<{ undoBatch: BatchResultInfo }>(UNDO_BATCH_MUTATION, {
    batchID,
  });
  return data.undoBatch;
}

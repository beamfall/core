import type { FilePlanActionInfo } from "@/lib/graphql";

// The conflicts that FilePlanApply clears when the other row is left out. The server decides
// again on Apply. A conflict over a companion's target is not here: the plan does not name
// the targets of companions, so whether that one is free cannot be told.
const TARGET_TAKEN_IN_PLAN = [
  "duplicate rename target in batch:",
  "duplicate destination path in batch",
  "intra-media version/part collision at ",
  "multiple media items target the same path: ",
];

/** One key for all spellings that some volume may treat as the same name. */
const nameKey = (path: string) => path.normalize("NFC").toLowerCase().normalize("NFC");

/**
 * The included rows whose conflict still stands. A conflict goes only when the server would
 * clear it too: nothing else wants the name, and the plan shows that no file has it on disk.
 */
export function unresolvedConflicts(
  actions: readonly FilePlanActionInfo[],
  excludedIDs: ReadonlySet<string>,
): ReadonlySet<string> {
  const remaining = actions.filter((action) => !excludedIDs.has(action.id));
  const targets = new Map<string, number>();
  for (const { newPath } of remaining) {
    const key = nameKey(newPath);
    targets.set(key, (targets.get(key) ?? 0) + 1);
  }
  const onDisk = new Set(actions.map((action) => nameKey(action.oldPath)));
  // The first row to want a name has no conflict only if the server found the name free, unless
  // that row trashes the file that has it.
  const free = new Set(
    actions
      .filter((a) => a.kind !== "skip" && !a.conflict && !a.trashedPaths?.length)
      .map((a) => a.newPath)
      .filter((path) => path && !onDisk.has(nameKey(path))),
  );
  return new Set(
    remaining
      .filter(
        (action) =>
          action.conflict &&
          !(
            TARGET_TAKEN_IN_PLAN.some((reason) => action.conflictReason?.startsWith(reason)) &&
            (action.sidecarCount ?? action.sidecars?.length ?? 0) === 0 &&
            targets.get(nameKey(action.newPath)) === 1 &&
            free.has(action.newPath)
          ),
      )
      .map((action) => action.id),
  );
}

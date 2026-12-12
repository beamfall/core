import type { FolderHint, UnmatchedGroup } from "./groups";

/** The reason filter the list offers (CORE-4051). */
export type ReasonFilter = "all" | "low-score" | "no-result" | "ambiguous";
/** The list sort: most items first, or lowest best score first. */
export type GroupSort = "items" | "score";

const REASONS: Record<Exclude<ReasonFilter, "all">, string> = {
  "low-score": "below-threshold",
  "no-result": "no-candidates",
  ambiguous: "ambiguous",
};

/** How far below its threshold a group may score and still be one-click accepted. */
export const NEAR_THRESHOLD = 0.1;

/** groupName is the name a list row shows and the search reads. */
export function groupName(group: UnmatchedGroup, hint: FolderHint | undefined): string {
  return group.candidateTitle || hint?.title || group.items[0]?.title || group.key;
}

/**
 * listGroups applies the search text and reason filter, then the sort. The
 * search matches the group name, folder title and item titles, case ignored.
 * Both sorts keep the incoming order between equal groups.
 */
export function listGroups(
  groups: readonly UnmatchedGroup[],
  hints: (group: UnmatchedGroup) => FolderHint | undefined,
  options: { query: string; reason: ReasonFilter; sort: GroupSort },
): UnmatchedGroup[] {
  const query = options.query.trim().toLocaleLowerCase();
  const filtered = groups.filter((group) => {
    if (options.reason !== "all" && group.reason !== REASONS[options.reason]) return false;
    if (!query) return true;
    const hint = hints(group);
    return [groupName(group, hint), hint?.folder ?? "", ...group.items.map((item) => item.title)]
      .join("\n")
      .toLocaleLowerCase()
      .includes(query);
  });
  if (options.sort === "items") return filtered;
  return filtered
    .map((group, index) => ({ group, index }))
    .sort((a, b) => a.group.confidence - b.group.confidence || a.index - b.index)
    .map(({ group }) => group);
}

/**
 * oneClick reports whether a group's recorded best candidate is safe to accept
 * in one click: it missed the threshold by at most NEAR_THRESHOLD and its
 * title equals the folder's title, punctuation and case ignored.
 */
export function oneClick(group: UnmatchedGroup, hint: FolderHint | undefined): boolean {
  if (group.reason !== "below-threshold" || !group.candidateID || !hint?.title) return false;
  if (group.confidence < group.threshold - NEAR_THRESHOLD) return false;
  const a = comparable(group.candidateTitle);
  return a !== "" && a === comparable(hint.title);
}

function comparable(title: string): string {
  return title
    .normalize("NFKD")
    .replace(/\p{M}/gu, "")
    .toLocaleLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim();
}

import type { FixMatchCandidateInfo, UnmatchedItemInfo } from "@/lib/graphql/types";

/** The scraper id the queue records for a source with no catalog to search. */
export const MANUAL_SCRAPER_ID = "manual";

/**
 * An UnmatchedGroup is every queued row that failed the same way against the
 * same best guess: one plugin and scraper, one candidate (or candidate title
 * when the scraper returned no id). Items under one parent folder usually land
 * in one group, so one fix can resolve all of them.
 */
export interface UnmatchedGroup {
  key: string;
  pluginID: string;
  scraperID: string;
  candidateID: string;
  candidateTitle: string;
  /** The taxonomy word most rows in the group carry ("" when none did). */
  reason: string;
  /** The best confidence any row in the group reached. */
  confidence: number;
  threshold: number;
  items: UnmatchedItemInfo[];
}

// An episode marker ("S01E02", "s1 e2e3", "1x02") and anything after it.
const EPISODE_MARKER = /(?:^|[\s-])(?:s\d{1,2}\s*e\d{1,3}(?:\s*e\d{1,3})*|\d{1,2}x\d{1,3})\b.*$/i;
// A trailing part or episode word with its number ("Part 3", "Episode 4", "Ep. 5").
const TRAILING_PART = /(?:^|[\s-])(?:part|pt|episode|ep|chapter|e)\.?\s*\d{1,3}$/i;
// A trailing bare number ("Show - 05", "Show 7"). Four-digit years stay.
const TRAILING_NUMBER = /(?:^|\s|-)\d{1,3}$/;

/**
 * seriesTitle is the title a file shares with its siblings: the episode or
 * part marker and the separators around it are removed, and the rest is
 * case-folded. It returns "" when nothing but a marker is left.
 */
export function seriesTitle(title: string): string {
  const spaced = title.replace(/[._]+/g, " ").replace(/\s+/g, " ").trim();
  const stripped = spaced
    .replace(EPISODE_MARKER, "")
    .replace(TRAILING_PART, "")
    .replace(TRAILING_NUMBER, "");
  return stripped
    .replace(/^[\s\-–—:,]+|[\s\-–—:,]+$/g, "")
    .trim()
    .toLowerCase();
}

/**
 * groupKey is the identity rows must share to be fixed together. Rows with no
 * guess at all group by their series-like title, so the files of one folder
 * stay together.
 */
export function groupKey(item: UnmatchedItemInfo): string {
  const series = item.candidateID || item.candidateTitle ? "" : seriesTitle(item.title);
  const guess = item.candidateID
    ? `id:${item.candidateID}`
    : item.candidateTitle
      ? `title:${item.candidateTitle}`
      : series
        ? `series:${series}`
        : `media:${item.mediaID}`;
  return `${item.pluginID}\u0000${item.scraperID}\u0000${guess}`;
}

/** The panel's latest catalog search for one group. */
export interface GroupSearchResult {
  results: readonly FixMatchCandidateInfo[];
  /** The id of the result the search ranks first ("" when there is none). */
  topID: string;
}

/**
 * groupBestCandidate is the one best candidate of a group, shared by the row,
 * the panel, Enter and bulk "Match best": the pipeline's candidate when the
 * group has one (enriched by a search result with the same id), otherwise the
 * top result of the panel's search. A source with no catalog has none.
 */
export function groupBestCandidate(
  group: UnmatchedGroup,
  search?: GroupSearchResult | null,
): FixMatchCandidateInfo | undefined {
  if (group.scraperID === MANUAL_SCRAPER_ID) return undefined;
  const results = search?.results ?? [];
  if (group.candidateID) {
    const found = results.find((candidate) => candidate.id === group.candidateID);
    return {
      id: group.candidateID,
      title: group.candidateTitle || group.candidateID,
      pluginID: group.pluginID,
      scraperID: group.scraperID,
      confidence: group.confidence,
      threshold: group.threshold,
      scored: group.reason !== "unscored",
      reason: group.reason,
      year: found?.year,
      summary: found?.summary,
      artwork: found?.artwork,
    };
  }
  return results.find((candidate) => candidate.id === search?.topID) ?? results[0];
}

/** What a match writes: the candidate's identity and the title the summary names. */
export interface MatchCandidateTarget {
  pluginID: string;
  scraperID: string;
  candidateID: string;
  title: string;
  year?: number;
}

export function toMatchTarget(
  group: UnmatchedGroup,
  candidate: FixMatchCandidateInfo,
): MatchCandidateTarget {
  return {
    pluginID: candidate.pluginID || group.pluginID,
    scraperID: candidate.scraperID || group.scraperID,
    candidateID: candidate.id,
    title: candidate.title,
    year: candidate.year,
  };
}

/** candidateLabel is a candidate's title with its year, as summaries and dialogs name it. */
export function candidateLabel(candidate: { title: string; year?: number }): string {
  return candidate.year ? `${candidate.title} (${candidate.year})` : candidate.title;
}

/**
 * groupUnmatched folds queue rows into groups, largest first, keeping queue
 * order inside a group and between groups of equal size.
 */
export function groupUnmatched(items: UnmatchedItemInfo[]): UnmatchedGroup[] {
  const byKey = new Map<string, UnmatchedGroup>();
  for (const item of items) {
    const key = groupKey(item);
    let group = byKey.get(key);
    if (!group) {
      group = {
        key,
        pluginID: item.pluginID,
        scraperID: item.scraperID,
        candidateID: item.candidateID ?? "",
        candidateTitle: item.candidateTitle ?? "",
        reason: "",
        confidence: item.confidence,
        threshold: item.threshold,
        items: [],
      };
      byKey.set(key, group);
    }
    group.items.push(item);
    group.confidence = Math.max(group.confidence, item.confidence);
  }
  const groups = [...byKey.values()];
  for (const group of groups) group.reason = commonReason(group.items);
  return groups
    .map((group, index) => ({ group, index }))
    .sort((a, b) => b.group.items.length - a.group.items.length || a.index - b.index)
    .map(({ group }) => group);
}

function commonReason(items: UnmatchedItemInfo[]): string {
  const counts = new Map<string, number>();
  for (const item of items) {
    const reason = item.failureReason ?? "";
    counts.set(reason, (counts.get(reason) ?? 0) + 1);
  }
  let best = "";
  let bestCount = 0;
  for (const [reason, count] of counts) {
    if (count > bestCount) {
      best = reason;
      bestCount = count;
    }
  }
  return best;
}

/** What a folder name says about the entry its files belong to. */
export interface FolderHint {
  /** The folder name as it appears on disk. */
  folder: string;
  /** The name with the year, qualifier and any id tag removed. */
  title: string;
  year?: number;
  /**
   * A bracketed country or edition code such as "US" that can lower a title
   * match. A bracketed word that is part of the name ("Dogs Behaving (Very)
   * Badly") stays in the title.
   */
  qualifier?: string;
}

const YEAR = /[([]\s*((?:18|19|20)\d{2})\s*[)\]]/;
const BARE_TRAILING_YEAR = /[\s._-]((?:18|19|20)\d{2})$/;
const QUALIFIER = /[([]\s*(\p{Lu}{2,4})\s*[)\]]/u;
const ID_TAG = /[{[][a-z]+[-=][^}\]]+[}\]]/gi;
// "Alien 3", "Disc 2": a short word and a number. Such a folder may be a
// title of its own or may only number its siblings, so it is skipped only
// when its parent carries a year or qualifier, or the word is a common
// sibling marker.
const NUMBERED_SUBFOLDER = /^\p{L}{1,12}[\s._-]*\d{1,3}$/u;
const SIBLING_MARKER =
  /^(?:cd|dvd|disc|disk|part|pt|vol|volume|book|chapter|series|season|s)[\s._-]*\d{1,3}$/i;

/**
 * folderHint reads the folder nearest a file path that names the entry. A
 * numbered folder ("Disc 2") gives way to its parent when the parent carries a
 * year or the folder is a common sibling marker; otherwise the nearest folder
 * wins, so a dated grandparent never replaces it. It returns undefined for a
 * path with no folder.
 */
export function folderHint(path: string | undefined): FolderHint | undefined {
  if (!path) return undefined;
  const folders = path
    .split(/[\\/]+/)
    .filter(Boolean)
    .slice(0, -1)
    .reverse()
    .slice(0, 3);
  let i = 0;
  while (i + 1 < folders.length && NUMBERED_SUBFOLDER.test(folders[i])) {
    const parent = parseFolderName(folders[i + 1]);
    const named = parent.year !== undefined || parent.qualifier !== undefined;
    if (!named && !SIBLING_MARKER.test(folders[i])) break;
    i++;
  }
  const folder = folders[i];
  if (!folder) return undefined;
  return parseFolderName(folder);
}

export type ReasonFilter = "all" | "near" | "none" | "ambiguous";
export type SortOrder = "most-files" | "closest" | "lowest-score" | "name";

/** filterByLibrary keeps rows of libraryID; rows with no library show only under all libraries. */
export function filterByLibrary(
  items: readonly UnmatchedItemInfo[],
  libraryID: string,
): UnmatchedItemInfo[] {
  if (!libraryID) return [...items];
  return items.filter((item) => item.libraryID === libraryID);
}

/** groupDisplayTitle returns the row title: folder name first, else first item title. */
export function groupDisplayTitle(group: UnmatchedGroup, hint?: FolderHint): string {
  return hint?.folder || group.items[0]?.title || group.candidateTitle || group.key;
}

/** isJustUnderThreshold is true when a below-threshold group is within 0.15 of its threshold. */
export function isJustUnderThreshold(group: UnmatchedGroup): boolean {
  return (
    group.reason === "below-threshold" &&
    group.threshold > 0 &&
    group.confidence >= group.threshold - 0.15 - 1e-9
  );
}

export function matchesSearch(
  group: UnmatchedGroup,
  paths: Record<string, string>,
  query: string,
): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  const hint = folderHint(paths[group.items[0]?.mediaID ?? ""]);
  if (hint?.folder.toLowerCase().includes(q)) return true;
  if (hint?.title.toLowerCase().includes(q)) return true;
  if (group.candidateTitle.toLowerCase().includes(q)) return true;
  return group.items.some((item) => item.title.toLowerCase().includes(q));
}

export function matchesReasonFilter(group: UnmatchedGroup, filter: ReasonFilter): boolean {
  switch (filter) {
    case "all":
      return true;
    case "near":
      return isJustUnderThreshold(group);
    case "none":
      return group.reason === "no-candidates";
    case "ambiguous":
      return group.reason === "ambiguous";
  }
}

export function countReasons(groups: readonly UnmatchedGroup[]): {
  all: number;
  near: number;
  none: number;
  ambiguous: number;
  /**
   * The threshold the "just under" groups share, or undefined when they do
   * not all share one. With no such group it is the first below-threshold
   * group's, else the first known threshold, else 75%.
   */
  nearThreshold: number | undefined;
} {
  let near = 0;
  let none = 0;
  let ambiguous = 0;
  const nearThresholds = new Set<number>();
  let belowThreshold: number | undefined;
  for (const group of groups) {
    if (isJustUnderThreshold(group)) {
      near++;
      nearThresholds.add(group.threshold);
    } else if (
      group.reason === "below-threshold" &&
      belowThreshold === undefined &&
      group.threshold > 0
    ) {
      belowThreshold = group.threshold;
    }
    if (group.reason === "no-candidates") none++;
    if (group.reason === "ambiguous") ambiguous++;
  }
  const fallbackThreshold = groups.find((g) => g.threshold > 0)?.threshold ?? 0.75;
  const nearThreshold =
    near > 0
      ? nearThresholds.size === 1
        ? [...nearThresholds][0]
        : undefined
      : (belowThreshold ?? fallbackThreshold);
  return { all: groups.length, near, none, ambiguous, nearThreshold };
}

function hasScore(group: UnmatchedGroup): boolean {
  return group.reason !== "no-candidates" && group.reason !== "unscored";
}

export function sortGroups(
  groups: readonly UnmatchedGroup[],
  paths: Record<string, string>,
  sort: SortOrder,
): UnmatchedGroup[] {
  return groups
    .map((group, index) => ({ group, index }))
    .sort((a, b) => {
      switch (sort) {
        case "most-files":
          return b.group.items.length - a.group.items.length || a.index - b.index;
        case "closest": {
          const aScored = hasScore(a.group);
          const bScored = hasScore(b.group);
          if (aScored !== bScored) return aScored ? -1 : 1;
          const diff =
            Math.abs(a.group.confidence - a.group.threshold) -
            Math.abs(b.group.confidence - b.group.threshold);
          if (Math.abs(diff) > 1e-9) return diff;
          return b.group.items.length - a.group.items.length || a.index - b.index;
        }
        case "lowest-score": {
          const aScored = hasScore(a.group);
          const bScored = hasScore(b.group);
          if (aScored !== bScored) return aScored ? -1 : 1;
          const diff = a.group.confidence - b.group.confidence;
          if (Math.abs(diff) > 1e-9) return diff;
          return b.group.items.length - a.group.items.length || a.index - b.index;
        }
        case "name": {
          const aTitle = groupDisplayTitle(
            a.group,
            folderHint(paths[a.group.items[0]?.mediaID ?? ""]),
          );
          const bTitle = groupDisplayTitle(
            b.group,
            folderHint(paths[b.group.items[0]?.mediaID ?? ""]),
          );
          return aTitle.localeCompare(bTitle) || a.index - b.index;
        }
      }
    })
    .map(({ group }) => group);
}

/** parseFolderName splits one folder name into title, year and qualifier. */
export function parseFolderName(folder: string): FolderHint {
  let rest = folder.replace(ID_TAG, " ");
  let year: number | undefined;
  const bracketed = rest.match(YEAR);
  if (bracketed) {
    year = Number(bracketed[1]);
    rest = rest.replace(bracketed[0], " ");
  } else {
    const bare = rest.trim().match(BARE_TRAILING_YEAR);
    if (bare) {
      year = Number(bare[1]);
      rest = rest.trim().slice(0, -bare[0].length);
    }
  }
  let qualifier: string | undefined;
  const q = rest.match(QUALIFIER);
  if (q) {
    qualifier = q[1].trim();
    rest = rest.replace(q[0], " ");
  }
  const title = rest.replace(/[._]+/g, " ").replace(/\s+/g, " ").trim();
  return { folder, title: title || folder, year, qualifier };
}

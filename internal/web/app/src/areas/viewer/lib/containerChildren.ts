import type { RelatedEntityDirection, SourceItem } from "@/lib/graphql/types";
import { artworkSlotURL } from "./artwork";
import { resumeProgress } from "./mediaDetail";

// A container Entity's children (CORE-1786): the ordered Media list
// mediaForEntity returns, grouped by the plugin's kind in first-seen order and
// read for the one child to play next. Nothing here names a plugin kind.

export interface ChildGroup {
  kind: string;
  items: SourceItem[];
}

/** Groups children by kind, keeping the server's order within and across groups. */
export function groupChildrenByKind(items: readonly SourceItem[]): ChildGroup[] {
  const groups: ChildGroup[] = [];
  for (const item of items) {
    const group = groups.find((g) => g.kind === item.kind);
    if (group) group.items.push(item);
    else groups.push({ kind: item.kind, items: [item] });
  }
  return groups;
}

export interface NextUpChild {
  item: SourceItem;
  /** True when the child has a saved position to resume from. */
  resume: boolean;
}

/**
 * The children numbered in group 0 beside siblings numbered 1 and up: an
 * index but no positive sequence. The server omits a stored sequence of 0, so
 * such an item arrives with an index alone (CORE-3081). A list with no
 * positive sequence has no other group to prefer, and an item with no
 * ordinals at all is never set aside.
 */
function groupZeroOf(items: readonly SourceItem[]): ReadonlySet<SourceItem> {
  if (!items.some((item) => (item.sequence ?? 0) > 0)) return new Set();
  return new Set(items.filter((item) => !((item.sequence ?? 0) > 0) && (item.index ?? 0) > 0));
}

/**
 * The child the container's primary action plays: the first one in progress,
 * else the first not yet finished outside group 0, else the first unfinished
 * in group 0, else (all finished) the first outside group 0. Group 0 sorts
 * first but plays last, so play starts in group 1 while group 0 stays listed
 * and playable (CORE-3081). Locked and non-playable children are
 * skipped. Null when nothing can play.
 */
export function nextUpChild(items: readonly SourceItem[]): NextUpChild | null {
  const playable = items.filter((item) => item.kind === "media" && !item.locked);
  const inProgress = playable.find((item) => resumeProgress(item));
  if (inProgress) return { item: inProgress, resume: true };
  const groupZero = groupZeroOf(playable);
  const unfinished = playable.filter((item) => item.engagement?.completed !== true);
  const next = unfinished.find((item) => !groupZero.has(item)) ?? unfinished[0];
  if (next) return { item: next, resume: false };
  const replay = playable.find((item) => !groupZero.has(item)) ?? playable[0];
  return replay ? { item: replay, resume: false } : null;
}

/** The child's still: a thumb slot first, then its backdrop, then its poster. */
export function childThumbURL(item: SourceItem): string {
  return (
    artworkSlotURL(item, "thumb") ||
    artworkSlotURL(item, "backdrop") ||
    artworkSlotURL(item, "poster")
  );
}

/** The related-group fields the child-container walk reads. */
interface RelatedContainerGroup {
  archetype?: string;
  direction?: RelatedEntityDirection;
  items: readonly SourceItem[];
}

/**
 * The child containers a container with no Media of its own plays through, in
 * the order to try them: the first related child group whose archetype is a
 * container, its unlocked items with children left to finish first, then the
 * rest. Empty when there is no such group. Ids in `skip` (containers already
 * visited) are left out, so a group of only those does not count. Parent
 * groups never count, so in a tree three or more containers deep a parent
 * sorting first cannot stand in for a child (CORE-2036).
 */
export function childContainerCandidates(
  groups: readonly RelatedContainerGroup[] | undefined,
  skip?: ReadonlySet<string>,
): SourceItem[] {
  for (const group of groups ?? []) {
    if (group.direction !== "child" || group.archetype !== "container") continue;
    const items = skip ? group.items.filter((item) => !skip.has(item.id)) : group.items;
    const playable = playOrder(items);
    if (playable.length > 0) return playable;
  }
  return [];
}

/**
 * The child container a container with no Media of its own plays next: the
 * first of childContainerCandidates. Null when there is none.
 */
export function nextUpChildContainer(
  groups: readonly RelatedContainerGroup[] | undefined,
): SourceItem | null {
  return childContainerCandidates(groups)[0] ?? null;
}

/**
 * The container cards a rolled-up Media list plays through, in the order to
 * try them (CORE-3058): its unlocked cards with children left first, then the
 * rest. Empty when the list has no container card. The page moves on when one
 * turns out to hold nothing it can play (only locked Media, say).
 */
export function rolledContainerCandidates(items: readonly SourceItem[]): SourceItem[] {
  return playOrder(items.filter((item) => item.kind === "entity"));
}

/** Unlocked containers, those with children left first, else in order. */
function playOrder(items: readonly SourceItem[]): SourceItem[] {
  const unlocked = items.filter((item) => !item.locked);
  return [
    ...unlocked.filter(hasChildrenLeft),
    ...unlocked.filter((item) => !hasChildrenLeft(item)),
  ];
}

/** Whether the next-up child is a finished item played again (nothing is left). */
export function nextUpFinished(next: NextUpChild): boolean {
  return !next.resume && next.item.engagement?.completed === true;
}

/** Whether a rolled-up Media list has a container card with children left. */
export function rolledContainerLeft(items: readonly SourceItem[]): boolean {
  return items.some((item) => item.kind === "entity" && !item.locked && hasChildrenLeft(item));
}

/**
 * Whether a container still has children to finish. The server omits zero
 * counts, so a container with a total but no remaining count is finished; one
 * with no counts at all is unknown and counts as unfinished.
 */
function hasChildrenLeft(item: SourceItem): boolean {
  const engagement = item.engagement;
  if (engagement?.completed === true) return false;
  if (engagement?.remainingCount !== undefined) return engagement.remainingCount > 0;
  return !engagement?.totalCount;
}

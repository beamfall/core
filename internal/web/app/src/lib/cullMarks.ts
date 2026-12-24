// The media manager's cull marks (star rating plus pick/reject). Core stores none of them, so they
// live in this tab's sessionStorage, scoped to the server, the acting Profile and the Library: they
// survive leaving the page and reloading it, and go when the tab closes or this device is removed.
// Records hold only opaque Media IDs and the mark. The viewer's own photo culling flags are a
// separate, longer-lived record (photoCullStore.ts).
//
// A Revealed session never writes, as for photo culling: its marks live in memory and are dropped
// at the next identity transition. Marks that storage refuses are kept the same way.

export type CullMarkFlag = "pick" | "reject" | "unflagged";

export interface CullMark {
  rating: number;
  flag: CullMarkFlag;
}

export type CullMarks = Record<string, CullMark>;

export interface CullMarkScope {
  server: string;
  profileID: string;
  libraryID: string;
  revealed: boolean;
}

const PREFIX = "beamfall.cullMarks.v1.";
const memory = new Map<string, CullMarks>();

function recordKey({ server, profileID, libraryID }: CullMarkScope): string {
  return PREFIX + [server, profileID, libraryID].map(encodeURIComponent).join("|");
}

function memoryKey(scope: CullMarkScope): string {
  return `${scope.revealed ? "revealed" : "plain"}|${recordKey(scope)}`;
}

function isMark(value: unknown): value is CullMark {
  if (typeof value !== "object" || value === null) return false;
  const { rating, flag } = value as Partial<CullMark>;
  return (
    Number.isInteger(rating) &&
    Number(rating) >= 0 &&
    Number(rating) <= 5 &&
    (flag === "pick" || flag === "reject" || flag === "unflagged")
  );
}

export function readCullMarks(scope: CullMarkScope): CullMarks {
  const held = memory.get(memoryKey(scope));
  if (held) return held;
  if (scope.revealed) return {};
  try {
    const parsed: unknown = JSON.parse(sessionStorage.getItem(recordKey(scope)) ?? "{}");
    if (typeof parsed !== "object" || parsed === null) return {};
    return Object.fromEntries(Object.entries(parsed).filter(([, mark]) => isMark(mark)));
  } catch {
    return {};
  }
}

/** Changes one item's mark and returns the Library's marks. */
export function setCullMark(
  scope: CullMarkScope,
  mediaID: string,
  change: Partial<CullMark>,
): CullMarks {
  const marks = { ...readCullMarks(scope) };
  const current: CullMark = marks[mediaID] ?? { rating: 0, flag: "unflagged" };
  const next: CullMark = { ...current, ...change };
  if (next.rating === 0 && next.flag === "unflagged") delete marks[mediaID];
  else marks[mediaID] = next;
  if (!scope.revealed) {
    try {
      if (Object.keys(marks).length === 0) sessionStorage.removeItem(recordKey(scope));
      else sessionStorage.setItem(recordKey(scope), JSON.stringify(marks));
      memory.delete(memoryKey(scope));
      return marks;
    } catch {
      // Full or blocked: held in memory below.
    }
  }
  memory.set(memoryKey(scope), marks);
  return marks;
}

/** Drops the marks held in memory: the signed-in identity changed. */
export function clearCullMarkMemory(): void {
  memory.clear();
}

/** Drops every mark in this tab: this device is being removed. */
export function clearCullMarks(): void {
  memory.clear();
  try {
    for (const key of Object.keys(sessionStorage)) {
      if (key.startsWith(PREFIX)) sessionStorage.removeItem(key);
    }
  } catch {
    // Blocked storage holds no marks.
  }
}

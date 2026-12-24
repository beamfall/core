// The media manager's cull marks (star rating plus pick/reject). Core stores none of them, and any
// of them may name restricted media: Reveal belongs to the server session, so another tab can
// reveal items this tab still takes for ordinary ones. Marks are therefore never written to browser
// storage. They live in memory, scoped to the server, Profile, Reveal state and Library: they
// survive moving around the app, and photoCullStore.ts drops them when the signed-in identity
// changes or this device is removed. While any exist, a reload or a closing tab warns first.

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

const memory = new Map<string, CullMarks>();

function scopeKey({ server, profileID, libraryID, revealed }: CullMarkScope): string {
  return JSON.stringify([server, profileID, libraryID, revealed]);
}

function onUnload(event: BeforeUnloadEvent): void {
  event.preventDefault();
}

export function readCullMarks(scope: CullMarkScope): CullMarks {
  return memory.get(scopeKey(scope)) ?? {};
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
  if (Object.keys(marks).length > 0) memory.set(scopeKey(scope), marks);
  else memory.delete(scopeKey(scope));
  if (memory.size > 0) window.addEventListener("beforeunload", onUnload);
  else window.removeEventListener("beforeunload", onUnload);
  return marks;
}

/** Drops every mark: the signed-in identity changed, or this device is being removed. */
export function clearCullMarks(): void {
  memory.clear();
  window.removeEventListener("beforeunload", onUnload);
}

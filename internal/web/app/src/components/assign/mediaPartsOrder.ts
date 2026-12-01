import type { MediaFileDetail } from "@/lib/graphql/types";

export interface PartRow {
  /** The Part ID the store's Parts verbs take: the file's content fingerprint. */
  id: string;
  name: string;
}

/** One row per live Part in the server's playback order, named by file. */
export function partRows(files: readonly MediaFileDetail[]): PartRow[] {
  const seen = new Set<string>();
  const rows: PartRow[] = [];
  for (const file of files) {
    if (!file.contentFingerprint || seen.has(file.contentFingerprint)) continue;
    seen.add(file.contentFingerprint);
    rows.push({ id: file.contentFingerprint, name: partName(file.path) });
  }
  return rows;
}

export function partName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, "");
  return trimmed.slice(Math.max(trimmed.lastIndexOf("/"), trimmed.lastIndexOf("\\")) + 1);
}

/** Moves one entry to a new index, leaving the input untouched. */
export function moveItem<T>(items: readonly T[], from: number, to: number): T[] {
  const next = [...items];
  if (from < 0 || from >= next.length || to < 0 || to >= next.length) return next;
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}

export function sameOrder(a: readonly PartRow[], b: readonly PartRow[]): boolean {
  return a.length === b.length && a.every((row, index) => row.id === b[index].id);
}

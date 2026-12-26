// Keep the visible span plus a page on either side. Late responses outside
// that range must not displace the pages the viewer just scrolled to.
export function trimPages<T>(
  pages: Map<number, T>,
  first: number,
  last: number,
  stale?: Set<number>,
) {
  for (const index of pages.keys()) {
    if (index >= first - 1 && index <= last + 1) continue;
    pages.delete(index);
    stale?.delete(index);
  }
}

export const browsePages = 3;
export type Numbered<T> = T & { number: number };
export function keepPage<T>(pages: Numbered<T>[], page: Numbered<T>, back: boolean) {
  const others = pages.filter((p) => p.number !== page.number);
  return back ? [page, ...others].slice(0, browsePages) : [...others, page].slice(-browsePages);
}

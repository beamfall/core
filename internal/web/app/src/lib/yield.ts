/**
 * Yields control back to the browser main thread so pending user input and
 * rendering can run between heavy client-side processing chunks.
 * Uses `scheduler.yield()` when available, falling back to `setTimeout(0)`.
 */
export function yieldToMain(): Promise<void> {
  const g = globalThis as typeof globalThis & {
    scheduler?: { yield?: () => Promise<void> };
  };
  if (typeof g.scheduler?.yield === "function") {
    return g.scheduler.yield();
  }
  return new Promise((resolve) => {
    setTimeout(resolve, 0);
  });
}

/**
 * Transforms a list in slices, yielding to the main thread whenever work
 * exceeds `budgetMs` (default 50ms, the INP long-task boundary).
 */
export async function mapWithYield<T, R>(
  items: readonly T[],
  mapper: (item: T, index: number) => R,
  budgetMs = 50,
): Promise<R[]> {
  const out: R[] = [];
  let deadline = performance.now() + budgetMs;
  for (let index = 0; index < items.length; index += 1) {
    out.push(mapper(items[index]!, index));
    if (index + 1 < items.length && performance.now() >= deadline) {
      await yieldToMain();
      deadline = performance.now() + budgetMs;
    }
  }
  return out;
}

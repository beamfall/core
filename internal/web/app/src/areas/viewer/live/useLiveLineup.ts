import { useCallback, useEffect, useState } from "react";
import { fetchLiveSources, type LiveSource } from "@/lib/graphql/live";

/** Wall-clock milliseconds, ticking every `everyMs` so now/next and the guide's now line move. */
export function useNow(everyMs = 30_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), everyMs);
    return () => window.clearInterval(timer);
  }, [everyMs]);
  return now;
}

export interface LiveLineup {
  /** null until the first read settles. */
  sources: LiveSource[] | null;
  error: boolean;
  reload: () => void;
}

/** A live Library's lineup with now/next, read again on `reload`. */
export function useLiveLineup(libraryID: string): LiveLineup {
  const [sources, setSources] = useState<LiveSource[] | null>(null);
  const [error, setError] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    fetchLiveSources(libraryID, { signal: controller.signal }).then(
      (next) => {
        setSources(next);
        setError(false);
      },
      () => {
        if (!controller.signal.aborted) setError(true);
      },
    );
    return () => controller.abort();
  }, [libraryID, attempt]);

  const reload = useCallback(() => setAttempt((count) => count + 1), []);
  return { sources, error, reload };
}

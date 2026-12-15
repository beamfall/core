import { useEffect, useState } from "react";

/**
 * Delays exposing a loading flag by `delayMs` (default 120ms) so fast cached
 * or prefetched navigations resolve cleanly without flashing a 1-frame skeleton.
 */
export function useDelayedLoading(loading: boolean, delayMs = 120): boolean {
  const [visible, setVisible] = useState(() => loading && delayMs <= 0);

  useEffect(() => {
    if (!loading) {
      setVisible(false);
      return;
    }
    if (delayMs <= 0) {
      setVisible(true);
      return;
    }
    setVisible(false);
    const timer = setTimeout(() => setVisible(true), delayMs);
    return () => clearTimeout(timer);
  }, [loading, delayMs]);

  return loading && visible;
}

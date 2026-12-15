import { useEffect, useState } from "react";

export const ROUTE_PROGRESS_DELAY_MS = 150;

/**
 * Subtle 2px top-of-viewport progress indicator shown when a route transition
 * or Suspense load takes longer than 150ms.
 */
export function RouteProgressBar({
  active = true,
  delayMs = ROUTE_PROGRESS_DELAY_MS,
}: {
  active?: boolean;
  delayMs?: number;
}) {
  const [visible, setVisible] = useState(false);

  useEffect(() => {
    if (!active) {
      setVisible(false);
      return;
    }
    const timer = window.setTimeout(() => setVisible(true), delayMs);
    return () => window.clearTimeout(timer);
  }, [active, delayMs]);

  if (!visible) return null;

  return (
    <div className="bf-route-progress" aria-hidden="true" data-testid="route-progress-bar">
      <div className="bf-route-progress-bar" />
    </div>
  );
}

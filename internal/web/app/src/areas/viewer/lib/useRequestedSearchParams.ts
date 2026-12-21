import { startTransition, useCallback, useOptimistic } from "react";
import { useSearchParams } from "react-router";

/**
 * The URL's search params, and the ones last asked for. The router applies a
 * change as a transition, so on a slow page the URL's lag behind. Controls show
 * and build on the requested ones: otherwise a search typed or a filter picked
 * meanwhile is overwritten by the older state (CORE-2568).
 */
export function useRequestedSearchParams() {
  const [searchParams, setSearchParams] = useSearchParams();
  const [requestedParams, setRequested] = useOptimistic(searchParams);
  const requestParams = useCallback(
    (params: URLSearchParams) =>
      startTransition(() => {
        setRequested(params);
        setSearchParams(params, { replace: true });
      }),
    [setRequested, setSearchParams],
  );
  return { searchParams, requestedParams, requestParams };
}

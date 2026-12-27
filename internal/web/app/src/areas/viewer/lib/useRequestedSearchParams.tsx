import {
  createContext,
  type ReactNode,
  startTransition,
  useCallback,
  useContext,
  useMemo,
  useOptimistic,
} from "react";
import { useSearchParams } from "react-router";

type RequestedSearchParams = {
  searchParams: URLSearchParams;
  requestedParams: URLSearchParams;
  requestParams: (params: URLSearchParams, options?: { replace: boolean }) => void;
};

const Context = createContext<RequestedSearchParams | null>(null);

/**
 * Shares the URL's search params, and the ones last asked for, with everything
 * on a page that changes them. The router applies a change as a transition, so
 * on a slow page the URL's lag behind. Controls show and build on the requested
 * ones: otherwise a search typed, a filter picked or a view opened meanwhile is
 * overwritten by the older state (CORE-2568).
 */
export function useOptimisticSearchParams(): RequestedSearchParams {
  const [searchParams, setSearchParams] = useSearchParams();
  const [requestedParams, setRequested] = useOptimistic(searchParams);
  const requestParams = useCallback(
    (params: URLSearchParams, { replace } = { replace: true }) =>
      startTransition(() => {
        setRequested(params);
        setSearchParams(params, { replace });
      }),
    [setRequested, setSearchParams],
  );
  return useMemo(
    () => ({ searchParams, requestedParams, requestParams }),
    [searchParams, requestedParams, requestParams],
  );
}

export function RequestedSearchParamsProvider({ children }: { children: ReactNode }) {
  const value = useOptimisticSearchParams();
  return <Context value={value}>{children}</Context>;
}

export function useRequestedSearchParams(): RequestedSearchParams {
  const value = useContext(Context);
  if (!value) throw new Error("useRequestedSearchParams needs its provider");
  return value;
}

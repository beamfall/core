import { useEffect, useState } from "react";
import { deleteJSON, getIdentityEpochSignal, getJSON, postJSON, putJSON } from "./api";
import { isBeamfallAppStoreHost } from "./beamfallHost";

export type LibraryRequestMediaType = "movie" | "tv";

export type LibraryRequestStatus = "pending" | "approved" | "processing" | "available" | "declined";

export interface LibraryRequestsStatusInfo {
  enabled: boolean;
  searchSupported: boolean;
}

export interface LibraryRequestInfo {
  id: string;
  profileID: string;
  profileName?: string;
  mediaType: LibraryRequestMediaType;
  externalID: string;
  title: string;
  year: number;
  posterURL: string;
  overview: string;
  seasons: number[];
  status: LibraryRequestStatus;
  externalRequestID?: string;
  note?: string;
  inLibrary: boolean;
  localMediaID?: string;
  localEntityID?: string;
  createdAt: string;
  updatedAt: string;
}

export interface LibraryRequestSearchResult {
  tmdbID: number;
  mediaType: LibraryRequestMediaType;
  externalID: string;
  title: string;
  year: number;
  posterURL: string;
  overview: string;
  inLibrary: boolean;
  localMediaID?: string;
  localEntityID?: string;
  requestID?: string;
  requestStatus?: LibraryRequestStatus;
}

export interface CreateLibraryRequestPayload {
  mediaType: LibraryRequestMediaType;
  externalID: string;
  tmdbID?: number;
  title: string;
  year?: number;
  posterURL?: string;
  overview?: string;
  seasons?: number[];
  note?: string;
}

export type RequestBridgeMode = "manual" | "seerr";

export interface RequestBridgeConfigInfo {
  enabled: boolean;
  mode: RequestBridgeMode;
  seerrURL: string;
  hasAPIKey: boolean;
  maskedAPIKey?: string;
  autoApprove: boolean;
  updatedAt?: string;
}

export interface ConsoleRequestBridgeResponse {
  config: RequestBridgeConfigInfo;
  requests: LibraryRequestInfo[];
}

export interface SaveRequestBridgePayload {
  enabled: boolean;
  mode: RequestBridgeMode;
  seerrURL: string;
  seerrAPIKey?: string;
  clearAPIKey?: boolean;
  autoApprove: boolean;
}

const DEFAULT_STATUS: LibraryRequestsStatusInfo = {
  enabled: false,
  searchSupported: false,
};

let statusCache: {
  signal: AbortSignal | undefined;
  value: LibraryRequestsStatusInfo;
} | null = null;

export function resetLibraryRequestsStatusCache(): void {
  statusCache = null;
}

export async function fetchLibraryRequestsStatus(
  signal?: AbortSignal,
): Promise<LibraryRequestsStatusInfo> {
  if (isBeamfallAppStoreHost()) {
    return DEFAULT_STATUS;
  }
  const data = await getJSON<LibraryRequestsStatusInfo>("/api/library-requests/status", signal);
  return {
    enabled: Boolean(data?.enabled),
    searchSupported: Boolean(data?.searchSupported),
  };
}

export function useLibraryRequestsStatus(): LibraryRequestsStatusInfo & { loaded: boolean } {
  const epochSignal = getIdentityEpochSignal();
  const appStore = isBeamfallAppStoreHost();
  const activeCache = statusCache;
  const cached =
    !appStore && activeCache && activeCache.signal === epochSignal ? activeCache.value : null;
  const [state, setState] = useState<{
    signal: AbortSignal | undefined;
    value: LibraryRequestsStatusInfo;
    loaded: boolean;
  }>(() => ({
    signal: epochSignal,
    value: cached ?? DEFAULT_STATUS,
    loaded: appStore || cached !== null,
  }));

  useEffect(() => {
    if (appStore) return;
    const currentCache = statusCache;
    if (currentCache && currentCache.signal === epochSignal) {
      setState({ signal: epochSignal, value: currentCache.value, loaded: true });
      return;
    }
    const controller = new AbortController();
    let active = true;
    void fetchLibraryRequestsStatus(controller.signal)
      .then((next) => {
        if (!active) return;
        statusCache = { signal: epochSignal, value: next };
        if (next.enabled || next.searchSupported) {
          setState({ signal: epochSignal, value: next, loaded: true });
        }
      })
      .catch(() => {
        // Leave default disabled status in place without triggering a re-render.
      });
    return () => {
      active = false;
      controller.abort();
    };
  }, [appStore, epochSignal]);

  if (appStore) {
    return { ...DEFAULT_STATUS, loaded: true };
  }
  if (state.signal !== epochSignal) {
    return { ...DEFAULT_STATUS, loaded: false };
  }
  return { ...state.value, loaded: state.loaded };
}

export async function fetchLibraryRequests(signal?: AbortSignal): Promise<LibraryRequestInfo[]> {
  const data = await getJSON<{ requests?: LibraryRequestInfo[] }>("/api/library-requests", signal);
  return Array.isArray(data?.requests) ? data.requests : [];
}

export async function searchLibraryRequests(
  query: string,
  page = 1,
  signal?: AbortSignal,
): Promise<LibraryRequestSearchResult[]> {
  const params = new URLSearchParams({ q: query, page: String(page) });
  const data = await getJSON<{ results?: LibraryRequestSearchResult[] }>(
    `/api/library-requests/search?${params.toString()}`,
    signal,
  );
  return Array.isArray(data?.results) ? data.results : [];
}

export async function createLibraryRequest(
  payload: CreateLibraryRequestPayload,
  signal?: AbortSignal,
): Promise<{ request: LibraryRequestInfo; created: boolean }> {
  return postJSON<{ request: LibraryRequestInfo; created: boolean }>(
    "/api/library-requests",
    payload,
    signal,
  );
}

export async function deleteLibraryRequest(id: string, signal?: AbortSignal): Promise<void> {
  await deleteJSON(`/api/library-requests/${encodeURIComponent(id)}`, signal);
}

export function fetchConsoleRequestBridge(
  signal?: AbortSignal,
): Promise<ConsoleRequestBridgeResponse> {
  return getJSON<ConsoleRequestBridgeResponse>("/api/console/request-bridge", signal);
}

export function saveConsoleRequestBridge(
  payload: SaveRequestBridgePayload,
  signal?: AbortSignal,
): Promise<{ config: RequestBridgeConfigInfo }> {
  return putJSON<{ config: RequestBridgeConfigInfo }>(
    "/api/console/request-bridge",
    payload,
    signal,
  );
}

export function testConsoleRequestBridge(
  payload: { seerrURL?: string; seerrAPIKey?: string } = {},
  signal?: AbortSignal,
): Promise<{ ok: boolean; version: string }> {
  return postJSON<{ ok: boolean; version: string }>(
    "/api/console/request-bridge/test",
    payload,
    signal,
  );
}

export function syncConsoleRequestBridge(
  signal?: AbortSignal,
): Promise<{ synced: number; updated: number; requests: LibraryRequestInfo[] }> {
  return postJSON<{ synced: number; updated: number; requests: LibraryRequestInfo[] }>(
    "/api/console/request-bridge/sync",
    {},
    signal,
  );
}

export function updateConsoleLibraryRequestStatus(
  id: string,
  status: LibraryRequestStatus,
  note = "",
  signal?: AbortSignal,
): Promise<{ request: LibraryRequestInfo }> {
  return postJSON<{ request: LibraryRequestInfo }>(
    `/api/console/library-requests/${encodeURIComponent(id)}/status`,
    { status, note },
    signal,
  );
}

import { type RefObject, useEffect, useRef, useState } from "react";
import { searchResult } from "@/lib/graphql";
import type { HomeMediaView, SearchMode, SearchResultItem } from "@/lib/graphql/types";
import { useHomeMediaView } from "@/lib/session";
import { useEngagementEpoch } from "../actions/engagementSync";
import { mergeSearchPages } from "./searchRows";

/** Pause after the last keystroke before asking the server. */
export const SEARCH_DEBOUNCE_MS = 120;

export interface LiveSearch {
  /** The trimmed query the user has typed; "" means no search. */
  term: string;
  /** A request for `term` is waiting or in flight. */
  loading: boolean;
  /** The last settled result set, or null before any settles. */
  items: SearchResultItem[] | null;
  /** The query `items` answers; lags `term` while loading. */
  resultTerm: string;
  /** The mode the server actually served for `items`. */
  servedMode: SearchMode | null;
  failed: boolean;
  hasMore?: boolean;
  loadingMore: boolean;
  moreFailed: boolean;
  loadMore: () => void;
}

interface Settled {
  mediaView?: HomeMediaView;
  hasMore?: boolean;
  nextOffset: number;
  items: SearchResultItem[] | null;
  resultTerm: string;
  servedMode: SearchMode | null;
  failed: boolean;
}

const NOTHING: Settled = {
  nextOffset: 0,
  items: null,
  resultTerm: "",
  servedMode: null,
  failed: false,
};

// Search as the user types. Each change waits out a short debounce, and both the
// timer and any in-flight request are cancelled when the query moves on, so an
// older, slower response can never replace a newer one.
export function useLiveSearch(query: string, mode: SearchMode, libraryIDs?: string[]): LiveSearch {
  const term = query.trim();
  const libraryKey = libraryIDs === undefined ? "" : libraryIDs.join(",");
  const mediaView = useHomeMediaView();
  const requestScope = JSON.stringify([term, mode, libraryKey]);
  const pageSpan = useRef({ scope: requestScope, offset: 0 });
  const [settled, setSettled] = useState<Settled>(NOTHING);
  const [pending, setPending] = useState("");
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreFailed, setMoreFailed] = useState(false);
  const moreController = useRef<AbortController | null>(null);

  useEffect(() => {
    if (pageSpan.current.scope !== requestScope)
      pageSpan.current = { scope: requestScope, offset: 0 };
    moreController.current?.abort();
    moreController.current = null;
    setLoadingMore(false);
    setMoreFailed(false);
    if (!term) {
      setSettled(NOTHING);
      setPending("");
      return;
    }
    const request = `${requestScope}\n${mediaView}`;
    setPending(request);
    const controller = new AbortController();
    const settle = (next: Settled) => {
      if (controller.signal.aborted) return;
      setSettled({ ...next, mediaView });
      setPending((current) => (current === request ? "" : current));
    };
    async function loadShown() {
      let res =
        libraryIDs === undefined
          ? await searchResult(term, mode, controller.signal)
          : await searchResult(term, mode, controller.signal, undefined, libraryIDs);
      let items = res.items;
      let offset = items.length;
      while (
        !controller.signal.aborted &&
        res.mode === "keyword" &&
        res.hasMore &&
        res.items.length > 0 &&
        offset < pageSpan.current.offset
      ) {
        res =
          libraryIDs === undefined
            ? await searchResult(term, "keyword", controller.signal, { offset })
            : await searchResult(term, "keyword", controller.signal, { offset }, libraryIDs);
        items = mergeSearchPages(items, res.items);
        offset += res.items.length;
      }
      settle({
        items,
        resultTerm: term,
        servedMode: res.mode,
        failed: false,
        hasMore: res.hasMore,
        nextOffset: offset,
      });
    }
    const timer = setTimeout(() => {
      void loadShown().catch(() =>
        settle({ ...NOTHING, items: [], resultTerm: term, failed: true }),
      );
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
      moreController.current?.abort();
    };
    // libraryKey serializes libraryIDs deterministically across renders.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [term, mode, requestScope, mediaView]);

  // A watched, watchlist or rating change leaves the shown rows stale. Ask again
  // and swap each row in place, keeping the order on screen; a failure keeps
  // what was shown and the next change tries again.
  const epoch = useEngagementEpoch();
  const seenEpoch = useRef(epoch);
  const loadedOffset = useRef(0);
  useEffect(() => {
    loadedOffset.current = settled.nextOffset;
  }, [settled.nextOffset]);
  useEffect(() => {
    if (seenEpoch.current === epoch) return;
    seenEpoch.current = epoch;
    if (!term) return;
    const controller = new AbortController();
    const loaded = loadedOffset.current;
    async function refreshLoadedPages() {
      const fresh = new Map<string, SearchResultItem>();
      let offset = 0;
      let requestMode = mode;
      do {
        const res =
          libraryIDs === undefined
            ? await searchResult(term, requestMode, controller.signal, { offset, limit: 50 })
            : await searchResult(
                term,
                requestMode,
                controller.signal,
                { offset, limit: 50 },
                libraryIDs,
              );
        if (controller.signal.aborted) return;
        for (const item of res.items) fresh.set(rowKey(item), item);
        offset += res.items.length;
        if (res.mode !== "keyword" || !res.hasMore || res.items.length === 0) break;
        requestMode = "keyword";
      } while (offset < loaded);
      setSettled((prev) =>
        prev.items && prev.resultTerm === term
          ? { ...prev, items: prev.items.map((item) => fresh.get(rowKey(item)) ?? item) }
          : prev,
      );
    }
    void refreshLoadedPages().catch(() => {});
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [epoch, term, mode, libraryKey, mediaView]);

  function loadMore() {
    if (
      pending ||
      settled.mediaView !== mediaView ||
      loadingMore ||
      !settled.hasMore ||
      settled.resultTerm !== term ||
      settled.servedMode !== "keyword"
    )
      return;
    const controller = new AbortController();
    moreController.current?.abort();
    moreController.current = controller;
    setLoadingMore(true);
    setMoreFailed(false);
    const offset = settled.nextOffset;
    const req =
      libraryIDs === undefined
        ? searchResult(term, "keyword", controller.signal, { offset })
        : searchResult(term, "keyword", controller.signal, { offset }, libraryIDs);
    req
      .then(
        (res) => {
          if (controller.signal.aborted) return;
          pageSpan.current.offset = Math.max(pageSpan.current.offset, offset + res.items.length);
          setSettled((prev) => ({
            ...prev,
            items: mergeSearchPages(prev.items ?? [], res.items),
            nextOffset: offset + res.items.length,
            hasMore: res.mode === "keyword" && res.hasMore === true && res.items.length > 0,
          }));
        },
        () => {
          if (!controller.signal.aborted) setMoreFailed(true);
        },
      )
      .finally(() => {
        if (!controller.signal.aborted) setLoadingMore(false);
      });
  }

  const inView = settled.mediaView === mediaView;
  return {
    term,
    loading: pending !== "" || Boolean(term && settled.mediaView && !inView),
    ...(inView ? settled : NOTHING),
    loadingMore: inView && loadingMore,
    moreFailed: inView && moreFailed,
    loadMore,
  };
}

function rowKey(item: SearchResultItem): string {
  return `${item.kind}:${item.id}`;
}

function isEditable(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName);
}

// Focuses the search field on "/" or Cmd/Ctrl-K from anywhere on the page. "/"
// is left alone while the user is typing in another field.
export function useSearchShortcut(field: RefObject<HTMLInputElement | null>): void {
  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.altKey) return;
      const command = event.metaKey || event.ctrlKey;
      const palette = command && !event.shiftKey && event.key.toLowerCase() === "k";
      const slash = !command && event.key === "/" && !isEditable(event.target);
      if (!palette && !slash) return;
      const input = field.current;
      if (!input) return;
      event.preventDefault();
      input.focus();
      input.select();
    }
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [field]);
}

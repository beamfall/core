import { useEffect, useMemo, useRef, useState } from "react";
import { InlineAlert, StateView } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { fetchItemState, setRating } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { type PhotoCullScope, photoCullServerScope } from "@/lib/photoCullStore";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import { fetchDirectStream } from "../lib/imageViewer";
import {
  fetchLibraryItems,
  LIBRARY_BROWSE_PAGE,
  type LibraryItemsRequest,
} from "../lib/libraryBrowse";
import {
  cullingSet,
  PHOTO_CULL_MAX_ITEMS,
  type PhotoCullRatingApi,
  RatingEchoes,
} from "../lib/photoCull";
import { PhotoCullView } from "./PhotoCullView";

// Loads one culling session's photos with the session's own libraryItems read and hands them
// to PhotoCullView. The gallery keys this component by viewer identity and Library, so a
// Profile, Reveal or sign-in change unmounts it: its reads abort and any late result is dropped
// by the `active` flag, never shown to the next identity. A new search, sort or filter reloads
// in place instead (DESIGN-SYSTEM "Keep Previous Data on Filter / Sort / Search").

export interface PhotoCullSessionProps {
  libraryID: string;
  request: Omit<LibraryItemsRequest, "limit" | "offset" | "libraryID">;
  /**
   * Names the gallery's query (search, sort and filters). A change reloads the photos in place:
   * the previous photos stay, marked busy, until the new set arrives.
   */
  queryKey?: string;
  profileID: string;
  revealed: boolean;
  engagementEpoch: number;
  /**
   * Bumped by the gallery whenever its membership reloads (Hide watched, a rating under a
   * minimum-rating filter, a hidden item). The session re-reads its photos to match.
   */
  membershipEpoch?: number;
  /**
   * The latest membership change came only from an engagement change. When every engagement
   * change since the last reload was an echo of this session's own rating writes, the session
   * keeps its photos instead of re-reading them.
   */
  membershipEngagementOnly?: boolean;
  onExit: () => void;
  /** Test seam: replaces the libraryItems read. */
  loadPage?: typeof fetchLibraryItems;
}

const ratingApi: PhotoCullRatingApi = {
  read: async (mediaID, signal) => (await fetchItemState({ mediaID }, signal)).rating ?? 0,
  write: async (mediaID, rating) => (await setRating({ mediaID }, rating)).rating ?? rating,
};

const imageURL = (mediaID: string) => fetchDirectStream(mediaID);

type Load =
  | { status: "loading" }
  | { status: "failed" }
  // reloadFailed: a membership reload failed after a successful load; the earlier photos stay.
  // reloading: a reload is in flight; the photos on screen are the previous set.
  | {
      status: "ready";
      items: SourceItem[];
      capped: boolean;
      reloadFailed?: boolean;
      reloading?: boolean;
    };

export function PhotoCullSession({
  libraryID,
  request,
  queryKey = "",
  profileID,
  revealed,
  engagementEpoch,
  membershipEpoch = 0,
  membershipEngagementOnly = false,
  onExit,
  loadPage = fetchLibraryItems,
}: PhotoCullSessionProps) {
  const t = useT();
  const [load, setLoad] = useState<Load>({ status: "loading" });
  const [retry, setRetry] = useState(0);

  // The session's own rating writes come back as engagement-changed events with no origin. Each
  // write holds an echo credit, so its echo neither drops the ratings nor reloads the photos;
  // only a change from elsewhere moves ratingsEpoch (the view's re-read) and allows a reload.
  const echoes = useMemo(() => new RatingEchoes(), []);
  const sessionRatingApi = useMemo<PhotoCullRatingApi>(
    () => ({
      read: ratingApi.read,
      write: (mediaID, rating) => echoes.track(ratingApi.write(mediaID, rating)),
    }),
    [echoes],
  );
  const [ratingsEpoch, setRatingsEpoch] = useState(0);
  const seenEngagement = useRef(engagementEpoch);
  const foreignChange = useRef(false);
  // Declared before the membership effect: the gallery's reload for the same change reaches
  // this component only in a later render, after this has classified the change.
  useEffect(() => {
    const moved = engagementEpoch - seenEngagement.current;
    if (moved === 0) return;
    seenEngagement.current = engagementEpoch;
    let foreign = moved < 0;
    for (let step = 0; step < moved; step += 1) if (!echoes.claim()) foreign = true;
    if (!foreign) return;
    foreignChange.current = true;
    setRatingsEpoch((epoch) => epoch + 1);
  }, [engagementEpoch, echoes]);

  const [reload, setReload] = useState(0);
  const seenMembership = useRef(membershipEpoch);
  useEffect(() => {
    if (seenMembership.current === membershipEpoch) return;
    seenMembership.current = membershipEpoch;
    if (membershipEngagementOnly && !foreignChange.current) return;
    foreignChange.current = false;
    setReload((n) => n + 1);
  }, [membershipEpoch, membershipEngagementOnly]);

  // A new query or a membership change reloads in place: the photos on screen stay until the
  // new set arrives, so culling state survives for the photos still in it.
  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    setLoad((current) =>
      current.status === "ready"
        ? { ...current, reloadFailed: false, reloading: true }
        : { status: "loading" },
    );
    (async () => {
      const collected: SourceItem[] = [];
      // One page past the cap tells a capped gallery apart from one that fits exactly. The
      // bound counts gallery items, not photos, so a mixed gallery can end the read with
      // items unread: that is capped too, so the notice says photos may be missing.
      let unread = true;
      for (let offset = 0; offset <= PHOTO_CULL_MAX_ITEMS; offset += LIBRARY_BROWSE_PAGE) {
        const page = await loadPage(
          { ...request, libraryID, limit: LIBRARY_BROWSE_PAGE, offset },
          controller.signal,
        );
        collected.push(...page.items);
        if (page.items.length < LIBRARY_BROWSE_PAGE || offset + page.items.length >= page.total) {
          unread = false;
          break;
        }
      }
      const set = cullingSet(collected);
      return { items: set.items, capped: set.capped || unread };
    })().then(
      (set) => {
        if (active) setLoad({ status: "ready", items: set.items, capped: set.capped });
      },
      () => {
        if (!active) return;
        setLoad((current) =>
          current.status === "ready"
            ? { ...current, reloadFailed: true, reloading: false }
            : { status: "failed" },
        );
      },
    );
    return () => {
      active = false;
      controller.abort();
    };
  }, [libraryID, queryKey, retry, reload]);

  const scope = useMemo<PhotoCullScope>(
    () => ({ server: photoCullServerScope(), profileID, libraryID, revealed }),
    [profileID, libraryID, revealed],
  );

  // A fast load shows nothing rather than flashing the loading line; the status region is
  // there from the start so the line is announced when it appears.
  const showLoading = useDelayedLoading(load.status === "loading");

  if (load.status === "loading") {
    return (
      <p role="status" aria-busy="true" className="text-sm text-[var(--text-muted)]">
        {showLoading ? t("photoCullLoading") : null}
      </p>
    );
  }
  if (load.status === "failed") {
    return (
      <StateView
        kind="error"
        title={t("photoCullLoadFailed")}
        onRetry={() => setRetry((n) => n + 1)}
        retryLabel={t("jobRetryAction")}
        action={
          <Button variant="secondary" size="sm" onClick={onExit}>
            {t("photoCullExit")}
          </Button>
        }
      />
    );
  }
  // The alert sits in a fixed slot before the view, so showing it never remounts the view and
  // the culling state (selection, focus, compare) survives a failed reload.
  return (
    <div aria-busy={load.reloading || undefined}>
      {load.reloadFailed && (
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <InlineAlert tone="danger">{t("photoCullReloadFailed")}</InlineAlert>
          <Button variant="outline" size="sm" onClick={() => setRetry((n) => n + 1)}>
            {t("jobRetryAction")}
          </Button>
        </div>
      )}
      <PhotoCullView
        items={load.items}
        capped={load.capped}
        scope={scope}
        ratingApi={sessionRatingApi}
        imageURL={imageURL}
        engagementEpoch={ratingsEpoch}
        onExit={onExit}
      />
    </div>
  );
}

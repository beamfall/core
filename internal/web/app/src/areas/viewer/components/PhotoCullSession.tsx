import { useEffect, useMemo, useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { fetchItemState, setRating } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { type PhotoCullScope, photoCullServerScope } from "@/lib/photoCullStore";
import { fetchDirectStream } from "../lib/imageViewer";
import {
  fetchLibraryItems,
  LIBRARY_BROWSE_PAGE,
  type LibraryItemsRequest,
} from "../lib/libraryBrowse";
import { cullingSet, PHOTO_CULL_MAX_ITEMS, type PhotoCullRatingApi } from "../lib/photoCull";
import { PhotoCullView } from "./PhotoCullView";

// Loads one culling session's photos with the session's own libraryItems read and hands them
// to PhotoCullView. The gallery keys this component by viewer identity, Library and query, so
// a Profile, Reveal or sign-in change unmounts it: its reads abort and any late result is
// dropped by the `active` flag, never shown to the next identity.

export interface PhotoCullSessionProps {
  libraryID: string;
  request: Omit<LibraryItemsRequest, "limit" | "offset" | "libraryID">;
  profileID: string;
  revealed: boolean;
  engagementEpoch: number;
  /**
   * Bumped by the gallery whenever its membership reloads (Hide watched, a rating under a
   * minimum-rating filter, a hidden item). The session re-reads its photos to match.
   */
  membershipEpoch?: number;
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
  | { status: "ready"; items: SourceItem[]; capped: boolean };

export function PhotoCullSession({
  libraryID,
  request,
  profileID,
  revealed,
  engagementEpoch,
  membershipEpoch = 0,
  onExit,
  loadPage = fetchLibraryItems,
}: PhotoCullSessionProps) {
  const t = useT();
  const [load, setLoad] = useState<Load>({ status: "loading" });
  const [retry, setRetry] = useState(0);

  // The parent remounts this on a new query. A membership change under the same query reloads
  // in place: the photos on screen stay until the new set arrives, so culling state survives.
  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    setLoad((current) => (current.status === "ready" ? current : { status: "loading" }));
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
        if (active) setLoad({ status: "failed" });
      },
    );
    return () => {
      active = false;
      controller.abort();
    };
  }, [libraryID, retry, membershipEpoch]);

  const scope = useMemo<PhotoCullScope>(
    () => ({ server: photoCullServerScope(), profileID, libraryID, revealed }),
    [profileID, libraryID, revealed],
  );

  if (load.status === "loading") {
    return (
      <p role="status" className="text-sm text-[var(--text-muted)]">
        {t("photoCullLoading")}
      </p>
    );
  }
  if (load.status === "failed") {
    return (
      <div className="flex flex-col items-start gap-2">
        <InlineAlert tone="danger">{t("photoCullLoadFailed")}</InlineAlert>
        <div className="flex gap-2">
          <Button variant="outline" onClick={() => setRetry((n) => n + 1)}>
            {t("jobRetryAction")}
          </Button>
          <Button variant="secondary" onClick={onExit}>
            {t("photoCullExit")}
          </Button>
        </div>
      </div>
    );
  }
  return (
    <PhotoCullView
      items={load.items}
      capped={load.capped}
      scope={scope}
      ratingApi={ratingApi}
      imageURL={imageURL}
      engagementEpoch={engagementEpoch}
      onExit={onExit}
    />
  );
}

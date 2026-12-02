import { useEffect, useState } from "react";
import { fetchSourceItems } from "@/lib/graphql";

// Whether the viewer has favourited anything in a Library (CORE-2992), so the
// Favorites pivot shows only where it has something to list. The read is the
// favourites feed itself, narrowed to the Library; a page of rows rather than
// one, since the server drops muted rows after paging. A failed read hides the
// pivot; its page stays reachable by address.
const PROBE_LIMIT = 20;

export function useLibraryHasFavorites(libraryID: string | undefined): boolean {
  const [has, setHas] = useState(false);
  useEffect(() => {
    setHas(false);
    if (!libraryID) return;
    const controller = new AbortController();
    fetchSourceItems(
      {
        kind: "favorites",
        entityKind: "",
        libraryID,
        entityID: "",
        fieldFilters: null,
        entityFilter: null,
        limit: PROBE_LIMIT,
        offset: 0,
      },
      controller.signal,
    )
      .then((items) => {
        if (!controller.signal.aborted) setHas(items.length > 0);
      })
      .catch(() => {});
    return () => controller.abort();
  }, [libraryID]);
  return has;
}

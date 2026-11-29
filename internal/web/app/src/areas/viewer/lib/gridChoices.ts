import { useMemo, useSyncExternalStore } from "react";
import type { Section, SortKeySpec } from "@/lib/graphql/types";

export interface GridChoices {
  progressFilter?: string;
  sort?: SortKeySpec;
}

// Choices outlive navigation and result-cache eviction, but live only in this app session.
const choicesBySection = new Map<string, GridChoices>();
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function gridSortValue(sort: SortKeySpec): string {
  return JSON.stringify([sort.sortKey, sort.sortCreditRole ?? ""]);
}

export function gridLayoutID(section: Section, layoutID: string, libraryID: string) {
  if (
    layoutID &&
    libraryID &&
    section.kind === "grid" &&
    (section.progressFilterOptions?.length || section.sortKeyOptions?.length)
  ) {
    return layoutID;
  }
}

export function useGridChoices(
  identity: string | null,
  layoutID: string | undefined,
  section: Section | undefined,
) {
  const key = layoutID && section ? JSON.stringify([identity, layoutID, section.id]) : undefined;
  const stored = useSyncExternalStore(subscribe, () =>
    key ? choicesBySection.get(key) : undefined,
  );
  const choices = useMemo<GridChoices>(() => {
    const sort = stored?.sort && gridSortValue(stored.sort);
    return {
      progressFilter: section?.progressFilterOptions?.find(
        (value) => value === stored?.progressFilter,
      ),
      sort: section?.sortKeyOptions?.find((option) => gridSortValue(option) === sort),
    };
  }, [section, stored]);
  function setChoices(next: GridChoices) {
    if (!key) return;
    choicesBySection.set(key, next);
    for (const listener of listeners) listener();
  }
  return { choices, setChoices };
}

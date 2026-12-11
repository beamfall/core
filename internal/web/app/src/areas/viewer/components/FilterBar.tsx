import { useEffect, useState } from "react";
import { displayString } from "@/lib/display";
import type { FieldFilters, FilterOption, Section } from "@/lib/graphql/types";
import { useDisplayLocale } from "@/lib/i18n";
import { DEFAULT_BROWSE_STATE, fetchLibraryItems } from "../lib/libraryBrowse";

/** Per field, the item count of each value the Library holds. */
type OptionCounts = Map<string, Map<string, number>>;

/**
 * The Library's item counts for the bar's option fields (CORE-1155), read from
 * the libraryItems facets. undefined while they load; null when there is no
 * Library to count or the counts cannot be read, so every option stays.
 */
function useOptionCounts(
  libraryID: string | undefined,
  options: FilterOption[],
): OptionCounts | null | undefined {
  const fieldsKey = [...new Set(options.map((option) => option.field))].join("\n");
  const [counts, setCounts] = useState<OptionCounts | null | undefined>(
    libraryID && fieldsKey ? undefined : null,
  );
  useEffect(() => {
    if (!libraryID || !fieldsKey) {
      setCounts(null);
      return;
    }
    setCounts(undefined);
    const controller = new AbortController();
    fetchLibraryItems(
      {
        libraryID,
        state: DEFAULT_BROWSE_STATE,
        facetFields: fieldsKey.split("\n"),
        limit: 1,
        offset: 0,
      },
      controller.signal,
    )
      .then((page) => {
        const next: OptionCounts = new Map();
        for (const facet of page.facets.fields ?? []) {
          next.set(facet.field, new Map(facet.values.map((v, i) => [v, facet.counts[i] ?? 0])));
        }
        setCounts(next);
      })
      .catch(() => {
        if (!controller.signal.aborted) setCounts(null);
      });
    return () => controller.abort();
  }, [libraryID, fieldsKey]);
  return counts;
}

// Filter-bar Section, ported from the vanilla buildFilterBar (app.js). The
// manifest-declared options (Section.filters) render as toggle chips that narrow
// an adjacent Section by re-hydrating it with the selection merged into the
// Source's fieldFilters. One selection per field; clicking a pressed chip clears
// it. The selection state and the re-hydration target are owned by LayoutView;
// this component is the presentational chip row. Inside a Library an option
// whose value no item holds gets no chip, and a bar left with none collapses
// (ADR-0014); a field the server does not count keeps its options.
export function FilterBar({
  section,
  libraryID,
  selected,
  onToggle,
}: {
  section: Section;
  /** The Library whose items the bar narrows; its counts drop empty options. */
  libraryID?: string;
  /** field → selected value (one per field). */
  selected: FieldFilters;
  onToggle: (field: string, value: string) => void;
}) {
  const displayLocale = useDisplayLocale();
  const declared = section.filters || [];
  const counts = useOptionCounts(libraryID, declared);
  // Held back until the counts arrive, so an empty option never flashes in.
  if (counts === undefined) return null;
  const options = declared.filter((option) => {
    const values = counts?.get(option.field);
    return !values || (values.get(option.value) ?? 0) > 0;
  });
  if (!options.length) {
    return null;
  }
  return (
    <section className="bf-section flex flex-col gap-2">
      <h2 className="bf-field-label">{displayString(section.title, displayLocale)}</h2>
      <div className="bf-filter-chips">
        {options.map((option, index) => {
          const pressed = selected[option.field] === option.value;
          return (
            <button
              key={`${option.field}-${option.value}-${index}`}
              type="button"
              aria-pressed={pressed}
              onClick={() => onToggle(option.field, option.value)}
              className="bf-chip"
            >
              {displayString(option.label, displayLocale) || option.value}
            </button>
          );
        })}
      </div>
    </section>
  );
}

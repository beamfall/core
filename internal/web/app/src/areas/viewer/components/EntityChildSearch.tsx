import { useEffect, useState } from "react";

import { Input } from "@/components/ui/input";
import { fetchSourceItems } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

const DEBOUNCE_MS = 250;
const RESULT_LIMIT = 200;

/**
 * Search within one container Entity's Media (title, notes and transcript text
 * the server indexes), through the generic entity-media Source. Reports the
 * matches to the caller, or null while the box is empty so the full list shows.
 */
export function EntityChildSearch({
  entityId,
  title,
  onResults,
  onPendingChange,
}: {
  entityId: string;
  title: string;
  onResults: (items: SourceItem[] | null) => void;
  onPendingChange?: (pending: boolean) => void;
}) {
  const t = useT();
  const [term, setTerm] = useState("");
  const [none, setNone] = useState("");
  const query = term.trim();

  useEntitySearch(entityId, query, onResults, onPendingChange, setNone);

  return (
    <div className="bf-entity-child-search">
      <Input
        type="search"
        aria-label={t("entityChildSearch", { title })}
        placeholder={t("entityChildSearch", { title })}
        value={term}
        onChange={(event) => setTerm(event.target.value)}
      />
      {none && (
        <p role="status" className="m-0 py-1 text-sm text-[var(--text-muted)]">
          {t("entityChildSearchNone", { query: none })}
        </p>
      )}
    </div>
  );
}

export function useEntitySearch(
  entityId: string,
  query: string,
  onResults: (items: SourceItem[] | null) => void,
  onPendingChange?: (pending: boolean) => void,
  onEmpty?: (query: string) => void,
) {
  useEffect(() => {
    if (!query) {
      onResults(null);
      onEmpty?.("");
      onPendingChange?.(false);

      return;
    }
    onPendingChange?.(true);
    const controller = new AbortController();
    const timer = setTimeout(() => {
      fetchSourceItems(
        {
          kind: "entity-media",
          libraryID: "",
          entityID: entityId,
          fieldFilters: null,
          limit: RESULT_LIMIT,
          offset: 0,
          query,
        },
        controller.signal,
      )
        .then((items) => {
          if (controller.signal.aborted) return;
          onResults(items);
          onPendingChange?.(false);
          onEmpty?.(items.length === 0 ? query : "");
        })
        .catch(() => {
          if (!controller.signal.aborted) {
            onResults([]);
            onPendingChange?.(false);
          }
        });
    }, DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
      onPendingChange?.(false);
    };
  }, [entityId, query, onResults, onPendingChange, onEmpty]);
}

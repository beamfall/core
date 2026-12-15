import { X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Combobox } from "@/components/ui/astryx-primitives";
import { Button } from "@/components/ui/button";
import { entitySearch } from "@/lib/graphql";
import type { EntitySearchMatch } from "@/lib/graphql/manage";
import { useT } from "@/lib/i18n";

// Pick-or-create for one Entity of a Kind (a Series, a Person), the "From
// library" and "New" pair setMediaRelation takes (assign-media design §5).
// Search is scoped to the item's Library: a relation never crosses Libraries.

export type EntityChoice = { entityID: string; title: string } | { newName: string };

type Option = { type: "entity"; match: EntitySearchMatch } | { type: "new"; name: string };

const SEARCH_DEBOUNCE_MS = 150;
const SEARCH_LIMIT = 8;

export function choiceTitle(choice: EntityChoice): string {
  return "entityID" in choice ? choice.title : choice.newName;
}

function useKindSearch(kind: string, libraryID: string, query: string) {
  const [state, setState] = useState<{ query: string; items: EntitySearchMatch[] } | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    const text = query.trim();
    if (!text) return;
    let live = true;
    const timer = setTimeout(() => {
      entitySearch({ kind, query: text, limit: SEARCH_LIMIT })
        .then((items) => {
          if (!live) return;
          setFailed(false);
          setState({ query: text, items: items.filter((item) => item.libraryID === libraryID) });
        })
        .catch(() => {
          if (live) setFailed(true);
        });
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [kind, libraryID, query]);
  const text = query.trim();
  return {
    items: state && state.query === text ? state.items : [],
    loading: Boolean(text) && !failed && state?.query !== text,
    failed,
  };
}

const ITEM_CLASS =
  "cursor-pointer truncate rounded-[var(--radius-control)] px-2 py-1.5 text-sm outline-none data-highlighted:bg-[var(--bg-raised)] data-highlighted:ring-1 data-highlighted:ring-[var(--focus-ring)] data-highlighted:ring-inset";

export function KindEntityPicker({
  id,
  kind,
  libraryID,
  value,
  onChange,
  disabled,
}: {
  id: string;
  kind: string;
  libraryID: string;
  value: EntityChoice | null;
  onChange: (next: EntityChoice | null) => void;
  disabled?: boolean;
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const search = useKindSearch(kind, libraryID, query);
  const anchorRef = useRef<HTMLDivElement>(null);

  const options = useMemo<Option[]>(() => {
    const name = query.trim().replace(/\s+/g, " ");
    const rows: Option[] = search.items.map((match) => ({ type: "entity", match }));
    const exact = search.items.some((item) => item.title.toLowerCase() === name.toLowerCase());
    if (name && !exact && !search.loading) rows.push({ type: "new", name });
    return rows;
  }, [query, search.items, search.loading]);

  if (value) {
    const name = choiceTitle(value);
    return (
      <div className="flex max-w-md items-center gap-2 rounded-[var(--radius-control)] border border-[var(--border-hairline)] bg-[var(--bg-raised)] py-1 pr-1 pl-3">
        <span
          className="min-w-0 flex-1 truncate text-sm font-semibold"
          data-testid={`${id}-choice`}
        >
          {"entityID" in value ? name : t("assignBookPickerNew", { name })}
        </span>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          className="size-7"
          aria-label={t("assignBookPickerChange", { name })}
          disabled={disabled}
          onClick={() => onChange(null)}
        >
          <X aria-hidden="true" className="size-3.5" />
        </Button>
      </div>
    );
  }

  const status = search.loading
    ? t("entityPickerSearching")
    : search.failed
      ? t("entityPickerUnavailable")
      : "";

  return (
    <Combobox.Root<Option>
      items={options}
      value={null}
      filter={null}
      autoHighlight
      inputValue={query}
      onInputValueChange={(next) => setQuery(next)}
      itemToStringLabel={(option) => (option.type === "entity" ? option.match.title : option.name)}
      isItemEqualToValue={(a, b) => optionKey(a) === optionKey(b)}
      onValueChange={(option) => {
        if (!option) return;
        onChange(
          option.type === "entity"
            ? { entityID: option.match.id, title: option.match.title }
            : { newName: option.name },
        );
        setQuery("");
      }}
      disabled={disabled}
    >
      <div ref={anchorRef} className="w-72 max-w-full">
        <Combobox.Input
          id={id}
          placeholder={t("assignBookPickerPlaceholder")}
          autoComplete="off"
          spellCheck={false}
          className="flex h-10 w-full min-w-0 rounded-md border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_4.5%,transparent)] px-3 py-1 text-base placeholder:text-muted-foreground hover:border-[color-mix(in_srgb,var(--text-primary)_18%,transparent)] hover:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] focus-visible:border-ring focus-visible:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] contrast-more:border-[var(--border-control)] disabled:cursor-not-allowed disabled:opacity-50 md:text-sm"
        />
      </div>
      <Combobox.Portal>
        <Combobox.Positioner anchor={anchorRef} align="start" sideOffset={4} className="z-50">
          <Combobox.Popup className="w-[min(24rem,calc(100vw-2rem))] min-w-(--anchor-width) rounded-[var(--radius-card)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] shadow-xl outline-none">
            <Combobox.Status className="px-3 pt-2 text-xs text-[var(--text-secondary)] empty:hidden">
              {status}
            </Combobox.Status>
            <Combobox.List className="max-h-72 overflow-y-auto p-1 empty:hidden">
              {(option: Option) => (
                <Combobox.Item key={optionKey(option)} value={option} className={ITEM_CLASS}>
                  {option.type === "entity"
                    ? option.match.title
                    : t("assignBookPickerCreate", { name: option.name })}
                </Combobox.Item>
              )}
            </Combobox.List>
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}

function optionKey(option: Option): string {
  return option.type === "entity" ? `entity:${option.match.id}` : `new:${option.name}`;
}

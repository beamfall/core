import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { Section } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { type GridChoices, gridSortValue } from "../lib/gridChoices";

const progressLabels = new Map<string, StringKey>([
  ["any", "historyFilterAll"],
  ["not-started", "gridProgressNotStarted"],
  ["in-progress", "libraryBrowseWatchInProgress"],
  ["finished", "cardFinished"],
]);

const sortLabels = new Map<string, StringKey>([
  ["title", "libraryBrowseSortTitle"],
  ["ordered-container-position", "gridSortSeriesOrder"],
  ["recently-added", "gridSortRecentlyAdded"],
  ["recently-played", "historyRecent"],
]);

const roleLabels = new Map<string, StringKey>([
  ["author", "gridSortAuthor"],
  ["narrator", "gridSortNarrator"],
]);

export function GridControls({
  section,
  choices,
  onChange,
}: {
  section: Section;
  choices: GridChoices;
  onChange: (choices: GridChoices) => void;
}) {
  const t = useT();
  const progress = section.progressFilterOptions ?? [];
  const sorts = section.sortKeyOptions ?? [];
  const sort = choices.sort ?? section.defaultSortKey;
  return (
    <div className="flex flex-wrap items-center gap-2">
      {progress.length > 0 && (
        <GridChoiceMenu
          label={t("gridProgressLabel")}
          value={choices.progressFilter ?? section.defaultProgressFilter ?? ""}
          options={progress.map((value) => {
            const label = progressLabels.get(value);
            return { value, label: label ? t(label) : value };
          })}
          onChange={(progressFilter) => onChange({ ...choices, progressFilter })}
        />
      )}
      {sorts.length > 0 && (
        <GridChoiceMenu
          label={t("libraryBrowseSortLabel")}
          value={sort ? gridSortValue(sort) : ""}
          options={sorts.map((option) => {
            const role = option.sortCreditRole ?? "";
            const label =
              option.sortKey === "person-relation"
                ? roleLabels.get(role)
                : sortLabels.get(option.sortKey);
            return {
              value: gridSortValue(option),
              label: label ? t(label) : role || option.sortKey,
            };
          })}
          onChange={(value) => {
            const sort = sorts.find((option) => gridSortValue(option) === value);
            if (sort) onChange({ ...choices, sort });
          }}
        />
      )}
    </div>
  );
}

function GridChoiceMenu({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger aria-label={label} size="sm">
        <SelectValue placeholder={label} />
      </SelectTrigger>
      <SelectContent>
        {options.map((option) => (
          <SelectItem key={option.value} value={option.value}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

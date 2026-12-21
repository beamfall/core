import { Search } from "lucide-react";
import { useDeferredValue, useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { audioQueue, formatDuration, type TrackRow } from "../../lib/trackList";
import { useEntitySearch } from "../EntityChildSearch";
import { TrackList } from "../TrackList";

export function EpisodeSearch({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  const t = useT();
  return (
    <label className="relative min-w-0 flex-1 basis-52">
      <Search
        aria-hidden
        className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-[var(--text-muted)]"
      />
      <Input
        type="search"
        className="ps-10"
        aria-label={t("episodeSearch")}
        placeholder={t("episodeSearch")}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </label>
  );
}

export function EpisodeBrowser({
  tracks,
  entityId,
}: {
  entityId: string;
  tracks: readonly TrackRow[];
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const search = useDeferredValue(query.trim().toLowerCase());
  const [matches, setMatches] = useState<SourceItem[] | null>(null);
  const [pending, setPending] = useState(false);
  useEntitySearch(entityId, query.trim(), setMatches, setPending);
  // Keep title hits beyond the indexed result limit and preserve the show's queue order.
  const indexed = useMemo(
    () => new Set(pending ? [] : matches?.map((item) => item.id)),
    [pending, matches],
  );
  const [filter, setFilter] = useState<"all" | "unplayed" | "started">("all");
  const rows = useMemo(
    () =>
      tracks
        .filter(({ item }) => {
          const state = item.engagement;
          return (
            (item.title.toLowerCase().includes(search) || indexed.has(item.id)) &&
            (filter === "all" ||
              (!state?.completed && (filter === "unplayed" || (state?.positionSeconds ?? 0) > 0)))
          );
        })
        .map((row) => {
          const state = row.item.engagement;
          const position = state?.positionSeconds ?? 0;
          const duration = state?.durationSeconds ?? row.durationSeconds;
          const status = state?.completed
            ? t("feedsPlayed")
            : position > 0
              ? duration && duration > position
                ? t("episodeLeft", { time: formatDuration(duration - position) })
                : t("episodeStarted")
              : "";
          return { ...row, artist: [status, row.artist].filter(Boolean).join(" · ") };
        }),
    [tracks, search, indexed, filter, t],
  );
  return (
    <section className="bf-episodes flex min-w-0 flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="bf-section-title">
          {t("episodeHeading")}{" "}
          <span className="bf-section-count" aria-live="polite">
            {rows.length}
          </span>
        </h2>
        <div
          className="flex flex-wrap items-center gap-1"
          role="group"
          aria-label={t("feedsFilterLabel")}
        >
          {(["all", "unplayed", "started"] as const).map((value) => (
            <Button
              key={value}
              size="sm"
              variant={filter === value ? "secondary" : "ghost"}
              aria-pressed={filter === value}
              onClick={() => setFilter(value)}
            >
              {t(
                value === "all"
                  ? "feedsFilterAll"
                  : value === "started"
                    ? "episodeStarted"
                    : "feedsFilterUnplayed",
              )}
            </Button>
          ))}
        </div>
      </div>
      <div className="flex">
        <EpisodeSearch value={query} onChange={setQuery} />
      </div>
      {rows.length ? (
        <TrackList
          rows={rows}
          queue={audioQueue(rows.map((row) => row.item))}
          label={t("episodeHeading")}
        />
      ) : (
        <p role="status" className="py-6 text-center text-sm text-[var(--text-muted)]">
          {t(pending ? "loading" : "episodeEmpty")}
        </p>
      )}
    </section>
  );
}

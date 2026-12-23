import { useEffect, useMemo, useRef, useState } from "react";
import { KARAOKE_PLUGIN_ID } from "@/areas/viewer/lib/karaoke";
import { DEFAULT_BROWSE_STATE, fetchLibraryItems } from "@/areas/viewer/lib/libraryBrowse";
import { ErrorLine, ManageSection, ManageTable } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  batchEditApply,
  batchEditPreview,
  fetchLibraries,
  fetchMediaFields,
  fetchMediaFiles,
} from "@/lib/graphql";
import type { BatchEditDiffInfo, LibraryInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import {
  batchItems,
  compilePattern,
  FILENAME_PRESETS,
  matchPattern,
  missingCdg,
  SONG_FIELDS,
  type SongField,
  type SongRow,
  type SongSort,
  sortRows,
  swapArtistTitle,
} from "../lib/songbook";

const PAGE = 100;
const FETCH_CONCURRENCY = 8;

const COLUMNS: { field: SongField; label: StringKey }[] = [
  { field: "brand", label: "songbookColBrand" },
  { field: "disc-id", label: "songbookColDisc" },
  { field: "track", label: "songbookColTrack" },
  { field: "artist", label: "songbookColArtist" },
  { field: "title", label: "songbookColTitle" },
  { field: "language", label: "songbookColLanguage" },
];

type Drafts = Record<string, Partial<Record<SongField, string>>>;

function basenameOf(path: string): string {
  const file = path.split(/[\\/]/).pop() ?? path;
  const dot = file.lastIndexOf(".");
  return dot > 0 ? file.slice(0, dot) : file;
}

async function loadRow(id: string, title: string): Promise<SongRow> {
  const [fields, files] = await Promise.all([fetchMediaFields(id), fetchMediaFiles(id)]);
  const byName = new Map(fields.map((field) => [field.name, field.value]));
  const values = { title } as Record<SongField, string>;
  for (const name of SONG_FIELDS) if (name !== "title") values[name] = byName.get(name) ?? "";
  return {
    id,
    basename: basenameOf(files[0]?.path ?? ""),
    format: byName.get("class") ?? "",
    values,
  };
}

/** Runs `work` over `items` with a bounded number in flight, keeping order. */
async function mapLimited<T, R>(items: T[], work: (item: T) => Promise<R>): Promise<R[]> {
  const out: R[] = new Array(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const at = next++;
      out[at] = await work(items[at]);
    }
  };
  await Promise.all(Array.from({ length: Math.min(FETCH_CONCURRENCY, items.length) }, worker));
  return out;
}

// CORE-3136 — the karaoke Songbook editor (assign-media design §6, §8.0): a
// sortable, filterable table of a karaoke Library's songs with inline edit,
// a filename pattern read into the selected rows, artist/title swap and a flag
// for songs without a .cdg. Edits go through batchEditPreview/batchEditApply
// at the manual tier, so a rescan keeps them.
export function SongbookPage() {
  const t = useT();
  const [libraries, setLibraries] = useState<LibraryInfo[] | null>(null);
  const [libraryID, setLibraryID] = useState("");
  const [rows, setRows] = useState<SongRow[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState("");
  const [missingOnly, setMissingOnly] = useState(false);
  const [sort, setSort] = useState<SongSort>("disc");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [drafts, setDrafts] = useState<Drafts>({});
  const [pattern, setPattern] = useState<string>(FILENAME_PRESETS[0]);
  const [review, setReview] = useState<BatchEditDiffInfo[] | null>(null);
  const [outcome, setOutcome] = useState<{ saved: number; failed: number } | null>(null);
  const [busy, setBusy] = useState(false);
  const loadSeq = useRef(0);

  useEffect(() => {
    const controller = new AbortController();
    fetchLibraries(controller.signal)
      .then((all) => {
        const karaoke = all.filter((library) => library.pluginID === KARAOKE_PLUGIN_ID);
        setLibraries(karaoke);
        setLibraryID((current) => current || karaoke[0]?.id || "");
      })
      .catch(() => {
        if (!controller.signal.aborted) setError(t("songbookUnavailable"));
      });
    return () => controller.abort();
  }, [t]);

  const load = async (id: string, offset: number) => {
    const seq = ++loadSeq.current;
    setLoading(true);
    setError("");
    try {
      const page = await fetchLibraryItems({
        libraryID: id,
        state: DEFAULT_BROWSE_STATE,
        fieldSort: "disc-id",
        limit: PAGE,
        offset,
      });
      const loaded = await mapLimited(page.items, (item) => loadRow(item.id, item.title));
      if (seq !== loadSeq.current) return;
      setTotal(page.total);
      setRows((current) => (offset === 0 ? loaded : [...current, ...loaded]));
    } catch {
      if (seq === loadSeq.current) setError(t("songbookUnavailable"));
    } finally {
      if (seq === loadSeq.current) setLoading(false);
    }
  };

  useEffect(() => {
    setRows([]);
    setSelected(new Set());
    setDrafts({});
    setReview(null);
    setOutcome(null);
    if (libraryID) void load(libraryID, 0);
  }, [libraryID]);

  const current = (row: SongRow, field: SongField) => drafts[row.id]?.[field] ?? row.values[field];

  const shown = useMemo(() => {
    const needle = filter.trim().toLowerCase();
    const live = rows.map((row) => ({ ...row, values: { ...row.values, ...drafts[row.id] } }));
    return sortRows(
      live.filter(
        (row) =>
          (!missingOnly || missingCdg(row.format)) &&
          (!needle ||
            SONG_FIELDS.some((field) => row.values[field].toLowerCase().includes(needle))),
      ),
      sort,
    );
  }, [rows, drafts, filter, missingOnly, sort]);

  const regex = useMemo(() => compilePattern(pattern), [pattern]);
  const selectedRows = rows.filter((row) => selected.has(row.id));
  const patternPreview = useMemo(
    () =>
      regex ? selectedRows.map((row) => ({ row, match: matchPattern(regex, row.basename) })) : [],
    [regex, selectedRows],
  );
  const items = batchItems(rows, drafts);

  const edit = (id: string, patch: Partial<Record<SongField, string>>) => {
    setDrafts((all) => ({ ...all, [id]: { ...all[id], ...patch } }));
    setReview(null);
    setOutcome(null);
  };

  const usePattern = () => {
    for (const { row, match } of patternPreview) if (match) edit(row.id, match);
  };

  const swapSelected = () => {
    for (const row of selectedRows) {
      const values = Object.fromEntries(SONG_FIELDS.map((f) => [f, current(row, f)])) as Record<
        SongField,
        string
      >;
      const swapped = swapArtistTitle(values);
      edit(row.id, { artist: swapped.artist, title: swapped.title });
    }
  };

  const onReview = async () => {
    setBusy(true);
    setError("");
    try {
      setReview(await batchEditPreview(items));
    } catch {
      setError(t("songbookUnavailable"));
    } finally {
      setBusy(false);
    }
  };

  const onSave = async () => {
    setBusy(true);
    setError("");
    try {
      const results = await batchEditApply(items);
      const failed = results.filter((result) => !result.ok).length;
      setOutcome({ saved: results.length - failed, failed });
      setReview(null);
      setDrafts({});
      await load(libraryID, 0);
    } catch {
      setError(t("songbookUnavailable"));
    } finally {
      setBusy(false);
    }
  };

  const allShown = shown.length > 0 && shown.every((row) => selected.has(row.id));

  if (libraries && libraries.length === 0) {
    return (
      <ManageSection title={t("songbookHeading")}>
        <p className="text-sm text-muted-foreground">{t("songbookNoLibrary")}</p>
      </ManageSection>
    );
  }

  return (
    <div className="space-y-4">
      <ManageSection title={t("songbookHeading")}>
        <p className="mb-3 text-sm text-muted-foreground">{t("songbookLead")}</p>
        <div className="flex flex-wrap items-end gap-3">
          {libraries && libraries.length > 1 && (
            <div className="space-y-1">
              <Label>{t("songbookLibrary")}</Label>
              <Select value={libraryID} onValueChange={setLibraryID}>
                <SelectTrigger aria-label={t("songbookLibrary")}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {libraries.map((library) => (
                    <SelectItem key={library.id} value={library.id}>
                      {library.title}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          )}
          <div className="w-full min-w-0 space-y-1 sm:max-w-xs sm:flex-1">
            <Label htmlFor="songbook-filter">{t("songbookFilter")}</Label>
            <Input
              id="songbook-filter"
              value={filter}
              onChange={(event) => setFilter(event.target.value)}
            />
          </div>
          <Label className="flex items-center gap-2">
            <Checkbox
              checked={missingOnly}
              onCheckedChange={(checked) => setMissingOnly(checked === true)}
            />
            {t("songbookMissingOnly")}
          </Label>
          <Button
            type="button"
            variant={sort === "disc" ? "default" : "outline"}
            size="sm"
            aria-pressed={sort === "disc"}
            onClick={() => setSort("disc")}
          >
            {t("songbookSortDisc")}
          </Button>
        </div>
      </ManageSection>

      <ManageSection title={t("songbookPatternLabel")}>
        <div className="flex flex-wrap items-end gap-3">
          <div className="w-full min-w-0 space-y-1 sm:w-auto">
            <Label>{t("songbookPatternPreset")}</Label>
            <Select value="" onValueChange={setPattern}>
              <SelectTrigger className="w-full sm:w-64" aria-label={t("songbookPatternPreset")}>
                <SelectValue placeholder={t("songbookPatternPreset")} />
              </SelectTrigger>
              <SelectContent>
                {FILENAME_PRESETS.map((preset) => (
                  <SelectItem key={preset} value={preset}>
                    {preset}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="w-full min-w-0 space-y-1 sm:min-w-[18rem] sm:flex-1">
            <Label htmlFor="songbook-pattern">{t("songbookPatternLabel")}</Label>
            <Input
              id="songbook-pattern"
              value={pattern}
              onChange={(event) => setPattern(event.target.value)}
              aria-invalid={!regex}
            />
          </div>
          <Button
            type="button"
            variant="outline"
            disabled={!regex || patternPreview.every((entry) => !entry.match)}
            onClick={usePattern}
          >
            {t("songbookPatternUse")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={selectedRows.length === 0}
            onClick={swapSelected}
          >
            {t("songbookSwap")}
          </Button>
        </div>
        <p className="mt-2 text-sm text-muted-foreground">
          {regex ? t("songbookPatternHelp") : t("songbookPatternInvalid")}
        </p>
        {patternPreview.length > 0 && (
          <ul aria-label={t("songbookPatternPreview")} className="mt-2 space-y-1 text-sm">
            {patternPreview.map(({ row, match }) => (
              <li key={row.id}>
                <span className="text-muted-foreground">{row.basename}</span>
                {" → "}
                {match
                  ? SONG_FIELDS.filter((field) => match[field] !== undefined)
                      .map((field) => `${field}=${match[field]}`)
                      .join(", ")
                  : t("songbookPatternNoMatch")}
              </li>
            ))}
          </ul>
        )}
      </ManageSection>

      <ManageSection>
        <ErrorLine message={error} />
        <div className="mb-2 flex flex-wrap items-center gap-3 text-sm">
          <span>{t("songbookLoaded", { count: rows.length })}</span>
          <span>{t("songbookSelected", { count: selectedRows.length })}</span>
          <span>{t("songbookPending", { count: items.length })}</span>
        </div>
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>
                <Checkbox
                  aria-label={t("songbookSelectAll")}
                  checked={allShown}
                  onCheckedChange={(checked) =>
                    setSelected(checked === true ? new Set(shown.map((row) => row.id)) : new Set())
                  }
                />
              </TableHead>
              {COLUMNS.map(({ field, label }) => (
                <TableHead key={field} aria-sort={sort === field ? "ascending" : "none"}>
                  <button type="button" onClick={() => setSort(field)}>
                    {t(label)}
                  </button>
                </TableHead>
              ))}
              <TableHead />
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map((row) => (
              <TableRow key={row.id}>
                <TableCell>
                  <Checkbox
                    aria-label={t("songbookSelectRow", { title: row.values.title })}
                    checked={selected.has(row.id)}
                    onCheckedChange={(checked) =>
                      setSelected((all) => {
                        const next = new Set(all);
                        if (checked === true) next.add(row.id);
                        else next.delete(row.id);
                        return next;
                      })
                    }
                  />
                </TableCell>
                {COLUMNS.map(({ field, label }) => (
                  <TableCell key={field}>
                    <Input
                      className="min-w-24"
                      value={row.values[field]}
                      aria-label={t("songbookEditCell", {
                        field: t(label),
                        title: rows.find((r) => r.id === row.id)?.values.title ?? row.values.title,
                      })}
                      onChange={(event) => edit(row.id, { [field]: event.target.value })}
                    />
                  </TableCell>
                ))}
                <TableCell>{missingCdg(row.format) ? t("songbookMissingCdg") : ""}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </ManageTable>
        {loading && <p className="mt-2 text-sm text-muted-foreground">{t("songbookLoading")}</p>}
        {!loading && rows.length < total && (
          <Button
            type="button"
            variant="outline"
            className="mt-2"
            onClick={() => void load(libraryID, rows.length)}
          >
            {t("songbookLoadMore")}
          </Button>
        )}
      </ManageSection>

      <ManageSection>
        <div className="flex flex-wrap items-center gap-3">
          <Button type="button" disabled={busy || items.length === 0} onClick={onReview}>
            {t("songbookReview")}
          </Button>
          <Button
            type="button"
            disabled={busy || review === null || items.length === 0}
            onClick={onSave}
          >
            {t("songbookSave")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={busy || items.length === 0}
            onClick={() => {
              setDrafts({});
              setReview(null);
            }}
          >
            {t("songbookDiscard")}
          </Button>
          {outcome && (
            <span role="status" className="text-sm">
              {t("songbookSaved", { count: outcome.saved })}
              {outcome.failed > 0 && ` · ${t("songbookSaveFailed", { count: outcome.failed })}`}
            </span>
          )}
        </div>
        {review && (
          <ManageTable className="mt-3">
            <TableHeader>
              <TableRow>
                <TableHead>{t("songbookColTitle")}</TableHead>
                <TableHead>{t("songbookReviewChange")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {review.map((diff) => (
                <TableRow key={`${diff.mediaID}:${diff.field}`}>
                  <TableCell>{diff.title}</TableCell>
                  <TableCell>
                    {diff.field}: {diff.old} → {diff.new}
                    {" · "}
                    {diff.error || t("songbookReviewReady")}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </ManageTable>
        )}
      </ManageSection>
    </div>
  );
}

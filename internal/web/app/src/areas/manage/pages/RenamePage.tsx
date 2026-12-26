import { RotateCcw, X } from "lucide-react";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  HelpTip,
  ManageSection,
  ManageTable,
  PathPickerField,
  PresetSelect,
  StatusBadge,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import { InlineAlert } from "@/components/layout";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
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
import { ApiError } from "@/lib/api";
import { fetchFolderTree, fetchLibraries } from "@/lib/graphql";
import type { FolderEntryInfo, LibraryInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import { LegacyPageWorkbenchBanner } from "../components/filemanager/LegacyPageWorkbenchBanner";
import { batchRenameManagedPaths, undoBatchRename } from "../lib/powertools";
import {
  type CaseTransform,
  changedRenames,
  DEFAULT_PATTERN,
  diffFilename,
  isPatternNonDefault,
  previewRenames,
  RENAME_PRESETS,
  type RenamePattern,
  type RenameSource,
  validatePatternRegex,
} from "../lib/renamePattern";
import { undoProblems } from "../lib/undoProblems";

// Number widths for the sequence number (CORE-2445): a few named choices
// instead of a free 0–6 field. 0 is no padding; the default stays 2.
const DIGIT_PRESETS = [2, 3, 4];

type PreviewFilter = "all" | "changed" | "collisions";

export interface RenamePageProps {
  /** Optional initial folder path (used by Storybook workbench story). */
  initialFolder?: string;
  /** Automatically load `initialFolder` once libraries resolve. */
  autoLoad?: boolean;
}

// RENAME (apple ADR-0003 §2): journaled, reversible batch rename over managed
// files (POWERTOOLS-2). The operator picks a folder with the host-aware picker,
// the flat file list is read from the bounded server folder tree, a pure
// client-side pattern preview shows old→new, APPLY drives the journaled batch and
// keeps its id, and UNDO rolls that journal back. The server is the authority on
// every name; the preview is only an affordance.
export function RenamePage({ initialFolder = "", autoLoad = false }: RenamePageProps = {}) {
  const t = useT();
  const findId = useId();
  const replaceId = useId();
  const caseId = useId();
  const prefixId = useId();
  const suffixId = useId();
  const startAtId = useId();
  const regexErrorId = useId();
  const searchFilterId = useId();

  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [libraryID, setLibraryID] = useState("");
  const [folder, setFolder] = useState(initialFolder);
  const [sources, setSources] = useState<RenameSource[]>([]);
  const [pattern, setPattern] = useState<RenamePattern>(DEFAULT_PATTERN);
  const [excludedPaths, setExcludedPaths] = useState<Set<string>>(() => new Set());
  const [previewFilter, setPreviewFilter] = useState<PreviewFilter>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [loadingFiles, setLoadingFiles] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [lastBatchID, setLastBatchID] = useState<string | null>(null);
  const [notice, setNotice] = useState("");
  // The Library and folder the loaded sources were read from (CORE-0755).
  // Sources hold absolute paths, so once the visible selection moves away from
  // them Apply stays off until Load files reads the new selection; Apply and
  // the post-change reload always target this loaded set, never the fields.
  const [loadedFrom, setLoadedFrom] = useState<{ libraryID: string; folder: string } | null>(null);
  const loadGenerationRef = useRef(0);
  const didAutoLoadRef = useRef(false);
  const selectionMatches =
    loadedFrom !== null &&
    loadedFrom.libraryID === libraryID &&
    loadedFrom.folder === folder.trim();

  const [libsFailed, setLibsFailed] = useState(false);
  const [libsTry, setLibsTry] = useState(0);

  useEffect(() => {
    setLibsFailed(false);
    void (async () => {
      try {
        const libs = await fetchLibraries();
        setLibraries(libs);
        if (libs.length > 0) setLibraryID(libs[0].id);
      } catch {
        setLibsFailed(true);
      }
    })();
  }, [libsTry]);

  const loadFolder = useCallback(
    async (targetLibraryID: string, targetFolder: string) => {
      const trimmed = targetFolder.trim();
      if (!targetLibraryID || !trimmed) {
        setLoadError(t("renameChooseLibraryAndFolder"));
        return;
      }
      setLoadError("");
      setError("");
      setNotice("");
      setLoadingFiles(true);
      const selection = { libraryID: targetLibraryID, folder: trimmed };
      const generation = ++loadGenerationRef.current;
      try {
        const tree = await fetchFolderTree(selection.libraryID, selection.folder, 1);
        if (generation !== loadGenerationRef.current) return;
        const files = (tree.children ?? []).filter((c) => c.kind === "file");
        setSources(files.map((f: FolderEntryInfo) => ({ path: f.path, name: f.name })));
        setExcludedPaths(new Set());
        setLoadedFrom(selection);
        if (files.length === 0) setNotice(t("renameNoFiles"));
      } catch {
        if (generation !== loadGenerationRef.current) return;
        setLoadError(t("renameListFolderFailed"));
        setSources([]);
        setExcludedPaths(new Set());
        setLoadedFrom(null);
      } finally {
        if (generation === loadGenerationRef.current) setLoadingFiles(false);
      }
    },
    [t],
  );

  useEffect(() => {
    if (!autoLoad || didAutoLoadRef.current) return;
    if (!libraryID || !initialFolder.trim()) return;
    didAutoLoadRef.current = true;
    void loadFolder(libraryID, initialFolder);
  }, [autoLoad, initialFolder, libraryID, loadFolder]);

  const regexError = useMemo(() => validatePatternRegex(pattern), [pattern]);
  const previews = useMemo(() => previewRenames(sources, pattern), [sources, pattern]);
  const changedCount = useMemo(() => previews.filter((p) => p.changed).length, [previews]);
  const selectedPreviews = useMemo(
    () => previews.filter((p) => !excludedPaths.has(p.path)),
    [previews, excludedPaths],
  );
  const selectedCount = selectedPreviews.length;
  const renamesToApply = useMemo(() => changedRenames(selectedPreviews), [selectedPreviews]);
  const applyCount = renamesToApply.length;

  // Count target names across the effective folder state (included rows use their
  // newName; excluded/unchanged rows keep their current oldName on disk).
  const effectiveCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const p of previews) {
      const target = p.changed && !excludedPaths.has(p.path) ? p.newName : p.oldName;
      counts.set(target, (counts.get(target) ?? 0) + 1);
    }
    return counts;
  }, [previews, excludedPaths]);

  const rowStates = useMemo(
    () =>
      previews.map((p) => {
        const selected = !excludedPaths.has(p.path);
        const effectiveName = p.changed && selected ? p.newName : p.oldName;
        const collision = (effectiveCounts.get(effectiveName) ?? 0) > 1;
        return { preview: p, selected, collision };
      }),
    [previews, excludedPaths, effectiveCounts],
  );

  const collisionCount = useMemo(() => rowStates.filter((r) => r.collision).length, [rowStates]);
  const hasCollisions = collisionCount > 0;

  const filteredRows = useMemo(() => {
    const q = searchQuery.trim().toLocaleLowerCase();
    return rowStates.filter((row) => {
      if (previewFilter === "changed" && !row.preview.changed) return false;
      if (previewFilter === "collisions" && !row.collision) return false;
      if (
        q &&
        !row.preview.oldName.toLocaleLowerCase().includes(q) &&
        !row.preview.newName.toLocaleLowerCase().includes(q)
      ) {
        return false;
      }
      return true;
    });
  }, [rowStates, previewFilter, searchQuery]);

  const visibleSelectedCount = filteredRows.filter((r) => r.selected).length;
  const allVisibleSelected =
    filteredRows.length > 0 && visibleSelectedCount === filteredRows.length;
  const someVisibleSelected =
    visibleSelectedCount > 0 && visibleSelectedCount < filteredRows.length;
  const headerChecked: boolean | "indeterminate" = allVisibleSelected
    ? true
    : someVisibleSelected
      ? "indeterminate"
      : false;

  const nonDefault = isPatternNonDefault(pattern);

  const setField = <K extends keyof RenamePattern>(key: K, value: RenamePattern[K]) =>
    setPattern((prev) => ({ ...prev, [key]: value }));

  const toggleRowSelection = (path: string, checked: boolean) => {
    setExcludedPaths((prev) => {
      const next = new Set(prev);
      if (checked) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const toggleVisibleSelection = (checked: boolean) => {
    setExcludedPaths((prev) => {
      const next = new Set(prev);
      for (const row of filteredRows) {
        if (checked) next.delete(row.preview.path);
        else next.add(row.preview.path);
      }
      return next;
    });
  };

  const onLoadFiles = () => loadFolder(libraryID, folder);

  const onApply = async () => {
    if (!loadedFrom || !selectionMatches) return;
    if (renamesToApply.length === 0) {
      setError(t("renameNoRenames"));
      return;
    }
    setError("");
    setNotice("");
    setBusy(true);
    const generation = loadGenerationRef.current;
    try {
      const result = await batchRenameManagedPaths(loadedFrom.libraryID, renamesToApply);
      setLastBatchID(result.batchID);
      setNotice(t("renameApplied").replace("{count}", String(result.affected)));
      await onReloadAfterChange(loadedFrom, generation);
    } catch (err) {
      setError(err instanceof ApiError && err.message ? err.message : t("renameApplyFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onUndo = async () => {
    if (!lastBatchID) return;
    setError("");
    setNotice("");
    setBusy(true);
    const generation = loadGenerationRef.current;
    try {
      const result = await undoBatchRename(lastBatchID);
      setNotice(t("renameReverted").replace("{count}", String(result.affected)));
      setLastBatchID(null);
      if (loadedFrom) await onReloadAfterChange(loadedFrom, generation);
      const problems = undoProblems(result, t);
      if (problems) setError(problems);
    } catch {
      setError(t("renameUndoFailed"));
    } finally {
      setBusy(false);
    }
  };

  // After a rename/undo the on-disk basenames changed; reload so the preview
  // reflects the current truth rather than stale source names.
  // `generation` is the load generation when the rename or undo started: a
  // Load files begun meanwhile owns the preview, so this reload is dropped.
  const onReloadAfterChange = async (
    selection: { libraryID: string; folder: string },
    generation: number,
  ) => {
    try {
      const tree = await fetchFolderTree(selection.libraryID, selection.folder, 1);
      if (generation !== loadGenerationRef.current) return;
      const files = (tree.children ?? []).filter((c) => c.kind === "file");
      setSources(files.map((f: FolderEntryInfo) => ({ path: f.path, name: f.name })));
      setExcludedPaths(new Set());
    } catch {
      // a reload failure is non-fatal; keep the prior list
    }
  };

  return (
    <div className="space-y-4">
      <LegacyPageWorkbenchBanner featureLabel={t("workbenchRename")} query="tool=find-replace" />
      <ManageSection title={t("renameBatchTitle")}>
        <div className="space-y-3">
          <div className="grid grid-cols-1 items-end gap-3 lg:grid-cols-[220px_1fr_auto]">
            <div className="min-w-0 space-y-1.5">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor="rename-library">{t("library")}</Label>
              </div>
              <Select value={libraryID} onValueChange={setLibraryID}>
                <SelectTrigger id="rename-library" className="w-full">
                  <SelectValue placeholder={t("library")} />
                </SelectTrigger>
                <SelectContent>
                  {libraries.map((lib) => (
                    <SelectItem key={lib.id} value={lib.id}>
                      {lib.title || lib.id}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <PathPickerField
              id="rename-folder"
              label={t("renameFolderLabel")}
              role="incomingFolder"
              value={folder}
              onChange={setFolder}
              libraryID={libraryID || undefined}
              placeholder="/path/to/folder"
              className="min-w-0 space-y-1.5"
              inputClassName="min-w-0 flex-1"
            />

            <Button
              type="button"
              variant="default"
              disabled={loadingFiles}
              onClick={onLoadFiles}
              className="w-full lg:w-auto"
            >
              {loadingFiles ? t("loading") : t("renameLoadFiles")}
            </Button>
          </div>
          {libsFailed && (
            <ErrorState
              message="convertLibrariesUnavailable"
              onRetry={() => setLibsTry((n) => n + 1)}
            />
          )}
          <ErrorLine message={loadError} />
        </div>
      </ManageSection>

      <ManageSection
        title={t("renamePatternTitle")}
        actions={
          nonDefault ? (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => setPattern(DEFAULT_PATTERN)}
            >
              <RotateCcw className="size-3.5" aria-hidden />
              {t("renameResetPattern")}
            </Button>
          ) : undefined
        }
      >
        <div className="space-y-4">
          <div
            role="group"
            aria-label={t("renamePresetsLabel")}
            className="flex flex-wrap items-center gap-2 border-b border-[var(--border-hairline)] pb-3"
          >
            <span className="text-xs font-medium text-muted-foreground">
              {t("renamePresetsLabel")}
            </span>
            {RENAME_PRESETS.map((preset) => {
              const active = patternsEqual(pattern, preset.pattern);
              return (
                <Button
                  key={preset.id}
                  type="button"
                  size="sm"
                  variant={active ? "secondary" : "outline"}
                  aria-pressed={active}
                  onClick={() => setPattern(preset.pattern)}
                  className="h-7 rounded-full px-2.5 text-xs"
                >
                  {t(preset.labelKey)}
                </Button>
              );
            })}
          </div>

          <div className="grid grid-cols-1 items-start gap-3 md:grid-cols-2 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_180px]">
            <div className="min-w-0 space-y-1.5" data-setting="manage.rename.find">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={findId}>{t("renameFindLabel")}</Label>
                <HelpTip label={t("renameFindLabel")} text="manageRenameFindHelp" />
              </div>
              <div className="flex items-center gap-1.5">
                <Input
                  id={findId}
                  aria-label={t("renameFindLabel")}
                  aria-invalid={regexError !== null || undefined}
                  aria-describedby={regexError !== null ? regexErrorId : undefined}
                  value={pattern.find}
                  autoComplete="off"
                  spellCheck={false}
                  onChange={(e) => setField("find", e.target.value)}
                  className="min-w-0 flex-1"
                />
                <Button
                  type="button"
                  size="sm"
                  variant={pattern.caseSensitive ? "secondary" : "outline"}
                  aria-pressed={Boolean(pattern.caseSensitive)}
                  aria-label={t("renameCaseSensitiveToggle")}
                  title={t("renameCaseSensitiveToggle")}
                  onClick={() => setField("caseSensitive", !pattern.caseSensitive)}
                  className={cn(
                    "h-10 shrink-0 px-2.5 font-mono text-xs",
                    pattern.caseSensitive && "border-[var(--accent)] text-[var(--accent-fg)]",
                  )}
                >
                  <span aria-hidden="true">{"Aa"}</span>
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={pattern.useRegex ? "secondary" : "outline"}
                  aria-pressed={Boolean(pattern.useRegex)}
                  aria-label={t("renameRegexToggle")}
                  title={t("renameRegexToggle")}
                  onClick={() => setField("useRegex", !pattern.useRegex)}
                  className={cn(
                    "h-10 shrink-0 px-2.5 font-mono text-xs",
                    pattern.useRegex && "border-[var(--accent)] text-[var(--accent-fg)]",
                  )}
                >
                  <span aria-hidden="true">{".*"}</span>
                </Button>
              </div>
              {regexError !== null && (
                <p id={regexErrorId} role="alert" className="text-xs text-destructive">
                  {t("renameInvalidRegex", { error: regexError })}
                </p>
              )}
            </div>

            <div className="min-w-0 space-y-1.5">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={replaceId}>{t("renameReplaceLabel")}</Label>
              </div>
              <Input
                id={replaceId}
                aria-label={t("renameReplaceLabel")}
                value={pattern.replace}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setField("replace", e.target.value)}
              />
            </div>

            <div className="min-w-0 space-y-1.5">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={caseId}>{t("renameCaseLabel")}</Label>
              </div>
              <Select
                value={pattern.caseTransform ?? "keep"}
                onValueChange={(v) => setField("caseTransform", v as CaseTransform)}
              >
                <SelectTrigger id={caseId} aria-label={t("renameCaseLabel")} className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="keep">{t("renameCaseKeep")}</SelectItem>
                  <SelectItem value="title">{t("renameCaseTitle")}</SelectItem>
                  <SelectItem value="lower">{t("renameCaseLower")}</SelectItem>
                  <SelectItem value="upper">{t("renameCaseUpper")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid grid-cols-1 items-start gap-3 sm:grid-cols-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_110px_160px]">
            <div className="min-w-0 space-y-1.5" data-setting="manage.rename.prefix">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={prefixId}>{t("renamePrefixLabel")}</Label>
                <HelpTip label={t("renamePrefixLabel")} text="manageRenamePrefixHelp" />
              </div>
              <Input
                id={prefixId}
                aria-label={t("renamePrefixLabel")}
                value={pattern.prefix}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setField("prefix", e.target.value)}
              />
            </div>

            <div className="min-w-0 space-y-1.5">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={suffixId}>{t("renameSuffixLabel")}</Label>
              </div>
              <Input
                id={suffixId}
                aria-label={t("renameSuffixLabel")}
                value={pattern.suffix ?? ""}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setField("suffix", e.target.value)}
              />
            </div>

            <div className="min-w-0 space-y-1.5">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor={startAtId}>{t("renameStartAtLabel")}</Label>
              </div>
              <Input
                id={startAtId}
                type="number"
                aria-label={t("renameStartAtLabel")}
                min={0}
                step={1}
                value={pattern.startAt}
                onChange={(e) => {
                  const parsed = Number.parseInt(e.target.value, 10);
                  setField("startAt", Number.isFinite(parsed) ? Math.max(0, parsed) : 0);
                }}
              />
            </div>

            <div className="min-w-0 space-y-1.5" data-setting="manage.rename.digits">
              <div className="flex min-h-5 items-center gap-1.5">
                <Label htmlFor="rename-digits">{t("manageRenameDigits")}</Label>
                <HelpTip label={t("manageRenameDigits")} text="manageRenameDigitsHelp" />
              </div>
              <PresetSelect
                id="rename-digits"
                aria-label={t("manageRenameDigits")}
                value={pattern.pad}
                presets={[
                  { value: 0, label: t("none") },
                  ...DIGIT_PRESETS.map((n) => ({ value: n, label: formatDigits(n) })),
                ]}
                format={formatDigits}
                onChange={(v) => setField("pad", v)}
                className="w-full min-w-0"
              />
            </div>
          </div>

          <div
            role="group"
            aria-label={t("renameCleanupLabel")}
            className="flex flex-wrap items-center gap-2 border-t border-[var(--border-hairline)] pt-3"
          >
            <span className="text-xs font-medium text-muted-foreground">
              {t("renameCleanupLabel")}
            </span>
            <CleanupChip
              label={t("renameToggleDotsToSpaces")}
              active={Boolean(pattern.dotsToSpaces)}
              onToggle={() => setField("dotsToSpaces", !pattern.dotsToSpaces)}
            />
            <CleanupChip
              label={t("renameToggleUnderscoresToSpaces")}
              active={Boolean(pattern.underscoresToSpaces)}
              onToggle={() => setField("underscoresToSpaces", !pattern.underscoresToSpaces)}
            />
            <CleanupChip
              label={t("renameToggleCollapseSpaces")}
              active={Boolean(pattern.collapseSpaces)}
              onToggle={() => setField("collapseSpaces", !pattern.collapseSpaces)}
            />
            <CleanupChip
              label={t("renameToggleStripBrackets")}
              active={Boolean(pattern.stripBrackets)}
              onToggle={() => setField("stripBrackets", !pattern.stripBrackets)}
            />
          </div>
        </div>
      </ManageSection>

      <ManageSection
        title={t("renamePreviewTitle")}
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <AlertDialog>
              <AlertDialogTrigger asChild>
                <Button
                  type="button"
                  size="sm"
                  disabled={
                    busy ||
                    applyCount === 0 ||
                    !selectionMatches ||
                    hasCollisions ||
                    regexError !== null
                  }
                >
                  {t("renameApply").replace("{count}", String(applyCount))}
                </Button>
              </AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>{t("renameBatchTitle")}</AlertDialogTitle>
                  <AlertDialogDescription>
                    {t("renameApply").replace("{count}", String(applyCount))}
                    {loadedFrom ? ` — ${loadedFrom.folder}` : ""}
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                  <AlertDialogAction onClick={onApply}>
                    {t("renameApply").replace("{count}", String(applyCount))}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy || !lastBatchID}
              onClick={onUndo}
            >
              {t("renameUndo")}
            </Button>
          </div>
        }
      >
        {loadedFrom && !selectionMatches && (
          <p role="status" className="mb-3 text-xs text-[var(--state-warning)]">
            {t("manageRenameStaleFolder", { folder: loadedFrom.folder })}
          </p>
        )}
        {hasCollisions && (
          <InlineAlert tone="danger" className="mb-3">
            {t("manageRenameCollisionNotice")}
          </InlineAlert>
        )}
        {notice && (
          <p role="status" className="mb-3 text-sm text-muted-foreground">
            {notice}
          </p>
        )}

        {sources.length > 0 && (
          <div className="mb-3 space-y-3">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="outline" className="tabular-nums">
                {t("renameKpiTotal", { count: sources.length })}
              </Badge>
              <Badge variant="secondary" className="tabular-nums">
                {t("renameKpiChanged", { count: changedCount })}
              </Badge>
              <Badge variant="outline" className="tabular-nums">
                {t("renameKpiSelected", { count: selectedCount })}
              </Badge>
              <Badge
                variant={collisionCount > 0 ? "destructive" : "outline"}
                className="tabular-nums"
              >
                {t("renameKpiCollisions", { count: collisionCount })}
              </Badge>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  variant={previewFilter === "all" ? "secondary" : "outline"}
                  aria-pressed={previewFilter === "all"}
                  onClick={() => setPreviewFilter("all")}
                  className="h-8 rounded-full px-3 text-xs"
                >
                  {t("renameFilterAll", { count: previews.length })}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={previewFilter === "changed" ? "secondary" : "outline"}
                  aria-pressed={previewFilter === "changed"}
                  onClick={() => setPreviewFilter("changed")}
                  className="h-8 rounded-full px-3 text-xs"
                >
                  {t("renameFilterChanged", { count: changedCount })}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={previewFilter === "collisions" ? "secondary" : "outline"}
                  aria-pressed={previewFilter === "collisions"}
                  onClick={() => setPreviewFilter("collisions")}
                  className="h-8 rounded-full px-3 text-xs"
                >
                  {t("renameFilterCollisions", { count: collisionCount })}
                </Button>
              </div>

              <div className="flex w-full items-center gap-1.5 sm:w-64">
                <Input
                  id={searchFilterId}
                  type="search"
                  aria-label={t("renameFilterFilesLabel")}
                  placeholder={t("renameFilterFilesPlaceholder")}
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  className="h-8 min-w-0 flex-1 text-xs"
                />
                {searchQuery !== "" && (
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    aria-label={t("renameClearFilter")}
                    onClick={() => setSearchQuery("")}
                  >
                    <X className="size-3.5" aria-hidden />
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}

        {loadingFiles ? (
          <ManageTable aria-label={t("renamePreviewTableLabel")}>
            <TableBody>
              <TableSkeletonRows columns={4} />
            </TableBody>
          </ManageTable>
        ) : sources.length === 0 ? (
          <EmptyLine message={t("renameLoadFolderNotice")} />
        ) : filteredRows.length === 0 ? (
          <EmptyLine message={t("renameNoFilterMatches")} />
        ) : (
          <ManageTable aria-label={t("renamePreviewTableLabel")}>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox
                    checked={headerChecked}
                    aria-label={t("renameSelectAllLabel")}
                    onCheckedChange={(checked) => toggleVisibleSelection(checked === true)}
                  />
                </TableHead>
                <TableHead>{t("renameColCurrent")}</TableHead>
                <TableHead>{t("renameColNew")}</TableHead>
                <TableHead className="text-right">{t("consoleOverviewStatus")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {filteredRows.map(({ preview: p, selected, collision }) => {
                const diff = diffFilename(p.oldName, p.newName);
                return (
                  <TableRow
                    key={p.path}
                    data-state={selected && p.changed ? "selected" : undefined}
                  >
                    <TableCell>
                      <Checkbox
                        checked={selected}
                        aria-label={t("renameSelectFileLabel", { name: p.oldName })}
                        onCheckedChange={(checked) => toggleRowSelection(p.path, checked === true)}
                      />
                    </TableCell>
                    <TableCell className="whitespace-normal break-all">
                      {p.changed ? (
                        <>
                          <span className="sr-only">{p.oldName}</span>
                          <span
                            aria-hidden="true"
                            className="font-mono text-xs text-[var(--text-secondary)] break-all"
                          >
                            <DiffFilenameText filename={p.oldName} diff={diff} variant="old" />
                          </span>
                        </>
                      ) : (
                        <>
                          <span className="sr-only">{p.oldName}</span>
                          <span
                            aria-hidden="true"
                            className="manage-cell-primary font-mono text-xs break-all"
                          >
                            <PlainFilenameText filename={p.oldName} />
                          </span>
                        </>
                      )}
                    </TableCell>
                    <TableCell className="whitespace-normal break-all">
                      {p.changed && selected ? (
                        <>
                          <span className="sr-only">{p.newName}</span>
                          <span
                            aria-hidden="true"
                            className="font-mono text-xs text-[var(--text-primary)] break-all"
                          >
                            <DiffFilenameText filename={p.newName} diff={diff} variant="new" />
                          </span>
                        </>
                      ) : (
                        <>
                          <span className="sr-only">{selected ? p.newName : p.oldName}</span>
                          <span
                            aria-hidden="true"
                            className="font-mono text-xs text-muted-foreground break-all"
                          >
                            <PlainFilenameText filename={selected ? p.newName : p.oldName} />
                          </span>
                        </>
                      )}
                    </TableCell>
                    <TableCell className="text-right">
                      {collision ? (
                        <StatusBadge state="red">{t("manageRenameCollision")}</StatusBadge>
                      ) : !selected ? (
                        <StatusBadge state="neutral">{t("renameStatusExcluded")}</StatusBadge>
                      ) : p.changed ? (
                        <StatusBadge state="cyan">{t("renameStatusChanged")}</StatusBadge>
                      ) : (
                        <StatusBadge state="neutral">{t("renameStatusUnchanged")}</StatusBadge>
                      )}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </ManageTable>
        )}
        <ErrorLine message={error} />
      </ManageSection>
    </div>
  );
}

function splitDisplayExt(name: string): [string, string] {
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return [name, ""];
  return [name.slice(0, dot), name.slice(dot)];
}

function PlainFilenameText({ filename }: { filename: string }) {
  const [stem, ext] = splitDisplayExt(filename);
  if (!ext) return <>{filename}</>;
  return (
    <>
      {stem}
      <span className="text-muted-foreground">{ext}</span>
    </>
  );
}

function DiffFilenameText({
  filename,
  diff,
  variant,
}: {
  filename: string;
  diff: ReturnType<typeof diffFilename>;
  variant: "old" | "new";
}) {
  const [, ext] = splitDisplayExt(filename);
  const hasTrailingExt = ext !== "" && diff.suffix.endsWith(ext);
  const stemSuffix = hasTrailingExt
    ? diff.suffix.slice(0, diff.suffix.length - ext.length)
    : diff.suffix;
  const highlight = variant === "old" ? diff.removed : diff.added;

  return (
    <>
      {diff.prefix}
      {highlight &&
        (variant === "old" ? (
          <del className="rounded-xs bg-[var(--state-danger)]/15 px-0.5 text-[var(--state-danger)] line-through">
            {highlight}
          </del>
        ) : (
          <ins className="rounded-xs bg-[var(--state-direct)]/15 px-0.5 font-semibold text-[var(--state-direct)] no-underline">
            {highlight}
          </ins>
        ))}
      {stemSuffix}
      {hasTrailingExt && <span className="text-muted-foreground">{ext}</span>}
    </>
  );
}

function CleanupChip({
  label,
  active,
  onToggle,
}: {
  label: string;
  active: boolean;
  onToggle: () => void;
}) {
  return (
    <Button
      type="button"
      size="sm"
      variant={active ? "secondary" : "outline"}
      aria-pressed={active}
      onClick={onToggle}
      className={cn(
        "h-7 rounded-full px-2.5 text-xs",
        active && "border-[var(--accent)] text-[var(--accent-fg)]",
      )}
    >
      {label}
    </Button>
  );
}

function patternsEqual(a: RenamePattern, b: RenamePattern): boolean {
  return (
    a.find === b.find &&
    a.replace === b.replace &&
    a.prefix === b.prefix &&
    (a.suffix ?? "") === (b.suffix ?? "") &&
    a.startAt === b.startAt &&
    a.pad === b.pad &&
    Boolean(a.useRegex) === Boolean(b.useRegex) &&
    Boolean(a.caseSensitive) === Boolean(b.caseSensitive) &&
    (a.caseTransform ?? "keep") === (b.caseTransform ?? "keep") &&
    Boolean(a.dotsToSpaces) === Boolean(b.dotsToSpaces) &&
    Boolean(a.underscoresToSpaces) === Boolean(b.underscoresToSpaces) &&
    Boolean(a.collapseSpaces) === Boolean(b.collapseSpaces) &&
    Boolean(a.stripBrackets) === Boolean(b.stripBrackets)
  );
}

// How a digit count reads in the dropdown: the number 1 padded to that width.
function formatDigits(digits: number): string {
  return "1".padStart(Math.max(digits, 1), "0");
}

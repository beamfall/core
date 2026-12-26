import {
  Check,
  Folder,
  FolderPlus,
  Loader2,
  Plus,
  RefreshCw,
  ScanLine,
  SearchCheck,
  Undo2,
  X,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useId, useRef, useState } from "react";
import { Link, Navigate, useLocation, useNavigate } from "react-router";
import { DeleteLibraryButton } from "@/components/beamfall/LibraryDelete";
import { LibraryIconPicker, useLibraryIconSymbol } from "@/components/beamfall/LibraryIconPicker";
import {
  RescanAllButton,
  RescanButton,
  RescanStatus,
  startRescan,
  useRescanState,
} from "@/components/beamfall/LibraryRescan";
import {
  probeRoot,
  ROOT_PROBLEM_LABEL,
  type RootProblemReason,
} from "@/components/beamfall/LibraryRootHealth";
import { SourceHealthNote } from "@/components/beamfall/SourceHealthNote";
import {
  CollapsibleCard,
  EmptyState,
  ErrorLine,
  ErrorState,
  HelpTip,
  PathPickerField,
  StatusChip,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Advanced } from "@/lib/advancedSettings";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { displayString } from "@/lib/display";
import {
  fetchFolderTree,
  fetchLibraries,
  fetchLibraryTypes,
  fetchPlugins,
  fetchSchedules,
  fetchSkipDetectionEnabled,
  fetchSonicAnalysisEnabled,
  fetchTrashedLibraries,
  fetchWatcherStatus,
  restoreLibrary,
  setLibraryPreviewClips,
  setLibraryRestricted,
  setLibraryRoots,
  setLibraryShowOnHome,
  setLibraryWatchHistory,
  setScheduleEnabled,
  setScheduleTrigger,
  setSkipDetectionEnabled,
  setSonicAnalysisEnabled,
} from "@/lib/graphql";
import type {
  FolderEntryInfo,
  LibraryInfo,
  LibraryPurgeResult,
  PluginSummary,
  ScheduleInfo,
  WatcherStatusInfo,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { type libraryControls, libraryRows } from "@/lib/libraryTypes";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { useSession } from "@/lib/session";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { MissingProviderKeys } from "../ProviderKeys";
import { Section } from "../Section";
import { useAsync } from "../useAsync";
import { LibrarySetup } from "./AddLibrary";
import { DeletedLibraries, MutationFailure } from "./DeletedLibraries";
import { LibraryLock } from "./LibraryLock";
import { RefreshMetadataButton } from "./LibraryRefreshMetadata";
import { LiveSourceSettings } from "./LiveSourceSettings";
import { CARD } from "./libraryStyles";
import { PhotoMetadataSetting } from "./PhotoMetadataSetting";

function lastSegment(path: string): string {
  const parts = path.split(/[\\/]+/).filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

function SettingRow({
  label,
  help,
  tip,
  setting,
  checked,
  disabled,
  onChange,
}: {
  label: string;
  help: string;
  tip?: StringKey;
  setting?: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (checked: boolean) => void;
}) {
  const id = useId();
  // The (?) button sits beside the label, outside it, so it never becomes part
  // of the switch's name (CORE-2445).
  return (
    <div className="flex items-start justify-between gap-4 py-2" data-setting={setting}>
      <span className="min-w-0">
        <span className="bf-label-with-tip">
          <span id={`${id}-label`} className="text-sm font-medium">
            {label}
          </span>
          {tip && <HelpTip label={label} text={tip} />}
        </span>
        <span id={`${id}-help`} className="block text-xs leading-snug text-muted-foreground">
          {help}
        </span>
      </span>
      <Switch
        checked={checked}
        disabled={disabled}
        onCheckedChange={onChange}
        aria-labelledby={`${id}-label`}
        aria-describedby={`${id}-help`}
        className="mt-0.5"
      />
    </div>
  );
}

// The scan timer's interval choices: every so many hours (CORE-1134).
const SCAN_TIMER_HOURS = [1, 6, 12, 24];

/** The hours of an every-N-hours trigger, or null for any other trigger. */
function scanTimerHours(schedule: ScheduleInfo): number | null {
  const trigger = schedule.trigger;
  return trigger?.kind === "every" && trigger.unit === "hours" && trigger.n > 0 ? trigger.n : null;
}

// A Library's scan Schedule (ADR-0032), scan:<id>: whether its folders are
// rescanned on a timer and how often (CORE-1134). A trigger set elsewhere
// (Manage → Operations) that is not every so many hours shows as a custom
// choice and stays until another is picked.
function ScanTimerRows({
  schedule,
  onSaved,
}: {
  schedule: ScheduleInfo;
  onSaved: (next: ScheduleInfo) => void;
}) {
  const t = useT();
  const intervalID = useId();
  const [error, setError] = useState("");
  const hours = scanTimerHours(schedule);
  const choices =
    hours && !SCAN_TIMER_HOURS.includes(hours)
      ? [...SCAN_TIMER_HOURS, hours].sort((a, b) => a - b)
      : SCAN_TIMER_HOURS;

  async function toggle(enabled: boolean) {
    setError("");
    try {
      const saved = await setScheduleEnabled(schedule.id, enabled);
      onSaved({ ...schedule, enabled: saved.enabled });
    } catch {
      setError(t("scanTimerNotSaved"));
    }
  }

  async function pick(value: string) {
    const n = Number(value);
    if (!Number.isInteger(n) || n <= 0) return;
    setError("");
    try {
      onSaved(await setScheduleTrigger(schedule.id, { kind: "every", n, unit: "hours" }));
    } catch {
      setError(t("scanTimerNotSaved"));
    }
  }

  return (
    <div data-setting="console.libraries.scanTimer">
      <SettingRow
        label={t("scanTimerLabel")}
        help={t("scanTimerHelp")}
        checked={schedule.enabled}
        onChange={(c) => void toggle(c)}
      />
      {schedule.enabled && (
        <div className="flex items-center justify-between gap-4 pb-2">
          <Label htmlFor={intervalID}>{t("scanTimerInterval")}</Label>
          <Select value={hours ? String(hours) : "custom"} onValueChange={(v) => void pick(v)}>
            <SelectTrigger id={intervalID} className="w-auto min-w-40">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {choices.map((n) => (
                <SelectItem key={n} value={String(n)}>
                  {t("scanTimerEvery", { count: n })}
                </SelectItem>
              ))}
              {!hours && (
                <SelectItem value="custom" disabled>
                  {t("scanTimerCustom")}
                </SelectItem>
              )}
            </SelectContent>
          </Select>
        </div>
      )}
      <ErrorLine message={error} />
    </div>
  );
}

// One library card: a header with the library's status and its Rescan action,
// its folders (each add or remove saves at once), its options, and the
// single-folder scan tucked under Advanced. Each control writes through its
// own mutation.
function LibraryCard({
  library,
  plugin,
  controls,
  skipDetectionEnabled,
  sonicAnalysis,
  revealed,
  watcher,
  scanSchedule,
  onChanged,
  onDeleted,
}: {
  library: LibraryInfo;
  plugin?: PluginSummary;
  controls: ReturnType<typeof libraryControls>;
  skipDetectionEnabled: boolean;
  /** The sonic-analysis toggle; unavailable until the server reports an analyser. */
  sonicAnalysis: { enabled: boolean; available: boolean };
  /** Changing a Library's restriction needs a revealed session (CORE-2463). */
  revealed: boolean;
  watcher?: WatcherStatusInfo;
  /** The Library's scan Schedule, scan:<id>; absent when it could not be read. */
  scanSchedule?: ScheduleInfo;
  onChanged: () => void;
  onDeleted: () => void;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  // The last saved scan timer, until the next schedule load catches up.
  const [savedSchedule, setSavedSchedule] = useState<ScheduleInfo | null>(null);
  const schedule = savedSchedule ?? scanSchedule;
  useEffect(() => {
    setSavedSchedule(null);
  }, [scanSchedule]);
  // A save replaces the whole folder list, so edits run one at a time and each
  // builds on the last saved list, not a library prop the refresh hasn't
  // updated yet; otherwise a quick second edit would drop the first.
  const [savedRoots, setSavedRoots] = useState<string[] | null>(null);
  const [savingRoots, setSavingRoots] = useState(false);
  const savingRootsRef = useRef(false);
  const roots = savedRoots ?? library.roots ?? [];
  useEffect(() => {
    setSavedRoots(null);
  }, [library.roots]);
  // An Overview attention row links to /console/libraries#folders-<id>: that
  // card opens on its folders and scrolls into view (CORE-2309).
  const foldersID = `${controls.source ? "source" : "folders"}-${library.id}`;
  const targeted = useLocation().hash === `#${foldersID}`;
  useEffect(() => {
    if (targeted) document.getElementById(foldersID)?.scrollIntoView?.({ block: "start" });
  }, [targeted, foldersID]);
  const [newRoot, setNewRoot] = useState("");
  const [rootsError, setRootsError] = useState("");
  const [scanRoot, setScanRoot] = useState("");
  const [scanFolders, setScanFolders] = useState<FolderEntryInfo[]>([]);
  const [scanError, setScanError] = useState("");
  const rescanPhase = useRescanState(library.id).phase;
  const scanBusy = rescanPhase === "starting" || rescanPhase === "scanning";
  const { live, folders, required, clips, max } = controls;
  const scannable = folders && (required || roots.length > 0);
  // A live-source Library reads an address, not folders (CORE-3984). Its
  // source is entered only on the core Console, never inside a store host
  // (ADR-0244 D6), so a store host shows neither the folders nor the source.
  const liveSourceEntry = live && !isBeamfallAppStoreHost();
  const HeaderIcon = useLibraryIconSymbol(library);
  // Each folder is checked on the server so a missing or unreadable one is
  // marked on the card instead of looking healthy (CORE-1606).
  const [rootProblems, setRootProblems] = useState<Record<string, RootProblemReason>>({});
  const rootsKey = folders ? roots.join("\n") : "";
  useEffect(() => {
    let live = true;
    const paths = rootsKey ? rootsKey.split("\n") : [];
    void Promise.all(paths.map(async (root) => [root, await probeRoot(root)] as const)).then(
      (results) => {
        if (!live) return;
        const next: Record<string, RootProblemReason> = {};
        for (const [root, reason] of results) if (reason) next[root] = reason;
        setRootProblems(next);
      },
    );
    return () => {
      live = false;
    };
  }, [rootsKey]);

  const loadScanFolders = useCallback(async () => {
    if (!folders || (library.roots ?? []).length === 0) {
      setScanFolders([]);
      setScanRoot("");
      return;
    }
    try {
      const tree = await fetchFolderTree(library.id, undefined, 2);
      const folders: FolderEntryInfo[] = [];
      const visit = (entry: FolderEntryInfo) => {
        if (entry.path && entry.kind === "folder") folders.push(entry);
        entry.children?.forEach(visit);
      };
      visit(tree);
      setScanFolders(folders);
      setScanRoot((current) =>
        current && folders.some((folder) => folder.path === current)
          ? current
          : (folders[0]?.path ?? ""),
      );
    } catch {
      setScanFolders([]);
      setScanRoot("");
    }
  }, [library.id, library.roots, folders]);

  useEffect(() => {
    void loadScanFolders();
  }, [loadScanFolders]);

  async function saveRoots(next: string[]): Promise<boolean> {
    if (savingRootsRef.current) return false;
    savingRootsRef.current = true;
    setSavingRoots(true);
    setRootsError("");
    try {
      await setLibraryRoots(library.id, next);
      setSavedRoots(next);
      onChanged();
      return true;
    } catch (err) {
      setRootsError(err instanceof Error ? err.message : t("consoleConfigUnavailable"));
      return false;
    } finally {
      savingRootsRef.current = false;
      setSavingRoots(false);
    }
  }

  // Reports false when the folder was not saved, so the folder browser stays
  // open with the selection instead of closing as if it had been added.
  async function addRootPath(path: string): Promise<boolean> {
    const root = path.trim();
    if (!root || roots.includes(root)) return true;
    const saved = await saveRoots([...roots, root]);
    if (saved) setNewRoot("");
    return saved;
  }

  async function addRoot(e: FormEvent) {
    e.preventDefault();
    await addRootPath(newRoot);
  }

  // Every switch below saves through here, so a failed save is always reported.
  const [optionError, setOptionError] = useState("");
  async function saveOption(save: () => Promise<unknown>): Promise<boolean> {
    setOptionError("");
    try {
      await save();
      return true;
    } catch {
      setOptionError(t("libraryRestrictedNotSaved"));
      return false;
    }
  }

  async function togglePreview(enabled: boolean) {
    if (await saveOption(() => setLibraryPreviewClips(library.id, enabled))) onChanged();
  }

  async function toggleShowOnHome(enabled: boolean) {
    if (await saveOption(() => setLibraryShowOnHome(library.id, enabled))) onChanged();
  }

  async function toggleWatchHistory(enabled: boolean) {
    if (await saveOption(() => setLibraryWatchHistory(library.id, enabled))) onChanged();
  }

  // Restricting moves the reveal boundary, so the server needs this session
  // revealed; navigation follows the change at once (CORE-2463).
  async function toggleRestricted(restricted: boolean) {
    if (!(await saveOption(() => setLibraryRestricted(library.id, restricted)))) return;
    requestManifestRefresh();
    onChanged();
  }

  async function toggleSkipDetection(enabled: boolean) {
    if (await saveOption(() => setSkipDetectionEnabled(library.id, enabled))) onChanged();
  }

  async function toggleSonicAnalysis(enabled: boolean) {
    if (await saveOption(() => setSonicAnalysisEnabled(library.id, enabled))) onChanged();
  }

  // One folder goes through the same tracker as a full rescan, so the card's
  // status chip follows it to the end (CORE-2012).
  async function scan(e: FormEvent) {
    e.preventDefault();
    const root = scanRoot.trim();
    if (!root) return;
    setScanError("");
    if ((await startRescan(library.id, [root])) === "refused") setScanError(t("scanNeedsUnlock"));
  }

  const watching = watcher?.state === "watching";
  // Without the watcher, the scan timer is what picks up new files.
  const timer = scannable && schedule?.enabled ? schedule : null;
  const timerHours = timer && scanTimerHours(timer);
  const autoScan = watching
    ? t("autoScanOn")
    : timerHours
      ? t("autoScanTimer", { count: timerHours })
      : timer
        ? t("autoScanTimerCustom")
        : t("autoScanOff");
  return (
    <article aria-labelledby={`library-${library.id}`} className={CARD}>
      <header className="flex flex-wrap items-start gap-3 border-b border-[var(--border-hairline)] p-4">
        <HeaderIcon aria-hidden className="mt-0.5 size-5 shrink-0 text-muted-foreground" />
        <div className="min-w-0 flex-[1_1_12rem] space-y-1">
          <h3 id={`library-${library.id}`} className="m-0 text-base font-semibold leading-tight">
            {library.title}
          </h3>
          <p className="m-0 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
            <span>
              {plugin ? displayString(plugin.displayName, displayLocale) : t("libraryNoKind")}
            </span>
            {scannable && (
              <>
                <span aria-hidden>·</span>
                <span>{t("libraryFolderCount", { count: roots.length })}</span>
              </>
            )}
            {scannable && (watcher || schedule) && (
              <>
                <span aria-hidden>·</span>
                <span
                  title={watcher?.reason || undefined}
                  className={cn(
                    "inline-flex items-center gap-1.5",
                    watching && "text-[var(--state-success,var(--state-direct))]",
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(
                      "size-1.5 rounded-full",
                      watching
                        ? "bg-[var(--state-success,var(--state-direct))]"
                        : "bg-muted-foreground",
                    )}
                  />
                  {autoScan}
                </span>
              </>
            )}
          </p>
        </div>
        {/* A live source is read on save and on the guide schedule, not by a
            folder scan, so its card has nothing to rescan or match. */}
        {scannable && (
          <div className="flex flex-wrap items-center gap-2">
            <Button asChild size="sm" variant="ghost">
              <Link to="/manage/unmatched">
                <SearchCheck className="console-nav-icon" aria-hidden />
                {t("fixUnmatched")}
              </Link>
            </Button>
            <RescanButton libraryID={library.id} roots={roots} variant="outline" />
          </div>
        )}
      </header>

      {scannable && (
        <div className="px-4 pt-3 empty:hidden">
          <RescanStatus libraryID={library.id} hasRoots={roots.length > 0} />
        </div>
      )}
      <div className="px-4 pt-3 empty:hidden">
        <SourceHealthNote sourceHealth={library.sourceHealth} />
      </div>
      {/* A library that already has folders opens folded, so a server with many
          libraries lists them in a screen or two (CORE-1123); one still being
          set up, or with a folder the server cannot find, opens on its folders. */}
      <CollapsibleCard
        flush
        level={4}
        title={t(!folders ? "librarySourceAndOptions" : "libraryFoldersAndOptions")}
        defaultOpen={
          targeted ||
          liveSourceEntry ||
          (required && roots.length === 0) ||
          Object.keys(rootProblems).length > 0
        }
      >
        <div className="space-y-4 px-4 pb-4">
          <div className="grid grid-cols-1 gap-4 md:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
            {!folders ? (
              liveSourceEntry && (
                <div id={foldersID}>
                  <LiveSourceSettings libraryID={library.id} />
                </div>
              )
            ) : (
              <section aria-labelledby={foldersID} className="space-y-2">
                <h4 id={foldersID} className="m-0 text-sm font-semibold text-foreground">
                  {t("libraryFolders")}
                </h4>
                {roots.length > 0 && (
                  <ul className="m-0 flex list-none flex-col p-0">
                    {roots.map((root) => (
                      <li
                        key={root}
                        className="flex min-w-0 items-center gap-3 border-b border-[var(--border-hairline)] py-2 last:border-b-0"
                      >
                        <Folder aria-hidden className="size-4 shrink-0 text-primary" />
                        <span className="min-w-0 flex-1" title={root}>
                          <span className="block truncate text-sm font-medium">
                            {lastSegment(root)}
                          </span>
                          <span className="block truncate font-mono text-xs text-muted-foreground">
                            {root}
                          </span>
                          {rootProblems[root] && (
                            <span className="mt-1 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                              <StatusChip tone="red">
                                {t(ROOT_PROBLEM_LABEL[rootProblems[root]])}
                              </StatusChip>
                              {t("libraryRootFixHint")}
                            </span>
                          )}
                        </span>
                        <ConfirmButton
                          variant="ghost"
                          size="sm"
                          confirm="confirmRemoveFolder"
                          actionLabel={t("remove")}
                          disabled={savingRoots}
                          onConfirm={async () => {
                            await saveRoots(roots.filter((item) => item !== root));
                          }}
                          label={
                            <>
                              <X aria-hidden className="size-4" />
                              <span className="sr-only">{t("removeFolder", { path: root })}</span>
                            </>
                          }
                        >
                          <span className="block break-all font-mono text-xs">{root}</span>
                        </ConfirmButton>
                      </li>
                    ))}
                  </ul>
                )}
                {(!max || roots.length < max) && (
                  <form onSubmit={addRoot}>
                    <PathPickerField
                      id={`roots-${library.id}`}
                      label={<span className="sr-only">{t("addFolderPath")}</span>}
                      role="libraryRoot"
                      value={newRoot}
                      libraryID={library.id}
                      placeholder={t("addFolderPath")}
                      onChange={setNewRoot}
                      inputClassName="min-w-0 flex-1 basis-48"
                      selectLabel={t("pathPickerAddThis")}
                      selectDisabled={savingRoots}
                      onSelect={addRootPath}
                      actions={
                        <Button
                          type="submit"
                          size="sm"
                          variant="outline"
                          disabled={savingRoots || !newRoot.trim()}
                        >
                          <FolderPlus className="console-nav-icon" aria-hidden />
                          {t("addFolder")}
                        </Button>
                      }
                    />
                  </form>
                )}
                <ErrorLine message={rootsError} />
              </section>
            )}

            <section aria-labelledby={`options-${library.id}`} className="space-y-1">
              <h4
                id={`options-${library.id}`}
                className="m-0 text-sm font-semibold text-foreground"
              >
                {t("libraryOptions")}
              </h4>
              <div className="divide-y divide-[var(--border-hairline)]">
                {clips && (
                  <SettingRow
                    label={t("previewClips")}
                    help={t("previewClipsHelp")}
                    tip="previewClipsTip"
                    setting="console.libraries.previewClips"
                    checked={library.previewClips}
                    onChange={(c) => void togglePreview(c)}
                  />
                )}
                <SettingRow
                  label={t("showOnHome")}
                  help={t("showOnHomeHelp")}
                  setting="console.libraries.showOnHome"
                  checked={library.showOnHome !== false}
                  onChange={(c) => void toggleShowOnHome(c)}
                />
                <SettingRow
                  label={t("libraryWatchHistory")}
                  help={t("libraryWatchHistoryHelp")}
                  setting="console.libraries.watchHistory"
                  checked={library.watchHistory !== false}
                  onChange={(c) => void toggleWatchHistory(c)}
                />
                {scannable && schedule && (
                  <ScanTimerRows schedule={schedule} onSaved={setSavedSchedule} />
                )}
                {folders && (
                  <>
                    <SettingRow
                      label={t("skipDetectionLabel")}
                      help={t("skipDetectionHelp")}
                      tip="skipDetectionTip"
                      setting="console.libraries.skipDetection"
                      checked={skipDetectionEnabled}
                      onChange={(c) => void toggleSkipDetection(c)}
                    />
                    <SettingRow
                      label={t("sonicAnalysisLabel")}
                      help={t(
                        sonicAnalysis.available ? "sonicAnalysisTip" : "sonicAnalysisUnavailable",
                      )}
                      setting="console.libraries.sonicAnalysis"
                      checked={sonicAnalysis.enabled}
                      disabled={!sonicAnalysis.available}
                      onChange={(c) => void toggleSonicAnalysis(c)}
                    />
                  </>
                )}
                <SettingRow
                  label={t("libraryRestrictedLabel")}
                  help={t(revealed ? "libraryRestrictedHelp" : "libraryRestrictedNeedsUnlock")}
                  tip="libraryRestrictedTip"
                  setting="console.libraries.restricted"
                  checked={library.restricted}
                  disabled={!revealed}
                  onChange={(c) => void toggleRestricted(c)}
                />
              </div>
              <ErrorLine message={optionError} />
            </section>
          </div>

          <LibraryIconPicker library={library} onChanged={onChanged} />

          {scannable && (
            <Advanced>
              <section aria-labelledby={`scan-heading-${library.id}`} className="space-y-2">
                <h4
                  id={`scan-heading-${library.id}`}
                  className="m-0 text-sm font-semibold text-foreground"
                >
                  {t("scanOneFolder")}
                </h4>
                <form onSubmit={scan} className="flex items-end gap-2">
                  <div className="flex-1 space-y-1.5">
                    <Label htmlFor={`scan-${library.id}`}>{t("folderToScan")}</Label>
                    <Select value={scanRoot} onValueChange={setScanRoot}>
                      <SelectTrigger id={`scan-${library.id}`}>
                        <SelectValue placeholder={t("selectFolderToScan")} />
                      </SelectTrigger>
                      <SelectContent>
                        {scanFolders.map((folder) => (
                          <SelectItem key={folder.path} value={folder.path}>
                            {folder.path}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <Button type="submit" size="sm" disabled={!scanRoot.trim() || scanBusy}>
                    <ScanLine className="console-nav-icon" aria-hidden />
                    {scanBusy ? t("rescanScanning") : t("scan")}
                  </Button>
                </form>
                <ErrorLine message={scanError} />
              </section>
            </Advanced>
          )}
          <LibraryLock key={library.id} libraryID={library.id} />
        </div>
        <footer className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border-hairline)] px-4 py-3">
          <RefreshMetadataButton libraryID={library.id} />
          <DeleteLibraryButton library={library} onDeleted={onDeleted} />
        </footer>
      </CollapsibleCard>
    </article>
  );
}

// What the section last did to a library. The control that did it (a card's
// delete button, a deleted library's Restore) is gone by the time the server
// answers, so this line says what happened and takes focus.
type LibraryNotice =
  | { kind: "created" | "deleted" | "restored"; id: string; title: string; live?: boolean }
  | { kind: "purged"; id: string; title: string; mediaRemoved: number };

// Libraries (ADR-0003): the manageable Library list with create + per-Library
// folders / options / scan controls, the plugin binding at creation, and the
// deleted libraries that can still be restored (CORE-1201).
export function Libraries() {
  return <LibrarySettings sources={false} />;
}

export function Sources() {
  return <LibrarySettings sources />;
}

function LibrarySettings({ sources }: { sources: boolean }) {
  const t = useT();
  const { revealed } = useSession();
  const libs = useAsync(fetchLibraries);
  const plugins = useAsync(fetchPlugins);
  const skipDetection = useAsync(fetchSkipDetectionEnabled);
  const sonicAnalysis = useAsync(fetchSonicAnalysisEnabled);
  const watchers = useAsync(fetchWatcherStatus);
  const schedules = useAsync(fetchSchedules);
  const trashed = useAsync(fetchTrashedLibraries);
  const types = useAsync(fetchLibraryTypes);
  const { hash, search } = useLocation();
  const navigate = useNavigate();
  const group = sources ? "remote" : "local";
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const addHash = sources ? "#add-source" : "#add-library";
  // Toolbar setup is local so cancelling keeps the current source or folder link.
  const [showPicker, setShowPicker] = useState(false);
  const adding = showPicker || hash === addHash;

  function closePicker() {
    setShowPicker(false);
    if (hash === addHash) void navigate({ search, hash: "" }, { replace: true });
  }
  const [notice, setNotice] = useState<LibraryNotice | null>(null);
  const noticeRef = useRef<HTMLParagraphElement>(null);
  const noticeID = useId();
  const [undoing, setUndoing] = useState(false);
  // null: Undo has not failed. Otherwise the server's reason, which may be empty.
  const [undoError, setUndoError] = useState<string | null>(null);
  const undoInFlight = useRef(false);

  useEffect(() => {
    if (!notice) return;
    // One microtask late: the closing dialog hands focus back to its trigger in
    // a microtask of its own, and this has to land after it.
    queueMicrotask(() => noticeRef.current?.focus());
  }, [notice]);

  function announce(next: LibraryNotice) {
    setUndoError(null);
    setNotice(next);
  }

  // Watcher state, scan timers and the deleted list all follow the library list.
  async function refreshLibraries() {
    await Promise.all([libs.refresh(), watchers.refresh(), schedules.refresh(), trashed.refresh()]);
  }

  // The server has confirmed, so the card goes at once; the reload behind it
  // picks up anything else that changed.
  async function onLibraryDeleted(library: Pick<LibraryInfo, "id" | "title">) {
    libs.setData((libs.data ?? []).filter((item) => item.id !== library.id));
    announce({ kind: "deleted", id: library.id, title: library.title });
    await Promise.all([refreshLibraries(), skipDetection.refresh()]);
  }

  async function onLibraryRestored(library: Pick<LibraryInfo, "id" | "title">) {
    trashed.setData((trashed.data ?? []).filter((item) => item.id !== library.id));
    announce({ kind: "restored", id: library.id, title: library.title });
    await Promise.all([refreshLibraries(), skipDetection.refresh()]);
  }

  async function onLibraryPurged(result: LibraryPurgeResult) {
    trashed.setData((trashed.data ?? []).filter((item) => item.id !== result.libraryID));
    announce({
      kind: "purged",
      id: result.libraryID,
      title: result.title,
      mediaRemoved: result.mediaRemoved,
    });
    await trashed.refresh();
  }

  // Undo the delete just announced: the same restore "Recently deleted" offers,
  // one click away from the confirmation.
  async function undoDelete(library: Pick<LibraryInfo, "id" | "title">) {
    if (undoInFlight.current) return;
    undoInFlight.current = true;
    setUndoing(true);
    setUndoError(null);
    try {
      await restoreLibrary(library.id);
      requestManifestRefresh();
    } catch (err) {
      setUndoError(err instanceof Error ? err.message : "");
      return;
    } finally {
      undoInFlight.current = false;
      setUndoing(false);
    }
    await onLibraryRestored(library);
  }

  const noticeText = !notice
    ? ""
    : notice.kind === "purged"
      ? t("libraryPurged", { library: notice.title, count: notice.mediaRemoved })
      : notice.kind === "restored"
        ? t("libraryRestored", { library: notice.title })
        : notice.kind === "created"
          ? t(notice.live ? "libraryCreatedLive" : "libraryCreated", { library: notice.title })
          : t("libraryDeleted", { library: notice.title });

  const pluginList = plugins.data ?? [];
  const libraryList = libs.data ?? [];
  const { rows, scannable, allRows } = libraryRows(libraryList, types.data, pluginList, sources);
  // Only the first load shows a skeleton. A later refresh (every folder save
  // starts one) keeps the cards mounted, so it cannot discard a path typed in
  // another card or a library name typed in the add panel.
  const firstLoad =
    (libs.loading && !libs.data) ||
    (!!libraryList.length &&
      ((types.loading && !types.data) || (plugins.loading && !plugins.data)));
  // Keep existing Manage and Overview links to a source working. A file
  // library retains its original #folders- link, including on catalog errors.
  if (!sources && hash === "#add-source") {
    return <Navigate replace to={{ pathname: "/console/sources", search, hash }} />;
  }
  if (!firstLoad && !libs.failed && hash.startsWith("#folders-")) {
    const target = allRows.find(({ library }) => hash === `#folders-${library.id}`);
    if (target?.controls.source && !target.controls.unknownType) {
      return (
        <Navigate
          replace
          to={{ pathname: "/console/sources", search, hash: `#source-${target.library.id}` }}
        />
      );
    }
  }
  const empty = !firstLoad && !libs.failed && rows.length === 0;
  // An empty Libraries page starts with the form; Sources are optional, so
  // their longer form waits for its button (CORE-5036).
  const setupOpen = adding || (empty && !sources);
  const skipDetectionByLibrary = new Map(
    (skipDetection.data ?? []).map((info) => [info.libraryID, info.enabled]),
  );
  const sonicByLibrary = new Map((sonicAnalysis.data ?? []).map((info) => [info.libraryID, info]));

  return (
    <Section
      heading={sources ? "consoleSourcesHeading" : "fileLibraries"}
      lead={sources ? "consoleSourcesLead" : "librariesLead"}
      actions={
        <>
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void refreshLibraries()}
            aria-label={t("refresh")}
            title={t("refresh")}
          >
            <RefreshCw className="console-nav-icon" aria-hidden />
          </Button>
          {!sources && scannable.length > 0 && <RescanAllButton libraries={scannable} />}
          {!setupOpen && (
            <Button size="sm" onClick={() => setShowPicker(true)}>
              <Plus className="console-nav-icon" aria-hidden />
              {t(sources ? "addLibrarySource" : "taskAddLibrary")}
            </Button>
          )}
        </>
      }
    >
      {!sources && <MissingProviderKeys libraries={libs.data} />}
      {types.failed && !setupOpen && (
        <ErrorState message="libraryTypesFailed" onRetry={() => void types.refresh()} />
      )}

      {setupOpen && (
        <LibrarySetup
          key={adding ? addHash : group}
          types={types}
          group={group}
          // The server leaves out library types a store host may not offer
          // (ADR-0244 D6, ADR-0248), so the list is shown as it comes.
          onCancel={
            empty && !adding
              ? undefined
              : () => {
                  closePicker();
                  // A live Library whose source failed to save already exists;
                  // list it so its card can finish the setup.
                  void refreshLibraries();
                }
          }
          onCreated={async (library, stillOpen) => {
            // A committed library still needs its first scan if the owner
            // switched sections. Only refresh the page that started the save.
            void startRescan(library.id, library.roots);
            if (!mounted.current) return;
            if (stillOpen) closePicker();
            announce({
              kind: "created",
              id: library.id,
              title: library.title,
              live: library.live,
            });
            await Promise.all([refreshLibraries(), skipDetection.refresh()]);
          }}
        />
      )}

      {notice && (
        <div className="rounded-lg border border-foreground/10 bg-foreground/[0.03] px-3 py-2.5">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            <p
              ref={noticeRef}
              id={noticeID}
              role="status"
              tabIndex={-1}
              className="m-0 flex min-w-0 items-start gap-2.5 rounded-sm text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <Check aria-hidden className="mt-0.5 size-4 shrink-0 text-[var(--state-direct)]" />
              {noticeText}
            </p>
            {notice.kind === "deleted" && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                aria-describedby={noticeID}
                aria-disabled={undoing || undefined}
                onClick={() => void undoDelete(notice)}
              >
                {undoing ? <Loader2 aria-hidden className="animate-spin" /> : <Undo2 aria-hidden />}
                {undoing ? t("restoreLibraryBusy") : t("undoDeleteLibrary")}
              </Button>
            )}
          </div>
          <MutationFailure title={t("restoreLibraryFailed")} reason={undoError} />
        </div>
      )}

      <div data-setting="console.libraries.list">
        {firstLoad ? (
          <Skeleton className="h-40 w-full" />
        ) : libs.failed ? (
          <ErrorState message="consoleConfigUnavailable" />
        ) : empty ? (
          <EmptyState message={sources ? "manageSourcesEmpty" : "manageFilesEmpty"} />
        ) : (
          <div className="grid grid-cols-1 gap-4">
            {rows.map(({ library, controls, plugin }) => (
              <LibraryCard
                key={library.id}
                library={library}
                controls={controls}
                plugin={plugin}
                skipDetectionEnabled={skipDetectionByLibrary.get(library.id) ?? false}
                sonicAnalysis={
                  sonicByLibrary.get(library.id) ?? { enabled: false, available: false }
                }
                revealed={revealed}
                watcher={watchers.data?.find((w) => w.libraryID === library.id)}
                scanSchedule={schedules.data?.find((s) => s.id === `scan:${library.id}`)}
                onChanged={() => {
                  void refreshLibraries();
                  void skipDetection.refresh();
                  void sonicAnalysis.refresh();
                }}
                onDeleted={() => void onLibraryDeleted(library)}
              />
            ))}
          </div>
        )}
      </div>

      {!sources && (
        <div className="pt-4">
          <PhotoMetadataSetting />
        </div>
      )}

      {/* Shown only once the list has loaded with something in it: a failed or
          empty load leaves the section as it was before libraries could be
          restored. */}
      {!sources && (
        <DeletedLibraries
          libraries={trashed.data ?? []}
          onRestored={onLibraryRestored}
          onPurged={onLibraryPurged}
        />
      )}
    </Section>
  );
}

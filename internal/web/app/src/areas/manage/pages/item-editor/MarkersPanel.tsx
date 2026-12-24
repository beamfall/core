import { X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  ManageSection,
  ManageTable,
  StatusBadge,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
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
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Segmented } from "@/components/ui/segmented";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  createMarker,
  deleteMarker,
  fetchMarkers,
  fetchTrashedMarkers,
  restoreMarker,
  updateMarker,
} from "@/lib/graphql";
import type { MarkerInfo, MarkerInput } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { formatDateTime } from "../../lib/schedule";
import type { ItemPanelProps } from "./types";

// Marker editor (WEB-5E / ADR-0033 / ADR-0048 / ADR-0061): the manager surface
// for content-level Markers on one Media item. Edit each
// Marker's start/end seconds, title, skip-segment kind, and tags
// (createMarker / updateMarker), reorder by start time, bulk-retag or
// bulk-delete the selection, and restore soft-deleted Markers. Delete is soft
// (deleteMarker → trash, HARD invariant #6); restore brings a row back live
// with its marker_tag rows intact. The kind vocabulary is closed and domain-
// agnostic (ADR-0048 — "" / intro / recap / credits); the server is the
// authority on every mutation, this surface is only an affordance.

// The closed skip-segment vocabulary (ADR-0048 / store.SegmentKinds). "" is a
// plain chapter/point Marker. Clients ship the vocabulary compiled in; the
// server CHECK rejects anything else.
const SEGMENT_KINDS = ["intro", "recap", "credits"] as const;

// A draft for a new Marker on the loaded Media item. The server rejects a
// Marker with no title, kind or tag, so a new row starts with a placeholder
// title the manager then edits.
function newDraft(title: string): MarkerInput {
  return { title, startSeconds: 0, endSeconds: null, segmentKind: "", tags: [] };
}

// The server stores a range only when end > start; a point Marker has no end.
function rangeInvalid(draft: MarkerInput): boolean {
  return draft.endSeconds != null && draft.endSeconds <= draft.startSeconds;
}

// Runs one mutation per Marker and settles them all, so one failure neither
// hides the others' results nor leaves the list stale. Returns the failures.
async function countFailures(
  markers: MarkerInfo[],
  run: (marker: MarkerInfo) => Promise<unknown>,
): Promise<number> {
  const results = await Promise.allSettled(markers.map(run));
  return results.filter((r) => r.status === "rejected").length;
}

function toDraft(marker: MarkerInfo): MarkerInput {
  return {
    title: marker.title ?? "",
    startSeconds: marker.startSeconds,
    endSeconds: marker.endSeconds ?? null,
    segmentKind: marker.segmentKind ?? "",
    tags: marker.tags ?? [],
  };
}

// Sort live Markers by start time so reorder reads top-to-bottom in timeline
// order; ties fall back to id for a stable order.
function byStart(a: MarkerInfo, b: MarkerInfo): number {
  if (a.startSeconds !== b.startSeconds) return a.startSeconds - b.startSeconds;
  return a.id.localeCompare(b.id);
}

function formatTimecode(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const hrs = Math.floor(s / 3600);
  const mins = Math.floor((s % 3600) / 60);
  const secs = s % 60;
  const pad = (n: number) => String(n).padStart(2, "0");
  return hrs > 0 ? `${hrs}:${pad(mins)}:${pad(secs)}` : `${mins}:${pad(secs)}`;
}

export function MarkersPanel({ mediaID: itemID, onDirtyChange, refresh }: ItemPanelProps) {
  const t = useT();
  // The item whose rows are shown; empty until its load lands, so nothing writes to it before then.
  const [mediaID, setMediaID] = useState("");
  const [markers, setMarkers] = useState<MarkerInfo[]>([]);
  const [trashed, setTrashed] = useState<MarkerInfo[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [loaded, setLoaded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [creating, setCreating] = useState(false);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  // Only the newest load may land, so a slow earlier pick cannot replace it.
  const loadSeq = useRef(0);
  // The Media ID the tab is for, set when a load starts; a finished create
  // reloads only if it still matches.
  const targetRef = useRef("");

  const load = useCallback(
    async (id: string) => {
      setLoadFailed(false);
      setError("");
      const target = id.trim();
      if (!target) return;
      const seq = ++loadSeq.current;
      setLoading(true);
      if (target !== targetRef.current) {
        // A new item: hide the old one's rows so New and row actions cannot write to it mid-load.
        targetRef.current = target;
        setMediaID("");
        setMarkers([]);
        setTrashed([]);
        setSelected(new Set());
        setLoaded(false);
      }
      try {
        const [live, dead] = await Promise.all([fetchMarkers(target), fetchTrashedMarkers(target)]);
        if (seq !== loadSeq.current) return;
        setMediaID(target);
        setMarkers([...live].sort(byStart));
        setTrashed(dead);
        setSelected(new Set());
        setLoaded(true);
      } catch {
        if (seq === loadSeq.current) setLoadFailed(true);
      } finally {
        if (seq === loadSeq.current) setLoading(false);
      }
    },
    [t],
  );

  // No item unloads the panel so New cannot target the old one. A new refresh
  // reads the same item again; rows that still exist keep their drafts.
  useEffect(() => {
    if (itemID) {
      void load(itemID);
    } else {
      targetRef.current = "";
      setMediaID("");
      setMarkers([]);
      setTrashed([]);
      setSelected(new Set());
      setLoaded(false);
      setLoading(false);
    }
    return () => {
      loadSeq.current++;
    };
  }, [itemID, load, refresh]);

  // The rows, and the bulk form, holding edits nobody has saved.
  const dirtyRows = useRef(new Set<string>());
  const onRowDirty = useCallback(
    (id: string, dirty: boolean) => {
      if (dirty) dirtyRows.current.add(id);
      else dirtyRows.current.delete(id);
      onDirtyChange?.(dirtyRows.current.size > 0);
    },
    [onDirtyChange],
  );

  const reload = useCallback(() => void load(mediaID), [load, mediaID]);

  const onCreate = async () => {
    const id = mediaID;
    if (!id || creating) return;
    setError("");
    setCreating(true);
    try {
      await createMarker(id, newDraft(t("markersNewTitle")));
      // Reload even if another reload ran meanwhile: it may have read before this create committed.
      if (targetRef.current === id) await load(id);
    } catch {
      if (targetRef.current === id) setError(t("markersSaveFailed"));
    } finally {
      setCreating(false);
    }
  };

  const onSaved = useCallback(() => void load(mediaID), [load, mediaID]);

  const toggleSelected = (id: string, on: boolean) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  };

  const selectedMarkers = useMemo(
    () => markers.filter((m) => selected.has(m.id)),
    [markers, selected],
  );

  return (
    <div className="space-y-4">
      <ManageSection
        lead={t("markersLead")}
        actions={
          loaded ? (
            <StatusBadge state="neutral">
              {t("markersCount", { count: markers.length })}
            </StatusBadge>
          ) : undefined
        }
      >
        <div className="flex flex-wrap items-end justify-end gap-3">
          <Button type="button" onClick={onCreate} disabled={!mediaID || creating}>
            {creating ? t("loading") : t("markersNew")}
          </Button>
        </div>
        {loadFailed && (
          <ErrorState message="markersUnavailable" onRetry={() => void load(targetRef.current)} />
        )}
        <ErrorLine message={error} />

        {loading && !loaded ? (
          <ManageTable className="mt-3">
            <TableBody>
              <TableSkeletonRows columns={3} rows={3} />
            </TableBody>
          </ManageTable>
        ) : loaded ? (
          markers.length === 0 ? (
            <EmptyLine message={t("markersEmpty")} />
          ) : (
            <div className="mt-3 space-y-2">
              {markers.map((marker, i) => (
                <MarkerRow
                  key={marker.id}
                  marker={marker}
                  selected={selected.has(marker.id)}
                  canMoveUp={i > 0}
                  canMoveDown={i < markers.length - 1}
                  neighborUp={markers[i - 1]}
                  neighborDown={markers[i + 1]}
                  onToggleSelected={(on) => toggleSelected(marker.id, on)}
                  onSaved={onSaved}
                  onError={setError}
                  onDirtyChange={onRowDirty}
                />
              ))}
            </div>
          )
        ) : (
          <div className="mt-3">
            <EmptyLine message={t("manageSelectMediaPrompt")} />
          </div>
        )}
      </ManageSection>

      {loaded && markers.length > 0 && (
        <BulkSection
          selected={selectedMarkers}
          totalCount={markers.length}
          onSelectAll={() => setSelected(new Set(markers.map((m) => m.id)))}
          onClearSelection={() => setSelected(new Set())}
          onApplied={reload}
          onDirtyChange={onRowDirty}
        />
      )}

      {loaded && <TrashedSection markers={trashed} onRestored={reload} />}
    </div>
  );
}

// One editable Marker. Holds its own draft so edits stay local until Save; the
// reorder buttons swap the start seconds with the timeline neighbor and persist
// both (the list re-sorts by start on reload). Delete is soft and confirmed.
function MarkerRow({
  marker,
  selected,
  canMoveUp,
  canMoveDown,
  neighborUp,
  neighborDown,
  onToggleSelected,
  onSaved,
  onError,
  onDirtyChange,
}: {
  marker: MarkerInfo;
  selected: boolean;
  canMoveUp: boolean;
  canMoveDown: boolean;
  neighborUp?: MarkerInfo;
  neighborDown?: MarkerInfo;
  onToggleSelected: (on: boolean) => void;
  onSaved: () => void;
  onError: (message: string) => void;
  onDirtyChange: (id: string, dirty: boolean) => void;
}) {
  const t = useT();
  const [draft, setDraft] = useState<MarkerInput>(() => toDraft(marker));
  const [tagInput, setTagInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [expanded, setExpanded] = useState(true);

  // A reload after a swap hands this row new seconds; the draft must follow or
  // the next Save would write the pre-swap values back. A reload that leaves
  // this Marker as it was (another row's save) keeps the unsaved draft.
  const stored = JSON.stringify(toDraft(marker));
  useEffect(() => {
    setDraft(JSON.parse(stored) as MarkerInput);
  }, [stored]);

  const dirty = tagInput.trim() !== "" || JSON.stringify(draft) !== stored;
  useEffect(() => {
    onDirtyChange(marker.id, dirty);
    return () => onDirtyChange(marker.id, false);
  }, [marker.id, dirty, onDirtyChange]);

  const set = (patch: Partial<MarkerInput>) => {
    setSaved(false);
    setDraft((d) => ({ ...d, ...patch }));
  };

  const addTag = () => {
    const tag = tagInput.trim();
    if (!tag) return;
    const tags = draft.tags ?? [];
    if (!tags.includes(tag)) set({ tags: [...tags, tag] });
    setTagInput("");
  };

  const removeTag = (tag: string) => set({ tags: (draft.tags ?? []).filter((x) => x !== tag) });

  const onSave = async () => {
    onError("");
    setSaved(false);
    setBusy(true);
    const pendingTag = tagInput.trim();
    const tags = draft.tags ?? [];
    const nextDraft =
      pendingTag && !tags.includes(pendingTag) ? { ...draft, tags: [...tags, pendingTag] } : draft;
    if (pendingTag) {
      setDraft(nextDraft);
      setTagInput("");
    }
    try {
      await updateMarker(marker.id, nextDraft);
      setSaved(true);
      onSaved();
    } catch {
      onError(t("markersSaveFailed"));
    } finally {
      setBusy(false);
    }
  };

  // Reorder: swap start positions with the timeline neighbor while preserving
  // each marker's own duration so ranged segments never invert (start > end).
  const swapWith = async (neighbor: MarkerInfo) => {
    onError("");
    setBusy(true);
    const myDuration =
      marker.endSeconds != null ? Math.max(0, marker.endSeconds - marker.startSeconds) : null;
    const neighborDuration =
      neighbor.endSeconds != null ? Math.max(0, neighbor.endSeconds - neighbor.startSeconds) : null;
    try {
      await Promise.all([
        updateMarker(marker.id, {
          ...draft,
          startSeconds: neighbor.startSeconds,
          endSeconds: myDuration != null ? neighbor.startSeconds + myDuration : null,
        }),
        updateMarker(neighbor.id, {
          ...toDraft(neighbor),
          startSeconds: marker.startSeconds,
          endSeconds: neighborDuration != null ? marker.startSeconds + neighborDuration : null,
        }),
      ]);
      onSaved();
    } catch {
      onError(t("markersSaveFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onDelete = async () => {
    onError("");
    setBusy(true);
    try {
      await deleteMarker(marker.id);
      onSaved();
    } catch {
      onError(t("markersDeleteFailed"));
    } finally {
      setBusy(false);
    }
  };

  // A detector-authored kind (ADR-0193 `ad`) is not offered for authoring but
  // must still show as the row's current value.
  const kindOptions: readonly string[] =
    draft.segmentKind && !(SEGMENT_KINDS as readonly string[]).includes(draft.segmentKind)
      ? [...SEGMENT_KINDS, draft.segmentKind]
      : SEGMENT_KINDS;
  const invalidRange = rangeInvalid(draft);

  const kindLabel = marker.segmentKind || t("markersChapter");
  const timeSummary =
    marker.endSeconds != null
      ? `${formatTimecode(marker.startSeconds)}–${formatTimecode(marker.endSeconds)}`
      : formatTimecode(marker.startSeconds);

  return (
    <div className={`manage-section rounded-lg border p-3 ${selected ? "border-primary/60" : ""}`}>
      <div className="flex flex-wrap items-center gap-2">
        <Checkbox
          checked={selected}
          onCheckedChange={(v) => onToggleSelected(v === true)}
          aria-label={`${t("markersHeading")} ${marker.title || marker.id}`}
        />
        <span className="manage-mono text-xs text-muted-foreground">{timeSummary}</span>
        <span className="min-w-0 grow break-words text-sm font-semibold">
          {marker.title || marker.id}
        </span>
        <StatusBadge state={marker.segmentKind ? "cyan" : "neutral"}>{kindLabel}</StatusBadge>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy || !canMoveUp}
            aria-label={t("markersMoveEarlier")}
            onClick={() => neighborUp && swapWith(neighborUp)}
          >
            ↑
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={busy || !canMoveDown}
            aria-label={t("markersMoveLater")}
            onClick={() => neighborDown && swapWith(neighborDown)}
          >
            ↓
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            aria-expanded={expanded}
            onClick={() => setExpanded((prev) => !prev)}
          >
            {expanded ? t("manageCollapse") : t("manageExpand")}
          </Button>
        </div>
      </div>

      {expanded && (
        <>
          <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div className="space-y-1">
              <Label htmlFor={`start-${marker.id}`}>{t("markersStart")}</Label>
              <Input
                id={`start-${marker.id}`}
                type="number"
                min={0}
                value={draft.startSeconds}
                onChange={(e) => {
                  const parsed = Number(e.target.value);
                  set({ startSeconds: Number.isFinite(parsed) ? Math.max(0, parsed) : 0 });
                }}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor={`end-${marker.id}`}>{t("markersEnd")}</Label>
              <Input
                id={`end-${marker.id}`}
                type="number"
                min={0}
                aria-invalid={invalidRange || undefined}
                aria-describedby={invalidRange ? `end-error-${marker.id}` : undefined}
                value={draft.endSeconds ?? ""}
                onChange={(e) =>
                  set({
                    endSeconds:
                      e.target.value === "" ? null : Math.max(0, Number(e.target.value) || 0),
                  })
                }
              />
              {invalidRange && (
                <p id={`end-error-${marker.id}`} className="text-xs text-destructive">
                  {t("markersEndBeforeStart")}
                </p>
              )}
            </div>
            <div className="space-y-1">
              <Label htmlFor={`kind-${marker.id}`}>{t("markersKind")}</Label>
              <Select
                value={draft.segmentKind || "__none__"}
                onValueChange={(v) => set({ segmentKind: v === "__none__" ? "" : v })}
              >
                <SelectTrigger id={`kind-${marker.id}`}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="__none__">{t("markersKindNone")}</SelectItem>
                  {kindOptions.map((kind) => (
                    <SelectItem key={kind} value={kind}>
                      {kind}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="mt-3 space-y-1">
            <Label htmlFor={`title-${marker.id}`}>{t("title")}</Label>
            <Input
              id={`title-${marker.id}`}
              value={draft.title ?? ""}
              onChange={(e) => set({ title: e.target.value })}
            />
          </div>

          <div className="mt-3 space-y-1">
            <Label>{t("markersTags")}</Label>
            <div className="flex flex-wrap items-center gap-2">
              {(draft.tags ?? []).map((tag) => (
                <span
                  key={tag}
                  className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs"
                >
                  {tag}
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label={`${t("markersDelete")} ${tag}`}
                    className="size-6 text-muted-foreground hover:bg-transparent hover:text-destructive"
                    onClick={() => removeTag(tag)}
                  >
                    <X aria-hidden />
                  </Button>
                </span>
              ))}
              <Input
                className="w-32"
                value={tagInput}
                placeholder={t("markersAddTag")}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setTagInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    addTag();
                  }
                }}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={!tagInput.trim()}
                onClick={addTag}
              >
                {t("markersRetagAdd")}
              </Button>
            </div>
          </div>

          <div className="mt-3 flex flex-wrap items-center gap-2">
            {saved && (
              <span role="status" className="text-xs text-muted-foreground">
                {t("manageSaved")}
              </span>
            )}
            <span className="grow" />
            <ConfirmDelete label={marker.title || marker.id} disabled={busy} onConfirm={onDelete} />
            <Button type="button" size="sm" disabled={busy || invalidRange} onClick={onSave}>
              {busy ? t("loading") : t("save")}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}

// The destructive-delete confirm gate (HARD invariant #6). Delete is soft, but
// the confirm matches the manage register's destructive pattern; restore is the
// recovery path from the Deleted markers panel.
function ConfirmDelete({
  label,
  disabled,
  onConfirm,
}: {
  label: string;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const t = useT();
  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="text-destructive"
          disabled={disabled}
        >
          {t("markersDelete")}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("markersDelete")}</AlertDialogTitle>
          <AlertDialogDescription>{label}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={onConfirm}
            className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
          >
            {t("markersDelete")}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

const BULK_FORM = "bulk";

// Bulk retag (add or replace) + bulk soft-delete over the current selection.
// Each marker is updated/deleted server-side; the parent reloads after apply so
// the list reflects the authoritative state.
function BulkSection({
  selected,
  totalCount,
  onSelectAll,
  onClearSelection,
  onApplied,
  onDirtyChange,
}: {
  selected: MarkerInfo[];
  totalCount: number;
  onSelectAll: () => void;
  onClearSelection: () => void;
  onApplied: () => void;
  onDirtyChange: (id: string, dirty: boolean) => void;
}) {
  const t = useT();
  const [mode, setMode] = useState<"add" | "replace">("add");
  const [tags, setTags] = useState<string[]>([]);
  const [tagInput, setTagInput] = useState("");
  const [applied, setApplied] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const count = selected.length;
  const effectiveTags = useMemo(() => {
    const pending = tagInput.trim();
    return pending && !tags.includes(pending) ? [...tags, pending] : tags;
  }, [tags, tagInput]);
  // Tags stay listed after a retag for the next selection, but they are saved by then.
  const edit = JSON.stringify([mode, ...effectiveTags]);
  const [savedEdit, setSavedEdit] = useState("");
  const dirty = effectiveTags.length > 0 && edit !== savedEdit;
  useEffect(() => {
    if (effectiveTags.length === 0) setSavedEdit("");
  }, [effectiveTags]);
  useEffect(() => {
    onDirtyChange(BULK_FORM, dirty);
    return () => onDirtyChange(BULK_FORM, false);
  }, [dirty, onDirtyChange]);
  const canRun = count > 0 && effectiveTags.length > 0 && !busy;

  useEffect(() => {
    setApplied(0);
  }, [count, mode]);

  const addTag = () => {
    const tag = tagInput.trim();
    if (tag && !tags.includes(tag)) setTags([...tags, tag]);
    setTagInput("");
  };

  const onRetag = async () => {
    setError("");
    if (!canRun) return;
    setBusy(true);
    const nextTags = effectiveTags;
    if (tagInput.trim()) {
      setTags(nextTags);
      setTagInput("");
    }
    const failed = await countFailures(selected, (m) => {
      const draft = toDraft(m);
      const merged =
        mode === "replace" ? nextTags : [...new Set([...(draft.tags ?? []), ...nextTags])];
      return updateMarker(m.id, { ...draft, tags: merged });
    });
    setBusy(false);
    setApplied(count - failed);
    if (failed === 0) setSavedEdit(edit);
    if (failed > 0) setError(t("markersBulkPartialFailed", { failed, count }));
    onApplied();
  };

  const onBulkDelete = async () => {
    setError("");
    if (count === 0 || busy) return;
    setBusy(true);
    const failed = await countFailures(selected, (m) => deleteMarker(m.id));
    setBusy(false);
    if (failed > 0) setError(t("markersBulkPartialFailed", { failed, count }));
    onApplied();
  };

  return (
    <ManageSection
      title={t("markersBulkHeading")}
      lead={t("markersBulkLead")}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={count === totalCount}
            onClick={onSelectAll}
          >
            {t("manageSelectAll", { count: totalCount })}
          </Button>
          {count > 0 && (
            <Button type="button" variant="ghost" size="sm" onClick={onClearSelection}>
              {t("clear")}
            </Button>
          )}
          <StatusBadge state={count > 0 ? "green" : "neutral"}>
            {t("markersSelectedCount", { count })}
          </StatusBadge>
        </div>
      }
    >
      <div className="space-y-3">
        <div className="space-y-1">
          <Label>{t("markersRetagMode")}</Label>
          <Segmented
            label={t("markersRetagMode")}
            value={mode}
            onChange={setMode}
            options={[
              { value: "add", label: t("markersRetagAdd") },
              { value: "replace", label: t("markersRetagReplace") },
            ]}
          />
        </div>

        <div className="space-y-1">
          <Label>{t("markersTags")}</Label>
          <div className="flex flex-wrap items-center gap-2">
            {tags.map((tag) => (
              <span
                key={tag}
                className="inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs"
              >
                {tag}
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={`${t("markersDelete")} ${tag}`}
                  className="size-6 text-muted-foreground hover:bg-transparent hover:text-destructive"
                  onClick={() => setTags(tags.filter((x) => x !== tag))}
                >
                  <X aria-hidden />
                </Button>
              </span>
            ))}
            <Input
              className="w-32"
              value={tagInput}
              placeholder={t("markersAddTag")}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setTagInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  addTag();
                }
              }}
            />
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={!tagInput.trim()}
              onClick={addTag}
            >
              {t("markersRetagAdd")}
            </Button>
          </div>
        </div>

        <div className="flex items-center justify-end gap-3">
          <Button type="button" disabled={!canRun} onClick={onRetag}>
            {t("markersRetag", { count })}
          </Button>
        </div>

        {applied > 0 && (
          <StatusBadge state="green">{t("markersRetagDone", { count: applied })}</StatusBadge>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-3">
          <p className="min-w-0 flex-1 text-sm text-muted-foreground">
            {t("markersBulkDeleteLead")}
          </p>
          <BulkDeleteConfirm
            count={count}
            disabled={busy || count === 0}
            onConfirm={onBulkDelete}
          />
        </div>
        <ErrorLine message={error} />
      </div>
    </ManageSection>
  );
}

function BulkDeleteConfirm({
  count,
  disabled,
  onConfirm,
}: {
  count: number;
  disabled: boolean;
  onConfirm: () => void;
}) {
  const t = useT();
  return (
    <AlertDialog>
      <AlertDialogTrigger asChild>
        <Button
          type="button"
          variant="outline"
          className="ml-auto text-destructive"
          disabled={disabled}
        >
          {t("markersBulkDelete", { count })}
        </Button>
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t("markersBulkDelete", { count })}</AlertDialogTitle>
          <AlertDialogDescription>{t("markersBulkDeleteLead")}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
          <AlertDialogAction
            onClick={onConfirm}
            className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
          >
            {t("markersBulkDelete", { count })}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

// Soft-deleted Markers for this Media item, restorable one row at a time
// (HARD invariant #6). restoreMarker brings a row back live with its marker_tag
// rows intact; the parent reloads so it rejoins the editor list.
function TrashedSection({
  markers,
  onRestored,
}: {
  markers: MarkerInfo[];
  onRestored: () => void;
}) {
  const t = useT();
  const [restoringID, setRestoringID] = useState("");
  const [error, setError] = useState("");

  const onRestore = async (marker: MarkerInfo) => {
    setError("");
    setRestoringID(marker.id);
    try {
      await restoreMarker(marker.id);
      onRestored();
    } catch {
      setError(t("markersRestoreFailed"));
    } finally {
      setRestoringID("");
    }
  };

  return (
    <ManageSection
      title={t("markersTrashedHeading")}
      actions={
        <StatusBadge state="neutral">
          {t("markersTrashedCount", { count: markers.length })}
        </StatusBadge>
      }
    >
      {markers.length === 0 ? (
        <EmptyLine message={t("markersTrashedEmpty")} />
      ) : (
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>{t("title")}</TableHead>
              <TableHead>{t("markersTrashedStart")}</TableHead>
              <TableHead>{t("markersTrashedDeleted")}</TableHead>
              <TableHead className="text-right">{t("restore")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {markers.map((marker) => (
              <TableRow key={marker.id}>
                <TableCell className="manage-cell-primary">{marker.title || marker.id}</TableCell>
                <TableCell className="manage-cell-num">{marker.startSeconds}s</TableCell>
                <TableCell className="manage-cell-num">
                  {marker.trashedAt ? formatDateTime(marker.trashedAt) : "—"}
                </TableCell>
                <TableCell className="text-right">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={restoringID !== ""}
                    onClick={() => onRestore(marker)}
                  >
                    {restoringID === marker.id ? t("loading") : t("restore")}
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </ManageTable>
      )}
      <ErrorLine message={error} />
    </ManageSection>
  );
}

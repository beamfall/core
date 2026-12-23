import { ArrowDown, ArrowUp, GripVertical } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { EntityMultiPicker } from "@/components/beamfall/EntityPicker";
import { ErrorLine } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { combineMedia, fetchMediaFiles, reorderParts, splitMedia, undoBatch } from "@/lib/graphql";
import type { BatchResultInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useReportUnsaved } from "@/lib/unsavedEdits";
import { clearViewerCache } from "@/lib/viewerCache";
import { moveItem, type PartRow, partRows, sameOrder } from "./mediaPartsOrder";

type Done = "assignPartsReordered" | "assignPartsSplitDone" | "assignPartsCombined";

interface Outcome {
  message: string;
  batchID?: string;
}

export interface MediaPartsEditorProps {
  mediaID: string;
  /** Called after any Parts write lands so the page can refresh its item. */
  onChanged: () => void;
  /** Told when an unsaved order or a choice of books to combine appears or goes. */
  onDirtyChange?: (dirty: boolean) => void;
}

/** Combine books, split Parts out and set Parts' playback order (CORE-3138). */
export function MediaPartsEditor({ mediaID, onChanged, onDirtyChange }: MediaPartsEditorProps) {
  const t = useT();
  const [saved, setSaved] = useState<PartRow[] | null>(null);
  const [order, setOrder] = useState<PartRow[]>([]);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [sources, setSources] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const [dragFrom, setDragFrom] = useState<number | null>(null);

  const dirty = saved !== null && !sameOrder(order, saved);
  // A failed reload hides the form, so nothing in it can still be saved.
  useReportUnsaved(!loadFailed && (dirty || sources.length > 0), onDirtyChange);

  const load = useCallback(async () => {
    try {
      const rows = partRows(await fetchMediaFiles(mediaID));
      setLoadFailed(false);
      setSaved(rows);
      setOrder(rows);
      setSelected(new Set());
    } catch {
      setLoadFailed(true);
    }
  }, [mediaID]);

  useEffect(() => {
    void load();
  }, [load]);

  const afterWrite = async () => {
    clearViewerCache();
    await load();
    onChanged();
  };

  const write = async (call: () => Promise<BatchResultInfo>, done: Done) => {
    setBusy(true);
    setError("");
    setOutcome(null);
    try {
      const result = await call();
      setOutcome({ message: t(done), batchID: result.batchID || undefined });
      await afterWrite();
      return true;
    } catch {
      setError(t("assignPartsFailed"));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const onUndo = async (batchID: string) => {
    setBusy(true);
    setError("");
    try {
      await undoBatch(batchID);
      setOutcome({ message: t("assignPartsUndone") });
      await afterWrite();
    } catch {
      setError(t("assignPartsUndoFailed"));
    } finally {
      setBusy(false);
    }
  };

  const move = (from: number, to: number) => setOrder((rows) => moveItem(rows, from, to));
  const toggle = (id: string, on: boolean) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });

  if (loadFailed) return <ErrorLine message={t("assignBookLoadFailed")} />;
  if (!saved) return null;

  const splitAll = selected.size > 0 && selected.size >= order.length;
  const combineSelf = sources.includes(mediaID);
  const onDrop = (to: number) => {
    if (dragFrom !== null && dragFrom !== to) move(dragFrom, to);
    setDragFrom(null);
  };

  return (
    <div className="space-y-6">
      <section className="space-y-3" aria-labelledby="assign-parts-list">
        <h4 id="assign-parts-list" className="sr-only">
          {t("assignPartsList")}
        </h4>
        <p className="text-sm text-[var(--text-secondary)]">{t("assignPartsHint")}</p>
        <ol className="divide-y divide-[var(--border-hairline)] rounded-[var(--radius-card)] border border-[var(--border-hairline)]">
          {order.map((part, index) => (
            <li
              key={part.id}
              data-testid="assign-part-row"
              draggable={!busy}
              onDragStart={(event) => {
                event.dataTransfer.effectAllowed = "move";
                setDragFrom(index);
              }}
              onDragOver={(event) => event.preventDefault()}
              onDrop={(event) => {
                event.preventDefault();
                onDrop(index);
              }}
              onDragEnd={() => setDragFrom(null)}
              className={`flex items-center gap-3 px-3 py-2 ${dragFrom === index ? "opacity-50" : ""}`}
            >
              <GripVertical
                aria-label={t("assignPartsDrag", { name: part.name })}
                className="size-4 shrink-0 cursor-grab text-[var(--text-secondary)]"
              />
              <Checkbox
                checked={selected.has(part.id)}
                disabled={busy}
                aria-label={t("assignPartsSelect", { name: part.name })}
                onCheckedChange={(on) => toggle(part.id, on === true)}
              />
              <span className="w-6 shrink-0 text-right text-sm tabular-nums text-[var(--text-secondary)]">
                {index + 1}
              </span>
              <span
                className="min-w-0 flex-1 truncate"
                title={t("assignPartsItem", { number: index + 1, name: part.name })}
              >
                {part.name}
              </span>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                disabled={busy || index === 0}
                aria-label={t("assignPartsMoveUp", { name: part.name })}
                onClick={() => move(index, index - 1)}
              >
                <ArrowUp aria-hidden />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                disabled={busy || index === order.length - 1}
                aria-label={t("assignPartsMoveDown", { name: part.name })}
                onClick={() => move(index, index + 1)}
              >
                <ArrowDown aria-hidden />
              </Button>
            </li>
          ))}
        </ol>
        <div className="flex flex-wrap items-center gap-3">
          <Button
            type="button"
            disabled={busy || !dirty}
            onClick={() =>
              void write(
                () =>
                  reorderParts(
                    mediaID,
                    order.map((part) => part.id),
                  ),
                "assignPartsReordered",
              )
            }
          >
            {t("assignPartsSaveOrder")}
          </Button>
          {dirty && (
            <Button type="button" variant="ghost" disabled={busy} onClick={() => setOrder(saved)}>
              {t("assignPartsResetOrder")}
            </Button>
          )}
          {selected.size > 0 && (
            <Button
              type="button"
              variant="outline"
              disabled={busy || splitAll || dirty}
              onClick={() =>
                void write(() => splitMedia(mediaID, [...selected]), "assignPartsSplitDone")
              }
            >
              {t("assignPartsSplit")}
            </Button>
          )}
        </div>
        {splitAll && (
          <p role="status" className="text-sm text-[var(--text-secondary)]">
            {t("assignPartsSplitKeepOne")}
          </p>
        )}
      </section>

      <section className="space-y-3" aria-labelledby="assign-parts-combine">
        <h4 id="assign-parts-combine" className="font-medium">
          {t("assignPartsCombineHeading")}
        </h4>
        <p className="text-sm text-[var(--text-secondary)]">{t("assignPartsCombineHint")}</p>
        <Label htmlFor="assign-parts-combine-pick" className="sr-only">
          {t("assignPartsCombineLabel")}
        </Label>
        <EntityMultiPicker
          id="assign-parts-combine-pick"
          kind="media"
          value={sources}
          onChange={setSources}
          disabled={busy}
          ariaLabel={t("assignPartsCombineLabel")}
        />
        {combineSelf && <ErrorLine message={t("assignPartsCombineSelf")} />}
        <Button
          type="button"
          variant="outline"
          disabled={busy || sources.length === 0 || combineSelf || dirty}
          onClick={async () => {
            const ok = await write(() => combineMedia(mediaID, sources), "assignPartsCombined");
            if (ok) setSources([]);
          }}
        >
          {t("assignPartsCombineApply")}
        </Button>
      </section>

      {outcome && (
        <div role="status" className="flex flex-wrap items-center gap-3 text-sm">
          <span>{outcome.message}</span>
          {outcome.batchID && (
            <Button
              type="button"
              variant="link"
              size="sm"
              disabled={busy || dirty}
              onClick={() => outcome.batchID && void onUndo(outcome.batchID)}
            >
              {t("assignPartsUndo")}
            </Button>
          )}
        </div>
      )}
      <ErrorLine message={error} />
    </div>
  );
}

import { useState } from "react";
import { EmptyLine, ErrorLine } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { removeMediaRelation, setMediaRelation } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useReportUnsaved } from "@/lib/unsavedEdits";
import {
  CONTAINS_BOOK,
  normaliseSequence,
  SERIES_KIND,
  type SeriesLink,
} from "./audiobookRelations";
import { type EntityChoice, KindEntityPicker } from "./KindEntityPicker";

export interface AudiobookSeriesFormProps {
  mediaID: string;
  libraryID: string;
  links: SeriesLink[];
  onSaved: () => void;
  onDirtyChange?: (dirty: boolean) => void;
}

function sequenceAttributes(sequence: string): Record<string, string> | undefined {
  return sequence ? { sequence } : undefined;
}

/** Series membership for one book: the series it sits in and its number there. */
export function AudiobookSeriesForm({
  mediaID,
  libraryID,
  links,
  onSaved,
  onDirtyChange,
}: AudiobookSeriesFormProps) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [choice, setChoice] = useState<EntityChoice | null>(null);
  const [sequence, setSequence] = useState("");
  const [edits, setEdits] = useState<Record<string, string>>({});
  const parsedNew = normaliseSequence(sequence);
  const renumbered = links.some(
    (link) => (edits[link.entityID] ?? link.sequence) !== link.sequence,
  );
  useReportUnsaved(choice !== null || sequence !== "" || renumbered, onDirtyChange);

  const run = async (write: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    setSaved(false);
    try {
      await write();
      setSaved(true);
      onSaved();
      return true;
    } catch {
      setError(t("assignBookSaveFailed"));
      return false;
    } finally {
      setBusy(false);
    }
  };

  const dropEdit = (entityID: string) => setEdits(({ [entityID]: _, ...rest }) => rest);

  const onAdd = async () => {
    if (!choice || !parsedNew) return;
    const target =
      "entityID" in choice
        ? { entityID: choice.entityID }
        : { newEntity: { kind: SERIES_KIND, name: choice.newName } };
    const ok = await run(() =>
      setMediaRelation({
        mediaID,
        relation: CONTAINS_BOOK,
        ...target,
        attributes: sequenceAttributes(parsedNew.sequence),
        sortOrder: parsedNew.sortOrder,
      }),
    );
    if (ok) {
      setChoice(null);
      setSequence("");
    }
  };

  const onSaveNumber = async (link: SeriesLink, raw: string) => {
    const parsed = normaliseSequence(raw);
    if (!parsed) return;
    const ok = await run(() =>
      setMediaRelation({
        mediaID,
        relation: CONTAINS_BOOK,
        entityID: link.entityID,
        attributes: sequenceAttributes(parsed.sequence),
        sortOrder: parsed.sortOrder,
      }),
    );
    if (ok) dropEdit(link.entityID);
  };

  const onRemove = async (link: SeriesLink) => {
    const ok = await run(() =>
      removeMediaRelation({ mediaID, relation: CONTAINS_BOOK, entityID: link.entityID }),
    );
    if (ok) dropEdit(link.entityID);
  };

  return (
    <div className="space-y-5">
      {links.length === 0 ? (
        <EmptyLine message={t("assignBookSeriesNone")} />
      ) : (
        <ul className="space-y-3" aria-label={t("assignBookSeriesLabel")}>
          {links.map((link) => {
            const draft = edits[link.entityID] ?? link.sequence;
            const parsed = normaliseSequence(draft);
            const inputID = `assign-series-seq-${link.entityID}`;
            return (
              <li key={link.entityID} className="flex flex-wrap items-end gap-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium">{link.title}</p>
                  <p className="text-sm text-[var(--text-secondary)]">
                    {link.sequence
                      ? t("assignBookSeriesPosition", { sequence: link.sequence })
                      : t("assignBookSeriesUnnumbered")}
                  </p>
                </div>
                <div className="w-28 space-y-1">
                  <Label htmlFor={inputID} className="sr-only">
                    {t("assignBookSequenceLabel")}
                  </Label>
                  <Input
                    id={inputID}
                    inputMode="decimal"
                    value={draft}
                    disabled={busy}
                    aria-invalid={parsed ? undefined : true}
                    onChange={(event) =>
                      setEdits((prev) => ({ ...prev, [link.entityID]: event.target.value }))
                    }
                  />
                </div>
                {draft !== link.sequence && (
                  <Button
                    type="button"
                    variant="outline"
                    disabled={busy || !parsed}
                    onClick={() => void onSaveNumber(link, draft)}
                  >
                    {t("assignBookSeriesSaveNumber")}
                  </Button>
                )}
                <Button
                  type="button"
                  variant="danger"
                  disabled={busy}
                  onClick={() => void onRemove(link)}
                >
                  {t("assignBookSeriesRemove", { series: link.title })}
                </Button>
              </li>
            );
          })}
        </ul>
      )}
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          void onAdd();
        }}
      >
        <div className="space-y-1">
          <Label htmlFor="assign-series-pick">{t("assignBookSeriesLabel")}</Label>
          <KindEntityPicker
            id="assign-series-pick"
            kind={SERIES_KIND}
            libraryID={libraryID}
            value={choice}
            onChange={setChoice}
            disabled={busy}
          />
        </div>
        <div className="w-36 space-y-1">
          <Label htmlFor="assign-series-seq">{t("assignBookSequenceLabel")}</Label>
          <Input
            id="assign-series-seq"
            inputMode="decimal"
            value={sequence}
            disabled={busy}
            aria-invalid={parsedNew ? undefined : true}
            aria-describedby="assign-series-seq-hint"
            onChange={(event) => setSequence(event.target.value)}
          />
        </div>
        <Button type="submit" disabled={busy || !choice || !parsedNew}>
          {t("assignBookSeriesAdd")}
        </Button>
        <p id="assign-series-seq-hint" className="basis-full text-sm text-[var(--text-secondary)]">
          {parsedNew ? t("assignBookSequenceHint") : t("assignBookSequenceInvalid")}
        </p>
      </form>
      {saved && (
        <p role="status" className="text-sm text-[var(--text-secondary)]">
          {t("assignBookSaved")}
        </p>
      )}
      <ErrorLine message={error} />
    </div>
  );
}

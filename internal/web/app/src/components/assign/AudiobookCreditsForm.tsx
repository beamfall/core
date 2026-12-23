import { X } from "lucide-react";
import { useState } from "react";
import { EmptyLine, ErrorLine } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
import { removeMediaRelation, setMediaRelation } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useReportUnsaved } from "@/lib/unsavedEdits";
import {
  CREDIT_ROLES,
  CREDITED_ON,
  type CreditRole,
  joinRoles,
  PERSON_KIND,
  type PersonCredit,
} from "./audiobookRelations";
import { type EntityChoice, KindEntityPicker } from "./KindEntityPicker";

const ROLE_KEYS = {
  author: "assignBookRoleAuthor",
  narrator: "assignBookRoleNarrator",
  translator: "assignBookRoleTranslator",
} as const;

export interface AudiobookCreditsFormProps {
  mediaID: string;
  libraryID: string;
  credits: PersonCredit[];
  onSaved: () => void;
  onDirtyChange?: (dirty: boolean) => void;
}

/** Author, narrator and translator credits for one book. */
export function AudiobookCreditsForm({
  mediaID,
  libraryID,
  credits,
  onSaved,
  onDirtyChange,
}: AudiobookCreditsFormProps) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [choice, setChoice] = useState<EntityChoice | null>(null);
  const [role, setRole] = useState<CreditRole>("author");
  useReportUnsaved(choice !== null, onDirtyChange);
  const roleLabel = (value: string) =>
    value in ROLE_KEYS ? t(ROLE_KEYS[value as CreditRole]) : value;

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

  const onAdd = async () => {
    if (!choice) return;
    const existing =
      "entityID" in choice ? credits.find((c) => c.entityID === choice.entityID) : undefined;
    const roles = joinRoles([...(existing?.roles ?? []), role]);
    const target =
      "entityID" in choice
        ? { entityID: choice.entityID }
        : { newEntity: { kind: PERSON_KIND, name: choice.newName } };
    const ok = await run(() =>
      setMediaRelation({ mediaID, relation: CREDITED_ON, ...target, attributes: { role: roles } }),
    );
    if (ok) setChoice(null);
  };

  const onRemoveRole = (credit: PersonCredit, removed: string) => {
    const remaining = credit.roles.filter((r) => r !== removed);
    return run(() =>
      remaining.length === 0
        ? removeMediaRelation({ mediaID, relation: CREDITED_ON, entityID: credit.entityID })
        : setMediaRelation({
            mediaID,
            relation: CREDITED_ON,
            entityID: credit.entityID,
            attributes: { role: joinRoles(remaining) },
          }),
    );
  };

  return (
    <div className="space-y-5">
      {credits.length === 0 ? (
        <EmptyLine message={t("assignBookCreditsNone")} />
      ) : (
        <ul className="space-y-2" aria-label={t("assignBookTabCredits")}>
          {credits.map((credit) => (
            <li key={credit.entityID} className="flex flex-wrap items-center gap-2">
              <span className="min-w-0 flex-1 truncate font-medium">{credit.title}</span>
              {(credit.roles.length ? credit.roles : [""]).map((r) => (
                <span
                  key={r || "none"}
                  className="inline-flex items-center gap-1 rounded-full border border-[var(--border-hairline)] py-0.5 pr-1 pl-3 text-sm text-[var(--text-secondary)]"
                >
                  {roleLabel(r)}
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    disabled={busy}
                    aria-label={t("assignBookCreditRemove", {
                      name: credit.title,
                      role: roleLabel(r),
                    })}
                    onClick={() => void onRemoveRole(credit, r)}
                  >
                    <X aria-hidden />
                  </Button>
                </span>
              ))}
            </li>
          ))}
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
          <Label htmlFor="assign-credit-person">{t("assignBookPersonLabel")}</Label>
          <KindEntityPicker
            id="assign-credit-person"
            kind={PERSON_KIND}
            libraryID={libraryID}
            value={choice}
            onChange={setChoice}
            disabled={busy}
          />
        </div>
        <div className="w-40 space-y-1">
          <Label htmlFor="assign-credit-role">{t("assignBookRoleLabel")}</Label>
          <NativeSelect
            id="assign-credit-role"
            value={role}
            disabled={busy}
            onValueChange={(value) => setRole(value as CreditRole)}
          >
            {CREDIT_ROLES.map((value) => (
              <option key={value} value={value}>
                {roleLabel(value)}
              </option>
            ))}
          </NativeSelect>
        </div>
        <Button type="submit" disabled={busy || !choice}>
          {t("assignBookCreditAdd")}
        </Button>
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

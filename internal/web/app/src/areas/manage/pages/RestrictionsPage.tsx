import { useEffect, useState } from "react";
import { Link } from "react-router";
import { PinEntryForm } from "@/components/beamfall/PinEntryForm";
import { PinSetupForm } from "@/components/beamfall/PinSetupForm";
import { ErrorLine, ManageSection, StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { createCarriedError } from "@/lib/carriedError";
import { setRevealPin } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { revealErrorKey } from "@/lib/revealError";
import { useSession } from "@/lib/session";

// Unlocking and locking reload the session, which unmounts this page while the
// request runs, so a refusal is carried to the instance that remounts.
const restrictionsFailure = createCarriedError();

// Restrictions (ADR-0004 Reveal contract, ported from index.html
// restrictions-view): the PIN reveals restricted content for this session.
// Reveal/Relock state is visible STATE, never a hidden mode — the Revealed chip
// renders it. The PIN goes into the mutation and nowhere else; the field clears
// as soon as it is read. Error copy stays calm and fixed and never exposes
// security internals.
//
// Setting up (CORE-2463): with no PIN set the page explains the two steps and
// offers Set PIN instead of an unlock field; once unlocked it offers Change
// PIN. Which Libraries are restricted is chosen in Console › Libraries.
export function RestrictionsPage() {
  const t = useT();
  const { session, revealed, reveal, relock, refreshSession } = useSession();
  // A server that predates revealPinSet (CORE-2462) leaves it absent: assume a
  // PIN is set so the page keeps its unlock field.
  const pinSet = session?.revealPinSet !== false;
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [changing, setChanging] = useState(false);
  const [saved, setSaved] = useState(false);

  const failure = restrictionsFailure.usePending();

  useEffect(() => {
    if (!failure) return;
    restrictionsFailure.carry(null);
    setError(t(failure));
  }, [failure, t]);

  const onReveal = async (value: string) => {
    setError("");
    setSaved(false);
    setBusy(true);
    try {
      if (!(await reveal(value))) restrictionsFailure.carry("pinIncorrect");
    } catch (err) {
      restrictionsFailure.carry(revealErrorKey(err));
    } finally {
      setBusy(false);
    }
  };

  const onRelock = async () => {
    setBusy(true);
    setError("");
    setSaved(false);
    try {
      await relock();
    } catch {
      restrictionsFailure.carry("relockFailed");
    } finally {
      setBusy(false);
    }
  };

  const onPinSaved = async () => {
    setChanging(false);
    setSaved(true);
    // In place, not refresh(): a full reload unmounts this page and loses the
    // confirmation. A failed re-read keeps the page as it is.
    await refreshSession().catch(() => {});
  };

  const librariesLink = (
    <p className="mt-3 text-sm">
      <Link to="/console/libraries" className="underline underline-offset-2">
        {t("restrictionsLibrariesLink")}
      </Link>
    </p>
  );

  return (
    <ManageSection
      actions={revealed ? <StatusBadge state="revealed">{t("revealed")}</StatusBadge> : undefined}
    >
      {!pinSet ? (
        <div data-setting="manage.restrictions.pin">
          <p className="m-0 text-sm text-muted-foreground">{t("restrictionsSetupLead")}</p>
          <ol className="my-2 list-decimal space-y-1 ps-5 text-sm text-muted-foreground">
            <li>{t("restrictionsSetupStepPin")}</li>
            <li>{t("restrictionsSetupStepLibrary")}</li>
          </ol>
          <RevealPinForm submitLabel={t("restrictionsSetPin")} onSaved={onPinSaved} />
        </div>
      ) : revealed ? (
        <div className="space-y-3" data-setting="manage.restrictions.pin">
          <div className="flex flex-wrap gap-3">
            <Button type="button" variant="outline" onClick={onRelock} disabled={busy}>
              {t("relock")}
            </Button>
            {!changing && (
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setSaved(false);
                  setChanging(true);
                }}
              >
                {t("restrictionsChangePin")}
              </Button>
            )}
          </div>
          {changing && (
            <RevealPinForm
              submitLabel={t("restrictionsChangePin")}
              onSaved={onPinSaved}
              onCancel={() => setChanging(false)}
            />
          )}
          {librariesLink}
        </div>
      ) : (
        <div data-setting="manage.restrictions.pin">
          <PinEntryForm
            submitLabel={t("reveal")}
            busy={busy}
            error={error}
            onSubmitPin={onReveal}
          />
        </div>
      )}
      {saved && (
        <p role="status" className="mt-2 text-sm">
          {t("restrictionsPinSaved")}
        </p>
      )}
      {(revealed || !pinSet) && <ErrorLine message={error} />}
    </ManageSection>
  );
}

function RevealPinForm({
  submitLabel,
  onSaved,
  onCancel,
}: {
  submitLabel: string;
  onSaved: () => Promise<void>;
  onCancel?: () => void;
}) {
  const t = useT();
  return (
    <PinSetupForm
      submitLabel={submitLabel}
      onSave={(pin) => setRevealPin(pin)}
      onSaved={onSaved}
      onCancel={onCancel}
      focusOnOpen={onCancel !== undefined}
      saveError={(error) =>
        error instanceof Error && error.message.includes("no reveal path")
          ? t("restrictionsPinNoRevealPath")
          : t("restrictionsPinNotSaved")
      }
    />
  );
}

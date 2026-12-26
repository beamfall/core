import { useEffect, useState } from "react";
import { Link } from "react-router";
import { PinEntryForm } from "@/components/beamfall/PinEntryForm";
import { PinSetupForm } from "@/components/beamfall/PinSetupForm";
import { ErrorLine, StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { createCarriedError } from "@/lib/carriedError";
import { setRevealPin } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { revealErrorKey } from "@/lib/revealError";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";

// Unlocking and locking reload the session, which unmounts this page while the
// request runs, so a refusal is carried to the instance that remounts.
const restrictionsFailure = createCarriedError();

// Restrictions (ADR-0004 Reveal contract): the PIN reveals restricted content for
// this session. Reveal/Relock state is visible STATE, never a hidden mode — the
// Revealed chip renders it. The PIN goes into the mutation and nowhere else; the
// field clears as soon as it is read. Error copy stays calm and fixed and never
// exposes security internals.
//
// Setting up (CORE-2463): with no PIN set it explains the two steps and offers
// Set PIN instead of an unlock field; once unlocked it offers Change PIN. Which
// Libraries are restricted is chosen in Library setup, so only a host whose reader
// can open that page passes `librariesLink` (CORE-5036).
export function RestrictionsPin({
  setting,
  librariesLink = false,
}: {
  /** The host page's `data-setting` anchor, for settings search. */
  setting: string;
  librariesLink?: boolean;
}) {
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

  return (
    <>
      {revealed && (
        <div className="mb-3">
          <StatusBadge state="revealed">{t("revealed")}</StatusBadge>
        </div>
      )}
      {!pinSet ? (
        <div data-setting={setting}>
          <p className="m-0 text-sm text-muted-foreground">{t("restrictionsSetupLead")}</p>
          <ol className="my-2 list-decimal space-y-1 ps-5 text-sm text-muted-foreground">
            <li>{t("restrictionsSetupStepPin")}</li>
            <li>{t("restrictionsSetupStepLibrary")}</li>
          </ol>
          <RevealPinForm submitLabel={t("restrictionsSetPin")} onSaved={onPinSaved} />
        </div>
      ) : revealed ? (
        <div className="space-y-3" data-setting={setting}>
          <div className="flex flex-wrap gap-3">
            <Button type="button" variant="outline" onClick={onRelock} disabled={busy}>
              {t("relock")}
            </Button>
            {!changing && (
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setError("");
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
          {librariesLink && (
            <p className="mt-3 text-sm">
              <Link to="/console/libraries" className="underline underline-offset-2">
                {t("restrictionsLibrariesLink")}
              </Link>
            </p>
          )}
        </div>
      ) : (
        <div data-setting={setting}>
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
    </>
  );
}

/** The host's one-line lead, which follows the PIN's state. */
export function useRestrictionsLead(): StringKey {
  const { session, revealed } = useSession();
  if (session?.revealPinSet === false) return "restrictionsSetupSubtitle";
  return revealed ? "restrictionsUnlockedSubtitle" : "restrictionsLead";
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
      saveError={(error) => {
        const reason = error instanceof Error ? error.message : "";
        if (reason.includes("no reveal path")) return t("restrictionsPinNoRevealPath");
        if (reason.includes("admin session required")) return t("restrictionsPinNeedsAdmin");
        return t("restrictionsPinNotSaved");
      }}
    />
  );
}

import { Lock, LockOpen } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useId, useState } from "react";
import { ErrorLine, StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  type EncryptedLibraryStatus,
  enrollLibraryPin,
  fetchEncryptedLibraryStatus,
  removeLibraryPin,
  sealEncryptedLibrary,
  unlockLibraryWithPin,
  unsealEncryptedLibrary,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";

type T = ReturnType<typeof useT>;

const PIN_PATTERN = /^\d{6,12}$/;

// PIN fields are numeric and opt out of password-manager save and autofill.
const PIN_INPUT_PROPS = {
  type: "password",
  inputMode: "numeric",
  autoComplete: "off",
  maxLength: 12,
  "data-1p-ignore": "",
  "data-lpignore": "true",
} as const;

/** Maps the server's PIN and unseal refusals to a localized line (CORE-3837). */
export function lockErrorMessage(t: T, error: unknown): string {
  const message = error instanceof Error ? error.message : String(error);
  const wrong = /incorrect PIN; (\d+) attempts remaining/.exec(message);
  if (wrong) return t("libraryLockPinWrong", { count: Number(wrong[1]) });
  if (message.includes("the PIN was removed")) return t("libraryLockPinRemoved");
  if (message.includes("PIN unlock throttled")) return t("libraryLockPinThrottled");
  if (message.includes("unlock with the passphrase once"))
    return t("libraryLockPinNeedsPassphrase");
  if (message.includes("incorrect passphrase")) return t("libraryLockWrongPassphrase");
  if (message.includes("a PIN needs a passphrase-mode library"))
    return t("libraryLockPinNeedsPassphraseMode");
  if (message.includes("pin must be")) return t("libraryLockPinInvalid");
  return message;
}

// The encrypted-library lock for one Library card in Console → Libraries.
// Renders nothing for a library that is not encrypted. Locked: one unlock
// form, PIN first when the server can take it (the PIN arm lives in server
// memory, so after a restart the passphrase is needed once). Unlocked: lock
// now, and set, change or remove the PIN.
export function LibraryLock({ libraryID }: { libraryID: string }) {
  const t = useT();
  const [status, setStatus] = useState<EncryptedLibraryStatus | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(
    async (signal?: AbortSignal) => {
      try {
        setStatus(await fetchEncryptedLibraryStatus(libraryID, signal));
      } catch {
        // A server without encrypted-library support, or a library outside
        // this session's scope: there is nothing to show.
        if (!signal?.aborted) setStatus(null);
      }
    },
    [libraryID],
  );

  useEffect(() => {
    const controller = new AbortController();
    void refresh(controller.signal);
    return () => controller.abort();
  }, [refresh]);

  const run = async (action: () => Promise<EncryptedLibraryStatus>) => {
    setBusy(true);
    setError("");
    try {
      setStatus(await action());
      return true;
    } catch (err) {
      setError(lockErrorMessage(t, err));
      await refresh();
      return false;
    } finally {
      setBusy(false);
    }
  };

  if (!status?.provisioned) return null;

  return (
    <section aria-labelledby={`lock-heading-${libraryID}`} className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <h4 id={`lock-heading-${libraryID}`} className="m-0 text-sm font-semibold text-foreground">
          {t("libraryLockTitle")}
        </h4>
        <StatusChip tone={status.sealed ? "amber" : "green"}>
          {status.sealed ? t("libraryLockLocked") : t("libraryLockUnlocked")}
        </StatusChip>
      </div>
      <p className="m-0 text-xs text-muted-foreground">
        {status.sealed ? t("libraryLockLockedBody") : t("libraryLockUnlockedBody")}
      </p>
      {status.sealed ? (
        <UnlockForm
          libraryID={libraryID}
          status={status}
          busy={busy}
          onUnlock={(kind, secret) =>
            run(() =>
              kind === "pin"
                ? unlockLibraryWithPin(libraryID, secret)
                : unsealEncryptedLibrary(libraryID, secret),
            )
          }
        />
      ) : (
        <PinSettings
          libraryID={libraryID}
          status={status}
          busy={busy}
          onEnroll={(pin, passphrase) => run(() => enrollLibraryPin(libraryID, pin, passphrase))}
          onRemove={() => run(() => removeLibraryPin(libraryID))}
          onLock={() => run(() => sealEncryptedLibrary(libraryID))}
        />
      )}
      <ErrorLine message={error} />
    </section>
  );
}

function UnlockForm({
  libraryID,
  status,
  busy,
  onUnlock,
}: {
  libraryID: string;
  status: EncryptedLibraryStatus;
  busy: boolean;
  onUnlock: (kind: "pin" | "passphrase", secret: string) => Promise<boolean>;
}) {
  const t = useT();
  const canUsePin = Boolean(status.pinArmed);
  const [usePin, setUsePin] = useState(canUsePin);
  const [secret, setSecret] = useState("");
  const inputID = `unlock-${libraryID}`;

  // A lockout or a restart disarms the PIN: fall back to the passphrase.
  useEffect(() => {
    if (!canUsePin) setUsePin(false);
  }, [canUsePin]);
  const pinMode = usePin && canUsePin;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!secret) return;
    await onUnlock(pinMode ? "pin" : "passphrase", secret);
    setSecret("");
  };

  return (
    <form onSubmit={submit} className="space-y-2">
      {status.pinEnrolled && !canUsePin && (
        <p className="m-0 text-xs text-muted-foreground">{t("libraryLockPinNeedsPassphrase")}</p>
      )}
      <div className="flex items-end gap-2">
        <div className="flex-1 space-y-1.5">
          <Label htmlFor={inputID}>
            {pinMode ? t("libraryLockPinLabel") : t("libraryLockPassphraseLabel")}
          </Label>
          <Input
            id={inputID}
            {...(pinMode ? PIN_INPUT_PROPS : { type: "password", autoComplete: "off" })}
            value={secret}
            onChange={(event) => setSecret(event.target.value)}
          />
        </div>
        <Button type="submit" size="sm" disabled={!secret || busy}>
          <LockOpen className="console-nav-icon" aria-hidden />
          {t("libraryLockUnlock")}
        </Button>
      </div>
      {canUsePin && (
        <Button
          type="button"
          variant="link"
          size="sm"
          className="h-auto px-0 text-xs"
          onClick={() => {
            setUsePin(!pinMode);
            setSecret("");
          }}
        >
          {pinMode ? t("libraryLockUsePassphrase") : t("libraryLockUsePin")}
        </Button>
      )}
    </form>
  );
}

function PinSettings({
  libraryID,
  status,
  busy,
  onEnroll,
  onRemove,
  onLock,
}: {
  libraryID: string;
  status: EncryptedLibraryStatus;
  busy: boolean;
  onEnroll: (pin: string, passphrase: string) => Promise<boolean>;
  onRemove: () => Promise<boolean>;
  onLock: () => Promise<boolean>;
}) {
  const t = useT();
  const helpID = useId();
  const [editing, setEditing] = useState(false);
  const [pin, setPin] = useState("");
  const [confirm, setConfirm] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [problem, setProblem] = useState("");
  const [saved, setSaved] = useState(false);

  const close = () => {
    setEditing(false);
    setPin("");
    setConfirm("");
    setPassphrase("");
    setProblem("");
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!PIN_PATTERN.test(pin)) return setProblem(t("libraryLockPinInvalid"));
    if (pin !== confirm) return setProblem(t("libraryLockPinMismatch"));
    setProblem("");
    if (await onEnroll(pin, passphrase)) {
      close();
      setSaved(true);
    }
  };

  if (editing) {
    return (
      <form onSubmit={save} className="space-y-2">
        <div className="grid gap-2 sm:grid-cols-2">
          <div className="space-y-1.5">
            <Label htmlFor={`pin-${libraryID}`}>{t("libraryLockPinLabel")}</Label>
            <Input
              id={`pin-${libraryID}`}
              {...PIN_INPUT_PROPS}
              aria-describedby={helpID}
              value={pin}
              onChange={(event) => setPin(event.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor={`pin-confirm-${libraryID}`}>{t("libraryLockPinConfirmLabel")}</Label>
            <Input
              id={`pin-confirm-${libraryID}`}
              {...PIN_INPUT_PROPS}
              value={confirm}
              onChange={(event) => setConfirm(event.target.value)}
            />
          </div>
        </div>
        <p id={helpID} className="m-0 text-xs text-muted-foreground">
          {t("libraryLockPinHelp")}
        </p>
        <div className="space-y-1.5">
          <Label htmlFor={`pin-passphrase-${libraryID}`}>
            {t("libraryLockCurrentPassphraseLabel")}
          </Label>
          <Input
            id={`pin-passphrase-${libraryID}`}
            type="password"
            autoComplete="current-password"
            value={passphrase}
            onChange={(event) => setPassphrase(event.target.value)}
          />
        </div>
        <ErrorLine message={problem} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" size="sm" onClick={close}>
            {t("cancel")}
          </Button>
          <Button type="submit" size="sm" disabled={!pin || !confirm || !passphrase || busy}>
            {t("libraryLockSavePin")}
          </Button>
        </div>
      </form>
    );
  }

  return (
    <div className="flex flex-wrap items-center justify-end gap-2">
      {saved && (
        <p role="status" className="m-0 mr-auto text-xs text-muted-foreground">
          {t("libraryLockPinSaved")}
        </p>
      )}
      {status.pinEnrolled && (
        <ConfirmButton
          variant="ghost"
          size="sm"
          confirm="confirmRemoveLibraryPin"
          onConfirm={async () => {
            setSaved(false);
            await onRemove();
          }}
          label={t("libraryLockRemovePin")}
        />
      )}
      {status.unsealMode === "passphrase" && (
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => {
            setSaved(false);
            setEditing(true);
          }}
        >
          {status.pinEnrolled ? t("libraryLockChangePin") : t("libraryLockSetPin")}
        </Button>
      )}
      <Button type="button" size="sm" disabled={busy} onClick={() => void onLock()}>
        <Lock className="console-nav-icon" aria-hidden />
        {t("libraryLockLockNow")}
      </Button>
    </div>
  );
}

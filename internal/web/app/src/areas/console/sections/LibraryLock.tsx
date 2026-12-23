import { Lock, LockOpen } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { PinField } from "@/components/beamfall/PinField";
import { ErrorLine, StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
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
          error={error}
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
      {!status.sealed && <ErrorLine message={error} />}
    </section>
  );
}

function UnlockForm({
  libraryID,
  status,
  busy,
  error,
  onUnlock,
}: {
  libraryID: string;
  status: EncryptedLibraryStatus;
  busy: boolean;
  error: string;
  onUnlock: (kind: "pin" | "passphrase", secret: string) => Promise<boolean>;
}) {
  const t = useT();
  const canUsePin = Boolean(status.pinArmed);
  const [usePin, setUsePin] = useState(canUsePin);
  const [secret, setSecret] = useState("");
  const inputID = `unlock-${libraryID}`;
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (error && !busy) input.current?.focus();
  }, [error, busy]);

  // A lockout or a restart disarms the PIN: fall back to the passphrase.
  useEffect(() => {
    if (!canUsePin) setUsePin(false);
  }, [canUsePin]);
  const pinMode = usePin && canUsePin;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!secret || busy) return;
    await onUnlock(pinMode ? "pin" : "passphrase", secret);
    setSecret("");
  };

  return (
    <form onSubmit={submit} className="space-y-2">
      {status.pinEnrolled && !canUsePin && (
        <p className="m-0 text-xs text-muted-foreground">{t("libraryLockPinNeedsPassphrase")}</p>
      )}
      <PinField
        ref={input}
        id={inputID}
        label={pinMode ? t("libraryLockPinLabel") : t("libraryLockPassphraseLabel")}
        passphrase={!pinMode}
        {...(pinMode ? PIN_INPUT_PROPS : { autoComplete: "off" })}
        value={secret}
        onChange={(event) => setSecret(event.target.value)}
        error={error}
      />
      <Button type="submit" size="sm" disabled={!secret || busy}>
        <LockOpen className="console-nav-icon" aria-hidden />
        {t("libraryLockUnlock")}
      </Button>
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
  const [editing, setEditing] = useState(false);
  const [pin, setPin] = useState("");
  const [confirm, setConfirm] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [shown, setShown] = useState(false);
  const [refused, setRefused] = useState(false);
  const pinInput = useRef<HTMLInputElement>(null);
  const confirmInput = useRef<HTMLInputElement>(null);
  const invalid = refused && !PIN_PATTERN.test(pin);
  const mismatch =
    PIN_PATTERN.test(pin) && pin !== confirm && (refused || confirm.length >= pin.length);
  const [saved, setSaved] = useState(false);

  const close = () => {
    setEditing(false);
    setPin("");
    setConfirm("");
    setPassphrase("");
    setShown(false);
    setRefused(false);
  };

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!PIN_PATTERN.test(pin) || pin !== confirm) {
      setRefused(true);
      (PIN_PATTERN.test(pin) ? confirmInput : pinInput).current?.focus();
      return;
    }
    if (await onEnroll(pin, passphrase)) {
      close();
      setSaved(true);
    }
  };

  if (editing) {
    return (
      <form onSubmit={save} className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <PinField
            ref={pinInput}
            id={`pin-${libraryID}`}
            label={t("libraryLockPinLabel")}
            hint={t("libraryLockPinHelp")}
            {...PIN_INPUT_PROPS}
            value={pin}
            onChange={(event) => setPin(event.target.value)}
            shown={shown}
            onShownChange={setShown}
            error={invalid ? t("libraryLockPinInvalid") : ""}
            autoFocus
          />
          <PinField
            ref={confirmInput}
            id={`pin-confirm-${libraryID}`}
            label={t("libraryLockPinConfirmLabel")}
            {...PIN_INPUT_PROPS}
            value={confirm}
            onChange={(event) => setConfirm(event.target.value)}
            shown={shown}
            error={mismatch ? t("libraryLockPinMismatch") : ""}
          />
        </div>
        <PinField
          id={`pin-passphrase-${libraryID}`}
          label={t("libraryLockCurrentPassphraseLabel")}
          passphrase
          autoComplete="current-password"
          value={passphrase}
          onChange={(event) => setPassphrase(event.target.value)}
        />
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

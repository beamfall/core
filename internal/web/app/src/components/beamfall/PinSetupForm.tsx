import { type FormEvent, type RefObject, useEffect, useId, useRef, useState } from "react";
import { ErrorLine } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { useT } from "@/lib/i18n";
import { isValidEnrollmentPin } from "@/lib/pinPolicy";
import { PinField } from "./PinField";

const directions = [
  { key: "ArrowUp", label: "pinDirectionUp", digit: "2", symbol: "↑" },
  { key: "ArrowLeft", label: "pinDirectionLeft", digit: "4", symbol: "←" },
  { key: "ArrowRight", label: "pinDirectionRight", digit: "6", symbol: "→" },
  { key: "ArrowDown", label: "pinDirectionDown", digit: "8", symbol: "↓" },
] as const;

const minimumSteps = 6;
const minimumCharacters = 4;
type PinMode = "keypad" | "directions";

export function PinSetupForm({
  submitLabel,
  onSave,
  onSaved,
  onCancel,
  saveError,
  disabled = false,
  focusOnOpen = false,
}: {
  submitLabel: string;
  onSave: (pin: string) => Promise<unknown>;
  onSaved: () => void | Promise<void>;
  onCancel?: () => void;
  saveError?: (error: unknown) => string;
  disabled?: boolean;
  /** Set when a click opened this form, so typing can start straight away. */
  focusOnOpen?: boolean;
}) {
  const t = useT();
  const id = useId();
  const [mode, setMode] = useState<PinMode>("keypad");
  const [pin, setPin] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [shown, setShown] = useState(false);
  const [mismatchRefused, setMismatchRefused] = useState(false);
  const busy = saving || disabled;
  const usingDirections = mode === "directions";
  const firstDirection = useRef<HTMLButtonElement>(null);
  const confirmDirection = useRef<HTMLButtonElement>(null);
  const pinInput = useRef<HTMLInputElement>(null);
  const confirmInput = useRef<HTMLInputElement>(null);
  const value = pin.trim();
  const confirmation = confirm.trim();
  const validPin = isValidEnrollmentPin(value);
  const validConfirm = isValidEnrollmentPin(confirmation);
  // Someone still typing a first PIN is not wrong yet: report a weak one once
  // it is long enough to judge, or once they have moved on to confirming it.
  const invalidPin =
    !validPin &&
    (usingDirections
      ? value.length >= minimumSteps
      : value.length >= minimumCharacters || (value !== "" && confirmation !== ""));
  const invalidConfirm =
    !validConfirm &&
    (usingDirections
      ? confirmation.length >= minimumSteps
      : confirmation !== "" && confirmation.length >= value.length);
  const mismatch =
    validPin &&
    validConfirm &&
    value !== confirmation &&
    (mismatchRefused || confirmation.length >= value.length);
  const mismatchError = mismatch ? t("restrictionsPinMismatch") : "";
  const canSubmit =
    !busy &&
    validPin &&
    validConfirm &&
    (!usingDirections || (value.length >= minimumSteps && confirmation.length >= minimumSteps));
  const showTVWarning =
    !usingDirections &&
    validPin &&
    [...value].some((character) => !directions.some((entry) => entry.digit === character));
  const policyHelpID = `${id}-policy-help`;
  const directionsHelpID = `${id}-directions-help`;
  const tvWarningID = `${id}-tv-warning`;
  const mismatchID = `${id}-mismatch`;

  useEffect(() => {
    if (focusOnOpen) pinInput.current?.focus();
  }, [focusOnOpen]);

  useEffect(() => {
    if (usingDirections) firstDirection.current?.focus();
  }, [usingDirections]);

  // Saving disables the fields, which drops focus: a refused save takes it back.
  useEffect(() => {
    if (error && !busy) (usingDirections ? firstDirection : pinInput).current?.focus();
  }, [error, busy, usingDirections]);

  // A new confirmation is judged afresh, not as the one just refused.
  const editConfirm: typeof setConfirm = (next) => {
    setMismatchRefused(false);
    setConfirm(next);
  };

  function clear() {
    setPin("");
    setConfirm("");
    setShown(false);
    setMismatchRefused(false);
  }

  function changeMode(nextMode: PinMode) {
    if (mode === nextMode) return;
    setMode(nextMode);
    clear();
    setError("");
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!canSubmit) return;
    setError("");
    if (value !== confirmation) {
      setMismatchRefused(true);
      (usingDirections ? confirmDirection : confirmInput).current?.focus();
      return;
    }
    setSaving(true);
    try {
      await onSave(value);
    } catch (err) {
      setError(saveError?.(err) ?? t("restrictionsPinNotSaved"));
      setSaving(false);
      return;
    }
    clear();
    setSaving(false);
    await onSaved();
  }

  return (
    <form onSubmit={submit} className="space-y-3">
      <div className="space-y-1.5">
        <Segmented
          label={t("pinSetupMode")}
          value={mode}
          options={[
            { value: "keypad", label: t("pinSetupKeypad") },
            { value: "directions", label: t("pinSetupDirections") },
          ]}
          onChange={changeMode}
          disabled={busy}
        />
        <p className="m-0 text-xs text-muted-foreground">{t("pinSetupSwipePrivacy")}</p>
      </div>
      {usingDirections ? (
        <div className="flex flex-wrap items-start gap-4">
          <DirectionField
            label={t("restrictionsNewPin")}
            helpID={directionsHelpID}
            value={pin}
            setValue={setPin}
            disabled={busy}
            firstButtonRef={firstDirection}
          />
          <DirectionField
            label={t("restrictionsConfirmPin")}
            helpID={mismatch ? `${directionsHelpID} ${mismatchID}` : directionsHelpID}
            value={confirm}
            setValue={editConfirm}
            disabled={busy}
            firstButtonRef={confirmDirection}
          />
        </div>
      ) : (
        <div className="grid max-w-lg gap-3 sm:grid-cols-2">
          <PinField
            ref={pinInput}
            id={`${id}-pin`}
            label={t("restrictionsNewPin")}
            autoComplete="new-password"
            aria-invalid={invalidPin || undefined}
            aria-describedby={showTVWarning ? `${policyHelpID} ${tvWarningID}` : policyHelpID}
            value={pin}
            onChange={(event) => setPin(event.target.value)}
            disabled={busy}
            shown={shown}
            onShownChange={setShown}
          />
          <PinField
            ref={confirmInput}
            id={`${id}-confirm`}
            label={t("restrictionsConfirmPin")}
            autoComplete="new-password"
            aria-invalid={invalidConfirm || undefined}
            aria-describedby={policyHelpID}
            value={confirm}
            onChange={(event) => editConfirm(event.target.value)}
            disabled={busy}
            shown={shown}
            error={mismatchError}
          />
        </div>
      )}
      {usingDirections && mismatch && (
        <p id={mismatchID} role="alert" className="m-0 text-sm text-destructive">
          {mismatchError}
        </p>
      )}
      <div className="space-y-1">
        <p
          id={usingDirections ? directionsHelpID : policyHelpID}
          className={`m-0 text-sm ${invalidPin || invalidConfirm ? "text-destructive" : "text-muted-foreground"}`}
        >
          {t(usingDirections ? "pinSetupDirectionsHelp" : "pinSetupPolicyHelp")}
        </p>
        {!usingDirections && (
          <p id={tvWarningID} aria-live="polite" className="m-0 text-sm text-muted-foreground">
            {showTVWarning && t("pinSetupTVWarning")}
          </p>
        )}
      </div>
      <ErrorLine message={error} />
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={!canSubmit}>
          {submitLabel}
        </Button>
        {onCancel && (
          <Button type="button" variant="ghost" onClick={onCancel} disabled={busy}>
            {t("cancel")}
          </Button>
        )}
      </div>
    </form>
  );
}

function DirectionField({
  label,
  helpID,
  value,
  setValue,
  disabled,
  firstButtonRef,
}: {
  label: string;
  helpID: string;
  value: string;
  setValue: React.Dispatch<React.SetStateAction<string>>;
  disabled: boolean;
  firstButtonRef: RefObject<HTMLButtonElement | null>;
}) {
  const t = useT();
  const removeStep = () => {
    // Removing the last step disables the remove button, which may have focus.
    if (value.length === 1) firstButtonRef.current?.focus();
    setValue((pin) => pin.slice(0, -1));
  };
  return (
    <fieldset
      aria-describedby={helpID}
      disabled={disabled}
      className="min-w-0 max-w-full space-y-1"
      onKeyDown={(event) => {
        if (disabled || event.altKey || event.ctrlKey || event.metaKey) return;
        if (event.key === "Backspace") {
          event.preventDefault();
          removeStep();
          return;
        }
        const direction = directions.find((entry) => entry.key === event.key);
        if (!direction) return;
        event.preventDefault();
        if (!event.repeat) setValue((pin) => pin + direction.digit);
      }}
    >
      <legend className="text-sm font-medium">{label}</legend>
      <p className="min-h-9 break-all rounded-md border px-2 py-1 font-mono tracking-wider">
        {[...value]
          .map((digit) => directions.find((entry) => entry.digit === digit)?.symbol)
          .join("")}
      </p>
      <p aria-live="polite" className="sr-only">
        {value && t("pinSetupStepCount", { count: value.length })}
      </p>
      <div className="flex flex-wrap gap-1">
        {directions.map(({ key, label, digit, symbol }, index) => (
          <Button
            key={key}
            ref={index === 0 ? firstButtonRef : undefined}
            type="button"
            variant="outline"
            size="icon"
            aria-label={t(label)}
            onClick={() => setValue((pin) => pin + digit)}
          >
            {symbol}
          </Button>
        ))}
        <Button
          type="button"
          variant="ghost"
          size="icon"
          aria-label={t("pinSetupRemoveStep")}
          disabled={!value}
          onClick={removeStep}
        >
          ⌫
        </Button>
      </div>
    </fieldset>
  );
}

import { type FormEvent, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { DialogFooter } from "@/components/ui/dialog";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import { PinField } from "./PinField";

/**
 * Enter an existing PIN. The field is cleared as soon as it is read, and it
 * takes focus back when the PIN is refused so the next try needs no pointer.
 * Without `onCancel` it renders inline; with it, as the body of a dialog.
 */
export function PinEntryForm({
  submitLabel,
  busy = false,
  error = null,
  onSubmitPin,
  onCancel,
  className,
}: {
  submitLabel: string;
  busy?: boolean;
  error?: string | null;
  onSubmitPin: (pin: string) => void | Promise<void>;
  onCancel?: () => void;
  className?: string;
}) {
  const t = useT();
  const [pin, setPin] = useState("");
  const input = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (error && !busy) input.current?.focus();
  }, [error, busy]);

  function submit(event: FormEvent) {
    event.preventDefault();
    const entered = pin.trim();
    if (!entered || busy) return;
    setPin("");
    void onSubmitPin(entered);
  }

  const submitButton = (
    <Button type="submit" disabled={busy || !pin.trim()}>
      {submitLabel}
    </Button>
  );
  return (
    <form
      onSubmit={submit}
      className={cn(onCancel ? "space-y-4" : "max-w-xs space-y-3", className)}
      noValidate
    >
      <PinField
        ref={input}
        label={t("pin")}
        value={pin}
        onChange={(event) => setPin(event.target.value)}
        error={error}
        autoFocus={onCancel !== undefined}
      />
      {onCancel ? (
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onCancel}>
            {t("cancel")}
          </Button>
          {submitButton}
        </DialogFooter>
      ) : (
        submitButton
      )}
    </form>
  );
}

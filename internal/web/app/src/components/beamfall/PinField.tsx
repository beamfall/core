import { Eye, EyeOff } from "lucide-react";
import { type ComponentProps, type ReactNode, useState } from "react";
import { FormField } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";

/**
 * One PIN or passphrase entry: labelled, masked, with a Show control and an
 * announced error linked to the input. A second field that follows another
 * field's Show control passes `shown` and renders no control of its own.
 */
export function PinField({
  label,
  hint,
  error,
  shown,
  onShownChange,
  className,
  inputClassName,
  passphrase = false,
  "aria-describedby": describedBy,
  "aria-invalid": invalid,
  ...input
}: Omit<ComponentProps<typeof Input>, "type"> & {
  label: string;
  hint?: ReactNode;
  error?: string | null;
  shown?: boolean;
  onShownChange?: (shown: boolean) => void;
  inputClassName?: string;
  /** The secret is a passphrase, so the Show control must not call it a PIN. */
  passphrase?: boolean;
}) {
  const t = useT();
  const [ownShown, setOwnShown] = useState(false);
  const visible = shown ?? ownShown;
  const [showLabel, hideLabel] = passphrase
    ? (["setupPasswordShow", "setupPasswordHide"] as const)
    : (["pinShow", "pinHide"] as const);
  const setVisible = onShownChange ?? (shown === undefined ? setOwnShown : undefined);
  return (
    <FormField
      label={label}
      htmlFor={input.id}
      hint={hint}
      error={error || undefined}
      className={className}
    >
      {(control) => (
        <div className="relative">
          <Input
            autoComplete="off"
            {...input}
            id={control.id}
            type={visible ? "text" : "password"}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            aria-invalid={control["aria-invalid"] || invalid || undefined}
            aria-describedby={
              [describedBy, control["aria-describedby"]].filter(Boolean).join(" ") || undefined
            }
            className={cn(setVisible && "pr-10", inputClassName)}
          />
          {setVisible && (
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              className="absolute inset-y-0 right-1 my-auto text-muted-foreground"
              aria-pressed={visible}
              aria-label={t(visible ? hideLabel : showLabel)}
              disabled={input.disabled}
              onClick={() => setVisible(!visible)}
            >
              {visible ? <EyeOff aria-hidden /> : <Eye aria-hidden />}
            </Button>
          )}
        </div>
      )}
    </FormField>
  );
}

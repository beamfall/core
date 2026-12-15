import * as React from "react";

import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";
import { InlineAlert } from "./InlineAlert";

export interface FormFieldControlProps {
  id: string;
  "aria-describedby"?: string;
  "aria-invalid"?: boolean;
}

export interface FormFieldProps extends Omit<React.ComponentProps<"div">, "children"> {
  label: React.ReactNode;
  htmlFor?: string;
  hint?: React.ReactNode;
  error?: React.ReactNode;
  children: React.ReactNode | ((controlProps: FormFieldControlProps) => React.ReactNode);
}

/**
 * Standardized form field wrapper with label, optional hint, InlineAlert error,
 * and `htmlFor` wiring.
 */
export function FormField({
  label,
  htmlFor,
  hint,
  error,
  className,
  children,
  ...props
}: FormFieldProps) {
  const generatedID = React.useId();
  const childID =
    React.isValidElement(children) && typeof (children.props as { id?: unknown }).id === "string"
      ? (children.props as { id: string }).id
      : undefined;
  const fieldID = htmlFor ?? childID ?? generatedID;
  const hintID = hint ? `${fieldID}-hint` : undefined;
  const errorID = error ? `${fieldID}-error` : undefined;
  const describedBy = [hintID, errorID].filter(Boolean).join(" ") || undefined;

  let control: React.ReactNode;
  if (typeof children === "function") {
    control = children({
      id: fieldID,
      "aria-describedby": describedBy,
      "aria-invalid": error ? true : undefined,
    });
  } else if (React.isValidElement(children) && childID === undefined && htmlFor === undefined) {
    control = React.cloneElement(children as React.ReactElement<Record<string, unknown>>, {
      id: fieldID,
      ...(describedBy ? { "aria-describedby": describedBy } : {}),
      ...(error ? { "aria-invalid": true } : {}),
    });
  } else {
    control = children;
  }

  return (
    <div data-slot="form-field" className={cn("flex flex-col gap-1.5", className)} {...props}>
      <Label htmlFor={fieldID}>{label}</Label>
      {control}
      {hint && (
        <p id={hintID} className="m-0 text-xs text-[var(--text-muted)]">
          {hint}
        </p>
      )}
      {error && (
        <InlineAlert id={errorID} tone="danger">
          {error}
        </InlineAlert>
      )}
    </div>
  );
}

import { AlertCircle, AlertTriangle, CheckCircle2, Info } from "lucide-react";
import type * as React from "react";

import { cn } from "@/lib/utils";

export type InlineAlertTone = "danger" | "warning" | "info" | "success";

const TONE_CLASSES: Record<InlineAlertTone, string> = {
  danger: "border-[var(--state-danger)]/35 bg-[var(--state-danger)]/10 text-[var(--state-danger)]",
  warning:
    "border-[var(--state-warning)]/35 bg-[var(--state-warning)]/10 text-[var(--state-warning)]",
  info: "border-[var(--state-remote)]/35 bg-[var(--state-remote)]/10 text-[var(--state-remote)]",
  success: "border-[var(--state-direct)]/35 bg-[var(--state-direct)]/10 text-[var(--state-direct)]",
};

const TONE_ICONS: Record<InlineAlertTone, typeof Info> = {
  danger: AlertCircle,
  warning: AlertTriangle,
  info: Info,
  success: CheckCircle2,
};

export interface InlineAlertProps extends Omit<React.ComponentProps<"div">, "role"> {
  tone?: InlineAlertTone;
  icon?: React.ReactNode | false;
}

/**
 * Unified inline status/error message primitive using semantic theme tokens.
 * Uses `role="alert"` for danger/warning and `role="status"` for info/success.
 */
export function InlineAlert({
  tone = "info",
  icon,
  className,
  children,
  ...props
}: InlineAlertProps) {
  const Icon = TONE_ICONS[tone];
  const role = tone === "danger" || tone === "warning" ? "alert" : "status";
  const iconNode =
    icon === false || icon === null ? null : icon !== undefined ? (
      icon
    ) : (
      <Icon className="mt-0.5 size-4 shrink-0" aria-hidden />
    );

  return (
    <div
      data-slot="inline-alert"
      data-tone={tone}
      role={role}
      className={cn(
        "flex items-start gap-2 rounded-[var(--radius-field)] border px-3 py-2.5 text-sm",
        TONE_CLASSES[tone],
        className,
      )}
      {...props}
    >
      {iconNode}
      <div className="min-w-0 flex-1">{children}</div>
    </div>
  );
}

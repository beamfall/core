import { AlertCircle, FileQuestion, Inbox } from "lucide-react";
import type * as React from "react";

import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

export type StateViewKind = "empty" | "error" | "missing";

const DEFAULT_ICONS: Record<StateViewKind, typeof Inbox> = {
  empty: Inbox,
  error: AlertCircle,
  missing: FileQuestion,
};

export interface StateViewProps extends Omit<React.ComponentProps<"div">, "role" | "title"> {
  kind?: StateViewKind;
  icon?: React.ReactNode | false;
  title?: React.ReactNode;
  description?: React.ReactNode;
  onRetry?: () => void;
  retryLabel?: string;
  action?: React.ReactNode;
}

/**
 * Unified empty, error, and missing state display.
 * Uses `role="alert"` for error states and `role="status"` for empty/missing states.
 */
export function StateView({
  kind = "empty",
  icon,
  title,
  description,
  onRetry,
  retryLabel = "Try again",
  action,
  className,
  ...props
}: StateViewProps) {
  const DefaultIcon = DEFAULT_ICONS[kind];
  const role = kind === "error" ? "alert" : "status";
  const iconNode =
    icon === false || icon === null ? null : icon !== undefined ? (
      icon
    ) : (
      <DefaultIcon
        aria-hidden
        className={cn(
          "size-6",
          kind === "error" ? "text-[var(--state-danger)]" : "text-[var(--text-muted)]",
        )}
      />
    );

  return (
    <div
      data-slot="state-view"
      data-kind={kind}
      role={role}
      className={cn(
        "flex flex-col items-center justify-center gap-3 px-4 py-12 text-center",
        className,
      )}
      {...props}
    >
      {iconNode}
      {title && <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">{title}</h2>}
      {description && (
        <p className="m-0 max-w-md text-sm text-[var(--text-secondary)]">{description}</p>
      )}
      {(onRetry || action) && (
        <div className="mt-1 flex flex-wrap items-center justify-center gap-2">
          {onRetry && (
            <Button type="button" variant="outline" size="sm" onClick={onRetry}>
              {retryLabel}
            </Button>
          )}
          {action}
        </div>
      )}
    </div>
  );
}

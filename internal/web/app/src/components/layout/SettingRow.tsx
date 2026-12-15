import type * as React from "react";

import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

export interface SettingRowProps extends Omit<React.ComponentProps<"div">, "title"> {
  title: React.ReactNode;
  description?: React.ReactNode;
  control: React.ReactNode;
  htmlFor?: string;
}

/**
 * Standardized preference/setting row with title, optional description,
 * and right-aligned control slot.
 */
export function SettingRow({
  title,
  description,
  control,
  htmlFor,
  className,
  ...props
}: SettingRowProps) {
  return (
    <div
      data-slot="setting-row"
      className={cn(
        "flex flex-col gap-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-[18px] py-3.5 sm:flex-row sm:items-center sm:justify-between sm:gap-4",
        className,
      )}
      {...props}
    >
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        {htmlFor ? (
          <Label htmlFor={htmlFor} className="text-sm font-medium text-[var(--text-primary)]">
            {title}
          </Label>
        ) : (
          <div className="text-sm font-medium text-[var(--text-primary)]">{title}</div>
        )}
        {description && <p className="m-0 text-sm text-[var(--text-muted)]">{description}</p>}
      </div>
      <div
        data-slot="setting-row-control"
        className="flex shrink-0 items-center gap-2 self-start sm:self-center"
      >
        {control}
      </div>
    </div>
  );
}

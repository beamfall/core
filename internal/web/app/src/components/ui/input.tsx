import type * as React from "react";

import { cn } from "@/lib/utils";

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        "file:text-foreground placeholder:text-muted-foreground flex h-10 w-full min-w-0 rounded-md border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_4.5%,transparent)] px-3 py-1 text-base transition-[color,background-color,border-color] file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium hover:border-[color-mix(in_srgb,var(--text-primary)_18%,transparent)] hover:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)] contrast-more:border-[var(--border-control)] disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 md:text-sm",
        "focus-visible:border-ring focus-visible:bg-[color-mix(in_srgb,var(--text-primary)_6.5%,transparent)]",
        // An invalid field keeps its danger border while focused (CORE-4511).
        "aria-invalid:border-destructive aria-invalid:focus-visible:border-destructive",
        className,
      )}
      {...props}
    />
  );
}

export { Input };

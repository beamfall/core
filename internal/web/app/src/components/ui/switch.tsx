import * as SwitchPrimitive from "@radix-ui/react-switch";
import type * as React from "react";

import { cn } from "@/lib/utils";

function Switch({ className, ...props }: React.ComponentProps<typeof SwitchPrimitive.Root>) {
  return (
    <SwitchPrimitive.Root
      data-slot="switch"
      className={cn(
        "peer relative after:absolute after:-inset-1.5 after:content-[''] data-[state=checked]:bg-primary data-[state=unchecked]:bg-[color-mix(in_srgb,var(--text-primary)_14%,transparent)] data-[state=unchecked]:border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] contrast-more:data-[state=unchecked]:bg-[var(--border-control)] contrast-more:border-[var(--border-control)] inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    >
      <SwitchPrimitive.Thumb
        data-slot="switch-thumb"
        className={cn(
          "pointer-events-none block size-4 rounded-full ring-0 transition-transform data-[state=checked]:translate-x-[17px] data-[state=checked]:bg-primary-foreground data-[state=unchecked]:translate-x-px data-[state=unchecked]:bg-[var(--text-primary)]",
        )}
      />
    </SwitchPrimitive.Root>
  );
}

export { Switch };

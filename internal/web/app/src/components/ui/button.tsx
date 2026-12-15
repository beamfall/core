import { Slot } from "@radix-ui/react-slot";
import { cva, type VariantProps } from "class-variance-authority";
import type * as React from "react";

import { cn } from "@/lib/utils";

// Focus is the one global ring (global.css `:focus-visible`: 2px focus-ring
// outline, 2px offset); primitives add no second box-shadow ring.
//
// `all 150ms, opacity 0s` — Tailwind's `transition-all` defaults, with opacity
// pinned to snap. `transition-all` tweened the `disabled:opacity-50` dim on BOTH
// edges, so a button that had just become enabled sat at a fractional opacity
// for the transition duration. axe skips genuinely disabled controls, but an
// enabled-yet-translucent button is scored on its composited colors:
// bg-destructive at ~0.5 over the Manage card reads #774441 on #131c23 (2.2:1)
// and failed the ADR-0100 color-contrast gate. Opacity now snaps, so a button is
// either disabled-and-skipped or fully opaque; every other property still eases.
const buttonVariants = cva(
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md text-sm font-medium [transition:all_150ms_cubic-bezier(0.4,0,0.2,1),opacity_0s] disabled:pointer-events-none disabled:opacity-50 [&_svg]:pointer-events-none [&_svg:not([class*='size-'])]:size-4 shrink-0 [&_svg]:shrink-0 aria-invalid:border-destructive",
  {
    variants: {
      variant: {
        default: "bg-primary-action text-primary-action-foreground hover:bg-primary-action/90",
        destructive: "bg-destructive text-destructive-foreground hover:bg-destructive/90",
        outline:
          "border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_3.5%,transparent)] text-foreground hover:border-[color-mix(in_srgb,var(--text-primary)_18%,transparent)] hover:bg-[color-mix(in_srgb,var(--text-primary)_7.5%,transparent)] contrast-more:border-[var(--border-control)]",
        // A destructive trigger that does not shout: repeated per-row actions
        // (Revoke, Remove) read as text in the danger hue. The confirm step
        // that actually destroys keeps the filled `destructive` variant.
        danger:
          "border border-[color-mix(in_srgb,var(--text-primary)_10%,transparent)] bg-[color-mix(in_srgb,var(--text-primary)_3%,transparent)] text-destructive hover:border-destructive/50 hover:bg-destructive/10 contrast-more:border-[var(--border-control)]",
        secondary: "bg-secondary text-secondary-foreground hover:bg-secondary/80",
        ghost: "hover:bg-accent hover:text-accent-foreground",
        link: "text-[var(--accent-fg)] underline-offset-4 hover:underline",
      },
      size: {
        // One control height across the app: buttons sit at the same 40px as
        // Input and SelectTrigger, so a field and its action align in a row.
        default: "h-10 px-4 has-[>svg]:px-3",
        sm: "h-8 gap-1.5 px-3 has-[>svg]:px-2.5",
        lg: "h-11 px-6 has-[>svg]:px-4",
        icon: "size-10",
        "icon-sm": "size-8",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

function Button({
  className,
  variant,
  size,
  asChild = false,
  ...props
}: React.ComponentProps<"button"> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean;
  }) {
  const Comp = asChild ? Slot : "button";

  return (
    <Comp
      data-slot="button"
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  );
}

export { Button, buttonVariants };

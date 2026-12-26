import { createContext, type ReactNode, useContext } from "react";
import { CollapsibleCard } from "@/components/beamfall/workbench";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";

/** The page title the Console draws above the sections, already translated. */
export const ConsolePageTitle = createContext<string | null>(null);

// The shared chrome for one Console screen: a heading, an optional lead, an
// optional right-aligned action cluster (e.g. a Refresh button), and the
// screen body. Keeps every section visually consistent (ADR-0007 §4) in the
// Workbench register without each one re-implementing the header. A
// secondary section can be `collapsible` (CORE-1123): it then renders as a
// CollapsibleCard, closed unless `defaultOpen`, so a long screen opens short.
export function Section({
  heading,
  lead,
  status,
  actions,
  collapsible = false,
  defaultOpen = false,
  children,
}: {
  heading: StringKey;
  lead?: StringKey;
  /** Already translated: what a collapsible section shows in place of its lead. */
  status?: string;
  actions?: ReactNode;
  collapsible?: boolean;
  defaultOpen?: boolean;
  children: ReactNode;
}) {
  const t = useT();
  // The page heading above already says it: keep the h2 for screen readers, and on
  // phones, where the page heading is not drawn.
  const repeatsPageTitle = useContext(ConsolePageTitle) === t(heading);
  if (collapsible) {
    return (
      <CollapsibleCard
        className="console-section"
        title={t(heading)}
        lead={status || (lead && t(lead))}
        actions={actions}
        defaultOpen={defaultOpen}
      >
        {children}
      </CollapsibleCard>
    );
  }
  return (
    <section className="console-section space-y-3">
      <div className="flex flex-wrap items-end justify-between gap-x-4 gap-y-2">
        <div className="min-w-0 space-y-1">
          <h2
            className={cn("text-[20px] font-semibold leading-7", repeatsPageTitle && "md:sr-only")}
          >
            {t(heading)}
          </h2>
          {lead && <p className="max-w-[68ch] text-sm text-muted-foreground">{t(lead)}</p>}
        </div>
        {/* Shrinkable and wrapping, so a narrow column wraps the buttons instead of
            pushing them off the right edge (CORE-4074). */}
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

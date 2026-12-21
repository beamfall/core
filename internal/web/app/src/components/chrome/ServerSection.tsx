import { ChevronDown, ChevronRight } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { getExpectedProfile } from "@/lib/api";

function read(key: string) {
  try {
    return localStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}

export function ServerSection({
  serverID,
  label,
  compact,
  editing,
  tools,
  children,
}: {
  serverID: string;
  label: string;
  compact: boolean;
  editing?: boolean;
  tools?: ReactNode;
  children: ReactNode;
}) {
  const id = useId();
  const key = "circles.fold." + JSON.stringify([getExpectedProfile(), serverID]);
  const [state, set] = useState(() => ({ key, folded: read(key) }));
  const folded = state.key === key ? state.folded : read(key);
  const expanded = compact || editing || !folded;
  const Icon = expanded ? ChevronDown : ChevronRight;
  function toggle() {
    set({ key, folded: expanded });
    try {
      if (expanded) localStorage.setItem(key, "1");
      else localStorage.removeItem(key);
    } catch {
      /* Keep the control usable when storage is blocked. */
    }
  }
  return (
    <>
      <div className="bf-side-heading-row">
        <h2 className="bf-side-heading">
          {compact || editing ? (
            label
          ) : (
            <Button
              type="button"
              variant="ghost"
              className="-my-1.5 -mx-1 h-7 w-full justify-start gap-1.5 px-1 text-xs font-medium tracking-[inherit] uppercase text-muted-foreground"
              aria-expanded={expanded}
              aria-controls={id}
              onClick={toggle}
            >
              <Icon className={expanded ? "size-3.5" : "size-3.5 rtl:rotate-180"} aria-hidden />
              <span className="truncate">{label}</span>
            </Button>
          )}
        </h2>
        {tools}
      </div>
      <div id={id} hidden={!expanded}>
        {children}
      </div>
    </>
  );
}

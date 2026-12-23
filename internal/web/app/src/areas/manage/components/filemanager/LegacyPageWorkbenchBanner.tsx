import { ArrowUpRight, FolderKanban } from "lucide-react";
import { Link, useInRouterContext } from "react-router";

export interface LegacyPageWorkbenchBannerProps {
  /** Short description of what moved into the unified workbench. */
  featureLabel: string;
  /** Optional query string (e.g. "filter=trash" or "tool=rename") for deep-linking. */
  query?: string;
}

export function LegacyPageWorkbenchBanner({
  featureLabel,
  query,
}: LegacyPageWorkbenchBannerProps) {
  const inRouter = useInRouterContext();
  const to = query ? `/manage/media-manager?${query}` : "/manage/media-manager";
  const linkClass = "inline-flex items-center gap-1 font-medium text-primary hover:underline";

  return (
    <div
      data-testid="legacy-workbench-banner"
      className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/40 px-3 py-2 text-xs"
    >
      <div className="flex items-center gap-2 text-muted-foreground">
        <FolderKanban className="h-4 w-4 shrink-0 text-primary" />
        <span>
          <strong className="font-semibold text-foreground">{featureLabel}</strong> is now built
          into the unified Per-Library File Manager workbench.
        </span>
      </div>
      {inRouter ? (
        <Link to={to} className={linkClass}>
          Open File Manager
          <ArrowUpRight className="h-3.5 w-3.5" />
        </Link>
      ) : (
        <a href={to} className={linkClass}>
          Open File Manager
          <ArrowUpRight className="h-3.5 w-3.5" />
        </a>
      )}
    </div>
  );
}

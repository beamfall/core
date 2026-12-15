import { Heart, Star, Users } from "lucide-react";
import { ProfileAvatar } from "@/components/beamfall/profile";
import { useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";
import { formatWatchedBySummary, type HouseholdViewerActivity } from "../lib/householdActivity";

interface WatchedByBadgeProps {
  viewers: readonly HouseholdViewerActivity[];
  className?: string;
}

export function WatchedByBadge({ viewers, className }: WatchedByBadgeProps) {
  const t = useT();
  if (viewers.length === 0) return null;

  const summary = formatWatchedBySummary(viewers, t);
  const hasFavorite = viewers.some((viewer) => viewer.favorited);
  const hasHighRating = viewers.some((viewer) => viewer.rating > 0);
  const chips = viewers.slice(0, 3);

  return (
    <div
      className={cn(
        "mt-2 inline-flex flex-wrap items-center gap-2 rounded-full border border-[var(--border-hairline)] bg-[var(--surface-panel)]/70 px-3 py-1 text-xs text-[var(--text-secondary)]",
        className,
      )}
      data-testid="watched-by-badge"
    >
      <Users className="size-3.5 shrink-0 text-[var(--text-muted)]" aria-hidden="true" />
      <span className="flex items-center -space-x-1.5" aria-hidden="true">
        {chips.map((viewer) => (
          <span
            key={viewer.profileID}
            title={viewer.displayName || viewer.profileID}
            className="bf-watched-badge-avatar inline-flex rounded-full ring-1 ring-[var(--surface-base)]"
          >
            <ProfileAvatar
              size="sm"
              profile={{
                id: viewer.profileID,
                name: viewer.displayName || viewer.profileID,
                avatar: viewer.avatar,
                pictureURL: viewer.pictureURL,
              }}
            />
          </span>
        ))}
      </span>
      <span className="font-medium text-[var(--text-primary)]">{summary}</span>
      {hasFavorite && (
        <Heart
          className="size-3 shrink-0 fill-current text-[var(--accent)]"
          aria-label={t("watchedByFavoritedCue")}
        />
      )}
      {hasHighRating && (
        <Star
          className="size-3 shrink-0 fill-current text-[var(--accent)]"
          aria-label={t("watchedByRatedCue")}
        />
      )}
    </div>
  );
}

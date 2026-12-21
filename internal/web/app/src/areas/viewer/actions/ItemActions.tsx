import { Bookmark, Eye, EyeOff, Heart, Star } from "lucide-react";
import { useEffect } from "react";
import { ActionTooltip } from "@/components/ui/tooltip";
import type { ItemTarget } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useItemHide } from "./hiddenItems";
import { type ItemActions as Actions, useItemActions } from "./useItemActions";
import { useMediaFavorite } from "./useMediaFavorite";

const STARS = [1, 2, 3, 4, 5];

interface ItemActionsProps {
  target: ItemTarget;
  isAudio?: boolean;
  /**
   * True when the target is a container marked through to every item in it,
   * such as a book series: the watched control reads "Mark all finished" and
   * "Mark all unfinished" (CORE-3645).
   */
  bulk?: boolean;
  /**
   * True when the target is a season: the watched control reads "Mark season
   * watched" and "Mark season unwatched" and marks every episode in it.
   */
  season?: boolean;
  /** The item's title, for the Hide notice; Hide is offered only when set. */
  hideTitle?: string;
  /**
   * False drops the watched, watchlist and rating controls and their state
   * read, leaving only Hide: for an Entity a viewer watches through rather
   * than watches, such as a person or a category (CORE-3058).
   */
  watchActions?: boolean;
  /** Offers a favourite toggle; applies to a Media target only (CORE-3727). */
  favorite?: boolean;
  /** The favourite when the page has already read it, so no second read is made. */
  favorited?: boolean;
  className?: string;
  /** Told the watched state once it loads and whenever it changes. */
  onWatched?: (watched: boolean) => void;
}

/**
 * The watched, watchlist and rating controls for one item, for the calling
 * Profile. Self-contained: give it a target (see itemTargetFor for a feed item)
 * and it loads the state, applies the actions and follows changes made on other
 * clients. Ratings are stored 1–10 and shown as five stars. Given a
 * `hideTitle`, it also offers Hide for the calling Profile (CORE-2836).
 */
export function ItemActions({ watchActions = true, ...props }: ItemActionsProps) {
  if (watchActions) return <WatchActions {...props} />;
  const { target, hideTitle, className = "" } = props;
  if (hideTitle === undefined) return null;
  return (
    <div className={`bf-item-actions ${className}`.trim()}>
      <HideButton target={target} title={hideTitle} />
    </div>
  );
}

function WatchActions(props: Omit<ItemActionsProps, "watchActions">) {
  const actions = useItemActions(props.target);
  return <WatchControls {...props} actions={actions} />;
}
type Toggle = { pending: boolean; failed: boolean; toggle: () => unknown };
export function WatchControls({
  actions,
  sessionFavorite,
  sessionHide,
  target,
  isAudio = false,
  bulk = false,
  season = false,
  hideTitle,
  favorite = false,
  favorited,
  className = "",
  onWatched,
}: Omit<ItemActionsProps, "watchActions"> & {
  actions: Actions;
  sessionFavorite?: Toggle & { favorited: boolean };
  sessionHide?: Toggle & { hidden: boolean };
}) {
  const t = useT();
  const { state, pending, failed, retry, setWatched, setWatchlisted, setRating } = actions;
  const loadedWatched = state?.watched;
  useEffect(() => {
    if (loadedWatched !== undefined) onWatched?.(loadedWatched);
  }, [loadedWatched, onWatched]);
  const disabled = pending || !state;
  const watched = state?.watched ?? false;
  const watchedLabel = bulk
    ? t(watched ? "itemMarkAllUnfinished" : "itemMarkAllFinished")
    : season
      ? t(watched ? "itemMarkSeasonUnwatched" : "itemMarkSeasonWatched")
      : isAudio
        ? t(watched ? "itemMarkUnplayed" : "itemMarkPlayed")
        : t(watched ? "itemMarkUnwatched" : "itemMarkWatched");
  const watchlisted = state?.watchlisted ?? false;
  const watchlistLabel = watchlisted ? t("itemWatchlistRemove") : t("itemWatchlistAdd");
  const stars = Math.ceil((state?.rating ?? 0) / 2);

  return (
    <div className={`bf-item-actions ${className}`.trim()} aria-busy={pending}>
      <ActionTooltip label={watchedLabel}>
        <button
          type="button"
          className="bf-item-action bf-item-action-icon bf-action-toggle"
          aria-label={watchedLabel}
          title={watchedLabel}
          aria-pressed={watched}
          disabled={disabled}
          onClick={() => void setWatched(!watched)}
        >
          <Eye aria-hidden="true" />
        </button>
      </ActionTooltip>
      {!isAudio && (
        <ActionTooltip label={watchlistLabel}>
          <button
            type="button"
            className="bf-item-action bf-item-action-icon bf-action-toggle"
            aria-label={watchlistLabel}
            title={watchlistLabel}
            aria-pressed={watchlisted}
            disabled={disabled}
            onClick={() => void setWatchlisted(!watchlisted)}
          >
            <Bookmark aria-hidden="true" fill={watchlisted ? "currentColor" : "none"} />
          </button>
        </ActionTooltip>
      )}
      {sessionFavorite ? (
        <FavoriteControl {...sessionFavorite} />
      ) : (
        favorite &&
        "mediaID" in target && <FavoriteButton mediaID={target.mediaID} known={favorited} />
      )}
      <span aria-hidden="true" className="mx-1 h-4 w-px bg-border/50" />
      <fieldset className="bf-item-rating" disabled={disabled}>
        <legend className="sr-only">{t("itemYourRating")}</legend>
        {STARS.map((star) => (
          <button
            key={star}
            type="button"
            className="bf-item-star"
            aria-pressed={star <= stars}
            aria-label={
              star === stars ? t("itemRatingClear") : t("itemRate", { stars: String(star) })
            }
            // Choosing the current star again clears the rating.
            onClick={() => void setRating(star === stars ? 0 : star * 2)}
          >
            <Star aria-hidden="true" fill={star <= stars ? "currentColor" : "none"} />
          </button>
        ))}
      </fieldset>
      {sessionHide ? (
        <HideControl {...sessionHide} />
      ) : (
        hideTitle !== undefined && <HideButton target={target} title={hideTitle} />
      )}
      {failed && (
        <span role="status" className="bf-item-actions-error">
          {t("itemActionFailed")}
        </span>
      )}
      {failed && !state && (
        <button type="button" className="bf-item-action" onClick={retry}>
          {t("tryAgain")}
        </button>
      )}
    </div>
  );
}

function FavoriteButton({ mediaID, known }: { mediaID: string; known?: boolean }) {
  const favorite = useMediaFavorite(mediaID, { known });
  return <FavoriteControl {...favorite} />;
}
function FavoriteControl({
  favorited,
  pending,
  failed,
  toggle,
}: Toggle & { favorited: boolean | null }) {
  const t = useT();
  const label = t(favorited ? "imageViewerUnfavorite" : "imageViewerFavorite");
  return (
    <>
      <ActionTooltip label={label}>
        <button
          type="button"
          className="bf-item-action bf-item-action-icon bf-action-toggle"
          aria-label={label}
          title={label}
          aria-pressed={favorited ?? false}
          disabled={pending || favorited === null}
          onClick={() => void toggle()}
        >
          <Heart aria-hidden="true" fill={favorited ? "currentColor" : "none"} />
        </button>
      </ActionTooltip>
      {failed && (
        <span role="status" className="bf-item-actions-error">
          {t("itemActionFailed")}
        </span>
      )}
    </>
  );
}

function HideButton({ target, title }: { target: ItemTarget; title: string }) {
  const hide = useItemHide(target, title);
  return <HideControl {...hide} />;
}
function HideControl({ hidden, pending, failed, toggle }: Toggle & { hidden: boolean | null }) {
  const t = useT();
  return (
    <>
      <button
        type="button"
        className="bf-item-action bf-item-action-ghost"
        aria-pressed={hidden ?? false}
        disabled={pending || hidden === null}
        onClick={() => void toggle()}
      >
        {hidden ? <Eye aria-hidden="true" /> : <EyeOff aria-hidden="true" />}
        {t(hidden ? "itemUnhide" : "itemHide")}
      </button>
      {failed && (
        <span role="status" className="bf-item-actions-error">
          {t("itemActionFailed")}
        </span>
      )}
    </>
  );
}

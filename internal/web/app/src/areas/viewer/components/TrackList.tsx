import { Ban, Play } from "lucide-react";
import type { ReactNode } from "react";
import { Link, useNavigate } from "react-router";
import { ActionTooltip } from "@/components/ui/tooltip";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { itemTargetFor } from "../actions";
import { activateLink } from "../lib/activateLink";
import { mediaPath } from "../lib/mediaAddress";
import { mediaLinkState } from "../lib/mediaDetail";
import {
  AUDIO_CLASS,
  audioQueue,
  formatDuration,
  playState,
  type TrackRow,
  trackGroups,
} from "../lib/trackList";
import type { PlayQueueItem } from "../lib/watchQueue";
import { useAlwaysSkipTracks } from "../player/alwaysSkip";
import { usePlayerHost } from "../player/PlayerHost";
import { preloadPlayer } from "../player/preload";
import { MediaItemCardMenu } from "./MediaItemCardMenu";
import "./listening.css";

// An audio container's numbered list (CORE-1635), one TrackList per stored
// sequence group under its heading, with one queue in display order so
// playback runs on across groups. The Entity page lists it under "Tracks"; a
// Media detail page lists its container's under the container's title and
// marks its own row (CORE-3065). A relation-sequenced container (a book
// series, CORE-3014) gives each row a queue of its own Media only, so
// finishing one never starts the next (ADR-0055 §2.4).
export function ContainerTracks({
  tracks,
  title,
  currentID,
  sequenced = false,
  headerAction,
}: {
  tracks: readonly TrackRow[];
  /** The section heading; defaults to the list label. */
  title?: ReactNode;
  /** The Media whose page this is, marked as the current row. */
  currentID?: string;
  /** Each row plays alone rather than queueing the rows after it. */
  sequenced?: boolean;
  /** Optional trailing header control (e.g. inline search). */
  headerAction?: ReactNode;
}) {
  const t = useT();
  const queue = sequenced ? null : audioQueue(tracks.map((track) => track.item));
  return (
    <section className="bf-section flex flex-col gap-3">
      <div className="bf-tracks-header">
        <h2 className="bf-section-title">
          <span>{title ?? t("trackListLabel")}</span>
        </h2>
        {headerAction}
      </div>
      {trackGroups(tracks).map(({ group, rows: groupRows }) => {
        if (group === undefined)
          return (
            <TrackList
              key="all"
              rows={groupRows}
              queue={queue}
              label={t("trackListLabel")}
              currentID={currentID}
            />
          );
        const heading = t("trackGroupLabel", { number: group });
        return (
          <div key={group} className="bf-track-group">
            <h3 className="bf-track-group-title">{heading}</h3>
            <TrackList rows={groupRows} queue={queue} label={heading} currentID={currentID} />
          </div>
        );
      })}
    </section>
  );
}

// A numbered list of audio Media rows (CORE-1635): number, title, the credited
// people when they differ from the container's own, and runtime. Clicking an
// unlocked row or its Play button starts playback in the player with the full
// queue; locked rows link to Media detail, and item details stay reachable from
// the row's overflow menu. The row for `currentID` is marked as the current
// page (CORE-3065).
export function TrackList({
  rows,
  queue,
  label,
  currentID,
}: {
  rows: readonly TrackRow[];
  /** The list's playable rows, in order, handed to the player; null plays each row alone. */
  queue: readonly PlayQueueItem[] | null;
  /** Accessible name of the list. */
  label: string;
  /** The Media whose page this is, marked as the current row. */
  currentID?: string;
}) {
  const t = useT();
  const navigate = useNavigate();
  const host = usePlayerHost();
  const identity = useViewerIdentity();
  const { isSkipped, toggleAlwaysSkip } = useAlwaysSkipTracks(identity);

  return (
    <ol className="bf-track-list" aria-label={label}>
      {rows.map((row) => {
        const { item } = row;
        const skipped = isSkipped(item.id);
        const skipTitle = skipped ? t("stopSkipping") : t("alwaysSkip");
        const skipLabel = skipped
          ? t("stopSkippingTrack", { title: item.title })
          : t("alwaysSkipTrack", { title: item.title });
        const rowQueue = queue ?? audioQueue([item]);
        const duration = formatDuration(row.durationSeconds);
        const path = mediaPath("media", item.id);
        const watchPath = mediaPath("watch", item.id);
        const openDetails = () =>
          navigate(path, {
            state: {
              ...mediaLinkState(item, identity),
              ...playState(identity, rowQueue, item),
              ...(skipped ? { allowSkipped: true } : {}),
            },
          });
        const play = () => {
          const nextState = {
            ...playState(identity, rowQueue, item),
            ...(skipped ? { allowSkipped: true } : {}),
          };
          if (host?.playDocked) {
            host.playDocked({
              mediaId: item.id,
              state: nextState,
              search: "",
              titleSelectionEpoch: Date.now(),
            });
            return;
          }
          navigate(watchPath, { state: nextState });
        };
        return (
          <li
            key={item.id}
            className="bf-card-shell bf-track"
            data-current={item.id === currentID ? "" : undefined}
            data-skipped={skipped ? "true" : undefined}
          >
            <Link
              className="bf-track-row"
              to={item.locked ? path : watchPath}
              aria-current={item.id === currentID ? "page" : undefined}
              onClick={(event) => activateLink(event, item.locked ? openDetails : play)}
              onPointerEnter={item.locked ? undefined : preloadPlayer}
              onFocus={item.locked ? undefined : preloadPlayer}
            >
              <span className="bf-track-number">{row.number}</span>
              <span className="bf-track-copy">
                <span className="bf-track-title">{item.title}</span>
                {row.artist && <span className="bf-track-artist">{row.artist}</span>}
              </span>
              <span className="bf-track-duration">{duration}</span>
            </Link>
            {!item.locked && (
              <div className="bf-child-actions">
                <ActionTooltip label={t("trackPlay", { title: item.title })}>
                  <button
                    type="button"
                    className="bf-row-play bf-track-play-slot"
                    aria-label={t("trackPlay", { title: item.title })}
                    onClick={play}
                    onPointerEnter={preloadPlayer}
                    onFocus={preloadPlayer}
                  >
                    <Play aria-hidden="true" fill="currentColor" />
                  </button>
                </ActionTooltip>
                <MediaItemCardMenu
                  title={item.title}
                  primaryLabel={t("play")}
                  isMedia
                  isAudio
                  mediaClass={item.mediaClass ?? AUDIO_CLASS}
                  lockState={item.locked ? "locked" : "unlocked"}
                  credits={row.credits}
                  containerID={item.container?.id}
                  libraryID={item.libraryID}
                  href={
                    new URL(`${import.meta.env.BASE_URL}${path.slice(1)}`, window.location.origin)
                      .href
                  }
                  target={itemTargetFor(item)}
                  onPrimary={play}
                  onDetails={openDetails}
                />
                <ActionTooltip label={skipTitle}>
                  <button
                    type="button"
                    className="bf-track-skip"
                    aria-pressed={skipped}
                    aria-label={skipLabel}
                    title={skipTitle}
                    onClick={() => toggleAlwaysSkip(item.id)}
                  >
                    <Ban aria-hidden />
                  </button>
                </ActionTooltip>
              </div>
            )}
          </li>
        );
      })}
    </ol>
  );
}

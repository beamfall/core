import { useEffect, useState } from "react";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import { fetchClientPrefs } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { type Bookmark, bookmarksFor } from "../lib/bookmarks";
import { mediaPath } from "../lib/mediaAddress";
import { formatClockTime } from "../lib/transport";

const HEADING_ID = "bf-media-bookmarks";

// An audio Media's bookmarks on its detail page (CORE-2976): the ones the
// Profile saved in the player (CORE-3703), read from its preferences so every
// device lists the same set. Each opens the player at its position. Nothing
// renders until the read arrives, when there are none, or when it fails. With
// `playable` false (a Locked, ask-only item, CORE-3801) the rows carry no links.
export function MediaBookmarks({
  mediaID,
  playable = true,
  onPlayAt,
}: {
  mediaID: string;
  playable?: boolean;
  onPlayAt?: (seconds: number) => void;
}) {
  const t = useT();
  const [read, setRead] = useState<{ mediaID: string; bookmarks: Bookmark[] } | null>(null);

  useEffect(() => {
    let alive = true;
    fetchClientPrefs()
      .then((prefs) => {
        if (alive) setRead({ mediaID, bookmarks: bookmarksFor(prefs, mediaID) });
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [mediaID]);

  const bookmarks = read?.mediaID === mediaID ? read.bookmarks : [];
  if (bookmarks.length === 0) return null;
  return (
    <section className="bf-section flex flex-col gap-3" aria-labelledby={HEADING_ID}>
      <h2 id={HEADING_ID} className="bf-section-title">
        <span>{t("bookmarks")}</span>
      </h2>
      <ol className="bf-detail-chapters">
        {bookmarks.map((bookmark) => {
          const time = formatClockTime(bookmark.positionSeconds);
          const content = (
            <>
              <span className="bf-detail-chapter-title">{bookmark.note || time}</span>
              {bookmark.note && <span className="bf-detail-chapter-start">{time}</span>}
            </>
          );
          return (
            <li key={`${bookmark.createdAtMS}:${bookmark.positionSeconds}`}>
              {playable && onPlayAt ? (
                <Button
                  type="button"
                  variant="ghost"
                  className="bf-detail-chapter-row w-full"
                  aria-label={t("bookmarkPlay", { time, note: bookmark.note })}
                  onClick={() => onPlayAt(Math.floor(bookmark.positionSeconds))}
                >
                  {content}
                </Button>
              ) : playable ? (
                <Link
                  to={`${mediaPath("watch", mediaID)}?t=${Math.floor(bookmark.positionSeconds)}`}
                  aria-label={t("bookmarkPlay", { time, note: bookmark.note })}
                >
                  {content}
                </Link>
              ) : (
                <div className="bf-detail-chapter-row">{content}</div>
              )}
            </li>
          );
        })}
      </ol>
    </section>
  );
}

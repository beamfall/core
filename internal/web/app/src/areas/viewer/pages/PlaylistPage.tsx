import { ArrowDown, ArrowUp, Play, X } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { useLocation, useNavigate, useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { DetailHeroLayout, InlineAlert, PageContainer, StateView } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { fetchMediaRows } from "@/lib/graphql/browse";
import type { CollectionInfo, GenericMediaInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { withViewTransition } from "@/lib/viewTransitions";
import { type CardLockState, MediaItemCardMenu } from "../components/MediaItemCardMenu";
import { ViewerActions } from "../components/ViewerActions";
import { artworkBucketURL, artworkSrcSet } from "../lib/artwork";
import { fetchEntryLocks } from "../lib/collections";
import { mediaPath } from "../lib/mediaAddress";
import { mediaLinkState } from "../lib/mediaDetail";
import {
  canEditPlaylist,
  loadPlaylists,
  memberOrder,
  moveInPlaylist,
  removeMediaFromPlaylist,
} from "../lib/playlists";
import { formatDuration, playState } from "../lib/trackList";
import type { PlayQueueItem } from "../lib/watchQueue";
import { nextUnskippedIndex, useAlwaysSkipTracks } from "../player/alwaysSkip";
import "../components/listening.css";
import "./media-detail.css";

// One playlist (CORE-1635): its members in stored order, Play all, and on a
// manager device move up/down and remove. Rows play with the playlist as the
// player's queue. Member titles come from each Media's own read, so a member
// the acting Profile cannot see is simply not listed. A member locked by the
// Profile's certification ceiling is listed but cannot play, and Play all
// leaves it out of the queue (CORE-1876). Unknown lock state fails closed
// (CORE-2843): a member with no lock entry (a muted one, which the feed drops)
// or a playlist whose lock read failed cannot play and stays out of Play all.
export function PlaylistPage() {
  const t = useT();
  const location = useLocation();
  const navigate = useNavigate();
  const { playlistId = "" } = useParams();
  const { manifest, isManager, session } = useSession();
  const profileID = session?.profileID;
  const identity = useViewerIdentity();
  const { skippedIDs } = useAlwaysSkipTracks(identity);
  const libraryKey = (manifest?.libraries ?? []).map((library) => library.id).join("\n");
  const [playlist, setPlaylist] = useState<CollectionInfo | null | undefined>(undefined);
  const [rows, setRows] = useState<Record<string, GenericMediaInfo>>({});
  // Each entry's lock state, "unknown" when the read failed, null while loading.
  const [locks, setLocks] = useState<Map<string, boolean> | "unknown" | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    loadPlaylists(libraryKey ? libraryKey.split("\n") : [])
      .then((list) => {
        if (alive) setPlaylist(list.find((entry) => entry.id === playlistId) ?? null);
      })
      .catch(() => {
        if (alive) setPlaylist(null);
      });
    return () => {
      alive = false;
    };
  }, [libraryKey, playlistId]);

  const order = useMemo(() => (playlist ? memberOrder(playlist) : []), [playlist]);
  const orderKey = order.join("\n");

  useEffect(() => {
    if (!orderKey) return;
    const controller = new AbortController();
    fetchMediaRows(orderKey.split("\n"), controller.signal)
      .then((next) => setRows((prev) => ({ ...prev, ...next })))
      .catch(() => {});
    return () => controller.abort();
  }, [orderKey]);

  // Lock state is per Profile, so it reloads when the playlist or its members
  // change. Nothing plays until it is known, and nothing plays if the read fails.
  useEffect(() => {
    setLocks(null);
    if (!orderKey) return;
    const controller = new AbortController();
    fetchEntryLocks(playlistId, orderKey.split("\n").length, controller.signal)
      .then(setLocks)
      .catch(() => {
        if (!controller.signal.aborted) setLocks("unknown");
      });
    return () => controller.abort();
  }, [playlistId, orderKey]);

  const listed: PlayQueueItem[] = order
    .filter((id) => rows[id])
    .map((id) => {
      const row = rows[id];
      return row.mediaClass
        ? { id, title: row.title, mediaClass: row.mediaClass }
        : { id, title: row.title };
    });
  // Only a member the lock feed reports unlocked may play.
  const playable = (id: string): boolean => locks instanceof Map && locks.get(id) === false;
  const queue = listed.filter((entry) => playable(entry.id));

  function play(entry: PlayQueueItem, allowSkipped = false) {
    const inQueue = queue.some((item) => item.id === entry.id);
    navigate(mediaPath("watch", entry.id), {
      state: {
        ...playState(identity, inQueue ? queue : [], entry),
        ...(allowSkipped && skippedIDs.has(entry.id) ? { allowSkipped: true } : {}),
      },
    });
  }

  async function change(action: () => Promise<CollectionInfo>) {
    setBusy(true);
    setError("");
    try {
      setPlaylist(await action());
    } catch {
      setError(t("playlistActionFailed"));
    } finally {
      setBusy(false);
    }
  }

  function goBack() {
    withViewTransition(
      () => {
        if (location.key !== "default") navigate(-1);
        else navigate("/");
      },
      { direction: "backward" },
    );
  }

  const coverURL = order
    .map((id) => rows[id]?.artworkSlots?.poster || rows[id]?.artworkSlots?.thumb || "")
    .find(Boolean);

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full" className="bf-detail">
        {playlist === undefined && <Skeleton aria-hidden className="bf-shimmer h-24 w-full" />}
        {playlist === null && (
          <>
            <DetailHeroLayout as="header" back={{ label: t("back"), onClick: goBack }} />
            <StateView kind="missing" title={t("playlistNotFound")} />
          </>
        )}
        {playlist && (
          <>
            <DetailHeroLayout
              as="header"
              back={{ label: t("back"), onClick: goBack }}
              artwork={
                coverURL ? (
                  <div className="bf-poster bf-poster-square bf-detail-poster">
                    <img
                      alt=""
                      decoding="async"
                      data-loaded=""
                      src={artworkBucketURL(coverURL, "w320")}
                      srcSet={artworkSrcSet(coverURL, ["w320", "w640"])}
                      sizes="(max-width: 640px) 120px, 240px"
                    />
                  </div>
                ) : undefined
              }
              title={playlist.name}
              meta={
                <p className="m-0 text-sm text-[var(--text-secondary)]">
                  {t("playlistTrackCount", { count: playlist.memberCount })}
                </p>
              }
              actions={
                queue.length > 0 ? (
                  <div className="bf-detail-actions">
                    <Button
                      onClick={() => {
                        const firstIdx = nextUnskippedIndex(queue, 0, 1, skippedIDs);
                        play(firstIdx >= 0 ? queue[firstIdx]! : queue[0]!, false);
                      }}
                    >
                      <Play aria-hidden size={16} />
                      {t("playlistPlayAll")}
                    </Button>
                  </div>
                ) : undefined
              }
            />
            {error && <InlineAlert tone="danger">{error}</InlineAlert>}
            {order.length === 0 && <StateView kind="empty" description={t("playlistEmpty")} />}
            {listed.length > 0 && (
              <ol className="bf-track-list" aria-label={playlist.name}>
                {listed.map((entry, index) => {
                  const position = order.indexOf(entry.id);
                  const row = rows[entry.id];
                  const lockState: CardLockState =
                    locks instanceof Map && locks.has(entry.id)
                      ? locks.get(entry.id)
                        ? "locked"
                        : "unlocked"
                      : "unknown";
                  const entryItemPath = mediaPath("media", entry.id);
                  const inQueue = queue.some((item) => item.id === entry.id);
                  const openDetails = () =>
                    navigate(entryItemPath, {
                      state: {
                        ...mediaLinkState(
                          { id: entry.id, kind: "media", title: entry.title },
                          identity,
                        ),
                        ...playState(identity, inQueue ? queue : [], entry),
                      },
                    });
                  return (
                    <li key={entry.id} className="bf-card-shell bf-track">
                      <button
                        type="button"
                        className="bf-track-row"
                        aria-label={t("trackPlay", { title: entry.title })}
                        disabled={!playable(entry.id)}
                        onClick={() => play(entry, true)}
                      >
                        <span className="bf-track-number">{index + 1}</span>
                        <span className="bf-track-copy">
                          <span className="bf-track-title">{entry.title}</span>
                        </span>
                        <span className="bf-track-duration">
                          {formatDuration(row?.durationSeconds)}
                        </span>
                      </button>
                      <div className="bf-child-actions">
                        <MediaItemCardMenu
                          title={entry.title}
                          primaryLabel={t("play")}
                          isMedia
                          isAudio={row?.mediaClass !== "video" && row?.mediaClass !== "image"}
                          mediaClass={row?.mediaClass}
                          lockState={lockState}
                          expectedProfileID={profileID}
                          credits={row?.credits}
                          libraryID={row?.libraryID ?? playlist.libraryID}
                          playsAlone={row?.playsAlone}
                          href={
                            new URL(
                              `${import.meta.env.BASE_URL}${entryItemPath.slice(1)}`,
                              window.location.origin,
                            ).href
                          }
                          target={{ mediaID: entry.id }}
                          onPrimary={lockState === "unlocked" ? () => play(entry, true) : undefined}
                          onDetails={openDetails}
                        />
                      </div>
                      {canEditPlaylist(playlist, {
                        isManager,
                        profile: session?.profile,
                        profileID,
                      }) && (
                        <span className="bf-track-tools">
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={t("playlistMoveUp", { title: entry.title })}
                            disabled={busy || position === 0}
                            onClick={() =>
                              void change(() => moveInPlaylist(playlist, position, -1))
                            }
                          >
                            <ArrowUp aria-hidden size={16} />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={t("playlistMoveDown", { title: entry.title })}
                            disabled={busy || position === order.length - 1}
                            onClick={() => void change(() => moveInPlaylist(playlist, position, 1))}
                          >
                            <ArrowDown aria-hidden size={16} />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label={t("playlistRemoveTrack", { title: entry.title })}
                            disabled={busy}
                            onClick={() =>
                              void change(() => removeMediaFromPlaylist(playlist.id, entry.id))
                            }
                          >
                            <X aria-hidden size={16} />
                          </Button>
                        </span>
                      )}
                    </li>
                  );
                })}
              </ol>
            )}
          </>
        )}
      </PageContainer>
    </AppShell>
  );
}

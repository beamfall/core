import { ArrowDown, ArrowUp, Check, ListEnd, Plus, Trash2, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Dialog } from "@/components/ui/astryx-primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs } from "@/components/ui/tabs";
import * as api from "@/lib/api";
import { addCollectionMedia, createCollection } from "@/lib/graphql";
import type { MediaCredit, SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import {
  currentAndUpcomingPlayable,
  editServerQueue,
  enqueueQueueEdit,
  isProfileMismatchError,
  isUpcomingPlayableIndex,
  type MusicQueueRow,
  type MusicQueueView,
  movableNeighbours,
  moveMusicQueueTrack,
  playableMusic,
  removeMusicQueueTrack,
  upcomingPlayableIDs,
} from "../lib/musicQueue";
import { fetchRelatedAudioForItem, moreWithLead } from "../lib/related";
import { getActivePlayingMediaID, type PlayQueueItem } from "../lib/watchQueue";

interface FrozenPlaylistSave {
  key: string;
  name: string;
  libraryID: string;
  mediaIDs: string[];
  playlistID?: string;
}

type PanelNotice = { kind: "alert" | "status"; text: string } | null;
type QueueTab = "queue" | "related";
type RelatedState =
  | { status: "idle" }
  | { status: "loading"; key: string }
  | { status: "ready"; key: string; items: SourceItem[] }
  | { status: "error"; key: string };

export function MusicQueuePanel({
  open,
  onRetry,
  onOpenChange,
  onPlay,
  currentID,
  currentCredits,
  onAppendToQueue,
  queue,
  fallbackRows,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onPlay: () => void;
  onRetry: () => void;
  currentID: string;
  /** Credits of the currently playing item for credit-based related audio discovery (CORE-4702). */
  currentCredits?: readonly MediaCredit[];
  /** Appends an eligible related audio item through the existing queue without interrupting playback (CORE-4702). */
  onAppendToQueue?: (item: PlayQueueItem) => Promise<boolean> | boolean;
  queue: MusicQueueView | undefined;
  /** Live player list shown when the server Play Queue has no playable audio (CORE-3601). */
  fallbackRows?: readonly MusicQueueRow[];
}) {
  const t = useT();
  const sessionState = useSession() as {
    session?: {
      profileID?: string;
      deviceRole?: string;
      profile?: string;
      revealed?: boolean;
    } | null;
    manifest?: { libraries?: { id: string }[] } | null;
    isManager?: boolean;
    revealed?: boolean;
  };
  const profileID = sessionState.session?.profileID;
  const deviceRole = sessionState.session?.deviceRole;
  const profileKind = sessionState.session?.profile;
  const revealed = sessionState.session?.revealed ?? sessionState.revealed;
  const identityKey = `${profileID ?? ""}:${revealed ?? ""}:${deviceRole ?? ""}:${profileKind ?? ""}`;
  const notManager =
    sessionState.isManager === false ||
    (deviceRole !== undefined && deviceRole !== "" && deviceRole !== "manager");
  const defaultLibraryID = sessionState.manifest?.libraries?.[0]?.id ?? "lib-1";

  const anchorRef = useRef<HTMLDivElement | null>(null);
  const dragIndexRef = useRef<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [playlistName, setPlaylistName] = useState("");
  const [notice, setNotice] = useState<PanelNotice>(null);
  const [activeTab, setActiveTab] = useState<QueueTab>("queue");
  const [relatedState, setRelatedState] = useState<RelatedState>({ status: "idle" });
  const [relatedRetrySeq, setRelatedRetrySeq] = useState(0);
  const frozenSaveRef = useRef<FrozenPlaylistSave | null>(null);
  const mountedRef = useRef(true);
  const scopeControllerRef = useRef<AbortController | null>(null);
  const activeIdentityRef = useRef(identityKey);
  activeIdentityRef.current = identityKey;
  const currentCreditsRef = useRef(currentCredits);
  currentCreditsRef.current = currentCredits;
  const leadCreditID = moreWithLead(currentCredits)?.entityID ?? "";
  const relatedKey = `${identityKey}:${currentID}:${leadCreditID}`;

  const { rows, failed, invalid, pending } = queue ?? {};
  const currentIDRef = useRef(currentID);
  currentIDRef.current = currentID;
  const rowsRef = useRef(rows);
  rowsRef.current = rows;
  const serverFirst = rows?.find(playableMusic);
  // The fallback list is display-only and replaces an empty server queue only:
  // a server queue with rows (even videos or locked tracks) keeps its own order.
  const usingFallback =
    rows !== undefined && rows.length === 0 && Boolean(fallbackRows?.some(playableMusic));
  const displayRows = usingFallback ? fallbackRows : rows;
  const upcomingIDs = usingFallback ? [] : upcomingPlayableIDs(rows, currentID);
  const queuedUpcomingSet = useMemo(
    () => new Set(upcomingPlayableIDs(displayRows, currentID)),
    [displayRows, currentID],
  );
  const showRelatedLoading = useDelayedLoading(
    activeTab === "related" &&
      (relatedState.status === "loading" ||
        (relatedState.status === "idle" && open && !invalid && Boolean(currentID))),
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    scopeControllerRef.current = controller;
    return () => {
      controller.abort();
      if (scopeControllerRef.current === controller) {
        scopeControllerRef.current = null;
      }
    };
  }, [identityKey]);

  useEffect(() => {
    setBusy(false);
    setNotice(null);
    setActiveTab("queue");
    setRelatedState({ status: "idle" });
    frozenSaveRef.current = null;
  }, [identityKey]);

  useEffect(() => {
    if (!open) {
      setNotice(null);
      setActiveTab("queue");
      setRelatedState({ status: "idle" });
      frozenSaveRef.current = null;
    }
  }, [open]);

  useEffect(() => {
    if (!currentID && activeTab === "related") {
      setActiveTab("queue");
    }
  }, [currentID, activeTab]);

  useEffect(() => {
    if (!open || invalid || activeTab !== "related" || !currentID) return;
    const scope = captureEditScope();
    const requestController = new AbortController();
    const signal = scope.signal
      ? AbortSignal.any([scope.signal, requestController.signal])
      : requestController.signal;
    const key = relatedKey;
    setRelatedState({ status: "loading", key });
    void fetchRelatedAudioForItem(currentID, currentCreditsRef.current, signal)
      .then((items) => {
        if (requestController.signal.aborted || !scope.isAlive()) return;
        setRelatedState({ status: "ready", key, items });
      })
      .catch(() => {
        if (requestController.signal.aborted || !scope.isAlive()) return;
        setRelatedState({ status: "error", key });
      });
    return () => requestController.abort();
  }, [open, invalid, activeTab, currentID, relatedKey, relatedRetrySeq]);

  function captureEditScope() {
    const capturedController = scopeControllerRef.current;
    const readEpoch = () =>
      Object.hasOwn(api, "getIdentityEpochSignal") ? api.getIdentityEpochSignal() : undefined;
    const readExpected = () =>
      Object.hasOwn(api, "getExpectedIdentity") ? api.getExpectedIdentity() : undefined;
    const capturedEpoch = readEpoch();
    const capturedExpected = readExpected();
    const capturedProfileID = profileID;
    const capturedIdentityKey = identityKey;
    const signals = [capturedController?.signal, capturedEpoch].filter(
      (s): s is AbortSignal => s !== undefined,
    );
    const signal =
      signals.length === 0
        ? undefined
        : signals.length === 1
          ? signals[0]
          : AbortSignal.any(signals);
    const isAlive = () => {
      if (!mountedRef.current || !capturedController || capturedController.signal.aborted) {
        return false;
      }
      if (scopeControllerRef.current !== capturedController) return false;
      if (activeIdentityRef.current !== capturedIdentityKey) return false;
      if (capturedEpoch?.aborted || readEpoch() !== capturedEpoch) return false;
      if (capturedExpected) {
        const live = readExpected();
        if (
          !live ||
          live.profileID !== capturedExpected.profileID ||
          live.revealed !== capturedExpected.revealed ||
          live.deviceRole !== capturedExpected.deviceRole ||
          live.profile !== capturedExpected.profile
        ) {
          return false;
        }
      }
      return true;
    };
    return { profileID: capturedProfileID, signal, isAlive };
  }

  async function rereadQueue() {
    if (queue?.refresh) {
      await queue.refresh();
    } else {
      onRetry();
    }
  }

  function stillUpcomingEditable(
    liveRows: readonly MusicQueueRow[] | undefined,
    mediaID: string,
    liveCurrent: string,
  ): { valid: boolean; curIndex: number } {
    if (!liveRows || (liveCurrent && mediaID === liveCurrent)) {
      return { valid: false, curIndex: -1 };
    }
    const sourceIndex = liveRows.findIndex((row) => row.id === mediaID);
    const curIndex = liveCurrent ? liveRows.findIndex((row) => row.id === liveCurrent) : -1;
    return {
      valid: sourceIndex >= 0 && isUpcomingPlayableIndex(liveRows, sourceIndex, liveCurrent),
      curIndex,
    };
  }

  async function handleMove(mediaID: string, position: number) {
    if (busy) return;
    const scope = captureEditScope();
    setBusy(true);
    setNotice(null);
    let writeFailed = false;
    let mismatched = false;
    try {
      await enqueueQueueEdit(async () => {
        if (!scope.isAlive()) return;
        const liveCurrent = getActivePlayingMediaID() ?? currentIDRef.current;
        const liveRows = rowsRef.current;
        const { valid, curIndex } = stillUpcomingEditable(liveRows, mediaID, liveCurrent);
        if (
          !valid ||
          !liveRows ||
          (curIndex >= 0 && position <= curIndex) ||
          position < 0 ||
          position >= liveRows.length
        ) {
          if (scope.isAlive()) await rereadQueue();
          return;
        }
        try {
          if (!scope.isAlive()) return;
          await moveMusicQueueTrack(mediaID, position, scope.profileID, scope.signal);
        } catch (err) {
          if (!scope.isAlive()) return;
          if (isProfileMismatchError(err)) {
            mismatched = true;
            return;
          }
          writeFailed = true;
        }
        if (scope.isAlive()) await rereadQueue();
      });
    } finally {
      if (scope.isAlive() && writeFailed && !mismatched) {
        setNotice({ kind: "alert", text: t("musicQueueWriteFailed") });
      }
      if (mountedRef.current) setBusy(false);
    }
  }

  async function handleRemove(mediaID: string) {
    if (busy) return;
    const scope = captureEditScope();
    setBusy(true);
    setNotice(null);
    let writeFailed = false;
    let mismatched = false;
    try {
      await enqueueQueueEdit(async () => {
        if (!scope.isAlive()) return;
        const liveCurrent = getActivePlayingMediaID() ?? currentIDRef.current;
        if (!stillUpcomingEditable(rowsRef.current, mediaID, liveCurrent).valid) {
          if (scope.isAlive()) await rereadQueue();
          return;
        }
        try {
          if (!scope.isAlive()) return;
          await removeMusicQueueTrack(mediaID, scope.profileID, scope.signal);
        } catch (err) {
          if (!scope.isAlive()) return;
          if (isProfileMismatchError(err)) {
            mismatched = true;
            return;
          }
          writeFailed = true;
        }
        if (scope.isAlive()) await rereadQueue();
      });
    } finally {
      if (scope.isAlive() && writeFailed && !mismatched) {
        setNotice({ kind: "alert", text: t("musicQueueWriteFailed") });
      }
      if (mountedRef.current) setBusy(false);
    }
  }

  async function handleClearUpcoming() {
    if (busy) return;
    if (upcomingPlayableIDs(rows, currentID).length === 0) return;
    const scope = captureEditScope();
    setBusy(true);
    setNotice(null);
    let writeFailed = false;
    let mismatched = false;
    try {
      await enqueueQueueEdit(async () => {
        if (!scope.isAlive()) return;
        // Recompute targets after any in-flight advance finishes so a newly playing track is never deleted.
        const liveCurrent = getActivePlayingMediaID() ?? currentIDRef.current;
        const upcoming = upcomingPlayableIDs(rowsRef.current, liveCurrent);
        if (upcoming.length === 0) {
          if (scope.isAlive()) await rereadQueue();
          return;
        }
        for (const id of upcoming) {
          if (!scope.isAlive()) return;
          try {
            await removeMusicQueueTrack(id, scope.profileID, scope.signal);
          } catch (err) {
            if (!scope.isAlive()) return;
            if (isProfileMismatchError(err)) {
              mismatched = true;
              return;
            }
            writeFailed = true;
            break;
          }
        }
        if (scope.isAlive()) await rereadQueue();
      });
    } finally {
      if (scope.isAlive() && writeFailed && !mismatched) {
        setNotice({ kind: "alert", text: t("musicQueueWriteFailed") });
      }
      if (mountedRef.current) setBusy(false);
    }
  }

  async function handleSavePlaylist() {
    if (busy) return;
    const name = playlistName.trim() || t("musicQueueTitle");

    // If retrying a failed member-add for the same playlist name, reuse the
    // frozen snapshot and already-created playlist ID (CORE-2847).
    const existing = frozenSaveRef.current;
    if (existing?.playlistID && existing.name === name) {
      setBusy(true);
      setNotice(null);
      try {
        await addCollectionMedia(existing.playlistID, existing.mediaIDs);
        frozenSaveRef.current = null;
        setNotice({
          kind: "status",
          text: t("musicQueueSaved", { name: existing.name }),
        });
      } catch {
        setNotice({ kind: "alert", text: t("musicQueueSaveFailed") });
      } finally {
        setBusy(false);
      }
      return;
    }

    if (notManager) {
      setNotice({ kind: "alert", text: t("musicQueueSaveManagerOnly") });
      return;
    }
    if (failed) {
      setNotice({ kind: "alert", text: t("musicQueueReadFailed") });
      return;
    }
    if (pending || !rows) {
      setNotice({ kind: "alert", text: t("musicQueueSaveReadPending") });
      return;
    }

    const tracks = currentAndUpcomingPlayable(displayRows, currentID);
    if (tracks.length === 0) {
      setNotice({ kind: "alert", text: t("musicQueueEmpty") });
      return;
    }

    const seenIDs = new Set<string>();
    for (const track of tracks) {
      if (seenIDs.has(track.id)) {
        setNotice({ kind: "alert", text: t("musicQueueSaveDuplicateTrack") });
        return;
      }
      seenIDs.add(track.id);
    }

    const libraries = new Set(
      tracks.map((track) => track.libraryID).filter((id): id is string => Boolean(id)),
    );
    if (libraries.size > 1) {
      setNotice({ kind: "alert", text: t("musicQueueSaveMixedLibraries") });
      return;
    }

    const libraryID = [...libraries][0] ?? defaultLibraryID;
    const mediaIDs = tracks.map((track) => track.id);
    const snapshotKey = `${libraryID}:${name}:${mediaIDs.join(",")}`;
    const frozen: FrozenPlaylistSave =
      existing && existing.key === snapshotKey
        ? existing
        : { key: snapshotKey, name, libraryID, mediaIDs };
    frozenSaveRef.current = frozen;

    setBusy(true);
    setNotice(null);
    try {
      let playlistID = frozen.playlistID;
      if (!playlistID) {
        const created = await createCollection({
          libraryID: frozen.libraryID,
          name: frozen.name,
        });
        playlistID = created.id;
        frozen.playlistID = playlistID;
      }
      await addCollectionMedia(playlistID, frozen.mediaIDs);
      frozenSaveRef.current = null;
      setNotice({
        kind: "status",
        text: t("musicQueueSaved", { name: frozen.name }),
      });
    } catch {
      setNotice({ kind: "alert", text: t("musicQueueSaveFailed") });
    } finally {
      setBusy(false);
    }
  }

  async function handleAppendRelated(item: SourceItem) {
    if (busy || !item.id || item.id === currentID) return;
    const scope = captureEditScope();
    setBusy(true);
    setNotice(null);
    let appended = false;
    let mismatched = false;
    try {
      if (onAppendToQueue) {
        const handled = await onAppendToQueue({
          id: item.id,
          title: item.title,
          ...(item.mediaClass ? { mediaClass: item.mediaClass } : {}),
        });
        if (!scope.isAlive()) return;
        appended = Boolean(handled);
      } else {
        await editServerQueue({
          mediaID: item.id,
          placement: "end",
          expectedProfileID: scope.profileID,
          currentPlayingMediaID: () => getActivePlayingMediaID() ?? currentIDRef.current,
          signal: scope.signal,
        });
        if (!scope.isAlive()) return;
        appended = true;
      }
    } catch (err) {
      if (!scope.isAlive()) return;
      if (isProfileMismatchError(err)) {
        mismatched = true;
      }
    } finally {
      if (scope.isAlive() && !mismatched) {
        setNotice(
          appended
            ? { kind: "status", text: t("cardQueuedEnd", { title: item.title }) }
            : { kind: "alert", text: t("musicQueueWriteFailed") },
        );
      }
      if (mountedRef.current) setBusy(false);
    }
  }

  const queueContent = (
    <>
      {failed ? (
        <>
          <p className="bf-music-queue-notice" role="alert">
            {t("musicQueueReadFailed")}
          </p>
          <Button size="sm" onClick={onRetry}>
            {t("tryAgain")}
          </Button>
        </>
      ) : !displayRows ? (
        <p className="bf-music-queue-status" role="status">
          {t("loading")}
        </p>
      ) : (
        <>
          {displayRows.length > 0 && (
            <ol className="bf-music-queue-list">
              {displayRows.map((row: MusicQueueRow, index: number) => {
                const editable =
                  !usingFallback && isUpcomingPlayableIndex(displayRows, index, currentID);
                const { upPosition, downPosition } = editable
                  ? movableNeighbours(displayRows, index, currentID)
                  : {};
                const keyCount = displayRows.filter((entry) => entry.id === row.id).length;
                const label = row.locked ? t("musicQueueLockedItem") : row.title;
                return (
                  <li
                    key={keyCount > 1 ? `${row.id}-${index}` : row.id}
                    className="bf-music-queue-row"
                    data-current={row.id === currentID ? "true" : undefined}
                    data-queue-id={row.id}
                    data-queue-position={index}
                    draggable={editable && !busy ? true : undefined}
                    onDragStart={(event) => {
                      if (!editable || busy) return;
                      dragIndexRef.current = index;
                      event.dataTransfer?.setData("text/plain", String(index));
                    }}
                    onDragOver={(event) => {
                      if (editable && !busy) event.preventDefault();
                    }}
                    onDrop={(event) => {
                      if (!editable || busy) return;
                      event.preventDefault();
                      const raw = event.dataTransfer?.getData("text/plain");
                      const fromIndex = dragIndexRef.current ?? (raw ? Number(raw) : Number.NaN);
                      dragIndexRef.current = null;
                      if (!Number.isInteger(fromIndex) || fromIndex === index) return;
                      if (!isUpcomingPlayableIndex(displayRows, fromIndex, currentID)) {
                        return;
                      }
                      const source = displayRows[fromIndex]!;
                      void handleMove(source.id, index);
                    }}
                    onKeyDown={(event) => {
                      if (!editable || busy) return;
                      if (event.key === "ArrowUp" && upPosition !== undefined) {
                        event.preventDefault();
                        void handleMove(row.id, upPosition);
                      } else if (event.key === "ArrowDown" && downPosition !== undefined) {
                        event.preventDefault();
                        void handleMove(row.id, downPosition);
                      }
                    }}
                  >
                    <span
                      className="bf-music-queue-row-title"
                      aria-current={row.id === currentID ? "true" : undefined}
                      title={label}
                    >
                      {label}
                    </span>
                    {editable && (
                      <span className="bf-music-queue-actions">
                        <button
                          type="button"
                          className="bf-music-queue-action"
                          aria-label={t("musicQueueMoveUp", {
                            title: row.title,
                          })}
                          disabled={busy || upPosition === undefined}
                          onClick={() =>
                            upPosition !== undefined && void handleMove(row.id, upPosition)
                          }
                        >
                          <ArrowUp aria-hidden />
                        </button>
                        <button
                          type="button"
                          className="bf-music-queue-action"
                          aria-label={t("musicQueueMoveDown", {
                            title: row.title,
                          })}
                          disabled={busy || downPosition === undefined}
                          onClick={() =>
                            downPosition !== undefined && void handleMove(row.id, downPosition)
                          }
                        >
                          <ArrowDown aria-hidden />
                        </button>
                        <button
                          type="button"
                          className="bf-music-queue-action is-danger"
                          aria-label={t("musicQueueRemove", {
                            title: row.title,
                          })}
                          disabled={busy}
                          onClick={() => void handleRemove(row.id)}
                        >
                          <Trash2 aria-hidden />
                        </button>
                      </span>
                    )}
                  </li>
                );
              })}
            </ol>
          )}
          {serverFirst ? (
            <div className="bf-music-queue-controls">
              <Button size="sm" onClick={onPlay}>
                {t("musicQueuePlay")}
              </Button>
              {upcomingIDs.length > 0 && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => void handleClearUpcoming()}
                >
                  {t("musicQueueClearUpcoming")}
                </Button>
              )}
            </div>
          ) : !usingFallback ? (
            <p className="bf-music-queue-status" role="status">
              {t("musicQueueEmpty")}
            </p>
          ) : null}
        </>
      )}
      {!usingFallback && (
        <div className="bf-music-queue-save">
          <Input
            type="text"
            className="bf-music-queue-input"
            aria-label={t("musicQueuePlaylistName")}
            value={playlistName}
            placeholder={t("musicQueuePlaylistName")}
            onChange={(event) => {
              setPlaylistName(event.target.value);
              frozenSaveRef.current = null;
            }}
          />
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void handleSavePlaylist()}
          >
            {t("musicQueueSaveAsPlaylist")}
          </Button>
        </div>
      )}
    </>
  );

  const relatedContent =
    relatedState.status === "error" && relatedState.key === relatedKey ? (
      <>
        <p className="bf-music-queue-notice" role="alert">
          {t("musicQueueRelatedFailed")}
        </p>
        <Button size="sm" onClick={() => setRelatedRetrySeq((seq) => seq + 1)}>
          {t("tryAgain")}
        </Button>
      </>
    ) : relatedState.status === "ready" && relatedState.key === relatedKey ? (
      relatedState.items.length === 0 ? (
        <p className="bf-music-queue-status" role="status">
          {t("musicQueueRelatedEmpty")}
        </p>
      ) : (
        <ul className="bf-music-queue-related-list">
          {relatedState.items.map((item) => {
            const isQueued = queuedUpcomingSet.has(item.id);
            const byline = item.byline?.filter(Boolean).join(" · ");
            return (
              <li key={item.id} className="bf-music-queue-related-row" data-related-id={item.id}>
                <span className="bf-music-queue-related-meta">
                  <span className="bf-music-queue-row-title" title={item.title}>
                    {item.title}
                  </span>
                  {byline && (
                    <span className="bf-music-queue-related-byline" title={byline}>
                      {byline}
                    </span>
                  )}
                </span>
                <button
                  type="button"
                  className="bf-music-queue-action"
                  aria-label={
                    isQueued
                      ? t("musicQueueInQueue", { title: item.title })
                      : t("musicQueueAppendRelated", { title: item.title })
                  }
                  disabled={busy || isQueued}
                  onClick={() => void handleAppendRelated(item)}
                >
                  {isQueued ? <Check aria-hidden /> : <Plus aria-hidden />}
                </button>
              </li>
            );
          })}
        </ul>
      )
    ) : showRelatedLoading ? (
      <p className="bf-music-queue-status" role="status">
        {t("loading")}
      </p>
    ) : null;

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange} modal={false}>
      <div ref={anchorRef} className="relative">
        <Dialog.Trigger
          aria-label={t("musicQueueTitle")}
          title={t("musicQueueTitle")}
          className="bf-control is-icon"
        >
          <ListEnd aria-hidden />
        </Dialog.Trigger>
        <Dialog.Portal container={anchorRef}>
          <Dialog.Popup className="bf-player-dialog bf-music-queue-dialog">
            <div className="bf-player-dialog-head bf-music-queue-head">
              <Dialog.Title render={<h3 />}>{t("musicQueueTitle")}</Dialog.Title>
              <Dialog.Close className="bf-player-dialog-back" aria-label={t("dialogClose")}>
                <X aria-hidden />
              </Dialog.Close>
            </div>
            {invalid ? (
              <p className="bf-music-queue-notice" role="alert">
                {t("playerTerminalUnavailable")}
              </p>
            ) : (
              <>
                {currentID ? (
                  <Tabs.Root
                    value={activeTab}
                    onValueChange={(value) => {
                      if (value === "queue" || value === "related") setActiveTab(value);
                    }}
                    className="bf-music-queue-tabs-root"
                  >
                    <Tabs.List className="bf-music-queue-tabs">
                      <Tabs.Tab value="queue" className="bf-music-queue-tab">
                        {t("musicQueueTabQueue")}
                      </Tabs.Tab>
                      <Tabs.Tab value="related" className="bf-music-queue-tab">
                        {t("musicQueueTabRelated")}
                      </Tabs.Tab>
                    </Tabs.List>
                    <Tabs.Panel value="queue" className="bf-music-queue-tab-panel">
                      {queueContent}
                    </Tabs.Panel>
                    <Tabs.Panel value="related" className="bf-music-queue-tab-panel">
                      {relatedContent}
                    </Tabs.Panel>
                  </Tabs.Root>
                ) : (
                  queueContent
                )}
                {notice && !(failed && notice.text === t("musicQueueReadFailed")) && (
                  <p className="bf-music-queue-notice" role={notice.kind}>
                    {notice.text}
                  </p>
                )}
              </>
            )}
          </Dialog.Popup>
        </Dialog.Portal>
      </div>
    </Dialog.Root>
  );
}

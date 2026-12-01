import {
  ChevronLeft,
  ChevronRight,
  EyeOff,
  CircleDot,
  FolderPlus,
  Heart,
  ImageIcon,
  Info,
  LoaderCircle,
  Pause,
  Play,
  RotateCw,
  Trash2,
  X,
  ZoomIn,
  ZoomOut,
} from "lucide-react";
import { type PointerEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { MAIN_CONTENT_ID } from "@/components/chrome/SkipLink";
import { ApiError, resetIdentityEpoch } from "@/lib/api";
import { displayString } from "@/lib/display";
import { useDocumentTitle } from "@/lib/documentTitle";
import { restoreMedia } from "@/lib/graphql";
import type { EntityFieldInfo, GenericMediaInfo } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { AddToCollectionDialog } from "../components/AddToCollectionDialog";
import { NotAvailable } from "../components/NotAvailable";
import { ViewerFilmstrip } from "../components/ViewerFilmstrip";
import { artworkBucketURL } from "../lib/artwork";
import {
  clampZoom,
  fetchDirectStream,
  filmstripWindow,
  isClipClass,
  isImageClass,
  nextRotation,
  nextZoom,
  setMediaFavorite,
  setMediaHidden,
  setMediaRotation,
  trashMedia,
  trashStepTarget,
  viewerNeighbours,
} from "../lib/imageViewer";
import { mediaPath } from "../lib/mediaAddress";
import { fetchMedia, fetchMediaDetailFields } from "../lib/mediaDetail";
import { createHold, type HoldGesture, motionPartOf } from "../lib/motionPart";
import { endPlayback, isRevealTerminalStatus } from "../lib/playback";
import { useCanonicalMediaAddress, useMediaAddress } from "../lib/useCanonicalMediaAddress";
import { useMotionPlayback } from "../lib/useMotionPlayback";
import "./image-viewer.css";
import { fieldDisplayValue, viewerFacingFields } from "../lib/viewerFields";
import {
  navTitleFor,
  type PlayerNavState,
  type PlayQueueItem,
  readPlayerNavState,
  withQueueClasses,
} from "../lib/watchQueue";

// The web image viewer (/view/:address, CORE-0542, photos design §3.1 W3).
// It shows the poster derivative at once and fetches the original through the
// image playback posture (a direct stream) on the first zoom; the original
// replaces the derivative only once it has decoded, so a RAW or HEIC original
// the browser cannot draw leaves the derivative up with a notice. Prev and
// next, swipes and the filmstrip step through the images and camera-roll clips
// of the queue the opening card carried (CORE-2978); a clip plays muted and
// inline from its direct stream (CORE-2977). On a manager device, Delete moves
// the item to the server trash and offers Undo, and Rotate (R) saves a quarter
// turn as the photo's orientation override (CORE-2991). The chrome (bar, step buttons,
// filmstrip) hides when the pointer goes idle; show and hide are plain CSS,
// with no transition (effects come only from Oscillux).

type Loaded = { id: string; media: GenericMediaInfo | null };
type Original = { id: string; url: string; state: "loading" | "ready" | "failed" };
type Toast = {
  kind: "trashed" | "trashFailed" | "restoreFailed" | "rotateFailed";
  id: string;
  title: string;
  /** The queue as it was before the trash, which Undo puts back. */
  queue?: PlayQueueItem[];
};

type Turn = {
  id: string;
  value: number;
  derived: number;
  slots?: Record<string, string>;
};

const SWIPE_PX = 48;
const PAN_PX = 64;
const CHROME_IDLE_MS = 3000;
const TOAST_MS = 8000;

export function ImageViewerPage() {
  const t = useT();
  const locale = useDisplayLocale();
  const navigate = useNavigate();
  const location = useLocation();
  const identity = useViewerIdentity();
  const { revealed, isManager } = useSession();
  const { id: mediaId } = useMediaAddress();
  const navState = useMemo(
    () => readPlayerNavState(location.state, identity),
    [location.state, identity],
  );
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [failed, setFailed] = useState(false);
  const [favorite, setFavorite] = useState<{ id: string; value: boolean } | null>(null);
  // Items whose favourite change is in flight: a second toggle waits for the first.
  const [favoritePending, setFavoritePending] = useState<ReadonlySet<string>>(() => new Set());
  const favoriteInFlight = useRef(new Set<string>());
  // The unlocked viewer's Hidden flag for the item on screen (CORE-3804).
  const [hiddenState, setHiddenState] = useState<{ id: string; value: boolean } | null>(null);
  const [hiddenPending, setHiddenPending] = useState<string | null>(null);
  const [original, setOriginal] = useState<Original | null>(null);
  const [scale, setScale] = useState(1);
  const [offset, setOffset] = useState({ x: 0, y: 0 });
  // A look-only quarter turn, for a device that cannot save one.
  const [rotation, setRotation] = useState(0);
  // A saved orientation override (CORE-2991) for the item it was made on: the
  // stored turn, the turn the shown derivative was rendered with, and the
  // artwork slots the server re-derived.
  const [turn, setTurn] = useState<Turn | null>(null);
  const rotating = useRef(false);
  const [infoOpen, setInfoOpen] = useState(false);
  // The Add to collection dialog, for the item it was opened on.
  const [addingTo, setAddingTo] = useState<string | null>(null);
  const [fields, setFields] = useState<{ id: string; list: EntityFieldInfo[] } | null>(null);
  const drag = useRef<{ x: number; y: number; ox: number; oy: number; moved: boolean } | null>(
    null,
  );
  // The direction of the last step, so a neighbour that turns out not to be an
  // image is stepped over instead of opened in the player.
  const stepping = useRef<"previous" | "next" | null>(null);
  const [terminal, setTerminal] = useState(false);
  // Classes the filmstrip learned for queue items that did not carry one.
  const [learned, setLearned] = useState<Record<string, string>>({});
  // Items trashed during this visit, left out of stepping until restored.
  const [removed, setRemoved] = useState<ReadonlySet<string>>(() => new Set());
  const removedRef = useRef<ReadonlySet<string>>(removed);
  // False once the viewer has gone, so a late trash or restore does not reopen it.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [toast, setToast] = useState<Toast | null>(null);
  // A trash or restore in flight: one at a time, and no stepping meanwhile, so
  // the queue carried in history always matches what the server holds.
  const trashing = useRef(false);
  const streamRequest = useRef(0);
  const streamItem = useRef<string | undefined>(undefined);
  const [clipPlaying, setClipPlaying] = useState(false);
  const video = useRef<HTMLVideoElement | null>(null);
  const [chromeIdle, setChromeIdle] = useState(false);
  const [overChrome, setOverChrome] = useState(false);
  const idleTimer = useRef<number | undefined>(undefined);
  const currentId = useRef(mediaId);
  currentId.current = mediaId;

  const media = loaded && loaded.id === mediaId ? loaded.media : null;
  const resolved = !!loaded && loaded.id === mediaId;

  useEffect(() => {
    if (!mediaId) return;
    const controller = new AbortController();
    setFailed(false);
    fetchMedia(mediaId, controller.signal).then(
      (info) => {
        if (!controller.signal.aborted) setLoaded({ id: mediaId, media: info });
      },
      () => {
        if (!controller.signal.aborted) setFailed(true);
      },
    );
    return () => controller.abort();
  }, [mediaId]);

  // A new item opens fitted, upright and on its derivative.
  useEffect(() => {
    if (!mediaId) return;
    setScale(1);
    setOffset({ x: 0, y: 0 });
    setRotation(0);
    setClipPlaying(false);
    // Leaving an item drops its stream, which ends its playback session, and
    // supersedes a stream request still in flight.
    if (streamItem.current !== mediaId) {
      streamItem.current = mediaId;
      streamRequest.current += 1;
      setOriginal((current) => (current && current.id !== mediaId ? null : current));
    }
  }, [mediaId]);

  const queue = useMemo(
    () => (navState.queue ? withQueueClasses(navState.queue, learned) : undefined),
    [navState.queue, learned],
  );
  const { items, index, previous, next, position, total } = viewerNeighbours(
    queue,
    mediaId ?? "",
    removed,
  );
  const trashedHere = !!mediaId && removed.has(mediaId);
  // A clip is viewable here only as part of the viewer's queue; a video opened
  // at /view on its own belongs to the player.
  const clip = !!media && isClipClass(media.mediaClass) && (index >= 0 || trashedHere);
  const viewable = !!media && (isImageClass(media.mediaClass) || clip);
  // A Live Photo still plays its paired motion clip on a press-and-hold or
  // from the LIVE badge (CORE-2987).
  const motionPart = clip ? null : motionPartOf(media);
  const motion = useMotionPlayback(mediaId ?? undefined, motionPart);
  const motionRef = useRef(motion);
  motionRef.current = motion;
  const hold = useRef<HoldGesture | null>(null);
  hold.current ??= createHold(() => motionRef.current.play());

  useDocumentTitle(revealed ? null : media?.title || "", t("brand"));
  useCanonicalMediaAddress("view", media, viewable);

  // An item the server classes as something else plays where it belongs.
  const wrongClass = !!media && !viewable;
  const stateFor = useCallback(
    (title: string, base = navState.queue): PlayerNavState => {
      const state: PlayerNavState = { title: navTitleFor(identity, title) };
      if (base && navState.queueIdentity) {
        // Trashed items leave the carried queue too, so a reload does not bring them back.
        const gone = removedRef.current;
        state.queue = gone.size ? base.filter((item) => !gone.has(item.id)) : base;
        state.queueIdentity = navState.queueIdentity;
        if (navState.catalogKey) state.catalogKey = navState.catalogKey;
      }
      return state;
    },
    [navState.queue, navState.queueIdentity, navState.catalogKey, identity],
  );
  const step = useCallback(
    (target: PlayQueueItem | undefined, direction: "previous" | "next") => {
      if (!target || trashing.current) return;
      stepping.current = direction;
      navigate(mediaPath("view", target.id), { replace: true, state: stateFor(target.title) });
    },
    [navigate, stateFor],
  );
  const jump = useCallback(
    (target: PlayQueueItem) => {
      const from = items.findIndex((item) => item.id === mediaId);
      const to = items.findIndex((item) => item.id === target.id);
      step(target, to < from ? "previous" : "next");
    },
    [items, mediaId, step],
  );
  const learnClass = useCallback((id: string, mediaClass: string) => {
    setLearned((current) => (current[id] ? current : { ...current, [id]: mediaClass }));
  }, []);
  useEffect(() => {
    if (media && !wrongClass) stepping.current = null;
  }, [media, wrongClass]);
  useEffect(() => {
    if (!wrongClass || !mediaId) return;
    const direction = stepping.current;
    if (direction) {
      // Stepped onto an unclassified clip: keep going, or turn back at the end.
      const onward = direction === "next" ? next : previous;
      const back = direction === "next" ? previous : next;
      if (onward) step(onward, direction);
      else step(back, direction === "next" ? "previous" : "next");
      return;
    }
    navigate(mediaPath("watch", mediaId), { replace: true, state: location.state });
  }, [wrongClass, mediaId, navigate, location.state, next, previous, step]);

  // The original's stream is a playback session on the server: close it when
  // the viewer leaves this item.
  const originalID = original?.id;
  useEffect(() => {
    if (!originalID) return;
    return () => endPlayback(originalID);
  }, [originalID]);

  const ensureOriginal = useCallback(() => {
    if (!mediaId || !media || (original && original.id === mediaId)) return;
    const id = mediaId;
    const request = ++streamRequest.current;
    setOriginal({ id, url: "", state: "loading" });
    fetchDirectStream(id, media.mediaClass || "image").then(
      (url) => {
        if (request !== streamRequest.current) {
          // Superseded. If the viewer also left the item, the session this
          // request set up has no other owner to end it.
          if (currentId.current !== id) endPlayback(id);
          return;
        }
        setOriginal((current) =>
          current?.id === id ? { id, url, state: url ? "loading" : "failed" } : current,
        );
      },
      (err) => {
        if (request !== streamRequest.current) return;
        if (err instanceof ApiError && isRevealTerminalStatus(err.status)) {
          // The server ended the revealed identity: drop the image, reset once.
          setTerminal(true);
          resetIdentityEpoch();
        }
        setOriginal((current) => (current?.id === id ? { id, url: "", state: "failed" } : current));
      },
    );
  }, [media, mediaId, original]);

  // A clip loads its stream on arrival and starts muted.
  useEffect(() => {
    if (clip) ensureOriginal();
  }, [clip, ensureOriginal]);

  const toggleClip = useCallback(() => {
    const element = video.current;
    if (!element) return;
    if (element.paused) element.play()?.catch(() => setClipPlaying(false));
    else element.pause();
  }, []);

  const zoomTo = useCallback(
    (next: number) => {
      if (clip) return;
      const clamped = clampZoom(next);
      setScale(clamped);
      if (clamped === 1) setOffset({ x: 0, y: 0 });
      else ensureOriginal();
    },
    [clip, ensureOriginal],
  );

  const close = useCallback(() => {
    // React Router numbers its history entries; idx 0 is where the app was
    // loaded (a replaced shared link included), so there is nothing to go back to.
    const idx = (window.history.state as { idx?: number } | null)?.idx ?? 0;
    if (idx > 0) navigate(-1);
    else navigate("/", { replace: true });
  }, [navigate]);

  const favorited = favorite && favorite.id === mediaId ? favorite.value : !!media?.favorited;
  const toggleFavorite = useCallback(() => {
    if (!mediaId || !media || favoriteInFlight.current.has(mediaId)) return;
    const id = mediaId;
    const wanted = !favorited;
    favoriteInFlight.current.add(id);
    setFavoritePending(new Set(favoriteInFlight.current));
    setFavorite({ id, value: wanted });
    setMediaFavorite(id, wanted)
      .then(
        (stored) =>
          setFavorite((current) => (current?.id === id ? { id, value: stored } : current)),
        () => setFavorite((current) => (current?.id === id ? { id, value: !wanted } : current)),
      )
      .finally(() => {
        favoriteInFlight.current.delete(id);
        setFavoritePending(new Set(favoriteInFlight.current));
      });
  }, [favorited, media, mediaId]);

  // Rotate: on a manager device the turn is saved as the photo's orientation
  // override (CORE-2991) and the server re-derives the preview and thumbnails;
  // the original file is never rewritten. Elsewhere it only turns the view.
  const loadedTurn = media?.rotation ?? 0;
  const storedTurn = useMemo<Omit<Turn, "id">>(
    () => (turn && turn.id === mediaId ? turn : { value: loadedTurn, derived: loadedTurn }),
    [loadedTurn, mediaId, turn],
  );
  const rotate = useCallback(() => {
    if (clip) return;
    if (!isManager || !mediaId || !media) {
      setRotation((value) => nextRotation(value));
      return;
    }
    if (rotating.current || removedRef.current.has(mediaId)) return;
    const id = mediaId;
    const before = storedTurn;
    const shownPoster = before.slots?.poster ?? media.artworkSlots?.poster;
    const wanted = nextRotation(before.value);
    rotating.current = true;
    setTurn({ ...before, id, value: wanted });
    setMediaRotation(id, wanted)
      .then(
        ({ rotation: stored, artworkSlots }) => {
          // A changed poster URL means the server re-derived with the new turn.
          const rederived = !!artworkSlots.poster && artworkSlots.poster !== shownPoster;
          setTurn((current) =>
            current?.id === id
              ? rederived
                ? { id, value: stored, derived: stored, slots: artworkSlots }
                : { ...current, value: stored }
              : current,
          );
        },
        () => {
          setTurn((current) => (current?.id === id ? { ...before, id } : current));
          if (mounted.current) setToast({ kind: "rotateFailed", id, title: media.title || "" });
        },
      )
      .finally(() => {
        rotating.current = false;
      });
  }, [clip, isManager, media, mediaId, storedTurn]);
  // Hide (CORE-3804): only an unlocked session can hide a photo from every
  // other Profile or bring it back; the server refuses anyone else. The stored
  // answer wins; a failed write leaves the shown state as it was.
  const hiddenHere =
    hiddenState && hiddenState.id === mediaId ? hiddenState.value : !!media?.hidden;
  const toggleHidden = useCallback(() => {
    if (!mediaId || !media || !revealed || hiddenPending) return;
    const id = mediaId;
    setHiddenPending(id);
    setMediaHidden(id, !hiddenHere)
      .then(
        (stored) => setHiddenState({ id, value: stored }),
        () => {},
      )
      .finally(() => setHiddenPending(null));
  }, [hiddenHere, hiddenPending, media, mediaId, revealed]);

  // Trash (manager role, as the trashMedia mutation is): move the item to the
  // server trash, step on, and offer Undo.
  const canTrash = isManager;
  const trash = useCallback(() => {
    if (!canTrash || !mediaId || !media || trashing.current || removedRef.current.has(mediaId)) {
      return;
    }
    const id = mediaId;
    const title = media.title || "";
    const before = navState.queue;
    const after = trashStepTarget(items, index);
    trashing.current = true;
    trashMedia(id).then(
      () => {
        if (!mounted.current) return;
        removedRef.current = new Set(removedRef.current).add(id);
        setRemoved(removedRef.current);
        setToast({ kind: "trashed", id, title, queue: before });
        // With nothing left to step to, the viewer stays on the trashed
        // item until its Undo toast goes, then closes.
        trashing.current = false;
        if (currentId.current === id && after) step(after.target, after.direction);
      },
      () => {
        trashing.current = false;
        if (mounted.current) setToast({ kind: "trashFailed", id, title });
      },
    );
  }, [canTrash, index, items, media, mediaId, navState.queue, step]);

  const undoTrash = useCallback(
    (entry: Toast) => {
      if (trashing.current) return;
      trashing.current = true;
      setToast(null);
      restoreMedia(entry.id).then(
        () => {
          trashing.current = false;
          if (!mounted.current) return;
          const left = new Set(removedRef.current);
          left.delete(entry.id);
          removedRef.current = left;
          setRemoved(left);
          stepping.current = null;
          navigate(mediaPath("view", entry.id), {
            replace: true,
            state: stateFor(entry.title, entry.queue ?? navState.queue),
          });
        },
        () => {
          trashing.current = false;
          if (mounted.current) setToast({ ...entry, kind: "restoreFailed" });
        },
      );
    },
    [navigate, navState.queue, stateFor],
  );

  // Dismissing the toast of a trashed item the viewer is still on (the last
  // one) closes the viewer.
  const dismissToast = useCallback(() => {
    setToast(null);
    if (
      (toast?.kind === "trashed" || toast?.kind === "restoreFailed") &&
      toast.id === currentId.current &&
      removedRef.current.has(toast.id)
    ) {
      close();
    }
  }, [close, toast]);

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(dismissToast, TOAST_MS);
    return () => window.clearTimeout(timer);
  }, [toast, dismissToast]);

  // The chrome hides after the pointer has been idle, and any pointer move or
  // key brings it back.
  const wakeChrome = useCallback(() => {
    setChromeIdle(false);
    window.clearTimeout(idleTimer.current);
    idleTimer.current = window.setTimeout(() => setChromeIdle(true), CHROME_IDLE_MS);
  }, []);
  useEffect(() => {
    wakeChrome();
    return () => window.clearTimeout(idleTimer.current);
  }, [wakeChrome]);
  const chromeHidden = chromeIdle && !overChrome && !infoOpen && !toast && !addingTo;

  useEffect(() => {
    if (!infoOpen || !mediaId || fields?.id === mediaId) return;
    const controller = new AbortController();
    fetchMediaDetailFields(mediaId, controller.signal).then(
      (list) => {
        if (!controller.signal.aborted) setFields({ id: mediaId, list });
      },
      () => {
        if (!controller.signal.aborted) setFields({ id: mediaId, list: [] });
      },
    );
    return () => controller.abort();
  }, [infoOpen, mediaId, fields?.id]);

  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      wakeChrome();
      // The dialog owns the keyboard while it is open.
      if (addingTo) return;
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, textarea, select, [contenteditable='true']")) return;
      switch (event.key) {
        case " ":
          // Space on a focused control presses it; elsewhere it plays a clip.
          if (!clip || target?.closest("button, a")) return;
          toggleClip();
          break;
        case "Delete":
        case "Backspace":
          if (!canTrash) return;
          // A held key does not trash item after item.
          if (!event.repeat) trash();
          break;
        case "ArrowLeft":
        case "ArrowRight":
        case "ArrowUp":
        case "ArrowDown": {
          const horizontal = event.key === "ArrowLeft" || event.key === "ArrowRight";
          if (scale > 1) {
            // Zoomed in, the arrows pan the image instead of stepping.
            const sign = event.key === "ArrowLeft" || event.key === "ArrowUp" ? 1 : -1;
            setOffset((o) =>
              horizontal ? { x: o.x + sign * PAN_PX, y: o.y } : { x: o.x, y: o.y + sign * PAN_PX },
            );
          } else if (event.key === "ArrowLeft") step(previous, "previous");
          else if (event.key === "ArrowRight") step(next, "next");
          else return;
          break;
        }
        case "z":
        case "Z":
        case "+":
        case "=":
          zoomTo(nextZoom(scale));
          break;
        case "0":
          zoomTo(1);
          setRotation(0);
          break;
        case "r":
        case "R":
          rotate();
          break;
        case "f":
        case "F":
          toggleFavorite();
          break;
        case "i":
        case "I":
          setInfoOpen((open) => !open);
          break;
        case "Escape":
          if (infoOpen) setInfoOpen(false);
          else close();
          break;
        default:
          return;
      }
      event.preventDefault();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [
    addingTo,
    canTrash,
    clip,
    close,
    infoOpen,
    next,
    previous,
    rotate,
    scale,
    step,
    toggleClip,
    toggleFavorite,
    trash,
    wakeChrome,
    zoomTo,
  ]);

  function onPointerDown(event: PointerEvent<HTMLDivElement>) {
    // A press on a stage control stays a click on that control.
    if ((event.target as HTMLElement | null)?.closest("button")) return;
    drag.current = { x: event.clientX, y: event.clientY, ox: offset.x, oy: offset.y, moved: false };
    event.currentTarget.setPointerCapture?.(event.pointerId);
    if (motionPart && scale === 1) {
      motion.prepare();
      hold.current?.press(event.clientX, event.clientY);
    }
  }
  function onPointerMove(event: PointerEvent<HTMLDivElement>) {
    hold.current?.move(event.clientX, event.clientY);
    const start = drag.current;
    if (!start) return;
    const dx = event.clientX - start.x;
    const dy = event.clientY - start.y;
    if (Math.abs(dx) > 4 || Math.abs(dy) > 4) start.moved = true;
    if (scale > 1) setOffset({ x: start.ox + dx, y: start.oy + dy });
  }
  function onPointerUp(event: PointerEvent<HTMLDivElement>) {
    const start = drag.current;
    drag.current = null;
    // A hold that played the motion clip ends it on release, never a swipe.
    if (hold.current?.release()) {
      motion.stop();
      return;
    }
    if (!start || scale > 1) return;
    const dx = event.clientX - start.x;
    if (Math.abs(dx) >= SWIPE_PX && Math.abs(dx) > Math.abs(event.clientY - start.y)) {
      if (dx < 0) step(next, "next");
      else step(previous, "previous");
    }
  }

  if (mediaId === "" || terminal || (resolved && !media)) {
    return (
      <main
        id={MAIN_CONTENT_ID}
        className="bf-image-viewer flex min-h-screen items-center justify-center"
      >
        <NotAvailable />
      </main>
    );
  }

  const slots = storedTurn.slots ?? media?.artworkSlots ?? {};
  const poster = slots.poster || slots.thumb || "";
  const derivative = poster ? artworkBucketURL(poster, "w1280") : "";
  const originalHere = original && original.id === mediaId ? original : null;
  const showOriginal = originalHere?.state === "ready";
  // The original is drawn as stored, so it takes the whole saved turn; the
  // derivative already carries the turn it was rendered with.
  const savedTurn = showOriginal ? storedTurn.value : storedTurn.value - storedTurn.derived;
  const frameTurn = (((rotation + savedTurn) % 360) + 360) % 360;
  const title = media?.title || "";
  const shownFields =
    fields && fields.id === mediaId
      ? viewerFacingFields(fields.list, { title: media?.title, year: media?.year })
      : null;
  const strip = filmstripWindow(items, index);
  const clipFailed = clip && originalHere?.state === "failed";

  return (
    <main
      id={MAIN_CONTENT_ID}
      className="bf-image-viewer"
      aria-label={t("imageViewerRegion")}
      data-zoomed={scale > 1 ? "true" : undefined}
      data-chrome={chromeHidden ? "hidden" : undefined}
      onPointerMove={wakeChrome}
    >
      <header
        className="bf-image-viewer-bar"
        onPointerEnter={() => setOverChrome(true)}
        onPointerLeave={() => setOverChrome(false)}
      >
        <button
          type="button"
          className="bf-image-viewer-button"
          onClick={close}
          aria-label={t("imageViewerClose")}
        >
          <X aria-hidden />
        </button>
        <div className="bf-image-viewer-title">
          <h1>{title}</h1>
          {total > 1 && (
            <p>{t("imageViewerPosition", { position: String(position), total: String(total) })}</p>
          )}
        </div>
        {clip ? (
          <button
            type="button"
            className="bf-image-viewer-button"
            onClick={toggleClip}
            disabled={originalHere?.state !== "ready"}
            aria-label={t(clipPlaying ? "imageViewerPause" : "imageViewerPlay")}
          >
            {clipPlaying ? <Pause aria-hidden /> : <Play aria-hidden />}
          </button>
        ) : (
          <>
            <button
              type="button"
              className="bf-image-viewer-button"
              onClick={() => zoomTo(scale > 1 ? 1 : nextZoom(scale))}
              aria-label={t(scale > 1 ? "imageViewerZoomReset" : "imageViewerZoomIn")}
            >
              {scale > 1 ? <ZoomOut aria-hidden /> : <ZoomIn aria-hidden />}
            </button>
            <button
              type="button"
              className="bf-image-viewer-button"
              onClick={rotate}
              disabled={!!media && trashedHere}
              aria-label={t("imageViewerRotate")}
            >
              <RotateCw aria-hidden />
            </button>
          </>
        )}
        {isManager && (
          <button
            type="button"
            className="bf-image-viewer-button"
            onClick={() => setAddingTo(mediaId ?? null)}
            disabled={!media || trashedHere}
            aria-label={t("imageViewerAddToCollection")}
          >
            <FolderPlus aria-hidden />
          </button>
        )}
        {canTrash && (
          <button
            type="button"
            className="bf-image-viewer-button"
            onClick={trash}
            disabled={!media || trashedHere}
            aria-label={t("imageViewerTrash")}
          >
            <Trash2 aria-hidden />
          </button>
        )}
        {revealed && (
          <button
            type="button"
            className="bf-image-viewer-button"
            onClick={toggleHidden}
            disabled={!media || hiddenPending !== null}
            aria-pressed={hiddenHere}
            aria-label={t(hiddenHere ? "imageViewerUnhide" : "imageViewerHide")}
          >
            <EyeOff aria-hidden />
          </button>
        )}
        <button
          type="button"
          className="bf-image-viewer-button"
          onClick={toggleFavorite}
          disabled={!media || favoritePending.has(mediaId ?? "")}
          aria-pressed={favorited}
          aria-label={t(favorited ? "imageViewerUnfavorite" : "imageViewerFavorite")}
        >
          <Heart aria-hidden fill={favorited ? "currentColor" : "none"} />
        </button>
        <button
          type="button"
          className="bf-image-viewer-button"
          onClick={() => setInfoOpen((open) => !open)}
          aria-pressed={infoOpen}
          aria-label={t("imageViewerInfo")}
        >
          <Info aria-hidden />
        </button>
      </header>

      <div className="bf-image-viewer-body">
        <div
          className="bf-image-viewer-stage"
          data-testid="image-viewer-stage"
          data-live={motionPart ? "" : undefined}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={() => {
            drag.current = null;
            if (hold.current?.release()) motion.stop();
          }}
          onDoubleClick={() => zoomTo(scale > 1 ? 1 : 2)}
          onWheel={(event) => {
            if (event.deltaY === 0) return;
            zoomTo(scale * (event.deltaY < 0 ? 1.25 : 0.8));
          }}
        >
          <div
            className="bf-image-viewer-frame"
            style={{
              transform: `translate(${offset.x}px, ${offset.y}px) scale(${scale}) rotate(${frameTurn}deg)`,
            }}
          >
            {derivative && !showOriginal && (
              <img key={derivative} src={derivative} alt={title} draggable={false} />
            )}
            {motion.playing && motion.url && (
              <video
                key={motion.url}
                className="bf-image-viewer-motion"
                src={motion.url}
                aria-hidden
                muted
                playsInline
                autoPlay
                onPlaying={(event) => {
                  event.currentTarget.dataset.playing = "";
                }}
                onEnded={motion.stop}
                onError={motion.stop}
              />
            )}
            {clip && originalHere?.url && originalHere.state !== "failed" && (
              <video
                key={originalHere.url}
                ref={video}
                src={originalHere.url}
                aria-label={title}
                hidden={!showOriginal}
                muted
                playsInline
                autoPlay
                data-original="true"
                onPlay={() => setClipPlaying(true)}
                onPause={() => setClipPlaying(false)}
                onEnded={() => setClipPlaying(false)}
                onLoadedData={() =>
                  setOriginal((current) =>
                    current?.url === originalHere.url ? { ...current, state: "ready" } : current,
                  )
                }
                onError={() =>
                  setOriginal((current) =>
                    current?.url === originalHere.url ? { ...current, state: "failed" } : current,
                  )
                }
              />
            )}
            {!clip && originalHere?.url && originalHere.state !== "failed" && (
              <img
                key={originalHere.url}
                src={originalHere.url}
                alt={showOriginal ? title : ""}
                hidden={!showOriginal}
                draggable={false}
                data-original="true"
                onLoad={() =>
                  setOriginal((current) =>
                    current?.url === originalHere.url ? { ...current, state: "ready" } : current,
                  )
                }
                onError={() =>
                  setOriginal((current) =>
                    current?.url === originalHere.url ? { ...current, state: "failed" } : current,
                  )
                }
              />
            )}
            {media && !derivative && !showOriginal && (
              <ImageIcon
                aria-hidden
                data-glyph="image"
                strokeWidth={1.25}
                className="bf-image-viewer-glyph"
              />
            )}
          </div>
          {(!resolved ||
            ((scale > 1 || clip) && (!originalHere || originalHere.state === "loading"))) &&
            !failed && (
              <div className="bf-image-viewer-status" role="status">
                <LoaderCircle aria-hidden className="size-6 animate-spin" />
                <span className="sr-only">{t("imageViewerLoading")}</span>
              </div>
            )}
          {clipFailed ? (
            <div className="bf-image-viewer-notice" role="status">
              <p>{t("imageViewerClipUnavailable")}</p>
              <button
                type="button"
                className="bf-image-viewer-text-button"
                onClick={() =>
                  navigate(mediaPath("watch", mediaId ?? ""), { state: location.state })
                }
              >
                {t("imageViewerOpenInPlayer")}
              </button>
            </div>
          ) : (
            (failed || originalHere?.state === "failed") && (
              <p className="bf-image-viewer-notice" role="status">
                {t("imageViewerOriginalUnavailable")}
              </p>
            )
          )}
          {motionPart && (
            <button
              type="button"
              className="bf-image-viewer-button bf-image-viewer-live"
              aria-pressed={motion.playing}
              aria-label={t("imageViewerPlayLive")}
              onClick={() => (motion.playing ? motion.stop() : motion.play())}
            >
              <CircleDot aria-hidden />
              <span aria-hidden>{t("imageViewerLive")}</span>
            </button>
          )}
          {previous && (
            <button
              type="button"
              className="bf-image-viewer-button bf-image-viewer-step"
              data-side="previous"
              onClick={() => step(previous, "previous")}
              aria-label={t("imageViewerPrevious")}
            >
              <ChevronLeft aria-hidden />
            </button>
          )}
          {next && (
            <button
              type="button"
              className="bf-image-viewer-button bf-image-viewer-step"
              data-side="next"
              onClick={() => step(next, "next")}
              aria-label={t("imageViewerNext")}
            >
              <ChevronRight aria-hidden />
            </button>
          )}
          {strip.length > 1 && (
            <div
              className="bf-image-viewer-filmstrip-dock"
              onPointerEnter={() => setOverChrome(true)}
              onPointerLeave={() => setOverChrome(false)}
              onPointerDown={(event) => event.stopPropagation()}
            >
              <ViewerFilmstrip
                items={strip}
                currentId={mediaId ?? ""}
                onSelect={jump}
                onClass={learnClass}
              />
            </div>
          )}
        </div>

        {infoOpen && (
          <aside className="bf-image-viewer-info" aria-label={t("imageViewerInfo")}>
            <h2>{title}</h2>
            <dl>
              {media?.year ? (
                <div className="contents">
                  <dt>{t("itemMetadataYear")}</dt>
                  <dd>{media.year}</dd>
                </div>
              ) : null}
              {shownFields?.map((field, i) => (
                <div key={`${field.name}-${i}`} className="contents">
                  <dt>{displayString(field.label, locale)}</dt>
                  <dd>{fieldDisplayValue(field, locale)}</dd>
                </div>
              ))}
            </dl>
            {media?.summary && <p>{media.summary}</p>}
          </aside>
        )}
      </div>

      {addingTo && (
        <AddToCollectionDialog mediaID={addingTo} title={title} onClose={() => setAddingTo(null)} />
      )}

      {toast && (
        <div className="bf-image-viewer-toast" role="status">
          <p>
            {t(
              toast.kind === "trashed"
                ? "imageViewerTrashed"
                : toast.kind === "trashFailed"
                  ? "imageViewerTrashFailed"
                  : toast.kind === "rotateFailed"
                    ? "imageViewerRotateFailed"
                    : "imageViewerRestoreFailed",
            )}
          </p>
          {toast.kind === "trashed" && (
            <button
              type="button"
              className="bf-image-viewer-text-button"
              onClick={() => undoTrash(toast)}
            >
              {t("imageViewerUndo")}
            </button>
          )}
          <button
            type="button"
            className="bf-image-viewer-button"
            onClick={dismissToast}
            aria-label={t("imageViewerDismiss")}
          >
            <X aria-hidden />
          </button>
        </div>
      )}
    </main>
  );
}

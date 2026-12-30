import { AlertCircle, LoaderCircle, Mic } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate, useNavigationType } from "react-router";
import { MAIN_CONTENT_ID, SkipLink } from "@/components/chrome/SkipLink";
import { Button } from "@/components/ui/button";
import { getExpectedProfile, getIdentityEpochSignal } from "@/lib/api";
import { local } from "@/lib/circleDirectory";
import { displayString } from "@/lib/display";
import { useDocumentTitle } from "@/lib/documentTitle";
import {
  fetchClientPrefs,
  fetchMedia,
  fetchMediaForEntity,
  fetchMemberOrder,
  fetchPlaybackAdjustmentRanges,
  fetchPrePlayQueue,
  setClientPref,
} from "@/lib/graphql";
import { fetchMediaRows } from "@/lib/graphql/browse";
import type {
  ClientPref,
  GenericMediaInfo,
  MediaCredit,
  PlaybackAdjustmentRanges,
  PrePlayItem,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { useManifest } from "@/lib/sessionContext";
import { ExtensionRequestControl } from "../components/ExtensionRequestControl";
import { RadioTuning } from "../components/StartRadio";
import {
  addBookmark,
  type Bookmark,
  bookmarksFor,
  bookmarksKey,
  encodeBookmarks,
  removeBookmark,
} from "../lib/bookmarks";
import { mediaPath } from "../lib/mediaAddress";
import {
  beginQueueAdvance,
  convertCatalogAndApplyEdit,
  currentEditSeq,
  editServerQueue,
  hasPendingQueueEdits,
  MUSIC_QUEUE_PARAM,
  type MusicQueueRow,
  playableMusic,
  type QueueIdentity,
  setServerQueueMode,
  upcomingPlayableIDs,
  useHasPendingQueueEdits,
  useMusicQueue,
  waitForPendingQueueEdits,
} from "../lib/musicQueue";
import {
  type AudioQuality,
  adjustmentApplied,
  hasPicture,
  isComposedPictureServed,
  type PlaybackInfo,
  type PlaybackNext,
  type PlaybackStream,
  prewarmPlayback,
  sameAdjustment,
  songSecondsPerStreamSecond,
} from "../lib/playback";
import { type PlayerSpecFacts, playerSpecFor, renderPlayerSpec } from "../lib/playerSpec";
import {
  leavePlayQueue,
  playQueueHandle,
  playQueueHolds,
  playQueueMediaClass,
  previousInPlayQueue,
  readAllPlayQueueItems,
  snapshotAudioQueue,
} from "../lib/playQueue";
import {
  type ContainerSkipEdge,
  containerSkipKey,
  containerSpeedKey,
  encodeBool,
  encodeGaplessPlayback,
  loadStoredSkipInterval,
  mediaSpeedKey,
  PREF_KEYS,
  resolvePreferences,
  resolveSkipIntervals,
  type SkipDirection,
  type SkipInterval,
  saveStoredSkipInterval,
  skipIntervalOverrideKey,
  skipIntervalOverrideValue,
} from "../lib/preferences";
import { radioNeedsTopUp, recordEarlySkip, topUpRadio, useActiveRadio } from "../lib/radio";
import { sequencePosition } from "../lib/relationOrder";
import { noteAutoAdvance } from "../lib/stillWatching";
import {
  encodeSubtitleAppearance,
  resolveSubtitleAppearance,
  SUBTITLE_APPEARANCE_KEYS,
  type SubtitleAppearanceField,
} from "../lib/subtitleAppearance";
import { albumTrackRows, audioQueue, isAudioListing } from "../lib/trackList";
import { episodeCreditsRanges, playableUpNext, playbackDurationSeconds } from "../lib/transport";
import { useCanonicalMediaAddress, useMediaAddress } from "../lib/useCanonicalMediaAddress";
import { readVersionChoice, writeVersionChoice } from "../lib/versionChoice";
import {
  consumeStagedPlayNext,
  fullCatalogQueueFor,
  insertQueueNext,
  listsPlaysAlone,
  MAX_QUEUE,
  navTitleState,
  type PlayQueueItem,
  pinActiveCatalogQueue,
  playQueueOf,
  type QueuePlacementAction,
  queueForPlaying,
  queueOfClass,
  readPlayerNavState,
  type StartTracks,
  setActivePlayingMediaID,
  setActivePlayNextHandler,
  withQueueClasses,
} from "../lib/watchQueue";
import { readWatchPartyIntent } from "../lib/watchTogether";
import { AudioStage } from "../player/AudioStage";
import {
  nextUnskippedIndex,
  resolveUnskippedNeighbours,
  useAlwaysSkipTracks,
} from "../player/alwaysSkip";
import { KaraokeControls } from "../player/KaraokeControls";
import { ListeningControls, type SleepChoice, SleepTimerMenu } from "../player/ListeningControls";
import { LyricsPanel } from "../player/LyricsPanel";
import {
  chapterSleep,
  clampSpeed,
  hasChapters,
  resolveContainerSkips,
  resolveSpeed,
  speedValue,
  storedSpeedValue,
} from "../player/listening";
import { MiniPlayer } from "../player/MiniPlayer";
import { NextInSequenceCard } from "../player/NextInSequenceCard";
import { NowPlayingDetails, type UpNextItem } from "../player/NowPlayingDetails";
import {
  DEFAULT_PLAY_MODES,
  effectiveShuffleMode,
  modesReorder,
  nextRepeat,
  nextShuffleMode,
  type PlayModes,
  pinNextInShuffleOrder,
  playOrder,
  type RepeatMode,
  readPlayModes,
  upcomingItems,
  writePlayModes,
} from "../player/nowPlaying";
import { type HostedPlayerProps, usePlayerHost, type WatchEntry } from "../player/PlayerHost";
import { PlayerTransport } from "../player/PlayerTransport";
import { PlayingNextCard } from "../player/PlayingNextCard";
import { PrePlayStage } from "../player/PrePlayStage";
import {
  clampPlayerLook,
  playerLookAttributes,
  resolvePlayerLibraryType,
  resolvePlayerLookCapabilities,
  usePlayerLook,
} from "../player/playerLook";
import { applyPlayerVolume } from "../player/playerVolume";
import { type AudioPlayStart, checkPrematureAudioEnded } from "../player/prematureAudioEnded";
import { SkippedOverlay } from "../player/SkippedOverlay";
import { useLocalRun, useSourceQueue } from "../player/SourceQueue";
import { StillWatchingPrompt } from "../player/StillWatchingPrompt";
import { cancelFadeAdvance, fadeAdvance, finishFadeAdvance } from "../player/trackFade";
import { UpNextCard } from "../player/UpNextCard";
import { UpNextDrawer } from "../player/UpNextDrawer";
import { useAmbientChoice, useAmbientIdle } from "../player/useAmbient";
import { type PartySeekAutoSkip, useAutoSkip } from "../player/useAutoSkip";
import { useCaptionLoad } from "../player/useCaptionLoad";
import { idleChromeClass, useChromeAutoHide } from "../player/useChromeAutoHide";
import { useChromeReserve } from "../player/useChromeReserve";
import {
  handBack,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  rejoinSkip,
  seekGapless,
  skipJoin,
  useGaplessAudio,
} from "../player/useGaplessAudio";
import {
  useContainerSkips,
  useLongPauseSkip,
  usePlaybackSpeed,
  useSleepTimer,
} from "../player/useListening";
import { useMediaLoading } from "../player/useMediaLoading";
import { useMediaSession } from "../player/useMediaSession";
import { usePlayer } from "../player/usePlayer";
import { hasOpenPlayerOverlay, toggleVideoPlayback } from "../player/usePlayerShortcuts";
import { usePlayingNext } from "../player/usePlayingNext";
import { useSequenceFinish } from "../player/useSequenceFinish";
import { useRemoteShare } from "../player/useShareLink";
import { useStillWatching } from "../player/useStillWatching";
import { useUpNext } from "../player/useUpNext";
import { useWakeLock } from "../player/useWakeLock";
import { useWatchParty } from "../player/useWatchParty";
import { WatchPartyPanel, WatchPartySyncIndicator } from "../player/WatchPartyPanel";
import {
  getPartyTransportEpoch,
  getWatchParty,
  watchPartyDefersUpNext,
} from "../player/watchPartyStore";

function hostTitleSelectionEpoch(): number | undefined {
  const { status, isHost } = getWatchParty();
  return status === "active" && isHost ? getPartyTransportEpoch() : undefined;
}

// A direct link has no card queue. Only infer one when the server's visible
// list has a single, strictly ordered video context. Never jump a locked row.
async function directVideoQueue(media: GenericMediaInfo, signal: AbortSignal) {
  if (media.mediaClass !== "video" || media.playsAlone || media.locked) return;
  const containers = media.credits?.filter((c) => c.archetype === "container");
  if (containers?.length !== 1) return;
  const { entityID, relation } = containers[0];
  if (!entityID || !relation) return;
  const items = await fetchMediaForEntity(entityID, signal);
  if (items.length < 2 || items.length > MAX_QUEUE || listsPlaysAlone(items)) return;
  const at = items.findIndex((item) => item.id === media.id);
  if (at < 0 || items[at].locked) return;
  // Card index is optional metadata. Require the actual relation positions
  // to agree with the entire visible list, including any locked boundaries.
  const rows = await fetchMemberOrder(entityID, relation, items.length, signal);
  if (rows.length !== items.length) return;
  let previous = -Infinity;
  for (const [i, item] of items.entries()) {
    const { media: member, sortOrder } = rows[i];
    if (
      item.kind !== "media" ||
      item.mediaClass !== "video" ||
      member?.id !== item.id ||
      sortOrder == null ||
      !Number.isSafeInteger(sortOrder) ||
      sortOrder <= previous
    )
      return;
    previous = sortOrder;
  }
  let start = at;
  let end = at + 1;
  while (start > 0 && !items[start - 1].locked) start--;
  while (end < items.length && !items[end].locked) end++;
  return playQueueOf(items.slice(start, end));
}

// The player (/watch/*), ported from the vanilla play() + player view
// (app.js / index.html). Negotiates playback-info, routes to direct play or
// hls.js, mounts the custom transport, reports progress, and surfaces the
// reveal-terminal / unavailable states with a Back-to-browse affordance. A
// relock while watching is a reveal-terminal state (ADR-0004): the engine
// blocks the stream and this page offers an honest Back control.
//
// The stage owns the idle chrome auto-hide (the transport fades while playback
// runs, reveals on any pointer/key/focus, never while paused or while a menu is
// open) and the Up Next countdown card (auto-advance to the server-issued next
// Media). Both are deferred-pass features layered over the core engine.
//
// Before the title starts, the page asks the server for its pre-play queue
// (CORE-1701) and plays those items first. A timestamped link (?t=) and an
// advance from the queue or Up Next go straight to the title.
//
// Under the viewer's player host (CORE-1633) the route hands the title to the
// host, which keeps the engine above the routes so an audio Media plays on in
// the docked mini player once the listener leaves; without a host (a bare
// route) the page mounts the player itself.
export function PlayerPage() {
  const t = useT();
  const location = useLocation();
  const navigate = useNavigate();
  const navigationType = useNavigationType();
  // A readable address (CORE-2329) or a bare ID: the token names the item.
  const { id: mediaId } = useMediaAddress();
  const host = usePlayerHost();
  const { titleSelectionEpoch, rejoiningPlayback } = useMemo(() => {
    // Catalog playback pushes an entry. Player advances replace it and carry
    // the selection explicitly. Back, Forward and reload restore playback.
    const state = location.state as { selectPartyTitle?: boolean } | null;
    const selectsTitle =
      navigationType !== "POP" && (state?.selectPartyTitle ?? navigationType === "PUSH");
    const titleSelectionEpoch = selectsTitle ? hostTitleSelectionEpoch() : undefined;
    return {
      titleSelectionEpoch,
      rejoiningPlayback: titleSelectionEpoch === undefined && getWatchParty().status === "active",
    };
  }, [location, navigationType]);
  const params = new URLSearchParams(location.search);
  const skip = params.has("t") || params.has(MUSIC_QUEUE_PARAM);
  const carried =
    !!location.state && (location.state as { skipPrePlay?: unknown }).skipPrePlay === true;
  const bypass = skip || carried || !mediaId || rejoiningPlayback;
  const [decided, setDecided] = useState<{
    mediaId: string;
    items: PrePlayItem[];
  } | null>(null);

  useEffect(() => {
    if (bypass || !mediaId) return;
    const controller = new AbortController();
    Promise.resolve()
      .then(() => fetchPrePlayQueue(mediaId, controller.signal))
      .catch((): PrePlayItem[] => [])
      .then((items) => {
        if (!controller.signal.aborted) setDecided({ mediaId, items: items ?? [] });
      });
    return () => controller.abort();
  }, [bypass, mediaId]);

  const finish = useCallback(() => {
    if (mediaId) setDecided({ mediaId, items: [] });
  }, [mediaId]);

  const current = decided && decided.mediaId === mediaId ? decided : null;
  const feature = !!mediaId && (bypass || (current && current.items.length === 0));
  // Once the address resolves, a pre-play queue (or the wait for one) ends
  // whatever the host plays. The address may resolve to the docked player.
  useLayoutEffect(() => {
    if (host && mediaId !== null && !feature) host.stop();
  }, [host, mediaId, feature]);
  if (mediaId === "") {
    return (
      <main className="flex min-h-screen flex-col items-center justify-center gap-3 bf-media bg-scrim">
        <p className="text-on-scrim/75" role="alert">
          {t("playbackMediaNotAvailable")}
        </p>
        <Button onClick={() => navigate("/", { replace: true })}>{t("backToBrowse")}</Button>
      </main>
    );
  }
  if (mediaId && feature) {
    const entry = {
      mediaId,
      state: location.state,
      search: location.search,
      titleSelectionEpoch,
    };
    return host ? <AttachToHost host={host} entry={entry} /> : <FeaturePlayer entry={entry} />;
  }
  if (current) {
    return (
      <main className="flex min-h-screen flex-col bf-media bg-scrim">
        <h1 className="sr-only">{t("prePlayRegion")}</h1>
        <PrePlayStage key={current.mediaId} items={current.items} onDone={finish} />
      </main>
    );
  }
  return (
    <main className="flex min-h-screen items-center justify-center bf-media bg-scrim">
      <div role="status">
        <LoaderCircle aria-hidden className="size-10 animate-spin text-on-scrim/80" />
        <span className="sr-only">{t("playerLoading")}</span>
      </div>
    </main>
  );
}

// The watch route's side of the host: it shows this entry in the full player
// while the route is open and lets the host decide what carries on after.
function AttachToHost({
  host,
  entry,
}: {
  host: NonNullable<ReturnType<typeof usePlayerHost>>;
  entry: WatchEntry;
}) {
  const { mediaId, state, search, titleSelectionEpoch } = entry;
  useLayoutEffect(() => {
    host.attach({ mediaId, state, search, titleSelectionEpoch });
  }, [host, mediaId, state, search, titleSelectionEpoch]);
  useLayoutEffect(() => () => host.detach(), [host]);
  return null;
}

/** The player the host mounts above the routes (CORE-1633). */
export function HostedPlayer(props: HostedPlayerProps) {
  return <FeaturePlayer {...props} />;
}

function FeaturePlayer({
  entry,
  docked = false,
  inline = false,
  onAudioChange,
  onAdvanceDocked,
  onStop,
}: Partial<Omit<HostedPlayerProps, "entry">> & { entry: WatchEntry }) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const navigate = useNavigate();
  const location = useLocation();
  const mediaId = entry.mediaId;
  const sourceRun = useLocalRun(mediaId);
  const { revealed, session, manifest: sessionManifest } = useSession();
  const contextManifest = useManifest();
  const manifest = sessionManifest ?? contextManifest;
  const profileID = session?.profileID;
  const identity = useViewerIdentity();
  const epoch = getIdentityEpochSignal();
  const params = new URLSearchParams(entry.search);
  const queueProfile = params.get(MUSIC_QUEUE_PARAM);
  const serverQueueRun = queueProfile !== null;
  const queueMatchesProfile = !!profileID && queueProfile === profileID;
  const convertedProfileRef = useRef<{
    identity: string | null;
    profileID: string;
  } | null>(null);
  const convertedDuringPlayRef = useRef<{
    mediaID: string;
    startID: string | undefined;
    tracks?: StartTracks;
  } | null>(null);
  const queueProfileRef = useRef(queueProfile);
  queueProfileRef.current = queueProfile;
  const queueMatchesProfileRef = useRef(queueMatchesProfile);
  queueMatchesProfileRef.current = queueMatchesProfile;
  const searchRef = useRef(entry.search);
  searchRef.current = entry.search;
  // Neither a docked nor an inline player owns the page, so neither changes the
  // route to advance.
  const advancesInPlace = docked || inline;
  const dockedRef = useRef(advancesInPlace);
  dockedRef.current = advancesInPlace;
  const onAdvanceDockedRef = useRef(onAdvanceDocked);
  onAdvanceDockedRef.current = onAdvanceDocked;
  const navigateRef = useRef(navigate);
  navigateRef.current = navigate;
  const expectedIdentity = useMemo<QueueIdentity | undefined>(
    () =>
      profileID
        ? {
            profileID,
            revealed: session?.revealed ?? revealed,
            ...(session?.deviceRole !== undefined ? { deviceRole: session.deviceRole } : {}),
            ...(session?.profile !== undefined ? { profile: session.profile } : {}),
          }
        : undefined,
    [profileID, session?.revealed, session?.deviceRole, session?.profile, revealed],
  );
  const queueEditPending = useHasPendingQueueEdits();
  useLayoutEffect(() => {
    if (serverQueueRun) convertedProfileRef.current = null;
  }, [serverQueueRun]);
  const dockedStartID = !serverQueueRun
    ? readPlayerNavState(entry.state, identity).startID
    : undefined;
  const prevDockedStartIDRef = useRef(dockedStartID);
  useLayoutEffect(() => {
    if (prevDockedStartIDRef.current !== dockedStartID) {
      prevDockedStartIDRef.current = dockedStartID;
      if (!serverQueueRun && dockedStartID) {
        convertedProfileRef.current = null;
      }
    }
  }, [serverQueueRun, dockedStartID]);
  useLayoutEffect(() => {
    convertedProfileRef.current = null;
    convertedDuringPlayRef.current = null;
    setClientPrefsLoaded(false);
  }, [identity, epoch]);
  const [musicQueueOpen, setMusicQueueOpen] = useState(false);
  // The audio stage's lyrics view (CORE-1638); it stays open across tracks.
  const [lyricsOpen, setLyricsOpen] = useState(false);
  const {
    view: musicQueue,
    refresh: refreshMusicQueue,
    applyConfirmedSnapshot,
    readMedia,
    isCurrent,
    latestRows: latestQueueRows,
    invalidate: invalidateMusicQueue,
  } = useMusicQueue();
  const queueAllowed = !serverQueueRun || (queueMatchesProfile && !musicQueue?.invalid);
  const queueReady = queueAllowed && (!serverQueueRun || musicQueue?.rows !== undefined);
  const queueReadFailed = serverQueueRun && queueAllowed && musicQueue?.failed;
  const serverItems = useMemo(() => musicQueue?.rows?.filter(playableMusic), [musicQueue?.rows]);
  // Shuffle and repeat (CORE-1637): a view over the queue below. A server queue
  // run keeps both on the server queue itself (CORE-2848): shuffle is already in
  // its entry order, so only repeat shapes the neighbours. A card queue keeps
  // them in this browser.
  const [localModes, setPlayModes] = useState<PlayModes>(readPlayModes);
  const serverModes = serverQueueRun && queueMatchesProfile ? musicQueue?.modes : undefined;
  const playModes = useMemo<PlayModes>(
    () =>
      sourceRun?.repeat
        ? { ...DEFAULT_PLAY_MODES, repeat: sourceRun.repeat.mode }
        : serverModes
          ? { ...DEFAULT_PLAY_MODES, repeat: serverModes.repeat }
          : localModes,
    [serverModes, localModes, sourceRun?.repeat?.mode],
  );
  const setServerMode = useCallback(
    (change: { shuffle: boolean } | { repeat: RepeatMode }) => {
      const expected = queueProfile || profileID || getExpectedProfile?.() || undefined;
      void setServerQueueMode({
        change,
        expectedProfileID: expected,
        expectedIdentity:
          expectedIdentity && expected === expectedIdentity.profileID
            ? expectedIdentity
            : undefined,
        signal: isCurrent()?.signal,
        applyConfirmed: applyConfirmedSnapshot,
        onIdentityChanged: invalidateMusicQueue,
      }).catch(() => {
        // The failed write reread the queue, so the buttons show what the server holds.
      });
    },
    [
      queueProfile,
      profileID,
      getExpectedProfile,
      expectedIdentity,
      isCurrent,
      applyConfirmedSnapshot,
      invalidateMusicQueue,
    ],
  );
  const updatePlayModes = useCallback((change: (modes: PlayModes) => PlayModes) => {
    setPlayModes((modes) => {
      const next = change(modes);
      writePlayModes(next);
      return next;
    });
  }, []);
  const modesReorderQueue = modesReorder(playModes);
  const queueRoute = useMemo(
    () => ({ mediaId, queueProfile, identity, epoch, revealed, profileID }),
    [mediaId, queueProfile, identity, epoch, revealed, profileID],
  );

  // Radio (CORE-2772) runs on this Profile's server queue: the player names why
  // each item was picked and tops the queue up before it runs out.
  const activeStation = useActiveRadio(profileID);
  const station = serverQueueRun && queueMatchesProfile ? activeStation : null;
  const radioReason = station?.reasons[mediaId] ?? "";
  const toppingUp = useRef(false);
  // The item that ended with nothing queued after it, and the ended handler to
  // run again once a top-up has added more (runQueueAction is declared below).
  const endedWithoutNext = useRef<string | null>(null);
  const retryEnded = useRef<() => void>(() => {});
  const queueRows = musicQueue?.rows;
  const upcomingRadioIDs = useMemo(
    () => upcomingPlayableIDs(queueRows, mediaId),
    [queueRows, mediaId],
  );
  // Under shuffle the items still to play are those after this one in the
  // shuffled order, not the server's; repeat all would count the whole queue
  // forever, so the count never wraps.
  const radioShuffle = playModes.shuffle;
  const radioSeed = playModes.seed;
  const radioAnchor = playModes.anchor;
  useEffect(() => {
    if (!station || !queueRows || toppingUp.current) return;
    const order = {
      shuffle: radioShuffle,
      seed: radioSeed,
      anchor: radioAnchor,
    };
    if (!radioNeedsTopUp(queueRows, mediaId, order, playableMusic)) return;
    toppingUp.current = true;
    topUpRadio(station, new Set(queueRows.map((row) => row.id)))
      .then(async (added) => {
        if (!added) return;
        // Joins a read already in flight rather than aborting it: the ended
        // handler may be waiting on that read to advance.
        await refreshMusicQueue();
        // The last item ended on a read from before these were added: advance
        // now, on a fresh read, instead of stopping. It may be a later item
        // than the one this top-up started on.
        if (endedWithoutNext.current) {
          endedWithoutNext.current = null;
          retryEnded.current();
        }
      })
      .catch(() => {
        // The queue still plays what it holds; the next item change tries again.
      })
      .finally(() => {
        toppingUp.current = false;
      });
  }, [station, queueRows, mediaId, refreshMusicQueue, radioShuffle, radioSeed, radioAnchor]);

  const needsInitialQueueRead = serverQueueRun && queueMatchesProfile && !musicQueue;
  useEffect(() => {
    if (needsInitialQueueRead) void refreshMusicQueue();
  }, [needsInitialQueueRead, refreshMusicQueue]);
  useEffect(() => {
    if (musicQueueOpen && queueAllowed) void refreshMusicQueue();
  }, [musicQueueOpen, queueAllowed, refreshMusicQueue]);
  const stageRef = useRef<HTMLDivElement | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  // Watch together on the detail page (CORE-1764) arrives with the party started
  // and asks for the invite panel open.
  const [partyOpen, setPartyOpen] = useState(() => readWatchPartyIntent(location.state));
  const effectiveProfileID = session?.profileID ?? getExpectedProfile() ?? "";
  const [clientPrefs, setClientPrefs] = useState<ClientPref[]>([]);
  const [clientPrefsLoaded, setClientPrefsLoaded] = useState(false);
  const { skippedIDs, toggleAlwaysSkip } = useAlwaysSkipTracks(identity, clientPrefs, {
    synced: clientPrefsLoaded,
  });
  const skippedIDsRef = useRef(skippedIDs);
  skippedIDsRef.current = skippedIDs;
  const allowedSkippedRef = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (allowedSkippedRef.current !== mediaId) allowedSkippedRef.current = null;
  }, [mediaId]);
  const [localSkipBack, setLocalSkipBack] = useState<SkipInterval | "">(() =>
    loadStoredSkipInterval(effectiveProfileID, "back"),
  );
  const [localSkipForward, setLocalSkipForward] = useState<SkipInterval | "">(() =>
    loadStoredSkipInterval(effectiveProfileID, "forward"),
  );
  useEffect(() => {
    setLocalSkipBack(loadStoredSkipInterval(effectiveProfileID, "back"));
    setLocalSkipForward(loadStoredSkipInterval(effectiveProfileID, "forward"));
  }, [effectiveProfileID]);
  const resolvedPrefs = resolvePreferences(clientPrefs);
  // The media(id) read, by the Media it answered for: null info when it found
  // nothing or failed. Only the read for this Media counts, so a new item
  // never shows the previous item's title, artwork or credits.
  const bareEntry =
    !serverQueueRun && entry.state == null && !!identity && !entry.fromSources && !sourceRun;
  const [mediaRead, setMediaRead] = useState<{
    videoQueue?: PlayQueueItem[];
    route: typeof queueRoute;
    info: GenericMediaInfo | null;
  } | null>(null);
  const mediaReadIsCurrent = mediaRead?.route === queueRoute && !epoch?.aborted;
  const queueTitlesAllowed = !serverQueueRun || queueReady;
  const media = queueTitlesAllowed && mediaReadIsCurrent ? mediaRead.info : null;

  // The catalog card / hero (and Up Next) carry the Media title forward in nav
  // state, with the siblings it was shown with as the play queue. The media(id)
  // read below fills in the title for a deep link, plus artwork and credits.
  const navState = serverQueueRun ? {} : readPlayerNavState(entry.state, identity);
  const [localQueueOverride, setLocalQueueOverride] = useState<{
    identity: string | null;
    queue: PlayQueueItem[];
    explicit?: boolean;
  } | null>(null);
  useEffect(() => {
    setLocalQueueOverride(null);
  }, [entry.state, identity]);
  // Only a bare watch URL can infer context. A card that deliberately supplied
  // no siblings, a server queue and a viewer change must keep their own scope.
  const directContainer =
    !serverQueueRun &&
    entry.state == null &&
    identity &&
    media?.id === mediaId &&
    media?.mediaClass === "audio" &&
    !media.playsAlone &&
    !sequencePosition(media) &&
    !playQueueHolds(mediaId)
      ? media.credits?.find((credit) => credit.archetype === "container")?.entityID
      : undefined;
  const [directList, setDirectList] = useState<{
    route: typeof queueRoute;
    items: PlayQueueItem[];
  } | null>(null);
  useEffect(() => {
    if (!directContainer || localQueueOverride) return;
    const controller = new AbortController();
    const { signal } = controller;
    async function load(containerID: string) {
      const items = await fetchMediaForEntity(containerID, signal, { rollUp: true });
      if (
        signal.aborted ||
        epoch?.aborted ||
        items.length > MAX_QUEUE ||
        listsPlaysAlone(items) ||
        !isAudioListing(items, {})
      )
        return;
      const playable = items.filter((item) => item.kind === "media" && !item.locked);
      if (playable.length < 2 || !playable.some((item) => item.id === mediaId)) return;
      // The same relation policy as EntityPage. Incomplete reads cannot establish a safe order.
      const rows = await fetchMediaRows(
        playable.map((item) => item.id),
        signal,
        { positions: true },
      );
      if (
        signal.aborted ||
        epoch?.aborted ||
        playable.some((item) => !rows[item.id] || sequencePosition(rows[item.id]))
      )
        return;
      // Locked entries still affect index uniqueness and disc grouping on the
      // container page. Let audioQueue exclude them only after ordering.
      const ordered = albumTrackRows(items, rows, new Set());
      setDirectList({ route: queueRoute, items: audioQueue(ordered.map((track) => track.item)) });
    }
    // A failed optional listing must not interrupt playback of the linked item.
    void load(directContainer).catch(() => {});
    return () => controller.abort();
  }, [directContainer, localQueueOverride, queueRoute, epoch, mediaId]);
  const directQueue =
    directContainer && directList?.route === queueRoute ? directList.items : undefined;
  const activeRawQueue =
    !serverQueueRun && localQueueOverride && localQueueOverride.identity === identity
      ? localQueueOverride.queue
      : (navState.queue ??
        directQueue ??
        (bareEntry && mediaReadIsCurrent ? mediaRead.videoQueue : undefined));
  useEffect(() => {
    if (!serverQueueRun && identity && activeRawQueue?.length && navState.catalogKey) {
      pinActiveCatalogQueue(identity, activeRawQueue, navState.catalogKey);
    }
  }, [serverQueueRun, identity, activeRawQueue, navState.catalogKey]);
  const queueIdentity =
    navState.queueIdentity ?? (activeRawQueue && identity ? identity : undefined);
  // Undocked, a title an older history entry carries shows only once the read
  // for this route has settled on an available item: while it is pending, or
  // after it settles null or fails, the loading / unavailable copy stands in.
  // The mini player names a track it is already playing, so it keeps its title.
  const titleSettled = docked || (mediaReadIsCurrent && !!mediaRead.info);
  const navTitle = titleSettled ? navState.title || media?.title || "" : "";
  useEffect(() => {
    if (serverQueueRun || !mediaId || !identity) return;
    const baseQueue = activeRawQueue ?? [{ id: mediaId, title: navTitle }];
    const consumed = consumeStagedPlayNext(identity, baseQueue, {
      id: mediaId,
      title: navTitle,
    });
    if (
      consumed.length !== baseQueue.length ||
      consumed.some((item, i) => item.id !== baseQueue[i]?.id)
    ) {
      setLocalQueueOverride({ identity, queue: consumed });
      if (onAdvanceDocked) {
        const baseState = entry.state && typeof entry.state === "object" ? entry.state : {};
        onAdvanceDocked({
          ...entry,
          state: {
            ...baseState,
            ...navState,
            queue: consumed,
            queueIdentity: identity,
          },
        });
      }
    }
  }, [
    serverQueueRun,
    mediaId,
    identity,
    navTitle,
    activeRawQueue,
    onAdvanceDocked,
    entry,
    navState,
  ]);
  // Docked, the browse page under the mini player names the tab (CORE-2322).
  // A Revealed session may be playing a restricted title, which stays out of
  // the browser history (tab titles are kept there).
  useDocumentTitle(
    advancesInPlace ? null : serverQueueRun ? "" : revealed ? null : navTitle,
    t("brand"),
  );
  useCanonicalMediaAddress("watch", media, !advancesInPlace && !serverQueueRun);
  const startAtSeconds = parseTimestampParam(params.get("t"));
  // Media classes playback-info has reported (this item's and its declared
  // next item's), by Media id (CORE-1490).
  const [learnedClasses, setLearnedClasses] = useState<Record<string, string>>({});
  // An item that plays on its own neither queues its siblings nor is queued
  // after one (CORE-3147).
  // The media(id) read is authoritative: an entry a page sent without the flag
  // still plays alone once the read says so.
  const playsAloneRead = media?.id === mediaId && media?.playsAlone === true;
  const playsAloneEntry = activeRawQueue?.find((item) => item.id === mediaId)?.playsAlone === true;
  const playsAlone = playsAloneRead || playsAloneEntry;
  useEffect(() => {
    if (!serverQueueRun && playsAlone && musicQueueOpen) {
      setMusicQueueOpen(false);
    }
  }, [serverQueueRun, playsAlone, musicQueueOpen]);
  const explicitQueue =
    serverQueueRun ||
    navState.explicitQueue === true ||
    localQueueOverride?.explicit === true ||
    (!navState.queue && playQueueHolds(mediaId || ""));
  const hasContainerCredit =
    media?.id === mediaId &&
    (media.credits?.some((credit) => credit.archetype === "container") ?? false);
  const resolvedBeforePlayerClass =
    (media?.id === mediaId ? media.mediaClass : undefined) ??
    activeRawQueue?.find((item) => item.id === mediaId)?.mediaClass;
  const standaloneMovieBeforePlayer =
    !serverQueueRun &&
    !explicitQueue &&
    media?.id === mediaId &&
    resolvedBeforePlayerClass === "video" &&
    !hasContainerCredit;
  const navQueue = useMemo(() => {
    if (!activeRawQueue) return undefined;
    const queue =
      playsAloneRead || standaloneMovieBeforePlayer
        ? activeRawQueue.map((item) => (item.id === mediaId ? { ...item, playsAlone: true } : item))
        : activeRawQueue;
    return queueForPlaying(queue, mediaId || "");
  }, [activeRawQueue, mediaId, playsAloneRead, standaloneMovieBeforePlayer]);

  const classedQueue = useMemo(
    () => (navQueue ? withQueueClasses(navQueue, learnedClasses) : undefined),
    [navQueue, learnedClasses],
  );
  const entryClass =
    sourceRun || serverQueueRun
      ? "audio"
      : classedQueue?.find((item) => item.id === mediaId)?.mediaClass;
  // Shuffle and repeat all choose the next item, so the server mints that one.
  // They are audio controls: a video queue keeps its own order.
  const reorder = modesReorderQueue && entryClass === "audio";
  const serverNeighbours = useMemo(
    () =>
      serverQueueRun
        ? resolveUnskippedNeighbours(
            eligibleServerRows(musicQueue?.rows, mediaId, reorder, playModes),
            mediaId,
            skippedIDs,
            playModes.repeat === "all",
          )
        : { selfOnly: false },
    [serverQueueRun, musicQueue?.rows, mediaId, reorder, playModes, skippedIDs],
  );
  const declaredNextID = serverQueueRun
    ? (serverNeighbours.next?.id ?? "")
    : standaloneMovieBeforePlayer
      ? ""
      : classedQueue
        ? (() => {
            const classQueue = queueOfClass(classedQueue, entryClass, mediaId || "");
            const ordered = reorder ? playOrder(classQueue, playModes, mediaId) : classQueue;
            return (
              resolveUnskippedNeighbours(
                ordered,
                mediaId,
                skippedIDs,
                reorder && playModes.repeat === "all",
              ).next?.id ?? ""
            );
          })()
        : undefined;
  // The Version this profile picked for this Media (CORE-1676): a pick made in
  // this player during this playback start, else the one the detail page sent
  // with its track picks (CORE-2442; "" is Auto), else a pick made in this
  // player earlier, else the one remembered from an earlier visit. The detail
  // page's pick rides the nav state so blocked storage cannot split it from its
  // tracks. A start is its startID, which docking and expanding keep, so the
  // player's own pick survives the mini player and gives way to a new start.
  const [versionPick, setVersionPick] = useState<{
    mediaID: string;
    id: string;
    startID: string | undefined;
  } | null>(null);
  const effectiveStartID = serverQueueRun
    ? convertedDuringPlayRef.current?.mediaID === mediaId
      ? convertedDuringPlayRef.current.startID
      : undefined
    : navState.startID;
  const activeTracks = serverQueueRun
    ? convertedDuringPlayRef.current?.mediaID === mediaId
      ? convertedDuringPlayRef.current.tracks
      : undefined
    : navState.tracks;
  const navVersion = activeTracks?.mediaID === mediaId ? activeTracks.versionID : undefined;
  const ownPick = versionPick?.mediaID === mediaId ? versionPick : null;
  const selectedVersion =
    ownPick && (navVersion === undefined || ownPick.startID === effectiveStartID)
      ? ownPick.id
      : (navVersion ?? readVersionChoice(profileID, mediaId || ""));
  useLayoutEffect(() => {
    if (!serverQueueRun && mediaId) {
      convertedDuringPlayRef.current = {
        mediaID: mediaId,
        startID: navState.startID,
        tracks: navState.tracks,
      };
    } else if (convertedDuringPlayRef.current?.mediaID !== mediaId) {
      convertedDuringPlayRef.current = null;
    }
  }, [serverQueueRun, mediaId, navState.startID, navState.tracks]);

  const {
    videoRef: mountedVideoRef,
    partVideo,
    hlsRef,
    state,
    retry,
    restart,
    switchToHls,
    adjustment,
    adjust,
  } = usePlayer(
    queueReady && (!bareEntry || mediaReadIsCurrent) ? mediaId : "",
    {
      couldNotReachServer: t("couldNotReachServer"),
      playbackUnavailable: t("playbackUnavailable"),
      transcodedPlaybackUnsupported: t("transcodedPlaybackUnsupported"),
      playbackUnsupportedCodec: t("playbackUnsupportedCodec"),
      playbackStreamUnreadable: t("playbackStreamUnreadable"),
      playbackFailed: t("playbackFailed"),
      terminalUnavailable: t("playerTerminalUnavailable"),
      mediaFileMissing: t("playbackMediaFileMissing"),
      mediaNotAvailable: t("playbackMediaNotAvailable"),
      transcodeDisallowed: t("playbackTranscodeDisallowed"),
      streamLimitReached: t("playbackStreamLimitReached"),
      transcodeCapacityReached: t("playbackTranscodeCapacityReached"),
      dolbyVisionUnavailable: t("playbackDolbyVisionUnavailable"),
      hdrToneMapUnavailable: t("playbackHdrToneMapUnavailable"),
      hdrToneMapDisabled: t("playbackHdrToneMapDisabled"),
      sourceEndsEarly: t("playbackSourceEndsEarly"),
    },
    startAtSeconds,
    // "" when a card queue drives playback but has nothing after this item, so
    // an earlier Play all queue is left rather than resumed.
    declaredNextID,
    selectedVersion,
    activeTracks,
    effectiveStartID,
    !inline && entry.titleSelectionEpoch === undefined,
    undefined,
    resolvedPrefs.smartRewind,
  );
  const multipart = state.mediaID === mediaId ? state.multipart : undefined;
  const videoRef = useMemo(
    () => (multipart && partVideo ? { current: partVideo } : mountedVideoRef),
    [mountedVideoRef, multipart, partVideo],
  );
  // A new Version is another file: remember it, then reload at the playhead.
  const selectVersion = useCallback(
    (versionID: string) => {
      if (!mediaId || versionID === selectedVersion) return;
      writeVersionChoice(profileID, mediaId, versionID);
      setVersionPick({
        mediaID: mediaId,
        id: versionID,
        startID: effectiveStartID,
      });
      retry();
    },
    [mediaId, profileID, selectedVersion, retry, effectiveStartID],
  );

  // The queue stays within the playing item's class (CORE-1490): a track
  // started from a shelf that mixes tracks and videos steps only through the
  // tracks. The narrowed queue (with what was learned) is the one carried to
  // the next item, so a dropped entry stays dropped.
  const playingClass = state.info?.mediaClass || entryClass;
  const isStandaloneMovie =
    !serverQueueRun &&
    !explicitQueue &&
    media?.id === mediaId &&
    (media.mediaClass ?? playingClass) === "video" &&
    !hasContainerCredit;
  const catalogQueue = useMemo(() => {
    if (!classedQueue) return undefined;
    const narrowed = [...queueOfClass(classedQueue, playingClass, mediaId || "")];
    return isStandaloneMovie ? narrowed.filter((item) => item.id === mediaId) : narrowed;
  }, [classedQueue, playingClass, mediaId, isStandaloneMovie]);
  const queue = serverQueueRun ? serverItems : catalogQueue;
  const orderedCatalog = useMemo(() => {
    if (!catalogQueue) return undefined;
    return reorder ? playOrder(catalogQueue, playModes, mediaId) : catalogQueue;
  }, [catalogQueue, reorder, playModes, mediaId]);
  const catalogNeighbours = useMemo(
    () =>
      resolveUnskippedNeighbours(
        orderedCatalog,
        mediaId,
        skippedIDs,
        reorder && playModes.repeat === "all",
      ),
    [orderedCatalog, mediaId, skippedIDs, reorder, playModes.repeat],
  );
  const { previous: previousInQueue, next: nextInQueue } = serverQueueRun
    ? serverNeighbours
    : catalogNeighbours;
  const info = state.info;
  const infoIsCurrent = !!state.info && state.mediaID === mediaId;
  // An image reached through a watch link (a row or deep link that could not
  // know its class) belongs in the image viewer (CORE-0542). Leaving the
  // watch route detaches the host, which drops a non-audio entry.
  const imageEntry =
    !advancesInPlace &&
    !serverQueueRun &&
    !!mediaId &&
    ((infoIsCurrent && state.info?.mediaClass === "image") ||
      media?.mediaClass === "image" ||
      entryClass === "image");
  useEffect(() => {
    if (imageEntry && mediaId) {
      navigate(mediaPath("view", mediaId), {
        replace: true,
        state: entry.state,
      });
    }
  }, [imageEntry, mediaId, navigate, entry.state]);
  const mediaIdRef = useRef(mediaId);
  mediaIdRef.current = mediaId;
  const playingAnchorRef = useRef(mediaId);
  playingAnchorRef.current = mediaId;
  useEffect(() => {
    // Keyed on the info document alone: a new route renders once with the
    // previous item's info before the engine resets, which must not be
    // credited to the new id.
    const id = mediaIdRef.current;
    const learned: Record<string, string> = {};
    if (id && info?.mediaClass) learned[id] = info.mediaClass;
    if (info?.next?.mediaID && info.next.mediaClass) {
      learned[info.next.mediaID] = info.next.mediaClass;
    }
    if (Object.keys(learned).length === 0) return;
    setLearnedClasses((known) =>
      Object.entries(learned).every(([key, value]) => known[key] === value)
        ? known
        : { ...known, ...learned },
    );
  }, [info]);

  const playing = queueReady && state.phase === "playing";
  // Song seconds per stream second under an applied tempo (CORE-1659).
  const songScale = songSecondsPerStreamSecond(state.info);

  // Key and tempo controls (CORE-1659): only when the server advertises the
  // ranges and plays this Media as a karaoke song (an audio item served as a composed
  // picture). A key
  // or tempo change restarts the stream, which clears state.info for a moment,
  // so the song verdict is kept per Media and the controls keep their focus.
  const [adjustmentRanges, setAdjustmentRanges] = useState<PlaybackAdjustmentRanges | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    fetchPlaybackAdjustmentRanges(controller.signal).then((ranges) => {
      if (!controller.signal.aborted) setAdjustmentRanges(ranges);
    });
    return () => controller.abort();
  }, []);
  // Once a Media is established as a karaoke song it stays one until the Media
  // changes: a declined key or tempo change can come back as bare audio, and
  // dropping the verdict then would unmount the focused controls and the
  // "Not applied" notice. Only info loaded for this Media counts: the first
  // render after a route change still carries the previous Media's info.
  const karaokeRef = useRef<{ mediaID: string; karaoke: boolean } | null>(null);
  const established = karaokeRef.current?.mediaID === (mediaId || "") && karaokeRef.current.karaoke;
  if (state.info && state.mediaID === (mediaId || "") && !established) {
    karaokeRef.current = {
      mediaID: mediaId || "",
      karaoke: state.info.mediaClass === "audio" && isComposedPictureServed(state.info),
    };
  }
  const karaokeSong = karaokeRef.current?.mediaID === (mediaId || "") && karaokeRef.current.karaoke;
  const showKaraokeControls =
    adjustmentRanges !== null && karaokeSong && state.phase !== "terminal";
  // Judged only once the stream that was asked for this adjustment is playing,
  // so a restart in flight never flashes "Not applied".
  const karaokeApplied =
    playing && state.info && sameAdjustment(state.adjustment, adjustment)
      ? adjustmentApplied(state.info, adjustment)
      : null;
  const showSpinner = useMediaLoading(videoRef, state.phase === "loading" || playing, !!multipart);
  const [mountedVideo, setMountedVideo] = useState<HTMLVideoElement | null>(null);
  const videoNode = multipart && partVideo ? partVideo : mountedVideo;
  const bindVideo = useCallback(
    (node: HTMLVideoElement | null) => {
      mountedVideoRef.current = node;
      if (node) applyPlayerVolume(node);
      setMountedVideo(node);
    },
    [mountedVideoRef],
  );
  const captionLoad = useCaptionLoad(videoNode);
  const isAudio = state.info?.mediaClass === "audio";
  // Before playback-info answers, a queue entry that reports its class already
  // routes a track to the audio stage instead of an empty video frame
  // (CORE-1309). A song whose composed picture is served shows the picture
  // instead (CORE-1656).
  const itemShowsAudioStage = state.info
    ? isAudio && !hasPicture(state.info)
    : entryClass === "audio";
  // An advance resets the engine for the next item (resume, markers, progress
  // beacon), which clears its playback-info while the next one loads. The audio
  // stage, and the transport over it, stay up across that load (CORE-2363):
  // until this item's playback-info says otherwise, an advance from the audio
  // stage is taken to land on it again.
  const infoPending = !infoIsCurrent && (state.phase === "loading" || state.phase === "playing");
  const [audioStageUp, setAudioStageUp] = useState(false);
  if (!infoPending && audioStageUp !== itemShowsAudioStage) setAudioStageUp(itemShowsAudioStage);
  const advancing = infoPending && audioStageUp;
  const showAudioStage = itemShowsAudioStage || advancing;
  const credits = media?.credits ?? NO_CREDITS;
  const itemLibrary = media?.libraryID
    ? manifest?.libraries?.find((lib) => lib.id === media.libraryID)
    : undefined;
  const libraryType = useMemo(
    () =>
      karaokeSong && !itemLibrary?.pluginID
        ? "karaoke"
        : resolvePlayerLibraryType({
            pluginID: itemLibrary?.pluginID,
            libraryIcon: itemLibrary?.icon,
            credits,
            isAudio: isAudio || showAudioStage,
          }),
    [karaokeSong, itemLibrary?.pluginID, itemLibrary?.icon, credits, isAudio, showAudioStage],
  );
  const storeLookPrefRef = useRef<(entries: ClientPref[]) => void>(() => {});
  const persistLookPref = useCallback(
    (key: string, value: string) => storeLookPrefRef.current([{ key, value }]),
    [],
  );
  const {
    look: rawLook,
    updateLook,
    applyPreset,
    resetLook,
    isCustomized: lookCustomized,
  } = usePlayerLook(libraryType, clientPrefs, persistLookPref);
  // ADR-0246: the item's resolved Player Spec sets the default skip pair and
  // what the arrows do; until this item's playback-info arrives, the
  // stream-shape preset. The viewer's own skip choices still win.
  const wirePlayerSpec = infoIsCurrent ? state.info?.playerSpec : undefined;
  const playerSpec = useMemo(
    () => playerSpecFor(wirePlayerSpec, !(isAudio || showAudioStage)),
    [wirePlayerSpec, isAudio, showAudioStage],
  );
  const hasQueue = Boolean(
    serverQueueRun ||
      (queue && queue.length > 1) ||
      (isAudio && profileID && !playsAlone) ||
      (infoIsCurrent && state.info?.next),
  );
  const lookCapabilities = useMemo(
    () =>
      resolvePlayerLookCapabilities({
        libraryType,
        hasAudioStage: showAudioStage,
        playerSpec,
        hasQueue,
      }),
    [libraryType, showAudioStage, playerSpec, hasQueue],
  );
  const look = useMemo(
    () => clampPlayerLook(rawLook, lookCapabilities),
    [rawLook, lookCapabilities],
  );
  // The per-collection skip interval belongs to the item's container Entity
  // (the show, the album …), named by its title; an item with none has no row.
  const collection = credits.find((credit) => credit.archetype === "container");
  const collectionID = collection?.entityID || "";
  const showSkipInterval = collectionID ? skipIntervalOverrideValue(clientPrefs, collectionID) : "";
  const specHasChapters = hasChapters(state.markers);
  const hasNextItem = Boolean(infoIsCurrent && state.info?.next);
  const specInputs = useMemo(
    () =>
      renderPlayerSpec(playerSpec, {
        ...NO_SPEC_FACTS,
        hasVideo: !isAudio,
        hasChapters: specHasChapters,
        hasNextItem,
        reduceMotion: resolvedPrefs.reduceMotion,
      }),
    [playerSpec, isAudio, specHasChapters, hasNextItem, resolvedPrefs.reduceMotion],
  );
  const hasServerSkipBack = clientPrefs.some(
    (pref) => pref.key === PREF_KEYS.skipBack || pref.key === PREF_KEYS.skipInterval,
  );
  const hasServerSkipForward = clientPrefs.some(
    (pref) => pref.key === PREF_KEYS.skipForward || pref.key === PREF_KEYS.skipInterval,
  );
  const { skipBack, skipForward } = resolveSkipIntervals(
    {
      skipBack: hasServerSkipBack
        ? resolvedPrefs.skipBack
        : localSkipBack || resolvedPrefs.skipBack,
      skipForward: hasServerSkipForward
        ? resolvedPrefs.skipForward
        : localSkipForward || resolvedPrefs.skipForward,
    },
    playerSpec.skip,
    showSkipInterval,
  );
  const subtitleAppearance = useMemo(() => resolveSubtitleAppearance(clientPrefs), [clientPrefs]);
  const collectionTitle = collection
    ? collection.title || displayString(collection.kindDisplayName, displayLocale)
    : "";
  const showSkipIntervalLabel = collection
    ? t("collectionSkipIntervalLabel", { title: collectionTitle })
    : "";
  // A video shows its backdrop until the first frame (CORE-1363).
  const videoPoster =
    media && state.info && !isAudio
      ? media.artworkSlots?.backdrop || media.artworkSlots?.thumb || ""
      : "";
  const artworkURL = media
    ? media.artworkSlots?.poster || media.artworkSlots?.thumb || media.artworkSlots?.backdrop || ""
    : "";
  const queueIndex = queue && mediaId ? queue.findIndex((item) => item.id === mediaId) : -1;
  const hasQueueProgress = Boolean(queue && queue.length > 1 && queueIndex >= 0);
  const queuePosition = hasQueueProgress
    ? t("queuePosition", { position: queueIndex + 1, total: queue!.length })
    : "";
  // The held item belongs to the viewer it was shown to: a relock or a profile
  // switch never carries one listener's track onto another's stage.
  // The queue kind is part of it too: a catalog stage never carries into a server queue.
  const stageOwner = JSON.stringify([identity, revealed, profileID ?? "", serverQueueRun]);
  const [held, setHeld] = useState<{ owner: string; item: StageItem } | null>(null);
  const heldStage = held?.owner === stageOwner ? held.item : null;
  const [heldQuality, setHeldQuality] = useState<{
    owner: string;
    quality: AudioQuality | null;
  } | null>(null);
  const heldStageQuality = heldQuality?.owner === stageOwner ? heldQuality.quality : null;
  const liveQuality = infoIsCurrent ? (activeQuality(state.info, state.stream) ?? null) : null;
  if (infoIsCurrent) {
    const keep = showAudioStage && queueAllowed ? liveQuality : null;
    const stale = heldQuality !== null && heldQuality.owner !== stageOwner;
    if (stale || !sameAudioQuality(keep, heldQuality?.quality ?? null)) {
      setHeldQuality(keep ? { owner: stageOwner, quality: keep } : null);
    }
  } else if (!advancing && heldQuality !== null) {
    setHeldQuality(null);
  }
  const stageQuality = infoIsCurrent
    ? liveQuality
    : advancing && queueAllowed
      ? heldStageQuality
      : null;
  // The words and picture the audio stage and the mini player show. Until the
  // next item's data arrives (its media read, or its playback starting) they
  // keep the item on screen, then change together through the track-change
  // motion, so an advance never passes through an empty card (CORE-2218,
  // CORE-2363). Hold the previous artwork while the new media read is still in
  // flight even if playback-info answers first, so the backdrop never flashes black.
  const liveStage: StageItem = {
    key: mediaId || navTitle,
    mediaID: mediaId || "",
    title: navTitle,
    artworkURL: !mediaReadIsCurrent && heldStage ? heldStage.artworkURL : artworkURL,
    credits,
    queuePosition,
    queueIndex: hasQueueProgress ? queueIndex : -1,
    queueTotal: hasQueueProgress ? queue!.length : 0,
  };
  // A server queue names its item only through the scoped media read, so its
  // stage waits for that read (or its failure) rather than for playback.
  const stageReady =
    !mediaId || mediaReadIsCurrent || (!serverQueueRun && playing && infoIsCurrent);
  if (stageReady) {
    const keep = showAudioStage && queueAllowed ? liveStage : null;
    const stale = held !== null && held.owner !== stageOwner;
    if (stale || !sameStageItem(keep, held?.item ?? null)) {
      setHeld(keep ? { owner: stageOwner, item: keep } : null);
    }
  }
  const stage = stageReady || !heldStage ? liveStage : heldStage;

  // Video hides its chrome when idle. The audio stage dims instead (CORE-3351,
  // reversing CORE-1637's exemption): the controls, top bar and artwork recede
  // to translucent so an unattended Now Playing screen is not glaring, but stay
  // findable. Ambient mode keeps its own, longer idle.
  const stageMounted = !(
    !queueAllowed ||
    (queueReadFailed && !queueReady) ||
    (queueReady && (state.phase === "message" || state.phase === "terminal"))
  );
  // Focus follows the swap between stage and message (CORE-0600). Focus that
  // was in the swapped region (or fell to <body> with an unmounted control)
  // moves to the message's action, and after Try again to the new stage.
  // Focus the viewer placed elsewhere stays.
  const messageRef = useRef<HTMLDivElement | null>(null);
  const stageWasMounted = useRef(stageMounted);
  useEffect(() => {
    if (stageWasMounted.current === stageMounted) return;
    stageWasMounted.current = stageMounted;
    const region = stageMounted ? stageRef.current : messageRef.current;
    const active = document.activeElement;
    if (active && active !== document.body && !region?.contains(active)) return;
    if (stageMounted) region?.focus({ preventScroll: true });
    else region?.querySelector<HTMLElement>("[data-player-message-action] button")?.focus();
  }, [stageMounted]);
  const native = useSourceQueue()?.native;
  useLayoutEffect(() => {
    if (!native || !docked || !mediaId || entry.fromSources) return;
    const items = serverQueueRun ? serverItems : orderedCatalog;
    const listed = items?.some((item) => item.id === mediaId)
      ? items
      : [{ id: mediaId, title: media?.title ?? "" }];
    native.current = {
      id: mediaId,
      snapshot:
        !serverQueueRun && !orderedCatalog && isAudio && !playsAlone && playQueueHolds(mediaId)
          ? () => snapshotAudioQueue(mediaId)
          : undefined,
      copies: listed.map((item) => ({
        source: local,
        libraryTitle: "",
        item: {
          id: item.id,
          title: item.title,
          libraryID:
            "libraryID" in item && typeof item.libraryID === "string"
              ? item.libraryID
              : media?.libraryID,
          mediaClass: isAudio ? "audio" : "",
          playsAlone: playsAlone || ("playsAlone" in item && item.playsAlone === true),
        },
      })),
    };
    return () => {
      native.current = undefined;
    };
  }, [
    native,
    docked,
    mediaId,
    media,
    entry.fromSources,
    serverItems,
    serverQueueRun,
    orderedCatalog,
    isAudio,
    playsAlone,
  ]);
  const activePlaying = queueReady && mediaId && stageMounted ? mediaId : null;
  useLayoutEffect(() => {
    setActivePlayingMediaID(activePlaying);
    return () => setActivePlayingMediaID(null);
  }, [activePlaying]);
  const { chromeHidden, reveal } = useChromeAutoHide({
    stageRef,
    videoRef,
    menuOpen: menuOpen || partyOpen,
    alwaysVisible: look.chromeBehavior === "always-visible",
    mounted: stageMounted,
    sharesPage: inline,
  });
  // A karaoke picture sits above the transport, never under it (CORE-3373).
  const chromeReserve = useChromeReserve(stageRef, karaokeSong && stageMounted);

  // Advance to another Media's watch route, carrying its title and the queue
  // forward. The new item resets the engine (resume, markers, trickplay,
  // progress beacon) while this player stays mounted; `replace` keeps Back
  // returning to the catalog rather than stepping through every track played.
  // Docked in the mini player, the advance stays on the page the listener is
  // browsing.
  const playItem = useCallback(
    (
      id: string,
      title: string,
      selectPartyTitle = true,
      musicProfile?: string,
      allowSkipped = false,
    ) => {
      // A newer choice drops a Play now still fading out (its own advance opening this item does not).
      cancelFadeAdvance();
      allowedSkippedRef.current = allowSkipped ? id : null;
      playingAnchorRef.current = id;
      setActivePlayingMediaID(id);
      if (!musicProfile) {
        convertedProfileRef.current = null;
      }
      const search = musicProfile
        ? `?${new URLSearchParams({ [MUSIC_QUEUE_PARAM]: musicProfile })}`
        : "";
      const state = musicProfile
        ? { selectPartyTitle }
        : {
            ...navTitleState(identity, title),
            skipPrePlay: true,
            selectPartyTitle,
            ...(allowSkipped ? { allowSkipped: true } : {}),
            ...(catalogQueue
              ? {
                  queue: catalogQueue,
                  queueIdentity,
                  ...(navState.catalogKey ? { catalogKey: navState.catalogKey } : {}),
                  ...(explicitQueue ? { explicitQueue: true } : {}),
                  ...(navState.queueScope ? { queueScope: navState.queueScope } : {}),
                }
              : {}),
          };
      if (advancesInPlace && onAdvanceDocked) {
        const titleSelectionEpoch = selectPartyTitle ? hostTitleSelectionEpoch() : undefined;
        onAdvanceDocked({ mediaId: id, state, search, titleSelectionEpoch });
        return;
      }
      navigate(`${mediaPath("watch", id)}${search}`, { replace: true, state });
    },
    [
      navigate,
      catalogQueue,
      queueIdentity,
      navState.catalogKey,
      navState.queueScope,
      explicitQueue,
      advancesInPlace,
      onAdvanceDocked,
      identity,
    ],
  );

  // Watch Party (CORE-1677): the party moves every member's player to the
  // title it is on and keeps the <video> on its shared timeline. A player inside
  // another page has no party controls, so it stays out of any party.
  const followParty = useCallback((id: string) => playItem(id, "", false), [playItem]);
  const playerAttached = queueReady && state.phase !== "message" && state.phase !== "terminal";
  const partySeekAutoSkip = useRef<PartySeekAutoSkip | null>(null);
  const watchParty = useWatchParty({
    videoRef,
    attached: playerAttached,
    mediaId: mediaId || "",
    titleSelectionEpoch: entry.titleSelectionEpoch,
    onFollow: followParty,
    songScale,
    partySeekAutoSkip,
    solo: inline,
  });
  // A party member's Up Next and autoplay defer to the party (CORE-1766).
  const partyLeads = watchPartyDefersUpNext(watchParty.party);
  const partyLeadsRef = useRef(partyLeads);
  partyLeadsRef.current = partyLeads;

  // Listening controls on the audio stage (CORE-2960). The persisted speed and
  // pause removal stand down for a karaoke song (its tempo is the server's) and
  // while a Watch Party owns the rate and the timeline.
  const partyActive = watchParty.party.status === "active";
  const listeningHeld = !!karaokeSong || songScale !== 1 || partyActive;
  const listening = showAudioStage && !listeningHeld;
  // The sleep timer runs for video too (CORE-3696): the video sheet draws its row.
  const sleepAvailable = !listeningHeld;
  const savedSpeed = resolveSpeed(clientPrefs, collectionID, mediaId || "");
  // Resumable audio (a book, an episode) keeps its own speed per Media, so it
  // resumes at that speed on every client of the Profile (CORE-3012). An item
  // another client already gave its own speed keeps it too.
  const mediaSpeed =
    savedSpeed.fromMedia || (infoIsCurrent && state.info?.timeline?.resumableAudio === true)
      ? mediaSpeedKey(mediaId || "")
      : "";
  const [speedDraft, setSpeedDraft] = useState<number | null>(null);
  const speed = speedDraft ?? savedSpeed.speed;
  usePlaybackSpeed(multipart?.videoRef ?? videoRef, speed, listening);
  // The container's skip-first / skip-last seconds (CORE-3670).
  const containerSkips = resolveContainerSkips(clientPrefs, collectionID);
  useContainerSkips(videoRef, mediaId || "", containerSkips, listening, multipart);
  const silenceMapURL = infoIsCurrent && !multipart ? state.info?.assets?.silenceMap : undefined;
  const trimSilenceActive = listening && resolvedPrefs.trimSilence && Boolean(silenceMapURL);
  const pauses = useLongPauseSkip(videoRef, silenceMapURL, listening && resolvedPrefs.trimSilence);
  const sleep = useSleepTimer(
    videoRef,
    mediaId || "",
    sleepAvailable,
    infoIsCurrent ? state.info?.timeline?.durationSeconds : undefined,
    multipart,
  );
  const { setTimer: setSleepTimer } = sleep;
  // A party or a karaoke song takes the controls away, and the timer with them,
  // so a minutes timer cannot fire on a later item. Moving on to the next item,
  // a track or an episode, keeps a minutes timer.
  useEffect(() => {
    if (!sleepAvailable) setSleepTimer(null);
  }, [sleepAvailable, setSleepTimer]);
  // End of item stops here: the queue neither advances nor joins the next track,
  // and a video's Up Next neither counts down nor asks "Are you still watching?".
  const sleepEndsItem = sleep.timer?.kind === "item";
  const sleepEndsItemRef = useRef(sleepEndsItem);
  sleepEndsItemRef.current = sleepEndsItem;

  // Up Next auto-advance: the server-issued next Media (a queue's next item
  // when one was declared, else the server's own next-item pick).
  const advanceToNext = useCallback(
    (next: PlaybackNext) => {
      const queued = queue?.find((item) => item.id === next.mediaID);
      playItem(next.mediaID, next.title || queued?.title || "");
    },
    [playItem, queue],
  );

  const goToQueueItem = useCallback(
    (item: PlayQueueItem | undefined) => {
      if (item) playItem(item.id, item.title);
    },
    [playItem],
  );
  // The server's next issuance, unless the class filter has excluded it
  // (CORE-1732): playback-info is not asked again when a learned class changes
  // the declared next item, so a card queue's issuance of another class stays
  // on the info document after the queue dropped it.
  // An audio card queue's issuance counts only while it is still the queue's
  // successor: playback-info is not asked again when shuffle or repeat changes
  // that item.
  // Plays-alone Media continues into nothing (CORE-3147), even when playback-info
  // issued a successor before the media read said so.
  const reportedNext =
    sourceRun || ((playsAloneRead || isStandaloneMovie) && !serverQueueRun)
      ? undefined
      : (state.info?.next ?? undefined);
  const issuedNext =
    serverQueueRun || (catalogQueue && playingClass === "audio")
      ? state.mediaID === mediaId && reportedNext?.mediaID === nextInQueue?.id
        ? reportedNext
        : undefined
      : admissibleNext(reportedNext, catalogQueue, playingClass, learnedClasses);
  // Now Playing's Up Next (CORE-1637): the next items of the queue driving
  // playback in play order, else the server's chain of next issuances.
  const upNextItems = useMemo<UpNextItem[]>(() => {
    if (serverQueueRun) {
      return upcomingItems(
        musicQueue?.rows,
        mediaId,
        reorder ? playModes : DEFAULT_PLAY_MODES,
        3,
        (row) => playableMusic(row) && !skippedIDs.has(row.id),
      );
    }
    if (queue?.length)
      return upcomingItems<MusicQueueRow | PlayQueueItem>(
        queue,
        mediaId,
        reorder ? playModes : DEFAULT_PLAY_MODES,
        3,
        (item) => !skippedIDs.has(item.id),
      );
    const items: UpNextItem[] = [];
    for (let next = issuedNext; next && items.length < 3; next = next.next ?? undefined) {
      if (!skippedIDs.has(next.mediaID)) {
        items.push({ id: next.mediaID, title: next.title ?? "" });
      }
    }
    return items;
  }, [
    serverQueueRun,
    musicQueue?.rows,
    queue,
    mediaId,
    reorder,
    playModes,
    issuedNext,
    skippedIDs,
  ]);
  const endedAdvanceRef = useRef<((source?: "video" | "gapless") => void) | null>(null);
  const handleGaplessSegmentEnded = useCallback((endedID: string) => {
    if (endedID === mediaIdRef.current) endedAdvanceRef.current?.("gapless");
  }, []);
  // Decode early, then let the ended read authorize both the sound and the route.
  const confirmGaplessAdvance = useGaplessAudio({
    videoRef,
    mediaID: mediaId || "",
    stream: state.stream,
    next: serverQueueRun ? issuedNext : reportedNext,
    advanceID: sourceRun ? undefined : (nextInQueue?.id ?? issuedNext?.mediaID),
    // Adopting a playing queue invalidates even a decoded native successor.
    // Disabling the join hands the current track back to the media element.
    enabled:
      !sourceRun &&
      resolvedPrefs.gaplessPlayback &&
      !trimSilenceActive &&
      playing &&
      showAudioStage &&
      !karaokeSong &&
      !partyLeads &&
      !multipart &&
      !sleepEndsItem &&
      playModes.repeat !== "one" &&
      state.mediaID === (mediaId || "") &&
      (serverQueueRun ? !!issuedNext : !!(nextInQueue || issuedNext?.streams)),
    waitForAdvance: serverQueueRun || queueEditPending,
    onSegmentEnded: handleGaplessSegmentEnded,
  });
  // "pick" plays an Up Next item the fresh read still holds as playable.
  type QueueAction = "start" | "next" | "previous" | "ended" | "pick";
  const [failedAction, setFailedAction] = useState<{
    action: QueueAction;
    pick?: string;
    route: typeof queueRoute;
  }>();
  const retryAction = failedAction?.route === queueRoute && !epoch?.aborted && failedAction.action;
  const pendingQueueAction = useRef<{ action: QueueAction } | null>(null);
  const activeQueueRoute = useRef(queueRoute);
  const playItemRef = useRef(playItem);
  useLayoutEffect(() => {
    playItemRef.current = playItem;
  }, [playItem]);
  useLayoutEffect(() => {
    const prev = activeQueueRoute.current;
    activeQueueRoute.current = queueRoute;
    const sameSession =
      prev.mediaId === queueRoute.mediaId &&
      prev.identity === queueRoute.identity &&
      prev.epoch === queueRoute.epoch &&
      prev.profileID === queueRoute.profileID;
    // Keep a resumed action alive when only queueProfile commits null -> convertedProfile.
    if (
      !sameSession ||
      (prev.queueProfile !== null && prev.queueProfile !== queueRoute.queueProfile)
    ) {
      pendingQueueAction.current = null;
    }
  }, [queueRoute]);
  useLayoutEffect(
    () => () => {
      pendingQueueAction.current = null;
    },
    [],
  );

  const handleQueueAction = useCallback(
    async (
      item: PlayQueueItem,
      callerIdentity: string | null,
      placement: QueuePlacementAction = "next",
    ) => {
      if (callerIdentity && identity && callerIdentity !== identity) return false;
      const converted =
        convertedProfileRef.current?.identity === identity
          ? convertedProfileRef.current.profileID
          : undefined;
      const activeServerProfile = queueProfile ?? converted;
      if (activeServerProfile) {
        const expected = activeServerProfile || profileID || getExpectedProfile?.() || undefined;
        await editServerQueue({
          mediaID: item.id,
          placement,
          expectedProfileID: expected,
          expectedIdentity:
            expectedIdentity && expected === expectedIdentity.profileID
              ? expectedIdentity
              : undefined,
          currentPlayingMediaID: () => playingAnchorRef.current,
          signal: isCurrent()?.signal,
          applyConfirmed: applyConfirmedSnapshot,
          onIdentityChanged: invalidateMusicQueue,
        });
        if (
          placement === "next" &&
          playingAnchorRef.current &&
          item.id !== playingAnchorRef.current
        ) {
          pinNextInShuffleOrder(playingAnchorRef.current, item.id);
        }
        return true;
      }
      const playingMediaID = mediaIdRef.current;
      if (!playingMediaID) return false;
      if (item.id === playingMediaID) {
        throw new Error("Cannot requeue the currently playing track");
      }
      const knownPlayingClass =
        (infoIsCurrent ? state.info?.mediaClass : undefined) ||
        (isAudio ? "audio" : undefined) ||
        entryClass ||
        playQueueMediaClass(playingMediaID);
      const sessionIsAudio =
        knownPlayingClass === "audio" ||
        (!knownPlayingClass &&
          (playQueueHolds(playingMediaID)
            ? item.mediaClass === "audio"
            : (activeRawQueue?.some((queuedItem) => queuedItem.mediaClass === "audio") ?? false)));
      if (!sessionIsAudio) {
        if (placement !== "next") return false;
        const effectiveIdentity = callerIdentity ?? identity;
        const nextQueue = insertQueueNext(activeRawQueue, playingMediaID, navTitle, item);
        setLocalQueueOverride({
          identity: effectiveIdentity,
          queue: nextQueue,
          explicit: true,
        });
        if (onAdvanceDocked) {
          const baseState = entry.state && typeof entry.state === "object" ? entry.state : {};
          onAdvanceDocked({
            ...entry,
            state: {
              ...baseState,
              ...navState,
              queue: nextQueue,
              ...(effectiveIdentity ? { queueIdentity: effectiveIdentity } : {}),
            },
          });
        }
        return true;
      }

      const targetProfile = profileID ?? getExpectedProfile?.();
      await convertCatalogAndApplyEdit({
        resolveCatalogIDs: async () => {
          const signal = isCurrent()?.signal;
          if (playQueueHolds(playingMediaID)) {
            const all = await readAllPlayQueueItems(signal);
            if (all && all.length > 0) {
              return all
                .filter((q) => q.mediaClass !== "image" && q.mediaClass !== "video")
                .map((q) => q.id);
            }
          }
          const fullCatalog = fullCatalogQueueFor(identity, activeRawQueue, navState.catalogKey) ??
            activeRawQueue ?? [{ id: playingMediaID, title: navTitle }];
          return queueForPlaying(fullCatalog, playingMediaID)
            .filter((q) => q.mediaClass !== "image" && q.mediaClass !== "video")
            .map((q) => q.id);
        },
        currentMediaID: playingMediaID,
        editMediaID: item.id,
        placement,
        expectedProfileID: targetProfile,
        expectedIdentity:
          expectedIdentity && targetProfile === expectedIdentity.profileID
            ? expectedIdentity
            : undefined,
        isStillCurrent: () => activeQueueRoute.current.mediaId === playingMediaID && !!isCurrent(),
        applyConfirmed: applyConfirmedSnapshot,
        onIdentityChanged: invalidateMusicQueue,
        onConverted: (_snap, convertedProfile) => {
          convertedProfileRef.current = {
            identity,
            profileID: convertedProfile,
          };
          convertedDuringPlayRef.current = {
            mediaID: playingMediaID,
            startID: navState.startID,
            tracks: navState.tracks,
          };
          leavePlayQueue(playQueueHandle());
          if (placement === "next" && item.id !== playingMediaID) {
            pinNextInShuffleOrder(playingMediaID, item.id);
          }
          const nextParams = new URLSearchParams(searchRef.current);
          nextParams.set(MUSIC_QUEUE_PARAM, convertedProfile);
          const search = `?${nextParams.toString()}`;
          if (dockedRef.current && onAdvanceDockedRef.current) {
            onAdvanceDockedRef.current({
              mediaId: playingMediaID,
              state: { selectPartyTitle: false },
              search,
            });
          } else {
            navigateRef.current(`${mediaPath("watch", playingMediaID)}${search}`, {
              replace: true,
              state: { selectPartyTitle: false },
            });
          }
        },
        signal: isCurrent()?.signal,
      });
      return true;
    },
    [
      identity,
      queueProfile,
      profileID,
      expectedIdentity,
      isCurrent,
      applyConfirmedSnapshot,
      invalidateMusicQueue,
      isAudio,
      entryClass,
      activeRawQueue,
      navTitle,
      onAdvanceDocked,
      entry,
      navState,
    ],
  );
  useEffect(() => {
    setActivePlayNextHandler(handleQueueAction);
    return () => setActivePlayNextHandler(null);
  }, [handleQueueAction]);

  const runQueueAction = useCallback(
    async (action: QueueAction, pick?: string) => {
      // The track ending on its own mid-fade is not a newer choice: Play now
      // still wins, so the end moves its skip on at once instead of picking.
      if (action !== "ended") {
        cancelFadeAdvance();
        if (videoRef.current) handBack(videoRef.current);
      } else if (finishFadeAdvance()) return;
      // Record arrival before awaiting pending edits so track-end never overrides
      // an explicit "Play queue" or Up Next pick queued behind an edit.
      if (
        action === "ended" &&
        (pendingQueueAction.current?.action === "start" ||
          pendingQueueAction.current?.action === "pick")
      ) {
        return;
      }
      const startMediaID = mediaId;
      const request = { action };
      pendingQueueAction.current = request;
      let endAdvance: (() => void) | null = null;
      try {
        while (hasPendingQueueEdits()) {
          await waitForPendingQueueEdits();
          if (pendingQueueAction.current !== request || !isCurrent()) return;
        }
        endAdvance = action === "ended" || action === "start" ? null : beginQueueAdvance();
        const liveRoute = activeQueueRoute.current;
        const converted =
          convertedProfileRef.current?.identity === liveRoute.identity
            ? convertedProfileRef.current.profileID
            : null;
        const effectiveProfile = converted ?? liveRoute.profileID;
        const matches =
          !!effectiveProfile && (queueMatchesProfileRef.current || converted === effectiveProfile);
        if (
          !effectiveProfile ||
          (action !== "start" && !matches) ||
          liveRoute.mediaId !== startMediaID ||
          liveRoute.identity !== queueRoute.identity ||
          liveRoute.epoch !== queueRoute.epoch ||
          !isCurrent() ||
          pendingQueueAction.current !== request
        ) {
          return;
        }
        let seqBeforeRead = currentEditSeq();
        let rows = await refreshMusicQueue(true);
        // Only non-blocking readers ("ended" / "start") re-wait on edits; explicit
        // advances already block new edits with `beginQueueAdvance()`, avoiding deadlock.
        while (
          endAdvance === null &&
          pendingQueueAction.current === request &&
          (hasPendingQueueEdits() || currentEditSeq() !== seqBeforeRead)
        ) {
          await waitForPendingQueueEdits();
          if (pendingQueueAction.current !== request || !isCurrent()) return;
          seqBeforeRead = currentEditSeq();
          rows = await refreshMusicQueue(true);
        }
        if (pendingQueueAction.current !== request) return;
        pendingQueueAction.current = null;
        if (rows === undefined || !isCurrent()) return;
        // A Play now chosen while this read ran keeps its pick over the refreshed queue's.
        if (action === "ended" && finishFadeAdvance()) return;
        if (rows === null) {
          setFailedAction({ action, pick, route: liveRoute });
          return;
        }
        setFailedAction(undefined);
        if (action === "start") {
          const playableRows = rows.filter(playableMusic);
          const firstIdx = nextUnskippedIndex(playableRows, 0, 1, skippedIDsRef.current);
          const first = firstIdx >= 0 ? playableRows[firstIdx] : undefined;
          if (!first) return;
          setMusicQueueOpen(false);
          if (first.id === mediaId) {
            restart(0);
            if (queueMatchesProfile) return;
          }
          playItemRef.current(first.id, "", true, effectiveProfile);
        } else if (action === "pick") {
          // A Watch Party that took the lead during the read keeps it.
          const target = rows.find((row) => row.id === pick && playableMusic(row))?.id;
          if (target && !partyLeadsRef.current) {
            playItemRef.current(target, "", true, effectiveProfile, true);
          }
        } else {
          // Repeat is resolved against the fresh read too: the item plays again
          // only while the queue still holds it as playable.
          const replay = () => {
            if (rows.some((row) => row.id === mediaId && playableMusic(row))) restart(0);
          };
          if (action === "ended" && playModes.repeat === "one") return replay();
          const neighbours = resolveUnskippedNeighbours(
            eligibleServerRows(rows, mediaId, reorder, playModes),
            mediaId,
            skippedIDsRef.current,
            playModes.repeat === "all",
          );
          const target = (action === "previous" ? neighbours.previous : neighbours.next)?.id;
          if (!target) {
            if (action === "ended") {
              if (playModes.repeat === "all" && !skippedIDsRef.current.has(mediaId))
                return replay();
              endedWithoutNext.current = mediaId;
            }
            return;
          }
          endedWithoutNext.current = null;
          if (action === "ended") confirmGaplessAdvance(target);
          playItemRef.current(target, "", true, effectiveProfile);
        }
      } finally {
        if (pendingQueueAction.current === request) {
          pendingQueueAction.current = null;
        }
        endAdvance?.();
      }
    },
    [
      identity,
      profileID,
      queueMatchesProfile,
      queueRoute,
      isCurrent,
      refreshMusicQueue,
      mediaId,
      restart,
      confirmGaplessAdvance,
      reorder,
      playModes,
    ],
  );
  const runQueueActionRef = useRef(runQueueAction);
  runQueueActionRef.current = runQueueAction;
  const runCatalogAdvance = useCallback(
    (action: "next" | "previous" | "ended" | "pick", fallback: () => void, pick?: string) => {
      const converted =
        convertedProfileRef.current?.identity === identity
          ? convertedProfileRef.current.profileID
          : null;
      if (!hasPendingQueueEdits() && !converted) {
        fallback();
        return;
      }
      if (
        action === "ended" &&
        (pendingQueueAction.current?.action === "start" ||
          pendingQueueAction.current?.action === "pick")
      ) {
        return;
      }
      const startMediaID = mediaId;
      const startEpoch = epoch;
      const startIdentity = identity;
      const request = action === "pick" ? { action } : null;
      if (request) {
        pendingQueueAction.current = request;
      }
      void (async () => {
        try {
          while (hasPendingQueueEdits()) {
            await waitForPendingQueueEdits();
            if (request && pendingQueueAction.current !== request) return;
          }
          if (request && pendingQueueAction.current !== request) return;
          if (startEpoch?.aborted || mediaIdRef.current !== startMediaID || !isCurrent()) return;
          const serverProfile =
            convertedProfileRef.current?.identity === startIdentity
              ? convertedProfileRef.current.profileID
              : queueProfileRef.current;
          if (serverProfile) {
            await runQueueActionRef.current(action, pick);
            return;
          }
          if (request && pendingQueueAction.current === request) {
            pendingQueueAction.current = null;
          }
          fallback();
        } finally {
          if (request && pendingQueueAction.current === request) {
            pendingQueueAction.current = null;
          }
        }
      })();
    },
    [identity, mediaId, epoch, isCurrent],
  );
  useEffect(() => {
    retryEnded.current = () => void runQueueAction("ended");
  }, [runQueueAction]);
  useEffect(() => {
    // Another item started: the one that ended without a next is behind us.
    if (endedWithoutNext.current !== mediaId) endedWithoutNext.current = null;
  }, [mediaId]);
  const retryMusicQueue = () =>
    retryAction ? void runQueueAction(retryAction, failedAction?.pick) : void refreshMusicQueue();
  const playUpNext = useCallback(
    (item: UpNextItem) => {
      if (videoRef.current) handBack(videoRef.current);
      if (serverQueueRun) {
        void runQueueAction("pick", item.id);
        return;
      }
      runCatalogAdvance(
        "pick",
        () => playItem(item.id, item.title, true, undefined, true),
        item.id,
      );
    },
    [serverQueueRun, runQueueAction, runCatalogAdvance, playItem, videoRef],
  );
  const pickQueueItem = useCallback(
    (item: PlayQueueItem) => {
      if (videoRef.current) handBack(videoRef.current);
      runCatalogAdvance(
        "pick",
        () => playItem(item.id, item.title, true, undefined, true),
        item.id,
      );
    },
    [runCatalogAdvance, playItem, videoRef],
  );
  const isAllowedSkipped =
    !!mediaId && (navState.allowSkipped === true || allowedSkippedRef.current === mediaId);
  useEffect(() => {
    if (
      serverQueueRun ||
      partyLeads ||
      !mediaId ||
      (entryClass !== "audio" && playingClass !== "audio") ||
      isAllowedSkipped ||
      !orderedCatalog?.length
    ) {
      return;
    }
    if (!skippedIDs.has(mediaId)) return;
    const idx = orderedCatalog.findIndex((item) => item.id === mediaId);
    if (idx !== 0) return;
    const nextIdx = nextUnskippedIndex(
      orderedCatalog,
      idx + 1,
      1,
      skippedIDs,
      playModes.repeat === "all",
    );
    if (nextIdx >= 0 && nextIdx !== idx) {
      const nextItem = orderedCatalog[nextIdx]!;
      playItem(nextItem.id, nextItem.title);
    }
  }, [
    serverQueueRun,
    partyLeads,
    mediaId,
    entryClass,
    playingClass,
    isAllowedSkipped,
    orderedCatalog,
    skippedIDs,
    playModes.repeat,
    playItem,
  ]);
  const handleToggleAlwaysSkip = useCallback(
    (item: PlayQueueItem) => {
      const wasSkipped = skippedIDs.has(item.id);
      toggleAlwaysSkip(item.id);
      if (wasSkipped || item.id !== mediaId || partyLeads) return;
      if (allowedSkippedRef.current === item.id) allowedSkippedRef.current = null;
      const nextSkipped = new Set(skippedIDs);
      nextSkipped.add(item.id);
      if (serverQueueRun) {
        const rows = latestQueueRows() ?? musicQueue?.rows;
        if (!rows) return;
        const neighbours = resolveUnskippedNeighbours(
          eligibleServerRows(rows, mediaId, reorder, playModes),
          mediaId,
          nextSkipped,
          playModes.repeat === "all",
        );
        const effectiveProfile =
          convertedProfileRef.current?.identity === identity
            ? convertedProfileRef.current.profileID
            : profileID;
        if (neighbours.next && effectiveProfile) {
          if (videoRef.current) handBack(videoRef.current);
          playItem(neighbours.next.id, "", true, effectiveProfile);
        }
        return;
      }
      if (!orderedCatalog?.length) return;
      const neighbours = resolveUnskippedNeighbours(
        orderedCatalog,
        mediaId,
        nextSkipped,
        reorder && playModes.repeat === "all",
      );
      if (neighbours.next) {
        if (videoRef.current) handBack(videoRef.current);
        playItem(neighbours.next.id, neighbours.next.title);
      }
    },
    [
      skippedIDs,
      toggleAlwaysSkip,
      mediaId,
      partyLeads,
      serverQueueRun,
      latestQueueRows,
      musicQueue?.rows,
      reorder,
      playModes,
      identity,
      profileID,
      playItem,
      orderedCatalog,
    ],
  );
  const nativeNext = useMemo(() => {
    if (partyLeads) return undefined;
    if (serverQueueRun) {
      return nextInQueue
        ? () => {
            const elapsed = videoRef.current?.currentTime ?? 0;
            if (station && mediaId && elapsed > 0 && elapsed < 20) {
              void recordEarlySkip(station, mediaId, elapsed, upcomingRadioIDs, mediaId).then(
                (ok) => {
                  if (ok) void refreshMusicQueue(true);
                },
              );
            }
            void runQueueAction("next");
          }
        : undefined;
    }
    if (nextInQueue) return () => runCatalogAdvance("next", () => goToQueueItem(nextInQueue));
    if (issuedNext?.streams) {
      return () => runCatalogAdvance("next", () => advanceToNext(issuedNext));
    }
    return undefined;
  }, [
    partyLeads,
    serverQueueRun,
    nextInQueue,
    issuedNext,
    runQueueAction,
    runCatalogAdvance,
    goToQueueItem,
    advanceToNext,
    station,
    mediaId,
    upcomingRadioIDs,
    refreshMusicQueue,
    videoRef,
  ]);
  // The current way to open an item: docking mid-fade changes it (CORE-3352).
  const playNext = sourceRun ? sourceRun.onNext : nativeNext;
  const openNextRef = useRef({ playNext, goToQueueItem, advanceToNext });
  useLayoutEffect(() => {
    openNextRef.current = { playNext, goToQueueItem, advanceToNext };
  }, [playNext, goToQueueItem, advanceToNext]);
  // A card queue names its own previous item; without one, a Play all queue
  // that holds this item may (stepping back keeps that queue going).
  const playAllPrevious = useMemo(
    () =>
      serverQueueRun || queue || !mediaId || isStandaloneMovie
        ? null
        : previousInPlayQueue(mediaId),
    [serverQueueRun, queue, mediaId, isStandaloneMovie],
  );
  const nativePrevious = useMemo(() => {
    if (serverQueueRun) {
      return previousInQueue ? () => void runQueueAction("previous") : undefined;
    }
    if (previousInQueue) {
      return () => runCatalogAdvance("previous", () => goToQueueItem(previousInQueue));
    }
    if (playAllPrevious) {
      return () =>
        runCatalogAdvance("previous", () => playItem(playAllPrevious.id, playAllPrevious.title));
    }
    return undefined;
  }, [
    serverQueueRun,
    runQueueAction,
    runCatalogAdvance,
    previousInQueue,
    playAllPrevious,
    goToQueueItem,
    playItem,
  ]);
  // For music, Previous restarts the current track to 0:00 once past 3s, and
  // steps to the previous track at <= 3s.
  const stepPrevious = sourceRun ? sourceRun.onPrevious : nativePrevious;
  const playPrevious = useMemo(() => {
    if (!stepPrevious) return undefined;
    if (!showAudioStage) return stepPrevious;
    return () => {
      const video = videoRef.current;
      const id = mediaId || "";
      const gaplessActive = Boolean(video && id && isGaplessPlaying(video, id));
      const elapsed = multipart
        ? multipart.position()
        : video
          ? gaplessActive
            ? heardTime(video, id)
            : video.currentTime
          : 0;
      if (elapsed > 3) {
        if (multipart) {
          multipart.seek(0);
          return;
        }
        if (video && gaplessActive && seekGapless(video, id, 0)) {
          return;
        }
        if (video) {
          if (gaplessActive) {
            pauseGapless(video, id);
            handBack(video);
          }
          video.currentTime = 0;
          if (gaplessActive && video.paused) {
            const started = video.play();
            if (started && typeof started.catch === "function") void started.catch(() => {});
          }
        } else {
          restart(0);
        }
        return;
      }
      stepPrevious();
    };
  }, [stepPrevious, showAudioStage, videoRef, mediaId, multipart, restart]);
  // Neighbour titles and the audio Playing next card (CORE-3216).
  const previousTitle = sourceRun
    ? sourceRun.previousTitle
    : playPrevious
      ? previousInQueue?.title || playAllPrevious?.title || undefined
      : undefined;
  const nextTitle = sourceRun
    ? sourceRun.nextTitle
    : playNext
      ? nextInQueue?.title || issuedNext?.title || undefined
      : undefined;
  // Repeat one replays this item and an end-of-item sleep timer stops here, so
  // neither is followed by the queue's next title (CORE-3240).
  const announcesNext = !!nextTitle && !sleepEndsItem && playModes.repeat !== "one";
  const playingNext = usePlayingNext({
    videoRef,
    itemKey: stage.key,
    enabled: isAudio && playing && announcesNext,
    multipart,
  });
  // The card shows the next item's picture and artist from its own media read,
  // through the same scoped (server queue) or plain read as the stage, made
  // when the card appears so a track nobody waits out costs no extra read.
  const nextID = !sourceRun && playNext ? nextInQueue?.id || issuedNext?.mediaID || "" : "";
  const prewarmedNextRef = useRef<string | null>(null);
  useEffect(() => {
    const video = videoRef.current;
    if (
      !video ||
      !playerAttached ||
      !playing ||
      !nextID ||
      sleepEndsItem ||
      playModes.repeat === "one"
    ) {
      return;
    }
    const prewarmKey = `${stage.key}:${nextID}`;
    const maybePrewarmNext = () => {
      if (prewarmedNextRef.current === prewarmKey || video.ended) return;
      const duration =
        multipart?.durationSeconds || state.info?.timeline?.durationSeconds || video.duration;
      const position = multipart?.position() ?? video.currentTime;
      if (
        Number.isFinite(duration) &&
        duration > 0 &&
        Number.isFinite(position) &&
        duration - position <= 30
      ) {
        prewarmedNextRef.current = prewarmKey;
        prewarmPlayback(nextID, "transcode");
      }
    };
    maybePrewarmNext();
    const events = ["timeupdate", "seeked", "durationchange"] as const;
    for (const name of events) video.addEventListener(name, maybePrewarmNext);
    return () => {
      for (const name of events) video.removeEventListener(name, maybePrewarmNext);
    };
  }, [
    videoRef,
    playerAttached,
    playing,
    nextID,
    stage.key,
    sleepEndsItem,
    playModes.repeat,
    multipart,
    state.info?.timeline?.durationSeconds,
  ]);
  const [nextRead, setNextRead] = useState<{
    key: string;
    info: GenericMediaInfo | null;
  } | null>(null);
  // Each appearance reads afresh, for the viewer it shows to: a card that hides
  // and comes back never shows an earlier read's picture (CORE-3353).
  const nextReadKey = JSON.stringify([queueRoute, nextID, stageOwner]);
  const cardShown = showAudioStage && !docked && playingNext.visible && announcesNext;
  useEffect(() => {
    if (!cardShown) setNextRead(null);
    if (!nextID || !cardShown || !queueTitlesAllowed) return;
    const controller = new AbortController();
    const settle = (info: GenericMediaInfo | null) => {
      if (!controller.signal.aborted && !epoch?.aborted) setNextRead({ key: nextReadKey, info });
    };
    const read = serverQueueRun ? readMedia : fetchMedia;
    void read(nextID, controller.signal).then(settle, () => settle(null));
    return () => controller.abort();
  }, [nextID, nextReadKey, cardShown, queueTitlesAllowed, epoch, serverQueueRun, readMedia]);
  const nextInfo = nextRead?.key === nextReadKey ? nextRead.info : null;
  const nextArtworkURL = nextInfo
    ? nextInfo.artworkSlots?.poster || nextInfo.artworkSlots?.thumb || ""
    : "";
  const nextArtist = nextInfo ? personLine(nextInfo.credits ?? NO_CREDITS) : "";
  // Play now leaves the card at once and fades the playing track out into the
  // next. It starts the item the card names at once. On the server queue it
  // does not wait for a fresh queue read first, as Next does: on a slow server
  // that read held the skip until the countdown ran out on its own.
  const playNowTarget =
    serverQueueRun && queueMatchesProfile && profileID ? nextInQueue?.id : undefined;
  const playNow = playNext
    ? () => {
        playingNext.dismiss();
        const chosenUnder = getIdentityEpochSignal();
        // A gapless join already scheduled would start the next track where
        // the playing one ends, under the fade or after it (CORE-3352): the
        // skip retires it at once, so only the playing item fades out and the
        // element plays the named item from its start.
        const video = videoRef.current;
        if (video) skipJoin(video, mediaId || "");
        // The skip plays the item the card named at the click, opened the
        // current way: a reorder mid-fade does not change it, docking does.
        const queued = serverQueueRun ? undefined : nextInQueue;
        const issued = serverQueueRun || queued || !issuedNext?.streams ? undefined : issuedNext;
        const advance = playNowTarget
          ? () => {
              // A queue read mid-fade that drops or locks the named item
              // (CORE-3361) declines the skip: the track fades back in, and
              // its own end reads the queue afresh as usual.
              const rows = latestQueueRows();
              if (!rows?.some((row) => row.id === playNowTarget && playableMusic(row))) {
                return false;
              }
              endedWithoutNext.current = null;
              playItemRef.current(playNowTarget, "", true, profileID);
            }
          : queued
            ? () => openNextRef.current.goToQueueItem(queued)
            : issued
              ? () => openNextRef.current.advanceToNext(issued)
              : () => openNextRef.current.playNext?.();
        // A relock mid-fade voids a choice made under the revealed session. The
        // skip still holds the track's end: the relock, not the old queue, decides
        // what plays next. Withdrawn without moving on, the item joins its next
        // one again (CORE-3360).
        const left = mediaId || "";
        fadeAdvance(
          video,
          () => (chosenUnder?.aborted ? undefined : advance()),
          video ? () => rejoinSkip(video, left) : undefined,
        );
      }
    : undefined;
  // Anything else that changes what plays (another item, a relock, leaving)
  // drops the skip, so it never overrides the listener's newer choice, and so
  // does an advance withdrawn mid-fade (a Watch Party now leads, the item
  // plays alone): the item fades back in. Docking and reordering do not: the
  // listener still asked for the item the card named. A layout cleanup, so the
  // drop lands before the fade's last frame can run.
  useLayoutEffect(
    () => () => cancelFadeAdvance(),
    [mediaId, stageOwner, epoch, partyLeads, playsAloneRead],
  );
  // The Playlist drawer lists a card queue; a server queue keeps its own panel.
  const drawerQueue = !serverQueueRun && queue && queue.length > 1 ? queue : undefined;
  // When shuffle or repeat-all reorders playback, pass playOrder for the upcoming slice.
  const drawerUpcoming = useMemo(
    () =>
      drawerQueue && reorder
        ? upcomingItems<MusicQueueRow | PlayQueueItem>(
            drawerQueue,
            mediaId,
            playModes,
            drawerQueue.length,
          )
        : undefined,
    [drawerQueue, mediaId, reorder, playModes],
  );
  // When playing a client-side catalog list (e.g. an album page) and the server
  // Play Queue has no playable audio, the Play Queue panel falls back to this list (CORE-3601).
  const musicQueueFallback = useMemo<MusicQueueRow[] | undefined>(() => {
    if (serverQueueRun || !isAudio || !catalogQueue?.length) return undefined;
    // Display-only: an item whose class is not yet known stays unclassed so it
    // is never shown as playable audio; the playing item is known to be audio.
    return catalogQueue.map((item) => ({
      id: item.id,
      title: item.title,
      mediaClass:
        item.mediaClass ??
        learnedClasses[item.id] ??
        (item.id === mediaId && infoIsCurrent ? "audio" : ""),
    }));
  }, [serverQueueRun, isAudio, catalogQueue, learnedClasses, mediaId, infoIsCurrent]);
  const [playlistPinned, setPlaylistPinned] = useState(readPlaylistPinned);
  const [upNextOpen, setUpNextOpen] = useState(readPlaylistPinned);
  const playlistDrawerOpen = Boolean(
    showAudioStage && (upNextOpen || playlistPinned) && drawerQueue,
  );
  const playlistPinnedActive = playlistDrawerOpen && playlistPinned;
  const [ambientChoice, setAmbientChoice] = useAmbientChoice();
  const ambient = ambientChoice && showAudioStage;
  const ambientIdle = useAmbientIdle(ambient && playing, stage.key);

  // Audio moves straight on to the next item when one ends (no countdown card,
  // which suits a film or an episode, not a track).
  // "Are you still watching?" (CORE-1689): after the Profile's run of
  // countdown-started items, the prompt takes the place of the next autoplay.
  // The audio path has no countdown, so it never counts or asks.
  const offerVideoNext =
    infoIsCurrent && !serverQueueRun && !isAudio && !partyLeads && !sleepEndsItem;
  const issuedVideoNext = playableUpNext(issuedNext, declaredNextID);
  const autoplayNext = playerSpec.queue?.autoplayNext === true;
  const stillWatching = useStillWatching({
    videoRef,
    mediaID: mediaId || "",
    after: resolvedPrefs.stillWatchingAfter,
    next: issuedVideoNext,
    enabled: offerVideoNext && autoplayNext,
    onContinue: advanceToNext,
  });
  const offeredNext =
    offerVideoNext && !stillWatching.armed && !stillWatching.prompting ? issuedVideoNext : null;
  const creditsDuration = multipart?.durationSeconds ?? state.info?.timeline?.durationSeconds;
  const episodeCredits = useMemo(
    () =>
      episodeCreditsRanges(
        infoIsCurrent && libraryType === "tv" ? state.markers : [],
        creditsDuration,
      ),
    [infoIsCurrent, libraryType, state.markers, creditsDuration],
  );
  const upNext = useUpNext({
    videoRef,
    attached: playerAttached,
    mediaID: mediaId || "",
    next: offeredNext,
    showCard: look.showFloatingUpNext,
    credits: episodeCredits,
    songScale,
    timeline: multipart,
    autoplay: autoplayNext,
    canAdvance: () => !epoch?.aborted && (inline || !watchPartyDefersUpNext(getWatchParty())),
    onAdvance: advanceToNext,
    onAutoAdvance: (next) => noteAutoAdvance(next.mediaID),
  });
  // Repeat one, or repeat all over a single item, plays the item again from
  // the start (CORE-1637); a fresh start keeps progress reporting going.
  // A server queue resolves repeat in its fresh ended read instead; repeat all
  // loops only a card queue known to hold this item alone.
  const loopItem = sourceRun
    ? sourceRun.repeat?.mode === "one" || (sourceRun.repeat?.mode === "all" && !sourceRun.onNext)
    : !serverQueueRun &&
      (playModes.repeat === "one" ||
        (playModes.repeat === "all" &&
          !skippedIDs.has(mediaId || "") &&
          (catalogNeighbours.selfOnly ||
            (catalogQueue !== undefined && catalogQueue.length <= 1))));
  const advancedForRef = useRef<string | null>(null);
  const playStartRef = useRef<AudioPlayStart | null>(null);
  const lastValidAudioTimeRef = useRef<{ mediaID: string; currentTime: number }>({
    mediaID: "",
    currentTime: 0,
  });
  const prematureRecoveryRef = useRef<string | null>(null);
  const infoDurationRef = useRef(0);
  infoDurationRef.current =
    state.mediaID === mediaId ? (state.info?.timeline?.durationSeconds ?? 0) : 0;
  const handedBackStartIDRef = useRef(dockedStartID);
  useLayoutEffect(() => {
    if (handedBackStartIDRef.current !== dockedStartID) {
      handedBackStartIDRef.current = dockedStartID;
      if (!serverQueueRun && dockedStartID && videoRef.current) {
        handBack(videoRef.current);
      }
    }
  }, [serverQueueRun, dockedStartID, videoRef]);
  useLayoutEffect(() => {
    advancedForRef.current = null;
    playStartRef.current = null;
    prematureRecoveryRef.current = null;
    lastValidAudioTimeRef.current = { mediaID: mediaId || "", currentTime: 0 };
    const video = videoRef.current;
    if (!video) return;
    const id = mediaId || "";
    const clearAdvance = () => {
      if (
        !video.ended &&
        (!Number.isFinite(video.duration) ||
          video.duration <= 0 ||
          video.currentTime < video.duration - 2)
      ) {
        advancedForRef.current = null;
      }
    };
    const recordPlayStart = (force = false) => {
      if (video.paused || !id) return;
      if (!force && playStartRef.current?.mediaID === id) return;
      const elemPos =
        Number.isFinite(video.currentTime) && video.currentTime > 0 ? video.currentTime : 0;
      playStartRef.current = {
        mediaID: id,
        startOffset: elemPos * songScale,
        startedAt: Date.now(),
      };
    };
    const onPlay = () => {
      clearAdvance();
      recordPlayStart(true);
    };
    const onPlaying = () => {
      recordPlayStart(false);
    };
    const onPause = () => {
      if (!video.ended) playStartRef.current = null;
    };
    const onSeeked = () => {
      clearAdvance();
      const elemPos =
        Number.isFinite(video.currentTime) && video.currentTime > 0 ? video.currentTime : 0;
      lastValidAudioTimeRef.current = { mediaID: id, currentTime: elemPos };
      if (video.paused) {
        playStartRef.current = null;
      } else if (id) {
        playStartRef.current = {
          mediaID: id,
          startOffset: elemPos * songScale,
          startedAt: Date.now(),
        };
      }
    };
    const onTimeUpdate = () => {
      if (
        video.ended ||
        video.seeking ||
        !Number.isFinite(video.currentTime) ||
        video.currentTime < 0
      ) {
        return;
      }
      const start = playStartRef.current;
      const knownDuration = infoDurationRef.current;
      if (
        start?.mediaID === id &&
        knownDuration > 10 &&
        start.startOffset < knownDuration - 10 &&
        Date.now() - start.startedAt < 1500 &&
        video.currentTime * songScale >= knownDuration - 10
      ) {
        return;
      }
      lastValidAudioTimeRef.current = { mediaID: id, currentTime: video.currentTime };
    };
    video.addEventListener("play", onPlay);
    video.addEventListener("playing", onPlaying);
    video.addEventListener("pause", onPause);
    video.addEventListener("seeked", onSeeked);
    video.addEventListener("timeupdate", onTimeUpdate);
    return () => {
      video.removeEventListener("play", onPlay);
      video.removeEventListener("playing", onPlaying);
      video.removeEventListener("pause", onPause);
      video.removeEventListener("seeked", onSeeked);
      video.removeEventListener("timeupdate", onTimeUpdate);
    };
  }, [mediaId, dockedStartID, videoNode, videoRef, songScale]);
  useLayoutEffect(() => {
    const video = videoRef.current;
    if (!isAudio || !playing || state.mediaID !== mediaId || !video || partyLeads) return;
    if (!serverQueueRun && !playNext && !loopItem && !queueEditPending) return;
    const advance = (source: "video" | "gapless" = "video") => {
      if (sleepEndsItemRef.current) {
        setSleepTimer(null);
        return;
      }
      // Let an explicit start or Up Next pick finish its read before changing tracks.
      const pending = pendingQueueAction.current?.action;
      if (pending === "start" || pending === "pick") {
        if (!serverQueueRun) handBack(video);
        return;
      }
      // A Play now still fading out owns the advance: the end moves its skip
      // on at once, to the item the listener picked (CORE-3348).
      if (finishFadeAdvance()) return;
      if (source === "video" && !multipart) {
        const infoDuration = state.info?.timeline?.durationSeconds ?? 0;
        const elemDuration =
          Number.isFinite(video.duration) && video.duration > 0 ? video.duration : 0;
        const verdict = checkPrematureAudioEnded({
          currentTime: Number.isFinite(video.currentTime) ? video.currentTime : 0,
          elemDuration,
          infoDuration,
          songScale,
          skipLastSeconds: containerSkips.last,
          playStart: playStartRef.current?.mediaID === mediaId ? playStartRef.current : null,
        });
        if (verdict.premature) {
          console.warn("[beamfall:player] ignored premature audio ended", {
            mediaId,
            currentTime: video.currentTime,
            effectiveDuration: verdict.effectiveDuration,
            elemDuration,
            reason: verdict.reason,
          });
          if (prematureRecoveryRef.current !== mediaId) {
            prematureRecoveryRef.current = mediaId || null;
            const lastValid =
              lastValidAudioTimeRef.current.mediaID === mediaId
                ? lastValidAudioTimeRef.current.currentTime
                : 0;
            const recoveryTime =
              Number.isFinite(lastValid) &&
              lastValid >= 0 &&
              lastValid * songScale < verdict.cutoff - 2.5
                ? lastValid
                : 0;
            if (
              Math.abs(
                (Number.isFinite(video.currentTime) ? video.currentTime : 0) - recoveryTime,
              ) > 0.05
            ) {
              video.currentTime = recoveryTime;
            }
            const resumed = video.play?.();
            if (resumed && typeof resumed.catch === "function") {
              void resumed.catch(() => {});
            }
          }
          return;
        }
      }
      if (advancedForRef.current === mediaId) return;
      if (sourceRun) {
        if (loopItem) restart(0);
        else if (playNext) {
          advancedForRef.current = mediaId || null;
          playNext();
        }
        return;
      }
      if (serverQueueRun) {
        advancedForRef.current = mediaId || null;
        void runQueueAction("ended");
      } else if (hasPendingQueueEdits() || convertedProfileRef.current) {
        if (playModes.repeat === "one") restart(0);
        else {
          if (!loopItem) advancedForRef.current = mediaId || null;
          runCatalogAdvance("ended", () => (loopItem ? restart(0) : playNext?.()));
        }
      } else if (loopItem) {
        restart(0);
      } else {
        advancedForRef.current = mediaId || null;
        playNext?.();
      }
    };
    const onVideoEnded = () => advance("video");
    endedAdvanceRef.current = advance;
    video.addEventListener("ended", onVideoEnded);
    return () => {
      if (endedAdvanceRef.current === advance) endedAdvanceRef.current = null;
      video.removeEventListener("ended", onVideoEnded);
    };
  }, [
    isAudio,
    playing,
    state.mediaID,
    state.info?.timeline?.durationSeconds,
    mediaId,
    partyLeads,
    serverQueueRun,
    runQueueAction,
    runCatalogAdvance,
    playNext,
    sourceRun,
    videoRef,
    loopItem,
    playModes.repeat,
    queueEditPending,
    restart,
    setSleepTimer,
    containerSkips.last,
    multipart,
    songScale,
  ]);
  // A sequenced item that ends with nothing to advance to offers the next one
  // in its sequence, as a choice only (CORE-3013, ADR-0055 §2.4).
  const sequenceNext = useSequenceFinish({
    video: videoNode,
    media,
    mediaID: mediaId || "",
    enabled: isAudio && !docked && !serverQueueRun && !partyLeads && !playNext,
  });
  const [dismissedFinish, setDismissedFinish] = useState<string | null>(null);
  const finishKey = sequenceNext ? `${mediaId}\n${sequenceNext.item.id}` : "";
  // Playing again clears a dismissal, so the next end offers it again.
  if (!sequenceNext && dismissedFinish !== null) setDismissedFinish(null);
  const showSequenceNext = !!sequenceNext && dismissedFinish !== finishKey;
  // The card's appearance reveals chrome once; the card itself stays visible
  // and clickable regardless of auto-hide (player-deferred.css).
  const upNextVisible = upNext.visible || stillWatching.prompting || showSequenceNext;
  useEffect(() => {
    if (upNextVisible) reveal();
  }, [upNextVisible, reveal]);

  // An offered episode successor owns its credits transition. Let the credits
  // play under the card (even after dismissal), and leave manual Skip Credits
  // and all other marker preferences with transport.
  const autoSkip = useAutoSkip({
    videoRef,
    attached: playerAttached,
    markers: state.markers,
    mediaID: mediaId || "",
    prefs: {
      intro: resolvedPrefs.autoSkipIntro,
      recap: resolvedPrefs.autoSkipRecap,
      credits:
        resolvedPrefs.autoSkipCredits &&
        !(look.showFloatingUpNext && offeredNext && episodeCredits.length > 0),
      ad: resolvedPrefs.autoSkipAd,
    },
    songScale,
    autoSkipLead: watchParty.autoSkipLead,
    seekToPartySkip: watchParty.seekToPartySkip,
    partySeekAutoSkip,
    solo: inline,
  });

  // Browser Media Session (ADR-0084 §43): mirror transport state to the OS and
  // route OS transport intents back through the engine-owned <video> and the
  // same next-item advance the Up Next card uses. A surface, not authority.
  const people = personLine(credits);
  useMediaSession({
    videoRef,
    active: playing,
    mediaID: mediaId || "",
    title: navTitle,
    artist: people,
    album: collection?.title,
    artworkURL,
    multipart,
    onNextTrack: playNext,
    onPreviousTrack: playPrevious,
    songScale,
    skipBack,
    skipForward,
  });

  // A film keeps the screen awake while it plays (CORE-0405); audio does not.
  useWakeLock(videoRef, playing && !isAudio);

  // A relock during playback drops restricted content from every view at once
  // (ADR-0004). If the session relocks while this restricted Media is playing,
  // pause the stream so nothing keeps rendering behind the terminal block.
  useEffect(() => {
    if (!revealed && videoRef.current) {
      videoRef.current.pause();
    }
  }, [revealed, videoRef]);

  const watchPartyFollower =
    watchParty.party.lead &&
    !watchParty.party.isHost &&
    (watchParty.party.status === "active" || watchParty.party.status === "joining");
  const videoClickOverlayOpen =
    menuOpen || partyOpen || upNextOpen || playlistPinned || musicQueueOpen;
  const videoClickOverlayOpenRef = useRef(videoClickOverlayOpen);
  videoClickOverlayOpenRef.current = videoClickOverlayOpen;
  const suppressVideoClickRef = useRef(false);
  const lastStageTouchAtRef = useRef(Number.NEGATIVE_INFINITY);

  useEffect(() => {
    if (!stageMounted || docked) return;
    const onPointerDown = (event: PointerEvent) => {
      if (event.pointerType === "touch") {
        lastStageTouchAtRef.current = performance.now();
      } else {
        lastStageTouchAtRef.current = Number.NEGATIVE_INFINITY;
      }
      suppressVideoClickRef.current = videoClickOverlayOpenRef.current || hasOpenPlayerOverlay();
    };
    const clearSuppressedClick = () => {
      suppressVideoClickRef.current = false;
    };
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("click", clearSuppressedClick);
    window.addEventListener("pointercancel", clearSuppressedClick);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("click", clearSuppressedClick);
      window.removeEventListener("pointercancel", clearSuppressedClick);
    };
  }, [stageMounted, docked]);

  const onVideoClick = useCallback(
    (event: React.MouseEvent<HTMLVideoElement>) => {
      if (docked || !playing || showAudioStage || watchPartyFollower) return;
      if (
        videoClickOverlayOpenRef.current ||
        suppressVideoClickRef.current ||
        hasOpenPlayerOverlay()
      ) {
        suppressVideoClickRef.current = false;
        return;
      }
      const pointerType = (event.nativeEvent as Partial<PointerEvent>).pointerType;
      if (pointerType === "touch") {
        lastStageTouchAtRef.current = Number.NEGATIVE_INFINITY;
        return;
      }
      if (!pointerType && performance.now() - lastStageTouchAtRef.current < 1000) {
        lastStageTouchAtRef.current = Number.NEGATIVE_INFINITY;
        return;
      }
      toggleVideoPlayback(videoRef.current ?? event.currentTarget);
    },
    [docked, playing, showAudioStage, watchPartyFollower, videoRef],
  );
  // Docked, there is no block to show: a relock (revealed turning false)
  // closes the mini player. Only the transition counts; ordinary browsing is
  // unrevealed, and docking must not pause it.
  const wasRevealed = useRef(revealed);
  useEffect(() => {
    if (wasRevealed.current && !revealed && advancesInPlace) onStop?.();
    wasRevealed.current = revealed;
  }, [revealed, advancesInPlace, onStop]);

  // The host keeps an audio Media playing once the watch route closes
  // (CORE-1633); anything else stops with the route. Docked, a terminal block,
  // a playback error, or an advance into a Media that is not audio ends
  // playback instead.
  const audioMedia = state.info ? isAudio : entryClass === "audio" || advancing;
  useEffect(() => {
    onAudioChange?.(audioMedia);
  }, [audioMedia, onAudioChange]);
  const dockedEnds =
    docked &&
    (!queueAllowed ||
      state.phase === "terminal" ||
      state.phase === "message" ||
      (infoIsCurrent && state.info?.mediaClass !== "audio"));
  useEffect(() => {
    if (dockedEnds) onStop?.();
  }, [dockedEnds, onStop]);

  // Back to the full player from the mini player: the watch route for the
  // same entry, which re-attaches to the playing engine.
  const openFullPlayer = useCallback(() => {
    const carried =
      !serverQueueRun && entry.state && typeof entry.state === "object" ? entry.state : {};
    navigate(`${mediaPath("watch", mediaId)}${entry.search}`, {
      state: {
        ...carried,
        ...(!serverQueueRun && activeRawQueue
          ? {
              queue: activeRawQueue,
              ...(queueIdentity ? { queueIdentity } : {}),
              ...(navState.catalogKey ? { catalogKey: navState.catalogKey } : {}),
              ...(explicitQueue ? { explicitQueue: true } : {}),
              ...(navState.queueScope ? { queueScope: navState.queueScope } : {}),
            }
          : {}),
        skipPrePlay: true,
        selectPartyTitle: false,
      },
    });
  }, [
    navigate,
    mediaId,
    entry.state,
    entry.search,
    serverQueueRun,
    activeRawQueue,
    queueIdentity,
    navState.catalogKey,
    navState.queueScope,
    explicitQueue,
  ]);

  // Queue metadata comes from an uncached read for this route and identity.
  useEffect(() => {
    if (!mediaId || !queueTitlesAllowed) return;
    const controller = new AbortController();
    const { signal } = controller;
    const settle = (info: GenericMediaInfo | null, videoQueue?: PlayQueueItem[]) => {
      if (!signal.aborted && !epoch?.aborted) {
        setMediaRead({ route: queueRoute, info, videoQueue });
      }
    };
    // The playback decision takes the successor on its first request. Bound
    // the optional reads so a slow catalog cannot block starting the title.
    let info: GenericMediaInfo | null = null;
    const timeout = bareEntry
      ? window.setTimeout(() => {
          settle(info);
          controller.abort();
        }, 3000)
      : undefined;
    const read = serverQueueRun ? readMedia : fetchMedia;
    void (async () => {
      try {
        info = await read(mediaId, signal);
        const queue =
          bareEntry &&
          !signal.aborted &&
          !epoch?.aborted &&
          info?.id === mediaId &&
          !playQueueHolds(mediaId)
            ? await directVideoQueue(info, signal)
            : undefined;
        settle(info, queue);
      } catch {
        settle(info);
      } finally {
        window.clearTimeout(timeout);
      }
    })();
    return () => {
      window.clearTimeout(timeout);
      controller.abort();
    };
  }, [mediaId, queueTitlesAllowed, epoch, queueRoute, serverQueueRun, readMedia, bareEntry]);

  // Keys edited in this identity epoch keep their local value over a Profile
  // read, which may predate the write. A Profile switch starts a new epoch.
  const editedPrefKeys = useRef({
    epoch: getIdentityEpochSignal(),
    keys: new Set<string>(),
  });
  const editedKeys = useCallback(() => {
    const epoch = getIdentityEpochSignal();
    if (editedPrefKeys.current.epoch !== epoch) editedPrefKeys.current = { epoch, keys: new Set() };
    return editedPrefKeys.current.keys;
  }, []);
  useEffect(() => {
    let current = true;
    void fetchClientPrefs()
      .then((prefs) => {
        if (!current) return;
        setClientPrefsLoaded(true);
        const edited = editedKeys();
        setClientPrefs((local) => [
          ...prefs.filter((pref) => !edited.has(pref.key)),
          ...local.filter((pref) => edited.has(pref.key)),
        ]);
      })
      .catch(() => {});
    return () => {
      current = false;
    };
  }, [mediaId, editedKeys]);

  // Subtitle appearance roams with the Profile (subtitle.* keys, CORE-1681).
  // Writes go out one at a time so a slow earlier write cannot land last, and
  // a write still queued when its identity epoch ends is dropped.
  const prefWrites = useRef<Promise<unknown>>(Promise.resolve());
  const storePrefs = useCallback(
    (entries: ClientPref[]) => {
      const keys = new Set(entries.map((entry) => entry.key));
      const edited = editedKeys();
      for (const key of keys) edited.add(key);
      setClientPrefs((prefs) => [
        ...prefs.filter((pref) => !keys.has(pref.key)),
        ...entries.filter((entry) => entry.value),
      ]);
      const epoch = getIdentityEpochSignal();
      for (const { key, value } of entries) {
        prefWrites.current = prefWrites.current
          .then(() => (epoch?.aborted ? undefined : setClientPref(key, value)))
          .catch(() => {});
      }
    },
    [editedKeys],
  );
  storeLookPrefRef.current = storePrefs;
  const setShowSkipInterval = useCallback(
    (value: SkipInterval | "") => {
      if (!collectionID) return;
      storePrefs([{ key: skipIntervalOverrideKey(collectionID), value }]);
    },
    [collectionID, storePrefs],
  );
  const setSkipIntervalDirection = useCallback(
    (direction: SkipDirection, value: SkipInterval) => {
      saveStoredSkipInterval(effectiveProfileID, direction, value);
      if (direction === "back") setLocalSkipBack(value);
      else setLocalSkipForward(value);
      const entries: ClientPref[] = [
        {
          key: direction === "back" ? PREF_KEYS.skipBack : PREF_KEYS.skipForward,
          value,
        },
      ];
      if (collectionID && showSkipInterval) {
        entries.push({ key: skipIntervalOverrideKey(collectionID), value: "" });
        const otherPrefKey = direction === "back" ? PREF_KEYS.skipForward : PREF_KEYS.skipBack;
        if (!clientPrefs.some((pref) => pref.key === otherPrefKey)) {
          entries.push({ key: otherPrefKey, value: showSkipInterval });
        }
      }
      storePrefs(entries);
    },
    [effectiveProfileID, collectionID, showSkipInterval, clientPrefs, storePrefs],
  );
  const setSubtitleAppearance = useCallback(
    (field: SubtitleAppearanceField, value: string) =>
      storePrefs([
        {
          key: SUBTITLE_APPEARANCE_KEYS[field],
          value: encodeSubtitleAppearance(field, value),
        },
      ]),
    [storePrefs],
  );
  // Reset clears every key, including any the Profile read has not returned yet.
  const resetSubtitleAppearance = useCallback(
    () =>
      storePrefs(
        Object.values(SUBTITLE_APPEARANCE_KEYS).map((key) => ({
          key,
          value: "",
        })),
      ),
    [storePrefs],
  );

  const { open: shareLink, node: shareLinkNode } = useRemoteShare(navTitle || t("brand"));
  // A chosen speed goes to the container's own key while its override is on,
  // else to the item's own key for resumable audio (CORE-3012), else to the
  // Profile's default (CORE-2960).
  const speedKey = containerSpeedKey(collectionID);
  const forContainer = savedSpeed.fromContainer && speedKey !== "";
  const setSpeed = useCallback(
    (next: number) => {
      setSpeedDraft(null);
      storePrefs([
        {
          key: forContainer ? speedKey : mediaSpeed || PREF_KEYS.playbackSpeedDefault,
          value: speedValue(next),
        },
      ]);
    },
    [storePrefs, forContainer, speedKey, mediaSpeed],
  );
  const previewSpeed = useCallback((next: number) => setSpeedDraft(clampSpeed(next)), []);
  // Turning the override on moves the item's own speed to the container, so
  // the override applies here too; turning it off keeps the speed for this item.
  const setSpeedForContainer = useCallback(
    (on: boolean) => {
      if (!speedKey) return;
      const value = storedSpeedValue(speed);
      const writes = [{ key: speedKey, value: on ? value : "" }];
      if (mediaSpeed) writes.push({ key: mediaSpeed, value: on ? "" : value });
      storePrefs(writes);
    },
    [storePrefs, speedKey, speed, mediaSpeed],
  );
  // Bookmarks of this item roam with the Profile in one preference (CORE-3703).
  const bookmarkKey = bookmarksKey(mediaId || "");
  const bookmarks = useMemo(() => bookmarksFor(clientPrefs, mediaId || ""), [clientPrefs, mediaId]);
  const saveBookmarks = useCallback(
    (next: Bookmark[]) => {
      if (bookmarkKey) storePrefs([{ key: bookmarkKey, value: encodeBookmarks(next) }]);
    },
    [storePrefs, bookmarkKey],
  );
  const addBookmarkAt = useCallback(
    (position: number, note: string) => {
      const next = addBookmark(bookmarks, position, note, Date.now());
      if (next) saveBookmarks(next);
      return next !== null;
    },
    [bookmarks, saveBookmarks],
  );
  const deleteBookmark = useCallback(
    (bookmark: Bookmark) => saveBookmarks(removeBookmark(bookmarks, bookmark)),
    [bookmarks, saveBookmarks],
  );
  const setContainerSkip = useCallback(
    (edge: ContainerSkipEdge, seconds: number) => {
      const key = containerSkipKey(edge, collectionID);
      if (key) storePrefs([{ key, value: seconds > 0 ? String(seconds) : "" }]);
    },
    [storePrefs, collectionID],
  );
  const setRemovePauses = useCallback(
    (on: boolean) => storePrefs([{ key: PREF_KEYS.trimSilence, value: encodeBool(on) }]),
    [storePrefs],
  );
  const setGaplessPlayback = useCallback(
    (on: boolean) =>
      storePrefs([{ key: PREF_KEYS.gaplessPlayback, value: encodeGaplessPlayback(on) }]),
    [storePrefs],
  );
  const chooseSleep = useCallback(
    (choice: SleepChoice) => {
      const video = videoRef.current;
      if (choice === "off" || !video) return setSleepTimer(null);
      if (choice === "item") return setSleepTimer({ kind: "item" });
      if (choice === "chapter") {
        const duration =
          multipart?.durationSeconds ??
          playbackDurationSeconds(
            infoIsCurrent ? state.info?.timeline?.durationSeconds : undefined,
            video.duration,
          );
        return setSleepTimer(
          chapterSleep(state.markers, multipart?.position() ?? video.currentTime, duration),
        );
      }
      const minutes = Number(choice);
      setSleepTimer({
        kind: "minutes",
        minutes,
        until: Date.now() + minutes * 60_000,
      });
    },
    [
      videoRef,
      setSleepTimer,
      state.markers,
      multipart,
      infoIsCurrent,
      state.info?.timeline?.durationSeconds,
    ],
  );

  const shareAt = useCallback(
    (seconds: number) => {
      if (mediaId) shareLink(playbackSharePath(mediaId, seconds));
    },
    [mediaId, shareLink],
  );

  function back() {
    if (inline) {
      onStop?.();
      return;
    }
    if (location.key !== "default") navigate(-1);
    else navigate("/", { replace: true });
  }

  // A remote stop ends playback on a known page. Going back could land on an
  // earlier watch route (a remote play-media pushes one) and start that player.
  // The host would dock a closing audio route and keep it playing, so the stop
  // ends host playback first (CORE-1875).
  function stopRemotely() {
    onStop?.();
    if (inline) return;
    navigate(mediaId ? mediaPath("media", mediaId) : "/", { replace: true });
  }

  // A failed initial read leaves queueReady false; docked, the full player's own
  // error and retry are hidden, so the notice shows over the mini player.
  const queueFailureNotice = (queueReady || (docked && queueReadFailed)) &&
    !musicQueueOpen &&
    (retryAction || queueReadFailed) && (
      <div
        className={`${docked ? "fixed" : "absolute"} bottom-24 left-1/2 z-10 flex -translate-x-1/2 items-center gap-3 rounded-md bg-scrim/80 px-3 py-2 text-sm text-on-scrim`}
        role="alert"
      >
        <span>{t("musicQueueReadFailed")}</span>
        <button
          type="button"
          className="rounded-sm underline underline-offset-2"
          onClick={retryMusicQueue}
        >
          {t("tryAgain")}
        </button>
      </div>
    );

  // Docked, the full player stays mounted but hidden, so its media element
  // (and with it playback) outlives the watch route; only the mini player
  // shows. The fragment keeps the element in the same place in both modes.
  // Inline, the page around the player already has its <main>, heading and way
  // back, so the player is a named region without them.
  const Frame = inline ? "section" : "main";
  return (
    <>
      <Frame
        hidden={docked}
        aria-label={inline ? navTitle || t("libraryFoldersPlayer") : undefined}
        className={`flex flex-col bf-media bg-scrim${inline ? " bf-inline-player" : " min-h-screen"}`}
      >
        {!inline && <SkipLink />}
        {!inline && (
          <h1 className="sr-only">
            {navTitle ||
              (showAudioStage &&
                !mediaReadIsCurrent &&
                !serverQueueRun &&
                (stage.title || t("playerLoading"))) ||
              t("brand")}
          </h1>
        )}
        {!inline && (
          <div className="bf-player-bar">
            <Button variant="outline" size="sm" onClick={back}>
              {t("back")}
            </Button>
            {/* Radio tuning sits beside Back so the two never overlap (CORE-2772). */}
            {station && showAudioStage && !docked && (
              <RadioTuning
                station={station}
                credits={stage.credits}
                currentMediaID={mediaId}
                upcomingMediaIDs={upcomingRadioIDs}
                onQueueSteered={() => void refreshMusicQueue(true)}
              />
            )}
            {showKaraokeControls && adjustmentRanges ? (
              <KaraokeControls
                ranges={adjustmentRanges}
                adjustment={adjustment}
                applied={karaokeApplied}
                onChange={adjust}
              />
            ) : null}
            {mediaId && look.showWatchPartyButton && (
              <WatchPartyPanel
                party={watchParty.party}
                open={partyOpen}
                onOpenChange={setPartyOpen}
                onStart={watchParty.start}
                onLeave={watchParty.leave}
                onJoinedMedia={(item) => {
                  if (item && item !== mediaId) {
                    navigate(mediaPath("watch", item), { state: { skipPrePlay: true } });
                  }
                }}
              />
            )}
          </div>
        )}

        {!stageMounted ? (
          <div
            ref={messageRef}
            id={advancesInPlace ? undefined : MAIN_CONTENT_ID}
            tabIndex={-1}
            className="flex flex-1 items-center justify-center p-6"
          >
            <div className="flex max-w-md flex-col items-center gap-3 text-center">
              <AlertCircle aria-hidden className="size-7 text-[var(--state-danger)]" />
              {navTitle ? (
                <h2 className="m-0 text-xl font-semibold text-on-scrim">{navTitle}</h2>
              ) : null}
              <p className="m-0 text-[15px] leading-relaxed text-on-scrim/75" role="alert">
                {!queueAllowed
                  ? t("playerTerminalUnavailable")
                  : queueReadFailed
                    ? t("musicQueueReadFailed")
                    : state.message}
              </p>
              {queueReady && state.detail ? (
                <details className="text-sm text-on-scrim/55">
                  <summary className="cursor-pointer">{t("playbackErrorDetails")}</summary>
                  <p className="m-0 mt-1 break-words">
                    {t("playbackServerReason", { reason: state.detail })}
                  </p>
                </details>
              ) : null}
              {session?.profile === "managed" &&
              queueAllowed &&
              !queueReadFailed &&
              !state.terminal &&
              state.action !== "back" ? (
                <ExtensionRequestControl onApproved={() => retry()} />
              ) : null}
              <div className="mt-3" data-player-message-action>
                {queueReadFailed ? (
                  <Button onClick={() => void refreshMusicQueue()}>{t("tryAgain")}</Button>
                ) : !queueAllowed || state.terminal || state.action === "back" ? (
                  <Button onClick={back}>{t("backToBrowse")}</Button>
                ) : (
                  <Button onClick={() => retry()}>{t("tryAgain")}</Button>
                )}
              </div>
            </div>
          </div>
        ) : (
          <div
            ref={stageRef}
            id={advancesInPlace ? undefined : MAIN_CONTENT_ID}
            // The player's keys only work from inside an inline player, and its
            // buttons keep their own, so the stage itself is a Tab stop there.
            tabIndex={inline ? 0 : -1}
            role={inline ? "group" : undefined}
            aria-label={inline ? t("libraryFoldersPlayer") : undefined}
            data-playlist-pinned={playlistPinnedActive ? "true" : undefined}
            {...playerLookAttributes(look)}
            className={
              "bf-player-stage" +
              idleChromeClass({
                playing,
                chromeHidden,
                audioStage: showAudioStage,
                ambient,
                alwaysVisible: look.chromeBehavior === "always-visible",
              }) +
              (showAudioStage ? " is-audio" : "") +
              (playlistDrawerOpen ? " has-upnext-docked" : "") +
              (ambient ? " is-ambient" : "") +
              (ambientIdle ? " is-ambient-idle" : "") +
              (chromeReserve !== null ? " is-karaoke" : "")
            }
            style={
              chromeReserve !== null
                ? ({
                    "--bf-chrome-top": `${chromeReserve.top}px`,
                    "--bf-chrome-reserve": `${chromeReserve.bottom}px`,
                  } as React.CSSProperties)
                : undefined
            }
          >
            {/* eslint-disable-next-line jsx-a11y/media-has-caption */}
            <video
              ref={bindVideo}
              playsInline
              controls={false}
              poster={videoPoster || undefined}
              onClick={onVideoClick}
            />
            {showAudioStage && (
              <AudioStage
                key={serverQueueRun ? stageOwner : undefined}
                title={stage.title}
                artworkURL={stage.artworkURL}
                credits={stage.credits}
                queuePosition={stage.queuePosition}
                queueIndex={stage.queueIndex}
                queueTotal={stage.queueTotal}
                queueItems={drawerQueue ?? undefined}
                onPickQueueItem={partyLeads ? undefined : pickQueueItem}
                videoRef={videoRef}
                stream={multipart ? null : state.stream}
                trackKey={stage.key}
                reason={radioReason}
                ambient={ambient}
                ambientIdle={ambientIdle}
                lyrics={
                  lyricsOpen ? (
                    <LyricsPanel
                      mediaID={infoIsCurrent ? mediaId : ""}
                      videoRef={videoRef}
                      songScale={songScale}
                    />
                  ) : null
                }
                mediaID={stage.mediaID}
                playlistPinned={playlistPinnedActive}
                look={look}
              >
                <NowPlayingDetails
                  quality={stageQuality}
                  upNext={playlistDrawerOpen ? NO_UP_NEXT : upNextItems}
                  look={look}
                  onPlay={partyLeads ? undefined : playUpNext}
                  onSeeAll={drawerQueue ? () => setUpNextOpen(true) : undefined}
                />
              </AudioStage>
            )}
            {look.showFloatingUpNext &&
              showAudioStage &&
              playingNext.visible &&
              announcesNext &&
              nextTitle && (
                <PlayingNextCard
                  title={nextTitle}
                  artist={nextArtist}
                  artworkURL={nextArtworkURL}
                  remaining={playingNext.remaining}
                  onPlay={playNow}
                  onDismiss={playingNext.dismiss}
                />
              )}
            {playlistDrawerOpen && drawerQueue && (
              <UpNextDrawer
                items={drawerQueue}
                upcoming={drawerUpcoming}
                currentID={mediaId || ""}
                pinned={playlistPinned}
                skippedIDs={skippedIDs}
                onToggleSkip={handleToggleAlwaysSkip}
                onPinToggle={() => {
                  setPlaylistPinned((prev) => {
                    const next = !prev;
                    writePlaylistPinned(next);
                    return next;
                  });
                }}
                onPick={pickQueueItem}
                onClose={() => {
                  setUpNextOpen(false);
                  setPlaylistPinned(false);
                  writePlaylistPinned(false);
                }}
              />
            )}
            {(showSpinner || !queueReady) && (
              // Over the audio card a wait is a small cue, not a cover (CORE-2363).
              <div
                className={
                  showAudioStage
                    ? "pointer-events-none absolute left-1/2 top-4 z-10 -translate-x-1/2 rounded-full bg-scrim/70 p-2"
                    : "pointer-events-none absolute inset-0 flex items-center justify-center"
                }
                role="status"
              >
                <LoaderCircle
                  aria-hidden
                  className={`${showAudioStage ? "size-5" : "size-10"} animate-spin text-on-scrim/80`}
                />
                <span className="sr-only">{t("playerLoading")}</span>
              </div>
            )}
            {captionLoad.status === "preparing" && (
              <div
                className="absolute bottom-24 left-1/2 z-10 -translate-x-1/2 rounded-md bg-scrim/80 px-3 py-2 text-sm text-on-scrim"
                role="status"
              >
                {t("subtitlesPreparing")}
              </div>
            )}
            {captionLoad.status === "failed" && (
              <div
                className="absolute bottom-24 left-1/2 z-10 flex -translate-x-1/2 items-center gap-3 rounded-md bg-scrim/80 px-3 py-2 text-sm text-on-scrim"
                role="alert"
              >
                <span>{t("subtitlesLoadFailed")}</span>
                <button
                  type="button"
                  className="rounded-sm underline underline-offset-2"
                  onClick={captionLoad.retry}
                >
                  {t("tryAgain")}
                </button>
              </div>
            )}
            {!docked && queueFailureNotice}
            {/* A live region that is always mounted, so a screen reader
                announces the text when it arrives; only the badge inside comes
                and goes (CORE-0600). */}
            <div
              className="pointer-events-none absolute left-1/2 top-4 -translate-x-1/2"
              aria-live="polite"
              aria-atomic="true"
              data-player-status
            >
              {state.waitingForNetwork || state.recovering ? (
                <p className="rounded-md bg-scrim/70 px-3 py-1 text-sm text-on-scrim">
                  {state.waitingForNetwork ? t("playerWaitingForNetwork") : t("reconnecting")}
                </p>
              ) : null}
            </div>
            {inline ? null : (
              <WatchPartySyncIndicator
                playback={watchParty.playback}
                driftMS={watchParty.driftMS}
                needsTap={watchParty.needsTap}
                onResume={watchParty.resume}
              />
            )}
            {(playing || (queueReady && advancing)) && !docked && (
              <PlayerTransport
                listening={
                  listening
                    ? (container, side, playhead) => (
                        <ListeningControls
                          container={container}
                          side={side}
                          bookmarks={bookmarks}
                          onAddBookmark={(note) => addBookmarkAt(playhead.position, note)}
                          onPlayBookmark={(bookmark) => playhead.seek(bookmark.positionSeconds)}
                          onDeleteBookmark={deleteBookmark}
                          speed={speed}
                          onSpeedPreview={previewSpeed}
                          onSpeed={setSpeed}
                          containerTitle={speedKey ? collectionTitle : ""}
                          forContainer={forContainer}
                          onForContainer={setSpeedForContainer}
                          skips={containerSkips}
                          onSkip={setContainerSkip}
                          removePauses={resolvedPrefs.trimSilence}
                          onRemovePauses={setRemovePauses}
                          pausesMapped={pauses.mapped}
                          savedSeconds={pauses.saved}
                          sleep={sleep.timer}
                          sleepRemaining={sleep.remaining}
                          canSleepAtChapter={hasChapters(state.markers)}
                          onSleep={chooseSleep}
                          showSleepTimer={look.showSleepTimer}
                        />
                      )
                    : undefined
                }
                sleepTimer={
                  look.showSleepTimer && sleepAvailable && !listening
                    ? (container, side) => (
                        <SleepTimerMenu
                          container={container}
                          side={side}
                          sleep={sleep.timer}
                          sleepRemaining={sleep.remaining}
                          canSleepAtChapter={hasChapters(state.markers)}
                          onSleep={chooseSleep}
                        />
                      )
                    : undefined
                }
                videoRef={videoRef}
                hlsRef={hlsRef}
                state={state}
                mediaTitle={navTitle}
                mediaID={mediaId || ""}
                profileID={session?.profileID ?? ""}
                metadataAttribution={media?.metadataAttribution}
                stageRef={stageRef}
                inline={inline}
                skipBack={skipBack}
                skipForward={skipForward}
                onSkipBackChange={(value) => setSkipIntervalDirection("back", value)}
                onSkipForwardChange={(value) => setSkipIntervalDirection("forward", value)}
                specInputs={specInputs}
                showSkipInterval={showSkipInterval}
                showSkipIntervalLabel={showSkipIntervalLabel}
                showSkipIntervalCollection={collectionTitle}
                onShowSkipIntervalChange={setShowSkipInterval}
                subtitleAppearance={subtitleAppearance}
                onSubtitleAppearanceChange={setSubtitleAppearance}
                onSubtitleAppearanceReset={resetSubtitleAppearance}
                onShare={shareAt}
                onPreviousInQueue={playPrevious}
                onNextInQueue={playNext}
                previousTitle={previousTitle}
                nextTitle={nextTitle}
                upNextOpen={upNextOpen || playlistPinned}
                onUpNextToggle={
                  showAudioStage && drawerQueue
                    ? () => {
                        if (upNextOpen || playlistPinned) {
                          setUpNextOpen(false);
                          setPlaylistPinned(false);
                          writePlaylistPinned(false);
                        } else {
                          setUpNextOpen(true);
                        }
                      }
                    : undefined
                }
                ambient={ambient}
                onAmbientChange={showAudioStage ? setAmbientChoice : undefined}
                onPlayMusicQueue={
                  isAudio && profileID && !partyLeads && (serverQueueRun || !playsAlone)
                    ? () => void runQueueAction("start")
                    : undefined
                }
                onRetryMusicQueue={retryMusicQueue}
                musicQueueOpen={musicQueueOpen}
                musicQueue={musicQueue}
                musicQueueFallback={musicQueueFallback}
                onMusicQueueOpenChange={setMusicQueueOpen}
                serverQueueNextID={serverQueueRun ? (issuedNext?.mediaID ?? "") : undefined}
                audioStage={showAudioStage}
                gaplessPlayback={resolvedPrefs.gaplessPlayback}
                onGaplessPlaybackChange={setGaplessPlayback}
                lyricsOpen={lyricsOpen}
                onLyricsOpenChange={setLyricsOpen}
                onSpeed={listening ? setSpeed : undefined}
                shuffle={
                  sourceRun
                    ? sourceRun.shuffle
                    : showAudioStage && (queue?.length ?? 0) >= 2
                      ? {
                          on: serverModes ? serverModes.shuffle : localModes.shuffle,
                          label: serverModes
                            ? undefined
                            : effectiveShuffleMode(localModes) === "discovery"
                              ? t("radioShuffleDiscovery")
                              : effectiveShuffleMode(localModes) === "smart"
                                ? t("radioShuffleSmart")
                                : t("radioShuffleOff"),
                          onToggle: () =>
                            serverModes
                              ? setServerMode({ shuffle: !serverModes.shuffle })
                              : updatePlayModes((modes) => {
                                  const nextMode = nextShuffleMode(effectiveShuffleMode(modes));
                                  return {
                                    ...modes,
                                    shuffle: nextMode !== "off",
                                    shuffleMode: nextMode,
                                    seed: Math.floor(Math.random() * 0x7fffffff),
                                    anchor: mediaId || "",
                                  };
                                }),
                        }
                      : undefined
                }
                repeat={
                  sourceRun
                    ? sourceRun.repeat
                    : showAudioStage
                      ? {
                          mode: playModes.repeat,
                          onCycle: () =>
                            serverModes
                              ? setServerMode({ repeat: nextRepeat(serverModes.repeat) })
                              : updatePlayModes((modes) => ({
                                  ...modes,
                                  repeat: nextRepeat(modes.repeat),
                                })),
                        }
                      : undefined
                }
                onStop={back}
                onRemoteStop={stopRemotely}
                onRemoteRestart={restart}
                switchToHls={switchToHls}
                onSelectVersion={selectVersion}
                onRenegotiate={retry}
                onMenuOpenChange={setMenuOpen}
                followerLocked={watchPartyFollower}
                look={look}
                libraryType={libraryType}
                lookCapabilities={lookCapabilities}
                lookCustomized={lookCustomized}
                onLookChange={updateLook}
                onApplyLookPreset={applyPreset}
                onResetLook={resetLook}
              />
            )}
            {look.showFloatingUpNext && playing && upNext.visible && (
              <UpNextCard
                title={upNext.title}
                countdown={upNext.countdown}
                onPlay={upNext.advance}
                onDismiss={upNext.dismiss}
              />
            )}
            {look.showFloatingUpNext && playing && sequenceNext && showSequenceNext && (
              <NextInSequenceCard
                next={sequenceNext}
                identity={identity}
                onDismiss={() => setDismissedFinish(finishKey)}
              />
            )}
            {playing && sequencePosition(media) && (
              // Persistent for a sequenced item, so the offer's arrival is announced without moving focus.
              <p className="sr-only" role="status" aria-live="polite">
                {sequenceNext && showSequenceNext
                  ? t("mediaDetailNextInSeriesLabel", {
                      title: sequenceNext.item.title,
                    })
                  : ""}
              </p>
            )}
            {playing && stillWatching.prompting && (
              <StillWatchingPrompt
                title={stillWatching.title}
                onContinue={stillWatching.continueWatching}
                onStop={() => {
                  upNext.dismiss();
                  stillWatching.stop();
                }}
              />
            )}
            {playing && autoSkip.skipped && (
              <SkippedOverlay
                segment={autoSkip.skipped}
                onUndo={autoSkip.undo}
                onDismiss={autoSkip.dismiss}
              />
            )}
          </div>
        )}
      </Frame>
      {docked && queueFailureNotice}
      {shareLinkNode}
      {docked && queueAllowed && (
        <MiniPlayer
          videoRef={videoRef}
          title={stage.title}
          credits={stage.credits}
          artworkURL={stage.artworkURL}
          fallbackIcon={karaokeSong ? Mic : undefined}
          mediaID={mediaId}
          songScale={songScale}
          multipart={multipart}
          durationSeconds={infoIsCurrent ? state.info?.timeline?.durationSeconds : undefined}
          onNext={playNext}
          nextTitle={nextTitle}
          onPrevious={playPrevious}
          previousTitle={previousTitle}
          skipBack={skipBack}
          skipForward={skipForward}
          onOpen={openFullPlayer}
          onStop={() => onStop?.()}
          onRestart={restart}
          waveform={{
            infoMediaID: state.mediaID,
            url: multipart ? undefined : state.info?.assets?.waveform,
            nextMediaID: (serverQueueRun ? issuedNext : reportedNext)?.mediaID,
            nextURL: (serverQueueRun ? issuedNext : reportedNext)?.assets?.waveform,
          }}
        />
      )}
    </>
  );
}

const NO_CREDITS: readonly MediaCredit[] = [];
const NO_UP_NEXT: readonly UpNextItem[] = [];
const PLAYLIST_PINNED_KEY = "beamfall.player.playlistPinned";

function readPlaylistPinned(): boolean {
  try {
    return window.localStorage.getItem(PLAYLIST_PINNED_KEY) === "true";
  } catch {
    return false;
  }
}

function writePlaylistPinned(pinned: boolean): void {
  try {
    if (pinned) window.localStorage.setItem(PLAYLIST_PINNED_KEY, "true");
    else window.localStorage.removeItem(PLAYLIST_PINNED_KEY);
  } catch {
    /* blocked storage: the pin state lasts for this page only */
  }
}
// Player Spec facts for the render. The viewer consumes only the skip pair and
// the input map so far, which the facts it does not set leave unchanged; every
// stream the web viewer plays can seek.
const NO_SPEC_FACTS: PlayerSpecFacts = {
  hasVideo: false,
  hasChapters: false,
  hasItems: false,
  hasLyrics: false,
  hasMultipleAudio: false,
  hasSubtitles: false,
  hasAudioDescription: false,
  hasMultipleVersions: false,
  hasNextItem: false,
  reduceMotion: false,
  seekable: true,
};

/** What the audio stage shows for one item. */
interface StageItem {
  key: string;
  /** The item the title links to: the held item's own, not the incoming one's (CORE-3353). */
  mediaID: string;
  title: string;
  artworkURL: string;
  credits: readonly MediaCredit[];
  queuePosition: string;
  queueIndex: number;
  queueTotal: number;
}

function sameStageItem(a: StageItem | null, b: StageItem | null): boolean {
  if (!a || !b) return a === b;
  return (
    a.key === b.key &&
    a.mediaID === b.mediaID &&
    a.title === b.title &&
    a.artworkURL === b.artworkURL &&
    a.credits === b.credits &&
    a.queuePosition === b.queuePosition &&
    a.queueIndex === b.queueIndex &&
    a.queueTotal === b.queueTotal
  );
}

function personLine(credits: readonly MediaCredit[]): string {
  return credits
    .filter((credit) => credit.archetype === "person")
    .map((credit) => credit.title)
    .join(", ");
}

// The quality badge's facts, with the delivery claim only while the stream
// playing is the primary one it describes (not a fallback HLS stream).
function activeQuality(
  info: PlaybackInfo | null | undefined,
  stream: PlaybackStream | null,
): AudioQuality | undefined {
  const quality = info?.audioQuality;
  if (!quality) return undefined;
  return stream && stream.kind === info?.streams?.[0]?.kind
    ? quality
    : { ...quality, delivery: "" };
}

function sameAudioQuality(
  a: AudioQuality | null | undefined,
  b: AudioQuality | null | undefined,
): boolean {
  if (!a || !b) return (a ?? null) === (b ?? null);
  return (
    a.codec === b.codec &&
    a.sampleRate === b.sampleRate &&
    a.bitDepth === b.bitDepth &&
    a.lossless === b.lossless &&
    a.delivery === b.delivery
  );
}

function eligibleServerRows(
  rows: readonly MusicQueueRow[] | undefined,
  currentID: string | undefined,
  reorder: boolean,
  playModes: PlayModes,
): MusicQueueRow[] | undefined {
  if (!rows) return undefined;
  const ordered = reorder ? playOrder(rows, playModes, currentID) : rows;
  return ordered.filter((row) => row.id === currentID || playableMusic(row));
}

// A card queue keeps to the playing item's class (CORE-1490), so an issued
// next item of another class is not played, whether the issuance or a later
// playback-info read reported that class. Without a card queue the server's
// pick stands.
function admissibleNext(
  next: PlaybackNext | null | undefined,
  queue: readonly PlayQueueItem[] | undefined,
  playingClass: string | undefined,
  learnedClasses: Readonly<Record<string, string>>,
): PlaybackNext | undefined {
  if (!next) return undefined;
  if (!queue || !playingClass) return next;
  const nextClass = next.mediaClass || learnedClasses[next.mediaID];
  return nextClass && nextClass !== playingClass ? undefined : next;
}

// undefined when the link names no position, so playback resumes from saved
// progress; an explicit ?t=0 starts from the beginning.
function parseTimestampParam(raw: string | null): number | undefined {
  if (raw === null || raw.trim() === "") return undefined;
  const seconds = Number(raw);
  return Number.isFinite(seconds) && seconds >= 0 ? Math.floor(seconds) : undefined;
}

export function playbackSharePath(mediaId: string, seconds: number): string {
  return `${mediaPath("watch", mediaId, "exact")}?t=${Math.max(0, Math.floor(seconds))}`;
}

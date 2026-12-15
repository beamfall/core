import type Hls from "hls.js";
import {
  Activity,
  AudioLines,
  Captions,
  ChevronRight,
  ChevronsLeft,
  ChevronsRight,
  Gauge,
  Layers,
  ListOrdered,
  Maximize,
  MicVocal,
  Minimize,
  MonitorPlay,
  Moon,
  Pause,
  PictureInPicture2,
  Play,
  Repeat,
  Repeat1,
  RotateCcw,
  RotateCw,
  Settings,
  Share2,
  Shuffle,
  SkipBack,
  SkipForward,
  SlidersHorizontal,
  Timer,
  Volume1,
  Volume2,
  VolumeX,
} from "lucide-react";
import {
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { DirectionProvider, Slider } from "@/components/ui/astryx-primitives";
import { NativeSelect } from "@/components/ui/select";
import { getExpectedProfile } from "@/lib/api";
import type { MetadataAttribution } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { SubtitleSearchDialog } from "../components/SubtitleSearchDialog";
import { songSecondsPerStreamSecond } from "../lib/playback";
import { compiledPreset, type PlayerSpecRender, playerSpecFor } from "../lib/playerSpec";
import {
  loadStoredSkipInterval,
  SKIP_INTERVALS,
  type SkipDirection,
  type SkipInterval,
  saveStoredSkipInterval,
} from "../lib/preferences";
import {
  SUBTITLE_APPEARANCE_DEFAULTS,
  type SubtitleAppearance,
  type SubtitleAppearanceField,
} from "../lib/subtitleAppearance";
import { useSubtitleSearchAvailable } from "../lib/subtitleSearch";
import {
  type AutoSkipSegment,
  buildChapterList,
  buildMarkerStripModel,
  chapterSeekTarget,
  formatAriaTime,
  formatClockTime,
  playbackDurationSeconds,
  resolveTrickplaySheetURL,
  resolveTrickplayTile,
  scrubberPosition,
} from "../lib/transport";
import { versionLabel } from "../lib/versionChoice";
import { useRemotePlayerTarget } from "../remote/remoteControl";
import { AirPlayControl } from "./AirPlayControl";
import { AudioSyncPanel } from "./AudioSyncPanel";
import { ChapterList } from "./ChapterList";
import { ChaptersDrawer } from "./ChaptersDrawer";
import { CastControl } from "./cast/CastControl";
import { InfoOverlay } from "./InfoOverlay";
import { listenerMuted, setListenerMuted } from "./listenerMute";
import { MusicQueuePanel } from "./MusicQueuePanel";
import { NeighbourTip } from "./NeighbourTip";
import type { RepeatMode } from "./nowPlaying";
import { PlaybackInfoOverlay, usePlaybackInfoOverlay } from "./PlaybackStartOverlay";
import { PlayerCustomizerPanel } from "./PlayerCustomizerPanel";
import {
  loadPlaybackInfoOverlayEnabled,
  savePlaybackInfoOverlayEnabled,
} from "./playbackInfoOverlay";
import {
  clampPlayerLook,
  type PlayerLibraryType,
  type PlayerLookCapabilities,
  type PlayerLookConfig,
  type PlayerLookPatch,
  type PlayerLookPresetId,
  playerLookAttributes,
  resolvePlayerLookCapabilities,
  usePlayerLook,
} from "./playerLook";
import { savePlayerVolume } from "./playerVolume";
import { ShortcutHelpOverlay } from "./ShortcutHelpOverlay";
import { SubtitleStylePanel } from "./SubtitleStylePanel";
import { TrackMotionSettings } from "./TrackMotionSettings";
import { type MenuRow, TransportMenu } from "./TransportMenu";
import { fadeBaseVolume } from "./trackFade";
import { useAudioDelay } from "./useAudioDelay";
import {
  handBack,
  hasDecodedTrack,
  heardDuration,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  seekGapless,
} from "./useGaplessAudio";
import { useLiveTracks } from "./useLiveTracks";
import type { PlayerState, SwitchResult } from "./usePlayer";
import { toggleVideoPlayback, usePlayerShortcuts } from "./usePlayerShortcuts";
import { useSubtitleAppearance } from "./useSubtitleAppearance";
import { useSubtitleStyling } from "./useSubtitleStyling";
import { useWaveform } from "./useWaveform";
import { VisualControls } from "./VisualControls";
import { VisualSettings } from "./VisualSettings";
import { markViewerIntent } from "./viewerIntent";
import { canVisualize, stepVisual } from "./visualizer/visualChoice";
import { WaveformBars } from "./WaveformBars";

// The player's control overlay (CORE-1141): a gradient scrim with the title,
// route summary, slim scrubber (buffered range, marker strip, hover tooltip or
// trickplay) and one transport row. Speed, audio, subtitles, subtitle styling,
// quality, skip interval and playback details live in one settings sheet
// behind the gear; its listboxes portal into the transport layer so they stay
// inside the stage in fullscreen. Exactly one menu/overlay is open at a time
// (openKey), and the open state is reported up so the player stage can
// suppress idle auto-hide while settings or a menu is up. Every control is
// keyboard-operable and labelled (the a11y gate).
type OpenKey =
  | "audio"
  | "subtitle"
  | "quality"
  | "version"
  | "info"
  | "subtitleStyle"
  | "audioSync"
  | "musicQueue"
  | "shortcuts"
  | null;
type GestureFeedback =
  | { kind: "seek"; side: "left" | "right"; amount: number }
  | { kind: "volume"; value: number };

const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2];
const REPEAT_LABELS = {
  off: "playerRepeatOff",
  all: "playerRepeatAll",
  one: "playerRepeatOne",
} as const satisfies Record<RepeatMode, string>;
const noop = () => {};
const GESTURE_THRESHOLD = 24;
/** The subtitle menu row that opens online search; never a track id. */
const SUBTITLE_SEARCH_ROW = "subtitle-search-online";

// The transport's skip pair before a spec arrives: the video preset's.
const VIDEO_SKIP = compiledPreset("video").skip;

const SKIP_SEGMENT_LABEL_KEYS: Record<string, StringKey> = {
  intro: "skipIntro",
  credits: "skipCredits",
  recap: "skipRecap",
  ad: "skipAd",
  commercial: "skipCommercial",
  intermission: "skipIntermission",
};

function skipSegmentLabel(
  skip: { segmentKind: string; title: string },
  t: (key: StringKey) => string,
): string {
  const key = SKIP_SEGMENT_LABEL_KEYS[skip.segmentKind];
  if (key) return t(key);
  return `${t("skipSegmentPrefix")}${skip.title || t("segment")}`;
}

export function PlayerTransport({
  videoRef,
  hlsRef,
  state,
  mediaTitle = "",
  mediaID = "",
  profileID = "",
  metadataAttribution,
  stageRef,
  skipBack = VIDEO_SKIP.back,
  skipForward = VIDEO_SKIP.forward,
  onSkipBackChange,
  onSkipForwardChange,
  specInputs,
  showSkipInterval = "",
  showSkipIntervalLabel = "",
  showSkipIntervalCollection = "",
  onShowSkipIntervalChange,
  subtitleAppearance = SUBTITLE_APPEARANCE_DEFAULTS,
  onSubtitleAppearanceChange,
  onSubtitleAppearanceReset,
  onShare,
  onPreviousInQueue,
  onNextInQueue,
  onSkipToNext,
  onManualSkipSegment,
  previousTitle,
  nextTitle,
  upNextOpen,
  onUpNextToggle,
  ambient,
  onAmbientChange,
  onPlayMusicQueue,
  musicQueue,
  musicQueueFallback,
  onMusicQueueOpenChange,
  onRetryMusicQueue,
  musicQueueOpen = false,
  serverQueueNextID,
  audioStage = false,
  gaplessPlayback = true,
  onGaplessPlaybackChange,
  listening,
  sleepTimer,
  lyricsOpen = false,
  onLyricsOpenChange,
  shuffle,
  onSpeed,
  repeat,
  onStop,
  onRemoteStop,
  onRemoteRestart,
  switchToHls,
  onSelectVersion,
  onRenegotiate,
  onMenuOpenChange,
  followerLocked = false,
  look,
  libraryType,
  lookCapabilities,
  lookCustomized,
  onLookChange,
  onApplyLookPreset,
  onResetLook,
}: {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  hlsRef: React.RefObject<Hls | null>;
  state: PlayerState;
  /** The current Media's title (from nav state) — names the info overlay. */
  mediaTitle?: string;
  /** The current Media's id, for the info overlay's item actions. */
  mediaID?: string;
  /** The active Profile; subtitle offset and audio delay persist per Profile and Media. */
  profileID?: string;
  /** The current Media's plugin-declared metadata credit, for the info overlay. */
  metadataAttribution?: MetadataAttribution;
  /** The player stage element — subtitle styling rides a CSS var/class on it. */
  stageRef: React.RefObject<HTMLElement | null>;
  /** Seconds used by the transport's back/forward skip controls. */
  skipBack?: number;
  skipForward?: number;
  /** Updates the Profile's back/forward skip intervals from the transport hover selector. */
  onSkipBackChange?: (interval: SkipInterval) => void;
  onSkipForwardChange?: (interval: SkipInterval) => void;
  /**
   * The rendered Player Spec's ← / → actions, with the chrome hidden and on the focused scrubber
   * (ADR-0246 §6.2). Unset, the arrows skip and the focused scrubber scrubs.
   */
  specInputs?: Pick<PlayerSpecRender, "chromeHidden" | "scrubberFocused">;
  /** Optional per-show override value; empty means use the Profile default. */
  showSkipInterval?: SkipInterval | "";
  /** The per-collection skip-interval row's label; the row is hidden without one. */
  showSkipIntervalLabel?: string;
  /** The collection the row belongs to, shown under the row's title. */
  showSkipIntervalCollection?: string;
  onShowSkipIntervalChange?: (value: SkipInterval | "") => void;
  /** The Profile's subtitle appearance (subtitle.* client prefs). */
  subtitleAppearance?: SubtitleAppearance;
  /** Stores one appearance field for the Profile. */
  onSubtitleAppearanceChange?: (field: SubtitleAppearanceField, value: string) => void;
  /** Clears every appearance field for the Profile. */
  onSubtitleAppearanceReset?: () => void;
  onShare?: (seconds: number) => void;
  /** Play the queue's previous item; the control is hidden when absent. */
  onPreviousInQueue?: () => void;
  /** Play the queue's next item; the control is hidden when absent. */
  onNextInQueue?: () => void;
  /** Advance directly to the next episode when skipping terminal credits. */
  onSkipToNext?: () => void;
  /** Called after manually skipping a segment so the player can surface an Undo overlay. */
  onManualSkipSegment?: (segment: AutoSkipSegment) => void;
  /** The previous item's title: names the Previous control and shows on hover or focus. */
  previousTitle?: string;
  /** The next item's title: names the Next control and shows on hover or focus. */
  nextTitle?: string;
  /** Whether the Up next drawer is open; the toggle is hidden without onUpNextToggle. */
  upNextOpen?: boolean;
  onUpNextToggle?: () => void;
  /** Ambient (OLED-safe) mode; the toggle is hidden without onAmbientChange. */
  ambient?: boolean;
  onAmbientChange?: (on: boolean) => void;
  /** Start the active Profile's server queue on the first playable row. */
  onPlayMusicQueue?: () => void;
  onRetryMusicQueue?: () => void;
  musicQueueOpen?: boolean;
  musicQueue?: React.ComponentProps<typeof MusicQueuePanel>["queue"];
  musicQueueFallback?: React.ComponentProps<typeof MusicQueuePanel>["fallbackRows"];
  onMusicQueueOpenChange?: (open: boolean) => void;
  /** Suppress prefetch of playback-info's next item when the server queue excludes it. */
  serverQueueNextID?: string;
  /** The audio stage is showing: the transport carries the visualizer control (CORE-2814). */
  audioStage?: boolean;
  /** Whether gapless audio transition pre-buffering is enabled (default true). */
  gaplessPlayback?: boolean;
  onGaplessPlaybackChange?: (on: boolean) => void;
  /**
   * The audio stage's listening rows (speed, long pauses, sleep timer;
   * CORE-2960), drawn at the top of the settings sheet. They portal into the
   * transport's layer so a press inside them keeps the sheet open.
   */
  listening?: (
    container: React.RefObject<HTMLElement | null>,
    side: "left" | "top",
    playhead: { position: number; seek: (seconds: number) => void },
  ) => React.ReactNode;
  /**
   * The sleep timer row for an item without the audio stage (CORE-3696), drawn
   * after the speed row. It portals into the transport's layer like `listening`.
   */
  sleepTimer?: (
    container: React.RefObject<HTMLElement | null>,
    side: "left" | "top",
  ) => React.ReactNode;
  /** The audio stage shows the lyrics view (CORE-1638). */
  lyricsOpen?: boolean;
  /** Toggles the lyrics view; the control shows only on the audio stage. */
  onLyricsOpenChange?: (open: boolean) => void;
  /** Shuffle over the playing queue (CORE-1637); the button is hidden when absent. */
  shuffle?: { on: boolean; onToggle: () => void };
  /** The listening controls' speed setter (CORE-2960): the speed shortcuts store through it. */
  onSpeed?: (speed: number) => void;
  /** Repeat off, all or one (CORE-1637); the button is hidden when absent. */
  repeat?: { mode: RepeatMode; onCycle: () => void };
  /** Leaves the player when another device sends stop; without it stop only pauses. */
  onStop?: () => void;
  /** Stop requested by another device; falls back to onStop. */
  onRemoteStop?: () => void;
  /** Another device's play-media for this Media: set up afresh at that position. */
  onRemoteRestart?: (atSeconds?: number) => void;
  /** Switches direct play to its HLS rendition stream at the current position. */
  switchToHls?: (renditionKey?: string) => SwitchResult;
  /** Plays another Version of the Media; the Version row is hidden when absent. */
  onSelectVersion?: (versionID: string) => void;
  /** Re-requests playback info at the current position, keeping the play state
   *  it is told; a quality pick then becomes this browser's remembered ceiling
   *  (CORE-1971). */
  onRenegotiate?: (options: { paused: boolean }) => void;
  /** Reports whether any menu/overlay is open (drives auto-hide suppression). */
  onMenuOpenChange?: (open: boolean) => void;
  /** True when following a Watch Party lead screen, locking local play/pause. */
  followerLocked?: boolean;
  /** Effective per-library-type appearance configuration. */
  look?: PlayerLookConfig;
  /** Normalized library type for capability filtering and customizer scope badge. */
  libraryType?: PlayerLibraryType;
  /** Explicit plugin capabilities for this playback item. */
  lookCapabilities?: PlayerLookCapabilities;
  /** Whether the current library type has non-default look customizations. */
  lookCustomized?: boolean;
  onLookChange?: (patch: PlayerLookPatch) => void;
  onApplyLookPreset?: (preset: PlayerLookPresetId) => void;
  onResetLook?: () => void;
}) {
  const t = useT();
  const activeMediaId = mediaID || state.mediaID || "";
  const hasAudioStage = Boolean(audioStage || state.info?.mediaClass === "audio");
  const resolvedLibraryType = libraryType ?? (hasAudioStage ? "music" : "default");
  const fallbackLook = usePlayerLook(resolvedLibraryType);
  const specFromInfo = useMemo(
    () =>
      state.info?.playerSpec
        ? playerSpecFor(state.info.playerSpec, state.info.mediaClass !== "audio")
        : undefined,
    [state.info?.playerSpec, state.info?.mediaClass],
  );
  const rawCapabilities = useMemo(
    () =>
      lookCapabilities ??
      resolvePlayerLookCapabilities({
        libraryType: resolvedLibraryType,
        hasAudioStage,
        playerSpec: specFromInfo,
      }),
    [lookCapabilities, resolvedLibraryType, hasAudioStage, specFromInfo],
  );
  const activeCapabilities = useMemo(
    () =>
      libraryType === undefined && lookCapabilities === undefined
        ? {
            ...rawCapabilities,
            supportsQueueControls:
              rawCapabilities.supportsQueueControls || Boolean(shuffle || repeat),
            supportsPlaylistButton:
              rawCapabilities.supportsPlaylistButton || Boolean(onUpNextToggle || onPlayMusicQueue),
          }
        : rawCapabilities,
    [
      libraryType,
      lookCapabilities,
      rawCapabilities,
      shuffle,
      repeat,
      onUpNextToggle,
      onPlayMusicQueue,
    ],
  );
  const activeLook = useMemo(
    () => clampPlayerLook(look ?? fallbackLook.look, activeCapabilities),
    [look, fallbackLook.look, activeCapabilities],
  );
  const activeCustomized = lookCustomized ?? fallbackLook.isCustomized;
  const handleLookChange = onLookChange ?? fallbackLook.updateLook;
  const handleApplyPreset = onApplyLookPreset ?? fallbackLook.applyPreset;
  const handleResetLook = onResetLook ?? fallbackLook.resetLook;
  // An audio session has no subtitles, video renditions or skip intervals to
  // choose, so its settings sheet leaves those rows out (CORE-2232).
  const audioOnly = state.info?.mediaClass === "audio";
  // The transport's times are song seconds; an adjusted stream runs at song
  // time divided by the applied tempo (CORE-1659).
  const songScale = songSecondsPerStreamSecond(state.info);
  const { multipart } = state;
  const effectiveProfileID = profileID || getExpectedProfile() || "";
  const [localSkipBack, setLocalSkipBack] = useState<SkipInterval | "">(() =>
    onSkipBackChange ? "" : loadStoredSkipInterval(effectiveProfileID, "back"),
  );
  const [localSkipForward, setLocalSkipForward] = useState<SkipInterval | "">(() =>
    onSkipForwardChange ? "" : loadStoredSkipInterval(effectiveProfileID, "forward"),
  );
  useEffect(() => {
    setLocalSkipBack(onSkipBackChange ? "" : loadStoredSkipInterval(effectiveProfileID, "back"));
    setLocalSkipForward(
      onSkipForwardChange ? "" : loadStoredSkipInterval(effectiveProfileID, "forward"),
    );
  }, [effectiveProfileID, onSkipBackChange, onSkipForwardChange]);
  const activeSkipBack = onSkipBackChange
    ? skipBack
    : localSkipBack
      ? Number(localSkipBack)
      : skipBack;
  const activeSkipForward = onSkipForwardChange
    ? skipForward
    : localSkipForward
      ? Number(localSkipForward)
      : skipForward;
  const [openSkipMenu, setOpenSkipMenu] = useState<SkipDirection | null>(null);
  const skipTouchRef = useRef(false);
  const skipBackButtonRef = useRef<HTMLButtonElement | null>(null);
  const skipForwardButtonRef = useRef<HTMLButtonElement | null>(null);
  const skipBackPillRef = useRef<HTMLDivElement | null>(null);
  const skipForwardPillRef = useRef<HTMLDivElement | null>(null);
  const pendingSkipPillFocusRef = useRef<SkipDirection | null>(null);
  useEffect(() => {
    const dir = pendingSkipPillFocusRef.current;
    if (!dir || openSkipMenu !== dir) return;
    pendingSkipPillFocusRef.current = null;
    const pill = dir === "back" ? skipBackPillRef.current : skipForwardPillRef.current;
    const target =
      pill?.querySelector<HTMLButtonElement>(".bf-skip-pill-option.is-active") ??
      pill?.querySelector<HTMLButtonElement>(".bf-skip-pill-option");
    target?.focus();
  }, [openSkipMenu]);
  const selectSkipInterval = useCallback(
    (direction: SkipDirection, interval: SkipInterval, returnFocus = false) => {
      saveStoredSkipInterval(effectiveProfileID, direction, interval);
      if (direction === "back") {
        if (onSkipBackChange) onSkipBackChange(interval);
        else setLocalSkipBack(interval);
      } else {
        if (onSkipForwardChange) onSkipForwardChange(interval);
        else setLocalSkipForward(interval);
      }
      setOpenSkipMenu(null);
      if (returnFocus) {
        const buttonRef = direction === "back" ? skipBackButtonRef : skipForwardButtonRef;
        buttonRef.current?.focus();
      }
    },
    [effectiveProfileID, onSkipBackChange, onSkipForwardChange],
  );
  const renderSkipControl = (direction: SkipDirection) => {
    const isBack = direction === "back";
    const seconds = isBack ? activeSkipBack : activeSkipForward;
    const label = isBack ? skipBackLabel : skipForwardLabel;
    const buttonRef = isBack ? skipBackButtonRef : skipForwardButtonRef;
    const pillRef = isBack ? skipBackPillRef : skipForwardPillRef;
    const Icon = isBack ? RotateCcw : RotateCw;
    const isOpen = openSkipMenu === direction;
    return (
      <div
        className="bf-skip-wrap"
        onPointerDown={(e) => {
          skipTouchRef.current = e.pointerType === "touch";
        }}
        onMouseEnter={() => {
          if (skipTouchRef.current) return;
          setOpenSkipMenu(direction);
        }}
        onMouseLeave={() => setOpenSkipMenu((prev) => (prev === direction ? null : prev))}
        onFocus={() => {
          if (!skipTouchRef.current) setOpenSkipMenu(direction);
        }}
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) {
            skipTouchRef.current = false;
            setOpenSkipMenu((prev) => (prev === direction ? null : prev));
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "Escape" && isOpen) {
            e.preventDefault();
            e.stopPropagation();
            setOpenSkipMenu(null);
            buttonRef.current?.focus();
            return;
          }
          const options = Array.from(
            pillRef.current?.querySelectorAll<HTMLButtonElement>(".bf-skip-pill-option") ?? [],
          );
          if (options.length === 0) return;
          const activeEl = document.activeElement;
          const currentIndex = options.indexOf(activeEl as HTMLButtonElement);
          if (e.key === "ArrowUp") {
            e.preventDefault();
            e.stopPropagation();
            if (currentIndex === -1) {
              const activeOptionIndex = Math.max(
                0,
                options.findIndex((opt) => opt.classList.contains("is-active")),
              );
              if (isOpen) {
                options[activeOptionIndex]?.focus();
              } else {
                pendingSkipPillFocusRef.current = direction;
                setOpenSkipMenu(direction);
              }
            } else {
              options[Math.min(options.length - 1, currentIndex + 1)]?.focus();
            }
          } else if (e.key === "ArrowDown" && currentIndex >= 0) {
            e.preventDefault();
            e.stopPropagation();
            if (currentIndex === 0) {
              buttonRef.current?.focus();
            } else {
              options[currentIndex - 1]?.focus();
            }
          } else if (e.key === "Home" && currentIndex >= 0) {
            e.preventDefault();
            e.stopPropagation();
            options[0]?.focus();
          } else if (e.key === "End" && currentIndex >= 0) {
            e.preventDefault();
            e.stopPropagation();
            options[options.length - 1]?.focus();
          }
        }}
      >
        <button
          ref={buttonRef}
          type="button"
          onClick={() => seekBy(isBack ? -seconds : seconds)}
          onMouseEnter={() => {
            if (!skipTouchRef.current) setOpenSkipMenu(direction);
          }}
          aria-label={label}
          className="bf-control is-icon is-seek"
        >
          <Icon aria-hidden="true" />
          <span aria-hidden="true" className="bf-seek-amount">
            {seconds}
          </span>
          <span className="sr-only">{label}</span>
        </button>
        <div
          ref={pillRef}
          role="group"
          aria-label={t(isBack ? "skipBackIntervalSelect" : "skipForwardIntervalSelect")}
          hidden={!isOpen}
          className={`bf-skip-pill${isOpen ? " is-open" : ""}`}
        >
          {SKIP_INTERVALS.map((interval) => {
            const active = seconds === Number(interval);
            return (
              <button
                key={interval}
                type="button"
                tabIndex={-1}
                aria-pressed={active}
                aria-label={t("secondsShort", { seconds: interval })}
                onClick={() =>
                  selectSkipInterval(
                    direction,
                    interval,
                    Boolean(pillRef.current?.contains(document.activeElement)),
                  )
                }
                className={`bf-skip-pill-option${active ? " is-active" : ""}`}
              >
                {interval}
              </button>
            );
          })}
        </div>
      </div>
    );
  };
  const [current, setCurrent] = useState(0);
  // The position a pointer drag on the scrubber previews; null when not dragging.
  const [scrubValue, setScrubValue] = useState<number | null>(null);
  const pendingScrubRef = useRef<number | null>(null);
  const lastCommittedScrubRef = useRef<number | null>(null);
  const commitScrubRef = useRef<() => void>(() => undefined);
  useEffect(() => {
    const commit = () => commitScrubRef.current();
    // Only touchcancel reverts: Chrome may fire pointercancel mid-drag while
    // the slider's touch events carry on to a normal touchend.
    const cancel = () => {
      pendingScrubRef.current = null;
      lastCommittedScrubRef.current = null;
      setScrubValue(null);
      setTrickplay(null);
      setHover(null);
    };
    document.addEventListener("pointerup", commit);
    document.addEventListener("touchend", commit);
    document.addEventListener("touchcancel", cancel);
    return () => {
      document.removeEventListener("pointerup", commit);
      document.removeEventListener("touchend", commit);
      document.removeEventListener("touchcancel", cancel);
    };
  }, []);
  const [duration, setDuration] = useState(0);
  const [paused, setPaused] = useState(true);
  const [volume, setVolumeState] = useState(1);
  const [muted, setMuted] = useState(false);
  const [playbackRate, setPlaybackRate] = useState(1);
  const [fullscreen, setFullscreen] = useState(false);
  const [pipSupported, setPipSupported] = useState(false);
  const [pipActive, setPipActive] = useState(false);
  const [pipFailure, setPipFailure] = useState<"request" | "exit" | null>(null);
  const [gestureFeedback, setGestureFeedback] = useState<GestureFeedback | null>(null);
  const [otherOpenKey, setOtherOpenKey] = useState<Exclude<OpenKey, "musicQueue">>(null);
  const openKey = musicQueueOpen ? "musicQueue" : otherOpenKey;
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [customizerOpen, setCustomizerOpen] = useState(false);
  const [chaptersOpen, setChaptersOpen] = useState(false);
  const [chaptersDrawerOpen, setChaptersDrawerOpen] = useState(false);
  const [buffered, setBuffered] = useState(0);
  const [hover, setHover] = useState<{ left: number; time: number } | null>(null);
  const narrow = useNarrowViewport();
  const settingsAnchorRef = useRef<HTMLDivElement | null>(null);
  const settingsButtonRef = useRef<HTMLButtonElement | null>(null);
  const settingsPanelRef = useRef<HTMLDivElement | null>(null);
  const layerRef = useRef<HTMLDivElement | null>(null);
  const settingsId = useId();
  const [manualRenditionID, setManualRenditionID] = useState("");
  const gestureTimerRef = useRef<number | null>(null);
  const pipStatusId = useId();
  const [trickplay, setTrickplay] = useState<{
    left: number;
    time: number;
    sheetURL: string;
    spriteW: number;
    spriteH: number;
    x: number;
    y: number;
  } | null>(null);

  useEffect(() => {
    void mediaID;
    setChaptersDrawerOpen(false);
  }, [mediaID]);

  // Report open/closed up so the stage can keep chrome visible while a menu is up.
  useEffect(() => {
    onMenuOpenChange?.(
      settingsOpen || chaptersOpen || chaptersDrawerOpen || customizerOpen || openKey !== null,
    );
  }, [openKey, settingsOpen, chaptersOpen, chaptersDrawerOpen, customizerOpen, onMenuOpenChange]);

  const closeSettings = useCallback(
    (restoreFocus: boolean) => {
      setSettingsOpen(false);
      setOtherOpenKey(null);
      onMusicQueueOpenChange?.(false);
      if (restoreFocus) settingsButtonRef.current?.focus();
    },
    [onMusicQueueOpenChange],
  );

  // Opening settings moves focus to its first row; a press outside the sheet
  // (and outside its portalled listboxes) closes it.
  useEffect(() => {
    if (!settingsOpen) return;
    settingsPanelRef.current?.querySelector<HTMLElement>("button, select")?.focus();
    const down = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (settingsAnchorRef.current?.contains(target) || layerRef.current?.contains(target)) {
        return;
      }
      closeSettings(false);
    };
    document.addEventListener("pointerdown", down);
    return () => document.removeEventListener("pointerdown", down);
  }, [settingsOpen, closeSettings]);
  // Unmounting with a menu open must release the auto-hide suppression.
  const onMenuOpenChangeRef = useRef(onMenuOpenChange);
  onMenuOpenChangeRef.current = onMenuOpenChange;
  useEffect(
    () => () => {
      onMenuOpenChangeRef.current?.(false);
      onMusicQueueOpenChange?.(false);
    },
    [onMusicQueueOpenChange],
  );

  const setOpen = useCallback(
    (key: Exclude<OpenKey, null>, open: boolean) => {
      if (key === "musicQueue") {
        onMusicQueueOpenChange?.(open);
        if (open) setOtherOpenKey(null);
      } else {
        if (open) onMusicQueueOpenChange?.(false);
        setOtherOpenKey((prev) => (open ? key : prev === key ? null : prev));
      }
    },
    [onMusicQueueOpenChange],
  );

  const subtitle = useSubtitleStyling({
    videoRef,
    hlsRef,
    tracksVersion: state.tracksVersion,
    profileID,
    mediaID,
  });
  useSubtitleAppearance({
    stageRef,
    videoRef,
    tracksVersion: state.tracksVersion,
    appearance: subtitleAppearance,
  });
  const resetSubtitles = useCallback(() => {
    onSubtitleAppearanceReset?.();
    subtitle.reset();
  }, [onSubtitleAppearanceReset, subtitle.reset]);

  const audioSync = useAudioDelay({
    videoRef,
    profileID,
    mediaID,
    stream: state.stream,
  });
  // Audio-only items have nothing to line the sound up with.
  const audioSyncAvailable = state.info?.mediaClass !== "audio";
  const [infoOverlayEnabled, setInfoOverlayEnabled] = useState(loadPlaybackInfoOverlayEnabled);
  const playbackInfoOverlay = usePlaybackInfoOverlay({
    videoRef,
    info: state.info,
    enabled: infoOverlayEnabled,
  });

  const renegotiate = useCallback(() => {
    const video = videoRef.current;
    const gaplessActive = Boolean(video && activeMediaId && isGaplessPlaying(video, activeMediaId));
    return onRenegotiate?.({ paused: !gaplessActive && video?.paused === true });
  }, [onRenegotiate, videoRef, activeMediaId]);
  const tracks = useLiveTracks({
    videoRef,
    hlsRef,
    stream: state.stream,
    streams: state.streams,
    info: state.info,
    trackControl: state.trackControl,
    switchToHls,
    manualRenditionID,
    setManualRenditionID,
    onSubtitleChanged: subtitle.applySync,
    renegotiate: onRenegotiate ? renegotiate : undefined,
  });

  // Search online (CORE-1690): one extra subtitle row when the server has a
  // provider enabled and this viewer may use it. A download is a new sidecar,
  // so playback info is re-read at the current position to list it. The
  // server is asked only once the subtitle menu has been opened.
  const [subtitleMenuOpened, setSubtitleMenuOpened] = useState(false);
  useEffect(() => {
    if (openKey === "subtitle") setSubtitleMenuOpened(true);
  }, [openKey]);
  const subtitleSearch = useSubtitleSearchAvailable(subtitleMenuOpened && mediaID !== "");
  const [subtitleSearchOpen, setSubtitleSearchOpen] = useState(false);
  const subtitleOptions = useMemo(
    () =>
      subtitleSearch
        ? [
            ...tracks.subtitleOptions,
            {
              id: SUBTITLE_SEARCH_ROW,
              label: t("subtitleSearchOnline"),
              selected: false,
              disabled: false,
              reason: "",
            },
          ]
        : tracks.subtitleOptions,
    [subtitleSearch, tracks.subtitleOptions, t],
  );
  const selectSubtitle = tracks.selectSubtitle;
  const onSubtitleRow = useCallback(
    (id: string) => {
      if (id !== SUBTITLE_SEARCH_ROW) {
        selectSubtitle(id);
        return;
      }
      // The dialog portals to the document, which stage fullscreen would hide.
      if (document.fullscreenElement) void document.exitFullscreen?.().catch(() => {});
      setSubtitleSearchOpen(true);
    },
    [selectSubtitle],
  );

  // Commands from the Profile's other devices drive this player (CORE-1678).
  useRemotePlayerTarget({
    video: () => videoRef.current,
    mediaID,
    selectAudio: tracks.selectAudio,
    selectSubtitle: tracks.selectSubtitle,
    next: onNextInQueue,
    previous: onPreviousInQueue,
    stop: onRemoteStop ?? onStop,
    restart: onRemoteRestart,
    songScale,
    seek: multipart?.seek,
  });
  // The Media's Versions (CORE-1676), listed by playbackInfo only when there
  // are two or more; the default Version takes the client's own name.
  const versionOptions: MenuRow[] = (state.info?.versions ?? []).map((version) => ({
    id: version.id,
    label: versionLabel(version, t("versionDefault")),
    selected: version.selected,
    disabled: false,
    reason: "",
  }));

  // The probed length (song seconds) from playback-info; a live transcode's
  // video.duration grows as it encodes, so this wins when known (CORE-2314).
  const serverDuration = state.info?.timeline?.durationSeconds;

  // Mirror the live <video> time into React state so the chrome re-renders.
  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    let lastSyncedPaused = true;
    const sync = () => {
      const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
      const nextPaused = gaplessActive ? false : video.paused;
      lastSyncedPaused = nextPaused;
      setCurrent(
        multipart?.position() ??
          (gaplessActive
            ? heardTime(video, activeMediaId) * songScale
            : Number.isFinite(video.currentTime)
              ? video.currentTime * songScale
              : 0),
      );
      const baseDuration = playbackDurationSeconds(serverDuration, video.duration * songScale);
      setDuration(
        multipart?.durationSeconds ??
          (gaplessActive
            ? Math.max(baseDuration, heardDuration(video, activeMediaId) * songScale)
            : baseDuration),
      );
      setPaused(nextPaused);
      // A fade holds the element lower for a while; the slider shows the listener's own level.
      setVolumeState(fadeBaseVolume(video));
      setMuted(listenerMuted(video));
      setPlaybackRate(video.playbackRate);
      const buffered = bufferedEnd(video);
      setBuffered(multipart?.position(buffered) ?? buffered * songScale);
    };
    sync();
    const events = [
      "timeupdate",
      "durationchange",
      "play",
      "playing",
      "pause",
      "canplay",
      "seeked",
      "loadedmetadata",
      "volumechange",
      "ratechange",
      "progress",
    ] as const;
    for (const event of events) video.addEventListener(event, sync);
    // Gapless Web Audio plays from AudioBufferSourceNodes while the shadow <video>
    // may be paused or blocked from advancing, so poll at 250ms on the audio stage.
    const interval =
      hasAudioStage && activeMediaId
        ? window.setInterval(() => {
            const gaplessActive = isGaplessPlaying(video, activeMediaId);
            const expectedPaused = gaplessActive ? false : video.paused;
            if (gaplessActive || lastSyncedPaused !== expectedPaused) {
              sync();
            }
          }, 250)
        : undefined;
    return () => {
      if (interval !== undefined) window.clearInterval(interval);
      for (const event of events) video.removeEventListener(event, sync);
    };
  }, [videoRef, songScale, serverDuration, multipart, activeMediaId, hasAudioStage]);

  useEffect(() => {
    const sync = () => {
      setFullscreen(document.fullscreenElement === stageRef.current);
    };
    sync();
    document.addEventListener("fullscreenchange", sync);
    return () => document.removeEventListener("fullscreenchange", sync);
  }, [stageRef]);

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    const supported =
      document.pictureInPictureEnabled !== false &&
      typeof video.requestPictureInPicture === "function" &&
      typeof document.exitPictureInPicture === "function";
    const enter = () => {
      setPipActive(true);
      setPipFailure(null);
    };
    const leave = () => setPipActive(false);
    setPipSupported(supported);
    setPipActive(document.pictureInPictureElement === video);
    video.addEventListener("enterpictureinpicture", enter);
    video.addEventListener("leavepictureinpicture", leave);
    return () => {
      video.removeEventListener("enterpictureinpicture", enter);
      video.removeEventListener("leavepictureinpicture", leave);
    };
  }, [videoRef]);

  const seekStream = useCallback(
    (video: HTMLVideoElement, targetStreamSeconds: number, gaplessActive: boolean) => {
      if (
        (gaplessActive || (activeMediaId && hasDecodedTrack(video, activeMediaId))) &&
        activeMediaId &&
        seekGapless(video, activeMediaId, targetStreamSeconds)
      ) {
        return;
      }
      if (gaplessActive) {
        pauseGapless(video, activeMediaId);
        handBack(video);
      }
      video.currentTime = targetStreamSeconds;
      if (gaplessActive && video.paused) {
        const started = video.play();
        if (started && typeof started.catch === "function") void started.catch(() => {});
      }
    },
    [activeMediaId],
  );

  const seekBy = useCallback(
    (seconds: number) => {
      const video = videoRef.current;
      if (!video) return;
      if (multipart) return multipart.seek(multipart.position() + seconds);
      const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
      const baseTime = gaplessActive ? heardTime(video, activeMediaId) : video.currentTime;
      const baseDuration = playbackDurationSeconds(serverDuration, video.duration * songScale);
      const effectiveDuration = gaplessActive
        ? Math.max(baseDuration, heardDuration(video, activeMediaId) * songScale)
        : baseDuration;
      const dur = effectiveDuration / songScale || Infinity;
      const target = Math.max(0, Math.min(dur, baseTime + seconds / songScale));
      seekStream(video, target, gaplessActive);
    },
    [videoRef, songScale, serverDuration, multipart, activeMediaId, seekStream],
  );

  const setVolume = useCallback(
    (next: number) => {
      const video = videoRef.current;
      if (!video) return;
      const clamped = Math.max(0, Math.min(1, next));
      video.volume = clamped;
      if (clamped > 0) setListenerMuted(video, false);
      setVolumeState(clamped);
      setMuted(listenerMuted(video));
      savePlayerVolume({ muted: listenerMuted(video), volume: clamped });
    },
    [videoRef],
  );

  const showGestureFeedback = useCallback((feedback: GestureFeedback) => {
    setGestureFeedback((previous) => {
      if (
        feedback.kind === "seek" &&
        previous?.kind === "seek" &&
        previous.side === feedback.side
      ) {
        return { ...feedback, amount: previous.amount + feedback.amount };
      }
      return feedback;
    });
    if (gestureTimerRef.current) window.clearTimeout(gestureTimerRef.current);
    gestureTimerRef.current = window.setTimeout(() => setGestureFeedback(null), 700);
  }, []);

  useEffect(() => {
    const stage = stageRef.current;
    if (!stage) return;
    let pointer:
      | {
          id: number;
          x: number;
          y: number;
          right: boolean;
          volume: number;
          moved: boolean;
        }
      | undefined;
    let lastTap: { time: number; side: "left" | "right" } | undefined;
    const excluded = (target: EventTarget | null) =>
      target instanceof Element && Boolean(target.closest(".bf-transport, .bf-scrubber"));
    const down = (event: PointerEvent) => {
      if (event.pointerType !== "touch" || excluded(event.target)) return;
      const rect = stage.getBoundingClientRect();
      pointer = {
        id: event.pointerId,
        x: event.clientX,
        y: event.clientY,
        right: event.clientX >= rect.left + rect.width / 2,
        volume: videoRef.current ? fadeBaseVolume(videoRef.current) : 1,
        moved: false,
      };
    };
    const move = (event: PointerEvent) => {
      if (!pointer || event.pointerId !== pointer.id || !pointer.right) return;
      const dx = event.clientX - pointer.x;
      const dy = event.clientY - pointer.y;
      if (Math.abs(dy) < GESTURE_THRESHOLD || Math.abs(dy) <= Math.abs(dx)) return;
      pointer.moved = true;
      event.preventDefault();
      const rect = stage.getBoundingClientRect();
      const next = pointer.volume - dy / Math.max(rect.height, 1);
      setVolume(next);
      showGestureFeedback({ kind: "volume", value: Math.max(0, Math.min(1, next)) });
    };
    const up = (event: PointerEvent) => {
      if (!pointer || event.pointerId !== pointer.id) return;
      const currentPointer = pointer;
      pointer = undefined;
      if (currentPointer.moved) return;
      const distance = Math.hypot(
        event.clientX - currentPointer.x,
        event.clientY - currentPointer.y,
      );
      if (distance >= GESTURE_THRESHOLD) return;
      const side = currentPointer.right ? "right" : "left";
      const now = Date.now();
      if (lastTap && lastTap.side === side && now - lastTap.time <= 350) {
        const amount = side === "left" ? -activeSkipBack : activeSkipForward;
        seekBy(amount);
        showGestureFeedback({ kind: "seek", side, amount: Math.abs(amount) });
      }
      lastTap = { time: now, side };
    };
    // Only touchcancel reverts: Chrome may fire pointercancel mid-drag while
    // the slider's touch events carry on to a normal touchend.
    const cancel = () => {
      pointer = undefined;
    };
    stage.addEventListener("pointerdown", down);
    stage.addEventListener("pointermove", move, { passive: false });
    stage.addEventListener("pointerup", up);
    stage.addEventListener("pointercancel", cancel);
    return () => {
      stage.removeEventListener("pointerdown", down);
      stage.removeEventListener("pointermove", move);
      stage.removeEventListener("pointerup", up);
      stage.removeEventListener("pointercancel", cancel);
      if (gestureTimerRef.current) window.clearTimeout(gestureTimerRef.current);
    };
  }, [
    activeSkipBack,
    activeSkipForward,
    seekBy,
    setVolume,
    showGestureFeedback,
    stageRef,
    videoRef,
  ]);

  const togglePlay = useCallback(() => {
    if (followerLocked) return;
    const video = videoRef.current;
    if (!video) return;
    if (activeMediaId && isGaplessPlaying(video, activeMediaId)) {
      const heard = heardTime(video, activeMediaId);
      pauseGapless(video, activeMediaId);
      video.pause();
      if (Number.isFinite(heard)) {
        video.currentTime = heard;
        if (!multipart) setCurrent(heard * songScale);
      }
      setPaused(true);
      return;
    }
    toggleVideoPlayback(video);
  }, [followerLocked, videoRef, activeMediaId, multipart, songScale]);

  const toggleFullscreen = useCallback(() => {
    const stage = stageRef.current;
    if (!stage) return;
    if (document.fullscreenElement === stage) {
      document.exitFullscreen?.().catch(() => {});
    } else {
      stage.requestFullscreen?.().catch(() => {});
    }
  }, [stageRef]);

  const toggleMute = useCallback(() => {
    const video = videoRef.current;
    if (!video) return;
    setListenerMuted(video, !listenerMuted(video));
    setMuted(listenerMuted(video));
    // A skip fade holds the element lower for a moment; save the listener's own level.
    savePlayerVolume({ muted: listenerMuted(video), volume: fadeBaseVolume(video) });
  }, [videoRef]);

  const getStreamTime = useCallback(() => {
    const video = videoRef.current;
    if (!video) return 0;
    const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
    return gaplessActive ? heardTime(video, activeMediaId) : video.currentTime;
  }, [videoRef, activeMediaId]);

  const getStreamDuration = useCallback(() => {
    const video = videoRef.current;
    if (!video) return 0;
    const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
    const baseDuration = playbackDurationSeconds(serverDuration, video.duration * songScale);
    const effectiveDuration = gaplessActive
      ? Math.max(baseDuration, heardDuration(video, activeMediaId) * songScale)
      : baseDuration;
    return effectiveDuration / songScale;
  }, [videoRef, activeMediaId, serverDuration, songScale]);

  const seekStreamTo = useCallback(
    (streamSeconds: number) => {
      const video = videoRef.current;
      if (!video || !Number.isFinite(streamSeconds)) return;
      if (multipart) {
        multipart.seek(streamSeconds * songScale);
        return;
      }
      const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
      const streamDur = getStreamDuration();
      const maxStream = Number.isFinite(streamDur) && streamDur > 0 ? streamDur : Infinity;
      const target = Math.max(0, Math.min(maxStream, streamSeconds));
      seekStream(video, target, gaplessActive);
      setCurrent(target * songScale);
    },
    [videoRef, multipart, songScale, activeMediaId, getStreamDuration, seekStream],
  );

  const markerModel = buildMarkerStripModel(state.markers, {
    durationSeconds: duration,
    currentTimeSeconds: current,
  });

  function seekTo(seconds: number | null) {
    const video = videoRef.current;
    if (!video || seconds === null) return;
    if (multipart) {
      multipart.seek(seconds);
      return;
    }
    const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
    const target = Math.max(0, Math.min(duration || Infinity, seconds)) / songScale;
    seekStream(video, target, gaplessActive);
  }

  function handleSkipSegment() {
    const activeSkip = markerModel.skip;
    if (!activeSkip) return;
    const isTerminalCredits =
      activeSkip.segmentKind === "credits" &&
      duration > 0 &&
      duration - activeSkip.endSeconds <= 10;
    if (isTerminalCredits && onSkipToNext) {
      onSkipToNext();
      return;
    }
    if (videoRef.current) {
      seekTo(activeSkip.endSeconds);
      if (!followerLocked) {
        onManualSkipSegment?.(activeSkip);
      }
    }
  }

  const visualControls = audioStage && canVisualize();
  usePlayerShortcuts({
    videoRef,
    skipBack: activeSkipBack,
    skipForward: activeSkipForward,
    ...(specInputs && { horizontal: specInputs.chromeHidden }),
    speeds: SPEEDS,
    setSpeed: onSpeed,
    markers: state.markers,
    songScale,
    multipart,
    togglePlay,
    // The audio stage has no fullscreen (CORE-1637): the shortcut does nothing there.
    toggleFullscreen: audioStage ? noop : toggleFullscreen,
    toggleMute,
    seekBy,
    seekTo: seekStreamTo,
    streamTime: getStreamTime,
    streamDuration: getStreamDuration,
    setVolume,
    subtitleOptions: tracks.subtitleOptions,
    audioOptions: tracks.audioOptions,
    selectSubtitle: tracks.selectSubtitle,
    selectAudio: tracks.selectAudio,
    onPreviousInQueue,
    onNextInQueue,
    onSkipSegment: markerModel.skip ? handleSkipSegment : undefined,
    ...(visualControls && {
      onPreviousVisual: () => stepVisual(-1),
      onNextVisual: () => stepVisual(1),
    }),
    onHelp: () => {
      setSettingsOpen(false);
      setOpen("shortcuts", true);
    },
  });

  async function togglePictureInPicture() {
    const video = videoRef.current;
    if (!video || !pipSupported) return;
    const exiting = pipActive || document.pictureInPictureElement === video;
    setPipFailure(null);
    try {
      if (exiting) {
        await document.exitPictureInPicture();
        setPipActive(document.pictureInPictureElement === video);
      } else {
        await video.requestPictureInPicture();
        setPipActive(document.pictureInPictureElement === video);
      }
    } catch {
      setPipFailure(exiting ? "exit" : "request");
      setPipActive(document.pictureInPictureElement === video);
    }
  }

  function setPlaybackPosition(value: number) {
    const video = videoRef.current;
    if (video && Number.isFinite(value)) {
      // A scrub can commit long after the press that began it, so the seek
      // itself marks the viewer's intent for a Watch Party.
      markViewerIntent();
      if (multipart) {
        multipart.seek(value);
      } else {
        const gaplessActive = Boolean(activeMediaId && isGaplessPlaying(video, activeMediaId));
        seekStream(video, value / songScale, gaplessActive);
      }
      setCurrent(value);
    }
  }

  function onScrubberKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    // Under skip-interval-scrubber the focused scrubber skips (ADR-0246 §6.2).
    const input = specInputs?.scrubberFocused[e.key === "ArrowLeft" ? "left" : "right"];
    if (input?.action === "none") return;
    if (input?.action === "skip-back") return seekBy(-activeSkipBack);
    if (input?.action === "skip-forward") return seekBy(activeSkipForward);
    const amount = e.shiftKey ? 30 : 5;
    seekBy(e.key === "ArrowLeft" ? -amount : amount);
  }

  // A drag previews its position (thumb, time and trickplay) and seeks once
  // on release (CORE-1360); keyboard steps seek straight away. The release is
  // read from the document as well as from onValueCommitted: on a touch tap
  // the slider sees touchstart and pointerdown at the same value and skips its
  // own commit, which would leave the tap previewed but never seeked.
  function onScrubberValueChange(value: number, details: Slider.Root.ChangeEventDetails) {
    if (details.reason === "keyboard") {
      pendingScrubRef.current = null;
      lastCommittedScrubRef.current = value;
      setPlaybackPosition(value);
      return;
    }
    pendingScrubRef.current = value;
    lastCommittedScrubRef.current = null;
    setScrubValue(value);
    if (duration > 0) previewAt(Math.max(0, Math.min(1, value / duration)));
  }

  function commitScrub(committedValue?: number) {
    const hasCommittedValue = typeof committedValue === "number" && Number.isFinite(committedValue);
    const value = hasCommittedValue ? committedValue : pendingScrubRef.current;
    setTrickplay(null);
    setHover(null);
    if (value === null) return;
    if (
      hasCommittedValue &&
      pendingScrubRef.current === null &&
      lastCommittedScrubRef.current === value
    ) {
      return;
    }
    pendingScrubRef.current = null;
    lastCommittedScrubRef.current = value;
    setScrubValue(null);
    setPlaybackPosition(value);
  }
  commitScrubRef.current = () => commitScrub();

  // Trickplay preview on scrubber hover (and keep synced during drag), ported from updateTrickplayPreview.
  function onScrubberPointerMove(e: ReactPointerEvent<HTMLElement>) {
    if (pendingScrubRef.current !== null) {
      if (duration > 0) previewAt(Math.max(0, Math.min(1, pendingScrubRef.current / duration)));
      return;
    }
    const rect = e.currentTarget.getBoundingClientRect();
    previewAt(Math.max(0, Math.min(1, (e.clientX - rect.left) / Math.max(rect.width, 1))));
  }

  function previewAt(ratio: number) {
    const time = ratio * duration;
    setHover(duration > 0 ? { left: ratio * 100, time } : null);
    if (!state.trickplay) {
      setTrickplay(null);
      return;
    }
    const tile = resolveTrickplayTile(state.trickplay, time);
    if (!tile) {
      setTrickplay(null);
      return;
    }
    const sheetURL = resolveTrickplaySheetURL(tile.sheet, state.trickplayBaseURL);
    setTrickplay({
      left: ratio * 100,
      time,
      sheetURL,
      spriteW: tile.width * 10,
      spriteH: tile.height * 10,
      x: tile.x,
      y: tile.y,
    });
  }

  const scrub = scrubberPosition(scrubValue ?? current, duration);
  const position = scrub.seconds;
  const previousChapter = chapterSeekTarget(state.markers, current, -1);
  const nextChapter = chapterSeekTarget(state.markers, current, 1);
  const chapters = buildChapterList(state.markers, {
    thumbnailBase: state.info?.assets?.markerThumbnailBase,
    currentTimeSeconds: current,
    durationSeconds: duration,
  });
  const showChaptersDrawerButton = audioStage && !onUpNextToggle && chapters.length > 0;
  const chapterTransportControls =
    !audioStage && !onPreviousInQueue && !onNextInQueue && chapters.length > 0;
  const skipBackLabel = t("seekBackSeconds", { seconds: activeSkipBack });
  const skipForwardLabel = t("seekForwardSeconds", { seconds: activeSkipForward });

  const volumeLevel = muted ? 0 : volume;
  const VolumeIcon = volumeLevel === 0 ? VolumeX : volumeLevel < 0.5 ? Volume1 : Volume2;
  const menuSide = narrow ? "top" : "left";
  const progressPercent = scrub.percent;
  const bufferedPercent = duration > 0 ? Math.min(100, (buffered / duration) * 100) : 0;
  // Music seek bar (CORE-2401): the track's waveform, or a flat placeholder of
  // the same shape while it loads, so the bar does not jump between songs.
  const next = state.info?.next;
  const waveformNext =
    serverQueueNextID === undefined || serverQueueNextID === next?.mediaID ? next : undefined;
  const waveform = useWaveform({
    mediaID,
    infoMediaID: state.mediaID,
    url: multipart ? undefined : state.info?.assets?.waveform,
    nextMediaID: waveformNext?.mediaID,
    nextURL: waveformNext?.assets?.waveform,
  });
  const allowWaveform = activeCapabilities.supportsWaveform
    ? activeLook.scrubberStyle === "waveform"
    : libraryType === undefined &&
      lookCapabilities === undefined &&
      (look ?? fallbackLook.look).scrubberStyle === "waveform";
  const showWaveform = allowWaveform && (!!waveform.points || waveform.pending);

  return (
    <div
      className={markerModel.skip ? "bf-transport has-skip-segment" : "bf-transport"}
      {...playerLookAttributes(activeLook)}
    >
      <div aria-hidden="true" className="bf-transport-scrim" />
      {gestureFeedback && (
        <div
          className={`bf-gesture-feedback is-${gestureFeedback.kind} ${
            gestureFeedback.kind === "seek" ? `is-${gestureFeedback.side}` : ""
          }`}
          role="status"
          aria-live="polite"
        >
          {gestureFeedback.kind === "seek"
            ? t(gestureFeedback.side === "left" ? "gestureSeekBack" : "gestureSeekForward", {
                seconds: gestureFeedback.amount,
              })
            : t("gestureVolume", { volume: Math.round(gestureFeedback.value * 100) })}
        </div>
      )}

      {markerModel.skip && (
        <button
          type="button"
          onClick={handleSkipSegment}
          data-segment-kind={markerModel.skip.segmentKind}
          className="bf-control is-skip-segment"
        >
          <span>{skipSegmentLabel(markerModel.skip, t)}</span>
          <kbd className="bf-skip-segment-kbd" aria-hidden="true">
            S
          </kbd>
          <ChevronRight aria-hidden="true" />
        </button>
      )}
      <div className="bf-transport-bottom">
        <div className="bf-player-meta">
          <h2 dir="auto">{mediaTitle || t("playbackDetails")}</h2>
          {visualControls && activeLook.showVisualizerStrip && <VisualControls />}
        </div>

        {/* Media timelines run left to right in every locale (Material bidi guidance), so the
            scrubber and its clock stay ltr under an rtl document (CORE-2106). */}
        <DirectionProvider direction="ltr">
          <div className="bf-scrub-row" dir="ltr">
            <span className="bf-time is-start">{scrub.elapsedLabel}</span>
            <div className={`bf-scrub-wrap${showWaveform ? " has-waveform" : ""}`}>
              <Slider.Root
                min={0}
                max={Math.max(duration, 0.1)}
                step={0.1}
                value={position}
                thumbAlignment="center"
                onValueChange={onScrubberValueChange}
                onValueCommitted={commitScrub}
                className="bf-slider-root bf-scrubber"
              >
                <input
                  aria-hidden="true"
                  tabIndex={-1}
                  type="range"
                  min={0}
                  max={duration || 0}
                  step={0.1}
                  value={position}
                  onChange={() => undefined}
                  className="bf-scrubber-visual"
                />
                <Slider.Control
                  className="bf-slider-control"
                  onPointerMove={onScrubberPointerMove}
                  onPointerLeave={() => {
                    if (pendingScrubRef.current !== null) return;
                    setTrickplay(null);
                    setHover(null);
                  }}
                >
                  <Slider.Track className="bf-slider-track">
                    {showWaveform && (
                      <WaveformBars
                        points={waveform.points}
                        progressPercent={progressPercent}
                        playing={!paused}
                      />
                    )}
                    <span
                      aria-hidden="true"
                      className="bf-slider-buffered"
                      style={{ width: `${bufferedPercent}%` }}
                    />
                    {hover && (
                      <span
                        aria-hidden="true"
                        className="bf-slider-hover"
                        style={{
                          left: `${Math.min(progressPercent, hover.left)}%`,
                          width: `${Math.abs(hover.left - progressPercent)}%`,
                        }}
                      />
                    )}
                    <Slider.Indicator className="bf-slider-indicator" />
                    {/* Marker strip overlaid on the scrubber track (aria-hidden). */}
                    <span aria-hidden="true" className="bf-marker-strip">
                      {markerModel.ranges.map((range, i) => (
                        <span
                          key={`range-${i}`}
                          title={range.title}
                          data-segment-kind={range.segmentKind}
                          className="bf-marker-range"
                          style={{
                            left: `${range.leftPercent}%`,
                            width: `${range.widthPercent}%`,
                          }}
                        />
                      ))}
                      {markerModel.ticks.map((tick, i) => (
                        <span
                          key={`tick-${i}`}
                          title={tick.title}
                          className="bf-marker-tick"
                          style={{ left: `${tick.leftPercent}%` }}
                        />
                      ))}
                    </span>
                  </Slider.Track>
                  <Slider.Thumb
                    className="bf-slider-thumb"
                    onKeyDown={onScrubberKeyDown}
                    getAriaLabel={() => t("playbackPosition")}
                    aria-valuetext={formatAriaTime(position, duration, t)}
                  />
                </Slider.Control>
              </Slider.Root>
              {trickplay ? (
                <div className="bf-trickplay" style={{ left: `${trickplay.left}%` }}>
                  <div
                    className="bf-trickplay-frame"
                    style={{
                      backgroundImage: `url("${trickplay.sheetURL}")`,
                      backgroundSize: `${trickplay.spriteW}px ${trickplay.spriteH}px`,
                      backgroundPosition: `-${trickplay.x}px -${trickplay.y}px`,
                    }}
                  />
                  <span className="bf-trickplay-time">{formatClockTime(trickplay.time)}</span>
                </div>
              ) : (
                hover && (
                  <span
                    aria-hidden="true"
                    className="bf-scrub-tooltip"
                    style={{ left: `${hover.left}%` }}
                  >
                    {formatClockTime(hover.time)}
                  </span>
                )
              )}
            </div>
            <span className="bf-time is-end">{scrub.remainingLabel}</span>
          </div>
        </DirectionProvider>

        <div className="bf-controls bf-transport-row">
          <div className="bf-primary-controls">
            {shuffle && activeLook.showQueueControls && (
              <button
                type="button"
                onClick={shuffle.onToggle}
                aria-pressed={shuffle.on}
                aria-label={t("playerShuffle")}
                title={shuffle.on ? t("playerShuffleOn") : t("playerShuffleOff")}
                className="bf-control is-icon"
              >
                <Shuffle aria-hidden="true" />
                {shuffle.on && <span aria-hidden="true" className="bf-control-dot" />}
              </button>
            )}
            {activeLook.showShuttleControls &&
              (onPreviousInQueue ? (
                <span className="bf-neighbour">
                  <button
                    type="button"
                    onClick={onPreviousInQueue}
                    aria-label={
                      previousTitle
                        ? t("previousInQueueNamed", { title: previousTitle })
                        : t("previousInQueue")
                    }
                    className="bf-control is-icon"
                  >
                    <SkipBack aria-hidden="true" />
                  </button>
                  {previousTitle && (
                    <NeighbourTip eyebrow={t("previousInQueue")} title={previousTitle} />
                  )}
                </span>
              ) : (
                chapterTransportControls && (
                  <button
                    type="button"
                    onClick={() => seekTo(previousChapter)}
                    disabled={previousChapter === null}
                    aria-label={t("previousChapter")}
                    title={t("previousChapter")}
                    className="bf-control is-icon"
                  >
                    <SkipBack aria-hidden="true" />
                    <span className="sr-only">{t("previousChapter")}</span>
                  </button>
                )
              ))}
            {activeLook.showSkipButtons && renderSkipControl("back")}
            <button
              type="button"
              onClick={togglePlay}
              aria-label={paused ? t("play") : t("pause")}
              className="bf-control is-icon is-primary"
            >
              {paused ? <Play aria-hidden="true" /> : <Pause aria-hidden="true" />}
              <span className="sr-only">{paused ? t("play") : t("pause")}</span>
            </button>
            {activeLook.showSkipButtons && renderSkipControl("forward")}
            {activeLook.showShuttleControls &&
              (onNextInQueue ? (
                <span className="bf-neighbour">
                  <button
                    type="button"
                    onClick={onNextInQueue}
                    aria-label={
                      nextTitle ? t("nextInQueueNamed", { title: nextTitle }) : t("nextInQueue")
                    }
                    className="bf-control is-icon"
                  >
                    <SkipForward aria-hidden="true" />
                  </button>
                  {nextTitle && <NeighbourTip eyebrow={t("nextInQueue")} title={nextTitle} />}
                </span>
              ) : (
                chapterTransportControls && (
                  <button
                    type="button"
                    onClick={() => seekTo(nextChapter)}
                    disabled={nextChapter === null}
                    aria-label={t("nextChapter")}
                    title={t("nextChapter")}
                    className="bf-control is-icon"
                  >
                    <SkipForward aria-hidden="true" />
                    <span className="sr-only">{t("nextChapter")}</span>
                  </button>
                )
              ))}
            {repeat && activeLook.showQueueControls && (
              <button
                type="button"
                onClick={repeat.onCycle}
                aria-label={t(REPEAT_LABELS[repeat.mode])}
                title={t(REPEAT_LABELS[repeat.mode])}
                data-repeat={repeat.mode}
                className="bf-control is-icon"
              >
                {repeat.mode === "one" ? (
                  <Repeat1 aria-hidden="true" />
                ) : (
                  <Repeat aria-hidden="true" />
                )}
                {repeat.mode !== "off" && <span aria-hidden="true" className="bf-control-dot" />}
              </button>
            )}
          </div>

          {activeLook.showShuttleControls && !chapterTransportControls && (
            <>
              <button
                type="button"
                onClick={() => seekTo(previousChapter)}
                disabled={previousChapter === null}
                aria-label={t("previousChapter")}
                className="bf-control is-icon is-chapter"
              >
                <ChevronsLeft aria-hidden="true" />
                <span className="sr-only">{t("previousChapter")}</span>
              </button>
              <button
                type="button"
                onClick={() => seekTo(nextChapter)}
                disabled={nextChapter === null}
                aria-label={t("nextChapter")}
                className="bf-control is-icon is-chapter"
              >
                <ChevronsRight aria-hidden="true" />
                <span className="sr-only">{t("nextChapter")}</span>
              </button>
            </>
          )}
          {!showChaptersDrawerButton && (
            <ChapterList
              chapters={chapters}
              trickplay={state.trickplay}
              trickplayBaseURL={state.trickplayBaseURL}
              container={layerRef}
              onSeek={seekTo}
              onOpenChange={setChaptersOpen}
            />
          )}

          <div className="bf-volume">
            <button
              type="button"
              onClick={toggleMute}
              aria-label={muted ? t("unmute") : t("mute")}
              className="bf-control is-icon"
            >
              <VolumeIcon aria-hidden="true" />
              <span className="sr-only">{muted ? t("unmute") : t("mute")}</span>
            </button>
            <label className="bf-volume-control">
              <span className="sr-only">{t("volume")}</span>
              <Slider.Root
                min={0}
                max={1}
                step={0.05}
                value={volumeLevel}
                onValueChange={setVolume}
                className="bf-slider-root"
              >
                <input
                  aria-hidden="true"
                  tabIndex={-1}
                  type="range"
                  min={0}
                  max={1}
                  step={0.05}
                  value={volumeLevel}
                  onChange={() => undefined}
                  className="bf-volume-slider"
                />
                <Slider.Control className="bf-slider-control">
                  <Slider.Track className="bf-slider-track">
                    <Slider.Indicator className="bf-slider-indicator" />
                  </Slider.Track>
                  <Slider.Thumb
                    className="bf-slider-thumb"
                    getAriaLabel={() => t("volume")}
                    aria-valuetext={t("volumePercent", {
                      volume: Math.round(volumeLevel * 100),
                    })}
                  />
                </Slider.Control>
              </Slider.Root>
            </label>
          </div>

          <span aria-hidden="true" className="bf-transport-spacer" />

          {onUpNextToggle && activeLook.showPlaylistButton && (
            <button
              type="button"
              onClick={onUpNextToggle}
              aria-pressed={!!upNextOpen}
              aria-label={t("upNextList")}
              className="bf-control is-icon"
            >
              <ListOrdered aria-hidden="true" />
            </button>
          )}
          {showChaptersDrawerButton && (
            <button
              type="button"
              onClick={() => setChaptersDrawerOpen((open) => !open)}
              aria-pressed={chaptersDrawerOpen}
              aria-label={t("chapters")}
              className="bf-control is-icon"
            >
              <ListOrdered aria-hidden="true" />
            </button>
          )}
          {onAmbientChange && (
            <button
              type="button"
              onClick={() => onAmbientChange(!ambient)}
              aria-pressed={!!ambient}
              aria-label={t("ambientMode")}
              className="bf-control is-icon"
            >
              <Moon aria-hidden="true" />
            </button>
          )}
          {audioStage && onLyricsOpenChange && activeLook.showLyricsButton && (
            <button
              type="button"
              onClick={() => onLyricsOpenChange(!lyricsOpen)}
              aria-pressed={lyricsOpen}
              aria-label={t("lyrics")}
              className={`bf-control is-icon bf-lyrics-toggle${lyricsOpen ? " is-open" : ""}`}
            >
              <MicVocal aria-hidden="true" />
              <span className="sr-only">{t("lyrics")}</span>
            </button>
          )}
          {onPlayMusicQueue && onRetryMusicQueue && activeLook.showPlaylistButton && (
            <MusicQueuePanel
              open={musicQueueOpen}
              onOpenChange={(open) => setOpen("musicQueue", open)}
              onPlay={onPlayMusicQueue}
              onRetry={onRetryMusicQueue}
              currentID={mediaID}
              queue={musicQueue}
              fallbackRows={musicQueueFallback}
            />
          )}
          {onShare && (
            <button
              type="button"
              onClick={() => onShare(Math.floor(current))}
              aria-label={t("shareCurrentTime")}
              className="bf-control is-icon"
            >
              <Share2 aria-hidden="true" />
              <span className="sr-only">{t("share")}</span>
            </button>
          )}

          {/* One settings sheet holds the secondary controls: speed, tracks,
              subtitle styling, the per-show skip interval and details. */}
          <div ref={settingsAnchorRef} className="bf-settings-anchor">
            <button
              ref={settingsButtonRef}
              type="button"
              onClick={() => (settingsOpen ? closeSettings(false) : setSettingsOpen(true))}
              aria-label={t("playbackSettings")}
              aria-haspopup="dialog"
              aria-expanded={settingsOpen}
              aria-controls={settingsOpen ? settingsId : undefined}
              className={`bf-control is-icon bf-settings-button${settingsOpen ? " is-open" : ""}`}
            >
              <Settings aria-hidden="true" />
              <span className="sr-only">{t("playbackSettings")}</span>
            </button>
            {settingsOpen && (
              <div
                ref={settingsPanelRef}
                id={settingsId}
                role="dialog"
                aria-label={t("playbackSettings")}
                className="bf-settings"
                onKeyDown={(event) => {
                  if (event.key !== "Escape" || openKey !== null) return;
                  event.preventDefault();
                  event.stopPropagation();
                  closeSettings(true);
                }}
              >
                <p aria-hidden="true" className="bf-settings-title">
                  {t("playbackSettings")}
                </p>
                {/* The audio stage has its own persisted Speed control (CORE-2960). */}
                {audioStage && listening?.(layerRef, menuSide, { position: current, seek: seekTo })}
                {!audioStage && (
                  <label className="bf-settings-row">
                    <span aria-hidden="true" className="bf-settings-tile">
                      <Gauge />
                    </span>
                    <span className="bf-settings-label">{t("playbackSpeed")}</span>
                    <NativeSelect
                      aria-label={t("playbackSpeed")}
                      className="bf-settings-select"
                      value={String(playbackRate)}
                      onValueChange={(value) => {
                        const next = Number(value);
                        if (videoRef.current) videoRef.current.playbackRate = next;
                        setPlaybackRate(next);
                      }}
                    >
                      {SPEEDS.map((speed) => (
                        <option key={speed} value={speed}>
                          {speed}×
                        </option>
                      ))}
                    </NativeSelect>
                  </label>
                )}
                {!audioStage && activeLook.showSleepTimer && sleepTimer?.(layerRef, menuSide)}
                {(!audioOnly || tracks.audioOptions.length > 1) && (
                  <TransportMenu
                    label={t("audio")}
                    ariaLabel={t("audio")}
                    icon={<AudioLines />}
                    container={layerRef}
                    side={menuSide}
                    options={tracks.audioOptions}
                    open={openKey === "audio"}
                    onOpenChange={(open) => setOpen("audio", open)}
                    onSelect={tracks.selectAudio}
                  />
                )}
                {!audioOnly && (
                  <TransportMenu
                    label={t("subtitles")}
                    ariaLabel={t("subtitles")}
                    icon={<Captions />}
                    container={layerRef}
                    side={menuSide}
                    options={subtitleOptions}
                    open={openKey === "subtitle"}
                    onOpenChange={(open) => setOpen("subtitle", open)}
                    onSelect={onSubtitleRow}
                  />
                )}
                {subtitle.stylingAvailable && (
                  <SubtitleStylePanel
                    open={openKey === "subtitleStyle"}
                    onOpenChange={(open) => setOpen("subtitleStyle", open)}
                    appearance={subtitleAppearance}
                    onAppearanceChange={onSubtitleAppearanceChange}
                    syncOffset={subtitle.syncOffset}
                    nudgeSync={subtitle.nudgeSync}
                    resetSync={subtitle.resetSync}
                    reset={resetSubtitles}
                    syncSupported={subtitle.syncSupported}
                  />
                )}
                {audioSyncAvailable && (
                  <AudioSyncPanel
                    open={openKey === "audioSync"}
                    onOpenChange={(open) => setOpen("audioSync", open)}
                    audioDelay={audioSync.audioDelay}
                    nudgeAudioDelay={audioSync.nudgeAudioDelay}
                    resetAudioDelay={audioSync.resetAudioDelay}
                    supported={audioSync.audioDelaySupported}
                  />
                )}
                {onSelectVersion && versionOptions.length > 1 && (
                  <TransportMenu
                    label={t("version")}
                    ariaLabel={t("version")}
                    icon={<Layers />}
                    container={layerRef}
                    side={menuSide}
                    options={versionOptions}
                    open={openKey === "version"}
                    onOpenChange={(open) => setOpen("version", open)}
                    onSelect={(id) => {
                      closeSettings(true);
                      onSelectVersion(id);
                    }}
                  />
                )}
                {!audioOnly && (
                  <TransportMenu
                    label={t("quality")}
                    ariaLabel={t("quality")}
                    icon={<MonitorPlay />}
                    container={layerRef}
                    side={menuSide}
                    options={tracks.qualityOptions}
                    open={openKey === "quality"}
                    onOpenChange={(open) => setOpen("quality", open)}
                    onSelect={tracks.selectQuality}
                  />
                )}
                {audioOnly && <TrackMotionSettings />}
                {audioOnly && <VisualSettings />}
                {audioStage && onGaplessPlaybackChange && (
                  <button
                    type="button"
                    role="menuitemcheckbox"
                    aria-checked={gaplessPlayback}
                    className="bf-settings-row"
                    data-active={gaplessPlayback ? "" : undefined}
                    onClick={() => onGaplessPlaybackChange(!gaplessPlayback)}
                  >
                    <span aria-hidden="true" className="bf-settings-tile">
                      <AudioLines />
                    </span>
                    <span className="bf-settings-label">{t("playerGaplessPlayback")}</span>
                    <span className="bf-settings-value">
                      {gaplessPlayback ? t("playbackInfoOn") : t("playbackInfoOff")}
                    </span>
                  </button>
                )}
                {!audioOnly && onShowSkipIntervalChange && showSkipIntervalLabel && (
                  <label className="bf-settings-row">
                    <span aria-hidden="true" className="bf-settings-tile">
                      <Timer />
                    </span>
                    <span className="bf-settings-label is-stacked">
                      <span>{t("settingsSkipIntervalLabel")}</span>
                      {showSkipIntervalCollection && (
                        <span className="bf-settings-sublabel">{showSkipIntervalCollection}</span>
                      )}
                    </span>
                    <NativeSelect
                      aria-label={showSkipIntervalLabel}
                      className="bf-settings-select"
                      value={showSkipInterval || "__profile_default__"}
                      onValueChange={(value) =>
                        onShowSkipIntervalChange(
                          value === "__profile_default__" ? "" : (value as SkipInterval),
                        )
                      }
                    >
                      <option value="__profile_default__">{t("settingsSkipIntervalLabel")}</option>
                      {SKIP_INTERVALS.map((seconds) => (
                        <option key={seconds} value={seconds}>
                          {t("secondsShort", { seconds })}
                        </option>
                      ))}
                    </NativeSelect>
                  </label>
                )}
                {state.info?.mediaClass !== "audio" && (
                  <label className="bf-settings-row">
                    <span aria-hidden="true" className="bf-settings-tile">
                      <Activity />
                    </span>
                    <span className="bf-settings-label">{t("playbackInfoSetting")}</span>
                    <NativeSelect
                      aria-label={t("playbackInfoSetting")}
                      className="bf-settings-select"
                      value={infoOverlayEnabled ? "on" : "off"}
                      onValueChange={(value) => {
                        const next = value !== "off";
                        setInfoOverlayEnabled(next);
                        savePlaybackInfoOverlayEnabled(next);
                      }}
                    >
                      <option value="on">{t("playbackInfoOn")}</option>
                      <option value="off">{t("playbackInfoOff")}</option>
                    </NativeSelect>
                  </label>
                )}
                <button
                  type="button"
                  className="bf-settings-row"
                  onClick={() => {
                    closeSettings(false);
                    setCustomizerOpen(true);
                  }}
                >
                  <span aria-hidden="true" className="bf-settings-tile">
                    <SlidersHorizontal />
                  </span>
                  <span className="bf-settings-label">{t("playerCustomizerOpen")}</span>
                  <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
                </button>
                <InfoOverlay
                  mediaTitle={mediaTitle}
                  mediaID={mediaID}
                  metadataAttribution={metadataAttribution}
                  info={state.info}
                  stream={state.stream}
                  manualRenditionID={manualRenditionID}
                  hlsActive={state.hlsActive}
                  videoRef={videoRef}
                  hlsRef={hlsRef}
                  open={openKey === "info"}
                  onOpenChange={(open) => setOpen("info", open)}
                />
                {onRenegotiate && (
                  <button
                    type="button"
                    className="bf-settings-row"
                    onClick={() => {
                      closeSettings(true);
                      renegotiate();
                    }}
                  >
                    <span aria-hidden="true" className="bf-settings-tile">
                      <RotateCw />
                    </span>
                    <span className="bf-settings-label">{t("reloadStream")}</span>
                  </button>
                )}
              </div>
            )}
          </div>

          {mediaID && state.info?.mediaClass === "video" && activeLook.showCastButton && (
            <>
              <CastControl videoRef={videoRef} mediaID={mediaID} mediaTitle={mediaTitle} />
              <AirPlayControl videoRef={videoRef} />
            </>
          )}
          {/* A track has no picture to float or fill the screen with (CORE-1637). */}
          {!audioStage && (
            <>
              {activeLook.showPiPButton && (
                <>
                  <button
                    type="button"
                    onClick={() => void togglePictureInPicture()}
                    disabled={!pipSupported}
                    aria-label={pipActive ? t("exitPictureInPicture") : t("pictureInPicture")}
                    aria-describedby={pipStatusId}
                    className="bf-control is-icon"
                    title={!pipSupported ? t("pictureInPictureUnavailable") : undefined}
                  >
                    <PictureInPicture2 aria-hidden="true" />
                    <span className="sr-only">
                      {pipActive ? t("exitPictureInPicture") : t("pictureInPicture")}
                    </span>
                  </button>
                  <span
                    id={pipStatusId}
                    className="bf-player-control-status"
                    role={pipFailure ? "alert" : "status"}
                  >
                    {!pipSupported
                      ? t("pictureInPictureUnavailable")
                      : pipFailure
                        ? t(
                            pipFailure === "exit"
                              ? "pictureInPictureExitFailed"
                              : "pictureInPictureFailed",
                          )
                        : ""}
                  </span>
                </>
              )}
              <button
                type="button"
                onClick={toggleFullscreen}
                aria-label={fullscreen ? t("exitFullscreen") : t("enterFullscreen")}
                className="bf-control is-icon"
              >
                {fullscreen ? <Minimize aria-hidden="true" /> : <Maximize aria-hidden="true" />}
                <span className="sr-only">
                  {fullscreen ? t("exitFullscreen") : t("enterFullscreen")}
                </span>
              </button>
            </>
          )}
        </div>
      </div>
      {/* Listboxes portal here: inside the stage (so stage fullscreen shows
          them) but outside the glass sheet (a backdrop-filter ancestor would
          break their fixed positioning). */}
      <div ref={layerRef} className="bf-transport-layer" />
      <ShortcutHelpOverlay
        open={openKey === "shortcuts"}
        onOpenChange={(open) => setOpen("shortcuts", open)}
        container={layerRef}
        skipBack={activeSkipBack}
        skipForward={activeSkipForward}
        audioStage={!!audioStage}
      />
      {subtitleSearchOpen && (
        <SubtitleSearchDialog
          mediaID={mediaID}
          title={mediaTitle}
          onClose={() => setSubtitleSearchOpen(false)}
          onDownloaded={renegotiate}
        />
      )}
      {playbackInfoOverlay.visible && (
        <PlaybackInfoOverlay summary={playbackInfoOverlay.summary} stageRef={stageRef} />
      )}
      {showChaptersDrawerButton &&
        chaptersDrawerOpen &&
        (stageRef?.current ?? layerRef.current) &&
        createPortal(
          <ChaptersDrawer
            chapters={chapters}
            onSeek={seekTo}
            onClose={() => setChaptersDrawerOpen(false)}
          />,
          (stageRef?.current ?? layerRef.current)!,
        )}
      {customizerOpen &&
        (stageRef?.current ?? layerRef.current) &&
        createPortal(
          <PlayerCustomizerPanel
            open={customizerOpen}
            onClose={() => setCustomizerOpen(false)}
            libraryType={resolvedLibraryType}
            hasAudioStage={!!audioStage}
            look={activeLook}
            capabilities={activeCapabilities}
            isCustomized={activeCustomized}
            onUpdate={handleLookChange}
            onApplyPreset={handleApplyPreset}
            onReset={handleResetLook}
          />,
          (stageRef?.current ?? layerRef.current)!,
        )}
    </div>
  );
}

// The furthest buffered point at or after the playhead, for the scrubber.
function bufferedEnd(video: HTMLVideoElement): number {
  const ranges = video.buffered;
  if (!ranges) return 0;
  for (let i = 0; i < ranges.length; i += 1) {
    if (ranges.start(i) <= video.currentTime + 0.5 && ranges.end(i) >= video.currentTime) {
      return ranges.end(i);
    }
  }
  return 0;
}

const NARROW_QUERY = "(max-width: 640px)";

// Phone width turns the settings sheet into a bottom sheet with listboxes above
// their rows rather than beside them.
function useNarrowViewport(): boolean {
  const [narrow, setNarrow] = useState(
    () => typeof window !== "undefined" && window.matchMedia?.(NARROW_QUERY).matches === true,
  );
  useEffect(() => {
    const query = window.matchMedia?.(NARROW_QUERY);
    if (!query) return;
    const sync = () => setNarrow(query.matches);
    sync();
    query.addEventListener?.("change", sync);
    return () => query.removeEventListener?.("change", sync);
  }, []);
  return narrow;
}

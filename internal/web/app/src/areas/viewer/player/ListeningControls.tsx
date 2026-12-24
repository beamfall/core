import {
  Bookmark as BookmarkIcon,
  ChevronRight,
  Gauge,
  Moon,
  Scissors,
  SkipForward,
  X,
} from "lucide-react";
import { type RefObject, useId, useState } from "react";
import { Menu, Popover, Slider } from "@/components/ui/astryx-primitives";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { BOOKMARK_NOTE_MAX, type Bookmark } from "../lib/bookmarks";
import { CONTAINER_SKIP_CHOICES, type ContainerSkipEdge } from "../lib/preferences";
import { formatClockTime } from "../lib/transport";
import {
  type ContainerSkips,
  minutesAndSeconds,
  SLEEP_MINUTES,
  type SleepTimer,
  SPEED_MAX,
  SPEED_MIN,
  SPEED_PRESETS,
  SPEED_STEP,
} from "./listening";

export interface ListeningControlsProps {
  /** Where the popover and menu portal: the transport's layer, so they show in fullscreen. */
  container: RefObject<HTMLElement | null>;
  /** Which side of its row a popover opens on: left beside the sheet, or above it on a phone. */
  side?: "left" | "top";
  speed: number;
  /** Called while the slider moves; the rate follows without a write. */
  onSpeedPreview: (speed: number) => void;
  /** Called once a speed is chosen, to store it. */
  onSpeed: (speed: number) => void;
  /** The item's container Entity, named in "Use for …"; "" hides the toggle. */
  containerTitle: string;
  /** Whether the container's own speed is in effect. */
  forContainer: boolean;
  onForContainer: (on: boolean) => void;
  /** This item's bookmarks (CORE-3703), ordered by position. */
  bookmarks: Bookmark[];
  /** Saves a bookmark at the playhead; false when the list is full. */
  onAddBookmark: (note: string) => boolean;
  onPlayBookmark: (bookmark: Bookmark) => void;
  onDeleteBookmark: (bookmark: Bookmark) => void;
  /** Seconds skipped at the start and end of the container's items. */
  skips: ContainerSkips;
  onSkip: (edge: ContainerSkipEdge, seconds: number) => void;
  removePauses: boolean;
  onRemovePauses: (on: boolean) => void;
  /** Whether this item has a silence map with long pauses to remove. */
  pausesMapped: boolean;
  /** Seconds of pauses removed this session. */
  savedSeconds: number;
  sleep: SleepTimer | null;
  /** Seconds left on the sleep timer, or null. */
  sleepRemaining: number | null;
  /** Whether "end of this chapter" applies: the item has chapters. */
  canSleepAtChapter: boolean;
  onSleep: (choice: SleepChoice) => void;
  /** Whether to show the sleep timer menu row (defaults to true). */
  showSleepTimer?: boolean;
}

export type SleepChoice = "off" | "item" | "chapter" | `${(typeof SLEEP_MINUTES)[number]}`;

// The audio stage's listening controls (CORE-2960): speed, removing long
// pauses and the sleep timer, drawn as rows of the transport's settings sheet.
// Every state is stored or held by the player; this only draws it.
export function ListeningControls(props: ListeningControlsProps) {
  const t = useT();
  const locale = useDisplayLocale();
  const number = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 });
  const speedText = (value: number) => t("listenSpeedValue", { speed: number.format(value) });
  const pausesId = useId();
  const saved = minutesAndSeconds(props.savedSeconds);
  const pausesNote = !props.removePauses
    ? ""
    : props.pausesMapped
      ? t("listenSaved", saved)
      : t("listenNoPauseMap");

  return (
    <div className="bf-listen" role="group" aria-label={t("listenControls")}>
      <SpeedPopover {...props} speedText={speedText} />
      {props.containerTitle && <SkipMenu {...props} edge="first" />}
      {props.containerTitle && <SkipMenu {...props} edge="last" />}
      <label htmlFor={pausesId} className="bf-settings-row bf-listen-pauses">
        <span aria-hidden="true" className="bf-settings-tile">
          <Scissors />
        </span>
        <span className="bf-settings-label is-stacked">
          <span>{t("settingsTrimSilence")}</span>
          {pausesNote && (
            <span id={`${pausesId}-note`} className="bf-settings-sublabel">
              {pausesNote}
            </span>
          )}
        </span>
        <Switch
          id={pausesId}
          checked={props.removePauses}
          onCheckedChange={props.onRemovePauses}
          aria-describedby={pausesNote ? `${pausesId}-note` : undefined}
        />
      </label>
      <BookmarksPopover {...props} />
      {(props.showSleepTimer ?? true) && <SleepTimerMenu {...props} />}
    </div>
  );
}

function SpeedPopover({
  container,
  side = "left",
  speed,
  onSpeedPreview,
  onSpeed,
  containerTitle,
  forContainer,
  onForContainer,
  speedText,
}: ListeningControlsProps & { speedText: (value: number) => string }) {
  const t = useT();
  const toggleId = useId();
  const current = speedText(speed);
  return (
    <Popover.Root>
      <Popover.Trigger
        className="bf-settings-row"
        aria-label={t("listenSpeedButton", { speed: current })}
      >
        <span aria-hidden="true" className="bf-settings-tile">
          <Gauge />
        </span>
        <span aria-hidden="true" className="bf-settings-label">
          {t("playbackSpeed")}
        </span>
        <span aria-hidden="true" className="bf-settings-value">
          {current}
        </span>
        <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
      </Popover.Trigger>
      <Popover.Portal container={container}>
        <Popover.Positioner
          className="bf-menu-positioner bf-listen-positioner"
          side={side}
          align={side === "top" ? "end" : "center"}
          sideOffset={10}
          collisionPadding={12}
        >
          <Popover.Popup className="bf-menu bf-listen-popup">
            <div className="bf-listen-popup-head">
              <Popover.Title className="bf-listen-popup-title">{t("listenSpeed")}</Popover.Title>
              <span aria-hidden="true" className="bf-listen-speed">
                {current}
              </span>
            </div>
            <Slider.Root
              min={SPEED_MIN}
              max={SPEED_MAX}
              step={SPEED_STEP}
              value={speed}
              onValueChange={(value) => onSpeedPreview(Number(value))}
              onValueCommitted={(value) => onSpeed(Number(value))}
              className="bf-slider-root bf-listen-slider"
            >
              <Slider.Control className="bf-slider-control">
                <Slider.Track className="bf-slider-track">
                  <Slider.Indicator className="bf-slider-indicator" />
                </Slider.Track>
                <Slider.Thumb
                  className="bf-slider-thumb"
                  getAriaLabel={() => t("playbackSpeed")}
                  getAriaValueText={(_, value) => speedText(value)}
                />
              </Slider.Control>
            </Slider.Root>
            <div className="bf-listen-presets" role="group" aria-label={t("listenSpeedPresets")}>
              {SPEED_PRESETS.map((preset) => (
                <button
                  key={preset}
                  type="button"
                  className="bf-listen-preset"
                  aria-pressed={Math.abs(speed - preset) < SPEED_STEP / 2}
                  onClick={() => onSpeed(preset)}
                >
                  {speedText(preset)}
                </button>
              ))}
            </div>
            {containerTitle && (
              <div className="bf-listen-toggle">
                <label htmlFor={toggleId}>
                  {t("listenSpeedForContainer", { title: containerTitle })}
                </label>
                <Switch id={toggleId} checked={forContainer} onCheckedChange={onForContainer} />
              </div>
            )}
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}

// Skip the first or last seconds of every item of the container (CORE-3670).
function SkipMenu({
  container,
  side = "left",
  edge,
  skips,
  containerTitle,
  onSkip,
}: ListeningControlsProps & { edge: ContainerSkipEdge }) {
  const t = useT();
  const value = skips[edge];
  const label = t(edge === "first" ? "listenSkipFirst" : "listenSkipLast");
  const text = (seconds: number) =>
    seconds > 0 ? t("listenSkipSeconds", { seconds }) : t("listenSkipOff");
  // A stored offset the menu does not list still shows as chosen.
  const choices = (CONTAINER_SKIP_CHOICES as readonly number[]).includes(value)
    ? CONTAINER_SKIP_CHOICES
    : [...CONTAINER_SKIP_CHOICES, value].sort((a, b) => a - b);
  return (
    <Menu.Root>
      <Menu.Trigger
        className="bf-settings-row"
        data-active={value > 0 ? "" : undefined}
        aria-label={t("listenSkipButton", { label, value: text(value), title: containerTitle })}
      >
        <span aria-hidden="true" className="bf-settings-tile">
          <SkipForward />
        </span>
        <span aria-hidden="true" className="bf-settings-label">
          {label}
        </span>
        <span aria-hidden="true" className="bf-settings-value">
          {text(value)}
        </span>
        <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
      </Menu.Trigger>
      <Menu.Portal container={container}>
        <Menu.Positioner
          className="bf-menu-positioner bf-listen-positioner"
          side={side}
          align={side === "top" ? "end" : "center"}
          sideOffset={10}
          collisionPadding={12}
        >
          <Menu.Popup className="bf-menu bf-listen-menu">
            <Menu.RadioGroup
              value={String(value)}
              onValueChange={(next: string) => onSkip(edge, Number(next))}
              aria-label={label}
            >
              {choices.map((seconds) => (
                <Menu.RadioItem
                  key={seconds}
                  value={String(seconds)}
                  closeOnClick
                  className="bf-menu-option"
                >
                  {text(seconds)}
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}

// Saved positions with an optional note (CORE-3703): add one at the playhead,
// play from one, or delete it.
function BookmarksPopover({
  container,
  side = "left",
  bookmarks,
  onAddBookmark,
  onPlayBookmark,
  onDeleteBookmark,
}: ListeningControlsProps) {
  const t = useT();
  const noteId = useId();
  const [note, setNote] = useState("");
  const [full, setFull] = useState(false);
  const add = () => {
    const saved = onAddBookmark(note);
    setFull(!saved);
    if (saved) setNote("");
  };
  return (
    <Popover.Root>
      <Popover.Trigger
        className="bf-settings-row"
        aria-label={t("bookmarksButton", { count: bookmarks.length })}
      >
        <span aria-hidden="true" className="bf-settings-tile">
          <BookmarkIcon />
        </span>
        <span aria-hidden="true" className="bf-settings-label">
          {t("bookmarks")}
        </span>
        <span aria-hidden="true" className="bf-settings-value">
          {bookmarks.length > 0 ? bookmarks.length : ""}
        </span>
        <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
      </Popover.Trigger>
      <Popover.Portal container={container}>
        <Popover.Positioner
          className="bf-menu-positioner bf-listen-positioner"
          side={side}
          align={side === "top" ? "end" : "center"}
          sideOffset={10}
          collisionPadding={12}
        >
          <Popover.Popup className="bf-menu bf-listen-popup">
            <Popover.Title className="bf-listen-popup-title">{t("bookmarks")}</Popover.Title>
            <form
              className="bf-bookmark-add"
              onSubmit={(event) => {
                event.preventDefault();
                add();
              }}
            >
              <label htmlFor={noteId} className="bf-bookmark-label">
                {t("bookmarkNote")}
              </label>
              <Input
                id={noteId}
                className="bf-bookmark-note"
                value={note}
                maxLength={BOOKMARK_NOTE_MAX}
                onChange={(event) => setNote(event.target.value)}
              />
              <button type="submit" className="bf-listen-preset">
                {t("bookmarkAdd")}
              </button>
            </form>
            {full && (
              <p role="alert" className="bf-bookmark-full">
                {t("bookmarksFull")}
              </p>
            )}
            {bookmarks.length === 0 ? (
              <p className="bf-bookmark-empty">{t("bookmarksEmpty")}</p>
            ) : (
              <ul className="bf-bookmark-list">
                {bookmarks.map((bookmark) => {
                  const time = formatClockTime(bookmark.positionSeconds);
                  return (
                    <li key={`${bookmark.createdAtMS}:${bookmark.positionSeconds}`}>
                      <button
                        type="button"
                        className="bf-bookmark-play"
                        aria-label={t("bookmarkPlay", { time, note: bookmark.note })}
                        onClick={() => onPlayBookmark(bookmark)}
                      >
                        <span className="bf-bookmark-time">{time}</span>
                        <span className="bf-bookmark-text">{bookmark.note}</span>
                      </button>
                      <button
                        type="button"
                        className="bf-bookmark-delete"
                        aria-label={t("bookmarkDelete", { time })}
                        onClick={() => onDeleteBookmark(bookmark)}
                      >
                        <X aria-hidden="true" />
                      </button>
                    </li>
                  );
                })}
              </ul>
            )}
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}

export type SleepTimerMenuProps = Pick<
  ListeningControlsProps,
  "container" | "side" | "sleep" | "sleepRemaining" | "canSleepAtChapter" | "onSleep"
>;

/** The sleep timer row: the listening controls' last row, and the video sheet's own
 *  (CORE-3696), with the same choices, fade and stop. */
export function SleepTimerMenu({
  container,
  side = "left",
  sleep,
  sleepRemaining,
  canSleepAtChapter,
  onSleep,
}: SleepTimerMenuProps) {
  const t = useT();
  const value: SleepChoice = !sleep
    ? "off"
    : sleep.kind === "minutes"
      ? (String(sleep.minutes) as SleepChoice)
      : sleep.kind;
  const left = sleepRemaining === null ? "" : formatClockTime(Math.ceil(sleepRemaining));
  // An armed timer with no countdown yet (the item's length is unknown) names its target.
  const state =
    left ||
    (sleep?.kind === "item"
      ? t("listenSleepItem")
      : sleep?.kind === "chapter"
        ? t("listenSleepChapter")
        : t("listenSleepOff"));
  const item = (choice: SleepChoice, label: string) => (
    <Menu.RadioItem key={choice} value={choice} closeOnClick className="bf-menu-option">
      {label}
    </Menu.RadioItem>
  );
  return (
    <Menu.Root>
      <Menu.Trigger
        className="bf-settings-row"
        data-active={sleep ? "" : undefined}
        aria-label={left ? t("listenSleepLeft", { time: left }) : `${t("listenSleep")}: ${state}`}
      >
        <span aria-hidden="true" className="bf-settings-tile">
          <Moon />
        </span>
        <span aria-hidden="true" className="bf-settings-label">
          {t("listenSleep")}
        </span>
        <span aria-hidden="true" className="bf-settings-value">
          {state}
        </span>
        <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
      </Menu.Trigger>
      <Menu.Portal container={container}>
        <Menu.Positioner
          className="bf-menu-positioner bf-listen-positioner"
          side={side}
          align={side === "top" ? "end" : "center"}
          sideOffset={10}
          collisionPadding={12}
        >
          <Menu.Popup className="bf-menu bf-listen-menu">
            <Menu.RadioGroup
              value={value}
              onValueChange={(next: SleepChoice) => onSleep(next)}
              aria-label={t("listenSleep")}
            >
              {item("off", t("listenSleepOff"))}
              {SLEEP_MINUTES.map((minutes) =>
                item(String(minutes) as SleepChoice, t("listenSleepMinutes", { minutes })),
              )}
              {item("item", t("listenSleepItem"))}
              {(canSleepAtChapter || value === "chapter") &&
                item("chapter", t("listenSleepChapter"))}
            </Menu.RadioGroup>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}

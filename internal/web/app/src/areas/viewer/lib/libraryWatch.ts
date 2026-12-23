import type { SourceItem } from "@/lib/graphql/types";
import type { PlayQueueItem } from "./watchQueue";

// What a click on a video does in a Library, and whether its Folders view shows
// the watch layout (CORE-4977). Both are per-viewer conveniences, so they live
// in this browser only; a blocked or cleared store means the defaults.
const CLICK_KEY = "beamfall.libraryClick.";
const WATCH_KEY = "beamfall.libraryWatch.";

export type VideoClick = "details" | "play";

function readStored(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStored(key: string, value: string | null): void {
  try {
    if (value === null) window.localStorage.removeItem(key);
    else window.localStorage.setItem(key, value);
  } catch {
    // Remembering the choice is optional.
  }
}

/** The Library's chosen video click, or null while each display keeps its default. */
export function readVideoClick(libraryID: string): VideoClick | null {
  const stored = readStored(CLICK_KEY + libraryID);
  return stored === "details" || stored === "play" ? stored : null;
}

export function writeVideoClick(libraryID: string, click: VideoClick | null): void {
  writeStored(CLICK_KEY + libraryID, click);
}

export function readWatchLayout(libraryID: string): boolean {
  return readStored(WATCH_KEY + libraryID) === "true";
}

export function writeWatchLayout(libraryID: string, on: boolean): void {
  writeStored(WATCH_KEY + libraryID, on ? "true" : null);
}

export function isVideoItem(item: { kind?: string; mediaClass?: string }): boolean {
  return item.kind === "media" && item.mediaClass === "video";
}

/**
 * The card behaviour for a Library's item: a video follows the Library's choice
 * in every display, and everything else plays from the list as before.
 */
export function playsOnClick(
  item: SourceItem,
  click: VideoClick | null,
  listDisplay: boolean,
): boolean {
  return click && isVideoItem(item) ? click === "play" : listDisplay;
}

/**
 * The queue a card carries. With a click chosen, a video's holds only videos:
 * among images it would otherwise be a camera-roll clip that opens the image
 * viewer, whatever the choice says.
 */
export function clickQueue(
  item: SourceItem,
  click: VideoClick | null,
  queue: PlayQueueItem[],
  videos: PlayQueueItem[],
): PlayQueueItem[] {
  return click && isVideoItem(item) ? videos : queue;
}

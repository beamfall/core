// The Folders view's left pane (CORE-3853): its width and whether it shows the
// whole tree or only the open folder's subfolders. Both are per-browser
// conveniences, so they live in localStorage; storage may be unavailable
// (private window, blocked site data), so every access falls back silently.
export const FOLDER_PANE_WIDTH_PREF = "beamfall.folderPaneWidth";
export const FOLDER_PANE_MODE_PREF = "beamfall.folderPaneMode";
export const FOLDER_PANE_WIDTH_DEFAULT = 288;
export const FOLDER_PANE_WIDTH_MIN = 192;
export const FOLDER_PANE_WIDTH_MAX = 640;
/** One arrow-key press. */
export const FOLDER_PANE_WIDTH_STEP = 16;

export type FolderPaneMode = "tree" | "list";

/** Round to whole pixels and hold within the limits; anything non-finite is the default. */
export function clampFolderPaneWidth(width: number, max = FOLDER_PANE_WIDTH_MAX): number {
  const wanted = Number.isFinite(width) ? Math.round(width) : FOLDER_PANE_WIDTH_DEFAULT;
  return Math.min(max, Math.max(FOLDER_PANE_WIDTH_MIN, wanted));
}

/**
 * The widest the pane can be drawn in a split this wide: chrome.css caps it at
 * half. An unmeasured split (0) leaves the plain limit.
 */
export function folderPaneMaxWidth(splitWidth: number): number {
  if (splitWidth <= 0) return FOLDER_PANE_WIDTH_MAX;
  return clampFolderPaneWidth(Math.floor(splitWidth / 2));
}

/**
 * The width a separator key asks for (window splitter pattern): arrows step,
 * Home and End jump to the limits, Enter restores the default. Other keys
 * return null.
 */
export function folderPaneWidthForKey(
  key: string,
  width: number,
  max = FOLDER_PANE_WIDTH_MAX,
): number | null {
  switch (key) {
    case "ArrowLeft":
      return clampFolderPaneWidth(width - FOLDER_PANE_WIDTH_STEP, max);
    case "ArrowRight":
      return clampFolderPaneWidth(width + FOLDER_PANE_WIDTH_STEP, max);
    case "Home":
      return FOLDER_PANE_WIDTH_MIN;
    case "End":
      return max;
    case "Enter":
      return FOLDER_PANE_WIDTH_DEFAULT;
    default:
      return null;
  }
}

export function readFolderPaneWidth(): number {
  try {
    const stored = window.localStorage.getItem(FOLDER_PANE_WIDTH_PREF);
    if (stored != null && stored.trim() !== "") return clampFolderPaneWidth(Number(stored));
  } catch {
    // fall through to the default
  }
  return FOLDER_PANE_WIDTH_DEFAULT;
}

/** Store a width; the default clears the entry so a later default change reaches it. */
export function writeFolderPaneWidth(width: number) {
  const clamped = clampFolderPaneWidth(width);
  try {
    if (clamped === FOLDER_PANE_WIDTH_DEFAULT)
      window.localStorage.removeItem(FOLDER_PANE_WIDTH_PREF);
    else window.localStorage.setItem(FOLDER_PANE_WIDTH_PREF, String(clamped));
  } catch {
    // a convenience only
  }
}

export function readFolderPaneMode(): FolderPaneMode {
  try {
    return window.localStorage.getItem(FOLDER_PANE_MODE_PREF) === "list" ? "list" : "tree";
  } catch {
    return "tree";
  }
}

export function writeFolderPaneMode(mode: FolderPaneMode) {
  try {
    if (mode === "tree") window.localStorage.removeItem(FOLDER_PANE_MODE_PREF);
    else window.localStorage.setItem(FOLDER_PANE_MODE_PREF, mode);
  } catch {
    // a convenience only
  }
}

/** Scroll the pane by as little as shows the whole row; a row already in view leaves it alone. */
export function scrollRowIntoPane(pane: HTMLElement, row: Element) {
  const { top: rowTop, height } = row.getBoundingClientRect();
  const top = rowTop - pane.getBoundingClientRect().top;
  const below = top + height - pane.clientHeight;
  if (top < 0) pane.scrollTop += top;
  else if (below > 0) pane.scrollTop += below;
}

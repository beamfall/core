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
export function clampFolderPaneWidth(width: number): number {
  if (!Number.isFinite(width)) return FOLDER_PANE_WIDTH_DEFAULT;
  return Math.min(FOLDER_PANE_WIDTH_MAX, Math.max(FOLDER_PANE_WIDTH_MIN, Math.round(width)));
}

/**
 * The width a separator key asks for (window splitter pattern): arrows step,
 * Home and End jump to the limits, Enter restores the default. Other keys
 * return null.
 */
export function folderPaneWidthForKey(key: string, width: number): number | null {
  switch (key) {
    case "ArrowLeft":
      return clampFolderPaneWidth(width - FOLDER_PANE_WIDTH_STEP);
    case "ArrowRight":
      return clampFolderPaneWidth(width + FOLDER_PANE_WIDTH_STEP);
    case "Home":
      return FOLDER_PANE_WIDTH_MIN;
    case "End":
      return FOLDER_PANE_WIDTH_MAX;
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

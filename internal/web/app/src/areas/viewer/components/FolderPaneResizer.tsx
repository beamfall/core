import { type KeyboardEvent, type PointerEvent, useRef } from "react";
import { useT } from "@/lib/i18n";
import {
  clampFolderPaneWidth,
  FOLDER_PANE_WIDTH_DEFAULT,
  FOLDER_PANE_WIDTH_MAX,
  FOLDER_PANE_WIDTH_MIN,
  folderPaneWidthForKey,
} from "../lib/folderPane";

// The handle between the Folders view's left pane and the open folder
// (CORE-3853): a focusable window splitter, as the sidebar's (CORE-2734).
// Pointer drag follows the cursor, arrow keys step, Home and End jump to the
// limits, Enter or a double-click restores the default. The page owns the
// width; `onChange` reports each move and `onCommit` the settled width.
export function FolderPaneResizer({
  paneId,
  width,
  onChange,
  onCommit,
}: {
  paneId: string;
  width: number;
  onChange: (width: number) => void;
  onCommit: (width: number) => void;
}) {
  const t = useT();
  const drag = useRef<{ pointerId: number; startX: number; startWidth: number } | null>(null);
  const latest = useRef(width);
  latest.current = width;

  function set(next: number, commit: boolean) {
    const clamped = clampFolderPaneWidth(next);
    latest.current = clamped;
    onChange(clamped);
    if (commit) onCommit(clamped);
  }

  function onPointerDown(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || drag.current) return;
    event.preventDefault();
    event.currentTarget.focus({ preventScroll: true });
    drag.current = { pointerId: event.pointerId, startX: event.clientX, startWidth: width };
    try {
      event.currentTarget.setPointerCapture(event.pointerId);
    } catch {
      // A pointer the browser no longer tracks; the drag still follows its moves here.
    }
  }

  function onPointerMove(event: PointerEvent<HTMLDivElement>) {
    const current = drag.current;
    if (!current || current.pointerId !== event.pointerId) return;
    // The pane sits at the inline start, so a right-to-left page widens it leftwards.
    const rtl = getComputedStyle(event.currentTarget).direction === "rtl";
    const dx = (event.clientX - current.startX) * (rtl ? -1 : 1);
    set(current.startWidth + dx, false);
  }

  function endDrag(event: PointerEvent<HTMLDivElement>) {
    const current = drag.current;
    if (!current || current.pointerId !== event.pointerId) return;
    drag.current = null;
    onCommit(latest.current);
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const next = folderPaneWidthForKey(event.key, width);
    if (next == null) return;
    event.preventDefault();
    set(next, true);
  }

  return (
    <div
      role="separator"
      tabIndex={0}
      aria-orientation="vertical"
      aria-controls={paneId}
      aria-label={t("libraryFoldersResize")}
      aria-valuenow={width}
      aria-valuemin={FOLDER_PANE_WIDTH_MIN}
      aria-valuemax={FOLDER_PANE_WIDTH_MAX}
      className="bf-folder-resizer"
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={endDrag}
      onPointerCancel={endDrag}
      onLostPointerCapture={endDrag}
      onDoubleClick={() => set(FOLDER_PANE_WIDTH_DEFAULT, true)}
      onKeyDown={onKeyDown}
    />
  );
}

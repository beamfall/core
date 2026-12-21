import { type KeyboardEvent, type PointerEvent, useLayoutEffect, useRef, useState } from "react";
import { useT } from "@/lib/i18n";
import {
  clampFolderPaneWidth,
  FOLDER_PANE_WIDTH_DEFAULT,
  FOLDER_PANE_WIDTH_MAX,
  FOLDER_PANE_WIDTH_MIN,
  folderPaneMaxWidth,
  folderPaneWidthForKey,
} from "../lib/folderPane";

const MIRRORED_KEYS: Record<string, string> = { ArrowLeft: "ArrowRight", ArrowRight: "ArrowLeft" };

// The pane sits at the inline start, so a right-to-left page widens it leftwards.
function isRtl(element: Element) {
  return getComputedStyle(element).direction === "rtl";
}

// The handle between the Folders view's left pane and the open folder
// (CORE-3853): a focusable window splitter, as the sidebar's (CORE-2734).
// Pointer drag follows the cursor, arrow keys step, Home and End jump to the
// limits, Enter or a double-click restores the default. The page owns the
// width; `onChange` reports each move and `onCommit` the settled width. A saved
// width can exceed what this window draws (half the split), so every move starts
// from the drawn width, and the saved one stays until the viewer resizes.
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
  const handleRef = useRef<HTMLDivElement>(null);
  const [max, setMax] = useState(FOLDER_PANE_WIDTH_MAX);
  const drawn = Math.min(width, max);

  useLayoutEffect(() => {
    const split = handleRef.current?.parentElement;
    if (!split) return;
    const measure = () => setMax(folderPaneMaxWidth(split.clientWidth));
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(split);
    return () => observer.disconnect();
  }, []);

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
    drag.current = { pointerId: event.pointerId, startX: event.clientX, startWidth: drawn };
    try {
      event.currentTarget.setPointerCapture(event.pointerId);
    } catch {
      // A pointer the browser no longer tracks; the drag still follows its moves here.
    }
  }

  function onPointerMove(event: PointerEvent<HTMLDivElement>) {
    const current = drag.current;
    if (!current || current.pointerId !== event.pointerId) return;
    const dx = (event.clientX - current.startX) * (isRtl(event.currentTarget) ? -1 : 1);
    const next = clampFolderPaneWidth(current.startWidth + dx, max);
    if (next !== drawn) set(next, false);
  }

  function endDrag(event: PointerEvent<HTMLDivElement>) {
    const current = drag.current;
    if (!current || current.pointerId !== event.pointerId) return;
    drag.current = null;
    onCommit(latest.current);
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const key = (isRtl(event.currentTarget) && MIRRORED_KEYS[event.key]) || event.key;
    const next = folderPaneWidthForKey(key, drawn, max);
    if (next == null) return;
    event.preventDefault();
    // A step past the limit moves nothing, so it keeps the saved width too.
    if (next !== drawn || event.key === "Enter") set(next, true);
  }

  return (
    <div
      ref={handleRef}
      role="separator"
      tabIndex={0}
      aria-orientation="vertical"
      aria-controls={paneId}
      aria-label={t("libraryFoldersResize")}
      aria-valuenow={drawn}
      aria-valuemin={FOLDER_PANE_WIDTH_MIN}
      aria-valuemax={max}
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

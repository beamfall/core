import { GripVertical } from "lucide-react";
import { useRef } from "react";
import { useT } from "@/lib/i18n";

const storageKey = "beamfall.discover.previewWidth";
export function previewRatio() {
  try {
    const saved = Number(localStorage.getItem(storageKey));
    if (saved > 0 && saved < 1) return saved;
  } catch {
    /* Optional layout preference. */
  }
  return 0.38;
}

export function PreviewDivider({
  width,
  pane,
  resize,
  controls,
}: {
  width: number;
  pane: number;
  resize: (ratio: number) => void;
  controls: string;
}) {
  const t = useT();
  const start = useRef<{ x: number; pane: number } | null>(null);
  const max = width - 340;
  function change(size: number) {
    const ratio = Math.min(max, Math.max(300, size)) / width;
    resize(ratio);
    return ratio;
  }
  function save(ratio: number) {
    try {
      localStorage.setItem(storageKey, String(ratio));
    } catch {
      /* Resizing still works. */
    }
  }
  return (
    <div
      role="separator"
      tabIndex={0}
      aria-orientation="vertical"
      aria-label={t("discoverResize")}
      title={t("discoverResize")}
      aria-controls={controls}
      aria-valuemin={300}
      aria-valuemax={max}
      aria-valuenow={pane}
      className="group sticky top-20 flex h-[min(50dvh,26rem)] w-6 touch-none cursor-col-resize select-none items-center justify-center text-[var(--text-muted)] hover:text-[var(--accent-text)] focus-visible:text-[var(--accent-text)]"
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        event.currentTarget.setPointerCapture(event.pointerId);
        start.current = { x: event.clientX, pane };
      }}
      onPointerMove={(event) => {
        if (start.current && event.currentTarget.hasPointerCapture(event.pointerId))
          change(start.current.pane + start.current.x - event.clientX);
      }}
      onPointerUp={(event) => {
        if (start.current) save(change(start.current.pane + start.current.x - event.clientX));
        start.current = null;
      }}
      onLostPointerCapture={() => {
        start.current = null;
      }}
      onDoubleClick={() => save(change(width * 0.38))}
      onKeyDown={(event) => {
        const step = event.shiftKey ? 48 : 16;
        const size =
          event.key === "ArrowLeft"
            ? pane + step
            : event.key === "ArrowRight"
              ? pane - step
              : event.key === "Home"
                ? max
                : event.key === "End"
                  ? 300
                  : event.key === "Enter"
                    ? width * 0.38
                    : null;
        if (size === null) return;
        event.preventDefault();
        event.stopPropagation();
        save(change(size));
      }}
    >
      <span className="absolute h-full w-px bg-[var(--border-hairline)] group-hover:bg-current group-focus-visible:bg-current" />
      <GripVertical aria-hidden className="relative size-5 rounded bg-[var(--bg-raised)] py-0.5" />
    </div>
  );
}

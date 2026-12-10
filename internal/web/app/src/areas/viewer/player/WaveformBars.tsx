import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { usePrefersReducedMotion } from "./trackChangeMotion";

/** Horizontal pixels per bar (bar plus gap) at the measured track width. */
const BAR_PITCH_PX = 3;
/** Bar count used before the track has been measured (and in tests). */
const DEFAULT_BARS = 160;
/** Silence still draws a hairline, so the bar never reads as empty. */
const MIN_BAR = 0.06;
/** How long one bar takes to reach its new height on a peaks change (CORE-4041). */
const MORPH_BAR_MS = 320;
/** How much later the rightmost bar starts than the leftmost. */
const MORPH_STAGGER_MS = 230;
/** A whole morph, first bar to last; the played fill eases over the same span. */
export const MORPH_MS = MORPH_BAR_MS + MORPH_STAGGER_MS;

/**
 * Folds the envelope into `count` bars, keeping each bucket's peak so short
 * transients stay visible at any width.
 */
export function foldPeaks(points: readonly number[], count: number): number[] {
  if (count <= 0) return [];
  if (points.length === 0) return new Array<number>(count).fill(MIN_BAR);
  const bars: number[] = [];
  for (let i = 0; i < count; i++) {
    const start = Math.floor((i * points.length) / count);
    const end = Math.max(start + 1, Math.floor(((i + 1) * points.length) / count));
    let peak = 0;
    for (let j = start; j < end && j < points.length; j++) peak = Math.max(peak, points[j]);
    bars.push(Math.max(MIN_BAR, Math.min(1, peak)));
  }
  return bars;
}

function easeInOut(t: number): number {
  return t < 0.5 ? 4 * t * t * t : 1 - (-2 * t + 2) ** 3 / 2;
}

/**
 * Heights `elapsed` ms into a morph from `from` to `to` (same length), each bar
 * starting a little after the one to its left. Both ends are at least MIN_BAR,
 * so no frame draws below the hairline. Returns whether the morph is over.
 */
export function morphFrame(
  from: readonly number[],
  to: readonly number[],
  elapsed: number,
  out: number[],
): boolean {
  const last = Math.max(1, to.length - 1);
  for (let i = 0; i < to.length; i++) {
    const t = Math.min(1, Math.max(0, (elapsed - (i / last) * MORPH_STAGGER_MS) / MORPH_BAR_MS));
    out[i] = from[i] + (to[i] - from[i]) * easeInOut(t);
  }
  return elapsed >= MORPH_MS;
}

function barsPath(bars: readonly number[]): string {
  // One path in a viewBox of `bars.length` x 1: each bar is centred in its
  // unit column, 60% wide, mirrored around the middle line.
  let d = "";
  for (let i = 0; i < bars.length; i++) {
    const h = bars[i];
    d += `M${(i + 0.2).toFixed(2)} ${((1 - h) / 2).toFixed(3)}h0.6v${h.toFixed(3)}h-0.6z`;
  }
  return d;
}

/**
 * The music seek bar's waveform (CORE-2401): unplayed peaks underneath and the
 * played peaks on top, clipped at the playhead so progress needs no redraw.
 * Purely visual; the slider around it carries the role, value and keyboard.
 * With `points` null it draws a flat placeholder of the same shape.
 *
 * A peaks change (a new track, or its peaks arriving) morphs the bars from the
 * heights on screen (CORE-4041). One rAF loop writes both paths directly, so
 * the morph costs no React render per frame; a width change or reduced motion
 * swaps at once.
 */
export function WaveformBars({
  points,
  progressPercent,
}: {
  points: readonly number[] | null;
  progressPercent: number;
}) {
  const ref = useRef<HTMLSpanElement>(null);
  const unplayedRef = useRef<SVGPathElement>(null);
  const playedRef = useRef<SVGPathElement>(null);
  const shown = useRef<number[]>([]);
  const frame = useRef(0);
  const [width, setWidth] = useState(0);
  const reducedMotion = usePrefersReducedMotion();

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver((entries) => {
      const next = Math.round(entries[0]?.contentRect.width ?? 0);
      setWidth((w) => (w === next ? w : next));
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  const count = width > 0 ? Math.max(24, Math.floor(width / BAR_PITCH_PX)) : DEFAULT_BARS;
  const target = useMemo(() => foldPeaks(points ?? [], count), [points, count]);
  const played = Math.max(0, Math.min(100, progressPercent));

  useLayoutEffect(() => {
    const draw = (bars: readonly number[]) => {
      const d = barsPath(bars);
      unplayedRef.current?.setAttribute("d", d);
      playedRef.current?.setAttribute("d", d);
    };
    cancelAnimationFrame(frame.current);
    const from = shown.current;
    const root = ref.current;
    if (
      from.length !== target.length ||
      reducedMotion ||
      typeof requestAnimationFrame === "undefined"
    ) {
      shown.current = target.slice();
      root?.classList.remove("is-morphing");
      draw(target);
      return;
    }
    const start = from.slice();
    const out = from;
    let began = -1;
    root?.classList.add("is-morphing");
    const step = (now: number) => {
      if (began < 0) began = now;
      const done = morphFrame(start, target, now - began, out);
      draw(out);
      if (done) root?.classList.remove("is-morphing");
      else frame.current = requestAnimationFrame(step);
    };
    frame.current = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame.current);
  }, [target, reducedMotion]);

  return (
    <span
      ref={ref}
      aria-hidden="true"
      className={`bf-waveform${points ? "" : " is-placeholder"}`}
      data-testid="scrubber-waveform"
    >
      <svg
        className="bf-waveform-layer is-unplayed"
        viewBox={`0 0 ${count} 1`}
        preserveAspectRatio="none"
      >
        <path ref={unplayedRef} />
      </svg>
      <svg
        className="bf-waveform-layer is-played"
        viewBox={`0 0 ${count} 1`}
        preserveAspectRatio="none"
        style={{ clipPath: `inset(0 ${(100 - played).toFixed(3)}% 0 0)` }}
      >
        <path ref={playedRef} />
      </svg>
    </span>
  );
}

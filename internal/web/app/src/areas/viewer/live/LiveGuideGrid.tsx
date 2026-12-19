// The live guide (ADR-0244 D5, CORE-3778): Live Sources down the side, a
// scrollable time window across the top, and each Schedule Slot placed by its
// airing. Arrow keys walk the grid with one roving tab stop; Enter opens a
// slot's details, and a slot airing now tunes its source.
import { ChevronLeft, ChevronRight, Lock, X } from "lucide-react";
import {
  type CSSProperties,
  type KeyboardEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import {
  fetchLiveSchedule,
  LIVE_SCHEDULE_MAX_LIMIT,
  type LiveSchedule,
  type LiveSource,
  type ScheduleSlot,
} from "@/lib/graphql/live";
import { useT } from "@/lib/i18n";
import { LiveSourceMark, slotTitle, useSlotTime } from "./LiveParts";
import {
  GUIDE_SPAN_MS,
  type GuideCell,
  type GuideMove,
  guidePaging,
  guideTicks,
  guideWindowStart,
  isAiring,
  livePlayerPath,
  moveGuideFocus,
  nearestSlot,
  placeSlot,
  placeTime,
  slotEnd,
  slotStart,
  slotsBySource,
} from "./liveGuide";

const KEY_MOVES: Record<string, GuideMove> = {
  ArrowLeft: "left",
  ArrowRight: "right",
  ArrowUp: "up",
  ArrowDown: "down",
  Home: "home",
  End: "end",
};

interface GuideWindow {
  schedule: LiveSchedule | null;
  loading: boolean;
  error: boolean;
  reload: () => void;
}

/** One bounded schedule read per window; the last window stays up while the next loads. */
function useGuideWindow(libraryID: string, from: number, to: number): GuideWindow {
  const [schedule, setSchedule] = useState<LiveSchedule | null>(null);
  const [settled, setSettled] = useState<string | null>(null);
  const [error, setError] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const key = `${libraryID}|${from}|${to}|${attempt}`;

  useEffect(() => {
    const controller = new AbortController();
    fetchLiveSchedule(
      { libraryID, from: new Date(from), to: new Date(to), limit: LIVE_SCHEDULE_MAX_LIMIT },
      controller.signal,
    ).then(
      (next) => {
        setSchedule(next);
        setError(false);
        setSettled(key);
      },
      () => {
        if (controller.signal.aborted) return;
        setError(true);
        setSettled(key);
      },
    );
    return () => controller.abort();
  }, [libraryID, from, to, key]);

  const reload = useCallback(() => setAttempt((count) => count + 1), []);
  return { schedule, loading: settled !== key, error, reload };
}

export function LiveGuideGrid({
  libraryID,
  sources,
  now,
}: {
  libraryID: string;
  sources: LiveSource[];
  now: number;
}) {
  const t = useT();
  const time = useSlotTime();
  const [steps, setSteps] = useState(0);
  const from = guideWindowStart(now, steps);
  const to = from + GUIDE_SPAN_MS;
  const { schedule, loading, error, reload } = useGuideWindow(libraryID, from, to);
  const rows = useMemo(() => slotsBySource(schedule?.slots ?? [], from, to), [schedule, from, to]);
  const order = useMemo(() => sources.map((source) => source.id), [sources]);
  const byID = useMemo(() => new Map(sources.map((source) => [source.id, source])), [sources]);
  const [focus, setFocus] = useState<GuideCell | null>(null);
  const [selected, setSelected] = useState<ScheduleSlot | null>(null);
  const gridRef = useRef<HTMLDivElement>(null);
  const focusPending = useRef(false);
  const paging = guidePaging(now, steps);
  const nowAt = placeTime(now, from, to);

  // The one tab stop: the focused cell while it still exists, else the
  // first row's slot airing at the window's now (or nearest to it).
  const active = useMemo<GuideCell | null>(() => {
    if (focus && rows.get(focus.sourceID)?.[focus.index]) return focus;
    const anchor = nowAt === null ? from : now;
    for (const sourceID of order) {
      const row = rows.get(sourceID);
      if (row?.length) return { sourceID, index: nearestSlot(row, anchor) };
    }
    return null;
  }, [focus, rows, order, nowAt, from, now]);

  useEffect(() => {
    if (!focusPending.current || !focus) return;
    focusPending.current = false;
    const cells = gridRef.current?.querySelectorAll<HTMLElement>("[data-guide-cell]") ?? [];
    for (const cell of cells) {
      if (cell.dataset.source === focus.sourceID && cell.dataset.index === String(focus.index)) {
        cell.focus();
        return;
      }
    }
  }, [focus]);

  function page(delta: number) {
    setSteps((current) => (delta === 0 ? 0 : current + delta));
    setFocus(null);
  }

  function onCellKeyDown(event: KeyboardEvent<HTMLButtonElement>, cell: GuideCell) {
    if (event.key === "Escape" && selected) {
      event.preventDefault();
      setSelected(null);
      return;
    }
    const move = KEY_MOVES[event.key];
    if (!move) return;
    event.preventDefault();
    const next = moveGuideFocus(order, rows, cell, move);
    if (!next) return;
    focusPending.current = true;
    setFocus(next);
  }

  const range = (slot: ScheduleSlot) =>
    t("liveTvTimeRange", { start: time(slotStart(slot)), end: time(slotEnd(slot)) });

  return (
    <section aria-label={t("liveTvGuideGrid")} className="bf-live-guide-wrap">
      <div className="bf-live-guide-bar">
        <Button variant="ghost" size="sm" disabled={!paging.earlier} onClick={() => page(-1)}>
          <ChevronLeft aria-hidden />
          {t("liveTvEarlier")}
        </Button>
        <Button variant="outline" size="sm" disabled={steps === 0} onClick={() => page(0)}>
          {t("liveTvJumpNow")}
        </Button>
        <Button variant="ghost" size="sm" disabled={!paging.later} onClick={() => page(1)}>
          {t("liveTvLater")}
          <ChevronRight aria-hidden />
        </Button>
        <span className="text-[var(--text-secondary)] bf-live-guide-span" aria-live="polite">
          {t("liveTvTimeRange", { start: time(from), end: time(to) })}
        </span>
      </div>
      {error && !schedule ? (
        <div className="bf-live-message">
          <p className="text-primary">{t("liveTvGuideError")}</p>
          <Button variant="outline" size="sm" onClick={reload}>
            {t("liveTvRetry")}
          </Button>
        </div>
      ) : (
        <div className="bf-live-guide-scroll">
          <div
            ref={gridRef}
            className={nowAt === null ? "bf-live-guide" : "bf-live-guide has-now"}
            aria-busy={loading}
            style={nowAt === null ? undefined : ({ "--live-now": nowAt } as CSSProperties)}
          >
            <div className="bf-live-guide-head" aria-hidden>
              <span className="bf-live-guide-corner" />
              <div className="bf-live-guide-ticks">
                {guideTicks(from, to).map((tick) => (
                  <span key={tick} style={{ left: `${(placeTime(tick, from, to) ?? 0) * 100}%` }}>
                    {time(tick)}
                  </span>
                ))}
              </div>
            </div>
            {sources.map((source) => (
              <div
                key={source.id}
                role="group"
                aria-label={source.title}
                className="bf-live-guide-row"
              >
                {source.locked ? (
                  <span className="bf-live-guide-channel is-locked">
                    <LiveSourceMark source={source} />
                    <span className="bf-live-guide-channel-name">{source.title}</span>
                    <Lock aria-label={t("liveTvLocked")} />
                  </span>
                ) : (
                  <Link
                    className="bf-live-guide-channel"
                    to={livePlayerPath(libraryID, source.id)}
                    aria-label={t("liveTvWatchChannel", { channel: source.title })}
                  >
                    <LiveSourceMark source={source} />
                    <span className="bf-live-guide-channel-name">{source.title}</span>
                  </Link>
                )}
                <div className="bf-live-guide-track">
                  {(rows.get(source.id) ?? []).map((slot, index) => {
                    const place = placeSlot(slot, from, to);
                    if (!place) return null;
                    const cell = { sourceID: source.id, index };
                    const tabStop = active?.sourceID === source.id && active.index === index;
                    const label = slot.withheld
                      ? t("liveTvWithheldSlot", { time: range(slot) })
                      : `${slot.title || t("liveTvNoGuide")}, ${range(slot)}`;
                    return (
                      <button
                        key={`${slot.start}|${index}`}
                        type="button"
                        data-guide-cell=""
                        data-source={source.id}
                        data-index={index}
                        tabIndex={tabStop ? 0 : -1}
                        aria-label={label}
                        aria-current={isAiring(slot, now) ? "time" : undefined}
                        className={
                          "bf-live-slot" +
                          (isAiring(slot, now) ? " is-airing" : "") +
                          (slotEnd(slot) <= now ? " is-past" : "") +
                          (slot.withheld ? " is-withheld" : "")
                        }
                        style={{ left: `${place.left * 100}%`, width: `${place.width * 100}%` }}
                        onClick={() => {
                          setFocus(cell);
                          setSelected(slot);
                        }}
                        onKeyDown={(event) => onCellKeyDown(event, cell)}
                      >
                        <span className="bf-live-slot-title">
                          {slotTitle(slot, t("liveTvWithheld"))}
                        </span>
                        <span className="bf-live-slot-time">{time(slotStart(slot))}</span>
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
      {schedule?.truncated && (
        <p className="text-[var(--text-secondary)] bf-live-note">{t("liveTvGuideTruncated")}</p>
      )}
      {selected && (
        <LiveSlotDetail
          libraryID={libraryID}
          slot={selected}
          source={byID.get(selected.liveSourceID)}
          now={now}
          range={range(selected)}
          onClose={() => setSelected(null)}
        />
      )}
    </section>
  );
}

function LiveSlotDetail({
  libraryID,
  slot,
  source,
  now,
  range,
  onClose,
}: {
  libraryID: string;
  slot: ScheduleSlot;
  source: LiveSource | undefined;
  now: number;
  range: string;
  onClose: () => void;
}) {
  const t = useT();
  const time = useSlotTime();
  const navigate = useNavigate();
  const airing = isAiring(slot, now);
  const upcoming = slotStart(slot) > now;
  const art = !slot.withheld && slot.artworkURL;
  return (
    <section aria-label={t("liveTvSlotDetail")} className="bf-live-detail">
      {art && <img className="bf-live-detail-art" src={art} alt="" />}
      <div className="bf-live-detail-text">
        <h2 className="text-primary bf-live-detail-title">
          {slotTitle(slot, t("liveTvWithheld"))}
        </h2>
        {!slot.withheld && slot.subtitle && <p className="text-secondary">{slot.subtitle}</p>}
        <p className="text-[var(--text-secondary)] bf-live-detail-meta">
          {[source?.title, range, slot.rating].filter(Boolean).join(" · ")}
        </p>
        {!slot.withheld && slot.summary && <p className="text-secondary">{slot.summary}</p>}
        <div className="bf-live-detail-actions">
          {source?.locked ? (
            <span className="bf-live-locked text-[var(--text-secondary)]">
              <Lock aria-hidden />
              {t("liveTvLocked")}
            </span>
          ) : airing && source ? (
            <Button onClick={() => navigate(livePlayerPath(libraryID, source.id))}>
              {t("liveTvWatchLive")}
            </Button>
          ) : upcoming ? (
            <span className="text-[var(--text-secondary)]">
              {t("liveTvStartsAt", { time: time(slotStart(slot)) })}
            </span>
          ) : null}
        </div>
      </div>
      <Button
        variant="ghost"
        size="icon-sm"
        className="bf-live-detail-close"
        aria-label={t("liveTvCloseDetail")}
        onClick={onClose}
      >
        <X aria-hidden />
      </Button>
    </section>
  );
}

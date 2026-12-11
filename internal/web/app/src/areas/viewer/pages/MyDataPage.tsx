import {
  AlertCircle,
  CheckCircle2,
  ChevronLeft,
  ChevronRight,
  Download,
  Filter,
  RefreshCw,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import type { ReactNode } from "react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { CollapsibleCard, IconHeading } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  deleteMyEngagement,
  fetchMyDataSummary,
  fetchMyEngagement,
  fetchMyEngagementLog,
  fetchMyPlayHistory,
  fetchMyPlayStats,
  fetchMySessions,
} from "@/lib/graphql";
import type {
  MyDataSummary,
  MyEngagementEvent,
  MyEngagementLogVars,
  MySessionInfo,
  MySessionsInfo,
  MyStreamTokenInfo,
  PlayInfo,
  PlayStatsInfo,
} from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { playMethodLabel, watched } from "@/lib/playReporting";
import { useSession } from "@/lib/session";
import { RevealPinDialog, revealErrorKey } from "../components/RevealControls";
import { ViewerActions } from "../components/ViewerActions";
import { mediaPath } from "../lib/mediaAddress";

// The event-log page size (matches the server default; the server clamps).
const MY_DATA_LOG_PAGE_SIZE = 25;
// SelectItem cannot hold an empty value, so the "all libraries" option uses a
// sentinel that maps back to an absent libraryID filter.
const ALL_LIBRARIES = "__all__";

// My Data / Privacy panel (/mydata), ported from the vanilla openMyData /
// refreshMySessions / mydataExport / mydataDeleteAll (app.js). A Viewer-resident
// panel over the caller's OWN profile data (ADR-0036): export as download-only
// JSON (never forwarded), a read-only view of active Sessions + outstanding
// Stream Tokens (byte-blind — the server sends only target KIND + expiry, never
// a token value), and a hard-DELETE of the caller's engagement. Never manager-
// gated and never surfaced in the operator Console.
export function MyDataPage() {
  const t = useT();
  const { manifest } = useSession();
  // Library ids are internal; the page names each Library by its title
  // (CORE-2319). A Library removed since the activity reads as "Removed library".
  const libraryNames = useMemo(
    () => new Map((manifest?.libraries ?? []).map((library) => [library.id, library.title])),
    [manifest],
  );
  const libraryName = useCallback(
    (id: string) => libraryNames.get(id) || t("myDataUnknownLibrary"),
    [libraryNames, t],
  );
  const [info, setInfo] = useState<MySessionsInfo | null>(null);
  const [sessionsError, setSessionsError] = useState<string | null>(null);
  const [exportMsg, setExportMsg] = useState<string | null>(null);
  const [exportError, setExportError] = useState<string | null>(null);
  const [deleteMsg, setDeleteMsg] = useState<string | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [pinDialogOpen, setPinDialogOpen] = useState(false);
  // Which action the Reveal PIN dialog confirms. The PIN itself is never held in state.
  const [pinDialogFor, setPinDialogFor] = useState<"delete" | "export">("delete");
  const [pinDialogBusy, setPinDialogBusy] = useState(false);
  const [pinDialogError, setPinDialogError] = useState<string | null>(null);

  // Summary (ADR-0036 §2.2 layer 1): computed-on-read aggregate over the
  // caller's own reveal-filtered data. Refreshed alongside the delete so the
  // counts drop to zero after a delete-all.
  const [summary, setSummary] = useState<MyDataSummary | null>(null);
  const [summaryError, setSummaryError] = useState<string | null>(null);

  // Event log (ADR-0036 §2.2 layer 2): paginated, Library + date-range
  // filterable. `applied` holds the filters the current page reflects; the
  // draft inputs become `applied` only on Apply.
  const [logPage, setLogPage] = useState<{
    events: MyEngagementEvent[];
    total: number;
  } | null>(null);
  const [logError, setLogError] = useState<string | null>(null);
  const [draftLibrary, setDraftLibrary] = useState<string>(ALL_LIBRARIES);
  const [draftFrom, setDraftFrom] = useState<string>("");
  const [draftTo, setDraftTo] = useState<string>("");
  const [applied, setApplied] = useState<MyEngagementLogVars>({});
  const [offset, setOffset] = useState(0);
  // Bumped after a deletion so the watch card refetches its plays.
  const [playsVersion, setPlaysVersion] = useState(0);

  const refresh = useCallback(async () => {
    setSessionsError(null);
    try {
      setInfo(await fetchMySessions());
    } catch {
      setSessionsError(t("myDataSessionsError"));
    }
  }, [t]);

  const refreshSummary = useCallback(async () => {
    setSummaryError(null);
    try {
      setSummary(await fetchMyDataSummary());
    } catch {
      setSummaryError(t("myDataSummaryError"));
    }
  }, [t]);

  const refreshLog = useCallback(async () => {
    setLogError(null);
    try {
      setLogPage(
        await fetchMyEngagementLog({
          ...applied,
          limit: MY_DATA_LOG_PAGE_SIZE,
          offset,
        }),
      );
    } catch {
      setLogError(t("myDataLogError"));
    }
  }, [applied, offset, t]);

  useEffect(() => {
    void refresh();
    void refreshSummary();
  }, [refresh, refreshSummary]);

  useEffect(() => {
    void refreshLog();
  }, [refreshLog]);

  function onApplyFilters() {
    const vars: MyEngagementLogVars = {};
    if (draftLibrary !== ALL_LIBRARIES) vars.libraryID = draftLibrary;
    // <input type="date"> yields local YYYY-MM-DD; widen to RFC3339 instants in
    // the viewer's local timezone (start-of-day for `from`, end-of-day for `to`)
    // so a single-day range covers the full local day.
    const fromBound = draftFrom ? localDateBound(draftFrom, "start") : undefined;
    const toBound = draftTo ? localDateBound(draftTo, "end") : undefined;
    if (fromBound) vars.from = fromBound;
    if (toBound) vars.to = toBound;
    setApplied(vars);
    setOffset(0);
  }

  function onClearFilters() {
    setDraftLibrary(ALL_LIBRARIES);
    setDraftFrom("");
    setDraftTo("");
    setApplied({});
    setOffset(0);
  }

  async function onExport() {
    setExportError(null);
    setExportMsg(null);
    try {
      const payload = await fetchMyEngagement();
      downloadJSON(payload, "beamfall-my-data.json");
      setExportMsg(t("myDataExportDone"));
    } catch (err) {
      // ADR-0117: the server refuses an export without the Reveal PIN.
      if (err instanceof Error && err.message.toLowerCase().includes("reveal pin required")) {
        setPinDialogError(null);
        setPinDialogFor("export");
        setPinDialogOpen(true);
        return;
      }
      setExportError(t("myDataExportError"));
    }
  }

  async function onConfirmExportWithPin(pin: string) {
    setPinDialogError(null);
    setPinDialogBusy(true);
    try {
      const payload = await fetchMyEngagement(pin);
      setPinDialogOpen(false);
      downloadJSON(payload, "beamfall-my-data.json");
      setExportMsg(t("myDataExportDone"));
    } catch (err) {
      const message = err instanceof Error ? err.message.toLowerCase() : "";
      if (message.includes("pin") || message.includes("throttled")) {
        setPinDialogError(t(revealErrorKey(err)));
      } else {
        setPinDialogOpen(false);
        setExportError(t("myDataExportError"));
      }
    } finally {
      setPinDialogBusy(false);
    }
  }

  async function finishDeleteSuccess() {
    setDeleteMsg(t("myDataDeleteDone"));
    setPlaysVersion((v) => v + 1);
    await Promise.all([refresh(), refreshSummary(), refreshLog()]);
  }

  async function onDeleteAll() {
    setDeleteError(null);
    setDeleteMsg(null);
    // Hard DELETE of the user's own data — confirm first. This is the user's own
    // engagement (not library content), so one confirmation suffices.
    if (typeof confirm === "function" && !confirm(t("myDataDeleteConfirm"))) {
      return;
    }
    try {
      await deleteMyEngagement("all");
      await finishDeleteSuccess();
    } catch (err) {
      const needsPin =
        err instanceof Error && err.message.toLowerCase().includes("reveal pin required");
      if (needsPin) {
        setPinDialogError(null);
        setPinDialogFor("delete");
        setPinDialogOpen(true);
        return;
      }
      setDeleteError(t("myDataDeleteError"));
    }
  }

  async function onConfirmDeleteWithPin(pin: string) {
    setPinDialogError(null);
    setPinDialogBusy(true);
    try {
      await deleteMyEngagement("all", pin);
      setPinDialogOpen(false);
      await finishDeleteSuccess();
    } catch (err) {
      const message = err instanceof Error ? err.message.toLowerCase() : "";
      if (message.includes("pin") || message.includes("throttled")) {
        setPinDialogError(t(revealErrorKey(err)));
      } else {
        setPinDialogOpen(false);
        setDeleteError(t("myDataDeleteError"));
      }
    } finally {
      setPinDialogBusy(false);
    }
  }

  const sessions = info?.sessions || [];
  const tokens = info?.streamTokens || [];

  return (
    <AppShell actions={<ViewerActions />}>
      <div className="mydata mx-auto flex max-w-3xl flex-col gap-4">
        <IconHeading icon={ShieldCheck} title={t("myDataTitle")} lead={t("myDataLead")} />

        <SummarySection summary={summary} error={summaryError} libraryName={libraryName} />

        <PlaysSection version={playsVersion} />

        <LogSection
          page={logPage}
          error={logError}
          libraries={summary?.libraryBreakdown.map((b) => b.libraryID) ?? []}
          libraryName={libraryName}
          draftLibrary={draftLibrary}
          draftFrom={draftFrom}
          draftTo={draftTo}
          offset={offset}
          pageSize={MY_DATA_LOG_PAGE_SIZE}
          onLibraryChange={setDraftLibrary}
          onFromChange={setDraftFrom}
          onToChange={setDraftTo}
          onApply={onApplyFilters}
          onClear={onClearFilters}
          onPrev={() => setOffset((o) => Math.max(0, o - MY_DATA_LOG_PAGE_SIZE))}
          onNext={() => setOffset((o) => o + MY_DATA_LOG_PAGE_SIZE)}
        />

        {/* Open: a session this viewer does not recognise is the thing to spot. */}
        <CollapsibleCard
          title={t("myDataSessionsHeading")}
          defaultOpen
          actions={
            <Button variant="outline" size="sm" onClick={refresh}>
              <RefreshCw className="size-3.5" aria-hidden />
              {t("refresh")}
            </Button>
          }
        >
          {sessionsError && <Notice tone="error">{sessionsError}</Notice>}
          {sessions.length === 0 ? (
            <p className="mydata-muted">{t("myDataSessionsEmpty")}</p>
          ) : (
            <ul className="mydata-list">
              {sessions.map((s) => (
                <SessionRow key={s.id} session={s} />
              ))}
            </ul>
          )}
          <div className="mydata-subsection">
            <h3 className="mydata-subheading">{t("myDataTokensHeading")}</h3>
            {tokens.length === 0 ? (
              <p className="mydata-muted">{t("myDataTokensEmpty")}</p>
            ) : (
              <ul className="mydata-list">
                {groupStreamTokens(tokens).map((group) => (
                  <TokenGroupRow key={group.label} group={group} />
                ))}
              </ul>
            )}
          </div>
        </CollapsibleCard>

        <CollapsibleCard title={t("myDataExportHeading")} lead={t("myDataExportLead")}>
          <div className="flex flex-col gap-3">
            <div>
              <Button onClick={onExport}>
                <Download className="size-4" aria-hidden />
                {t("myDataExport")}
              </Button>
            </div>
            {exportMsg && <Notice tone="ok">{exportMsg}</Notice>}
            {exportError && <Notice tone="error">{exportError}</Notice>}
          </div>
        </CollapsibleCard>

        <CollapsibleCard title={t("myDataDeleteHeading")} lead={t("myDataDeleteLead")}>
          <div className="flex flex-col gap-3">
            <div>
              <Button variant="danger" onClick={onDeleteAll}>
                <Trash2 className="size-4" aria-hidden />
                {t("myDataDeleteAll")}
              </Button>
            </div>
            {deleteMsg && <Notice tone="ok">{deleteMsg}</Notice>}
            {deleteError && <Notice tone="error">{deleteError}</Notice>}
          </div>
        </CollapsibleCard>

        <RevealPinDialog
          open={pinDialogOpen}
          onOpenChange={(next) => {
            setPinDialogOpen(next);
            setPinDialogError(null);
          }}
          title={pinDialogFor === "export" ? t("myDataExportHeading") : t("myDataDeleteHeading")}
          description={
            pinDialogFor === "export" ? t("myDataExportPinPrompt") : t("myDataDeletePinPrompt")
          }
          submitLabel={pinDialogFor === "export" ? t("myDataExport") : t("myDataDeleteAll")}
          busy={pinDialogBusy}
          error={pinDialogError}
          onSubmitPin={pinDialogFor === "export" ? onConfirmExportWithPin : onConfirmDeleteWithPin}
        />
      </div>
    </AppShell>
  );
}

function Notice({ tone, children }: { tone: "ok" | "error"; children: ReactNode }) {
  const Icon = tone === "ok" ? CheckCircle2 : AlertCircle;
  return (
    <p className="mydata-notice" data-tone={tone} role={tone === "error" ? "alert" : "status"}>
      <Icon className="size-4 shrink-0" aria-hidden />
      <span>{children}</span>
    </p>
  );
}

// SummarySection renders the ADR-0036 §2.2 layer-1 aggregate: headline counts,
// the activity date range, and the per-Library play breakdown.
function SummarySection({
  summary,
  error,
  libraryName,
}: {
  summary: MyDataSummary | null;
  error: string | null;
  libraryName: (id: string) => string;
}) {
  const t = useT();
  const stats: { label: string; value: number }[] = summary
    ? [
        { label: t("myDataSummaryPlays"), value: summary.plays },
        { label: t("myDataSummaryWatched"), value: summary.watched },
        { label: t("myDataSummaryFavorites"), value: summary.favorites },
        { label: t("myDataSummaryQueue"), value: summary.queueEntries },
        { label: t("myDataSummaryLibraries"), value: summary.libraryCount },
      ]
    : [];
  const maxPlays = Math.max(1, ...(summary?.libraryBreakdown.map((b) => b.plays) ?? []));
  return (
    <CollapsibleCard title={t("myDataSummaryHeading")} lead={t("myDataSummaryLead")} defaultOpen>
      {error && <Notice tone="error">{error}</Notice>}
      {summary && (
        <>
          <div className="mydata-stats">
            {stats.map((s) => (
              <div key={s.label} className="mydata-stat">
                <span className="mydata-stat-value">{s.value.toLocaleString()}</span>
                <span className="mydata-stat-label">{s.label}</span>
              </div>
            ))}
          </div>
          <p className="mydata-range">
            {summary.firstActivity && summary.lastActivity
              ? t("myDataSummaryRange", {
                  first: formatDate(summary.firstActivity),
                  last: formatDate(summary.lastActivity),
                })
              : t("myDataSummaryRangeEmpty")}
          </p>
          {summary.libraryBreakdown.length > 0 && (
            <div className="mydata-subsection">
              <h3 className="mydata-subheading">{t("myDataSummaryByLibrary")}</h3>
              <ul className="flex flex-col gap-2.5">
                {summary.libraryBreakdown.map((b) => (
                  <li key={b.libraryID} className="mydata-bar-row">
                    <div className="flex items-center justify-between gap-3 text-sm">
                      <span className="min-w-0 break-words text-[var(--text-primary)]">
                        {libraryName(b.libraryID)}
                      </span>
                      <span className="tabular-nums text-[var(--text-secondary)]">{b.plays}</span>
                    </div>
                    <div className="mydata-bar" aria-hidden>
                      <span style={{ width: `${(b.plays / maxPlays) * 100}%` }} />
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </>
      )}
    </CollapsibleCard>
  );
}

const PLAY_WINDOWS = [7, 30, 90] as const;
const RECENT_PLAYS = 10;

// PlaysSection is the viewer's own watch history (CORE-1703): totals, the
// most-played items, devices and playback types over 7, 30 or 90 days, and the
// most recent plays. The server pins every read to the caller's own profile.
// A new version (bumped after a deletion) refetches.
function PlaysSection({ version }: { version: number }) {
  const t = useT();
  const [days, setDays] = useState<(typeof PLAY_WINDOWS)[number]>(30);
  const [stats, setStats] = useState<PlayStatsInfo | null>(null);
  const [recent, setRecent] = useState<PlayInfo[]>([]);
  const [failed, setFailed] = useState(false);
  const shownVersion = useRef(version);
  useEffect(() => {
    const ctl = new AbortController();
    setFailed(false);
    // A delete-all bumps version: drop what was shown at once, so a failed
    // refetch shows its error over empty data, never over deleted plays.
    if (shownVersion.current !== version) {
      shownVersion.current = version;
      setStats(null);
      setRecent([]);
    }
    Promise.all([fetchMyPlayStats(days, ctl.signal), fetchMyPlayHistory(RECENT_PLAYS, ctl.signal)])
      .then(([s, plays]) => {
        setStats(s);
        setRecent(plays);
      })
      .catch(() => {
        if (!ctl.signal.aborted) setFailed(true);
      });
    return () => ctl.abort();
  }, [days, version]);
  const tally = (plays: number, seconds: number) =>
    `${t("playStatsPlays", { count: plays })} · ${watched(seconds)}`;
  const breakdowns: {
    heading: string;
    rows: { id: string; name: string; plays: number; seconds: number }[];
  }[] = stats
    ? [
        {
          heading: t("playStatsMostPlayed"),
          rows: stats.items.map((r) => ({
            id: r.mediaID,
            name: r.title,
            plays: r.plays,
            seconds: r.watchedSeconds,
          })),
        },
        {
          heading: t("playStatsDevices"),
          rows: stats.devices.map((r) => ({
            id: r.deviceID,
            name: r.deviceName || t("playHistoryUnknownDevice"),
            plays: r.plays,
            seconds: r.watchedSeconds,
          })),
        },
        {
          heading: t("playStatsMethods"),
          rows: stats.methods.map((r) => ({
            id: r.playMethod,
            name: t(playMethodLabel(r.playMethod)),
            plays: r.plays,
            seconds: r.watchedSeconds,
          })),
        },
      ]
    : [];
  return (
    <CollapsibleCard
      title={t("myDataPlaysHeading")}
      lead={t("myDataPlaysLead")}
      defaultOpen
      actions={
        <div className="flex gap-1">
          {PLAY_WINDOWS.map((w) => (
            <Button
              key={w}
              size="sm"
              variant={w === days ? "default" : "outline"}
              aria-pressed={w === days}
              onClick={() => setDays(w)}
            >
              {t("playStatsWindow", { days: w })}
            </Button>
          ))}
        </div>
      }
    >
      {failed && <Notice tone="error">{t("myDataPlaysError")}</Notice>}
      {stats && stats.totalPlays === 0 && <p className="mydata-range">{t("myDataPlaysEmpty")}</p>}
      {stats && stats.totalPlays > 0 && (
        <>
          <p className="mydata-range">
            {t("playStatsTotal")}: {tally(stats.totalPlays, stats.totalWatchedSeconds)}
          </p>
          {breakdowns
            .filter((b) => b.rows.length > 0)
            .map((b) => {
              const most = Math.max(1, ...b.rows.map((r) => r.plays));
              return (
                <div key={b.heading} className="mydata-subsection">
                  <h3 className="mydata-subheading">{b.heading}</h3>
                  <ul className="flex flex-col gap-2.5">
                    {b.rows.map((r) => (
                      <li key={r.id} className="mydata-bar-row">
                        <div className="flex items-center justify-between gap-3 text-sm">
                          <span className="min-w-0 break-words text-[var(--text-primary)]">
                            {r.name}
                          </span>
                          <span className="tabular-nums text-[var(--text-secondary)]">
                            {tally(r.plays, r.seconds)}
                          </span>
                        </div>
                        <div className="mydata-bar" aria-hidden>
                          <span style={{ width: `${(r.plays / most) * 100}%` }} />
                        </div>
                      </li>
                    ))}
                  </ul>
                </div>
              );
            })}
        </>
      )}
      {recent.length > 0 && (
        <div className="mydata-subsection">
          <h3 className="mydata-subheading">{t("myDataPlaysRecent")}</h3>
          <ul className="flex flex-col gap-1.5 text-sm">
            {recent.map((p) => (
              <li
                key={`${p.mediaID}-${p.startedAt}`}
                className="flex flex-wrap items-baseline justify-between gap-x-3"
              >
                <span className="min-w-0 break-words text-[var(--text-primary)]">{p.title}</span>
                <span className="text-[var(--text-secondary)]">
                  {formatDate(p.startedAt)} · {p.deviceName || t("playHistoryUnknownDevice")} ·{" "}
                  {t(playMethodLabel(p.playMethod))} · {watched(p.watchedSeconds)}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </CollapsibleCard>
  );
}

// LogSection renders the ADR-0036 §2.2 layer-2 event log: the Library + date
// filters, the page of events (newest first), and pagination controls.
function LogSection({
  page,
  error,
  libraries,
  libraryName,
  draftLibrary,
  draftFrom,
  draftTo,
  offset,
  pageSize,
  onLibraryChange,
  onFromChange,
  onToChange,
  onApply,
  onClear,
  onPrev,
  onNext,
}: {
  page: { events: MyEngagementEvent[]; total: number } | null;
  error: string | null;
  libraries: string[];
  libraryName: (id: string) => string;
  draftLibrary: string;
  draftFrom: string;
  draftTo: string;
  offset: number;
  pageSize: number;
  onLibraryChange: (value: string) => void;
  onFromChange: (value: string) => void;
  onToChange: (value: string) => void;
  onApply: () => void;
  onClear: () => void;
  onPrev: () => void;
  onNext: () => void;
}) {
  const t = useT();
  const events = page?.events ?? [];
  const total = page?.total ?? 0;
  const rangeStart = total === 0 ? 0 : offset + 1;
  const rangeEnd = offset + events.length;
  const hasPrev = offset > 0;
  const hasNext = offset + pageSize < total;
  return (
    <CollapsibleCard title={t("myDataLogHeading")} lead={t("myDataLogLead")}>
      <div className="mydata-filters">
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor="mydata-log-library">{t("myDataLogFilterLibrary")}</Label>
          <Select value={draftLibrary} onValueChange={onLibraryChange}>
            <SelectTrigger id="mydata-log-library" className="w-full sm:w-48">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={ALL_LIBRARIES}>{t("myDataLogFilterAllLibraries")}</SelectItem>
              {libraries.map((id) => (
                <SelectItem key={id} value={id}>
                  {libraryName(id)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor="mydata-log-from">{t("myDataLogFilterFrom")}</Label>
          <Input
            id="mydata-log-from"
            type="date"
            value={draftFrom}
            onChange={(e) => onFromChange(e.target.value)}
            className="w-full sm:w-40"
          />
        </div>
        <div className="flex min-w-0 flex-col gap-1.5">
          <Label htmlFor="mydata-log-to">{t("myDataLogFilterTo")}</Label>
          <Input
            id="mydata-log-to"
            type="date"
            value={draftTo}
            onChange={(e) => onToChange(e.target.value)}
            className="w-full sm:w-40"
          />
        </div>
        <div className="flex gap-2 sm:ml-auto">
          <Button size="sm" onClick={onApply}>
            <Filter className="size-3.5" aria-hidden />
            {t("myDataLogApply")}
          </Button>
          <Button variant="ghost" size="sm" onClick={onClear}>
            {t("myDataLogClear")}
          </Button>
        </div>
      </div>

      {error && <Notice tone="error">{error}</Notice>}

      {events.length === 0 ? (
        <p className="mydata-empty">{t("myDataLogEmpty")}</p>
      ) : (
        <ul className="mydata-list">
          {events.map((ev, i) => (
            <EventRow key={`${ev.kind}-${ev.mediaID}-${i}`} event={ev} libraryName={libraryName} />
          ))}
        </ul>
      )}

      <div className="mydata-pager">
        <span className="tabular-nums">
          {t("myDataLogPage", {
            from: rangeStart,
            to: rangeEnd,
            total,
          })}
        </span>
        <div className="flex gap-2">
          <Button variant="outline" size="sm" onClick={onPrev} disabled={!hasPrev}>
            <ChevronLeft className="size-4" aria-hidden />
            {t("myDataLogPrev")}
          </Button>
          <Button variant="outline" size="sm" onClick={onNext} disabled={!hasNext}>
            {t("myDataLogNext")}
            <ChevronRight className="size-4" aria-hidden />
          </Button>
        </div>
      </div>
    </CollapsibleCard>
  );
}

function EventRow({
  event,
  libraryName,
}: {
  event: MyEngagementEvent;
  libraryName: (id: string) => string;
}) {
  const t = useT();
  const kindLabel =
    event.kind === "play"
      ? t("myDataLogKindPlay")
      : event.kind === "favorite"
        ? t("myDataLogKindFavorite")
        : t("myDataLogKindQueue");
  return (
    <li className="mydata-row">
      <div className="flex min-w-0 flex-1 flex-col">
        {/* The event names no title, and its Media id is internal: the row links
            to the item instead of printing the id (CORE-2319). */}
        <Link
          to={mediaPath("media", event.mediaID)}
          className="break-words text-sm text-[var(--text-primary)] hover:underline"
        >
          {kindLabel}
        </Link>
        <span className="break-words text-xs text-[var(--text-muted)]">
          {libraryName(event.libraryID)}
        </span>
      </div>
      <span className="shrink-0 text-xs tabular-nums text-[var(--text-muted)]">
        {formatDateTime(event.occurredAt)}
      </span>
    </li>
  );
}

function SessionRow({ session }: { session: MySessionInfo }) {
  const t = useT();
  const parts: string[] = [];
  if (session.deviceRole) parts.push(session.deviceRole);
  const expires = formatDateTime(session.expiresAt);
  if (expires) parts.push(`${t("expires")} ${expires}`);
  return (
    <li className="mydata-row" data-current={session.current || undefined}>
      <div className="flex min-w-0 flex-1 flex-col">
        <span className="break-words text-sm font-medium text-[var(--text-primary)]">
          {session.deviceName || session.deviceID || session.id}
        </span>
        {parts.length > 0 && (
          <span className="break-words text-xs text-[var(--text-muted)]">{parts.join(" · ")}</span>
        )}
      </div>
      {session.current && <span className="mydata-pill">{t("myDataCurrent")}</span>}
    </li>
  );
}

type TokenKindLabel =
  | "myDataTokenKindPlayback"
  | "myDataTokenKindPreviews"
  | "myDataTokenKindSubtitles"
  | "myDataTokenKindOther";

// The stream-token targets the server issues (internal/streamtoken), folded
// into what a viewer would call them.
const TOKEN_KIND_LABELS: Record<string, TokenKindLabel> = {
  "media-direct": "myDataTokenKindPlayback",
  "media-hls": "myDataTokenKindPlayback",
  "media-assets": "myDataTokenKindPreviews",
  "media-subtitle": "myDataTokenKindSubtitles",
  "media-sidecar": "myDataTokenKindSubtitles",
};

export interface StreamTokenGroup {
  label: TokenKindLabel;
  count: number;
  /** The latest expiry in the group, when any token carries one. */
  expiresAt?: string;
}

/**
 * groupStreamTokens folds the outstanding tokens into one row per kind with a
 * count and the last expiry, instead of one raw "media-assets" row per token
 * (CORE-2319). Groups keep the order their kind first appears in.
 */
export function groupStreamTokens(tokens: MyStreamTokenInfo[]): StreamTokenGroup[] {
  const groups = new Map<TokenKindLabel, StreamTokenGroup>();
  for (const token of tokens) {
    const label = TOKEN_KIND_LABELS[token.targetKind ?? ""] ?? "myDataTokenKindOther";
    const group = groups.get(label) ?? { label, count: 0 };
    group.count++;
    if (token.expiresAt && (!group.expiresAt || token.expiresAt > group.expiresAt)) {
      group.expiresAt = token.expiresAt;
    }
    groups.set(label, group);
  }
  return [...groups.values()];
}

function TokenGroupRow({ group }: { group: StreamTokenGroup }) {
  const t = useT();
  const expires = formatDateTime(group.expiresAt);
  return (
    <li className="mydata-row">
      <span className="min-w-0 flex-1 break-words text-sm text-[var(--text-primary)]">
        {t(group.label)}
      </span>
      <span className="shrink-0 text-xs tabular-nums text-[var(--text-secondary)]">
        {t("myDataTokenCount", { count: group.count })}
      </span>
      {expires && (
        <span className="shrink-0 text-xs text-[var(--text-muted)]">
          {t("expires")} {expires}
        </span>
      )}
    </li>
  );
}

// Triggers a local download of the export JSON without a server-side file or a
// forward (ADR-0036): the anchor is attached before click and the blob URL is
// revoked on the next task so async-download browsers can start reading it.
function downloadJSON(payload: unknown, filename: string) {
  const json = JSON.stringify(payload, null, 2);
  const blob = new Blob([json], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.hidden = true;
  document.body.appendChild(link);
  try {
    link.click();
  } finally {
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 0);
  }
}

export function localDateBound(value: string, edge: "start" | "end"): string | undefined {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (!match) return undefined;
  const year = Number(match[1]);
  const month = Number(match[2]) - 1;
  const day = Number(match[3]);
  const date =
    edge === "start"
      ? new Date(year, month, day, 0, 0, 0, 0)
      : new Date(year, month, day, 23, 59, 59, 999);
  if (Number.isNaN(date.getTime())) return undefined;
  return date.toISOString().replace(/\.000Z$/, "Z");
}

// Formats an ISO timestamp via the browser locale, ported from the vanilla
// formatDateTime (app.js); an unparseable value renders as "".
function formatDateTime(value: string | undefined): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString();
}

// Date-only formatting for the Summary's activity range (no time component).
function formatDate(value: string | undefined): string {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleDateString();
}

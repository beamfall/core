import { useState } from "react";
import {
  DataTable,
  EmptyState,
  ErrorState,
  StatusChip,
  type StatusTone,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { TableCell, TableRow } from "@/components/ui/table";
import { fetchPlaybackStallAnalysis, fetchPlaybackStalls } from "@/lib/graphql";
import type {
  PlaybackStallAnalysisInfo,
  PlaybackStallCause,
  PlaybackStallEvidence,
  PlaybackStallIncidentInfo,
  PlaybackStallSource,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// Playback stalls (CORE-3842): where playback paused to buffer and the likely
// cause on this server, from samples this server takes of itself. Nothing is
// sent anywhere; the server forgets incidents after the retention window.

const SOURCE_LABEL: Record<PlaybackStallSource, StringKey> = {
  client: "playbackStallSourceClient",
  inferred: "playbackStallSourceInferred",
  operator: "playbackStallSourceOperator",
};

const SOURCE_TONE: Record<PlaybackStallSource, StatusTone> = {
  client: "cyan",
  inferred: "neutral",
  operator: "iris",
};

const CAUSE_LABEL: Record<PlaybackStallCause, StringKey> = {
  "transcode-slow": "playbackStallCauseTranscodeSlow",
  "cpu-saturated": "playbackStallCauseCpuSaturated",
  "upload-saturated": "playbackStallCauseUploadSaturated",
  "bitrate-over-path": "playbackStallCauseBitrateOverPath",
  "server-unavailable": "playbackStallCauseServerUnavailable",
  "server-slow": "playbackStallCauseServerSlow",
  client: "playbackStallCauseClient",
};

type Unit = "bps" | "ms" | "percent" | "speed" | "seconds" | "count";

const EVIDENCE: Record<string, { label: StringKey; unit: Unit }> = {
  "encode-speed": { label: "playbackStallEvidenceEncodeSpeed", unit: "speed" },
  "encode-lead-seconds": {
    label: "playbackStallEvidenceEncodeLead",
    unit: "seconds",
  },
  "cpu-percent": { label: "playbackStallEvidenceCpu", unit: "percent" },
  "concurrent-transcodes": {
    label: "playbackStallEvidenceTranscodes",
    unit: "count",
  },
  "upload-bps": { label: "playbackStallEvidenceUpload", unit: "bps" },
  "upload-capacity-bps": {
    label: "playbackStallEvidenceUploadCapacity",
    unit: "bps",
  },
  "stream-bitrate-bps": { label: "playbackStallEvidenceBitrate", unit: "bps" },
  "remote-streams": {
    label: "playbackStallEvidenceRemoteStreams",
    unit: "count",
  },
  "failed-checks": {
    label: "playbackStallEvidenceFailedChecks",
    unit: "count",
  },
  "server-latency-ms": { label: "playbackStallEvidenceLatency", unit: "ms" },
  "server-latency-median-ms": {
    label: "playbackStallEvidenceLatencyMedian",
    unit: "ms",
  },
};

const FIX_LABEL: Record<string, StringKey> = {
  "enable-hardware-transcode": "playbackStallFixEnableHardwareTranscode",
  "reduce-concurrent-transcodes": "playbackStallFixReduceConcurrentTranscodes",
  "pause-background-work": "playbackStallFixPauseBackgroundWork",
  "lower-remote-bitrate": "playbackStallFixLowerRemoteBitrate",
  "set-upload-capacity": "playbackStallFixSetUploadCapacity",
  "use-wired-connection": "playbackStallFixUseWiredConnection",
  "check-server-logs": "playbackStallFixCheckServerLogs",
  "check-storage": "playbackStallFixCheckStorage",
  "check-client-network": "playbackStallFixCheckClientNetwork",
  "restart-client": "playbackStallFixRestartClient",
  "try-another-client": "playbackStallFixTryAnotherClient",
};

/** A measured value in its unit, formatted for the display locale. */
export function formatEvidence(unit: Unit, value: number, locale: string): string {
  const num = (v: number, digits: number) =>
    v.toLocaleString(locale, { maximumFractionDigits: digits });
  switch (unit) {
    case "bps":
      return `${num(value / 1_000_000, 1)} Mbps`;
    case "ms":
      return `${num(value, 0)} ms`;
    case "percent":
      return `${num(value, 0)} %`;
    case "speed":
      return `${num(value, 2)}×`;
    case "seconds":
      return `${num(value, 1)} s`;
    default:
      return num(value, 0);
  }
}

function confidenceText(
  known: boolean,
  confidence: number,
  locale: string,
  unknown: string,
): string {
  if (!known) return unknown;
  return confidence.toLocaleString(locale, {
    style: "percent",
    maximumFractionDigits: 0,
  });
}

function startedText(startedAt: string, locale: string): string {
  return new Date(startedAt).toLocaleString(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

function EvidenceList({ evidence }: { evidence: PlaybackStallEvidence[] }) {
  const t = useT();
  const locale = useDisplayLocale();
  return (
    <dl className="grid grid-cols-1 gap-x-4 gap-y-1 text-sm sm:grid-cols-[max-content_1fr]">
      {evidence.map((e) => {
        const known = EVIDENCE[e.key];
        return (
          <div key={e.key} className="contents">
            <dt className="text-muted-foreground">{known ? t(known.label) : e.key}</dt>
            <dd className="console-mono">
              {formatEvidence(known?.unit ?? "count", e.value, locale)}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

function Analysis({ incidentID }: { incidentID: string }) {
  const t = useT();
  const locale = useDisplayLocale();
  const { data, loading, failed } = useAsync(
    (signal) => fetchPlaybackStallAnalysis(incidentID, signal),
    [incidentID],
  );
  return (
    <Section heading="playbackStallsAnalysisHeading">
      {loading ? (
        <Skeleton className="h-32 w-full" />
      ) : failed || !data ? (
        <ErrorState message="playbackStallsAnalysisUnavailable" />
      ) : (
        <AnalysisBody analysis={data} locale={locale} t={t} />
      )}
    </Section>
  );
}

function AnalysisBody({
  analysis,
  locale,
  t,
}: {
  analysis: PlaybackStallAnalysisInfo;
  locale: string;
  t: ReturnType<typeof useT>;
}) {
  const capacity =
    analysis.uploadCapacityBps > 0
      ? t("playbackStallsUploadCapacity", {
          value: `${formatEvidence("bps", analysis.uploadCapacityBps, locale)} (${t(
            analysis.uploadCapacityEstimated
              ? "playbackStallsUploadEstimated"
              : "playbackStallsUploadConfigured",
          )})`,
        })
      : t("playbackStallsUploadUnknown");
  return (
    <div className="space-y-4">
      <p className="text-sm text-muted-foreground">
        {t("playbackStallsOtherStreams", { count: analysis.otherStreams })} · {capacity}
      </p>
      {analysis.findings.length === 0 ? (
        <EmptyState message="playbackStallsNoFindings" />
      ) : (
        <ol className="m-0 list-none space-y-3 p-0">
          {analysis.findings.map((f) => (
            <li key={f.cause} className="console-card console-card-pad space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="font-semibold">
                  {CAUSE_LABEL[f.cause] ? t(CAUSE_LABEL[f.cause]) : f.cause}
                </h3>
                <StatusChip tone="neutral">
                  {t("playbackStallsConfidence")}:{" "}
                  {confidenceText(
                    f.confidenceKnown,
                    f.confidence,
                    locale,
                    t("playbackStallsConfidenceUnknown"),
                  )}
                </StatusChip>
              </div>
              {f.evidence.length > 0 && (
                <div className="space-y-1">
                  <h4 className="text-sm font-medium">{t("playbackStallsEvidence")}</h4>
                  <EvidenceList evidence={f.evidence} />
                </div>
              )}
              {f.fixes.length > 0 && (
                <div className="space-y-1">
                  <h4 className="text-sm font-medium">{t("playbackStallsFixes")}</h4>
                  <ul className="list-disc space-y-0.5 pl-5 text-sm">
                    {f.fixes.map((fix) => (
                      <li key={fix}>{FIX_LABEL[fix] ? t(FIX_LABEL[fix]) : fix}</li>
                    ))}
                  </ul>
                </div>
              )}
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}

function IncidentRow({
  incident,
  selected,
  onSelect,
}: {
  incident: PlaybackStallIncidentInfo;
  selected: boolean;
  onSelect: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const started = startedText(incident.startedAt, locale);
  const device = [incident.deviceName, incident.profileName].filter(Boolean).join(" · ");
  return (
    <TableRow data-state={selected ? "selected" : undefined}>
      <TableCell className="console-mono">{started}</TableCell>
      <TableCell className="font-medium">
        {incident.title ? (
          incident.title
        ) : (
          <StatusChip tone="iris">{t("liveSessionRestricted")}</StatusChip>
        )}
      </TableCell>
      <TableCell>{device || t("playbackStallsUnknownDevice")}</TableCell>
      <TableCell className="console-mono">
        {formatEvidence("seconds", incident.lostSeconds, locale)}
      </TableCell>
      <TableCell>
        <StatusChip tone={SOURCE_TONE[incident.source] ?? "neutral"}>
          {t(SOURCE_LABEL[incident.source] ?? "playbackStallSourceInferred")}
        </StatusChip>
      </TableCell>
      <TableCell>
        {incident.cause ? t(CAUSE_LABEL[incident.cause]) : t("playbackStallsNoCause")}
      </TableCell>
      <TableCell className="console-mono">
        {incident.cause
          ? confidenceText(
              incident.confidenceKnown,
              incident.confidence,
              locale,
              t("playbackStallsConfidenceUnknown"),
            )
          : ""}
      </TableCell>
      <TableCell className="text-right">
        <Button
          size="sm"
          variant={selected ? "default" : "outline"}
          aria-pressed={selected}
          aria-label={t("playbackStallsDiagnoseRow", { time: started })}
          onClick={onSelect}
        >
          {t("playbackStallsDiagnose")}
        </Button>
      </TableCell>
    </TableRow>
  );
}

export function PlaybackStalls() {
  const t = useT();
  const { data, loading, failed } = useAsync(fetchPlaybackStalls);
  const [selected, setSelected] = useState<string | null>(null);
  const incidents = data?.incidents ?? [];

  return (
    <div className="space-y-6">
      <Section heading="playbackStallsHeading" lead="playbackStallsLead">
        {loading ? (
          <Skeleton className="h-40 w-full" />
        ) : failed || !data ? (
          <ErrorState message="playbackStallsUnavailable" />
        ) : !data.enabled ? (
          <EmptyState message="playbackStallsOff" />
        ) : (
          <>
            <p className="text-sm text-muted-foreground">
              {t("playbackStallsSampling", {
                seconds: data.intervalSeconds,
                hours: Math.round(data.retentionSeconds / 3600),
              })}
            </p>
            {incidents.length === 0 ? (
              <EmptyState message="playbackStallsEmpty" />
            ) : (
              <DataTable
                columns={[
                  { key: "started", label: t("playbackStallsStarted") },
                  { key: "title", label: t("title") },
                  { key: "device", label: t("playbackStallsDevice") },
                  { key: "lost", label: t("playbackStallsLost") },
                  { key: "source", label: t("playbackStallsSource") },
                  { key: "cause", label: t("playbackStallsCause") },
                  { key: "confidence", label: t("playbackStallsConfidence") },
                  { key: "actions", label: "" },
                ]}
              >
                {incidents.map((incident) => (
                  <IncidentRow
                    key={incident.id}
                    incident={incident}
                    selected={incident.id === selected}
                    onSelect={() => setSelected(incident.id)}
                  />
                ))}
              </DataTable>
            )}
          </>
        )}
      </Section>
      {selected && <Analysis incidentID={selected} />}
    </div>
  );
}

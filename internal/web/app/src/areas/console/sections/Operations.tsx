import { RefreshCw } from "lucide-react";
import { type FormEvent, useEffect, useRef, useState } from "react";
import {
  ControlRow,
  ErrorState,
  Fieldset,
  StatusChip,
  type StatusTone,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import {
  fetchBackupStatus,
  fetchConsoleConfig,
  fetchUpdateStatus,
  setConsoleConfig,
  type UpdateCheckState,
} from "@/lib/graphql";
import type { BackupStatusInfo, UpdateStatusInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { Segmented } from "../Segmented";
import { useAsync } from "../useAsync";

/**
 * How each update-check state presents. "upToDate" is the ONLY entry that reads
 * as reassuring; a check that could not answer gets its own red presentation so
 * an unreachable or refused release manifest is never mistaken for a current
 * server. Lookup-table dispatch, so adding a state is one row rather than
 * another branch in the chip.
 */
const UPDATE_STATE_DISPLAY: Record<UpdateCheckState, { tone: StatusTone; label: StringKey }> = {
  upToDate: { tone: "green", label: "updateStatusUpToDate" },
  updateAvailable: { tone: "amber", label: "updateStatusUpdateAvailable" },
  disabled: { tone: "neutral", label: "updateStatusDisabled" },
  unavailable: { tone: "red", label: "updateStatusUnavailable" },
};

/**
 * Resolves the presentation for a state token. An absent or unrecognized token
 * falls back to the unavailable row — fail-closed, matching the server, which
 * also never lets an unknown value read as a version claim.
 */
function updateStateDisplay(state: string | undefined) {
  return UPDATE_STATE_DISPLAY[state as UpdateCheckState] ?? UPDATE_STATE_DISPLAY.unavailable;
}

export type GateStepState = "done" | "pending" | "blocked" | "unknown";

export type UpdateBoundaryMetadata = Partial<
  Pick<UpdateStatusInfo, "currentVersion" | "latestVersion" | "updateAvailable">
> & {
  /**
   * Optional migration-boundary signal from release/update metadata. Current
   * server `updateStatus` carries no migration metadata, so absence or
   * unrecognized values fail closed to "unknown" rather than claiming a
   * boundary was detected.
   */
  migrationBoundary?: "detected" | "unknown" | boolean | null;
};

const GATE_STEP_STATE_DISPLAY: Record<GateStepState, { tone: StatusTone; label: StringKey }> = {
  done: { tone: "green", label: "updateBackupGateStateDone" },
  pending: { tone: "amber", label: "updateBackupGateStatePending" },
  blocked: { tone: "red", label: "updateBackupGateStateBlocked" },
  unknown: { tone: "amber", label: "updateBackupGateStateUnknown" },
};

/**
 * The backup gate a Core update passes (CORE-0778 BKUP-14, ADR-0192 §6), to
 * the approved console-ops-pack mockup update-backup-gate.html. A verified
 * Backup Set with no open failure banner clears it. Otherwise the soft policy
 * (the default) warns and permits; the opt-in hard policy blocks the install
 * step. A status that cannot be read is treated as not clear.
 */
export function backupGateState(
  status: BackupStatusInfo | null,
  update?: UpdateBoundaryMetadata | null,
): {
  policy: "soft" | "hard";
  clear: boolean;
  steps: {
    boundary: GateStepState;
    backup: GateStepState;
    verify: GateStepState;
    install: GateStepState;
  };
} {
  const policy = status?.upgradeGate === "hard" ? "hard" : "soft";
  // The gate clears only on a recorded integrity pass that no later failure
  // supersedes (backupStatus.updateGateClear); acknowledging a banner hides
  // it but never clears the gate.
  const clear = status?.updateGateClear === true;
  const backedUp = clear || (Boolean(status?.lastSuccess) && !status?.backupFailedBanner);
  const verified = clear;
  const boundaryKnown =
    update?.migrationBoundary === true || update?.migrationBoundary === "detected";
  return {
    policy,
    clear,
    steps: {
      boundary: boundaryKnown ? "done" : "unknown",
      backup: backedUp ? "done" : "pending",
      verify: verified ? "done" : "pending",
      install: !clear && policy === "hard" ? "blocked" : "pending",
    },
  };
}

export function BackupUpdateGate({
  backup,
  update,
}: {
  backup: {
    data: BackupStatusInfo | null;
    loading: boolean;
    failed: boolean;
    refresh: () => Promise<void>;
  };
  update?: UpdateBoundaryMetadata | null;
}) {
  const t = useT();
  const [latchedFailure, setLatchedFailure] = useState(false);
  const wasLoading = useRef(backup.loading);
  useEffect(() => {
    const finishedSuccess =
      wasLoading.current && !backup.loading && !backup.failed && backup.data != null;
    if (backup.failed) {
      setLatchedFailure(true);
    } else if (finishedSuccess) {
      setLatchedFailure(false);
    }
    wasLoading.current = backup.loading;
  }, [backup.failed, backup.loading, backup.data]);
  if (backup.failed || latchedFailure || (!backup.loading && !backup.data)) {
    return (
      <section
        aria-label={t("updateBackupGateHeading")}
        data-backup-gate="unavailable"
        data-backup-gate-clear="false"
        className="space-y-2 rounded-md border px-3 py-3 text-sm"
      >
        <p className="m-0 font-semibold">{t("updateBackupGateHeading")}</p>
        <p className="m-0">
          <StatusChip tone="red">{t("backupOpsUnavailable")}</StatusChip>
        </p>
        <p className="m-0 text-muted-foreground">{t("updateBackupGateUnavailable")}</p>
        <Button
          type="button"
          variant="outline"
          size="sm"
          disabled={backup.loading}
          onClick={() => {
            setLatchedFailure(true);
            void backup.refresh();
          }}
        >
          <RefreshCw className="console-nav-icon" aria-hidden />
          {t("jobRetryAction")}
        </Button>
      </section>
    );
  }
  if (!backup.data) return null;
  const gate = backupGateState(backup.data, update);
  const verifiedAt = backup.data.lastIntegrityPass?.at || backup.data.lastSuccess?.at || "";
  const boundaryLabel: StringKey =
    gate.steps.boundary === "done"
      ? "updateBackupGateStepBoundary"
      : "updateBackupGateStepBoundaryUnknown";
  const steps: [string, StringKey, GateStepState][] = [
    ["boundary", boundaryLabel, gate.steps.boundary],
    ["backup", "updateBackupGateStepBackup", gate.steps.backup],
    ["verify", "updateBackupGateStepVerify", gate.steps.verify],
    ["install", "updateBackupGateStepInstall", gate.steps.install],
  ];
  const tone: StatusTone = gate.clear ? "green" : gate.policy === "hard" ? "red" : "amber";
  return (
    <section
      aria-label={t("updateBackupGateHeading")}
      data-backup-gate={gate.policy}
      data-backup-gate-clear={gate.clear}
      className="space-y-2 rounded-md border px-3 py-3 text-sm"
    >
      <p className="m-0 font-semibold">{t("updateBackupGateHeading")}</p>
      <ol className="m-0 space-y-1 pl-5">
        {steps.map(([id, label, state]) => {
          const stateDisplay = GATE_STEP_STATE_DISPLAY[state];
          return (
            <li key={id} data-gate-step={id} data-gate-step-state={state}>
              <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-0.5">
                <span>{t(label)}</span>
                <span className="sr-only">: </span>
                <StatusChip tone={stateDisplay.tone}>{t(stateDisplay.label)}</StatusChip>
              </span>
            </li>
          );
        })}
      </ol>
      <p className="m-0">
        <StatusChip tone={tone}>
          {gate.clear
            ? t("updateBackupGateClear", {
                time: verifiedAt ? new Date(verifiedAt).toLocaleString() : "",
              })
            : gate.policy === "hard"
              ? t("updateBackupGateBlocked")
              : t("updateBackupGateWarn")}
        </StatusChip>
      </p>
      <p className="m-0 text-muted-foreground">
        {gate.policy === "hard" ? t("updateBackupGateHard") : t("updateBackupGateSoft")}
      </p>
    </section>
  );
}

function UpdateAvailableGuidance({
  currentVersion,
  latestVersion,
}: {
  currentVersion: string;
  latestVersion: string;
}) {
  const t = useT();

  return (
    <section
      role="status"
      aria-label={t("updateMigrationCautionAria")}
      data-backup-freshness="unknown"
      className="space-y-3 rounded-md border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/10 px-3 py-3 text-sm"
    >
      <div>
        <p className="m-0 font-semibold">{t("updateMigrationCautionLabel")}</p>
        <p className="mt-1 mb-0">{t("updateMigrationImpactUnknown")}</p>
      </div>

      <dl className="grid gap-2 sm:grid-cols-3">
        <div data-update-scope="core" className="rounded border bg-background/50 px-3 py-2">
          <dt className="font-semibold">{t("updateScopeCore")}</dt>
          <dd className="m-0 text-muted-foreground">
            {currentVersion} to {latestVersion}
          </dd>
        </div>
        <div data-update-scope="plugin" className="rounded border bg-background/50 px-3 py-2">
          <dt className="font-semibold">{t("updateScopePlugins")}</dt>
          <dd className="m-0 text-muted-foreground">{t("updatePluginCompatibilityUnknown")}</dd>
        </div>
        <div
          data-update-scope="compatibility"
          className="rounded border bg-background/50 px-3 py-2"
        >
          <dt className="font-semibold">{t("updateScopeCompatibility")}</dt>
          <dd className="m-0 text-muted-foreground">{t("updateCompatibilityReview")}</dd>
        </div>
      </dl>

      <div className="space-y-1 rounded-[var(--radius-field)] bg-[color-mix(in_oklab,var(--state-warning)_10%,transparent)] px-4 py-3">
        <p className="m-0">{t("updateMigrationPossible")}</p>
        <p className="m-0 font-semibold">{t("updateBackupRequired")}</p>
        <p className="m-0">{t("updateExportNotBackup")}</p>
        <p className="m-0">{t("updateRollbackSnapshotNotice")}</p>
        <p className="m-0">{t("updateDowngradeOffline")}</p>
      </div>

      <div aria-label={t("updateRecoveryArtifactsHeading")}>
        <p className="m-0 font-semibold">{t("updateRecoveryArtifactsHeading")}</p>
        <ul className="mt-2 mb-0 space-y-2 pl-5 text-muted-foreground">
          <li data-artifact-class="v2-backup-set">
            <strong className="text-foreground">{t("updateArtifactV2Title")}</strong> —{" "}
            {t("updateArtifactV2Body")}
          </li>
          <li data-artifact-class="v1-backup">
            <strong className="text-foreground">{t("updateArtifactV1Title")}</strong> —{" "}
            {t("updateArtifactV1Body")}
          </li>
          <li data-artifact-class="rollback-snapshot">
            <strong className="text-foreground">{t("updateArtifactRollbackTitle")}</strong> —{" "}
            {t("updateArtifactRollbackBody")}
          </li>
        </ul>
      </div>

      <div className="flex flex-wrap gap-2">
        <Button asChild variant="outline" size="sm">
          <a href="/console/backups">{t("updateCreateVerifyBackup")}</a>
        </Button>
        <Button asChild variant="outline" size="sm">
          <a href="/console/backups">{t("updateExportMetadata")}</a>
        </Button>
        <Button asChild variant="outline" size="sm">
          <a href="#offline-restore-guidance">{t("updateOfflineRestoreGuidance")}</a>
        </Button>
      </div>

      <section
        id="offline-restore-guidance"
        role="region"
        aria-labelledby="offline-restore-guidance-title"
        tabIndex={-1}
        className="space-y-2 rounded border bg-background/50 px-3 py-3"
      >
        <h3 id="offline-restore-guidance-title" className="m-0 text-sm font-semibold">
          {t("updateOfflineRestoreGuidance")}
        </h3>
        <ol className="m-0 space-y-1 pl-5 text-muted-foreground">
          <li>{t("updateRollbackSelectVersion")}</li>
          <li>{t("updateRollbackStop")}</li>
          <li>
            {t("updateRollbackRun")}
            <code className="mt-1 block break-all text-foreground">
              {t("updateRollbackCommand")}
            </code>
          </li>
          <li>{t("updateRollbackRestart")}</li>
        </ol>
        <a
          href={t("updateCanonicalRestoreHref")}
          target="_blank"
          rel="noreferrer"
          className="underline underline-offset-2"
        >
          {t("updateCanonicalRestoreProcedure")}
        </a>
      </section>
    </section>
  );
}

// Update awareness (ADR-0079): the update-check switch, channel and the
// current/latest versions. It owns the Maintain › Updates destination.
export function UpdateAwareness() {
  const t = useT();
  const config = useAsync(fetchConsoleConfig);
  const status = useAsync(fetchUpdateStatus);
  const backup = useAsync(fetchBackupStatus);
  const [enabled, setEnabled] = useState(false);
  const [channel, setChannel] = useState("stable");

  useEffect(() => {
    if (!config.data) return;
    setEnabled(config.data.updateCheckEnabled);
    setChannel(config.data.updateCheckChannel || "stable");
  }, [config.data]);

  function refreshAll() {
    return Promise.all([status.refresh(), backup.refresh()]);
  }

  async function onSave(e: FormEvent) {
    e.preventDefault();
    const next = await setConsoleConfig({
      updateCheckEnabled: enabled,
      updateCheckChannel: channel,
    });
    config.setData(next);
    await refreshAll();
  }

  const latest = status.data?.latestVersion || t("updateStatusNoneKnown");
  const display = updateStateDisplay(status.data?.state);
  // Covers unrecognized tokens too: they resolve to the same unavailable row.
  const checkFailed = status.data != null && display === UPDATE_STATE_DISPLAY.unavailable;
  const availableUpdate =
    status.data?.state === "updateAvailable" && status.data.updateAvailable === true
      ? status.data
      : null;

  return (
    <Section
      heading="updateAwarenessHeading"
      lead="updateAwarenessLead"
      actions={
        <Button variant="outline" size="sm" onClick={() => void refreshAll()}>
          <RefreshCw className="console-nav-icon" aria-hidden />
          {t("updateStatusRefresh")}
        </Button>
      }
    >
      {config.loading ? (
        <Skeleton className="h-32 w-full" />
      ) : config.failed ? (
        <ErrorState message="updateAwarenessUnavailable" />
      ) : (
        <form onSubmit={onSave} className="space-y-3">
          <Fieldset title="updateAwarenessHeading" help="updateAwarenessHelp">
            <ControlRow
              label="updateCheckEnabled"
              help="updateCheckEnabledHelp"
              control={
                <Switch
                  checked={enabled}
                  onCheckedChange={setEnabled}
                  aria-label={t("updateCheckEnabled")}
                />
              }
            />
            <ControlRow
              label="updateCheckChannel"
              help="updateCheckChannelHelp"
              control={
                <Segmented
                  label={t("updateCheckChannel")}
                  value={channel}
                  disabled={!enabled}
                  onChange={setChannel}
                  options={[
                    { value: "stable", label: t("updateChannelStable") },
                    { value: "beta", label: t("updateChannelBeta") },
                  ]}
                />
              }
            />
          </Fieldset>
          <div className="console-card console-card-pad space-y-3">
            {availableUpdate && (
              <>
                <div className="rounded-md border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/10 px-3 py-2 text-sm">
                  {t("updateAvailableBanner", {
                    version: availableUpdate.latestVersion,
                    channel: availableUpdate.channel,
                  })}
                </div>
                <UpdateAvailableGuidance
                  currentVersion={availableUpdate.currentVersion}
                  latestVersion={availableUpdate.latestVersion}
                />
                <BackupUpdateGate backup={backup} update={availableUpdate} />
              </>
            )}
            {checkFailed && (
              <div
                role="status"
                className="rounded-md border border-[var(--state-danger)]/45 bg-[var(--state-danger)]/10 px-3 py-2 text-sm"
              >
                {t("updateStatusUnavailableNotice")}
              </div>
            )}
            <ControlRow
              label="updateStatusState"
              control={<StatusChip tone={display.tone}>{t(display.label)}</StatusChip>}
            />
            <ControlRow
              label="updateStatusCurrent"
              control={
                <span className="console-mono">
                  {status.data?.currentVersion || t("updateVersionUnknown")}
                </span>
              }
            />
            <ControlRow
              label="updateStatusLatest"
              control={<span className="console-mono">{latest}</span>}
            />
            <p className="m-0 text-[12px] leading-snug text-muted-foreground">
              {t("updateAwarenessDisclosure")}
            </p>
          </div>
          <Button type="submit">{t("updateAwarenessSave")}</Button>
        </form>
      )}
    </Section>
  );
}

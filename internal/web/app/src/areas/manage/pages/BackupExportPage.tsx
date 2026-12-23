import { useCallback, useEffect, useRef, useState } from "react";
import { withAdminEpoch } from "@/areas/console/adminEpoch";
import {
  CollapsibleCard,
  EmptyLine,
  ErrorLine,
  ErrorState,
  HelpTip,
  ManageSection,
  ManageTable,
  PathPickerField,
  StatusBadge,
  StatusChip,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { ApiError } from "@/lib/api";
import {
  cancelStagedRestore,
  fetchBackupHistory,
  fetchMetadataExport,
  fetchStagedRestore,
  inspectBackup,
  runBackup,
  stageRestore,
  verifyBackup,
} from "@/lib/graphql";
import type {
  BackupContentsInfo,
  BackupHistoryEntry,
  MetadataExportInfo,
  StagedRestoreInfo,
} from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { formatDateTime } from "../lib/schedule";
import { BackupKeySection } from "./BackupKeySection";
import { BackupOpsSection } from "./BackupOpsSection";

// Backup panel (MIGREV-3 / ADR-0077 dec. 2-3): the standalone Manage Backup page.
// It surfaces the MIGREV-1 backend in-app —
//   1. Run backup: run a database backup to a server-side destination; the
//      mutation returns the written manifest path (the newly published set).
//   2. History: the run record of every set under the destination
//      (backupHistory), each with its size and confined integrity verify state;
//      a per-row Verify re-runs verifyBackup and shows a pass/fail result.
//   3. Manifest detail: the selected set's manifest path and the binding
//      "Recovery Keys are NOT in this backup" exclusion callout.
//   4. Restore: the admin opens the selected encrypted set with its backup key,
//      sees what it holds and its versions, and stages it (CORE-1720). The next
//      server start applies it before the store opens and keeps the previous
//      data as a rollback copy, so the Console never overwrites a live database.
//      The offline restore CLI stays documented below it.
//   5. Metadata export: the reveal-filtered portability export, downloaded JSON.
// Above them, while the bootstrap backup key is unsaved, BackupKeySection lets
// the owner reveal and confirm it (CORE-2032), and BackupOpsSection carries the
// failure banners, recovery evidence, restore drill and update gate (CORE-0778).
// The backend backupHistory/verifyBackup return only a sanitized pass/fail and a
// reason — never a checksum of an arbitrary server file — so this page derives
// its verify states from `valid` + `error`, not from client-computed hashes.

// The manifest file name inside a published set (store.backupManifestBasename).
const MANIFEST_BASENAME = "manifest.json";
// The encrypted envelope inside a published set (store.backupEnvelopeBasename).
const ENVELOPE_BASENAME = "set.bbk";

// The event-handler reads on this page (backupHistory, metadataExport) compose
// the same two boundaries the common Console fetch path composes in
// areas/console/useAsync.beginRequest: the component's own lifetime plus the
// Admin-Session epoch (areas/console/adminEpoch — expiry, lock, Profile
// switch; published by AdminGate, cleared/aborted the way lib/session.tsx
// handles identity-epoch transitions). A response that lands after either
// boundary is prior-epoch work: its AbortSignal has fired, the transport is
// aborted, and no state write lands. Outside the Console (the Manage route),
// no Admin epoch is published and withAdminEpoch is a pass-through.
function useEpochRequest() {
  const epoch = useRef(0);
  const request = useRef<AbortController | null>(null);
  useEffect(
    () => () => {
      // Unmount is a boundary: abort the in-flight transport and advance the
      // epoch so a settled response cannot write to the unmounted component.
      request.current?.abort();
      epoch.current++;
    },
    [],
  );
  return useCallback(() => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const started = ++epoch.current;
    const signal = withAdminEpoch(controller.signal);
    const current = () => epoch.current === started && !signal.aborted;
    return { current, signal };
  }, []);
}

function isEncryptedSet(entry: BackupHistoryEntry): boolean {
  return (
    Boolean(entry.keyFingerprint) || entry.keyState === "current" || entry.keyState === "archived"
  );
}

function manifestPath(entry: BackupHistoryEntry): string {
  return `${entry.directory}/${isEncryptedSet(entry) ? ENVELOPE_BASENAME : MANIFEST_BASENAME}`;
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const exp = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / 1024 ** exp;
  const text = exp === 0 ? String(value) : value.toFixed(1);
  return `${text} ${units[exp]}`;
}

export function BackupExportPage() {
  // The backup destination is shared: the run form writes to it, and the
  // history + manifest detail read the sets published under it.
  const [dest, setDest] = useState("");
  const [entries, setEntries] = useState<BackupHistoryEntry[]>([]);
  const [selected, setSelected] = useState<BackupHistoryEntry | null>(null);
  const [statusRefresh, setStatusRefresh] = useState(0);

  return (
    <div className="space-y-4">
      <BackupKeySection />
      <BackupOpsSection
        envelope={selected ? `${selected.directory}/${ENVELOPE_BASENAME}` : ""}
        setName={selected ? setLabel(selected.directory) : ""}
        statusRefresh={statusRefresh}
      />
      <BackupHistorySection
        dest={dest}
        setDest={setDest}
        entries={entries}
        setEntries={setEntries}
        selected={selected}
        setSelected={setSelected}
        onStatusChanged={() => setStatusRefresh((n) => n + 1)}
      />
      <ManifestSection key={selected?.directory ?? "none"} selected={selected} />
      <RestoreSection selected={selected} />
      <ExportSection />
    </div>
  );
}

function BackupHistorySection({
  dest,
  setDest,
  entries,
  setEntries,
  selected,
  setSelected,
  onStatusChanged,
}: {
  dest: string;
  setDest: (v: string) => void;
  entries: BackupHistoryEntry[];
  setEntries: (v: BackupHistoryEntry[]) => void;
  selected: BackupHistoryEntry | null;
  setSelected: (v: BackupHistoryEntry | null) => void;
  onStatusChanged: () => void;
}) {
  const t = useT();
  const [loading, setLoading] = useState(false);
  const [running, setRunning] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  // Per-row fresh verify result keyed by set directory; the row's own state
  // (valid/error) is the last verify — this is the operator-triggered re-check.
  const [verifying, setVerifying] = useState<string | null>(null);
  const [verifyResult, setVerifyResult] = useState<{
    directory: string;
    ok: boolean;
    error?: string;
  } | null>(null);

  const beginRequest = useEpochRequest();

  const loadHistory = useCallback(async () => {
    const trimmed = dest.trim();
    if (!trimmed) {
      setError(t("backupHistoryNeedDest"));
      return;
    }
    const { current, signal } = beginRequest();
    setLoadFailed(false);
    setError("");
    setLoading(true);
    try {
      const next = await fetchBackupHistory(trimmed, signal);
      if (!current()) return;
      setEntries(next);
      setLoaded(true);
      // Drop a stale selection that is no longer in the destination.
      if (selected && !next.some((e) => e.directory === selected.directory)) {
        setSelected(null);
      }
    } catch {
      if (!current()) return;
      setLoadFailed(true);
    } finally {
      if (current()) setLoading(false);
    }
  }, [beginRequest, dest, selected, setEntries, setSelected, t]);

  const onRun = async () => {
    const trimmed = dest.trim();
    if (!trimmed) {
      setError(t("backupNeedDest"));
      return;
    }
    setError("");
    setRunning(true);
    try {
      await runBackup(trimmed);
      onStatusChanged();
      // Reload so the newly published set appears in the run record.
      await loadHistory();
    } catch {
      setError(t("backupFailed"));
    } finally {
      setRunning(false);
    }
  };

  const onVerify = async (entry: BackupHistoryEntry) => {
    setError("");
    setVerifying(entry.directory);
    setVerifyResult(null);
    try {
      const result = await verifyBackup(manifestPath(entry));
      setVerifyResult({
        directory: entry.directory,
        ok: result.ok,
        error: result.error,
      });
      // Reflect the fresh verify state in the row.
      setEntries(
        entries.map((e) =>
          e.directory === entry.directory ? { ...e, valid: result.ok, error: result.error } : e,
        ),
      );
      onStatusChanged();
    } catch {
      setError(t("backupHistoryUnavailable"));
    } finally {
      setVerifying(null);
    }
  };

  return (
    <ManageSection
      title={t("backupHistoryHeading")}
      lead={t("backupHistoryLead")}
      actions={
        loaded ? (
          <StatusBadge state="neutral">
            {t("backupHistoryCount", { count: entries.length })}
          </StatusBadge>
        ) : undefined
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-end gap-3">
          <PathPickerField
            id="backup-dest"
            label={t("backupDestLabel")}
            role="backupDestination"
            value={dest}
            placeholder={t("backupDestPlaceholder")}
            onChange={setDest}
            className="min-w-0 grow basis-full sm:basis-64"
          />
          <HelpTip label={t("backupDestLabel")} text="backupDestTip" />
          <Button
            type="button"
            variant="outline"
            onClick={loadHistory}
            disabled={loading || !dest.trim()}
          >
            {loading ? t("backupHistoryLoading") : t("backupHistoryLoad")}
          </Button>
          <Button type="button" onClick={onRun} disabled={running || !dest.trim()}>
            {running ? t("backupRunning") : t("backupRun")}
          </Button>
        </div>

        {loaded &&
          (entries.length === 0 ? (
            <EmptyLine message={t("backupHistoryEmpty")} />
          ) : (
            <ManageTable>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("backupColSet")}</TableHead>
                  <TableHead>{t("backupColCaptured")}</TableHead>
                  <TableHead className="text-right">{t("backupColSize")}</TableHead>
                  <TableHead>{t("backupColVerify")}</TableHead>
                  <TableHead>{t("backupColKey")}</TableHead>
                  <TableHead className="text-right">{t("backupVerifyAction")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading ? (
                  <TableSkeletonRows columns={6} />
                ) : (
                  entries.map((entry) => (
                    <TableRow
                      key={entry.directory}
                      data-selected={selected?.directory === entry.directory || undefined}
                      className="cursor-pointer"
                      onClick={() => setSelected(entry)}
                    >
                      <TableCell className="manage-cell-num break-all">
                        {setLabel(entry.directory)}
                      </TableCell>
                      <TableCell className="manage-cell-num">
                        {formatDateTime(entry.createdAt)}
                      </TableCell>
                      <TableCell className="manage-cell-num text-right">
                        {formatBytes(entry.sizeBytes)}
                      </TableCell>
                      <TableCell>
                        <VerifyState entry={entry} />
                      </TableCell>
                      <TableCell
                        className="manage-cell-num"
                        data-key-state={entry.keyState || undefined}
                      >
                        <KeyLabel entry={entry} />
                      </TableCell>
                      <TableCell className="text-right">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={verifying === entry.directory}
                          onClick={(e) => {
                            e.stopPropagation();
                            void onVerify(entry);
                          }}
                        >
                          {verifying === entry.directory
                            ? t("backupVerifyRunning")
                            : t("backupVerifyAction")}
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </ManageTable>
          ))}

        {verifyResult && (
          <div
            role="status"
            className={
              verifyResult.ok
                ? "rounded-md border border-[var(--state-success,var(--state-direct))]/40 bg-[var(--state-success,var(--state-direct))]/5 px-3 py-2 text-sm"
                : "rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
            }
          >
            <span className="font-medium">{setLabel(verifyResult.directory)}: </span>
            {verifyResult.ok ? t("backupVerifyPassBanner") : t("backupVerifyFailBanner")}
            {!verifyResult.ok && verifyResult.error && (
              <span className="block break-all text-muted-foreground">{verifyResult.error}</span>
            )}
          </div>
        )}

        {loadFailed && (
          <ErrorState message="backupHistoryUnavailable" onRetry={() => void loadHistory()} />
        )}
        <ErrorLine message={error} />
      </div>
    </ManageSection>
  );
}

// The last path segment of a set directory is its human-facing set id.
function setLabel(directory: string): string {
  const parts = directory.split("/").filter(Boolean);
  return parts.length > 0 ? parts[parts.length - 1] : directory;
}

// Derive the row's verify chip from the confined integrity result: valid sets
// are Verified (green); an invalid set with a reason Failed (red).
function VerifyState({ entry }: { entry: BackupHistoryEntry }) {
  const t = useT();
  if (entry.valid) {
    return <StatusChip tone="green">{t("backupVerified")}</StatusChip>;
  }
  if (entry.error) {
    return <StatusChip tone="red">{t("backupVerifyFailed")}</StatusChip>;
  }
  return <StatusChip tone="neutral">{t("backupVerifyNotRun")}</StatusChip>;
}

// The History "Key" column (BKUP-14): the wrap key a set was sealed to, marked
// archived when it is not the data directory's current key.
function KeyLabel({ entry }: { entry: BackupHistoryEntry }) {
  const t = useT();
  const fingerprint = entry.keyFingerprint ?? "";
  if (!fingerprint) {
    return <>{t(entry.valid ? "backupKeyNone" : "backupKeyUnknown")}</>;
  }
  if (entry.keyState === "archived") return <>{t("backupKeyArchived", { fingerprint })}</>;
  if (entry.keyState === "current") return <>{t("backupKeyCurrent", { fingerprint })}</>;
  return <>{t("backupKeyUnknownState", { fingerprint })}</>;
}

// ManifestSection: the selected set's manifest path plus the binding ADR-0077
// Recovery-Keys exclusion callout. The store never surfaces per-file hashes to
// clients (that lives on the confined verify path), so this stays to what the
// wire exposes: the manifest path, capture time, and the exclusion contract.
function ManifestSection({ selected }: { selected: BackupHistoryEntry | null }) {
  const t = useT();

  return (
    <ManageSection
      title={t("backupManifestHeading")}
      lead={t("backupManifestLead")}
      collapsible
      defaultOpen={selected !== null}
      actions={
        selected ? (
          <StatusBadge state={selected.valid ? "green" : "red"}>
            {selected.valid ? t("backupVerified") : t("backupVerifyFailed")}
          </StatusBadge>
        ) : undefined
      }
    >
      {!selected ? (
        <EmptyLine message={t("backupManifestNone")} />
      ) : (
        <div className="space-y-3">
          <div className="space-y-1">
            <Label>{t("backupManifestPathLabel")}</Label>
            <p className="manage-cell-num break-all rounded-md border bg-muted/40 px-3 py-2 text-sm">
              {manifestPath(selected)}
            </p>
            <p className="text-sm text-muted-foreground">
              {formatDateTime(selected.createdAt)} · {formatBytes(selected.sizeBytes)}
            </p>
          </div>

          {/* Binding ADR-0077 callout: Recovery Keys are excluded by design. */}
          <div className="rounded-md border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/5 px-3 py-3">
            <p className="flex items-center gap-2 text-sm font-semibold">
              <span
                className="inline-block h-2 w-2 rounded-full bg-[var(--state-warning)]"
                aria-hidden
              />
              {t("backupKeysCalloutTitle")}
            </p>
            <p className="mt-1 text-sm text-muted-foreground">{t("backupKeysCalloutBody")}</p>
          </div>
        </div>
      )}
    </ManageSection>
  );
}

// RestoreSection: stage a console restore of the selected set (CORE-1720), with
// the offline restore CLI kept below as the alternative. Neither path writes
// over a live database: a staged restore applies on the next start, before the
// store opens.
function RestoreSection({ selected }: { selected: BackupHistoryEntry | null }) {
  const t = useT();

  return (
    <ManageSection title={t("backupRestoreHeading")} lead={t("backupRestoreLead")}>
      <div id="restore" className="space-y-4" tabIndex={-1}>
        <StagedRestorePanel selected={selected} />
        <CollapsibleCard
          flush
          level={3}
          className="is-row"
          title={t("stagedRestoreOfflineHeading")}
        >
          <div className="space-y-3">
            <ol className="list-decimal space-y-2 pl-5 text-sm text-muted-foreground">
              <li>{t("backupRestoreStepStop")}</li>
              <li>{t("backupRestoreStepChoose")}</li>
              <li>{t("backupRestoreStepRun")}</li>
              <li>{t("backupRestoreStepStart")}</li>
            </ol>
            <p className="manage-cell-num break-all rounded-md border bg-muted/40 px-3 py-2 text-sm">
              beamfall restore --manifest /path/to/backup/manifest.json --data-dir /var/lib/beamfall
            </p>
            <p className="text-sm text-muted-foreground">{t("backupRestoreSafety")}</p>
            <p className="text-sm text-muted-foreground">
              {t("backupRestoreNote")}
              <a
                href={t("backupRestoreNoteDocHref")}
                target="_blank"
                rel="noreferrer"
                className="underline"
              >
                {t("backupRestoreNoteDocLabel")}
              </a>
              {t("backupRestoreNoteAfterDoc")}
            </p>
          </div>
        </CollapsibleCard>
      </div>
    </ManageSection>
  );
}

// A refusal from the server (wrong key, newer schema, identity conflict) is
// admin-safe text; anything else falls back to the page's own copy.
function refusalMessage(err: unknown, fallback: string): string {
  return err instanceof ApiError && err.message ? err.message : fallback;
}

// StagedRestorePanel: inspect the selected set with its backup key, stage it
// for the next start, or cancel the staged one. The key lives only in this
// input and the two mutation calls; it is cleared once a restore is staged.
function StagedRestorePanel({ selected }: { selected: BackupHistoryEntry | null }) {
  const t = useT();
  const [status, setStatus] = useState<StagedRestoreInfo | null>(null);
  const [backupKey, setBackupKey] = useState("");
  const [contents, setContents] = useState<BackupContentsInfo | null>(null);
  const [inspectedFor, setInspectedFor] = useState("");
  const [replaceIdentity, setReplaceIdentity] = useState(false);
  const [busy, setBusy] = useState<"" | "inspect" | "stage" | "cancel">("");
  const [error, setError] = useState("");
  const beginRequest = useEpochRequest();

  const envelope = selected ? `${selected.directory}/${ENVELOPE_BASENAME}` : "";

  useEffect(() => {
    const { current, signal } = beginRequest();
    fetchStagedRestore(signal)
      .then((next) => {
        if (current()) setStatus(next);
      })
      .catch(() => {
        if (current()) setError(t("stagedRestoreUnavailable"));
      });
  }, [beginRequest, t]);

  const onInspect = async () => {
    setError("");
    setContents(null);
    setBusy("inspect");
    try {
      const next = await inspectBackup(envelope, backupKey);
      setContents(next);
      setInspectedFor(envelope);
    } catch (err) {
      setError(refusalMessage(err, t("stagedRestoreFailed")));
    } finally {
      setBusy("");
    }
  };

  const onStage = async () => {
    setError("");
    setBusy("stage");
    try {
      const next = await stageRestore(envelope, backupKey, replaceIdentity);
      setStatus(next);
      setBackupKey("");
      setContents(null);
    } catch (err) {
      setError(refusalMessage(err, t("stagedRestoreFailed")));
    } finally {
      setBusy("");
    }
  };

  const onCancel = async () => {
    setError("");
    setBusy("cancel");
    try {
      await cancelStagedRestore();
      setStatus(status ? { ...status, staged: false, contents: null } : status);
    } catch (err) {
      setError(refusalMessage(err, t("stagedRestoreFailed")));
    } finally {
      setBusy("");
    }
  };

  const shown = contents && inspectedFor === envelope ? contents : null;
  const last = status?.lastResult;

  return (
    <div className="space-y-3">
      <div className="space-y-1">
        <h3 className="text-sm font-semibold">{t("stagedRestoreHeading")}</h3>
        <p className="text-sm text-muted-foreground">{t("stagedRestoreLead")}</p>
      </div>

      {last && (
        <div
          role="status"
          className={
            last.ok
              ? "rounded-md border border-[var(--state-success,var(--state-direct))]/40 bg-[var(--state-success,var(--state-direct))]/5 px-3 py-2 text-sm"
              : "rounded-md border border-destructive/40 bg-destructive/5 px-3 py-2 text-sm"
          }
        >
          {last.ok
            ? t("stagedRestoreLastOK", {
                time: formatDateTime(last.backupCreatedAt),
                path: last.rollbackCopy,
              })
            : t("stagedRestoreLastFailed", { error: last.error })}
        </div>
      )}

      {status?.staged ? (
        <div className="space-y-2 rounded-md border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/5 px-3 py-3">
          <p className="text-sm font-semibold">{t("stagedRestoreStagedTitle")}</p>
          <p className="break-all text-sm text-muted-foreground">
            {t("stagedRestoreStagedBody", {
              set: setLabel(status.envelope.replace(`/${ENVELOPE_BASENAME}`, "")),
              time: formatDateTime(status.stagedAt),
            })}
          </p>
          {status.replaceIdentity && (
            <p className="text-sm text-muted-foreground">{t("stagedRestoreStagedReplaces")}</p>
          )}
          {status.contents && <BackupContents contents={status.contents} />}
          <Button type="button" variant="outline" onClick={onCancel} disabled={busy !== ""}>
            {busy === "cancel" ? t("stagedRestoreCanceling") : t("stagedRestoreCancel")}
          </Button>
        </div>
      ) : !selected ? (
        <EmptyLine message={t("stagedRestorePickSet")} />
      ) : (
        <div className="space-y-3">
          <p className="text-sm">
            <span className="text-muted-foreground">{t("stagedRestoreSetLabel")}: </span>
            <span className="manage-cell-num">{setLabel(selected.directory)}</span>
          </p>
          <div className="flex flex-wrap items-end gap-3">
            <div className="min-w-0 grow basis-full space-y-1 sm:basis-56">
              <Label htmlFor="staged-restore-key">{t("stagedRestoreKeyLabel")}</Label>
              <Input
                id="staged-restore-key"
                type="password"
                value={backupKey}
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => setBackupKey(e.target.value)}
              />
              <p className="text-xs text-muted-foreground">{t("stagedRestoreKeyHint")}</p>
            </div>
            <Button
              type="button"
              variant="outline"
              onClick={onInspect}
              disabled={busy !== "" || !backupKey.trim()}
            >
              {busy === "inspect" ? t("stagedRestoreInspecting") : t("stagedRestoreInspect")}
            </Button>
          </div>
          {shown && (
            <>
              <BackupContents contents={shown} />
              {shown.compatible && (
                <div className="space-y-3">
                  {/* The help button sits outside the label so opening it does not tick the box. */}
                  <div className="flex items-center gap-2 text-sm">
                    <label className="flex items-center gap-2">
                      <Checkbox
                        checked={replaceIdentity}
                        onCheckedChange={(checked) => setReplaceIdentity(checked === true)}
                      />
                      {t("stagedRestoreReplaceIdentity")}
                    </label>
                    <HelpTip
                      label={t("stagedRestoreReplaceIdentity")}
                      text="stagedRestoreReplaceIdentityTip"
                    />
                  </div>
                  <ConfirmButton
                    variant="default"
                    onConfirm={onStage}
                    disabled={busy !== "" || !backupKey.trim()}
                    label={busy === "stage" ? t("stagedRestoreStaging") : t("stagedRestoreStage")}
                    actionLabel={t("stagedRestoreStage")}
                    confirm="stagedRestoreStageConfirm"
                  />
                </div>
              )}
            </>
          )}
        </div>
      )}

      <ErrorLine message={error} />
    </div>
  );
}

// BackupContents: what a set holds, its versions against what this server
// supports, and whether it can be restored here.
function BackupContents({ contents }: { contents: BackupContentsInfo }) {
  const t = useT();
  return (
    <div className="space-y-2">
      <dl className="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1 text-sm">
        <dt className="text-muted-foreground">{t("stagedRestoreCreatedLabel")}</dt>
        <dd className="manage-cell-num">{formatDateTime(contents.createdAt)}</dd>
        {contents.reason && (
          <>
            <dt className="text-muted-foreground">{t("stagedRestoreReasonLabel")}</dt>
            <dd>{contents.reason}</dd>
          </>
        )}
        <dt className="text-muted-foreground">{t("stagedRestoreFormatLabel")}</dt>
        <dd className="manage-cell-num">
          {t("stagedRestoreFormatValue", {
            version: contents.restoreInstructionsVersion,
            supported: contents.supportedRestoreInstructionsVersion,
          })}
        </dd>
        <dt className="text-muted-foreground">{t("stagedRestoreLibraryRootsLabel")}</dt>
        <dd className="manage-cell-num">{contents.libraryRootCount}</dd>
        <dt className="text-muted-foreground">{t("stagedRestoreFilesLabel")}</dt>
        <dd className="break-all">
          {contents.operationalFiles.length > 0
            ? contents.operationalFiles.join(", ")
            : t("stagedRestoreFilesNone")}
        </dd>
      </dl>
      <ManageTable>
        <TableHeader>
          <TableRow>
            <TableHead>{t("stagedRestoreColDatabase")}</TableHead>
            <TableHead className="text-right">{t("stagedRestoreColSchema")}</TableHead>
            <TableHead className="text-right">{t("stagedRestoreColSupported")}</TableHead>
            <TableHead className="text-right">{t("stagedRestoreColSize")}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {contents.databases.map((db) => (
            <TableRow key={db.name}>
              <TableCell className="manage-cell-num">{db.name}</TableCell>
              <TableCell className="manage-cell-num text-right">{db.schemaVersion}</TableCell>
              <TableCell className="manage-cell-num text-right">
                {db.supportedSchemaVersion}
              </TableCell>
              <TableCell className="manage-cell-num text-right">
                {formatBytes(db.sizeBytes)}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </ManageTable>
      {contents.compatible ? (
        <StatusChip tone="green">{t("stagedRestoreCompatible")}</StatusChip>
      ) : (
        <div className="space-y-1">
          <StatusChip tone="red">{t("stagedRestoreIncompatible")}</StatusChip>
          <p className="break-all text-sm text-muted-foreground">{contents.refusal}</p>
        </div>
      )}
    </div>
  );
}

function ExportSection() {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [exportData, setExportData] = useState<MetadataExportInfo | null>(null);
  const [error, setError] = useState("");

  const beginRequest = useEpochRequest();

  const onGenerate = async () => {
    const { current, signal } = beginRequest();
    setError("");
    setBusy(true);
    try {
      const next = await fetchMetadataExport(signal);
      if (!current()) return;
      setExportData(next);
    } catch {
      if (!current()) return;
      setError(t("exportFailed"));
    } finally {
      if (current()) setBusy(false);
    }
  };

  // Download the verbatim export payload as a JSON file. Object URL is revoked
  // after the click so the blob does not leak.
  const onDownload = () => {
    if (!exportData) return;
    const blob = new Blob([JSON.stringify(exportData, null, 2)], {
      type: "application/json",
    });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `beamfall-metadata-${exportData.exportedAt || "export"}.json`;
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <ManageSection
      title={t("exportHeading")}
      lead={t("exportLead")}
      collapsible
      defaultOpen={error !== "" || exportData !== null}
      actions={
        exportData ? (
          <StatusBadge state="neutral">
            {t("exportSchema")} {exportData.schema}
          </StatusBadge>
        ) : undefined
      }
    >
      <div className="space-y-3">
        {exportData && (
          <>
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <Stat label={t("exportLibrariesCount")} value={exportData.libraries.length} />
              <Stat label={t("exportMediaCount")} value={exportData.media.length} />
              <Stat label={t("exportCollectionsCount")} value={exportData.collections.length} />
            </div>
            <p className="text-sm text-muted-foreground">
              {t("exportExportedAt")} {formatDateTime(exportData.exportedAt)}
            </p>
          </>
        )}

        <div className="flex flex-wrap items-center gap-3">
          <Button type="button" variant="outline" onClick={onGenerate} disabled={busy}>
            {busy ? t("exportGenerating") : t("exportGenerate")}
          </Button>
          <Button type="button" onClick={onDownload} disabled={!exportData}>
            {t("exportDownload")}
          </Button>
        </div>

        <ErrorLine message={error} />
      </div>
    </ManageSection>
  );
}

function Stat({ label, value }: { label: string; value: number }) {
  return (
    <div className="rounded-md border bg-muted/40 px-3 py-2">
      <div className="manage-cell-num text-lg font-semibold">{value}</div>
      <div className="text-xs text-muted-foreground">{label}</div>
    </div>
  );
}

import { ArrowLeft, ArrowRight, FileCode2, Lock, Unlock } from "lucide-react";
import { StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import type {
  CompanionSidecarInfo,
  DiskTagEntryInfo,
  FileManagementSpec,
  TagWritebackMode,
} from "@/lib/graphql";

export interface DualTruthFieldValues {
  title: string;
  sortTitle: string;
  year: string;
  summary: string;
}

export interface DualTruthInspectorProps {
  values: DualTruthFieldValues;
  onChange: (field: keyof DualTruthFieldValues, value: string) => void;
  isLocked: (field: string) => boolean;
  onToggleLock: (field: string) => void | Promise<void>;
  diskTags?: DiskTagEntryInfo[];
  sidecars?: CompanionSidecarInfo[];
  storageBacked?: boolean;
  fileManagementSpec?: FileManagementSpec | null;
  writebackMode?: TagWritebackMode;
  busy?: boolean;
  onSave: () => void | Promise<void>;
  onSyncFromDisk?: (field?: string) => void | Promise<void>;
  onSyncToDisk?: (field?: string) => void | Promise<void>;
}

const CORE_FIELDS: Array<{
  key: keyof DualTruthFieldValues;
  label: string;
  multiline?: boolean;
  inputId: string;
}> = [
  { key: "title", label: "Display title", inputId: "insp-title" },
  { key: "sortTitle", label: "Sort title", inputId: "insp-sort" },
  { key: "year", label: "Year", inputId: "insp-year" },
  { key: "summary", label: "Overview", multiline: true, inputId: "insp-summary" },
];

function normalizeExtBadge(ext: string): string {
  return ext.replace(/^\./, "").toUpperCase();
}

export function DualTruthInspector({
  values,
  onChange,
  isLocked,
  onToggleLock,
  diskTags = [],
  sidecars = [],
  storageBacked: storageAvailable = false,
  fileManagementSpec,
  writebackMode = "off",
  busy = false,
  onSave,
  onSyncFromDisk,
  onSyncToDisk,
}: DualTruthInspectorProps) {
  const diskByField = new Map<string, DiskTagEntryInfo>();
  for (const entry of diskTags) {
    diskByField.set(entry.field, entry);
  }

  const extraDiskTags = diskTags.filter((entry) => !CORE_FIELDS.some((f) => f.key === entry.field));

  const hasDrift = diskTags.some((entry) => entry.drifted);
  const storageBacked =
    storageAvailable &&
    fileManagementSpec?.storageBacked === true &&
    Array.isArray(fileManagementSpec.capabilities) &&
    fileManagementSpec.capabilities.includes("manage.files.browse");
  const writebackSupported =
    storageBacked &&
    fileManagementSpec.tagWriteback?.supported === true &&
    (fileManagementSpec.capabilities.includes("manage.files.tags.embedded") ||
      fileManagementSpec.capabilities.includes("manage.files.sidecars")) &&
    writebackMode === "manual-only";

  // Group companion sidecars by normalized extension (e.g. CDG, LRC, NFO, SRT, XMP, FUNSCRIPT).
  const sidecarGroups = new Map<string, CompanionSidecarInfo[]>();
  for (const sc of sidecars) {
    const key = normalizeExtBadge(sc.ext || sc.kind || "FILE");
    const list = sidecarGroups.get(key) ?? [];
    list.push(sc);
    sidecarGroups.set(key, list);
  }

  return (
    <div className="space-y-3 text-xs" data-testid="dual-truth-inspector">
      {storageBacked && diskTags.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-1.5 rounded border bg-muted/30 px-2 py-1.5">
          <div className="flex items-center gap-1.5">
            <span className="font-semibold">Catalog vs. Disk</span>
            {hasDrift ? (
              <StatusBadge state="amber">Tag drift</StatusBadge>
            ) : (
              <StatusBadge state="green">In sync</StatusBadge>
            )}
          </div>
          <div className="flex items-center gap-1">
            {onSyncFromDisk && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void onSyncFromDisk()}
                className="h-6 px-2 text-xs"
                title="Read all tags from disk into catalog"
              >
                <ArrowLeft className="mr-1 h-3 w-3" />
                Read all
              </Button>
            )}
            {onSyncToDisk && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy || !writebackSupported}
                onClick={() => void onSyncToDisk()}
                className="h-6 px-2 text-xs"
                title={
                  writebackSupported
                    ? "Write catalog tags to disk"
                    : "On-disk tag writeback is disabled or unsupported for this library"
                }
              >
                Write all
                <ArrowRight className="ml-1 h-3 w-3" />
              </Button>
            )}
          </div>
        </div>
      )}

      <div className="space-y-2.5">
        {CORE_FIELDS.map((field) => {
          const diskEntry = storageBacked ? diskByField.get(field.key) : undefined;
          const drifted = Boolean(diskEntry?.drifted);
          const locked = isLocked(field.key);
          const canWriteField =
            writebackSupported && (diskEntry ? diskEntry.writable !== false : true);

          return (
            <div
              key={field.key}
              data-testid={`dual-truth-field-${field.key}`}
              data-drifted={drifted ? "true" : "false"}
              className={`space-y-1 rounded p-1.5 ${
                drifted ? "border border-[var(--state-warn)] bg-[var(--state-warn)]/10" : ""
              }`}
            >
              <div className="flex items-center justify-between gap-1">
                <div className="flex items-center gap-1.5">
                  <Label htmlFor={field.inputId}>{field.label}</Label>
                  {drifted && <StatusBadge state="amber">Drift</StatusBadge>}
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  aria-label={`${locked ? "Unlock" : "Lock"} ${field.label}`}
                  onClick={() => void onToggleLock(field.key)}
                  className="h-6 px-1.5"
                >
                  {locked ? <Lock className="h-3 w-3" /> : <Unlock className="h-3 w-3" />}
                </Button>
              </div>

              {field.multiline ? (
                <Textarea
                  id={field.inputId}
                  rows={3}
                  value={values[field.key]}
                  onChange={(e) => onChange(field.key, e.target.value)}
                />
              ) : (
                <Input
                  id={field.inputId}
                  value={values[field.key]}
                  onChange={(e) => onChange(field.key, e.target.value)}
                />
              )}

              {diskEntry && (
                <div className="flex flex-wrap items-center justify-between gap-1 pt-0.5 text-xs">
                  <span className="min-w-0 truncate text-muted-foreground">
                    Disk{diskEntry.source ? ` (${diskEntry.source})` : ""}:{" "}
                    <span className="font-mono text-foreground">{diskEntry.diskValue || "—"}</span>
                  </span>
                  <div className="flex items-center gap-1">
                    {onSyncFromDisk && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        aria-label={`Read ${field.key} from disk`}
                        onClick={() => void onSyncFromDisk(field.key)}
                        className="h-6 px-1.5 text-xs"
                      >
                        ← Read
                      </Button>
                    )}
                    {onSyncToDisk && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={busy || !canWriteField}
                        aria-label={`Write ${field.key} to disk`}
                        onClick={() => void onSyncToDisk(field.key)}
                        className="h-6 px-1.5 text-xs"
                      >
                        → Write
                      </Button>
                    )}
                  </div>
                </div>
              )}
            </div>
          );
        })}

        {storageBacked && extraDiskTags.length > 0 && (
          <div className="space-y-1.5 border-t pt-2">
            <div className="font-semibold text-muted-foreground">Additional on-disk tags</div>
            {extraDiskTags.map((entry) => (
              <div
                key={entry.field}
                data-testid={`dual-truth-extra-${entry.field}`}
                data-drifted={entry.drifted ? "true" : "false"}
                className={`space-y-1 rounded border p-1.5 ${
                  entry.drifted ? "border-[var(--state-warn)] bg-[var(--state-warn)]/10" : ""
                }`}
              >
                <div className="flex items-center justify-between gap-1">
                  <span className="font-medium">{entry.field}</span>
                  {entry.drifted && <StatusBadge state="amber">Drift</StatusBadge>}
                </div>
                <div className="flex flex-col gap-0.5 text-muted-foreground">
                  <span>
                    Catalog: <span className="text-foreground">{entry.catalogValue || "—"}</span>
                  </span>
                  <span>
                    Disk:{" "}
                    <span className="font-mono text-foreground">{entry.diskValue || "—"}</span>
                  </span>
                </div>
                <div className="flex items-center gap-1">
                  {onSyncFromDisk && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      aria-label={`Read ${entry.field} from disk`}
                      onClick={() => void onSyncFromDisk(entry.field)}
                      className="h-6 px-1.5 text-xs"
                    >
                      ← Read
                    </Button>
                  )}
                  {onSyncToDisk && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy || !writebackSupported || entry.writable === false}
                      aria-label={`Write ${entry.field} to disk`}
                      onClick={() => void onSyncToDisk(entry.field)}
                      className="h-6 px-1.5 text-xs"
                    >
                      → Write
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}

        <Button type="button" size="sm" disabled={busy} onClick={() => void onSave()}>
          Save
        </Button>
      </div>

      {/* Grouped Companion Sidecars */}
      {storageBacked && sidecarGroups.size > 0 && (
        <div className="space-y-1.5 border-t pt-3" data-testid="companion-sidecars-section">
          <div className="flex items-center gap-1.5 font-semibold">
            <FileCode2 className="h-3.5 w-3.5" />
            <span>Companion sidecars</span>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {Array.from(sidecarGroups.entries()).map(([extBadge, group]) => (
              <StatusBadge key={extBadge} state="neutral">
                {extBadge}
                {group.length > 1 ? ` ×${group.length}` : ""}
              </StatusBadge>
            ))}
          </div>
          <ul className="space-y-0.5 font-mono text-xs text-muted-foreground">
            {sidecars.map((sc) => (
              <li key={sc.relPath} className="break-all">
                {sc.fileName || sc.relPath}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

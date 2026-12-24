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
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { hasSeparateTagFile, hasTagFormat } from "../../lib/tagFormats";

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
  filePath?: string;
  /** Empty when the server did not compare the file, as it does for large or video files. */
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
  label: StringKey;
  multiline?: boolean;
  inputId: string;
}> = [
  { key: "title", label: "mediaManagerFolderTitle", inputId: "insp-title" },
  { key: "sortTitle", label: "mediaManagerFolderSortTitle", inputId: "insp-sort" },
  { key: "year", label: "itemMetadataYear", inputId: "insp-year" },
  { key: "summary", label: "mediaManagerFolderOverview", multiline: true, inputId: "insp-summary" },
];

function normalizeExtBadge(ext: string): string {
  return ext.replace(/^\./, "").toUpperCase();
}

export function DualTruthInspector({
  values,
  onChange,
  isLocked,
  onToggleLock,
  filePath = "",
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
  const t = useT();
  const diskByField = new Map<string, DiskTagEntryInfo>();
  for (const entry of diskTags) {
    diskByField.set(entry.field, entry);
  }

  const extraDiskTags = diskTags.filter((entry) => !CORE_FIELDS.some((f) => f.key === entry.field));

  const compared = diskTags.length > 0;
  const hasDrift = diskTags.some((entry) => entry.drifted);
  const storageBacked =
    storageAvailable &&
    fileManagementSpec?.storageBacked === true &&
    Array.isArray(fileManagementSpec.capabilities) &&
    fileManagementSpec.capabilities.includes("manage.files.browse");
  const embeddedTags =
    storageBacked && fileManagementSpec.capabilities.includes("manage.files.tags.embedded");
  const writebackAllowed =
    storageBacked &&
    fileManagementSpec.tagWriteback?.supported === true &&
    (embeddedTags || fileManagementSpec.capabilities.includes("manage.files.sidecars")) &&
    writebackMode === "manual-only";
  // Without the embedded capability the server never writes into the media file.
  const separateTagFile = hasSeparateTagFile(fileManagementSpec, filePath, sidecars);
  const writebackSupported = writebackAllowed && (embeddedTags || separateTagFile);
  const writeHint = writebackSupported
    ? embeddedTags
      ? "inspectorWriteAllHint"
      : "inspectorWriteAllSeparateHint"
    : writebackAllowed
      ? "inspectorWriteNoSeparate"
      : "inspectorWriteUnavailable";
  const writeFieldLabel = embeddedTags ? "inspectorWriteField" : "inspectorWriteFieldSeparate";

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
      {storageBacked &&
        (compared || hasTagFormat(fileManagementSpec, filePath) || separateTagFile) && (
          <div className="flex flex-wrap items-center justify-between gap-1.5 rounded border bg-muted/30 px-2 py-1.5">
            <div className="flex items-center gap-1.5">
              <span className="font-semibold">{t("inspectorDiskHeading")}</span>
              {!compared ? (
                <span className="text-muted-foreground">{t("inspectorNotCompared")}</span>
              ) : hasDrift ? (
                <StatusBadge state="amber">{t("inspectorTagDrift")}</StatusBadge>
              ) : (
                <StatusBadge state="green">{t("inspectorInSync")}</StatusBadge>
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
                  title={t("inspectorReadAllHint")}
                >
                  <ArrowLeft className="mr-1 h-3 w-3" />
                  {t("inspectorReadAll")}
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
                  title={t(writeHint)}
                >
                  {t("inspectorWriteAll")}
                  <ArrowRight className="ml-1 h-3 w-3" />
                </Button>
              )}
            </div>
          </div>
        )}

      <div className="space-y-2.5">
        {CORE_FIELDS.map((field) => {
          const label = t(field.label);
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
                  <Label htmlFor={field.inputId}>{label}</Label>
                  {drifted && <StatusBadge state="amber">{t("inspectorDrift")}</StatusBadge>}
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  aria-label={t(locked ? "inspectorUnlockField" : "inspectorLockField", {
                    field: label,
                  })}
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
                    {diskEntry.source
                      ? t("inspectorDiskSource", { source: diskEntry.source })
                      : t("inspectorDisk")}{" "}
                    <span className="font-mono text-foreground">{diskEntry.diskValue || "—"}</span>
                  </span>
                  <div className="flex items-center gap-1">
                    {onSyncFromDisk && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        aria-label={t("inspectorReadField", { field: label })}
                        onClick={() => void onSyncFromDisk(field.key)}
                        className="h-6 px-1.5 text-xs"
                      >
                        {t("inspectorRead")}
                      </Button>
                    )}
                    {onSyncToDisk && (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        disabled={busy || !canWriteField}
                        aria-label={t(writeFieldLabel, { field: label })}
                        onClick={() => void onSyncToDisk(field.key)}
                        className="h-6 px-1.5 text-xs"
                      >
                        {t("inspectorWrite")}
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
            <div className="font-semibold text-muted-foreground">{t("inspectorExtraTags")}</div>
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
                  {entry.drifted && <StatusBadge state="amber">{t("inspectorDrift")}</StatusBadge>}
                </div>
                <div className="flex flex-col gap-0.5 text-muted-foreground">
                  <span>
                    {t("inspectorCatalog")}{" "}
                    <span className="text-foreground">{entry.catalogValue || "—"}</span>
                  </span>
                  <span>
                    {t("inspectorDisk")}{" "}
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
                      aria-label={t("inspectorReadField", { field: entry.field })}
                      onClick={() => void onSyncFromDisk(entry.field)}
                      className="h-6 px-1.5 text-xs"
                    >
                      {t("inspectorRead")}
                    </Button>
                  )}
                  {onSyncToDisk && (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy || !writebackSupported || entry.writable === false}
                      aria-label={t(writeFieldLabel, { field: entry.field })}
                      onClick={() => void onSyncToDisk(entry.field)}
                      className="h-6 px-1.5 text-xs"
                    >
                      {t("inspectorWrite")}
                    </Button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}

        <Button type="button" size="sm" disabled={busy} onClick={() => void onSave()}>
          {t("itemMetadataSave")}
        </Button>
      </div>

      {/* Grouped Companion Sidecars */}
      {storageBacked && sidecarGroups.size > 0 && (
        <div className="space-y-1.5 border-t pt-3" data-testid="companion-sidecars-section">
          <div className="flex items-center gap-1.5 font-semibold">
            <FileCode2 className="h-3.5 w-3.5" />
            <span>{t("inspectorSidecars")}</span>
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

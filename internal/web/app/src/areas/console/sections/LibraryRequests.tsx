import { type FormEvent, useEffect, useState } from "react";
import {
  ControlRow,
  DataTable,
  EmptyState,
  ErrorState,
  Fieldset,
  StatusChip,
  type StatusTone,
} from "@/components/beamfall/workbench";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { TableCell, TableRow } from "@/components/ui/table";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { useT } from "@/lib/i18n";
import {
  fetchConsoleRequestBridge,
  type LibraryRequestInfo,
  type LibraryRequestStatus,
  type RequestBridgeMode,
  saveConsoleRequestBridge,
  syncConsoleRequestBridge,
  testConsoleRequestBridge,
  updateConsoleLibraryRequestStatus,
} from "@/lib/libraryRequests";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

type UiMode = "disabled" | RequestBridgeMode;

const STATUS_TONE: Record<LibraryRequestStatus, StatusTone> = {
  pending: "iris",
  approved: "cyan",
  processing: "amber",
  available: "green",
  declined: "red",
};

const STATUS_LABEL: Record<LibraryRequestStatus, StringKey> = {
  pending: "requestsStatusPending",
  approved: "requestsStatusApproved",
  processing: "requestsStatusProcessing",
  available: "requestsStatusAvailable",
  declined: "requestsStatusDeclined",
};

function errorReason(err: unknown): string {
  return err instanceof Error ? err.message : "";
}

export function LibraryRequests({
  suppressDispatchSurfaces = false,
}: {
  suppressDispatchSurfaces?: boolean;
}) {
  const t = useT();
  const suppressed = suppressDispatchSurfaces || isBeamfallAppStoreHost();
  const { data, loading, failed, setData } = useAsync(fetchConsoleRequestBridge);

  const [uiMode, setUiMode] = useState<UiMode>("disabled");
  const [seerrURL, setSeerrURL] = useState("");
  const [seerrAPIKey, setSeerrAPIKey] = useState("");
  const [autoApprove, setAutoApprove] = useState(false);
  const [hydrated, setHydrated] = useState(false);

  const [saving, setSaving] = useState(false);
  const [saveMessage, setSaveMessage] = useState<{
    tone: "success" | "danger";
    text: string;
  } | null>(null);

  const [testing, setTesting] = useState(false);
  const [testMessage, setTestMessage] = useState<{
    tone: "success" | "danger";
    text: string;
  } | null>(null);

  const [syncing, setSyncing] = useState(false);
  const [syncMessage, setSyncMessage] = useState<{
    tone: "success" | "danger";
    text: string;
  } | null>(null);

  const [updatingId, setUpdatingId] = useState<string | null>(null);

  useEffect(() => {
    if (!data || hydrated) return;
    setUiMode(data.config.enabled ? data.config.mode : "disabled");
    setSeerrURL(data.config.seerrURL);
    setAutoApprove(data.config.autoApprove);
    setHydrated(true);
  }, [data, hydrated]);

  if (suppressed) {
    return null;
  }

  async function onSave(event: FormEvent) {
    event.preventDefault();
    setSaving(true);
    setSaveMessage(null);
    try {
      const enabled = uiMode !== "disabled";
      const mode: RequestBridgeMode = uiMode === "seerr" ? "seerr" : "manual";
      const res = await saveConsoleRequestBridge({
        enabled,
        mode,
        seerrURL,
        seerrAPIKey: seerrAPIKey.trim(),
        autoApprove,
      });
      setSeerrAPIKey("");
      if (data) {
        setData({ ...data, config: res.config });
      }
      setSaveMessage({ tone: "success", text: t("requestBridgeSaved") });
    } catch {
      setSaveMessage({ tone: "danger", text: t("requestBridgeSaveFailed") });
    } finally {
      setSaving(false);
    }
  }

  async function onTest() {
    setTesting(true);
    setTestMessage(null);
    try {
      const res = await testConsoleRequestBridge({
        seerrURL,
        seerrAPIKey: seerrAPIKey.trim(),
      });
      setTestMessage({
        tone: "success",
        text: res.version
          ? t("requestBridgeTestSuccess", { version: res.version })
          : t("requestBridgeTestSuccessNoVersion"),
      });
    } catch (err) {
      setTestMessage({
        tone: "danger",
        text: t("requestBridgeTestFailed", { reason: errorReason(err) }),
      });
    } finally {
      setTesting(false);
    }
  }

  async function onSync() {
    setSyncing(true);
    setSyncMessage(null);
    try {
      const res = await syncConsoleRequestBridge();
      if (data) {
        setData({ ...data, requests: res.requests });
      }
      setSyncMessage({
        tone: "success",
        text: t("requestBridgeSyncSuccess", {
          synced: res.synced,
          updated: res.updated,
        }),
      });
    } catch (err) {
      setSyncMessage({
        tone: "danger",
        text: t("requestBridgeSyncFailed", { reason: errorReason(err) }),
      });
    } finally {
      setSyncing(false);
    }
  }

  async function onChangeStatus(item: LibraryRequestInfo, nextStatus: LibraryRequestStatus) {
    setUpdatingId(item.id);
    try {
      const res = await updateConsoleLibraryRequestStatus(item.id, nextStatus);
      if (data) {
        setData({
          ...data,
          requests: data.requests.map((entry) => (entry.id === item.id ? res.request : entry)),
        });
      }
    } finally {
      setUpdatingId(null);
    }
  }

  if (loading && !data) {
    return (
      <Section heading="navLibraryRequests" lead="libraryRequestsConsoleLead">
        <div className="space-y-4">
          <Skeleton className="h-36 w-full rounded-[var(--radius-lg)]" />
          <Skeleton className="h-36 w-full rounded-[var(--radius-lg)]" />
        </div>
      </Section>
    );
  }

  if (failed && !data) {
    return (
      <Section heading="navLibraryRequests" lead="libraryRequestsConsoleLead">
        <ErrorState message="requestsLoadFailed" />
      </Section>
    );
  }

  const requests = data?.requests ?? [];
  const config = data?.config;

  return (
    <Section heading="navLibraryRequests" lead="libraryRequestsConsoleLead">
      <div className="space-y-6">
        <form onSubmit={onSave} className="space-y-4">
          <Fieldset title="requestBridgeConfigHeading">
            <ControlRow
              label="requestBridgeModeLabel"
              setting="console.requests.mode"
              control={
                <NativeSelect
                  id="request-bridge-mode"
                  aria-label={t("requestBridgeModeLabel")}
                  value={uiMode}
                  onChange={(e) => setUiMode(e.target.value as UiMode)}
                >
                  <option value="disabled">{t("requestBridgeModeDisabled")}</option>
                  <option value="manual">{t("requestBridgeModeManual")}</option>
                  <option value="seerr">{t("requestBridgeModeSeerr")}</option>
                </NativeSelect>
              }
            />

            {uiMode === "seerr" && (
              <>
                <ControlRow
                  label="requestBridgeSeerrURLLabel"
                  help="requestBridgeSeerrURLHelp"
                  setting="console.requests.seerrUrl"
                  control={
                    <Input
                      id="request-bridge-seerr-url"
                      aria-label={t("requestBridgeSeerrURLLabel")}
                      type="url"
                      value={seerrURL}
                      onChange={(e) => setSeerrURL(e.target.value)}
                      placeholder="https://seerr.example.com"
                      className="w-full max-w-sm"
                    />
                  }
                />
                <ControlRow
                  label="requestBridgeAPIKeyLabel"
                  setting="console.requests.apiKey"
                  control={
                    <Input
                      id="request-bridge-api-key"
                      aria-label={t("requestBridgeAPIKeyLabel")}
                      type="password"
                      value={seerrAPIKey}
                      onChange={(e) => setSeerrAPIKey(e.target.value)}
                      placeholder={
                        config?.hasAPIKey && config.maskedAPIKey
                          ? t("requestBridgeAPIKeyKeepPlaceholder", { masked: config.maskedAPIKey })
                          : t("requestBridgeAPIKeyPlaceholder")
                      }
                      className="w-full max-w-sm"
                    />
                  }
                />
              </>
            )}

            {uiMode !== "disabled" && (
              <ControlRow
                label="requestBridgeAutoApproveLabel"
                help="requestBridgeAutoApproveHelp"
                setting="console.requests.autoApprove"
                control={
                  <Switch
                    id="request-bridge-auto-approve"
                    aria-label={t("requestBridgeAutoApproveLabel")}
                    checked={autoApprove}
                    onCheckedChange={setAutoApprove}
                  />
                }
              />
            )}
          </Fieldset>

          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" disabled={saving}>
              {saving ? t("requestBridgeSaving") : t("requestBridgeSave")}
            </Button>
            {uiMode === "seerr" && (
              <>
                <Button
                  type="button"
                  variant="outline"
                  disabled={testing}
                  onClick={() => void onTest()}
                >
                  {testing ? t("requestBridgeTesting") : t("requestBridgeTest")}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  disabled={syncing}
                  onClick={() => void onSync()}
                >
                  {syncing ? t("requestBridgeSyncing") : t("requestBridgeSync")}
                </Button>
              </>
            )}
          </div>

          {saveMessage && <InlineAlert tone={saveMessage.tone}>{saveMessage.text}</InlineAlert>}
          {testMessage && <InlineAlert tone={testMessage.tone}>{testMessage.text}</InlineAlert>}
          {syncMessage && <InlineAlert tone={syncMessage.tone}>{syncMessage.text}</InlineAlert>}
        </form>

        <div className="space-y-3">
          <h3 className="m-0 text-base font-semibold text-[var(--text-primary)]">
            {t("requestBridgeQueueHeading")}
          </h3>
          {requests.length === 0 ? (
            <EmptyState message="requestBridgeQueueEmpty" />
          ) : (
            <DataTable
              columns={[
                { key: "title", label: t("requestBridgeColTitle") },
                { key: "type", label: t("requestBridgeColType") },
                { key: "requester", label: t("requestBridgeColRequester") },
                { key: "status", label: t("requestBridgeColStatus") },
                { key: "actions", label: t("requestBridgeColActions") },
              ]}
            >
              {requests.map((item) => {
                const busy = updatingId === item.id;
                return (
                  <TableRow key={item.id}>
                    <TableCell className="font-medium">
                      {item.title}
                      {item.year > 0 ? ` (${item.year})` : ""}
                    </TableCell>
                    <TableCell>
                      {t(item.mediaType === "tv" ? "requestsTypeTV" : "requestsTypeMovie")}
                    </TableCell>
                    <TableCell>{item.profileName || item.profileID}</TableCell>
                    <TableCell>
                      <StatusChip tone={STATUS_TONE[item.status] ?? "neutral"}>
                        {t(STATUS_LABEL[item.status])}
                      </StatusChip>
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1.5">
                        {item.status !== "approved" && item.status !== "available" && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => void onChangeStatus(item, "approved")}
                          >
                            {t("requestBridgeApprove")}
                          </Button>
                        )}
                        {item.status !== "declined" && item.status !== "available" && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => void onChangeStatus(item, "declined")}
                          >
                            {t("requestBridgeDecline")}
                          </Button>
                        )}
                        {item.status !== "available" && (
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={busy}
                            onClick={() => void onChangeStatus(item, "available")}
                          >
                            {t("requestBridgeMarkAvailable")}
                          </Button>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </DataTable>
          )}
        </div>
      </div>
    </Section>
  );
}

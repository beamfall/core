import { useEffect, useState } from "react";
import {
  ControlRow,
  ErrorLine,
  ManageField,
  ManageInlineForm,
  ManageSection,
  PresetSelect,
  StatusBadge,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import {
  fetchSubscriptionSettings,
  setFeedDirectoryCredentials,
  setSubscriptionSettings,
} from "@/lib/graphql";
import type { SubscriptionSettingsInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

const DOWNLOAD_POLICY_OPTIONS = [
  { value: "latest", labelKey: "feedsPolicyLatest" as const },
  { value: "new-only", labelKey: "feedsPolicyNewOnly" as const },
  { value: "everything", labelKey: "feedsPolicyEverything" as const },
  { value: "stream-only", labelKey: "feedsPolicyStreamOnly" as const },
] as const;

const LATEST_N_PRESETS = [1, 3, 5, 10, 25].map((n) => ({ value: n, label: String(n) }));

const DEFAULT_SETTINGS: SubscriptionSettingsInfo = {
  defaultDownloadPolicy: "latest",
  defaultDownloadLatestN: 3,
  viewerFollowAllowed: true,
  directoryCredentialsConfigured: false,
};

// Manager-gated household subscription defaults, adult viewer-follow toggle,
// and write-only keyed directory credentials held in the 0600 secure store
// (CORE-2962, ADR-0238 §9).
export function SubscriptionsSettingsSection() {
  const t = useT();
  const [savedSettings, setSavedSettings] = useState<SubscriptionSettingsInfo>(DEFAULT_SETTINGS);
  const [defaultPolicy, setDefaultPolicy] = useState(DEFAULT_SETTINGS.defaultDownloadPolicy);
  const [defaultLatestN, setDefaultLatestN] = useState(DEFAULT_SETTINGS.defaultDownloadLatestN);
  const [viewerFollowAllowed, setViewerFollowAllowed] = useState(
    DEFAULT_SETTINGS.viewerFollowAllowed,
  );
  const [savingSettings, setSavingSettings] = useState(false);
  const [settingsSaved, setSettingsSaved] = useState(false);
  const [settingsError, setSettingsError] = useState("");

  const [apiKey, setApiKey] = useState("");
  const [apiSecret, setApiSecret] = useState("");
  const [savingCreds, setSavingCreds] = useState(false);
  const [credsSaved, setCredsSaved] = useState(false);
  const [credsError, setCredsError] = useState("");

  useEffect(() => {
    if (typeof fetchSubscriptionSettings !== "function") return;
    let cancelled = false;
    void fetchSubscriptionSettings()
      .then((next) => {
        if (cancelled || !next) return;
        setSavedSettings(next);
        setDefaultPolicy(next.defaultDownloadPolicy || "latest");
        setDefaultLatestN(next.defaultDownloadLatestN || 3);
        setViewerFollowAllowed(next.viewerFollowAllowed);
      })
      .catch(() => {
        // Keep defaults if settings cannot be loaded yet; user can retry on save.
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const settingsDirty =
    defaultPolicy !== savedSettings.defaultDownloadPolicy ||
    (defaultPolicy === "latest" && defaultLatestN !== savedSettings.defaultDownloadLatestN) ||
    viewerFollowAllowed !== savedSettings.viewerFollowAllowed;

  const onSaveSettings = async () => {
    setSettingsError("");
    setSettingsSaved(false);
    setSavingSettings(true);
    try {
      const updated = await setSubscriptionSettings({
        defaultDownloadPolicy: defaultPolicy,
        defaultDownloadLatestN: defaultLatestN,
        viewerFollowAllowed,
      });
      setSavedSettings(updated);
      setDefaultPolicy(updated.defaultDownloadPolicy);
      setDefaultLatestN(updated.defaultDownloadLatestN);
      setViewerFollowAllowed(updated.viewerFollowAllowed);
      setSettingsSaved(true);
    } catch {
      setSettingsError(t("manageSubSettingsSaveFailed"));
    } finally {
      setSavingSettings(false);
    }
  };

  const onSaveCredentials = async () => {
    setCredsError("");
    setCredsSaved(false);
    const trimmedKey = apiKey.trim();
    const trimmedSecret = apiSecret.trim();
    if (!trimmedKey || !trimmedSecret) {
      setCredsError(t("manageSubDirectoryBothRequired"));
      return;
    }
    setSavingCreds(true);
    try {
      const updated = await setFeedDirectoryCredentials({
        apiKey: trimmedKey,
        apiSecret: trimmedSecret,
      });
      setSavedSettings(updated);
      setApiKey("");
      setApiSecret("");
      setCredsSaved(true);
    } catch {
      setCredsError(t("manageSubDirectorySaveFailed"));
    } finally {
      setSavingCreds(false);
    }
  };

  const onClearCredentials = async () => {
    setCredsError("");
    setCredsSaved(false);
    setSavingCreds(true);
    try {
      const updated = await setFeedDirectoryCredentials({ clear: true });
      setSavedSettings(updated);
      setApiKey("");
      setApiSecret("");
      setCredsSaved(true);
    } catch {
      setCredsError(t("manageSubDirectorySaveFailed"));
    } finally {
      setSavingCreds(false);
    }
  };

  return (
    <ManageSection title={t("manageSubDefaultsTitle")}>
      <div className="space-y-6">
        <div className="space-y-4">
          <ManageInlineForm>
            <ManageField id="sub-default-policy" label={t("manageSubDefaultPolicy")}>
              <Select
                value={defaultPolicy}
                onValueChange={(v) => {
                  setDefaultPolicy(v);
                  setSettingsSaved(false);
                }}
              >
                <SelectTrigger id="sub-default-policy" className="w-52">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {DOWNLOAD_POLICY_OPTIONS.map((opt) => (
                    <SelectItem key={opt.value} value={opt.value}>
                      {opt.value === "latest"
                        ? t("feedsPolicyLatest", { count: defaultLatestN })
                        : t(opt.labelKey)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </ManageField>
            {defaultPolicy === "latest" && (
              <ManageField id="sub-default-latest-n" label={t("manageSubDefaultLatestN")}>
                <PresetSelect
                  value={defaultLatestN}
                  presets={LATEST_N_PRESETS}
                  onChange={(val) => {
                    setDefaultLatestN(val);
                    setSettingsSaved(false);
                  }}
                  aria-label={t("manageSubDefaultLatestN")}
                  className="min-w-20"
                />
              </ManageField>
            )}
          </ManageInlineForm>

          <ControlRow
            label="manageSubViewerFollow"
            help="manageSubViewerFollowHint"
            control={
              <Switch
                id="sub-viewer-follow-toggle"
                checked={viewerFollowAllowed}
                onCheckedChange={(checked) => {
                  setViewerFollowAllowed(checked);
                  setSettingsSaved(false);
                }}
                aria-label={t("manageSubViewerFollow")}
              />
            }
          />

          <div className="flex items-center gap-3">
            <Button
              type="button"
              disabled={savingSettings || !settingsDirty}
              onClick={() => void onSaveSettings()}
            >
              {savingSettings ? t("loading") : t("save")}
            </Button>
            {settingsSaved && !settingsDirty && (
              <span role="status" className="text-xs text-muted-foreground">
                {t("manageSaved")}
              </span>
            )}
          </div>
          <ErrorLine message={settingsError} />
        </div>

        <div className="space-y-3 border-t border-border pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-medium">{t("manageSubDirectoryTitle")}</h3>
              <p className="text-xs text-muted-foreground">{t("manageSubDirectoryHint")}</p>
            </div>
            <StatusBadge state="neutral">
              {savedSettings.directoryCredentialsConfigured
                ? t("manageSubDirectoryConfigured")
                : t("manageSubDirectoryNotConfigured")}
            </StatusBadge>
          </div>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void onSaveCredentials();
            }}
          >
            <ManageInlineForm>
              <ManageField id="sub-dir-api-key" label={t("manageSubDirectoryKey")}>
                <Input
                  id="sub-dir-api-key"
                  type="password"
                  value={apiKey}
                  autoComplete="off"
                  onChange={(e) => {
                    setApiKey(e.target.value);
                    setCredsSaved(false);
                  }}
                  className="w-56"
                />
              </ManageField>
              <ManageField id="sub-dir-api-secret" label={t("manageSubDirectorySecret")}>
                <Input
                  id="sub-dir-api-secret"
                  type="password"
                  value={apiSecret}
                  autoComplete="off"
                  onChange={(e) => {
                    setApiSecret(e.target.value);
                    setCredsSaved(false);
                  }}
                  className="w-56"
                />
              </ManageField>
              <Button type="submit" disabled={savingCreds}>
                {savingCreds ? t("loading") : t("manageSubDirectorySave")}
              </Button>
              {savedSettings.directoryCredentialsConfigured && (
                <Button
                  type="button"
                  variant="outline"
                  disabled={savingCreds}
                  onClick={() => void onClearCredentials()}
                >
                  {t("manageSubDirectoryClear")}
                </Button>
              )}
              {credsSaved && (
                <span role="status" className="text-xs text-muted-foreground">
                  {t("manageSaved")}
                </span>
              )}
            </ManageInlineForm>
            <ErrorLine message={credsError} />
          </form>
        </div>
      </div>
    </ManageSection>
  );
}

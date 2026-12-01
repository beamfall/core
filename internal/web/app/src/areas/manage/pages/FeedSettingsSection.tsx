import { useState } from "react";
import { FOLLOW_POLICIES, policyLabelKey } from "@/areas/viewer/lib/feeds";
import {
  ErrorLine,
  ManageField,
  ManageSection,
  PresetSelect,
} from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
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
import { setFeedDirectoryCredential, setFeedSettings } from "@/lib/graphql";
import type { FeedSettingsInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { COUNT_PRESETS } from "./EditFeedDialog";

/** Household feed settings (CORE-2962): whether adults may follow feeds, the
 * downloads a new feed starts with, and the directory credential. The secret
 * is write-only: the page shows only whether one is saved. */
export function FeedSettingsSection({
  settings,
  onChange,
}: {
  settings: FeedSettingsInfo;
  onChange: (next: FeedSettingsInfo) => void;
}) {
  const t = useT();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  const patch = async (next: Parameters<typeof setFeedSettings>[0]) => {
    setError("");
    setSaving(true);
    try {
      onChange(await setFeedSettings(next));
    } catch {
      setError(t("feedsManageSettingsFailed"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <ManageSection title={t("feedsManageSettingsHeading")}>
      <div className="grid gap-4">
        <div data-setting="manage.subscriptions.viewerFollow">
          <label className="flex items-center gap-3 text-sm font-medium">
            <Switch
              aria-label={t("feedsManageViewerFollow")}
              checked={settings.viewerFollowAllowed}
              disabled={saving}
              onCheckedChange={(checked) => void patch({ viewerFollowAllowed: checked })}
            />
            {t("feedsManageViewerFollow")}
          </label>
          <p className="mt-1 text-xs text-muted-foreground">{t("feedsManageViewerFollowHint")}</p>
        </div>
        <ManageField
          id="feed-default-policy"
          label={t("feedsManageDefaultPolicy")}
          setting="manage.subscriptions.defaultPolicy"
        >
          <div className="flex flex-wrap items-center gap-2">
            <Select
              value={settings.defaultDownloadPolicy}
              disabled={saving}
              onValueChange={(value) => void patch({ defaultDownloadPolicy: value })}
            >
              <SelectTrigger id="feed-default-policy" className="w-56">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {FOLLOW_POLICIES.map((p) => (
                  <SelectItem key={p} value={p}>
                    {t(policyLabelKey(p), { count: settings.defaultLatestN })}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {settings.defaultDownloadPolicy === "latest" && (
              <PresetSelect
                value={settings.defaultLatestN}
                presets={COUNT_PRESETS}
                disabled={saving}
                onChange={(value) => void patch({ defaultLatestN: value })}
                aria-label={t("feedsManageDefaultLatestN")}
                className="min-w-20"
              />
            )}
          </div>
        </ManageField>
        <ErrorLine message={error} />
        {settings.directoryCredentialSupported && (
          <DirectoryCredential settings={settings} onChange={onChange} />
        )}
      </div>
    </ManageSection>
  );
}

function DirectoryCredential({
  settings,
  onChange,
}: {
  settings: FeedSettingsInfo;
  onChange: (next: FeedSettingsInfo) => void;
}) {
  const t = useT();
  const configured = settings.directoryCredentialConfigured;
  const [editing, setEditing] = useState(false);
  const [key, setKey] = useState("");
  const [secret, setSecret] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const showForm = !configured || editing;

  const store = async (nextKey: string, nextSecret: string) => {
    setError("");
    setSaving(true);
    try {
      onChange(await setFeedDirectoryCredential(nextKey, nextSecret));
      setKey("");
      setSecret("");
      setEditing(false);
    } catch {
      setError(t("feedsManageDirectoryFailed"));
    } finally {
      setSaving(false);
    }
  };

  const save = () => {
    if (!key.trim() || !secret.trim()) {
      setError(t("feedsManageDirectoryNeedsBoth"));
      return;
    }
    void store(key.trim(), secret.trim());
  };

  return (
    <div className="grid gap-3 border-t pt-4" data-setting="manage.subscriptions.directoryKey">
      <div>
        <h3 className="text-sm font-medium">{t("feedsManageDirectoryHeading")}</h3>
        <p className="mt-1 text-xs text-muted-foreground">
          {t("feedsManageDirectoryLead", { provider: settings.directoryProvider })}
        </p>
        <p role="status" className="mt-1 text-sm text-muted-foreground">
          {configured ? t("feedsManageDirectoryConfigured") : t("feedsManageDirectoryMissing")}
        </p>
      </div>
      {showForm ? (
        <form
          className="flex flex-wrap items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            save();
          }}
        >
          <ManageField id="feed-directory-key" label={t("feedsManageDirectoryKey")}>
            <Input
              id="feed-directory-key"
              value={key}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setKey(e.target.value)}
            />
          </ManageField>
          <ManageField id="feed-directory-secret" label={t("feedsManageDirectorySecret")}>
            <Input
              id="feed-directory-secret"
              type="password"
              value={secret}
              autoComplete="new-password"
              onChange={(e) => setSecret(e.target.value)}
            />
          </ManageField>
          <Button type="submit" disabled={saving}>
            {saving ? t("loading") : t("feedsManageDirectorySave")}
          </Button>
          {editing && (
            <Button type="button" variant="outline" onClick={() => setEditing(false)}>
              {t("cancel")}
            </Button>
          )}
        </form>
      ) : (
        <div className="flex flex-wrap gap-2">
          <Button type="button" variant="outline" onClick={() => setEditing(true)}>
            {t("feedsManageDirectoryReplace")}
          </Button>
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button type="button" variant="danger" disabled={saving}>
                {t("feedsManageDirectoryRemove")}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t("feedsManageDirectoryRemoveTitle")}</AlertDialogTitle>
                <AlertDialogDescription>
                  {t("feedsManageDirectoryRemoveBody")}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                <AlertDialogAction onClick={() => void store("", "")}>
                  {t("feedsManageDirectoryRemove")}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </div>
      )}
      <ErrorLine message={error} />
    </div>
  );
}

import { useEffect, useState } from "react";
import { COUNT_PRESETS, FOLLOW_POLICIES, policyLabelKey } from "@/areas/viewer/lib/feeds";
import { isHttpsURL } from "@/components/beamfall/MetadataAttributionText";
import {
  ErrorLine,
  ErrorState,
  ManageField,
  PresetSelect,
  StatusChip,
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
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { displayString } from "@/lib/display";
import {
  fetchFeedSettings,
  fetchLibraryTypes,
  setFeedDirectoryCredential,
  setFeedSettings,
} from "@/lib/graphql";
import type {
  FeedSettingsInfo,
  LibrarySetupCredentialInfo,
  LibraryTypeInfo,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { Section } from "../Section";

/** Household feed settings (CORE-2962): whether adults may follow feeds, the
 * downloads a new feed starts with, and the directory credential. The secret
 * is write-only: the page shows only whether one is saved. The feeds
 * themselves are in the content area, on the Feeds page (CORE-5036). */
export function FeedDefaults() {
  const [settings, setSettings] = useState<FeedSettingsInfo | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let live = true;
    setFailed(false);
    fetchFeedSettings()
      .then((next) => live && setSettings(next))
      .catch(() => live && setFailed(true));
    return () => {
      live = false;
    };
  }, [attempt]);

  return (
    <Section heading="feedDefaultsNav" lead="feedDefaultsLead">
      {failed ? (
        <ErrorState
          message="feedsManageSettingsLoadFailed"
          onRetry={() => setAttempt((n) => n + 1)}
        />
      ) : settings ? (
        <FeedDefaultsForm settings={settings} onChange={setSettings} />
      ) : (
        <Skeleton className="h-40 w-full" />
      )}
    </Section>
  );
}

function FeedDefaultsForm({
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
    <div className="grid gap-4">
      <div data-setting="console.feeds.viewerFollow">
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
        setting="console.feeds.defaultPolicy"
      >
        <div className="flex flex-wrap items-center gap-2">
          <Select
            value={settings.defaultDownloadPolicy}
            disabled={saving}
            onValueChange={(value) => void patch({ defaultDownloadPolicy: value })}
          >
            <SelectTrigger id="feed-default-policy" className="w-full sm:w-56">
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
  );
}

function feedServerCredentials(types: readonly LibraryTypeInfo[]): LibrarySetupCredentialInfo[] {
  return types
    .filter((type) => type.setup.kind === "feed")
    .flatMap((type) => type.setup.fields ?? [])
    .flatMap((field) => (field.credential?.scope === "server" ? [field.credential] : []));
}

function DirectoryCredential({
  settings,
  onChange,
}: {
  settings: FeedSettingsInfo;
  onChange: (next: FeedSettingsInfo) => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const configured = settings.directoryCredentialConfigured;
  const [editing, setEditing] = useState(false);
  const [key, setKey] = useState("");
  const [secret, setSecret] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [feedCredentials, setFeedCredentials] = useState<LibrarySetupCredentialInfo[]>([]);
  const showForm = !configured || editing;

  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      try {
        const types = await fetchLibraryTypes(controller.signal);
        if (!controller.signal.aborted && Array.isArray(types)) {
          setFeedCredentials(feedServerCredentials(types));
        }
      } catch {
        // Ignore failure; keep the existing form and status text unchanged.
      }
    })();
    return () => controller.abort();
  }, []);

  const allFeedConfigured =
    feedCredentials.length > 0 && feedCredentials.every((credential) => credential.configured);
  const signupCredential = feedCredentials.find(
    (credential) => credential.signupURL && isHttpsURL(credential.signupURL),
  );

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
    <div className="grid gap-3 border-t pt-4" data-setting="console.feeds.directoryKey">
      <div>
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="text-sm font-medium">{t("feedsManageDirectoryHeading")}</h3>
          {feedCredentials.length > 0 && (
            <StatusChip tone={allFeedConfigured ? "green" : "neutral"}>
              {t(allFeedConfigured ? "credentialSet" : "credentialNotSet")}
            </StatusChip>
          )}
        </div>
        <p className="mt-1 text-xs text-muted-foreground">
          {t("feedsManageDirectoryLead", { provider: settings.directoryProvider })}
        </p>
        {signupCredential?.signupURL && (
          <a
            href={signupCredential.signupURL}
            target="_blank"
            rel="noopener noreferrer"
            className="mt-1 inline-block text-xs underline underline-offset-2"
          >
            {displayString(signupCredential.signupLabel, locale) || t("credentialSignupDefault")}
          </a>
        )}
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
          <ManageField
            id="feed-directory-key"
            label={t("feedsManageDirectoryKey")}
            className="min-w-44 flex-1"
          >
            <Input
              id="feed-directory-key"
              value={key}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setKey(e.target.value)}
            />
          </ManageField>
          <ManageField
            id="feed-directory-secret"
            label={t("feedsManageDirectorySecret")}
            className="min-w-44 flex-1"
          >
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

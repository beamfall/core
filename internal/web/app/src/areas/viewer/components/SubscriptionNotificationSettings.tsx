import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  fetchSubscriptionNotificationSettings,
  registerBrowserPush,
  type SubscriptionNotificationSettings as Settings,
  saveSubscriptionNotificationSettings,
} from "@/lib/graphql/subscriptionNotifications";
import { useT } from "@/lib/i18n";

export function SubscriptionNotificationSettings() {
  const t = useT();
  const [settings, setSettings] = useState<Settings | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<
    | "notificationSettingsError"
    | "notificationSettingsSaved"
    | "notificationBrowserError"
    | "notificationBrowserReady"
    | null
  >(null);
  useEffect(() => {
    let live = true;
    void fetchSubscriptionNotificationSettings().then(
      (value) => {
        if (live) setSettings(value);
      },
      () => {
        if (live) setMessage("notificationSettingsError");
      },
    );
    return () => {
      live = false;
    };
  }, []);

  if (!settings) {
    return message && <p role="alert">{t(message)}</p>;
  }

  async function save(value: Settings) {
    setBusy(true);
    setMessage(null);
    try {
      const timeZone =
        value.quietStart || value.quietEnd
          ? value.timeZone || Intl.DateTimeFormat().resolvedOptions().timeZone
          : "";
      setSettings(await saveSubscriptionNotificationSettings({ ...value, timeZone }));
      setMessage("notificationSettingsSaved");
    } catch {
      setMessage("notificationSettingsError");
    } finally {
      setBusy(false);
    }
  }

  async function enableBrowser(key: string) {
    setBusy(true);
    setMessage(null);
    try {
      setMessage(
        (await registerBrowserPush(key)) ? "notificationBrowserReady" : "notificationBrowserError",
      );
    } catch {
      setMessage("notificationBrowserError");
    } finally {
      setBusy(false);
    }
  }
  const canUseBrowser =
    settings.webPushKey &&
    "Notification" in window &&
    "PushManager" in window &&
    "serviceWorker" in navigator;
  return (
    <form
      className="settings-group flex flex-col items-start gap-3 p-4"
      onSubmit={(event) => {
        event.preventDefault();
        void save(settings);
      }}
    >
      <label className="flex items-center gap-2">
        <Checkbox
          checked={settings.enabled}
          disabled={busy}
          onCheckedChange={(checked) => setSettings({ ...settings, enabled: checked === true })}
        />
        {t("notificationProfileOptIn")}
      </label>
      <fieldset disabled={busy}>
        <legend className="font-medium">{t("notificationQuietHours")}</legend>
        <p className="text-sm text-[var(--text-muted)]">
          {t("notificationQuietHoursHelp", {
            timeZone: settings.timeZone || Intl.DateTimeFormat().resolvedOptions().timeZone,
          })}
        </p>
        <div className="mt-3 flex flex-wrap gap-4">
          <label className="flex items-center gap-2 text-sm">
            {t("notificationQuietStart")}
            <Input
              type="time"
              className="w-auto"
              value={settings.quietStart}
              onChange={(event) => setSettings({ ...settings, quietStart: event.target.value })}
              required={Boolean(settings.quietEnd)}
            />
          </label>
          <label className="flex items-center gap-2 text-sm">
            {t("notificationQuietEnd")}
            <Input
              type="time"
              className="w-auto"
              value={settings.quietEnd}
              onChange={(event) => setSettings({ ...settings, quietEnd: event.target.value })}
              required={Boolean(settings.quietStart)}
            />
          </label>
        </div>
      </fieldset>
      <div className="flex flex-wrap gap-2">
        <Button type="submit" size="sm" disabled={busy}>
          {t("save")}
        </Button>
        {canUseBrowser && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void enableBrowser(settings.webPushKey)}
          >
            {t("notificationBrowserEnable")}
          </Button>
        )}
      </div>
      {message && (
        <p role="status" className="text-sm">
          {t(message)}
        </p>
      )}
    </form>
  );
}

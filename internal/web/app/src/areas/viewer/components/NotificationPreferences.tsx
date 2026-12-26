import { useEffect, useState } from "react";
import { Checkbox } from "@/components/ui/checkbox";
import {
  fetchNotificationPreferences,
  type NotificationPreference,
  saveNotificationPreference,
} from "@/lib/graphql/subscriptionNotifications";
import { useT } from "@/lib/i18n";

type TFunction = ReturnType<typeof useT>;

/** The display label for a notification kind, shared with the inbox rows. */
export function notificationKindLabel(kind: string, t: TFunction): string {
  switch (kind) {
    case "subscription-new":
      return t("notificationNewEntries");
    case "watchlist-arrival":
      return t("notificationKindWatchlistArrival");
    case "extension-request":
      return t("notificationKindExtensionRequest");
    case "access-request":
      return t("notificationKindAccessRequest");
    case "watch-party-invite":
      return t("notificationKindWatchPartyInvite");
    case "watch-party-request":
      return t("notificationKindWatchPartyRequest");
    case "item-report":
      return t("notificationKindItemReport");
    case "message":
      return t("notificationKindMessage");
    case "event":
      return t("notificationKindEvent");
    case "system":
      return t("notificationKindSystem");
    default:
      return kind || t("notificationKindSystem");
  }
}

/**
 * The current Profile's notification preference matrix: per kind, whether it
 * reaches the inbox and whether it also pushes. Push needs the inbox, so its
 * toggle is off and disabled while the inbox toggle is off.
 */
export function NotificationPreferences() {
  const t = useT();
  const [prefs, setPrefs] = useState<NotificationPreference[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let live = true;
    void fetchNotificationPreferences().then(
      (value) => {
        if (live) setPrefs(value);
      },
      () => {
        if (live) setFailed(true);
      },
    );
    return () => {
      live = false;
    };
  }, []);

  if (!prefs) {
    return failed ? <p role="alert">{t("notificationPreferencesError")}</p> : null;
  }

  async function save(pref: NotificationPreference) {
    setBusy(true);
    setFailed(false);
    try {
      setPrefs(await saveNotificationPreference({ ...pref, push: pref.inbox && pref.push }));
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section
      aria-labelledby="notification-preferences"
      className="settings-group flex flex-col gap-3 p-4"
    >
      <div className="flex flex-col gap-1">
        <h2 id="notification-preferences" className="font-medium">
          {t("notificationPreferencesHeading")}
        </h2>
        <p className="text-sm text-[var(--text-muted)]">{t("notificationPreferencesLead")}</p>
      </div>
      <table className="w-full text-sm">
        <thead>
          <tr className="text-left text-[var(--text-muted)]">
            <th scope="col" className="font-normal">
              {t("notificationPreferenceKind")}
            </th>
            <th scope="col" className="w-24 font-normal">
              {t("notificationPreferenceInbox")}
            </th>
            <th scope="col" className="w-24 font-normal">
              {t("notificationPreferencePush")}
            </th>
          </tr>
        </thead>
        <tbody>
          {prefs.map((pref) => {
            const label = notificationKindLabel(pref.kind, t);
            return (
              <tr key={pref.kind}>
                <th scope="row" className="py-1 text-left font-normal">
                  {label}
                </th>
                <td>
                  <Checkbox
                    aria-label={`${label}: ${t("notificationPreferenceInbox")}`}
                    checked={pref.inbox}
                    disabled={busy}
                    onCheckedChange={(checked) => void save({ ...pref, inbox: checked === true })}
                  />
                </td>
                <td>
                  <Checkbox
                    aria-label={`${label}: ${t("notificationPreferencePush")}`}
                    checked={pref.inbox && pref.push}
                    disabled={busy || !pref.inbox}
                    onCheckedChange={(checked) => void save({ ...pref, push: checked === true })}
                  />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {failed && (
        <p role="alert" className="text-sm">
          {t("notificationPreferencesError")}
        </p>
      )}
    </section>
  );
}

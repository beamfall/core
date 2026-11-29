import { useState } from "react";
import { setFollowNotifications } from "@/lib/graphql/subscriptionNotifications";
import type { FollowInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

export function FeedNotificationToggle({
  follow,
  onSaved,
}: {
  follow: FollowInfo;
  onSaved: (follow: FollowInfo) => void;
}) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);

  async function save(on: boolean) {
    setBusy(true);
    setError(false);
    try {
      onSaved(await setFollowNotifications(follow.id, on));
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div>
      <label className="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          checked={follow.newEntryNotifications ?? false}
          disabled={busy}
          onChange={(event) => void save(event.target.checked)}
        />
        {t("notificationFollowOptIn")}
      </label>
      {error && <p role="alert">{t("notificationSettingsError")}</p>}
    </div>
  );
}

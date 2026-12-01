import { useEffect, useState } from "react";
import { StatusChip } from "@/components/beamfall/workbench";
import { useDisplayLocale, useT } from "@/lib/i18n";

// Under this much time left the chip turns amber and counts seconds.
export const ADMIN_SESSION_NEAR_EXPIRY_MS = 60_000;
const WARN_MS = 2 * ADMIN_SESSION_NEAR_EXPIRY_MS;

function remainingMs(expiresAt: string, now: number): number {
  const end = Date.parse(expiresAt);
  return Number.isNaN(end) ? Number.NaN : Math.max(0, end - now);
}

// The Admin Session's remaining time in the top bar (CORE-0059). It re-renders
// on the next display boundary only: each minute, then each second in the last
// minute. It stops at expiry and on unmount; the AdminGate's own timer relocks
// the Console at the same instant, which unmounts this chip.
export function AdminSessionExpiry({ expiresAt }: { expiresAt: string }) {
  const t = useT();
  const locale = useDisplayLocale();
  const [now, setNow] = useState(() => Date.now());
  const left = remainingMs(expiresAt, now);

  useEffect(() => {
    if (!(left > 0)) return;
    const step =
      left > ADMIN_SESSION_NEAR_EXPIRY_MS ? left % 60_000 || 60_000 : left % 1000 || 1000;
    const timer = window.setTimeout(() => setNow(Date.now()), step);
    return () => window.clearTimeout(timer);
  }, [left]);

  if (!(left > 0)) return null;
  const label =
    left > ADMIN_SESSION_NEAR_EXPIRY_MS
      ? t("adminSessionMinutesLeft", { minutes: Math.ceil(left / 60_000) })
      : t("adminSessionSecondsLeft", { seconds: Math.ceil(left / 1000) });
  const endsAt = new Intl.DateTimeFormat(locale, { timeStyle: "short" }).format(
    new Date(expiresAt),
  );
  return (
    <span
      className="console-session-expiry"
      data-near-expiry={left <= WARN_MS || undefined}
      title={t("adminSessionEndsAt", { time: endsAt })}
    >
      <StatusChip tone={left <= WARN_MS ? "amber" : "green"}>{label}</StatusChip>
    </span>
  );
}

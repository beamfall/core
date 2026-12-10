import "./AdminSessionBadge.css";
import { ShieldCheck } from "lucide-react";
import { useEffect, useState } from "react";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { cn } from "@/lib/utils";

// Under this much time left the badge turns to its expiring state and counts
// in seconds (design system: Admin Session badge — active, expiring).
export const ADMIN_SESSION_EXPIRING_MS = 2 * 60_000;

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

/** The Admin Session as the Console top bar shows it: unlocked, with its expiry when known. */
export interface AdminSessionState {
  expiresAt?: string;
}

function expiryOf(expiresAt: string | undefined): number | null {
  if (!expiresAt) return null;
  const expiry = Date.parse(expiresAt);
  return Number.isNaN(expiry) ? null : expiry;
}

// The Admin Session state in the Console's top-bar slot (Console IA: Admin
// Session is Console chrome, shown with its expiry in the top bar). It shows
// only what the gate already holds — the expiry instant — and counts down
// without a stale timer: one timeout per change of the shown value, cleared on
// every re-render and on unmount. At expiry it renders nothing; the AdminGate
// relocks the Console on the same instant.
export function AdminSessionBadge({ expiresAt }: AdminSessionState) {
  const t = useT();
  const locale = useDisplayLocale();
  const expiry = expiryOf(expiresAt);
  const [now, setNow] = useState(() => Date.now());
  const remaining = expiry === null ? null : expiry - now;

  useEffect(() => {
    if (remaining === null || remaining <= 0) return;
    const step = remaining <= ADMIN_SESSION_EXPIRING_MS ? 1_000 : MINUTE;
    // Wake when the shown value next changes, or at the expiry itself.
    const delay = Math.min(remaining, remaining % step || step);
    if (delay > 2_147_483_647) return;
    const timer = window.setTimeout(() => setNow(Date.now()), delay);
    return () => window.clearTimeout(timer);
  }, [remaining]);

  if (remaining !== null && remaining <= 0) return null;

  const expiring = remaining !== null && remaining <= ADMIN_SESSION_EXPIRING_MS;
  let left: string | null = null;
  if (remaining !== null) {
    if (remaining >= DAY) left = t("sessionLengthDays", { count: Math.floor(remaining / DAY) });
    else if (remaining >= HOUR)
      left = t("sessionLengthHours", { count: Math.floor(remaining / HOUR) });
    else if (!expiring) left = t("sessionLengthMinutes", { count: Math.ceil(remaining / MINUTE) });
    else left = t("adminSessionSeconds", { count: Math.ceil(remaining / 1_000) });
  }
  const label =
    expiry === null
      ? t("adminSessionNoExpiry")
      : t("adminSessionExpiresAt", {
          time: new Intl.DateTimeFormat(locale, { timeStyle: "short" }).format(expiry),
        });

  return (
    <span
      className={cn("console-admin-badge", expiring && "is-expiring")}
      data-state={expiring ? "expiring" : "active"}
      title={label}
    >
      <ShieldCheck className="console-admin-badge-icon" aria-hidden />
      <span className="console-admin-badge-name">{t("adminSessionBadge")}</span>
      <span className="console-admin-badge-time">
        {left === null ? t("adminSessionActive") : t("adminSessionTimeLeft", { time: left })}
      </span>
      <span className="sr-only">{label}</span>
    </span>
  );
}

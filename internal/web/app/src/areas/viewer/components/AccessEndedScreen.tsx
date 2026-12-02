import { useCallback, useEffect, useRef, useState } from "react";
import { AppShell } from "@/components/chrome/AppShell";
import { Button } from "@/components/ui/button";
import {
  type ExtensionRequestStatus,
  fetchExtensionRequest,
  requestScheduleExtension,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";

/** How often a pending request is read again; the server expires it after five minutes. */
export const EXTENSION_POLL_MS = 5000;

/**
 * The managed viewer's ended state (CORE-3794): its access schedule has ended,
 * the session is still valid, and the one thing it may do is ask the
 * household's adults for more time and wait for the answer. An approval reads
 * the identity again through `onGranted`, which lifts this screen.
 */
export function AccessEndedScreen({ onGranted }: { onGranted: () => Promise<void> }) {
  const t = useT();
  const [request, setRequest] = useState<ExtensionRequestStatus | null>(null);
  const [sending, setSending] = useState(false);
  const [failed, setFailed] = useState(false);
  const alive = useRef(true);

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  const settle = useCallback(
    (next: ExtensionRequestStatus) => {
      if (!alive.current) return;
      setRequest(next);
      if (next.status === "approved") void onGranted();
    },
    [onGranted],
  );

  const send = async () => {
    setSending(true);
    setFailed(false);
    try {
      settle(await requestScheduleExtension());
    } catch {
      if (alive.current) setFailed(true);
    } finally {
      if (alive.current) setSending(false);
    }
  };

  const pendingID = request?.status === "pending" ? request.id : null;
  const check = useCallback(
    async (signal?: AbortSignal) => {
      if (!pendingID) return;
      try {
        const next = await fetchExtensionRequest(pendingID, signal);
        if (!signal?.aborted) settle(next);
      } catch {
        // A failed read keeps the pending state; the next poll tries again.
      }
    },
    [pendingID, settle],
  );

  useEffect(() => {
    if (!pendingID) return;
    const controller = new AbortController();
    const timer = window.setInterval(() => void check(controller.signal), EXTENSION_POLL_MS);
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
  }, [pendingID, check]);

  const status = request?.status;
  const canAsk = status !== "pending" && status !== "approved";
  let note: string | null = null;
  if (failed) note = t("accessEndedError");
  else if (status === "pending") note = t("accessEndedPending");
  else if (status === "denied") note = t("accessEndedDenied");
  else if (status === "expired") note = t("accessEndedExpired");

  return (
    <AppShell>
      <section
        aria-labelledby="access-ended-title"
        className="mx-auto flex max-w-xl flex-col gap-4 py-12"
        data-testid="access-ended"
      >
        <h1 id="access-ended-title" className="text-2xl font-semibold text-[var(--text-primary)]">
          {t("accessEndedTitle")}
        </h1>
        <p className="text-[var(--text-secondary)]">{t("accessEndedLead")}</p>
        {note && (
          <p role="status" aria-live="polite" className="text-sm text-[var(--text-secondary)]">
            {note}
          </p>
        )}
        <div className="flex flex-wrap gap-3">
          {canAsk && (
            <Button type="button" disabled={sending} onClick={() => void send()}>
              {t("accessEndedRequest")}
            </Button>
          )}
          {status === "pending" && (
            <Button type="button" variant="outline" onClick={() => void check()}>
              {t("accessEndedCheck")}
            </Button>
          )}
        </div>
      </section>
    </AppShell>
  );
}

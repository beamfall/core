import { Lock } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { buttonVariants } from "@/components/ui/button";
import { pendingAccessRequests, requestAccess } from "@/lib/graphql";
import type { AccessRequestInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

type RequestState = "idle" | "submitting" | "pending" | "denied" | "suppressed" | "error";

/** How often a waiting request is rechecked while the page stays in view. */
export const ACCESS_REQUEST_POLL_MS = 30_000;

function stateOf(request: AccessRequestInfo | null | undefined): RequestState {
  if (!request) return "idle";
  if (request.status === "pending") return "pending";
  if (request.verdict === "suppressed") return "suppressed";
  if (request.verdict === "denied") return "denied";
  return "idle";
}

// The managed Profile's "Ask a parent" action for a Locked item (ADR-0113
// §2.2). A re-tap is a server-side no-op, so the button is safe to offer
// again after a soft denial; it sits in the item's actions in place of Play.
//
// `request` is the latest request the server reports for this item (a fresh
// load shows a denial without asking again). While a request waits, it is
// rechecked on focus and on an interval; once the pending row is gone,
// `onSettled` asks the page to re-read the item so a grant drops the lock.
export function AccessRequestControl({
  mediaID,
  request,
  onSettled,
}: {
  mediaID: string;
  request?: AccessRequestInfo | null;
  onSettled?: () => void;
}) {
  const t = useT();
  const [state, setState] = useState<RequestState>(() => stateOf(request));
  const settled = useRef(onSettled);
  settled.current = onSettled;
  const requestKey = request ? `${request.id}:${request.status}:${request.verdict}` : "";
  // `alive` stops any async result from setting state after unmount, and
  // `epoch` moves on every newer source of truth (a server read or a tap), so
  // a slower, older answer never overwrites a newer one (CORE-3801).
  const alive = useRef(true);
  const epoch = useRef(0);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  // The server's latest read wins whenever it changes (fresh load, refetch).
  useEffect(() => {
    epoch.current += 1;
    setState(stateOf(request));
  }, [mediaID, requestKey]);

  useEffect(() => {
    const controller = new AbortController();
    const started = epoch.current;
    pendingAccessRequests(controller.signal).then(
      (rows) => {
        if (!alive.current || epoch.current !== started) return;
        if (rows.some((row) => row.mediaID === mediaID && row.status === "pending")) {
          setState("pending");
        }
      },
      () => {},
    );
    return () => controller.abort();
  }, [mediaID]);

  const waiting = state === "pending";
  useEffect(() => {
    if (!waiting) return;
    let controller: AbortController | null = null;
    const check = () => {
      controller?.abort();
      const own = new AbortController();
      controller = own;
      pendingAccessRequests(own.signal).then(
        (rows) => {
          if (!alive.current) return;
          if (!rows.some((row) => row.mediaID === mediaID && row.status === "pending")) {
            settled.current?.();
          }
        },
        () => {},
      );
    };
    const onVisible = () => {
      if (document.visibilityState === "visible") check();
    };
    const timer = window.setInterval(check, ACCESS_REQUEST_POLL_MS);
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", onVisible);
      controller?.abort();
    };
  }, [waiting, mediaID]);

  async function ask() {
    const mine = ++epoch.current;
    setState("submitting");
    const current = () => alive.current && epoch.current === mine;
    try {
      const next = await requestAccess(mediaID);
      if (!current()) return;
      if (next.status !== "resolved") {
        setState("pending");
      } else if (next.verdict === "granted") {
        // A decision landed first: re-read the item so the grant drops the
        // lock, rather than showing it as a denial.
        setState("idle");
        settled.current?.();
      } else {
        setState(next.verdict === "suppressed" ? "suppressed" : "denied");
      }
    } catch {
      if (current()) setState("error");
    }
  }

  const closed = state === "suppressed";
  return (
    <div className="bf-detail-access flex flex-wrap items-center gap-3">
      {!waiting && !closed && (
        <button
          type="button"
          className={buttonVariants({ size: "lg" })}
          disabled={state === "submitting"}
          onClick={ask}
        >
          <Lock aria-hidden />
          {state === "submitting" ? t("accessRequestSubmitting") : t("accessRequestAsk")}
        </button>
      )}
      <p
        role="status"
        className="text-sm text-[var(--text-secondary)]"
        data-state={state === "error" ? "error" : undefined}
      >
        {waiting && t("accessRequestPending")}
        {state === "denied" && t("accessRequestDenied")}
        {closed && t("accessRequestSuppressed")}
        {state === "error" && t("accessRequestError")}
      </p>
    </div>
  );
}

import { Clock } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { buttonVariants } from "@/components/ui/button";
import { fetchExtensionRequest, requestExtension } from "@/lib/graphql";
import { useT } from "@/lib/i18n";

type ExtensionState =
  | "idle"
  | "submitting"
  | "pending"
  | "granted"
  | "denied"
  | "expired"
  | "error";

/** How often a waiting request is rechecked while the page stays in view. */
export const EXTENSION_REQUEST_POLL_MS = 5_000;

// The managed Profile's "Ask for more time" action once a schedule, cap or
// budget has ended playback (ADR-0039 §2.1). While the request waits it is
// rechecked on an interval and on focus; an approval calls `onGranted` so the
// caller can retry playback without a restart (the server lifts the block
// for the granted window on its own).
export function ExtensionRequestControl({
  triggerSource = "schedule",
  onGranted,
}: {
  triggerSource?: "schedule" | "cap" | "budget";
  onGranted?: () => void;
}) {
  const t = useT();
  const [state, setState] = useState<ExtensionState>("idle");
  const [requestID, setRequestID] = useState("");
  const [minutes, setMinutes] = useState(0);
  const granted = useRef(onGranted);
  granted.current = onGranted;

  function apply(status: string, grantMinutes: number) {
    if (status === "approved") {
      setMinutes(grantMinutes);
      setState("granted");
      granted.current?.();
    } else if (status === "denied") setState("denied");
    else if (status === "expired") setState("expired");
    else setState("pending");
  }

  const waiting = state === "pending" && requestID !== "";
  useEffect(() => {
    if (!waiting) return;
    let controller: AbortController | null = null;
    const check = () => {
      controller?.abort();
      const own = new AbortController();
      controller = own;
      fetchExtensionRequest(requestID, own.signal).then(
        (row) => {
          if (row.status !== "pending") apply(row.status, row.grantMinutes);
        },
        () => {},
      );
    };
    const onVisible = () => {
      if (document.visibilityState === "visible") check();
    };
    const timer = window.setInterval(check, EXTENSION_REQUEST_POLL_MS);
    window.addEventListener("focus", check);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", check);
      document.removeEventListener("visibilitychange", onVisible);
      controller?.abort();
    };
  }, [waiting, requestID]);

  async function ask() {
    setState("submitting");
    try {
      const next = await requestExtension(triggerSource);
      setRequestID(next.id);
      apply(next.status, next.grantMinutes);
    } catch {
      setState("error");
    }
  }

  const showButton =
    state === "idle" || state === "error" || state === "denied" || state === "expired";
  return (
    <div className="bf-extension-request flex flex-wrap items-center justify-center gap-3">
      {(showButton || state === "submitting") && (
        <button
          type="button"
          className={buttonVariants({ size: "lg" })}
          disabled={state === "submitting"}
          onClick={ask}
        >
          <Clock aria-hidden />
          {state === "submitting" ? t("extensionSubmitting") : t("extensionAsk")}
        </button>
      )}
      <p
        role="status"
        className="m-0 text-sm text-[var(--text-secondary)]"
        data-state={state === "error" ? "error" : undefined}
      >
        {state === "pending" && t("extensionPending")}
        {state === "granted" && t("extensionGranted", { minutes })}
        {state === "denied" && t("extensionDenied")}
        {state === "expired" && t("extensionExpired")}
        {state === "error" && t("extensionError")}
      </p>
    </div>
  );
}

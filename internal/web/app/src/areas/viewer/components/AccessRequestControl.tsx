import { Lock } from "lucide-react";
import { useEffect, useState } from "react";
import { buttonVariants } from "@/components/ui/button";
import { pendingAccessRequests, requestAccess } from "@/lib/graphql";
import { useT } from "@/lib/i18n";

type RequestState = "idle" | "submitting" | "pending" | "denied" | "suppressed" | "error";

// The managed Profile's "Ask a parent" action for a Locked item (ADR-0113
// §2.2). A re-tap is a server-side no-op, so the button is safe to offer
// again after a soft denial; it sits in the item's actions in place of Play.
export function AccessRequestControl({ mediaID }: { mediaID: string }) {
  const t = useT();
  const [state, setState] = useState<RequestState>("idle");

  useEffect(() => {
    const controller = new AbortController();
    setState("idle");
    pendingAccessRequests(controller.signal).then(
      (rows) => {
        if (rows.some((row) => row.mediaID === mediaID && row.status === "pending")) {
          setState("pending");
        }
      },
      () => {},
    );
    return () => controller.abort();
  }, [mediaID]);

  async function ask() {
    setState("submitting");
    try {
      const request = await requestAccess(mediaID);
      if (request.status === "resolved") {
        setState(request.verdict === "suppressed" ? "suppressed" : "denied");
      } else {
        setState("pending");
      }
    } catch {
      setState("error");
    }
  }

  const waiting = state === "pending";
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

import { Clock } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { buttonVariants } from "@/components/ui/button";
import { extensionRequest, requestExtension } from "@/lib/graphql";
import { useT } from "@/lib/i18n";

type RequestState = "idle" | "submitting" | "pending" | "approved" | "denied" | "expired" | "error";

/** How often a waiting request reads its outcome; the server sends the managed
 * session an event too, but the read is the authority (ADR-0039 §2.3). */
export const EXTENSION_POLL_MS = 4000;

function stateOf(status: string): RequestState {
  switch (status) {
    case "approved":
      return "approved";
    case "denied":
      return "denied";
    case "expired":
      return "expired";
    default:
      return "pending";
  }
}

// The managed Profile's "Ask for more time" action when a limit ends (ADR-0039
// §2.1). An approved extension applies on the server at once, so onApproved only
// asks the host surface to try again; nothing restarts.
export function ExtensionRequestControl({
  triggerSource = "schedule",
  onApproved,
}: {
  triggerSource?: "schedule" | "cap" | "budget";
  onApproved?: () => void;
}) {
  const t = useT();
  const [state, setState] = useState<RequestState>("idle");
  const [requestID, setRequestID] = useState("");
  const onApprovedRef = useRef(onApproved);
  onApprovedRef.current = onApproved;

  useEffect(() => {
    if (state !== "pending" || requestID === "") return;
    const controller = new AbortController();
    const timer = window.setInterval(() => {
      extensionRequest(requestID, controller.signal).then(
        (request) => setState(stateOf(request.status)),
        () => {},
      );
    }, EXTENSION_POLL_MS);
    return () => {
      window.clearInterval(timer);
      controller.abort();
    };
  }, [state, requestID]);

  useEffect(() => {
    if (state === "approved") onApprovedRef.current?.();
  }, [state]);

  async function ask() {
    setState("submitting");
    try {
      const request = await requestExtension({ triggerSource });
      setRequestID(request.id);
      setState(stateOf(request.status));
    } catch {
      setState("error");
    }
  }

  const showButton = state === "idle" || state === "submitting" || state === "error";
  const retryable = state === "denied" || state === "expired";
  return (
    <div className="bf-extension-request flex flex-wrap items-center justify-center gap-3">
      {(showButton || retryable) && (
        <button
          type="button"
          className={buttonVariants({ size: "lg" })}
          disabled={state === "submitting"}
          onClick={ask}
        >
          <Clock aria-hidden />
          {state === "submitting" ? t("extensionRequestSubmitting") : t("extensionRequestAsk")}
        </button>
      )}
      <p
        role="status"
        className="m-0 text-sm text-on-scrim/75"
        data-state={state === "error" ? "error" : undefined}
      >
        {state === "pending" && t("extensionRequestPending")}
        {state === "approved" && t("extensionRequestApproved")}
        {state === "denied" && t("extensionRequestDenied")}
        {state === "expired" && t("extensionRequestExpired")}
        {state === "error" && t("extensionRequestError")}
      </p>
    </div>
  );
}

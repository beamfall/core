import { EmptyState, ErrorState, StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Skeleton } from "@/components/ui/skeleton";
import { useDisplayLocale, useT } from "@/lib/i18n";
import {
  decideNotificationService,
  fetchNotificationServices,
  type NotificationService,
  type ServiceDecision,
} from "@/lib/notificationServices";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

const statusLabel = {
  pending: "servicePending",
  approved: "serviceApproved",
  denied: "serviceDenied",
  revoked: "revoked",
  expired: "serviceExpired",
} as const;

const prompts = {
  approve: ["pairingApprove", "serviceApprovePrompt"],
  deny: ["pairingDeny", "serviceDenyPrompt"],
  revoke: ["revoke", "serviceRevokePrompt"],
} as const;

function ServiceDetails({ service }: { service: NotificationService }) {
  const t = useT();
  const fields = [
    [t("serviceRequestID"), service.id],
    [t("profile"), service.profileID],
    [t("deviceColName"), service.deviceID || t("playHistoryAllDevices")],
    [t("serviceEventType"), service.eventType],
  ];
  return (
    <span className="grid gap-1 text-start text-sm">
      {fields.map(([label, value]) => (
        <span className="flex flex-wrap gap-x-2" key={label}>
          <span className="text-muted-foreground">{label}</span>
          <bdi className="console-mono break-all" dir="ltr">
            {value}
          </bdi>
        </span>
      ))}
    </span>
  );
}

export function NotificationServices() {
  const t = useT();
  const locale = useDisplayLocale();
  const { data, loading, failed, refresh } = useAsync(fetchNotificationServices);

  function decision(service: NotificationService, action: ServiceDecision) {
    const [label, prompt] = prompts[action];
    return (
      <ConfirmButton
        label={t(label)}
        confirm={prompt}
        variant={action === "approve" ? "default" : "destructive"}
        size="sm"
        onConfirm={async () => {
          await decideNotificationService(service.id, action);
          await refresh();
        }}
      >
        <ServiceDetails service={service} />
      </ConfirmButton>
    );
  }

  return (
    <Section
      heading="serviceHeading"
      lead="serviceLead"
      actions={
        <Button variant="outline" size="sm" disabled={loading} onClick={() => void refresh()}>
          {t("refresh")}
        </Button>
      }
    >
      {loading ? (
        <Skeleton className="h-32 w-full" />
      ) : failed ? (
        <ErrorState message="serviceUnavailable" />
      ) : !data?.length ? (
        <EmptyState message="serviceEmpty" />
      ) : (
        data.map((service) => (
          <article key={service.id} className="console-card console-card-pad space-y-3">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="break-all">
                <bdi>{service.name}</bdi>
              </strong>
              <StatusChip tone={service.status === "approved" ? "cyan" : "neutral"}>
                {t(statusLabel[service.status])}
              </StatusChip>
            </div>
            <ServiceDetails service={service} />
            {(service.status === "pending" || service.status === "approved") && (
              <div className="flex flex-wrap items-center gap-2">
                <span className="me-auto text-sm text-muted-foreground">
                  {t("expires")}{" "}
                  <time dateTime={service.expiresAt}>
                    {new Date(service.expiresAt).toLocaleString(locale, {
                      dateStyle: "medium",
                      timeStyle: "short",
                    })}
                  </time>
                </span>
                {service.status === "pending" ? (
                  <>
                    {decision(service, "deny")}
                    {decision(service, "approve")}
                  </>
                ) : (
                  decision(service, "revoke")
                )}
              </div>
            )}
          </article>
        ))
      )}
    </Section>
  );
}

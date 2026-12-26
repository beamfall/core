import { useEffect } from "react";
import { EmptyState, ErrorState, StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Skeleton } from "@/components/ui/skeleton";
import {
  fetchGuestLinks,
  type GuestLink,
  type GuestLinkState,
  stopGuestLink,
} from "@/lib/guestLinks";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// Guest links (CORE-5112): every link an admin made, who is watching with it
// now, and Stop. The link and password themselves are never shown again.

const REFRESH_MS = 30_000;

const STATE_LABEL: Record<GuestLinkState, StringKey> = {
  active: "guestLinksActive",
  expired: "guestLinksExpired",
  stopped: "guestLinksStopped",
};

function GuestLinkRow({ link, onChanged }: { link: GuestLink; onChanged: () => void }) {
  const t = useT();
  const locale = useDisplayLocale();
  // The server leaves the title out while its Library is hidden from this session.
  const title = link.title || t("guestLinksHiddenTitle");
  const when = (at: string) =>
    new Date(at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
  const facts = [
    link.state === "stopped" && link.stoppedAt
      ? t("guestLinksStoppedAt", { time: when(link.stoppedAt) })
      : t(link.state === "active" ? "guestLinksEnds" : "guestLinksEnded", {
          time: when(link.expiresAt),
        }),
    link.lastUsedAt
      ? t("guestLinksLastUsed", { time: when(link.lastUsedAt) })
      : t("guestLinksNeverUsed"),
    t("guestLinksWatching", { count: link.watching, max: link.maxViewers }),
  ];
  // A guest who was watching when the link expired may finish, unless it is stopped.
  const stoppable = link.state === "active" || (link.state === "expired" && link.watching > 0);

  return (
    <li
      aria-label={title}
      className="console-card console-card-pad flex flex-wrap items-center justify-between gap-3"
    >
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="m-0 text-base font-semibold">{title}</h3>
          <StatusChip tone={link.state === "active" ? "green" : "neutral"}>
            {t(STATE_LABEL[link.state])}
          </StatusChip>
        </div>
        <ul className="m-0 mt-1 flex list-none flex-wrap gap-x-4 gap-y-1 p-0 text-sm text-muted-foreground">
          {facts.map((fact) => (
            <li key={fact}>{fact}</li>
          ))}
        </ul>
      </div>
      {stoppable && (
        <ConfirmButton
          label={t("guestLinksStop")}
          confirm="guestLinksStopConfirm"
          size="sm"
          onConfirm={async () => {
            await stopGuestLink(link.id);
            onChanged();
          }}
        >
          <p className="m-0 font-medium">{title}</p>
        </ConfirmButton>
      )}
    </li>
  );
}

export function GuestLinks() {
  const t = useT();
  const { data, loading, failed, refresh } = useAsync((signal) => fetchGuestLinks(signal), []);
  const showSkeleton = useDelayedLoading(loading && !data);

  useEffect(() => {
    const timer = window.setInterval(() => void refresh(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [refresh]);

  return (
    <Section
      heading="guestLinksHeading"
      lead="guestLinksLead"
      actions={
        <Button variant="outline" size="sm" onClick={() => void refresh()}>
          {t("refresh")}
        </Button>
      }
    >
      {loading && !data ? (
        showSkeleton && <Skeleton className="h-40 w-full" />
      ) : failed && !data ? (
        <ErrorState message="guestLinksUnavailable" onRetry={() => void refresh()} />
      ) : !data?.length ? (
        <EmptyState message="guestLinksEmpty" />
      ) : (
        <ul className="m-0 list-none space-y-3 p-0">
          {data.map((link) => (
            <GuestLinkRow key={link.id} link={link} onChanged={() => void refresh()} />
          ))}
        </ul>
      )}
    </Section>
  );
}

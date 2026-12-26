import { Bell } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer, PageHeader, StateView } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/select";
import { fetchNotifications, markNotificationRead, respondExtension } from "@/lib/graphql";
import { fetchNotification } from "@/lib/graphql/subscriptionNotifications";
import type { ExtensionGrantOption, NotificationInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { NotificationComposer } from "../components/NotificationComposer";
import {
  NotificationPreferences,
  notificationKindLabel,
} from "../components/NotificationPreferences";
import { SubscriptionNotificationSettings } from "../components/SubscriptionNotificationSettings";
import { ViewerActions } from "../components/ViewerActions";
import { mediaPath } from "../lib/mediaAddress";
import {
  decidePartyRequest,
  getWatchParty,
  joinWatchParty,
  leaveParty,
  useWatchPartyState,
} from "../player/watchPartyStore";

const NOTIFICATION_INBOX_LIMIT = 100;
const NOTIFICATIONS_CHANGED_EVENT = "beamfall:notifications-changed";
/**
 * Fallback poll interval for an open, visible inbox. Live `client.invalidate`
 * (`notifications-changed`) events drive immediate refreshes; this timer is
 * only the slow fallback (CORE-2344).
 */
export const NOTIFICATION_INBOX_POLL_MS = 5 * 60_000;

// ADR-0039 fallback inbox: durable, reveal-filtered, per-Profile notifications
// for clients that do not grant push or return to the app later.
export function NotificationsPage() {
  const t = useT();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const eventID = params.get("eventId");
  const [compose, setCompose] = useState<"closed" | "open" | "sent">("closed");
  const [missingEvent, setMissingEvent] = useState<string | null>(null);
  const refreshID = useRef(0);
  const [notifications, setNotifications] = useState<NotificationInfo[]>([]);
  const [joiningID, setJoiningID] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const selfDispatchRef = useRef(false);

  const refreshNotifications = useCallback(
    async (showLoading = false) => {
      const request = ++refreshID.current;
      setError(null);
      if (showLoading) setLoading(true);
      try {
        // A push can outlive the first inbox page. Reauthorize its detail on
        // each refresh so a hidden or expired item never stays pinned.
        const [page, selected] = await Promise.all([
          fetchNotifications({ limit: NOTIFICATION_INBOX_LIMIT }),
          eventID ? fetchNotification(eventID).catch(() => null) : null,
        ]);
        if (request !== refreshID.current) return;
        const item = selected && selected.id === eventID ? selected : null;
        setMissingEvent(item ? null : eventID);
        if (
          item &&
          (item.kind === "subscription-new" || item.kind === "watchlist-arrival") &&
          item.ref
        ) {
          navigate(mediaPath("media", item.ref), { replace: true });
          return;
        }
        const rows = eventID ? page.filter((row) => row.id !== eventID) : page;
        setNotifications(item ? [item, ...rows] : rows);
      } catch {
        if (request !== refreshID.current) return;
        setNotifications([]);
        setError(t("notificationsError"));
      } finally {
        if (request === refreshID.current) setLoading(false);
      }
    },
    [t, eventID, navigate],
  );

  useEffect(() => {
    void refreshNotifications(true);
    return () => {
      refreshID.current++;
    };
  }, [refreshNotifications]);

  useEffect(() => {
    function refreshIfForeground() {
      if (document.visibilityState === "hidden") return;
      void refreshNotifications();
    }
    function refreshOnEvent() {
      if (selfDispatchRef.current) return;
      void refreshNotifications();
    }
    const poll = window.setInterval(refreshIfForeground, NOTIFICATION_INBOX_POLL_MS);
    window.addEventListener("focus", refreshIfForeground);
    window.addEventListener(NOTIFICATIONS_CHANGED_EVENT, refreshOnEvent);
    document.addEventListener("visibilitychange", refreshIfForeground);
    return () => {
      window.clearInterval(poll);
      window.removeEventListener("focus", refreshIfForeground);
      window.removeEventListener(NOTIFICATIONS_CHANGED_EVENT, refreshOnEvent);
      document.removeEventListener("visibilitychange", refreshIfForeground);
    };
  }, [refreshNotifications]);

  async function onMarkRead(id: string) {
    setError(null);
    try {
      const result = await markNotificationRead(id);
      if (result.found) {
        setNotifications((rows) =>
          rows.map((row) => (row.id === id ? { ...row, read: true } : row)),
        );
        selfDispatchRef.current = true;
        try {
          window.dispatchEvent(new Event(NOTIFICATIONS_CHANGED_EVENT));
        } finally {
          selfDispatchRef.current = false;
        }
        return;
      }
      await refreshNotifications();
    } catch {
      setError(t("notificationsMarkReadError"));
    }
  }

  // Join a Watch Party from its invite (CORE-1677), leaving any other party first.
  async function onJoinParty(notification: NotificationInfo) {
    if (joiningID) return;
    setError(null);
    setJoiningID(notification.id);
    const currentParty = getWatchParty();
    if (
      currentParty.status !== "idle" &&
      currentParty.partyID !== notification.ref &&
      !(await leaveParty())
    ) {
      setJoiningID("");
      setError(t("watchPartyLeaveError"));
      return;
    }
    const item = await joinWatchParty(notification.ref);
    setJoiningID("");
    if (!item) {
      const party = getWatchParty();
      setError(
        party.error === "home-network"
          ? t("watchPartyHomeNetworkOnly")
          : t("watchPartyFailed", { reason: party.errorDetail }),
      );
      return;
    }
    if (!notification.read) void onMarkRead(notification.id);
    navigate(mediaPath("watch", item), { state: { selectPartyTitle: false } });
  }

  // Approve or decline a member's request from its notification (CORE-1765).
  // Either way the request is answered, so the notification is marked read.
  async function onDecideRequest(notification: NotificationInfo, approve: boolean) {
    setError(null);
    const { requestID } = partyRequestRef(notification.ref);
    if (!(await decidePartyRequest(requestID, approve))) {
      setError(t("watchPartyFailed", { reason: getWatchParty().errorDetail }));
      return;
    }
    if (!notification.read) void onMarkRead(notification.id);
  }

  // Approve or deny a managed profile's request for more time. The ref carries
  // the approval nonce the server checks; the first adult to answer wins.
  async function onRespondExtension(
    notification: NotificationInfo,
    approve: boolean,
    grant: ExtensionGrantOption,
  ) {
    setError(null);
    try {
      await respondExtension(notification.ref, approve, approve ? grant : undefined);
    } catch {
      setError(t("extensionRespondError"));
      return;
    }
    if (!notification.read) void onMarkRead(notification.id);
  }

  const unreadCount = notifications.filter((row) => !row.read).length;

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="medium">
        <PageHeader
          title={t("notificationsTitle")}
          subtitle={t("notificationsLead")}
          actions={
            compose !== "open" && (
              <Button onClick={() => setCompose("open")}>{t("notificationCompose")}</Button>
            )
          }
        />
        {compose === "open" && (
          <NotificationComposer
            onCancel={() => setCompose("closed")}
            onSent={() => {
              setCompose("sent");
              void refreshNotifications();
            }}
          />
        )}
        {compose === "sent" && <InlineAlert tone="success">{t("notificationSent")}</InlineAlert>}

        <SubscriptionNotificationSettings />
        <NotificationPreferences />
        {eventID && missingEvent === eventID && (
          <InlineAlert tone="info">{t("notificationUnavailable")}</InlineAlert>
        )}

        <section aria-labelledby="notifications-inbox" className="flex flex-col gap-3">
          <div className="flex items-center justify-between gap-3">
            <div className="flex min-w-0 items-baseline gap-3">
              <h2 id="notifications-inbox" className="text-[17px] font-semibold">
                {t("notificationsInboxHeading")}
              </h2>
              <span className="text-sm text-[var(--text-muted)]">
                {t("notificationsUnreadCount", { count: unreadCount })}
              </span>
            </div>
            <Button variant="outline" size="sm" onClick={() => void refreshNotifications(true)}>
              {t("refresh")}
            </Button>
          </div>
          {error && <InlineAlert tone="danger">{error}</InlineAlert>}
          {loading ? (
            <p className="text-sm text-[var(--text-muted)]">{t("loading")}</p>
          ) : notifications.length === 0 ? (
            <StateView
              kind="empty"
              icon={<Bell aria-hidden className="size-6 text-[var(--text-muted)]" />}
              description={t("notificationsEmpty")}
            />
          ) : (
            <ul className="settings-group">
              {notifications.map((notification) => (
                <NotificationRow
                  key={notification.id}
                  notification={notification}
                  onMarkRead={onMarkRead}
                  joining={joiningID === notification.id}
                  onJoinParty={onJoinParty}
                  onDecideRequest={onDecideRequest}
                  onRespondExtension={onRespondExtension}
                />
              ))}
            </ul>
          )}
        </section>
      </PageContainer>
    </AppShell>
  );
}

function NotificationRow({
  notification,
  onMarkRead,
  joining,
  onJoinParty,
  onDecideRequest,
  onRespondExtension,
}: {
  notification: NotificationInfo;
  onMarkRead: (id: string) => void;
  joining: boolean;
  onJoinParty: (notification: NotificationInfo) => void;
  onDecideRequest: (notification: NotificationInfo, approve: boolean) => void;
  onRespondExtension: (
    notification: NotificationInfo,
    approve: boolean,
    grant: ExtensionGrantOption,
  ) => Promise<void>;
}) {
  const t = useT();
  const [grant, setGrant] = useState<ExtensionGrantOption>("finish-item");
  const [responding, setResponding] = useState(false);
  const extension =
    notification.kind === "extension-request" && notification.ref !== "" && !notification.read;
  async function respond(approve: boolean) {
    setResponding(true);
    try {
      await onRespondExtension(notification, approve, grant);
    } finally {
      setResponding(false);
    }
  }
  const party = useWatchPartyState();
  const joinLabel =
    party.status !== "idle" && party.partyID !== notification.ref
      ? "watchPartyLeaveAndJoin"
      : "watchPartyJoin";
  // Requests filed before they had their own kind arrived as invites to the
  // host's own party; those are not invites.
  const newEntries = notification.kind === "subscription-new";
  const arrival = notification.kind === "watchlist-arrival";
  const joinable =
    notification.kind === "watch-party-invite" &&
    notification.ref !== "" &&
    !(party.isHost && party.partyID === notification.ref);
  // A request can be decided only while this viewer still hosts its party.
  const request =
    notification.kind === "watch-party-request" ? partyRequestRef(notification.ref) : null;
  const decidable =
    request !== null &&
    request.requestID !== "" &&
    party.status === "active" &&
    party.isHost &&
    party.partyID === request.partyID;
  return (
    <li className="settings-row flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div className="flex min-w-0 gap-3">
        <span
          aria-hidden
          className={
            "mt-[7px] size-2 shrink-0 rounded-full " +
            (notification.read ? "bg-transparent" : "bg-[var(--accent)]")
          }
        />
        <div className="flex min-w-0 flex-col gap-1 [overflow-wrap:anywhere]">
          <div className="flex flex-wrap items-center gap-x-2 text-xs text-[var(--text-muted)]">
            {!newEntries && <span>{notificationKindLabel(notification.kind, t)}</span>}
            {notification.kind === "event" && notification.ref && (
              <span className="break-all">{notification.ref}</span>
            )}
            {!notification.read && <span className="sr-only">{t("notificationsUnread")}</span>}
            <span aria-hidden>·</span>
            <span>{formatDateTime(notification.createdAt)}</span>
          </div>
          <span className="text-sm font-medium text-[var(--text-primary)]">
            {newEntries ? t("notificationNewEntries") : notification.title}
          </span>
          {newEntries && (notification.mediaCount ?? 0) > 1 && (
            <span className="text-sm text-[var(--text-secondary)]">
              {t("notificationBatchCount", { count: notification.mediaCount ?? 0 })}
            </span>
          )}
          {arrival && (notification.mediaCount ?? 0) > 1 && (
            <span className="text-sm text-[var(--text-secondary)]">
              {t("notificationArrivalCount", { count: notification.mediaCount ?? 0 })}
            </span>
          )}
          {notification.body && (
            <span className="text-sm text-[var(--text-secondary)]">{notification.body}</span>
          )}
        </div>
      </div>
      <div className="flex gap-2 self-start sm:self-center">
        {newEntries && notification.ref && (
          <Link className="text-sm underline" to={mediaPath("media", notification.ref)}>
            {t("notificationOpenMedia")}
          </Link>
        )}
        {arrival && notification.ref && (
          <Link className="text-sm underline" to={mediaPath("media", notification.ref)}>
            {t("notificationOpenNewest")}
          </Link>
        )}
        {notification.kind === "access-request" && notification.ref && (
          <Link
            className="text-sm underline"
            to={`/console/access?request=${encodeURIComponent(notification.ref)}`}
          >
            {t("notificationOpenAccessRequest")}
          </Link>
        )}
        {joinable && (
          <Button size="sm" disabled={joining} onClick={() => onJoinParty(notification)}>
            {t(joining ? "watchPartyJoining" : joinLabel)}
          </Button>
        )}
        {decidable && (
          <>
            <Button size="sm" onClick={() => onDecideRequest(notification, true)}>
              {t("watchPartyApprove")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => onDecideRequest(notification, false)}
            >
              {t("watchPartyDecline")}
            </Button>
          </>
        )}
        {extension && (
          <>
            <NativeSelect
              size="sm"
              aria-label={t("extensionGrantLabel")}
              value={grant}
              disabled={responding}
              onValueChange={(value) => setGrant(value as ExtensionGrantOption)}
            >
              <option value="finish-item">{t("extensionGrantFinish")}</option>
              <option value="+15">{t("extensionGrant15")}</option>
              <option value="+30">{t("extensionGrant30")}</option>
              <option value="+60">{t("extensionGrant60")}</option>
            </NativeSelect>
            <Button size="sm" disabled={responding} onClick={() => void respond(true)}>
              {responding ? t("extensionRespondSaving") : t("extensionRespondApprove")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={responding}
              onClick={() => void respond(false)}
            >
              {t("extensionRespondDeny")}
            </Button>
          </>
        )}
        {!notification.read && (
          <Button variant="outline" size="sm" onClick={() => onMarkRead(notification.id)}>
            {t("notificationsMarkRead")}
          </Button>
        )}
      </div>
    </li>
  );
}

/** Splits a watch-party-request ref, "<party id>:<request id>". */
function partyRequestRef(ref: string): { partyID: string; requestID: string } {
  const at = ref.lastIndexOf(":");
  return at < 0
    ? { partyID: ref, requestID: "" }
    : { partyID: ref.slice(0, at), requestID: ref.slice(at + 1) };
}

function formatDateTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString();
}

import type { ReactNode } from "react";
import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useParams } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import { fetchNotifications, markNotificationRead, respondExtension } from "@/lib/graphql";
import {
  fetchNotification,
  fetchNotificationPreferences,
  fetchSubscriptionNotificationSettings,
  saveSubscriptionNotificationSettings,
} from "@/lib/graphql/subscriptionNotifications";
import { I18nProvider } from "@/lib/i18n";
import {
  decidePartyRequest,
  getWatchParty,
  joinWatchParty,
  type WatchPartyState,
} from "../player/watchPartyStore";
import { NOTIFICATION_INBOX_POLL_MS, NotificationsPage } from "./NotificationsPage";

// jsdom has no ResizeObserver; the Radix Checkbox (via react-use-size) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

vi.mock("../components/ViewerActions", () => ({
  ViewerActions: () => null,
}));

vi.mock("../player/watchPartyStore", () => ({
  getWatchParty: vi.fn(),
  joinWatchParty: vi.fn(),
  decidePartyRequest: vi.fn(),
  useWatchPartyState: () => vi.mocked(getWatchParty)(),
}));

vi.mock("@/lib/graphql", () => ({
  fetchNotifications: vi.fn(),
  markNotificationRead: vi.fn(),
  respondExtension: vi.fn(),
}));

vi.mock("@/lib/graphql/subscriptionNotifications", () => ({
  fetchNotification: vi.fn(),
  fetchSubscriptionNotificationSettings: vi.fn(),
  saveSubscriptionNotificationSettings: vi.fn(),
  fetchNotificationPreferences: vi.fn(),
  saveNotificationPreference: vi.fn(),
}));

const disabledSettings = {
  enabled: false,
  quietStart: "",
  quietEnd: "",
  timeZone: "",
  webPushKey: "",
};

const unreadNotification = {
  id: "notification-1",
  kind: "extension-request",
  title: "More time requested",
  body: "A profile requested more time.",
  ref: "request-1",
  createdAt: "2026-06-17T12:00:00Z",
  read: false,
};

const inviteNotification = {
  id: "notification-2",
  kind: "watch-party-invite",
  title: "Join the party",
  body: "A profile invited you to a Watch Party.",
  ref: "party-1",
  createdAt: "2026-06-17T12:05:00Z",
  read: false,
};

const idleParty: WatchPartyState = {
  status: "idle",
  partyID: "",
  isHost: false,
  lead: false,
  leadOffer: null,
  joinCode: "",
  joinCodeExpiresAtMS: 0,
  timeline: null,
  members: [],
  invited: [],
  offsetMS: 0,
  error: "",
  errorDetail: "",
  notice: "",
  noticeName: "",
  requests: [],
};

const requestNotification = {
  id: "notification-3",
  kind: "watch-party-request",
  title: "Watch Party seek request",
  body: "Guest",
  ref: "party-1:req-9",
  createdAt: "2026-06-17T12:10:00Z",
  read: false,
};

const hostingParty: WatchPartyState = {
  ...idleParty,
  status: "active",
  partyID: "party-1",
  isHost: true,
};

beforeEach(() => {
  vi.mocked(fetchNotification).mockReset();
  vi.mocked(fetchSubscriptionNotificationSettings).mockResolvedValue(disabledSettings);
  vi.mocked(fetchNotificationPreferences).mockResolvedValue([]);
  vi.mocked(saveSubscriptionNotificationSettings).mockReset();
  vi.mocked(getWatchParty).mockReset();
  vi.mocked(joinWatchParty).mockReset();
  vi.mocked(decidePartyRequest).mockReset();
  vi.mocked(getWatchParty).mockReturnValue(idleParty);
  vi.mocked(fetchNotifications).mockReset();
  vi.mocked(markNotificationRead).mockReset();
  vi.mocked(fetchNotifications).mockResolvedValue([unreadNotification]);
  vi.mocked(markNotificationRead).mockResolvedValue({
    id: "notification-1",
    found: true,
  });
});

describe("NotificationsPage", () => {
  it("retries the same device event with the same key and retains the draft", async () => {
    const user = userEvent.setup();
    const targets = vi
      .spyOn(api, "getJSON")
      .mockResolvedValue({ devices: [{ id: "tv", name: "Living room" }] });
    const send = vi
      .spyOn(api, "postJSON")
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue({ id: "opaque" });
    try {
      renderNotificationsPage();
      await user.click(screen.getByRole("button", { name: "New message" }));
      await user.selectOptions(
        screen.getByLabelText("To"),
        await screen.findByRole("option", { name: "Living room" }),
      );
      await user.type(screen.getByLabelText("Title"), "Ready");
      await user.type(screen.getByLabelText("Message"), "Open the library");
      await user.type(screen.getByLabelText("Event type (optional)"), "download.ready");
      await user.click(screen.getByRole("button", { name: "Send" }));
      expect(await screen.findByText(/Could not confirm delivery/)).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Send" }));
      expect(await screen.findByText("Notification sent.")).toBeVisible();
      expect(targets).toHaveBeenCalledWith("/api/notifications/targets", expect.anything());
      expect(send).toHaveBeenCalledTimes(2);
      expect(send.mock.calls[0]).toEqual([
        "/api/notifications/send",
        {
          deviceId: "tv",
          title: "Ready",
          body: "Open the library",
          eventType: "download.ready",
          idempotencyKey: expect.stringMatching(/^[a-f0-9]{32}$/),
        },
      ]);
      expect(send.mock.calls[1]).toEqual(send.mock.calls[0]);
    } finally {
      targets.mockRestore();
      send.mockRestore();
    }
  });

  it("requires an explicit destination and omits the device on a profile message", async () => {
    const user = userEvent.setup();
    const targets = vi.spyOn(api, "getJSON").mockResolvedValue({ devices: [] });
    const send = vi.spyOn(api, "postJSON").mockResolvedValue({ id: "opaque" });
    try {
      renderNotificationsPage();
      await user.click(screen.getByRole("button", { name: "New message" }));
      await user.type(screen.getByLabelText("Title"), "Hi");
      expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
      await user.selectOptions(screen.getByLabelText("To"), "profile");
      fireEvent.change(screen.getByLabelText("Title"), { target: { value: "é".repeat(81) } });
      expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
      fireEvent.change(screen.getByLabelText("Title"), { target: { value: "Hi" } });
      await user.click(screen.getByRole("button", { name: "Send" }));
      expect(await screen.findByText("Notification sent.")).toBeVisible();
      expect(JSON.parse(JSON.stringify(send.mock.calls[0]?.[1]))).toEqual({
        title: "Hi",
        idempotencyKey: expect.any(String),
      });
    } finally {
      targets.mockRestore();
      send.mockRestore();
    }
  });

  it("renders an authenticated event as inert text after a push click", async () => {
    vi.mocked(fetchNotification).mockResolvedValue({
      ...unreadNotification,
      id: "opaque",
      kind: "event",
      ref: "play.media",
    });
    vi.mocked(fetchNotifications).mockResolvedValue([
      { ...unreadNotification, id: "opaque", kind: "event", ref: "play.media" },
    ]);
    renderNotificationsPage("/notifications?eventId=opaque");
    expect(await screen.findByText("play.media")).toBeVisible();
    expect(screen.queryByRole("link", { name: "play.media" })).toBeNull();
    expect(
      screen.queryByText("This notification is unavailable for your current profile."),
    ).toBeNull();
  });

  it.each(["message", "event"])(
    "opens an older %s outside the inbox page and rechecks visibility",
    async (kind) => {
      const user = userEvent.setup();
      vi.mocked(fetchNotifications).mockResolvedValue(
        Array.from({ length: 100 }, (_, i) => ({
          ...unreadNotification,
          id: String(i),
          kind: "message",
          read: true,
        })),
      );
      vi.mocked(fetchNotification).mockResolvedValue({
        ...unreadNotification,
        id: "old",
        kind,
        title: "Older alert",
        body: "Outside the page",
        ref: kind === "event" ? "job.done" : "",
      });
      renderNotificationsPage("/notifications?eventId=old");
      expect(await screen.findByText("Older alert")).toBeVisible();
      expect(screen.getByText("Outside the page")).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Mark read" }));
      expect(markNotificationRead).toHaveBeenCalledWith("old");
      await waitFor(() => expect(screen.queryByRole("button", { name: "Mark read" })).toBeNull());
      vi.mocked(fetchNotification).mockResolvedValue(null);
      fireEvent.focus(window);
      await waitFor(() => expect(screen.queryByText("Older alert")).toBeNull());
    },
  );

  it("saves the Profile opt-in", async () => {
    const user = userEvent.setup();
    vi.mocked(saveSubscriptionNotificationSettings).mockResolvedValue({
      ...disabledSettings,
      enabled: true,
    });
    renderNotificationsPage();

    const enabled = await screen.findByRole("checkbox", { name: "Notify me about new episodes" });
    expect(enabled).not.toBeChecked();
    await user.click(enabled);
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Notification settings saved.")).toBeVisible();
    expect(saveSubscriptionNotificationSettings).toHaveBeenCalledWith({
      ...disabledSettings,
      enabled: true,
    });
  });

  it("opens Media only after resolving the opaque push event", async () => {
    vi.mocked(fetchNotification).mockResolvedValue({
      ...unreadNotification,
      id: "event-handle",
      kind: "subscription-new",
      ref: "media-new",
    });
    renderNotificationsPage("/notifications?eventId=event-handle");

    expect(await screen.findByText("player media-new")).toBeVisible();
    expect(fetchNotification).toHaveBeenCalledWith("event-handle");
  });

  it("opens the newest arrival from a watchlist-arrival push event", async () => {
    vi.mocked(fetchNotification).mockResolvedValue({
      ...unreadNotification,
      id: "event-arrival",
      kind: "watchlist-arrival",
      ref: "media-arrived",
    });
    renderNotificationsPage("/notifications?eventId=event-arrival");

    expect(await screen.findByText("player media-arrived")).toBeVisible();
  });

  it("renders a watchlist arrival with its count and newest link", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([
      {
        ...unreadNotification,
        id: "arrival-1",
        kind: "watchlist-arrival",
        title: "New arrivals in a watchlisted title",
        body: "Arrival Show",
        ref: "media-arrived",
        mediaCount: 3,
      },
    ]);
    renderNotificationsPage();

    expect(await screen.findByText("New arrivals in a watchlisted title")).toBeVisible();
    expect(screen.getByText("Watchlist arrival")).toBeVisible();
    expect(screen.getByText("3 new items")).toBeVisible();
    expect(screen.getByRole("link", { name: "Open newest" })).toHaveAttribute(
      "href",
      "/media/media-arrived",
    );
  });

  it("shows the localized fallback when an event is unavailable", async () => {
    vi.mocked(fetchNotification).mockResolvedValue(null);
    renderNotificationsPage("/notifications?eventId=event-handle");

    expect(
      await screen.findByText("This notification is unavailable for your current profile."),
    ).toBeVisible();
  });

  it("renders the inbox and unread count from the notification query", async () => {
    renderNotificationsPage();

    expect(await screen.findByText("More time requested")).toBeVisible();
    expect(screen.getByText("Extension request")).toBeVisible();
    expect(screen.getByText("1 unread")).toBeVisible();
    expect(fetchNotifications).toHaveBeenCalledWith({ limit: 100 });
  });

  it("marks an unread notification read in place", async () => {
    const user = userEvent.setup();
    renderNotificationsPage();

    await user.click(await screen.findByRole("button", { name: "Mark read" }));

    expect(markNotificationRead).toHaveBeenCalledWith("notification-1");
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Mark read" })).toBeNull();
    });
    expect(screen.getByText("0 unread")).toBeVisible();
  });

  it("refreshes when the browser returns to the foreground", async () => {
    renderNotificationsPage();
    await screen.findByText("More time requested");

    fireEvent.focus(window);

    await waitFor(() => {
      expect(fetchNotifications).toHaveBeenCalledTimes(2);
    });
  });

  // The server sends no event for a new notification, so an open inbox reads
  // it again on a timer while it is visible (CORE-2322).
  it("shows a notification that arrives while the inbox is open", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      renderNotificationsPage();
      await screen.findByText("More time requested");
      vi.mocked(fetchNotifications).mockResolvedValue([inviteNotification, unreadNotification]);

      vi.advanceTimersByTime(NOTIFICATION_INBOX_POLL_MS);

      expect(await screen.findByText("Join the party")).toBeVisible();
      expect(screen.getByText("2 unread")).toBeVisible();
    } finally {
      vi.useRealTimers();
    }
  });

  it("refreshes immediately on beamfall:notifications-changed without advancing timers", async () => {
    renderNotificationsPage();
    await screen.findByText("More time requested");
    vi.mocked(fetchNotifications).mockResolvedValue([inviteNotification, unreadNotification]);

    window.dispatchEvent(new Event("beamfall:notifications-changed"));

    expect(await screen.findByText("Join the party")).toBeVisible();
    expect(screen.getByText("2 unread")).toBeVisible();
  });

  it("offers Join only on a Watch Party invite", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([unreadNotification, inviteNotification]);
    renderNotificationsPage();
    await screen.findByText("Join the party");

    expect(screen.getAllByRole("button", { name: "Join" })).toHaveLength(1);
  });

  it("joins a Watch Party from its invite and opens the player on the party's title (CORE-1677)", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchNotifications).mockResolvedValue([inviteNotification]);
    vi.mocked(joinWatchParty).mockResolvedValue("media-7");
    renderNotificationsPage();

    await user.click(await screen.findByRole("button", { name: "Join" }));

    expect(joinWatchParty).toHaveBeenCalledWith("party-1");
    expect(await screen.findByText("player media-7")).toBeVisible();
    expect(markNotificationRead).toHaveBeenCalledWith("notification-2");
  });

  it("says Watch Party is home-network only when the join is refused", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchNotifications).mockResolvedValue([inviteNotification]);
    vi.mocked(joinWatchParty).mockResolvedValue(null);
    vi.mocked(getWatchParty).mockReturnValue({ ...idleParty, error: "home-network" });
    renderNotificationsPage();

    await user.click(await screen.findByRole("button", { name: "Join" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Watch Party works on your home network only.",
    );
    expect(screen.queryByText(/^player /)).toBeNull();
  });

  it("does not offer a host Join on its own party's requests", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([inviteNotification]);
    vi.mocked(getWatchParty).mockReturnValue({
      ...idleParty,
      status: "active",
      partyID: "party-1",
      isHost: true,
    });
    renderNotificationsPage();
    await screen.findByText("Join the party");

    expect(screen.queryByRole("button", { name: "Join" })).toBeNull();
  });

  it("labels a request with its own kind and lets the hosting viewer approve it (CORE-1765)", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchNotifications).mockResolvedValue([requestNotification]);
    vi.mocked(getWatchParty).mockReturnValue(hostingParty);
    vi.mocked(decidePartyRequest).mockResolvedValue(true);
    vi.mocked(markNotificationRead).mockResolvedValue({ id: "notification-3", found: true });
    renderNotificationsPage();

    expect(await screen.findByText("Watch Party request")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Join" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Approve" }));

    expect(decidePartyRequest).toHaveBeenCalledWith("req-9", true);
    await waitFor(() => expect(markNotificationRead).toHaveBeenCalledWith("notification-3"));
  });

  it("declines a request from its notification", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchNotifications).mockResolvedValue([requestNotification]);
    vi.mocked(getWatchParty).mockReturnValue(hostingParty);
    vi.mocked(decidePartyRequest).mockResolvedValue(true);
    renderNotificationsPage();

    await user.click(await screen.findByRole("button", { name: "Decline" }));
    expect(decidePartyRequest).toHaveBeenCalledWith("req-9", false);
  });

  it("offers no decision once this viewer no longer hosts the party", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([requestNotification]);
    vi.mocked(getWatchParty).mockReturnValue({ ...hostingParty, isHost: false });
    renderNotificationsPage();
    await screen.findByText("Watch Party seek request");

    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  });

  // feature:access-request-grant
  it("lets an adult approve an extension request with a chosen grant", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([
      { ...unreadNotification, ref: "ext-1:nonce" },
    ]);
    vi.mocked(respondExtension).mockResolvedValue({
      id: "ext-1",
      profileID: "p2",
      triggerSource: "schedule",
      status: "approved",
      grantMinutes: 30,
      createdAt: "",
      expiresAt: "",
      responder: "p1",
    });
    vi.mocked(markNotificationRead).mockResolvedValue({ id: "notification-1", found: true });
    const user = userEvent.setup();
    renderNotificationsPage();
    await user.selectOptions(await screen.findByLabelText("Extra time"), "+30");
    await user.click(screen.getByRole("button", { name: "Approve" }));
    expect(respondExtension).toHaveBeenCalledWith("ext-1:nonce", true, "+30");
    await waitFor(() => expect(markNotificationRead).toHaveBeenCalledWith("notification-1"));
  });

  // feature:access-request-grant
  it("lets an adult deny an extension request", async () => {
    vi.mocked(fetchNotifications).mockResolvedValue([
      { ...unreadNotification, ref: "ext-1:nonce" },
    ]);
    vi.mocked(respondExtension).mockResolvedValue({
      id: "ext-1",
      profileID: "p2",
      triggerSource: "schedule",
      status: "denied",
      grantMinutes: 0,
      createdAt: "",
      expiresAt: "",
      responder: "p1",
    });
    vi.mocked(markNotificationRead).mockResolvedValue({ id: "notification-1", found: true });
    const user = userEvent.setup();
    renderNotificationsPage();
    await user.click(await screen.findByRole("button", { name: "Deny" }));
    expect(respondExtension).toHaveBeenCalledWith("ext-1:nonce", false, undefined);
  });
});

function WatchStub() {
  const { id } = useParams();
  return <p>player {id}</p>;
}

function renderNotificationsPage(path = "/notifications") {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <I18nProvider>
        <Routes>
          <Route path="/notifications" element={<NotificationsPage />} />
          <Route path="/watch/:id" element={<WatchStub />} />
          <Route path="/media/:id" element={<WatchStub />} />
        </Routes>
      </I18nProvider>
    </MemoryRouter>,
  );
}

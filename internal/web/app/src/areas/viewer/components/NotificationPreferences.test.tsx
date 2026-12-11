import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fetchNotificationPreferences,
  saveNotificationPreference,
} from "@/lib/graphql/subscriptionNotifications";
import { I18nProvider } from "@/lib/i18n";
import { NotificationPreferences } from "./NotificationPreferences";

vi.mock("@/lib/graphql/subscriptionNotifications", () => ({
  fetchNotificationPreferences: vi.fn(),
  saveNotificationPreference: vi.fn(),
}));

const defaults = [
  { kind: "subscription-new", inbox: true, push: true },
  { kind: "watchlist-arrival", inbox: true, push: true },
  { kind: "system", inbox: true, push: true },
];

function renderPreferences() {
  return render(
    <I18nProvider>
      <NotificationPreferences />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchNotificationPreferences).mockReset();
  vi.mocked(saveNotificationPreference).mockReset();
  vi.mocked(fetchNotificationPreferences).mockResolvedValue(defaults);
});

describe("NotificationPreferences", () => {
  it("lists every kind with inbox and push on by default", async () => {
    renderPreferences();

    expect(await screen.findByRole("checkbox", { name: "Watchlist arrival: Inbox" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Watchlist arrival: Push" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "New episodes: Push" })).toBeEnabled();
    expect(screen.getAllByRole("checkbox")).toHaveLength(defaults.length * 2);
  });

  it("turning the inbox off turns push off and disables it", async () => {
    const user = userEvent.setup();
    vi.mocked(saveNotificationPreference).mockResolvedValue([
      defaults[0],
      { kind: "watchlist-arrival", inbox: false, push: false },
      defaults[2],
    ]);
    renderPreferences();

    await user.click(await screen.findByRole("checkbox", { name: "Watchlist arrival: Inbox" }));

    expect(saveNotificationPreference).toHaveBeenCalledWith({
      kind: "watchlist-arrival",
      inbox: false,
      push: false,
    });
    const push = screen.getByRole("checkbox", { name: "Watchlist arrival: Push" });
    await waitFor(() => expect(push).toBeDisabled());
    expect(push).not.toBeChecked();
  });

  it("saves push alone and reports a failed save", async () => {
    const user = userEvent.setup();
    vi.mocked(saveNotificationPreference).mockRejectedValue(new Error("offline"));
    renderPreferences();

    await user.click(await screen.findByRole("checkbox", { name: "System: Push" }));

    expect(saveNotificationPreference).toHaveBeenCalledWith({
      kind: "system",
      inbox: true,
      push: false,
    });
    expect(
      await screen.findByText("Could not save or load notification preferences."),
    ).toBeVisible();
  });
});

// @vitest-environment jsdom
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import {
  decideNotificationService,
  fetchNotificationServices,
  type NotificationService,
} from "@/lib/notificationServices";
import { NotificationServices } from "./NotificationServices";

vi.mock("@/lib/notificationServices", () => ({
  fetchNotificationServices: vi.fn(),
  decideNotificationService: vi.fn(),
}));

const pending: NotificationService = {
  id: "ABCDEFGHIJKLMNOPQRSTUV2345",
  name: "Job watcher",
  profileID: "profile-default",
  deviceID: "device-tv",
  eventType: "job.ready",
  expiresAt: "2028-01-01T11:00:00Z",
  status: "pending",
};

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(fetchNotificationServices).mockResolvedValue([pending]);
  vi.mocked(decideNotificationService).mockResolvedValue({ id: pending.id });
});

it("requires verification of the full ID and destination before approval, then allows revocation", async () => {
  const user = userEvent.setup();
  render(
    <I18nProvider>
      <NotificationServices />
    </I18nProvider>,
  );
  await user.click(await screen.findByRole("button", { name: "Approve" }));
  const prompt = within(await screen.findByRole("alertdialog"));
  for (const detail of [pending.id, pending.profileID, pending.deviceID, pending.eventType]) {
    expect(prompt.getByText(detail)).toBeTruthy();
  }
  expect(decideNotificationService).not.toHaveBeenCalled();
  vi.mocked(fetchNotificationServices).mockResolvedValue([{ ...pending, status: "approved" }]);
  await user.click(prompt.getByRole("button", { name: "Approve" }));
  expect(decideNotificationService).toHaveBeenCalledWith(pending.id, "approve");
  await user.click(await screen.findByRole("button", { name: "Revoke" }));
  vi.mocked(fetchNotificationServices).mockResolvedValue([{ ...pending, status: "revoked" }]);
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Revoke" }),
  );
  expect(decideNotificationService).toHaveBeenLastCalledWith(pending.id, "revoke");
  expect(await screen.findByText("Revoked")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("makes profile-wide scope explicit and offers denial with a retry on failure", async () => {
  const user = userEvent.setup();
  vi.mocked(fetchNotificationServices).mockResolvedValue([{ ...pending, deviceID: "" }]);
  vi.mocked(decideNotificationService).mockRejectedValueOnce(new Error("Offline"));
  render(
    <I18nProvider>
      <NotificationServices />
    </I18nProvider>,
  );
  expect(await screen.findByText("All devices")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Deny" }));
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Deny" }),
  );
  expect(decideNotificationService).toHaveBeenCalledWith(pending.id, "deny");
  expect(await screen.findByText("Offline")).toBeTruthy();
});

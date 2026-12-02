import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { setFollowNotifications } from "@/lib/graphql/subscriptionNotifications";
import { I18nProvider } from "@/lib/i18n";
import { FeedNotificationToggle } from "./FeedNotificationToggle";

vi.mock("@/lib/graphql/subscriptionNotifications", () => ({
  setFollowNotifications: vi.fn(),
}));

it("saves the current follow and shows the localized error on failure", async () => {
  const user = userEvent.setup();
  const follow = { id: "show", title: "Show", followed: true, newEntryRoute: "new" };
  const saved = { ...follow, newEntryNotifications: true };
  vi.mocked(setFollowNotifications).mockRejectedValueOnce(new Error("backend error"));
  vi.mocked(setFollowNotifications).mockResolvedValueOnce(saved);
  const onSaved = vi.fn();

  render(
    <I18nProvider>
      <FeedNotificationToggle follow={follow} onSaved={onSaved} />
    </I18nProvider>,
  );
  const checkbox = screen.getByRole("checkbox", {
    name: "Notify me about new episodes from this show",
  });
  await user.click(checkbox);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Could not save or load notification settings.",
  );
  await user.click(checkbox);
  expect(setFollowNotifications).toHaveBeenLastCalledWith("show", true);
  expect(onSaved).toHaveBeenCalledWith(saved);
});

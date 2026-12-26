import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchGuestLinks, type GuestLink, stopGuestLink } from "@/lib/guestLinks";
import { I18nProvider } from "@/lib/i18n";
import { GuestLinks } from "./GuestLinks";

vi.mock("@/lib/guestLinks", () => ({ fetchGuestLinks: vi.fn(), stopGuestLink: vi.fn() }));

const active: GuestLink = {
  id: "g-1",
  targetKind: "entity",
  targetID: "e-1",
  title: "Sample Show",
  createdAt: "2026-12-20T10:00:00Z",
  expiresAt: "2026-12-25T10:00:00Z",
  lastUsedAt: "2026-12-21T10:00:00Z",
  state: "active",
  maxViewers: 2,
  watching: 1,
};
const expired: GuestLink = {
  ...active,
  id: "g-2",
  title: "Old Film",
  state: "expired",
  lastUsedAt: undefined,
  watching: 0,
};

const renderSection = () =>
  render(
    <I18nProvider initialLocale="en">
      <GuestLinks />
    </I18nProvider>,
  );

beforeEach(() => {
  vi.mocked(fetchGuestLinks).mockResolvedValue([active, expired]);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("GuestLinks", () => {
  it("lists links with their state, end, last use and viewers", async () => {
    renderSection();
    const row = await screen.findByRole("listitem", { name: "Sample Show" });
    expect(within(row).getByText("Active")).toBeVisible();
    expect(within(row).getByText(/^Ends .*2026/)).toBeVisible();
    expect(within(row).getByText(/^Last used .*2026/)).toBeVisible();
    expect(within(row).getByText("Watching now: 1 of 2")).toBeVisible();
    const old = screen.getByRole("listitem", { name: "Old Film" });
    expect(within(old).getByText("Expired")).toBeVisible();
    expect(within(old).getByText("Never used")).toBeVisible();
    expect(within(old).queryByRole("button", { name: "Stop" })).toBeNull();
  });

  it("names a link whose item is hidden from this session", async () => {
    vi.mocked(fetchGuestLinks).mockResolvedValue([{ ...active, title: "" }]);
    renderSection();
    expect(await screen.findByRole("listitem", { name: "Hidden item" })).toBeVisible();
  });

  it("stops a link only after a confirmation", async () => {
    vi.mocked(stopGuestLink).mockResolvedValue({ ...active, state: "stopped" });
    renderSection();
    await userEvent.click(await screen.findByRole("button", { name: "Stop" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("Anyone watching with it is cut off.");
    expect(stopGuestLink).not.toHaveBeenCalled();
    vi.mocked(fetchGuestLinks).mockResolvedValue([
      { ...active, state: "stopped", stoppedAt: "2026-12-22T10:00:00Z", watching: 0 },
    ]);
    await userEvent.click(within(dialog).getByRole("button", { name: "Stop" }));
    expect(stopGuestLink).toHaveBeenCalledWith("g-1");
    await waitFor(() => expect(screen.getByText("Stopped")).toBeVisible());
  });

  it("has an empty state and an error state", async () => {
    vi.mocked(fetchGuestLinks).mockResolvedValue([]);
    renderSection();
    expect(await screen.findByText(/No guest links yet/)).toBeVisible();
    cleanup();
    vi.mocked(fetchGuestLinks).mockRejectedValue(new Error("offline"));
    renderSection();
    expect(await screen.findByText("Guest links could not be loaded.")).toBeVisible();
  });
});

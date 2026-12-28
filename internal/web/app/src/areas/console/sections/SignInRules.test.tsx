import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchConsoleConfig, setConsoleConfig } from "@/lib/graphql";
import type { ConsoleConfigInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SignInRules } from "./SignInRules";

vi.mock("@/lib/graphql", () => ({
  fetchConsoleConfig: vi.fn(),
  setConsoleConfig: vi.fn(),
}));

// jsdom has no ResizeObserver; the Radix Switch (via react-use-size) needs one.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

const savedConsole: ConsoleConfigInfo = {
  backgroundWorkers: 4,
  updateCheckEnabled: false,
  updateCheckChannel: "stable",
  remoteEnrollmentEnabled: true,
  viewerPairingCodesDisabled: false,
  eventsRetentionDays: 180,
  plugins: [],
};

beforeEach(() => {
  vi.mocked(fetchConsoleConfig).mockResolvedValue(savedConsole);
});

afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

function renderRules() {
  return render(
    <I18nProvider>
      <SignInRules />
    </I18nProvider>,
  );
}

const fold = (title: string) =>
  screen.getByRole("heading", { level: 2, name: title }).closest("details");

describe("Sign-in rule folds", () => {
  it("stay closed and say what is set", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue({
      ...savedConsole,
      lanViewerAutoJoin: false,
      sessionLifetimeDays: 30,
      adminSessionMinutes: 15,
    });
    renderRules();

    expect(await screen.findByText(/30 days.*15 minutes/)).toBeVisible();
    expect(fold("Sessions")).not.toHaveAttribute("open");
    expect(fold("How new devices join")).not.toHaveAttribute("open");
  });

  it("open when the settings cannot be loaded", async () => {
    vi.mocked(fetchConsoleConfig).mockRejectedValue(new Error("offline"));
    renderRules();

    await waitFor(() => expect(fold("Sessions")).toHaveAttribute("open"));
    expect(fold("How new devices join")).toHaveAttribute("open");
  });
});

describe("Session lengths", () => {
  it("shows the defaults when the server sends 30 days and 15 minutes", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue({
      ...savedConsole,
      sessionLifetimeDays: 30,
      adminSessionMinutes: 15,
    });
    renderRules();

    const signIn = screen.getByRole("combobox", { name: "Sign-in session length" });
    await waitFor(() => expect(signIn).toBeEnabled());
    expect(signIn).toHaveDisplayValue("30 days");
    expect(
      screen.getByRole("combobox", { name: "Server settings unlock length" }),
    ).toHaveDisplayValue("15 minutes");
    expect(
      screen.getByText(/keeps that access until you lock server settings/),
    ).toBeInTheDocument();
  });

  it("saves a changed length and shows it", async () => {
    vi.mocked(setConsoleConfig).mockResolvedValue({
      ...savedConsole,
      sessionLifetimeDays: 30,
      adminSessionMinutes: 480,
    });
    const user = userEvent.setup();
    renderRules();

    const unlock = screen.getByRole("combobox", { name: "Server settings unlock length" });
    await waitFor(() => expect(unlock).toBeEnabled());
    await user.selectOptions(unlock, "8 hours");

    expect(setConsoleConfig).toHaveBeenCalledWith({ adminSessionMinutes: 480 });
    await waitFor(() => expect(unlock).toHaveDisplayValue("8 hours"));
  });

  it("saves Never expire as 0 and keeps a saved off-list value as a choice", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue({
      ...savedConsole,
      sessionLifetimeDays: 45,
      adminSessionMinutes: 15,
    });
    vi.mocked(setConsoleConfig).mockResolvedValue({
      ...savedConsole,
      sessionLifetimeDays: 0,
      adminSessionMinutes: 15,
    });
    const user = userEvent.setup();
    renderRules();

    const signIn = screen.getByRole("combobox", { name: "Sign-in session length" });
    await waitFor(() => expect(signIn).toHaveDisplayValue("45 days"));
    await user.selectOptions(signIn, "Never expire");

    expect(setConsoleConfig).toHaveBeenCalledWith({ sessionLifetimeDays: 0 });
    await waitFor(() => expect(signIn).toHaveDisplayValue("Never expire"));
  });

  it("says so when the change could not be saved", async () => {
    vi.mocked(setConsoleConfig).mockRejectedValue(new Error("nope"));
    const user = userEvent.setup();
    renderRules();

    const signIn = screen.getByRole("combobox", { name: "Sign-in session length" });
    await waitFor(() => expect(signIn).toBeEnabled());
    await user.selectOptions(signIn, "90 days");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not save the session length.",
    );
  });
});

describe("Viewer pairing-code switch", () => {
  it("saves on toggle", async () => {
    vi.mocked(setConsoleConfig).mockResolvedValue({
      ...savedConsole,
      viewerPairingCodesDisabled: true,
    });
    const user = userEvent.setup();
    renderRules();

    const toggle = await screen.findByRole("switch", { name: /Viewer pairing codes/i });
    await waitFor(() => expect(toggle).toBeEnabled());
    expect(toggle).toBeChecked();
    await user.click(toggle);

    await waitFor(() => expect(toggle).not.toBeChecked());
    expect(setConsoleConfig).toHaveBeenCalledWith({ viewerPairingCodesDisabled: true });
  });

  it("says so and keeps the saved state when a switch could not be saved", async () => {
    vi.mocked(setConsoleConfig).mockRejectedValue(new Error("nope"));
    const user = userEvent.setup();
    renderRules();

    const toggle = await screen.findByRole("switch", { name: /Viewer pairing codes/i });
    await waitFor(() => expect(toggle).toBeEnabled());
    await user.click(toggle);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "That change was not saved. Try again.",
    );
    expect(toggle).toBeChecked();
  });
});

it("opens and ends local setup without enabling permanent auto-join", async () => {
  const user = userEvent.setup();
  const closed = { ...savedConsole, lanViewerAutoJoin: false, lanViewerSetupUntil: "" };
  vi.mocked(fetchConsoleConfig).mockResolvedValue(closed);
  vi.mocked(setConsoleConfig)
    .mockResolvedValueOnce({
      ...closed,
      lanViewerSetupUntil: new Date(Date.now() + 3600000).toISOString(),
    })
    .mockResolvedValueOnce(closed);
  renderRules();
  await user.click(screen.getByRole("heading", { name: "How new devices join" }));
  await user.click(await screen.findByRole("button", { name: "Allow for 1 hour" }));
  expect(setConsoleConfig).toHaveBeenCalledWith({ lanViewerSetup: true });
  expect(await screen.findByText(/Local setup until/)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "End setup" }));
  expect(setConsoleConfig).toHaveBeenLastCalledWith({ lanViewerSetup: false });
  expect(await screen.findByRole("button", { name: "Allow for 1 hour" })).toBeEnabled();
});

it("keeps End setup available after a lost reply even if the browser clock is ahead", async () => {
  const user = userEvent.setup();
  renderRules();
  await user.click(screen.getByRole("heading", { name: "How new devices join" }));
  const start = await screen.findByRole("button", { name: "Allow for 1 hour" });
  vi.mocked(setConsoleConfig).mockRejectedValueOnce(new Error("lost reply"));
  vi.mocked(fetchConsoleConfig).mockResolvedValue({
    ...savedConsole,
    lanViewerSetupUntil: new Date(Date.now() - 60000).toISOString(),
  });
  await user.click(start);
  expect(await screen.findByRole("button", { name: "End setup" })).toBeEnabled();
});

it("keeps End setup available when the refresh after a lost save fails", async () => {
  const user = userEvent.setup();
  vi.mocked(fetchConsoleConfig).mockResolvedValue({
    ...savedConsole,
    lanViewerSetupUntil: new Date(Date.now() + 60000).toISOString(),
  });
  renderRules();
  await user.click(screen.getByRole("heading", { name: "How new devices join" }));
  const end = await screen.findByRole("button", { name: "End setup" });
  vi.mocked(setConsoleConfig).mockRejectedValueOnce(new Error("lost reply"));
  vi.mocked(fetchConsoleConfig).mockRejectedValueOnce(new Error("offline"));
  await user.click(end);
  const retry = await screen.findByRole("button", { name: "Try again" });
  expect(screen.getByRole("button", { name: "End setup" })).toBeEnabled();
  vi.mocked(fetchConsoleConfig).mockResolvedValue(savedConsole);
  await user.click(retry);
  expect(await screen.findByRole("button", { name: "Allow for 1 hour" })).toBeEnabled();
});

it("lets the admin close setup after losing both the start reply and recovery read", async () => {
  const user = userEvent.setup();
  renderRules();
  await user.click(screen.getByRole("heading", { name: "How new devices join" }));
  const start = await screen.findByRole("button", { name: "Allow for 1 hour" });
  vi.mocked(setConsoleConfig).mockRejectedValueOnce(new Error("lost reply"));
  vi.mocked(fetchConsoleConfig).mockRejectedValueOnce(new Error("offline"));
  await user.click(start);
  expect(await screen.findByRole("button", { name: "Try again" })).toBeEnabled();
  vi.mocked(setConsoleConfig).mockResolvedValueOnce(savedConsole);
  await user.click(screen.getByRole("button", { name: "End setup" }));
  expect(setConsoleConfig).toHaveBeenLastCalledWith({ lanViewerSetup: false });
  expect(await screen.findByRole("button", { name: "Allow for 1 hour" })).toBeEnabled();
});

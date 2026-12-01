import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchExtensionRequest, requestScheduleExtension } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { AccessEndedScreen, EXTENSION_POLL_MS } from "./AccessEndedScreen";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  requestScheduleExtension: vi.fn(),
  fetchExtensionRequest: vi.fn(),
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <div>{children}</div>,
}));

function renderScreen(onGranted = vi.fn(async () => {})) {
  const view = render(
    <I18nProvider initialLocale="en">
      <AccessEndedScreen onGranted={onGranted} />
    </I18nProvider>,
  );
  return { onGranted, ...view };
}

beforeEach(() => {
  vi.mocked(requestScheduleExtension).mockReset();
  vi.mocked(fetchExtensionRequest).mockReset();
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("AccessEndedScreen (CORE-3794)", () => {
  it("offers a request for more time and shows it pending", async () => {
    vi.mocked(requestScheduleExtension).mockResolvedValue({
      id: "x1",
      status: "pending",
      grantMinutes: 0,
    });
    vi.mocked(fetchExtensionRequest).mockResolvedValue({
      id: "x1",
      status: "pending",
      grantMinutes: 0,
    });
    renderScreen();
    fireEvent.click(screen.getByRole("button", { name: "Request more time" }));
    await waitFor(() => expect(requestScheduleExtension).toHaveBeenCalledTimes(1));
    expect(await screen.findByText(/waiting|asked|sent/i)).toBeInTheDocument();
  });

  it("calls onGranted once the poll reads an approval", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.mocked(requestScheduleExtension).mockResolvedValue({
      id: "x1",
      status: "pending",
      grantMinutes: 0,
    });
    vi.mocked(fetchExtensionRequest).mockResolvedValue({
      id: "x1",
      status: "approved",
      grantMinutes: 30,
    });
    const { onGranted } = renderScreen();
    fireEvent.click(screen.getByRole("button", { name: "Request more time" }));
    await waitFor(() => expect(requestScheduleExtension).toHaveBeenCalled());
    await act(async () => {
      await vi.advanceTimersByTimeAsync(EXTENSION_POLL_MS + 10);
    });
    await waitFor(() => expect(onGranted).toHaveBeenCalledTimes(1));
  });

  it("shows a denial", async () => {
    vi.mocked(requestScheduleExtension).mockResolvedValue({
      id: "x1",
      status: "denied",
      grantMinutes: 0,
    });
    const { onGranted } = renderScreen();
    fireEvent.click(screen.getByRole("button", { name: "Request more time" }));
    expect(await screen.findByText(/declined/i)).toBeInTheDocument();
    expect(onGranted).not.toHaveBeenCalled();
  });

  it("shows an error when the request fails", async () => {
    vi.mocked(requestScheduleExtension).mockRejectedValue(new Error("boom"));
    renderScreen();
    fireEvent.click(screen.getByRole("button", { name: "Request more time" }));
    expect(await screen.findByRole("button", { name: "Request more time" })).toBeEnabled();
    await waitFor(() =>
      expect(screen.getByTestId("access-ended").textContent).toMatch(/could not send/i),
    );
  });
});

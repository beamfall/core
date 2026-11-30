import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { extensionRequest, requestExtension } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { EXTENSION_POLL_MS, ExtensionRequestControl } from "./ExtensionRequestControl";

vi.mock("@/lib/graphql", () => ({
  extensionRequest: vi.fn(),
  requestExtension: vi.fn(),
}));

const row = (status: string) => ({
  id: "e1",
  profileID: "p2",
  triggerSource: "schedule",
  status,
  grantMinutes: status === "approved" ? 15 : 0,
  createdAt: "2026-06-20T00:00:00Z",
  expiresAt: "2026-06-20T00:05:00Z",
  responder: "",
});

function mount(onApproved?: () => void) {
  render(
    <I18nProvider>
      <ExtensionRequestControl onApproved={onApproved} />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.clearAllMocks();
});

describe("ExtensionRequestControl", () => {
  // feature:access-request-grant
  it("asks, waits, and applies an approval without a restart", async () => {
    vi.mocked(requestExtension).mockResolvedValue(row("pending"));
    vi.mocked(extensionRequest).mockResolvedValue(row("approved"));
    const onApproved = vi.fn();
    mount(onApproved);
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.click(screen.getByRole("button", { name: "Ask for more time" }));
    expect(requestExtension).toHaveBeenCalledWith({ triggerSource: "schedule" });
    expect(await screen.findByText("Requested — waiting for a parent")).toBeInTheDocument();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(EXTENSION_POLL_MS);
    });
    expect(extensionRequest).toHaveBeenCalledWith("e1", expect.anything());
    expect(await screen.findByText("More time approved")).toBeInTheDocument();
    expect(onApproved).toHaveBeenCalledTimes(1);
  });

  // feature:access-request-grant
  it("shows a denial and lets the child ask again", async () => {
    vi.mocked(requestExtension).mockResolvedValue(row("pending"));
    vi.mocked(extensionRequest).mockResolvedValue(row("denied"));
    mount();
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.click(screen.getByRole("button", { name: "Ask for more time" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(EXTENSION_POLL_MS);
    });
    expect(await screen.findByText("Not approved right now")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask for more time" })).toBeEnabled();
  });

  it("reports a failed request", async () => {
    vi.mocked(requestExtension).mockRejectedValue(new Error("boom"));
    mount();
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    await user.click(screen.getByRole("button", { name: "Ask for more time" }));
    expect(await screen.findByText("Could not send the request.")).toBeInTheDocument();
  });
});

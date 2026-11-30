import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchExtensionRequest, requestExtension } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { EXTENSION_REQUEST_POLL_MS, ExtensionRequestControl } from "./ExtensionRequestControl";

vi.mock("@/lib/graphql", () => ({
  fetchExtensionRequest: vi.fn(),
  requestExtension: vi.fn(),
}));

const row = (status: string, grantMinutes = 0) => ({
  id: "e1",
  profileID: "p2",
  triggerSource: "schedule",
  status,
  grantMinutes,
  createdAt: "2026-06-20T00:00:00Z",
  expiresAt: "2026-06-20T00:05:00Z",
  responder: "",
});

function mount(onGranted?: () => void) {
  render(
    <I18nProvider>
      <ExtensionRequestControl onGranted={onGranted} />
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.useRealTimers();
});

describe("ExtensionRequestControl", () => {
  // feature:access-request-grant
  it("asks for more time and shows the waiting state", async () => {
    vi.mocked(requestExtension).mockResolvedValue(row("pending"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask for more time" }));
    expect(requestExtension).toHaveBeenCalledWith("schedule");
    expect(await screen.findByText("Asked — waiting for a parent")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ask for more time" })).toBeNull();
  });

  // feature:access-request-grant
  it("applies an approval found on the next poll without a restart", async () => {
    vi.useFakeTimers();
    const onGranted = vi.fn();
    vi.mocked(requestExtension).mockResolvedValue(row("pending"));
    vi.mocked(fetchExtensionRequest).mockResolvedValue(row("approved", 30));
    mount(onGranted);
    await act(async () => {
      screen.getByRole("button", { name: "Ask for more time" }).click();
      await vi.advanceTimersByTimeAsync(10);
    });
    expect(onGranted).not.toHaveBeenCalled();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(EXTENSION_REQUEST_POLL_MS + 10);
    });
    expect(fetchExtensionRequest).toHaveBeenCalledWith("e1", expect.anything());
    expect(onGranted).toHaveBeenCalledTimes(1);
    expect(screen.getByText("More time granted: 30 minutes")).toBeInTheDocument();
  });

  it("shows a denial and lets the child ask again", async () => {
    vi.mocked(requestExtension).mockResolvedValue(row("denied"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask for more time" }));
    expect(await screen.findByText("More time was not approved")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask for more time" })).toBeEnabled();
  });

  it("reports a failed request", async () => {
    vi.mocked(requestExtension).mockRejectedValue(new Error("x"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask for more time" }));
    expect(await screen.findByText("Could not send the request.")).toBeInTheDocument();
  });
});

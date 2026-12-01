import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { pendingAccessRequests, requestAccess } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { ACCESS_REQUEST_POLL_MS, AccessRequestControl } from "./AccessRequestControl";

vi.mock("@/lib/graphql", () => ({
  pendingAccessRequests: vi.fn(),
  requestAccess: vi.fn(),
}));

const row = (status: string, verdict = "") => ({
  id: "r1",
  profileID: "p2",
  mediaID: "m1",
  status,
  verdict,
  createdAt: "2026-06-20T00:00:00Z",
  ttlExpiresAt: "2026-06-27T00:00:00Z",
  responder: "",
});

function mount(props: Partial<ComponentProps<typeof AccessRequestControl>> = {}) {
  render(
    <I18nProvider>
      <AccessRequestControl mediaID="m1" {...props} />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(pendingAccessRequests).mockResolvedValue([]);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("AccessRequestControl", () => {
  // feature:access-request-grant
  it("submits a request and then shows the waiting state", async () => {
    vi.mocked(requestAccess).mockResolvedValue(row("pending"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    expect(requestAccess).toHaveBeenCalledWith("m1");
    expect(await screen.findByText("Requested — waiting for a parent")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ask a parent" })).toBeNull();
  });

  it("shows an already pending request without asking again", async () => {
    vi.mocked(pendingAccessRequests).mockResolvedValue([row("pending")]);
    mount();
    expect(await screen.findByText("Requested — waiting for a parent")).toBeInTheDocument();
    expect(requestAccess).not.toHaveBeenCalled();
  });

  it("shows a soft denial and lets the child ask again", async () => {
    vi.mocked(requestAccess).mockResolvedValue(row("resolved", "denied"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    expect(await screen.findByText("Not approved right now")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask a parent" })).toBeEnabled();
  });

  it("withdraws the action once requests are suppressed", async () => {
    vi.mocked(requestAccess).mockResolvedValue(row("resolved", "suppressed"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    expect(await screen.findByText(/turned off/)).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("button", { name: "Ask a parent" })).toBeNull());
  });

  it("reports a failed request", async () => {
    vi.mocked(requestAccess).mockRejectedValue(new Error("x"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    expect(await screen.findByText("Could not send the request.")).toBeInTheDocument();
  });

  it("starts from the server's denied verdict on a fresh load", async () => {
    mount({ request: row("resolved", "denied") });
    expect(await screen.findByText("Not approved right now")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Ask a parent" })).toBeEnabled();
  });

  it("starts withdrawn from a suppressed verdict", async () => {
    mount({ request: row("resolved", "suppressed") });
    expect(await screen.findByText(/turned off/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Ask a parent" })).toBeNull();
  });

  it("does not poll while nothing is pending", async () => {
    vi.useFakeTimers();
    try {
      const onSettled = vi.fn();
      mount({ onSettled });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ACCESS_REQUEST_POLL_MS * 3);
      });
      expect(pendingAccessRequests).toHaveBeenCalledTimes(1);
      expect(onSettled).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("settles when a pending request disappears on the next poll", async () => {
    vi.useFakeTimers();
    try {
      const onSettled = vi.fn();
      vi.mocked(pendingAccessRequests).mockResolvedValueOnce([row("pending")]);
      mount({ onSettled });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(10);
      });
      expect(onSettled).not.toHaveBeenCalled();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(ACCESS_REQUEST_POLL_MS + 10);
      });
      expect(onSettled).toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it("settles when the window regains focus after the request was answered", async () => {
    const onSettled = vi.fn();
    vi.mocked(pendingAccessRequests).mockResolvedValueOnce([row("pending")]);
    mount({ onSettled });
    await screen.findByText("Requested — waiting for a parent");
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    await waitFor(() => expect(onSettled).toHaveBeenCalled());
  });

  it("re-reads the item instead of showing a denial when a grant wins the race (CORE-3801)", async () => {
    vi.mocked(requestAccess).mockResolvedValue(row("resolved", "granted"));
    const onSettled = vi.fn();
    mount({ onSettled });
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    await waitFor(() => expect(onSettled).toHaveBeenCalledTimes(1));
    expect(screen.queryByText("Not approved right now")).toBeNull();
  });

  it("keeps the tap's answer when an older pending read lands after it (CORE-3801)", async () => {
    let finishRead: (rows: ReturnType<typeof row>[]) => void = () => {};
    vi.mocked(pendingAccessRequests).mockReturnValueOnce(
      new Promise((resolve) => {
        finishRead = resolve;
      }),
    );
    vi.mocked(requestAccess).mockResolvedValue(row("resolved", "denied"));
    mount();
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    expect(await screen.findByText("Not approved right now")).toBeInTheDocument();
    await act(async () => {
      finishRead([row("pending")]);
    });
    expect(screen.getByText("Not approved right now")).toBeInTheDocument();
    expect(screen.queryByText("Requested — waiting for a parent")).toBeNull();
  });

  it("does not act on an answer that arrives after unmount (CORE-3801)", async () => {
    let finishAsk: (value: ReturnType<typeof row>) => void = () => {};
    vi.mocked(requestAccess).mockReturnValue(
      new Promise((resolve) => {
        finishAsk = resolve;
      }),
    );
    const onSettled = vi.fn();
    const errors = vi.spyOn(console, "error").mockImplementation(() => {});
    mount({ onSettled });
    await userEvent.click(screen.getByRole("button", { name: "Ask a parent" }));
    cleanup();
    await act(async () => {
      finishAsk(row("resolved", "granted"));
    });
    expect(onSettled).not.toHaveBeenCalled();
    expect(errors).not.toHaveBeenCalled();
    errors.mockRestore();
  });
});

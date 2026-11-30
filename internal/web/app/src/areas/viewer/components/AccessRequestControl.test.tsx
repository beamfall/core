import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { pendingAccessRequests, requestAccess } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { AccessRequestControl } from "./AccessRequestControl";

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

function mount() {
  render(
    <I18nProvider>
      <AccessRequestControl mediaID="m1" />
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
});

import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { endAdminSession, fetchAdminSession, fetchSetupState } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { AdminGate } from "./AdminGate";
import { AdminSessionBadge, type AdminSessionState } from "./AdminSessionBadge";

vi.mock("@/lib/graphql", () => ({
  fetchAdminSession: vi.fn(),
  fetchSetupState: vi.fn(),
  verifyAdminSession: vi.fn(),
  endAdminSession: vi.fn(),
}));
vi.mock("@/lib/session", () => ({ useSession: vi.fn() }));

const NOW = Date.parse("2026-12-10T12:00:00Z");

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
  vi.mocked(useSession).mockReturnValue({
    session: { deviceRole: "manager", profileID: "p1", profile: "adult", revealed: false },
  } as unknown as ReturnType<typeof useSession>);
  vi.mocked(fetchSetupState).mockResolvedValue({ adminPasswordSet: true } as never);
  vi.mocked(endAdminSession).mockResolvedValue({ active: false });
});

afterEach(() => {
  vi.useRealTimers();
  vi.clearAllMocks();
});

function at(ms: number) {
  return new Date(NOW + ms).toISOString();
}

// Each tick schedules the next timeout from a React effect, which runs when
// act() flushes; step the clock so every scheduled tick gets its turn.
function advance(ms: number) {
  for (let left = ms; left > 0; left -= 1_000) {
    act(() => vi.advanceTimersByTime(Math.min(1_000, left)));
  }
}

function badge() {
  return document.querySelector(".console-admin-badge");
}

describe("AdminSessionBadge (top-bar Admin Session)", () => {
  it("counts the remaining time down, turning to the expiring state in the last two minutes", () => {
    render(
      <I18nProvider>
        <AdminSessionBadge expiresAt={at(4 * 60_000 + 30_000)} />
      </I18nProvider>,
    );
    expect(screen.getByText("Admin session")).toBeInTheDocument();
    expect(screen.getByText("5 minutes left")).toBeInTheDocument();
    expect(badge()).toHaveAttribute("data-state", "active");

    advance(30_000);
    expect(screen.getByText("4 minutes left")).toBeInTheDocument();

    advance(2 * 60_000);
    expect(screen.getByText("120 seconds left")).toBeInTheDocument();
    expect(badge()).toHaveAttribute("data-state", "expiring");

    advance(1_000);
    expect(screen.getByText("119 seconds left")).toBeInTheDocument();
  });

  it("renders nothing on the exact expiry instant and leaves no timer behind", () => {
    render(
      <I18nProvider>
        <AdminSessionBadge expiresAt={at(3_000)} />
      </I18nProvider>,
    );
    advance(2_999);
    expect(screen.getByText("1 second left")).toBeInTheDocument();
    advance(1);
    expect(badge()).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("clears its timer on unmount", () => {
    const { unmount } = render(
      <I18nProvider>
        <AdminSessionBadge expiresAt={at(60 * 60_000)} />
      </I18nProvider>,
    );
    expect(screen.getByText("1 hour left")).toBeInTheDocument();
    expect(vi.getTimerCount()).toBe(1);
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("says the session is active, with no countdown, when it has no expiry", () => {
    render(
      <I18nProvider>
        <AdminSessionBadge />
      </I18nProvider>,
    );
    expect(screen.getByText("Active")).toBeInTheDocument();
    expect(screen.getByText("Admin session active, with no time limit")).toBeInTheDocument();
    expect(vi.getTimerCount()).toBe(0);
  });
});

describe("AdminGate reports the unlocked session for the top bar", () => {
  it("reports the expiry while unlocked and null on the exact expiry, with Console content cleared", async () => {
    const expiresAt = at(5_000);
    vi.mocked(fetchAdminSession).mockResolvedValue({ active: true, expiresAt });
    const seen: (AdminSessionState | null)[] = [];
    const { unmount } = render(
      <I18nProvider>
        <AdminGate onSessionChange={(s) => seen.push(s)}>
          <div>UNLOCKED CONTENT</div>
        </AdminGate>
      </I18nProvider>,
    );
    await act(async () => {});
    expect(screen.getByText("UNLOCKED CONTENT")).toBeInTheDocument();
    expect(seen.at(-1)).toEqual({ expiresAt });

    act(() => vi.advanceTimersByTime(5_000));
    expect(seen.at(-1)).toBeNull();
    expect(screen.queryByText("UNLOCKED CONTENT")).toBeNull();
    expect(screen.getByText("Admin session expired")).toBeInTheDocument();

    unmount();
    expect(seen.at(-1)).toBeNull();
  });

  it("never reports a locked gate as unlocked", async () => {
    vi.mocked(fetchAdminSession).mockResolvedValue({ active: false });
    const seen: (AdminSessionState | null)[] = [];
    render(
      <I18nProvider>
        <AdminGate onSessionChange={(s) => seen.push(s)}>
          <div>UNLOCKED CONTENT</div>
        </AdminGate>
      </I18nProvider>,
    );
    await act(async () => {});
    expect(seen.length).toBeGreaterThan(0);
    expect(seen.every((s) => s === null)).toBe(true);
  });
});

import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { sessionFailureKind, ViewerArea } from "./index";

// CORE-0060: a failed session read is never a blank screen or bare text. Each
// failure class converges on its own heading, lead and recovery action.

const mocks = vi.hoisted(() => ({
  setupRequired: Promise.resolve(false) as Promise<boolean>,
  sessionState: {
    accessEnded: false,
    error: null as string | null,
    loading: false,
    needsEnroll: false,
    profiles: [],
    refresh: vi.fn(),
    session: null as SessionInfo | null,
    manifest: null,
    isManager: false,
    revealed: false,
  },
}));

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  fetchSetupRequired: vi.fn(() => mocks.setupRequired),
}));

vi.mock("@/lib/register", () => ({
  useRegister: () => ({ register: null, setRegister: vi.fn() }),
}));

vi.mock("@/lib/session", () => ({
  useSession: () => mocks.sessionState,
  useViewerIdentity: () => null,
}));

function renderViewer() {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={["/"]}>
        <Routes>
          <Route path="/*" element={<ViewerArea />} />
          <Route path="/enroll" element={<p>enroll page</p>} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

function setOnline(online: boolean) {
  Object.defineProperty(window.navigator, "onLine", { configurable: true, get: () => online });
}

beforeEach(() => {
  setOnline(true);
  mocks.setupRequired = Promise.resolve(false);
  mocks.sessionState = {
    ...mocks.sessionState,
    accessEnded: false,
    error: null,
    needsEnroll: false,
    refresh: vi.fn(),
    session: null,
  };
});

afterEach(() => {
  setOnline(true);
  vi.useRealTimers();
});

describe("sessionFailureKind", () => {
  it("classifies compatibility refusals, offline browsers and unreachable servers", () => {
    expect(sessionFailureKind("compat-client-too-old", true)).toBe("outdated");
    expect(sessionFailureKind("compat-client-too-old", false)).toBe("outdated");
    expect(sessionFailureKind("Failed to fetch", false)).toBe("offline");
    expect(sessionFailureKind("Failed to fetch", true)).toBe("unreachable");
  });
});

describe("ViewerArea recovery states", () => {
  it("unreachable: focuses the heading, announces reconnecting and retries on demand", async () => {
    const user = userEvent.setup();
    mocks.sessionState.error = "Failed to fetch";
    renderViewer();

    const heading = screen.getByRole("heading", { name: "Can't reach the server." });
    expect(heading).toHaveFocus();
    expect(screen.getByRole("status")).toHaveTextContent("Reconnecting…");
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(mocks.sessionState.refresh).toHaveBeenCalledOnce();
    // Focus is moved once, not held: the action stays reachable.
    expect(screen.getByRole("button", { name: "Try again" })).toHaveFocus();
  });

  it("offline: waits for the network instead of polling, then retries when it returns", async () => {
    vi.useFakeTimers();
    setOnline(false);
    mocks.sessionState.error = "Failed to fetch";
    renderViewer();

    expect(screen.getByRole("heading", { name: "You're offline." })).toBeInTheDocument();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(60_000);
    expect(mocks.sessionState.refresh).not.toHaveBeenCalled();

    setOnline(true);
    act(() => {
      window.dispatchEvent(new Event("online"));
    });
    expect(mocks.sessionState.refresh).toHaveBeenCalledOnce();
    expect(screen.getByRole("heading", { name: "Can't reach the server." })).toBeInTheDocument();
  });

  it("outdated: offers a reload instead of retrying a refused handshake", async () => {
    vi.useFakeTimers();
    const reload = vi.fn();
    const original = window.location;
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...original, reload },
    });
    try {
      mocks.sessionState.error = "compat-client-too-old";
      renderViewer();

      expect(screen.getByRole("heading", { name: "This page is out of date." })).toHaveFocus();
      expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
      await vi.advanceTimersByTimeAsync(60_000);
      expect(mocks.sessionState.refresh).not.toHaveBeenCalled();
      act(() => {
        screen.getByRole("button", { name: "Reload" }).click();
      });
      expect(reload).toHaveBeenCalledOnce();
    } finally {
      Object.defineProperty(window, "location", { configurable: true, value: original });
    }
  });

  it("setup probe: paints a labelled busy placeholder, never a blank root", () => {
    mocks.setupRequired = new Promise(() => {});
    mocks.sessionState.needsEnroll = true;
    const { container } = renderViewer();

    const busy = container.querySelector('[aria-busy="true"]');
    expect(busy).not.toBeNull();
    expect(busy).toHaveTextContent("Loading");
    expect(busy?.children.length).toBeGreaterThan(1);
  });
});

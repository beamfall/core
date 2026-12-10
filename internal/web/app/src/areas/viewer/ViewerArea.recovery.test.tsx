import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SESSION_PENDING_TIMEOUT_MS, SETUP_PROBE_TIMEOUT_MS, ViewerArea } from "./index";

// CORE-0060: the bootstrap never waits forever and never renders blank. A
// stalled setup probe or session spine escalates to an actionable Error, and
// each failure cause gets its own copy and recovery.

const mocks = vi.hoisted(() => ({
  routeMounts: 0,
  probeSignals: [] as (AbortSignal | undefined)[],
  setupRequired: () => new Promise<boolean>(() => {}) as Promise<boolean>,
  sessionState: {
    accessEnded: false,
    error: null as string | null,
    loading: true,
    needsEnroll: false,
    profiles: [],
    refresh: vi.fn(async () => {}),
    session: null as SessionInfo | null,
    manifest: null,
    isManager: false,
    revealed: false,
  },
}));

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  fetchSetupRequired: vi.fn((signal?: AbortSignal) => {
    mocks.probeSignals.push(signal);
    return mocks.setupRequired();
  }),
}));

vi.mock("@/lib/register", () => ({
  useRegister: () => ({ register: null, setRegister: vi.fn() }),
}));

vi.mock("@/lib/session", () => ({
  useSession: () => mocks.sessionState,
  useViewerIdentity: () => null,
}));

vi.mock("./pages/BrowsePage", () => ({
  BrowsePage: () => {
    mocks.routeMounts++;
    return <p>browse route</p>;
  },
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
  vi.spyOn(navigator, "onLine", "get").mockReturnValue(online);
}

beforeEach(() => {
  vi.useFakeTimers();
  mocks.routeMounts = 0;
  mocks.probeSignals = [];
  mocks.setupRequired = () => new Promise<boolean>(() => {});
  mocks.sessionState = {
    ...mocks.sessionState,
    accessEnded: false,
    error: null,
    loading: true,
    needsEnroll: false,
    refresh: vi.fn(async () => {}),
    session: null,
  };
  setOnline(true);
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("ViewerArea setup probe", () => {
  beforeEach(() => {
    mocks.sessionState = { ...mocks.sessionState, loading: false, needsEnroll: true };
  });

  it("aborts a stalled probe at its deadline and offers retry or sign-in", () => {
    const { container } = renderViewer();
    expect(container.querySelector('[aria-busy="true"]')).toHaveTextContent("Loading");

    act(() => vi.advanceTimersByTime(SETUP_PROBE_TIMEOUT_MS));

    expect(mocks.probeSignals[0]?.aborted).toBe(true);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not check whether this server is set up.",
    );
    expect(screen.getByRole("link", { name: "Continue to sign in" })).toHaveAttribute(
      "href",
      "/enroll",
    );
    expect(mocks.routeMounts).toBe(0);
  });

  it("re-probes on retry and still reaches enroll once the server answers", async () => {
    renderViewer();
    act(() => vi.advanceTimersByTime(SETUP_PROBE_TIMEOUT_MS));

    mocks.setupRequired = () => Promise.resolve(false);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await act(async () => {});

    expect(mocks.probeSignals).toHaveLength(2);
    expect(screen.getByText("enroll page")).toBeInTheDocument();
  });

  it("does not escalate a probe that answered in time", async () => {
    mocks.setupRequired = () => Promise.resolve(false);
    renderViewer();
    await act(async () => {});
    act(() => vi.advanceTimersByTime(SETUP_PROBE_TIMEOUT_MS * 2));
    expect(screen.getByText("enroll page")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("ViewerArea session recovery", () => {
  it("escalates a session that never settles to a timeout with a working retry", () => {
    const { container } = renderViewer();
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();

    act(() => vi.advanceTimersByTime(SESSION_PENDING_TIMEOUT_MS));

    expect(screen.getByRole("alert")).toHaveTextContent(
      "The server is taking too long to respond.",
    );
    expect(screen.queryByText("browse route")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(mocks.sessionState.refresh).toHaveBeenCalledTimes(1);
    // The retry starts a fresh bounded wait instead of the error.
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says the device is offline, not that the server is down", () => {
    setOnline(false);
    mocks.sessionState = { ...mocks.sessionState, loading: false, error: "Failed to fetch" };
    renderViewer();

    expect(screen.getByRole("alert")).toHaveTextContent("You're offline.");
    expect(screen.queryByText("Failed to fetch")).toBeNull();
    expect(screen.getByRole("button", { name: "Try again" })).toBeEnabled();
  });

  it("names an unreachable server and keeps retrying on a backoff", () => {
    mocks.sessionState = { ...mocks.sessionState, loading: false, error: "Failed to fetch" };
    renderViewer();

    expect(screen.getByRole("alert")).toHaveTextContent("Could not reach the server.");
    expect(screen.getByRole("status")).toHaveTextContent("Reconnecting");
    act(() => vi.advanceTimersByTime(2000));
    expect(mocks.sessionState.refresh).toHaveBeenCalledTimes(1);
  });

  it("asks for a reload when this page is too old for the server, without auto-retry", () => {
    mocks.sessionState = {
      ...mocks.sessionState,
      loading: false,
      error: "compat-client-too-old",
    };
    renderViewer();

    expect(screen.getByRole("alert")).toHaveTextContent("This page is out of date.");
    expect(screen.getByRole("button", { name: "Reload" })).toBeEnabled();
    act(() => vi.advanceTimersByTime(60_000));
    expect(mocks.sessionState.refresh).not.toHaveBeenCalled();
  });

  it("points a server-side compatibility block at the server, not this device", () => {
    mocks.sessionState = {
      ...mocks.sessionState,
      loading: false,
      error: "compat-server-too-old",
    };
    renderViewer();
    expect(screen.getByRole("alert")).toHaveTextContent(
      "This server needs attention before Beamfall can connect.",
    );
  });
});

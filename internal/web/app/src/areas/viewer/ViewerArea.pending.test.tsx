import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchSetupRequired } from "@/lib/api";
import type { SessionInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { SESSION_PENDING_TIMEOUT_MS, SETUP_PROBE_TIMEOUT_MS, ViewerArea } from "./index";

// The Viewer paints chrome and skeletons while the session spine settles, and
// still mounts no route (and so issues no route-local request) until a session
// is bound.

const mocks = vi.hoisted(() => ({
  routeMounts: 0,
  setupRequired: Promise.resolve(false) as Promise<boolean>,
  sessionState: {
    error: null as string | null,
    loading: true,
    needsEnroll: false,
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

beforeEach(() => {
  mocks.routeMounts = 0;
  mocks.setupRequired = Promise.resolve(false);
  mocks.sessionState = {
    ...mocks.sessionState,
    error: null,
    loading: true,
    needsEnroll: false,
    session: null,
  };
});

describe("ViewerArea while the session is pending", () => {
  it("renders the chrome and a busy skeleton instead of a blank screen", () => {
    const { container } = renderViewer();

    expect(screen.getByRole("link", { name: "Beamfall" })).toBeInTheDocument();
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(container.querySelectorAll(".bf-shimmer").length).toBeGreaterThan(0);
    // The chrome shows no session-scoped affordance before an identity is bound.
    expect(screen.queryByRole("navigation")).toBeNull();
    expect(screen.queryByText("browse route")).toBeNull();
    expect(mocks.routeMounts).toBe(0);
  });

  it("shows a neutral placeholder, not the chrome, while the enroll probe is pending", async () => {
    mocks.setupRequired = new Promise(() => {});
    mocks.sessionState = { ...mocks.sessionState, loading: false, needsEnroll: true };
    const { container } = renderViewer();

    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(screen.queryByRole("link", { name: "Beamfall" })).toBeNull();
    expect(mocks.routeMounts).toBe(0);
  });

  it("still routes an unenrolled browser to the enroll page once the probe settles", async () => {
    mocks.sessionState = { ...mocks.sessionState, loading: false, needsEnroll: true };
    renderViewer();

    expect(await screen.findByText("enroll page")).toBeInTheDocument();
    expect(mocks.routeMounts).toBe(0);
  });
});

// CORE-0060: bootstrap waits are bounded and every failure family converges
// on its own actionable state; no prior-profile content survives a transition.
describe("ViewerArea recovery states", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("aborts a setup probe that outlives its bound and offers a working retry", () => {
    vi.useFakeTimers();
    mocks.setupRequired = new Promise(() => {});
    mocks.sessionState = { ...mocks.sessionState, loading: false, needsEnroll: true };
    const probe = vi.mocked(fetchSetupRequired);
    probe.mockClear();
    const { container } = renderViewer();
    expect(screen.getByText("Loading...")).toBeInTheDocument();
    const signal = probe.mock.calls[0]?.[0] as AbortSignal;
    expect(signal.aborted).toBe(false);

    act(() => vi.advanceTimersByTime(SETUP_PROBE_TIMEOUT_MS));

    expect(signal.aborted).toBe(true);
    expect(screen.getByRole("alert")).toHaveTextContent("could not check this server's setup");
    const retry = screen.getByRole("button", { name: "Try again" });
    expect(retry).toHaveFocus();
    fireEvent.click(retry);
    expect(probe).toHaveBeenCalledTimes(2);
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(mocks.routeMounts).toBe(0);
  });

  it("escalates a session that never settles to a retryable timeout state", () => {
    vi.useFakeTimers();
    const refresh = vi.fn(async () => {});
    mocks.sessionState = { ...mocks.sessionState, refresh };
    const { container } = renderViewer();
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();

    act(() => vi.advanceTimersByTime(SESSION_PENDING_TIMEOUT_MS));

    expect(screen.getByRole("alert")).toHaveTextContent("taking too long");
    const retry = screen.getByRole("button", { name: "Try again" });
    expect(retry).toHaveFocus();
    act(() => fireEvent.click(retry));
    expect(refresh).toHaveBeenCalledTimes(1);
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    // The bound restarts with the retry rather than staying tripped.
    act(() => vi.advanceTimersByTime(SESSION_PENDING_TIMEOUT_MS));
    expect(screen.getByRole("alert")).toHaveTextContent("taking too long");
    expect(mocks.routeMounts).toBe(0);
  });

  it("asks a stale client to reload instead of claiming the server is unreachable", () => {
    mocks.sessionState = { ...mocks.sessionState, loading: false, error: "compat-client-too-old" };
    renderViewer();
    expect(screen.getByRole("alert")).toHaveTextContent("This page is out of date");
    expect(screen.getByRole("button", { name: "Reload" })).toHaveFocus();
    expect(screen.queryByText("Reconnecting…")).toBeNull();
  });

  it("drops the prior profile's routes the moment its session is cleared", () => {
    const bound = {
      ...mocks.sessionState,
      loading: false,
      profiles: [],
      session: { profileID: "p1" } as unknown as SessionInfo,
    };
    mocks.sessionState = bound;
    const view = renderViewer();
    expect(screen.getByText("browse route")).toBeInTheDocument();

    mocks.sessionState = { ...bound, session: null, loading: true };
    view.rerender(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route path="/*" element={<ViewerArea />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(screen.queryByText("browse route")).toBeNull();
    expect(view.container.querySelector('[aria-busy="true"]')).not.toBeNull();
  });
});

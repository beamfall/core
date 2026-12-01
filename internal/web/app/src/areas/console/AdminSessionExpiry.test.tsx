import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { AdminSessionExpiry } from "./AdminSessionExpiry";

const START = Date.parse("2026-12-01T12:00:00Z");

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(START);
});

afterEach(() => {
  vi.useRealTimers();
});

// One act per second, so each re-render schedules its next timer before the
// clock moves on, as it does in a browser.
function tick(ms: number) {
  for (let left = ms; left > 0; left -= 1000) {
    act(() => vi.advanceTimersByTime(Math.min(1000, left)));
  }
}

function renderChip(msLeft: number) {
  return render(
    <I18nProvider>
      <AdminSessionExpiry expiresAt={new Date(START + msLeft).toISOString()} />
    </I18nProvider>,
  );
}

describe("AdminSessionExpiry (CORE-0059)", () => {
  it("counts minutes, then seconds in the last minute, and turns amber near expiry", () => {
    const { container } = renderChip(5 * 60_000);
    expect(screen.getByText("Admin session: 5 min left")).toBeInTheDocument();
    expect(container.querySelector("[data-near-expiry]")).toBeNull();

    tick(60_000);
    expect(screen.getByText("Admin session: 4 min left")).toBeInTheDocument();

    tick(3 * 60_000);
    expect(screen.getByText("Admin session: 60 s left")).toBeInTheDocument();
    expect(container.querySelector("[data-near-expiry]")).not.toBeNull();

    tick(15_000);
    expect(screen.getByText("Admin session: 45 s left")).toBeInTheDocument();
  });

  it("disappears at the exact expiry instant and leaves no timer behind", () => {
    renderChip(2_000);
    tick(1_000);
    act(() => vi.advanceTimersByTime(999));
    expect(screen.getByText("Admin session: 1 s left")).toBeInTheDocument();
    act(() => vi.advanceTimersByTime(1));
    expect(screen.queryByText(/Admin session:/)).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("clears its timer on unmount", () => {
    const { unmount } = renderChip(30 * 60_000);
    expect(vi.getTimerCount()).toBe(1);
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("names the end time and renders nothing for a past or unreadable expiry", () => {
    const { container, unmount } = renderChip(10 * 60_000);
    expect(container.querySelector("[title]")?.getAttribute("title")).toMatch(
      /^Admin session ends at /,
    );
    unmount();
    expect(renderChip(-1).container.textContent).toBe("");
    const bad = render(
      <I18nProvider>
        <AdminSessionExpiry expiresAt="not a date" />
      </I18nProvider>,
    );
    expect(bad.container.textContent).toBe("");
  });
});

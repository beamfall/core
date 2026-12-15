import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setIdentityEpochSignal } from "@/lib/api";
import { I18nProvider, useT } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import {
  formatWatchBy,
  resetLeavingSoonDeadlinesCache,
  useLeavingSoonDeadlines,
} from "./leavingSoon";

const mocks = vi.hoisted(() => ({
  identity: "viewer-1" as string | null,
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => mocks.identity,
}));

function wrapper({ children }: { children: ReactNode }) {
  return createElement(I18nProvider, null, children);
}

describe("formatWatchBy", () => {
  it("formats today, tomorrow, future dates, and invalid input across locales", () => {
    const { result } = renderHook(() => useT(), { wrapper });
    const t = result.current;
    const now = new Date(2026, 11, 15, 12, 0, 0);

    expect(formatWatchBy("", "en", t, now)).toBe("");
    expect(formatWatchBy("not-a-date", "en", t, now)).toBe("");

    const today = new Date(2026, 11, 15, 18, 0, 0).toISOString();
    expect(formatWatchBy(today, "en", t, now)).toBe("Watch today");

    const overdue = new Date(2026, 11, 14, 18, 0, 0).toISOString();
    expect(formatWatchBy(overdue, "en", t, now)).toBe("Watch today");

    const tomorrow = new Date(2026, 11, 16, 18, 0, 0).toISOString();
    expect(formatWatchBy(tomorrow, "en", t, now)).toBe("Watch by tomorrow");

    const dec22 = new Date(2026, 11, 22, 12, 0, 0).toISOString();
    expect(formatWatchBy(dec22, "en", t, now)).toBe("Watch by Dec 22");

    // Next year includes year so distant dates stay unambiguous.
    const nextYear = new Date(2027, 0, 5, 12, 0, 0).toISOString();
    expect(formatWatchBy(nextYear, "en", t, now)).toBe("Watch by Jan 5, 2027");

    // Pseudo/unusual locale tags fall back safely without throwing.
    expect(formatWatchBy(dec22, "pseudo-rtl", t, now)).toBe("Watch by Dec 22");
  });
});

describe("useLeavingSoonDeadlines", () => {
  beforeEach(() => {
    mocks.identity = "viewer-1";
    setIdentityEpochSignal(undefined);
    resetLeavingSoonDeadlinesCache();
  });

  afterEach(() => {
    setIdentityEpochSignal(undefined);
    clearViewerCache();
    vi.restoreAllMocks();
  });

  it("fetches once per identity epoch, shares cache across callers, and clears on cache clear", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          enabled: true,
          deadlines: { "media-1": "2026-12-22T12:00:00Z" },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );

    const first = renderHook(() => useLeavingSoonDeadlines(), { wrapper });
    const second = renderHook(() => useLeavingSoonDeadlines(), { wrapper });

    await waitFor(() => {
      expect(first.result.current.get("media-1")).toBe("2026-12-22T12:00:00Z");
    });
    expect(second.result.current.get("media-1")).toBe("2026-12-22T12:00:00Z");
    expect(fetchSpy).toHaveBeenCalledTimes(1);

    // Clearing the viewer cache drops cached deadlines and fetches again on next render/epoch.
    fetchSpy.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          enabled: true,
          deadlines: { "media-2": "2026-12-25T12:00:00Z" },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    act(() => {
      clearViewerCache();
    });
    expect(first.result.current.size).toBe(0);

    mocks.identity = "viewer-2";
    first.rerender();
    await waitFor(() => {
      expect(first.result.current.get("media-2")).toBe("2026-12-25T12:00:00Z");
    });
    expect(fetchSpy).toHaveBeenCalledTimes(2);
  });

  it("fails soft to an empty map on network failure or disabled retention", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockRejectedValueOnce(new Error("offline"));
    const failed = renderHook(() => useLeavingSoonDeadlines(), { wrapper });

    await waitFor(() => {
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    });
    expect(failed.result.current.size).toBe(0);
    failed.unmount();

    act(() => {
      clearViewerCache();
    });
    fetchSpy.mockResolvedValueOnce(
      new Response(
        JSON.stringify({ enabled: false, deadlines: { "media-1": "2026-12-22T00:00:00Z" } }),
        {
          status: 200,
          headers: { "Content-Type": "application/json" },
        },
      ),
    );
    const disabled = renderHook(() => useLeavingSoonDeadlines(), { wrapper });
    await waitFor(() => {
      expect(fetchSpy).toHaveBeenCalledTimes(2);
    });
    expect(disabled.result.current.size).toBe(0);
  });
});

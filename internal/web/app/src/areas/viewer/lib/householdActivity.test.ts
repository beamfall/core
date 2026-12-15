import { act, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getJSON, putJSON, setIdentityEpochSignal } from "@/lib/api";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import { en } from "@/strings/catalog";
import {
  fetchHouseholdActivitySettings,
  fetchItemHouseholdActivity,
  formatWatchedBySummary,
  type HouseholdTranslate,
  type HouseholdViewerActivity,
  resetHouseholdWatchedSummaryCache,
  setHouseholdActivitySetting,
  useHouseholdWatchedSummary,
} from "./householdActivity";

const mocks = vi.hoisted(() => ({
  identity: "viewer-1" as string | null,
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => mocks.identity,
}));

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  getJSON: vi.fn(),
  putJSON: vi.fn(),
}));

const t: HouseholdTranslate = (key, vars) => {
  let msg: string = en[key];
  if (vars) {
    for (const [k, v] of Object.entries(vars)) {
      msg = msg.replaceAll(`{${k}}`, String(v));
    }
  }
  return msg;
};

function wrapper({ children }: { children: ReactNode }) {
  return createElement(I18nProvider, null, children);
}

beforeEach(() => {
  mocks.identity = "viewer-1";
  setIdentityEpochSignal(undefined);
  resetHouseholdWatchedSummaryCache();
});

afterEach(() => {
  setIdentityEpochSignal(undefined);
  clearViewerCache();
  vi.clearAllMocks();
});

describe("householdActivity", () => {
  it("fetches and updates household activity settings", async () => {
    vi.mocked(getJSON).mockResolvedValue({ shareWatchActivity: false, optedInProfiles: 1 });
    await expect(fetchHouseholdActivitySettings()).resolves.toEqual({
      shareWatchActivity: false,
      optedInProfiles: 1,
    });
    expect(getJSON).toHaveBeenCalledWith("/api/household-activity/settings", undefined);

    vi.mocked(putJSON).mockResolvedValue({ shareWatchActivity: true, optedInProfiles: 2 });
    await expect(setHouseholdActivitySetting(true)).resolves.toEqual({
      shareWatchActivity: true,
      optedInProfiles: 2,
    });
    expect(putJSON).toHaveBeenCalledWith(
      "/api/household-activity/settings",
      { shareWatchActivity: true },
      undefined,
    );
  });

  it("fetches item household activity by mediaID or entityID", async () => {
    const viewers: HouseholdViewerActivity[] = [
      {
        profileID: "p2",
        displayName: "Sam",
        avatar: "owl.2",
        pictureURL: "/api/profiles/picture/p2?v=2-1",
        watched: true,
        favorited: true,
        rating: 9,
        lastActivityAt: "2026-12-15T12:00:00Z",
      },
    ];
    vi.mocked(getJSON).mockResolvedValue({ viewers });

    await expect(fetchItemHouseholdActivity({ mediaID: "m1" })).resolves.toEqual(viewers);
    expect(getJSON).toHaveBeenCalledWith("/api/household-activity/item?mediaID=m1", undefined);

    await expect(fetchItemHouseholdActivity({ entityID: "e1" })).resolves.toEqual(viewers);
    expect(getJSON).toHaveBeenCalledWith("/api/household-activity/item?entityID=e1", undefined);

    await expect(fetchItemHouseholdActivity({})).resolves.toEqual([]);
  });

  it("formats watched-by and loved-by summaries", () => {
    expect(formatWatchedBySummary([], t)).toBe("");
    expect(
      formatWatchedBySummary(
        [
          {
            profileID: "p1",
            displayName: "Alex",
            watched: true,
            favorited: false,
            rating: 0,
            lastActivityAt: "2026-12-15T12:00:00Z",
          },
        ],
        t,
      ),
    ).toBe("Watched by Alex");
    expect(
      formatWatchedBySummary(
        [
          {
            profileID: "p1",
            displayName: "Alex",
            watched: true,
            favorited: false,
            rating: 0,
            lastActivityAt: "2026-12-15T12:00:00Z",
          },
          {
            profileID: "p2",
            displayName: "Sam",
            watched: true,
            favorited: true,
            rating: 8,
            lastActivityAt: "2026-12-14T12:00:00Z",
          },
        ],
        t,
      ),
    ).toBe("Watched by Alex, Sam");
    expect(
      formatWatchedBySummary(
        [
          {
            profileID: "p2",
            displayName: "Sam",
            watched: false,
            favorited: true,
            rating: 9,
            lastActivityAt: "2026-12-14T12:00:00Z",
          },
        ],
        t,
      ),
    ).toBe("Loved by Sam");
  });

  it("caches useHouseholdWatchedSummary per identity epoch, clears on clearViewerCache, and fails soft", async () => {
    const sampleViewer: HouseholdViewerActivity = {
      profileID: "p2",
      displayName: "Sam",
      avatar: "owl.2",
      watched: true,
      favorited: false,
      rating: 0,
      lastActivityAt: "2026-12-15T12:00:00Z",
    };
    vi.mocked(getJSON).mockResolvedValueOnce({
      enabled: true,
      byMedia: { "media-1": [sampleViewer] },
      byEntity: { "entity-1": [sampleViewer] },
    });

    const first = renderHook(() => useHouseholdWatchedSummary(), { wrapper });
    const second = renderHook(() => useHouseholdWatchedSummary(), { wrapper });

    await waitFor(() => {
      expect(first.result.current.enabled).toBe(true);
    });
    expect(first.result.current.byMedia.get("media-1")).toEqual([sampleViewer]);
    expect(second.result.current.byEntity.get("entity-1")).toEqual([sampleViewer]);
    expect(getJSON).toHaveBeenCalledTimes(1);

    vi.mocked(getJSON).mockRejectedValueOnce(new Error("offline"));
    act(() => {
      clearViewerCache();
    });
    expect(first.result.current.enabled).toBe(false);
    expect(first.result.current.byMedia.size).toBe(0);

    mocks.identity = "viewer-2";
    first.rerender();
    await waitFor(() => {
      expect(getJSON).toHaveBeenCalledTimes(2);
    });
    expect(first.result.current.enabled).toBe(false);
    expect(first.result.current.byMedia.size).toBe(0);
  });
});

import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setIdentityEpochSignal } from "@/lib/api";
import { fetchClientPrefs, setClientPref } from "@/lib/graphql";
import type { ClientPref } from "@/lib/graphql/types";
import {
  ALWAYS_SKIP_PREF_KEY,
  nextUnskippedIndex,
  parseAlwaysSkipIDs,
  resetAlwaysSkipForTest,
  useAlwaysSkipTracks,
} from "./alwaysSkip";

vi.mock("@/lib/graphql", () => ({
  fetchClientPrefs: vi.fn(),
  setClientPref: vi.fn(),
}));

describe("parseAlwaysSkipIDs", () => {
  it("parses valid JSON string arrays and ignores malformed or non-string values", () => {
    expect([...parseAlwaysSkipIDs(undefined)]).toEqual([]);
    expect([...parseAlwaysSkipIDs("")]).toEqual([]);
    expect([...parseAlwaysSkipIDs("not-json")]).toEqual([]);
    expect([...parseAlwaysSkipIDs('{"id":"t1"}')]).toEqual([]);
    expect([...parseAlwaysSkipIDs('["t1","",42,null,"t2","t1"]')]).toEqual(["t1", "t2"]);
  });
});

describe("nextUnskippedIndex", () => {
  const items = [{ id: "a" }, { id: "b" }, { id: "c" }, { id: "d" }, { id: "e" }];

  it("skips consecutive tracks forward and backward", () => {
    const skipped = new Set(["b", "c"]);
    expect(nextUnskippedIndex(items, 1, 1, skipped)).toBe(3);
    expect(nextUnskippedIndex(items, 2, -1, skipped)).toBe(0);
    expect(nextUnskippedIndex(items, 0, 1, skipped)).toBe(0);
  });

  it("returns -1 when reaching either end without wrap", () => {
    const skipped = new Set(["a", "d", "e"]);
    expect(nextUnskippedIndex(items, 3, 1, skipped, false)).toBe(-1);
    expect(nextUnskippedIndex(items, 0, -1, skipped, false)).toBe(-1);
    expect(nextUnskippedIndex(items, items.length, 1, new Set(), false)).toBe(-1);
    expect(nextUnskippedIndex(items, -1, -1, new Set(), false)).toBe(-1);
  });

  it("wraps around under repeat-all across consecutive skipped tracks", () => {
    const skipped = new Set(["a", "e"]);
    expect(nextUnskippedIndex(items, 4, 1, skipped, true)).toBe(1);
    expect(nextUnskippedIndex(items, 0, -1, skipped, true)).toBe(3);
    expect(nextUnskippedIndex(items, items.length, 1, skipped, true)).toBe(1);
    expect(nextUnskippedIndex(items, -1, -1, skipped, true)).toBe(3);
  });

  it("terminates and returns -1 when every track is skipped or the list is empty", () => {
    const allSkipped = new Set(items.map((item) => item.id));
    expect(nextUnskippedIndex(items, 0, 1, allSkipped, false)).toBe(-1);
    expect(nextUnskippedIndex(items, 0, 1, allSkipped, true)).toBe(-1);
    expect(nextUnskippedIndex(items, 2, -1, allSkipped, true)).toBe(-1);
    expect(nextUnskippedIndex([], 0, 1, new Set(), true)).toBe(-1);
  });
});

describe("useAlwaysSkipTracks", () => {
  beforeEach(() => {
    window.localStorage.clear();
    setIdentityEpochSignal(undefined);
    resetAlwaysSkipForTest();
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
    vi.mocked(setClientPref).mockReset().mockResolvedValue({ key: ALWAYS_SKIP_PREF_KEY });
  });

  afterEach(() => {
    cleanup();
    resetAlwaysSkipForTest();
    window.localStorage.clear();
    setIdentityEpochSignal(undefined);
  });

  it("scopes localStorage by viewerIdentity and isolates across profiles", () => {
    window.localStorage.setItem("beamfall.player.alwaysSkipTracks.viewer-a", '["t1","t2"]');
    window.localStorage.setItem("beamfall.player.alwaysSkipTracks.viewer-b", '["t3"]');

    const { result, rerender } = renderHook(
      ({ identity, prefs }: { identity: string | null; prefs?: readonly ClientPref[] }) =>
        useAlwaysSkipTracks(identity, prefs),
      { initialProps: { identity: "viewer-a" as string | null, prefs: undefined } },
    );

    expect(result.current.isSkipped("t1")).toBe(true);
    expect(result.current.isSkipped("t3")).toBe(false);

    rerender({ identity: "viewer-b", prefs: undefined });
    expect(result.current.isSkipped("t1")).toBe(false);
    expect(result.current.isSkipped("t3")).toBe(true);

    rerender({ identity: null, prefs: undefined });
    expect(result.current.skippedIDs.size).toBe(0);
  });

  it("syncs from clientPrefs, mirrors to localStorage, and persists toggles", async () => {
    const { result, rerender } = renderHook(
      ({ prefs, synced }: { prefs?: readonly ClientPref[]; synced?: boolean }) =>
        useAlwaysSkipTracks("viewer-a", prefs, { synced }),
      {
        initialProps: {
          prefs: [{ key: ALWAYS_SKIP_PREF_KEY, value: '["t2"]' }] as readonly ClientPref[],
          synced: true,
        },
      },
    );

    expect([...result.current.skippedIDs]).toEqual(["t2"]);
    expect(window.localStorage.getItem("beamfall.player.alwaysSkipTracks.viewer-a")).toBe('["t2"]');

    // Updating clientPrefs from server updates local state and mirror.
    rerender({
      prefs: [{ key: ALWAYS_SKIP_PREF_KEY, value: '["t2","t4"]' }],
      synced: true,
    });
    expect([...result.current.skippedIDs]).toEqual(["t2", "t4"]);
    expect(window.localStorage.getItem("beamfall.player.alwaysSkipTracks.viewer-a")).toBe(
      '["t2","t4"]',
    );

    // Toggling off t2 and on t5 persists to clientPrefs and localStorage.
    act(() => result.current.toggleAlwaysSkip("t2"));
    expect([...result.current.skippedIDs]).toEqual(["t4"]);
    await waitFor(() => expect(setClientPref).toHaveBeenCalledWith(ALWAYS_SKIP_PREF_KEY, '["t4"]'));

    act(() => result.current.toggleAlwaysSkip("t4"));
    expect(result.current.skippedIDs.size).toBe(0);
    expect(window.localStorage.getItem("beamfall.player.alwaysSkipTracks.viewer-a")).toBeNull();
    await waitFor(() => expect(setClientPref).toHaveBeenLastCalledWith(ALWAYS_SKIP_PREF_KEY, ""));
  });

  it("preserves localStorage while synced is false until clientPrefs resolve", () => {
    window.localStorage.setItem("beamfall.player.alwaysSkipTracks.viewer-a", '["t1"]');
    const { result, rerender } = renderHook(
      ({ prefs, synced }: { prefs: readonly ClientPref[]; synced: boolean }) =>
        useAlwaysSkipTracks("viewer-a", prefs, { synced }),
      { initialProps: { prefs: [] as readonly ClientPref[], synced: false } },
    );

    expect(result.current.isSkipped("t1")).toBe(true);
    expect(fetchClientPrefs).not.toHaveBeenCalled();

    rerender({ prefs: [{ key: ALWAYS_SKIP_PREF_KEY, value: '["t9"]' }], synced: true });
    expect(result.current.isSkipped("t1")).toBe(false);
    expect(result.current.isSkipped("t9")).toBe(true);
  });

  it("fetches clientPrefs when omitted and keeps optimistic edits over stale reads", async () => {
    let resolveRead!: (prefs: ClientPref[]) => void;
    vi.mocked(fetchClientPrefs).mockReturnValue(
      new Promise<ClientPref[]>((resolve) => {
        resolveRead = resolve;
      }),
    );

    const { result } = renderHook(() => useAlwaysSkipTracks("viewer-a"));
    expect(fetchClientPrefs).toHaveBeenCalledTimes(1);

    act(() => result.current.toggleAlwaysSkip("t7"));
    expect(result.current.isSkipped("t7")).toBe(true);

    await act(async () => {
      resolveRead([{ key: ALWAYS_SKIP_PREF_KEY, value: '["t1"]' }]);
    });

    // The in-flight edit must not be overwritten by the older server read.
    expect(result.current.isSkipped("t7")).toBe(true);
    expect(result.current.isSkipped("t1")).toBe(false);
  });
});

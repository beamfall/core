import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const listeners: ((event: { type: string; data: string }) => void)[] = [];
vi.mock("@/lib/api", () => ({
  subscribeEvents: (fn: (event: { type: string; data: string }) => void) => {
    listeners.push(fn);
    return () => undefined;
  },
}));
vi.mock("@/lib/graphql/watchparty", () => ({
  calibrateWatchPartyClock: vi.fn(async () => ({
    offsetMS: 250,
    roundTripMS: 4,
  })),
}));
const joinSlideGroup = vi.fn(async () => undefined);
const transitionSlideGroup = vi.fn(async () => undefined);
vi.mock("@/lib/graphql/slideGroup", () => ({
  joinSlideGroup: (...args: unknown[]) => joinSlideGroup(...(args as [])),
  transitionSlideGroup: (...args: unknown[]) => transitionSlideGroup(...(args as [])),
}));

import { SLIDE_GROUP_START_MS, useSlideGroup } from "./useSlideGroup";

const timeline = {
  slideIndex: 0,
  item: "m1",
  intervalMS: 5000,
  fadeMS: 1000,
  paused: false,
  queue: "/slideshow?collection=c",
};

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
  vi.useRealTimers();
  listeners.length = 0;
  joinSlideGroup.mockClear();
  transitionSlideGroup.mockClear();
});

describe("useSlideGroup", () => {
  it("joins with the calibrated offset and starts the show when no anchor arrives", async () => {
    renderHook(() => useSlideGroup("g1", () => timeline));
    await act(async () => {});
    expect(joinSlideGroup).toHaveBeenCalledWith("g1", 250);
    await act(async () => {
      vi.advanceTimersByTime(SLIDE_GROUP_START_MS);
    });
    expect(transitionSlideGroup).toHaveBeenCalledWith("g1", timeline);
  });

  it("follows the group's anchor and does not start its own", async () => {
    const { result } = renderHook(() => useSlideGroup("g1", () => timeline));
    await act(async () => {});
    const payload = {
      groupID: "g1",
      signal: "transition",
      slides: true,
      item: "m4",
      slideIndex: 3,
      presentAtMS: 9000,
      intervalMS: 5000,
    };
    act(() => {
      for (const fn of listeners) fn({ type: "group.sync", data: JSON.stringify({ payload }) });
    });
    expect(result.current.clock).toMatchObject({
      slideIndex: 3,
      item: "m4",
      offsetMS: 250,
    });
    await act(async () => {
      vi.advanceTimersByTime(SLIDE_GROUP_START_MS);
    });
    expect(transitionSlideGroup).not.toHaveBeenCalled();
  });

  it("stays out of groups when no group is named", async () => {
    renderHook(() => useSlideGroup(null, () => timeline));
    await act(async () => {});
    expect(joinSlideGroup).not.toHaveBeenCalled();
    expect(listeners).toHaveLength(0);
  });
});

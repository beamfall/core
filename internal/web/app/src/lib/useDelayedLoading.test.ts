import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useDelayedLoading } from "./useDelayedLoading";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("useDelayedLoading", () => {
  it("stays false until 120ms elapses while loading", () => {
    vi.useFakeTimers();
    const { result } = renderHook(({ loading }) => useDelayedLoading(loading), {
      initialProps: { loading: true },
    });

    expect(result.current).toBe(false);

    act(() => {
      vi.advanceTimersByTime(119);
    });
    expect(result.current).toBe(false);

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(result.current).toBe(true);
  });

  it("never flashes true when loading finishes before the delay", () => {
    vi.useFakeTimers();
    const { result, rerender } = renderHook(({ loading }) => useDelayedLoading(loading), {
      initialProps: { loading: true },
    });

    act(() => {
      vi.advanceTimersByTime(80);
    });
    expect(result.current).toBe(false);

    rerender({ loading: false });
    expect(result.current).toBe(false);

    act(() => {
      vi.advanceTimersByTime(120);
    });
    expect(result.current).toBe(false);
  });

  it("drops back to false immediately when loading settles after showing", () => {
    vi.useFakeTimers();
    const { result, rerender } = renderHook(({ loading }) => useDelayedLoading(loading, 50), {
      initialProps: { loading: true },
    });

    act(() => {
      vi.advanceTimersByTime(50);
    });
    expect(result.current).toBe(true);

    rerender({ loading: false });
    expect(result.current).toBe(false);
  });

  it("returns loading immediately when delayMs <= 0", () => {
    const { result, rerender } = renderHook(({ loading }) => useDelayedLoading(loading, 0), {
      initialProps: { loading: true },
    });
    expect(result.current).toBe(true);
    rerender({ loading: false });
    expect(result.current).toBe(false);
  });
});

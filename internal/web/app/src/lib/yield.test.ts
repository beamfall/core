import { afterEach, describe, expect, it, vi } from "vitest";
import { mapWithYield, yieldToMain } from "./yield";

describe("yieldToMain", () => {
  const originalScheduler = (globalThis as { scheduler?: unknown }).scheduler;

  afterEach(() => {
    if (originalScheduler === undefined) {
      delete (globalThis as { scheduler?: unknown }).scheduler;
    } else {
      Object.defineProperty(globalThis, "scheduler", {
        configurable: true,
        writable: true,
        value: originalScheduler,
      });
    }
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("uses scheduler.yield() when available", async () => {
    const yieldFn = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis, "scheduler", {
      configurable: true,
      writable: true,
      value: { yield: yieldFn },
    });

    await yieldToMain();

    expect(yieldFn).toHaveBeenCalledTimes(1);
  });

  it("falls back to setTimeout(0) when scheduler.yield() is unavailable", async () => {
    vi.useFakeTimers();
    delete (globalThis as { scheduler?: unknown }).scheduler;
    const setTimeoutSpy = vi.spyOn(globalThis, "setTimeout");

    let settled = false;
    const pending = yieldToMain().then(() => {
      settled = true;
    });

    expect(settled).toBe(false);
    expect(setTimeoutSpy).toHaveBeenCalledWith(expect.any(Function), 0);

    await vi.runAllTimersAsync();
    await pending;
    expect(settled).toBe(true);
  });

  it("yields between items in mapWithYield when the 50ms budget is exceeded", async () => {
    const yieldFn = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(globalThis, "scheduler", {
      configurable: true,
      writable: true,
      value: { yield: yieldFn },
    });
    let now = 0;
    vi.spyOn(performance, "now").mockImplementation(() => {
      now += 30;
      return now;
    });

    const result = await mapWithYield([1, 2, 3, 4], (value) => value * 2, 50);

    expect(result).toEqual([2, 4, 6, 8]);
    expect(yieldFn).toHaveBeenCalled();
  });
});

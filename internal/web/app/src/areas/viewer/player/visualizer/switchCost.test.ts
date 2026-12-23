import { describe, expect, it } from "vitest";
import { MIN_SWITCH_SCALE, SWITCH_BUDGET_MS, SwitchCosts, switchScale } from "./switchCost";

// CORE-4757: a switch renders below the render size only when its measured cost would not fit.
describe("switchScale", () => {
  it("keeps the render size when the switch fits the budget or nothing is known", () => {
    expect(switchScale(5, 9)).toBe(1);
    expect(switchScale(5, 0)).toBe(1);
    expect(switchScale(5, Number.NaN)).toBe(1);
  });

  it("picks the largest step that fits", () => {
    // 5 + 0.64 * 14 = 13.96 fits 15; 5 + 0.81 * 14 = 16.3 does not.
    expect(switchScale(5, 14)).toBe(0.8);
    expect(5 + 0.8 * 0.8 * 14).toBeLessThanOrEqual(SWITCH_BUDGET_MS);
  });

  it("never drops below half, even when nothing fits", () => {
    expect(switchScale(5, 200)).toBe(MIN_SWITCH_SCALE);
    expect(switchScale(20, 1)).toBe(MIN_SWITCH_SCALE);
  });
});

describe("SwitchCosts", () => {
  const PX = 3840 * 2160;
  // A device whose passes at the canvas size take 5 ms, timed in whole frames.
  const FIXED = 5;
  // A visual measured from two of its own frames, the least a separation uses.
  const frame = (costs: SwitchCosts, key: string, visualMs: number) => {
    costs.recordFrame(key, FIXED + visualMs, PX, PX);
    costs.recordFrame(key, FIXED + visualMs, PX, PX);
  };
  // A switch at `s` per side: both visuals and the blend at s^2 of their cost, then the fixed
  // passes.
  const switched = (
    costs: SwitchCosts,
    a: string,
    b: string,
    sum: number,
    s: number,
    blendMs = 0,
  ) => costs.recordSwitch(a, b, FIXED + s * s * (sum + blendMs), s * s * PX, PX);
  const fixedMs = (costs: SwitchCosts) => ((costs.fixedMsPerMp ?? Number.NaN) * PX) / 1e6;
  const blendMs = (costs: SwitchCosts) => ((costs.blendMsPerMp ?? Number.NaN) * PX) / 1e6;
  const visualMs = (costs: SwitchCosts, key: string) =>
    ((costs.visualMsPerMp(key) ?? Number.NaN) * PX) / 1e6;

  it("keeps the render size until any visual is measured", () => {
    expect(new SwitchCosts().scale("a", "b", PX, PX)).toBe(1);
  });

  it("assumes a visual not yet measured costs as much as the costliest measured", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    // A rapid change out of unmeasured "x": 15 + 7 assumed; s^2 * 22 <= 15 first holds at 0.8.
    expect(costs.scale("x", "b", PX, PX)).toBe(0.8);
    expect(costs.scale("x", "y", PX, PX)).toBe(costs.scale("a", "a2", PX, PX));
  });

  it("never predicts a visual free, whatever the fixed passes' estimate", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    switched(costs, "a", "b", 12, 0.5);
    // A frame no costlier than the fixed passes still counts a quarter as the visual's own.
    frame(costs, "c", 0);
    expect(visualMs(costs, "c")).toBeCloseTo(FIXED / 4);
  });

  it("counts the switch frames kept for a visual as one sample", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    switched(costs, "a", "b", 12, 0.5);
    switched(costs, "a", "b", 12, 0.5);
    frame(costs, "b", 2);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
    // A frame that separates 7 ms: 7 * 0.5 + 0.25 * (15 + 7) = 9. One earlier sample: (5 + 7) / 2.
    costs.recordSwitch("a", "b", 9, 0.25 * PX, PX);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(6);
  });

  it("counts the fixed passes as the visual's until a switch separates them", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    expect(visualMs(costs, "a")).toBeCloseTo(15);
    expect(costs.fixedMsPerMp).toBeUndefined();
    // Unmeasured "b" is assumed as costly as "a": s^2 * 30 <= 15 first holds at 0.7.
    expect(costs.scale("a", "b", PX, PX)).toBe(0.7);
  });

  it("separates the fixed passes from a switch between two measured visuals", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    switched(costs, "a", "b", 12, 0.5);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
    expect(visualMs(costs, "a")).toBeCloseTo(10);
    expect(visualMs(costs, "b")).toBeCloseTo(2);
    // One scale cannot tell the fixed passes from a blend of 10 ms and none: 32 * s^2 <= 15.
    expect(costs.scale("a", "b", PX, PX)).toBe(0.6);
    // A second scale can: 5 + s^2 * 12 <= 15 holds at 0.9.
    switched(costs, "a", "b", 12, 0.7);
    expect(blendMs(costs)).toBeCloseTo(0);
    expect(costs.scale("a", "b", PX, PX)).toBe(0.9);
    // A light pair keeps the render size.
    frame(costs, "c", 3);
    expect(costs.scale("b", "c", PX, PX)).toBe(1);
  });

  it("does not separate the fixed passes from a switch too close to the visuals' own frames", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    switched(costs, "a", "b", 12, 0.9);
    expect(costs.fixedMsPerMp).toBeUndefined();
  });

  it("separates the fixed passes once an unmeasured incoming visual's own frames are", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    switched(costs, "a", "b", 12, 0.5);
    expect(costs.fixedMsPerMp).toBeUndefined();
    costs.recordFrame("b", FIXED + 2, PX, PX);
    expect(costs.fixedMsPerMp).toBeUndefined();
    costs.recordFrame("b", FIXED + 2, PX, PX);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
    expect(visualMs(costs, "b")).toBeCloseTo(2);
    // Kept frames are used once.
    costs.recordFrame("b", FIXED + 2, PX, PX);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
  });

  it("drops kept switch frames when a switch goes to another visual first", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    switched(costs, "a", "b", 12, 0.5);
    switched(costs, "a", "c", 14, 0.5);
    frame(costs, "b", 2);
    expect(costs.fixedMsPerMp).toBeUndefined();
    frame(costs, "c", 4);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
    // Nothing is kept or learned without the outgoing cost.
    switched(costs, "x", "z", 24, 0.5);
    expect(costs.visualMsPerMp("z")).toBeUndefined();
  });

  it("moves a settled estimate only a step on an outlier and ignores invalid samples", () => {
    const costs = new SwitchCosts();
    for (let i = 0; i < 4; i++) costs.recordFrame("a", 10, PX, PX);
    costs.recordFrame("a", 1000, PX, PX);
    // The sample is clamped to twice the estimate and weighted a quarter: 10 + 0.25 * 10.
    expect(visualMs(costs, "a")).toBeCloseTo(12.5);
    costs.recordFrame("a", -1, PX, PX);
    costs.recordFrame("a", 5, 0, PX);
    costs.recordFrame("a", 5, PX, 0);
    expect(visualMs(costs, "a")).toBeCloseTo(12.5);
  });

  it("averages its first samples, so a bad first one does not stick", () => {
    const costs = new SwitchCosts();
    costs.recordFrame("a", 1, PX, PX);
    for (let i = 0; i < 3; i++) costs.recordFrame("a", 13, PX, PX);
    expect(visualMs(costs, "a")).toBeCloseTo(10);
  });

  it("learns an incoming visual only from its own frames", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    switched(costs, "a", "y", 24, 0.5);
    expect(costs.visualMsPerMp("y")).toBeUndefined();
  });

  it("drops a separation sample no fixed cost could explain", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    // Faster than both visuals at that scale with no fixed passes at all.
    costs.recordSwitch("a", "b", 1, 0.25 * PX, PX);
    expect(costs.fixedMsPerMp).toBeUndefined();
    switched(costs, "a", "b", 12, 0.5);
    expect(((costs.fixedMsPerMp ?? 0) * PX) / 1e6).toBeCloseTo(FIXED);
  });

  // CORE-4757: the blend renders at the switch's scale, so counting it with the passes at the
  // canvas size predicts a switch at a larger scale too cheap.
  it("fits the blend apart from the fixed passes once switches ran at two scales", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 4);
    frame(costs, "b", 4);
    switched(costs, "a", "b", 8, 0.5, 4);
    switched(costs, "a", "b", 8, 0.7, 4);
    expect(fixedMs(costs)).toBeCloseTo(FIXED);
    expect(blendMs(costs)).toBeCloseTo(4);
    // 5 + 8 + 4 = 17 does not fit at the render size; 5 + 0.81 * 12 does at 0.9.
    expect(costs.scale("a", "b", PX, PX)).toBe(0.9);
  });

  it("tells the blend from the fixed passes with switches at the render size", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 4);
    frame(costs, "b", 4);
    switched(costs, "a", "b", 8, 1, 4);
    switched(costs, "a", "b", 8, 0.5, 4);
    expect(fixedMs(costs)).toBeCloseTo(FIXED);
    expect(blendMs(costs)).toBeCloseTo(4);
  });

  // Codex review of PR 320: full-size switches at two governor levels share a share of their
  // visuals' frames but not their blend's pixels.
  it("fits the blend from full-size switches at two governor levels", () => {
    const costs = new SwitchCosts();
    const quarter = PX / 4;
    // At the render size: visuals of 4 ms, a blend of 4 ms.
    frame(costs, "a", 4);
    frame(costs, "b", 4);
    costs.recordSwitch("a", "b", FIXED + 8 + 4, PX, PX);
    // At half the render size per side: a quarter of each.
    for (const key of ["a|half", "b|half"]) {
      costs.recordFrame(key, FIXED + 1, quarter, PX);
      costs.recordFrame(key, FIXED + 1, quarter, PX);
    }
    costs.recordSwitch("a|half", "b|half", FIXED + 2 + 1, quarter, PX);
    expect(fixedMs(costs)).toBeCloseTo(FIXED);
    expect(blendMs(costs)).toBeCloseTo(4);
  });

  // Codex review of PR 320: a switch too fast for the fixed passes the cheapest visual allows
  // must not drag the fitted blend to zero, whichever is measured first.
  it.each([
    ["before", true],
    ["after", false],
  ])("ignores a switch faster than the cheapest visual allows, measured %s it", (_, first) => {
    const costs = new SwitchCosts();
    const cheap = () => frame(costs, "c", 2 - FIXED);
    if (first) cheap();
    frame(costs, "a", 10 - FIXED);
    frame(costs, "b", 10 - FIXED);
    // At least 18 ms in truth (20 less at most 2 of fixed passes): a noisy 14 ms.
    costs.recordSwitch("a", "b", 14, PX, PX);
    if (!first) cheap();
    // A half-scale switch with no blend cost to speak of.
    costs.recordSwitch("a", "b", 8, PX / 4, PX);
    // A switch of the two 10 ms visuals at full size costs at least 18 ms against a 15 ms
    // budget: the noisy frame must not make 0.9 look affordable.
    expect(costs.scale("a", "b", PX, PX)).toBeLessThan(0.9);
  });

  // Codex review of PR 320: a valid switch must not average an excluded step back into the fit.
  it("restarts a step a cheaper visual showed too fast", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 7 - FIXED);
    frame(costs, "b", 7 - FIXED);
    // A noisy 8 ms full-size switch: f >= 6 of 7, allowed until a 2 ms visual is measured.
    costs.recordSwitch("a", "b", 8, PX, PX);
    frame(costs, "c", 2 - FIXED);
    // A valid 18 ms switch: averaged with the excluded one it would look like 13 ms.
    costs.recordSwitch("a", "b", 18, PX, PX);
    expect(costs.scale("a", "b", PX, PX)).toBeLessThan(1);
  });

  it.each([0, 4, 12])(
    "never predicts a switch too cheap from switches at one scale, with a %i ms blend",
    (blendCost) => {
      const costs = new SwitchCosts();
      frame(costs, "a", 4);
      frame(costs, "b", 4);
      switched(costs, "a", "b", 8, 0.5, blendCost);
      expect(costs.blendMsPerMp).toBeUndefined();
      const s = costs.scale("a", "b", PX, PX);
      expect(FIXED + s * s * (8 + blendCost)).toBeLessThanOrEqual(SWITCH_BUDGET_MS);
    },
  );

  // A settled step near zero must still follow switches that cost more for long.
  it("follows a sustained change in switch cost across zero", () => {
    const costs = new SwitchCosts();
    for (const key of ["a", "b"]) {
      costs.recordFrame(key, 5, PX, PX);
      costs.recordFrame(key, 5, PX, PX);
    }
    for (let i = 0; i < 4; i++) costs.recordSwitch("a", "b", 8, PX, PX);
    expect(costs.scale("a", "b", PX, PX)).toBe(1);
    for (let i = 0; i < 100; i++) costs.recordSwitch("a", "b", 17, PX, PX);
    expect(costs.scale("a", "b", PX, PX)).toBeLessThan(1);
  });

  it("scales the fixed passes with the canvas", () => {
    const costs = new SwitchCosts();
    frame(costs, "a", 10);
    frame(costs, "b", 2);
    switched(costs, "a", "b", 12, 0.5);
    // At a quarter of the canvas and render pixels, everything costs a quarter and fits.
    expect(costs.scale("a", "b", PX / 4, PX / 4)).toBe(1);
  });
});

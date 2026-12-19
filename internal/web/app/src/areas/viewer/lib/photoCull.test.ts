import { describe, expect, it, vi } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import {
  type CullKeyInput,
  centrePixel,
  compareRefusal,
  cullingSet,
  cullKey,
  cullShortcuts,
  endLoupe,
  FIT,
  filterCullSet,
  fittedBox,
  fittedDelta,
  fittedPoint,
  focusAfterHide,
  focusPane,
  offersCulling,
  openCompare,
  optionKeyName,
  PHOTO_CULL_MAX_ITEMS,
  PhotoCullRatings,
  panBy,
  paneMediaID,
  paneTransform,
  RATING_ECHO_WINDOW_MS,
  RatingEchoes,
  ratingStars,
  starsRating,
  startLoupe,
  toggleLock,
  transformPane,
  zoomAt,
} from "./photoCull";

function key(over: Partial<CullKeyInput>): CullKeyInput {
  return {
    type: "keydown",
    key: "",
    code: "",
    altKey: false,
    ctrlKey: false,
    metaKey: false,
    shiftKey: false,
    repeat: false,
    isComposing: false,
    target: null,
    ...over,
  };
}

function photo(id: string, over: Partial<SourceItem> = {}): SourceItem {
  return { id, kind: "media", title: id, mediaClass: "image", ...over } as SourceItem;
}

describe("keyboard-culling", () => {
  it("maps P, X and U to flags case-insensitively", () => {
    expect(cullKey("grid", key({ key: "p", code: "KeyP" }))).toEqual({
      type: "flag",
      flag: "pick",
    });
    expect(cullKey("grid", key({ key: "X", code: "KeyX", shiftKey: true }))).toEqual({
      type: "flag",
      flag: "reject",
    });
    expect(cullKey("compare", key({ key: "u", code: "KeyU" }))).toEqual({
      type: "flag",
      flag: null,
    });
  });

  it("rates by the physical digit, top row or numpad, and 0 clears", () => {
    expect(cullKey("grid", key({ key: "&", code: "Digit1", shiftKey: true }))).toEqual({
      type: "rate",
      stars: 1,
    });
    expect(cullKey("grid", key({ key: "5", code: "Numpad5" }))).toEqual({ type: "rate", stars: 5 });
    expect(cullKey("grid", key({ key: "0", code: "Digit0" }))).toEqual({ type: "rate", stars: 0 });
    expect(cullKey("grid", key({ key: "6", code: "Digit6" }))).toBeNull();
  });

  it("ignores auto-repeat for flags and ratings, typing, IME and shortcuts with Ctrl or Cmd", () => {
    expect(cullKey("grid", key({ key: "p", code: "KeyP", repeat: true }))).toBeNull();
    expect(cullKey("grid", key({ key: "3", code: "Digit3", repeat: true }))).toBeNull();
    expect(cullKey("grid", key({ key: "p", code: "KeyP", isComposing: true }))).toBeNull();
    expect(cullKey("grid", key({ key: "p", code: "KeyP", metaKey: true }))).toBeNull();
    expect(cullKey("grid", key({ key: "x", code: "KeyX", ctrlKey: true }))).toBeNull();
    const input = document.createElement("input");
    document.body.append(input);
    expect(cullKey("grid", key({ key: "p", code: "KeyP", target: input }))).toBeNull();
    input.remove();
  });

  it("moves with arrows, extends with Shift and toggles selection with Space in the grid", () => {
    expect(cullKey("grid", key({ key: "ArrowRight" }))).toEqual({ type: "move", dx: 1, dy: 0 });
    expect(cullKey("grid", key({ key: "ArrowDown", shiftKey: true }))).toEqual({
      type: "extend",
      dx: 0,
      dy: 1,
    });
    expect(cullKey("grid", key({ key: " ", code: "Space" }))).toEqual({ type: "toggle-select" });
    expect(cullKey("grid", key({ key: "c", code: "KeyC" }))).toEqual({ type: "compare" });
    expect(cullKey("grid", key({ key: "l", code: "KeyL" }))).toBeNull();
  });

  it("maps 1-5 stars to the 0-10 scale and rounds an odd rating up", () => {
    expect(starsRating(4)).toBe(8);
    expect(starsRating(0)).toBe(0);
    expect(ratingStars(8)).toBe(4);
    expect(ratingStars(7)).toBe(4);
    expect(ratingStars(1)).toBe(1);
    expect(ratingStars(0)).toBe(0);
    expect(ratingStars(10)).toBe(5);
  });

  it("culls only listed, unblocked photos, capped", () => {
    const items = [
      photo("a"),
      photo("blocked", { locked: true }),
      photo("video", { mediaClass: "video" }),
      photo("folder", { kind: "entity" }),
    ];
    expect(cullingSet(items).items.map((item) => item.id)).toEqual(["a"]);
    expect(offersCulling(items)).toBe(true);
    expect(offersCulling([photo("v", { mediaClass: "video" })])).toBe(false);
    const many = Array.from({ length: PHOTO_CULL_MAX_ITEMS + 1 }, (_, i) => photo(`p${i}`));
    const capped = cullingSet(many);
    expect(capped.items).toHaveLength(PHOTO_CULL_MAX_ITEMS);
    expect(capped.capped).toBe(true);
  });
});

describe("instant-filter", () => {
  const items = ["a", "b", "c", "d"].map((id) => photo(id));
  const flags: Record<string, "pick" | "reject"> = { a: "pick", b: "reject" };
  const flagOf = (id: string) => flags[id];

  it("filters picks and rejects from the flags with no read", () => {
    const ratingOf = () => undefined;
    expect(filterCullSet(items, "picks", flagOf, ratingOf).items.map((i) => i.id)).toEqual(["a"]);
    expect(filterCullSet(items, "rejects", flagOf, ratingOf).items.map((i) => i.id)).toEqual(["b"]);
    expect(filterCullSet(items, "all", flagOf, ratingOf).items).toHaveLength(4);
    expect(filterCullSet(items, "picks", flagOf, ratingOf).partial).toBe(false);
  });

  it("never counts an unknown rating as rated or unrated, and marks the result partial", () => {
    const ratings: Record<string, number> = { a: 8, b: 0 };
    const ratingOf = (id: string) => ratings[id];
    const rated = filterCullSet(items, "rated", flagOf, ratingOf);
    expect(rated.items.map((i) => i.id)).toEqual(["a"]);
    expect(rated).toMatchObject({ partial: true, known: 2, total: 4 });
    expect(filterCullSet(items, "unrated", flagOf, ratingOf).items.map((i) => i.id)).toEqual(["b"]);
    ratings.c = 0;
    ratings.d = 3;
    expect(filterCullSet(items, "unrated", flagOf, ratingOf)).toMatchObject({ partial: false });
  });
});

describe("focus after hide", () => {
  const order = ["a", "b", "c", "d", "e"].map((id) => ({ id }));
  const shown = (...ids: string[]) => ids.map((id) => ({ id }));

  it("picks the next shown photo, the previous at the end, and the first with no place", () => {
    expect(focusAfterHide(order, shown("a", "c", "e"), "b")).toBe("c");
    expect(focusAfterHide(order, shown("a", "c"), "e")).toBe("c");
    expect(focusAfterHide(order, shown("b", "d"), null)).toBe("b");
    expect(focusAfterHide(order, shown(), "b")).toBeNull();
  });

  it("uses the last known place when the photo left the set", () => {
    const after = ["a", "b", "d", "e"].map((id) => ({ id }));
    expect(focusAfterHide(after, shown("a", "d", "e"), "c", 2)).toBe("d");
    expect(focusAfterHide(after, shown("a", "b"), "z", 4)).toBe("b");
  });
});

describe("cheat-sheet", () => {
  it("lists only the shortcuts active in each context", () => {
    const grid = cullShortcuts("grid", "Alt").map((s) => s.label);
    const compare = cullShortcuts("compare", "Alt").map((s) => s.label);
    expect(grid).toContain("photoCullKeySelect");
    expect(grid).toContain("photoCullKeyCompare");
    expect(grid).not.toContain("photoCullKeyLock");
    expect(grid).not.toContain("photoCullKeyLoupe");
    expect(compare).toContain("photoCullKeyLock");
    expect(compare).toContain("photoCullKeyLoupe");
    expect(compare).not.toContain("photoCullKeySelect");
    expect(cullShortcuts("loupe", "Alt").map((s) => s.label)).toEqual(["photoCullKeyEndLoupe"]);
  });

  it("names Space, Shift and Escape by catalog key, never as English text", () => {
    const keys = (["grid", "compare", "loupe"] as const).flatMap((context) =>
      cullShortcuts(context, "Alt").flatMap((s) => s.keys),
    );
    expect(keys).toContainEqual({ name: "keySpace" });
    expect(keys).toContainEqual({ name: "keyShift" });
    expect(keys).toContainEqual({ name: "keyEscape" });
    for (const english of ["Space", "Shift", "Esc", "Escape"]) expect(keys).not.toContain(english);
  });

  it("names Option on Apple platforms and Alt elsewhere", () => {
    expect(optionKeyName("MacIntel")).toBe("Option");
    expect(optionKeyName("macOS")).toBe("Option");
    expect(optionKeyName("Win32")).toBe("Alt");
    expect(
      cullShortcuts("compare", "Option").find((s) => s.label === "photoCullKeyLoupe")?.keys,
    ).toEqual(["Option"]);
  });

  it("opens the sheet with ? in any context but the loupe", () => {
    expect(cullKey("grid", key({ key: "?", shiftKey: true }))).toEqual({ type: "sheet" });
    expect(cullKey("compare", key({ key: "?", shiftKey: true }))).toEqual({ type: "sheet" });
    expect(cullKey("loupe", key({ key: "?", shiftKey: true }))).toBeNull();
  });
});

describe("synced-compare", () => {
  it("opens for two to four photos and refuses others", () => {
    expect(compareRefusal(1)).toBe("few");
    expect(compareRefusal(2)).toBeNull();
    expect(compareRefusal(4)).toBeNull();
    expect(compareRefusal(5)).toBe("many");
  });

  it("starts locked and applies one pane's zoom and pan to every pane", () => {
    let state = openCompare(["a", "b", "c"]);
    expect(state.lock).toBe(true);
    state = transformPane(state, 1, (t) => zoomAt(t, 4, 0.25, 0.25));
    state = transformPane(state, 2, (t) => panBy(t, 0.1, 0));
    const first = paneTransform(state, 0);
    expect(paneTransform(state, 1)).toEqual(first);
    expect(paneTransform(state, 2)).toEqual(first);
    expect(first.scale).toBe(4);
  });

  it("aligns the same relative point across photos of different sizes", () => {
    const state = transformPane(openCompare(["a", "b"]), 0, (t) => zoomAt(t, 2, 0.75, 0.75));
    const t = paneTransform(state, 1);
    const [ax, ay] = centrePixel(t, 6000, 4000);
    const [bx, by] = centrePixel(t, 3000, 2000);
    expect(ax / 6000).toBeCloseTo(bx / 3000);
    expect(ay / 4000).toBeCloseTo(by / 2000);
  });

  it("moves pane focus with arrows and clamps it", () => {
    const state = openCompare(["a", "b"]);
    expect(cullKey("compare", key({ key: "ArrowRight", shiftKey: true }))).toEqual({
      type: "move",
      dx: 1,
      dy: 0,
    });
    expect(focusPane(state, 1).focus).toBe(1);
    expect(focusPane(state, 5).focus).toBe(1);
    expect(focusPane(state, -1).focus).toBe(0);
  });
});

describe("lock-zoom-position", () => {
  it("unlocking copies the shared transform, then panes move alone", () => {
    let state = transformPane(openCompare(["a", "b"]), 0, (t) => zoomAt(t, 3));
    state = toggleLock(state);
    expect(state.lock).toBe(false);
    expect(paneTransform(state, 1).scale).toBe(3);
    state = transformPane(state, 1, (t) => zoomAt(t, 2));
    expect(paneTransform(state, 0).scale).toBe(3);
    expect(paneTransform(state, 1).scale).toBe(6);
  });

  it("locking again adopts the focused pane's transform for all", () => {
    let state = toggleLock(openCompare(["a", "b"]));
    state = transformPane(state, 1, (t) => zoomAt(t, 5, 0.2, 0.8));
    state = toggleLock(focusPane(state, 1));
    expect(state.lock).toBe(true);
    expect(paneTransform(state, 0)).toEqual(paneTransform(state, 1));
    expect(paneTransform(state, 0).scale).toBe(5);
  });

  it("keeps zoom within 1-8 and the image covering the pane", () => {
    const fit = { scale: 1, cx: 0.5, cy: 0.5 };
    expect(zoomAt(fit, 100).scale).toBe(8);
    expect(zoomAt(fit, 0.1).scale).toBe(1);
    const panned = panBy(zoomAt(fit, 2), -10, 10);
    expect(panned.cx).toBeCloseTo(0.75);
    expect(panned.cy).toBeCloseTo(0.25);
  });

  it("measures pointer zoom and pan against the fitted photo, not the pane", () => {
    const pane = { left: 100, top: 50, width: 400, height: 300 };
    // A portrait photo (1:2) fits 150 wide and centred; a landscape one (2:1) 400 x 200.
    expect(fittedBox(pane, 0.5)).toEqual({ left: 225, top: 50, width: 150, height: 300 });
    expect(fittedBox(pane, 2)).toEqual({ left: 100, top: 100, width: 400, height: 200 });
    expect(fittedPoint(pane, 0.5, 375, 200)).toEqual([1, 0.5]);
    expect(fittedPoint(pane, 2, 300, 100)).toEqual([0.5, 0]);
    // Dragging the full width of the shown photo moves it by its whole width.
    expect(fittedDelta(pane, 0.5, 150, 30)).toEqual([1, 0.1]);
    expect(fittedPoint({ ...pane, width: 0, height: 0 }, 0.5, 375, 200)).toEqual([0.5, 0.5]);
    // The point under the pointer stays put: zooming at the photo's right edge keeps it there.
    const zoomed = zoomAt(FIT, 2, ...fittedPoint(pane, 0.5, 375, 200));
    expect(zoomed.cx + (1 - 0.5) / zoomed.scale).toBeCloseTo(1);
  });

  it("maps L to lock and +/- to zoom only in compare", () => {
    expect(cullKey("compare", key({ key: "L", code: "KeyL", shiftKey: true }))).toEqual({
      type: "lock",
    });
    expect(cullKey("compare", key({ key: "+", shiftKey: true }))).toEqual({
      type: "zoom",
      direction: 1,
    });
    expect(cullKey("compare", key({ key: "-" }))).toEqual({ type: "zoom", direction: -1 });
    expect(cullKey("grid", key({ key: "+" }))).toBeNull();
  });
});

describe("ab-loupe", () => {
  it("holding Option shows photo A in a B pane, keeping that pane's transform", () => {
    let state = toggleLock(openCompare(["a", "b", "c"]));
    state = transformPane(state, 2, (t) => zoomAt(t, 2));
    const before = paneTransform(state, 2);
    state = startLoupe(state, 2);
    expect(paneMediaID(state, 2)).toBe("a");
    expect(paneMediaID(state, 1)).toBe("b");
    expect(paneTransform(state, 2)).toEqual(before);
    state = endLoupe(state);
    expect(paneMediaID(state, 2)).toBe("c");
  });

  it("does nothing over pane A", () => {
    const state = openCompare(["a", "b"]);
    expect(startLoupe(state, 0)).toBe(state);
  });

  it("starts on Alt down once, ends on Alt up or Escape, and ignores other keys meanwhile", () => {
    expect(cullKey("compare", key({ key: "Alt", code: "AltLeft", altKey: true }))).toEqual({
      type: "loupe-start",
    });
    expect(
      cullKey("compare", key({ key: "Alt", code: "AltLeft", altKey: true, repeat: true })),
    ).toBeNull();
    expect(cullKey("grid", key({ key: "Alt", code: "AltLeft", altKey: true }))).toBeNull();
    expect(cullKey("loupe", key({ type: "keyup", key: "Alt", code: "AltLeft" }))).toEqual({
      type: "loupe-end",
    });
    expect(cullKey("loupe", key({ key: "Escape" }))).toEqual({ type: "loupe-end" });
    // Releasing Alt ends the loupe even in a text field or with Ctrl or Meta still held.
    const field = document.createElement("input");
    for (const over of [{ target: field }, { ctrlKey: true }, { metaKey: true }]) {
      expect(
        cullKey("loupe", key({ type: "keyup", key: "Alt", code: "AltLeft", ...over })),
      ).toEqual({ type: "loupe-end" });
    }
    expect(cullKey("loupe", key({ key: "p", code: "KeyP", altKey: true }))).toBeNull();
    expect(cullKey("compare", key({ key: "π", code: "KeyP", altKey: true }))).toBeNull();
  });
});

describe("photo cull ratings", () => {
  function deferred<T>() {
    let resolve!: (value: T) => void;
    let reject!: (error: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }
  const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

  it("writes 4 stars as 8 and 0 as 0", async () => {
    const write = vi.fn(async (_id: string, rating: number) => rating);
    const ratings = new PhotoCullRatings({ read: async () => 0, write });
    ratings.rate("m1", 4);
    expect(ratings.rating("m1")).toBe(8);
    await flush();
    ratings.rate("m1", 0);
    await flush();
    expect(write.mock.calls).toEqual([
      ["m1", 8],
      ["m1", 0],
    ]);
    expect(ratings.rating("m1")).toBe(0);
  });

  it("reverts a refused write and marks it failed", async () => {
    const ratings = new PhotoCullRatings({
      read: async () => 6,
      write: async () => {
        throw new Error("refused");
      },
    });
    ratings.want(["m1"]);
    await flush();
    ratings.rate("m1", 2);
    expect(ratings.rating("m1")).toBe(4);
    await flush();
    expect(ratings.rating("m1")).toBe(6);
    expect(ratings.failed("m1")).toBe(true);
  });

  it("calls back after reverting a refused write, and not after a stored one", async () => {
    let refuse = true;
    const ratings = new PhotoCullRatings({
      read: async () => 0,
      write: async (_id, rating) => {
        if (refuse) throw new Error("refused");
        return rating;
      },
    });
    const refused = vi.fn(() => ratings.rating("m1"));
    ratings.rate("m1", 2, refused);
    await flush();
    expect(refused).toHaveBeenCalledTimes(1);
    expect(refused.mock.results[0].value).toBeUndefined();
    refuse = false;
    ratings.rate("m1", 3, refused);
    await flush();
    expect(refused).toHaveBeenCalledTimes(1);
  });

  it("reads a photo's rating again after a refused write with nothing to restore", async () => {
    const read = vi.fn(async () => 6);
    const ratings = new PhotoCullRatings({
      read,
      write: async () => {
        throw new Error("refused");
      },
    });
    ratings.rate("m1", 2);
    await flush();
    expect(ratings.failed("m1")).toBe(true);
    expect(read).toHaveBeenCalledTimes(1);
    await flush();
    expect(ratings.rating("m1")).toBe(6);
    expect(ratings.readsPending).toBe(false);
  });

  it("reads again after a refused write even when the photo's earlier read failed", async () => {
    const read = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValue(6);
    const ratings = new PhotoCullRatings({
      read,
      write: async () => {
        throw new Error("refused");
      },
    });
    ratings.want(["m1"]);
    await flush();
    expect(ratings.readFailed("m1")).toBe(true);
    ratings.rate("m1", 2);
    await flush();
    await flush();
    expect(read).toHaveBeenCalledTimes(2);
    expect(ratings.rating("m1")).toBe(6);
    expect(ratings.readFailed("m1")).toBe(false);
    expect(ratings.readsPending).toBe(false);
  });

  it("asks again when a read from before a refused write lands with nothing to restore", async () => {
    const reads: ReturnType<typeof deferred<number>>[] = [];
    const write = deferred<number>();
    const ratings = new PhotoCullRatings({
      read: () => {
        const done = deferred<number>();
        reads.push(done);
        return done.promise;
      },
      write: () => write.promise,
    });
    ratings.want(["m1"]);
    ratings.rate("m1", 3);
    write.reject(new Error("refused"));
    await flush();
    expect(reads).toHaveLength(1);
    reads[0].resolve(2);
    await flush();
    expect(reads).toHaveLength(2);
    reads[1].resolve(4);
    await flush();
    expect(ratings.rating("m1")).toBe(4);
  });

  it("records a failed read, skips it on later asks, and retries only the failures", async () => {
    const read = vi.fn(async (id: string) => {
      if (id === "b") throw new Error("offline");
      return 4;
    });
    const ratings = new PhotoCullRatings({ read, write: async (_id, rating) => rating });
    ratings.want(["a", "b"]);
    await flush();
    expect(ratings.readFailed("b")).toBe(true);
    expect(ratings.readFailed("a")).toBe(false);
    expect(ratings.readsPending).toBe(false);
    ratings.want(["a", "b"]);
    expect(read).toHaveBeenCalledTimes(2);
    read.mockImplementation(async () => 6);
    ratings.retryFailedReads();
    expect(read.mock.calls.map(([id]) => id)).toEqual(["a", "b", "b"]);
    await flush();
    expect(ratings.readFailed("b")).toBe(false);
    expect(ratings.rating("b")).toBe(6);
  });

  it("does not record a read that an invalidation aborted as failed", async () => {
    const ratings = new PhotoCullRatings({
      read: (_id, signal) =>
        new Promise<number>((_resolve, reject) => {
          signal.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
        }),
      write: async (_id, rating) => rating,
    });
    ratings.want(["a"]);
    ratings.invalidate();
    await flush();
    expect(ratings.readFailed("a")).toBe(false);
  });

  it("drops overlapping keys while a write is in flight", async () => {
    const pending = deferred<number>();
    const write = vi.fn(() => pending.promise);
    const ratings = new PhotoCullRatings({ read: async () => 0, write });
    expect(ratings.rate("m1", 3)).toBe("sent");
    expect(ratings.rate("m1", 5)).toBe("dropped");
    pending.resolve(6);
    await flush();
    expect(write).toHaveBeenCalledTimes(1);
    expect(ratings.rating("m1")).toBe(6);
  });

  it("never lets a read started before a write replace the stored rating", async () => {
    const read = deferred<number>();
    const write = deferred<number>();
    const ratings = new PhotoCullRatings({ read: () => read.promise, write: () => write.promise });
    ratings.want(["m1"]);
    ratings.rate("m1", 3);
    write.resolve(6);
    await flush();
    expect(ratings.rating("m1")).toBe(6);
    read.resolve(2);
    await flush();
    expect(ratings.rating("m1")).toBe(6);
  });

  it("keeps at most four reads in flight", async () => {
    const reads: { id: string; done: ReturnType<typeof deferred<number>> }[] = [];
    const ratings = new PhotoCullRatings({
      read: (id) => {
        const done = deferred<number>();
        reads.push({ id, done });
        return done.promise;
      },
      write: async (_id, rating) => rating,
    });
    ratings.want(["a", "b", "c", "d", "e", "f"]);
    expect(reads).toHaveLength(4);
    reads[0].done.resolve(2);
    await flush();
    expect(reads).toHaveLength(5);
    expect(ratings.rating("a")).toBe(2);
  });

  it("re-reads after invalidation and ignores a read from before it", async () => {
    const reads: ReturnType<typeof deferred<number>>[] = [];
    const ratings = new PhotoCullRatings({
      read: () => {
        const done = deferred<number>();
        reads.push(done);
        return done.promise;
      },
      write: async (_id, rating) => rating,
    });
    ratings.want(["a"]);
    ratings.invalidate();
    reads[0].resolve(10);
    await flush();
    expect(ratings.rating("a")).toBeUndefined();
    ratings.want(["a"]);
    reads[1].resolve(4);
    await flush();
    expect(ratings.rating("a")).toBe(4);
  });

  it("keeps showing a known rating after invalidation until its re-read answers", async () => {
    const reads: ReturnType<typeof deferred<number>>[] = [];
    const ratings = new PhotoCullRatings({
      read: () => {
        const done = deferred<number>();
        reads.push(done);
        return done.promise;
      },
      write: async (_id, rating) => rating,
    });
    ratings.want(["a"]);
    reads[0].resolve(6);
    await flush();
    ratings.invalidate();
    expect(ratings.rating("a")).toBe(6);
    ratings.want(["a"]);
    ratings.want(["a"]);
    expect(reads).toHaveLength(2);
    reads[1].resolve(2);
    await flush();
    expect(ratings.rating("a")).toBe(2);
    ratings.want(["a"]);
    expect(reads).toHaveLength(2);
  });

  it("ignores every result after dispose", async () => {
    const read = deferred<number>();
    const ratings = new PhotoCullRatings({ read: () => read.promise, write: async (_i, r) => r });
    ratings.want(["a"]);
    ratings.dispose();
    read.resolve(8);
    await flush();
    expect(ratings.rating("a")).toBeUndefined();
  });
});

describe("rating echoes", () => {
  const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

  it("claims one echo per write, before or after the write answers", async () => {
    let now = 0;
    const echoes = new RatingEchoes(() => now);
    let answer!: (value: number) => void;
    const first = echoes.track(new Promise<number>((resolve) => (answer = resolve)));
    // The echo can arrive before the reply.
    expect(echoes.claim()).toBe(true);
    expect(echoes.claim()).toBe(false);
    answer(6);
    await first;
    echoes.track(Promise.resolve(4));
    await flush();
    now += RATING_ECHO_WINDOW_MS - 1;
    expect(echoes.claim()).toBe(true);
    expect(echoes.claim()).toBe(false);
  });

  it("gives back a refused write's credit and lets a settled one expire", async () => {
    let now = 0;
    const echoes = new RatingEchoes(() => now);
    await echoes.track(Promise.reject(new Error("refused"))).catch(() => {});
    await flush();
    expect(echoes.claim()).toBe(false);
    echoes.track(Promise.resolve(2));
    await flush();
    now += RATING_ECHO_WINDOW_MS + 1;
    expect(echoes.claim()).toBe(false);
  });
});

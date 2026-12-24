import { afterEach, describe, expect, it, vi } from "vitest";
import { clearCullMarks, readCullMarks, setCullMark } from "./cullMarks";
import { clearPhotoCullDevice, notePhotoCullIdentity } from "./photoCullStore";

const SCOPE = {
  server: "https://home.example/",
  profileID: "p1",
  libraryID: "l1",
  revealed: false,
};
const REVEALED = { ...SCOPE, revealed: true };

afterEach(() => {
  vi.restoreAllMocks();
  clearCullMarks();
});

describe("cullMarks", () => {
  it("keeps a rating and a flag together, and drops an item with neither", () => {
    setCullMark(SCOPE, "m1", { rating: 3 });
    expect(setCullMark(SCOPE, "m1", { flag: "pick" })).toEqual({ m1: { rating: 3, flag: "pick" } });
    expect(readCullMarks(SCOPE)).toEqual({ m1: { rating: 3, flag: "pick" } });
    setCullMark(SCOPE, "m1", { rating: 0 });
    setCullMark(SCOPE, "m1", { flag: "unflagged" });
    expect(readCullMarks(SCOPE)).toEqual({});
    expect(sessionStorage.length).toBe(0);
  });

  it("never writes a Revealed session's marks, and drops them with the identity", () => {
    notePhotoCullIdentity({ profileID: "p1", revealed: true });
    setCullMark(REVEALED, "m1", { rating: 5 });
    expect(sessionStorage.length).toBe(0);
    expect(readCullMarks(SCOPE)).toEqual({});
    expect(readCullMarks(REVEALED)).toEqual({ m1: { rating: 5, flag: "unflagged" } });
    notePhotoCullIdentity({ profileID: "p1", revealed: false });
    expect(readCullMarks(REVEALED)).toEqual({});
  });

  it("holds marks in memory when storage refuses them", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("full");
    });
    setCullMark(SCOPE, "m1", { rating: 2 });
    expect(readCullMarks(SCOPE)).toEqual({ m1: { rating: 2, flag: "unflagged" } });
  });

  it("forgets every mark when this device is removed", () => {
    setCullMark(SCOPE, "m1", { rating: 2 });
    clearPhotoCullDevice();
    expect(readCullMarks(SCOPE)).toEqual({});
  });
});

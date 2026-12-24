import { afterEach, describe, expect, it } from "vitest";
import { clearCullMarks, readCullMarks, setCullMark } from "./cullMarks";
import { clearPhotoCullDevice, notePhotoCullIdentity } from "./photoCullStore";

const SCOPE = {
  server: "https://home.example/",
  profileID: "p1",
  libraryID: "l1",
  revealed: false,
};

function unloadWarns(): boolean {
  const event = new Event("beforeunload", { cancelable: true });
  window.dispatchEvent(event);
  return event.defaultPrevented;
}

afterEach(clearCullMarks);

describe("cullMarks", () => {
  it("keeps a rating and a flag together, and drops an item with neither", () => {
    setCullMark(SCOPE, "m1", { rating: 3 });
    setCullMark(SCOPE, "m1", { flag: "pick" });
    expect(readCullMarks(SCOPE)).toEqual({ m1: { rating: 3, flag: "pick" } });
    setCullMark(SCOPE, "m1", { rating: 0 });
    setCullMark(SCOPE, "m1", { flag: "unflagged" });
    expect(readCullMarks(SCOPE)).toEqual({});
  });

  it("never writes a mark to browser storage", () => {
    sessionStorage.clear();
    localStorage.clear();
    setCullMark(SCOPE, "m1", { rating: 5 });
    expect(sessionStorage.length + localStorage.length).toBe(0);
  });

  it("warns before a reload only while marks exist", () => {
    expect(unloadWarns()).toBe(false);
    setCullMark(SCOPE, "m1", { rating: 2 });
    expect(unloadWarns()).toBe(true);
    setCullMark(SCOPE, "m1", { rating: 0 });
    expect(unloadWarns()).toBe(false);
  });

  it.each([
    ["a relock", { profileID: "p1", revealed: false }],
    ["another Profile", { profileID: "p2", revealed: true }],
    ["the end of the session", null],
  ])("drops every mark on %s", (_, identity) => {
    notePhotoCullIdentity({ profileID: "p1", revealed: true });
    const revealed = { ...SCOPE, revealed: true };
    setCullMark(revealed, "m1", { rating: 2 });
    setCullMark(SCOPE, "m2", { rating: 2 });
    notePhotoCullIdentity(identity);
    expect(readCullMarks(revealed)).toEqual({});
    expect(readCullMarks(SCOPE)).toEqual({});
    expect(unloadWarns()).toBe(false);
  });

  it("drops every mark, and the warning, when this device is removed", () => {
    setCullMark(SCOPE, "m1", { rating: 2 });
    clearPhotoCullDevice();
    expect(readCullMarks(SCOPE)).toEqual({});
    expect(unloadWarns()).toBe(false);
  });
});

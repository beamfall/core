import { describe, expect, it } from "vitest";
import { isEditableTarget, stepGroupIndex, unmatchedListAction } from "./keyboard";

describe("unmatched keyboard helpers", () => {
  it("maps navigation, toggle and match keys and ignores modifiers", () => {
    const plain = { ctrlKey: false, metaKey: false, altKey: false, shiftKey: false };
    expect(unmatchedListAction("j", plain)).toBe("next");
    expect(unmatchedListAction("ArrowDown", plain)).toBe("next");
    expect(unmatchedListAction("k", plain)).toBe("prev");
    expect(unmatchedListAction("ArrowUp", plain)).toBe("prev");
    expect(unmatchedListAction("x", plain)).toBe("toggle");
    expect(unmatchedListAction("X", plain)).toBe("toggle");
    expect(unmatchedListAction("Enter", plain)).toBe("match");
    expect(unmatchedListAction("a", plain)).toBeNull();
    expect(unmatchedListAction("j", { ...plain, ctrlKey: true })).toBeNull();
    expect(unmatchedListAction("Enter", { ...plain, metaKey: true })).toBeNull();
    expect(unmatchedListAction("j", { ...plain, altKey: true })).toBeNull();
  });

  it("leaves Shift chords to the browser (Shift+Enter, Shift+J, Shift+Arrow)", () => {
    const shift = { ctrlKey: false, metaKey: false, altKey: false, shiftKey: true };
    expect(unmatchedListAction("Enter", shift)).toBeNull();
    expect(unmatchedListAction("J", shift)).toBeNull();
    expect(unmatchedListAction("X", shift)).toBeNull();
    expect(unmatchedListAction("ArrowDown", shift)).toBeNull();
  });

  it("clamps group index within list bounds", () => {
    expect(stepGroupIndex(0, "prev", 3)).toBe(0);
    expect(stepGroupIndex(0, "next", 3)).toBe(1);
    expect(stepGroupIndex(2, "next", 3)).toBe(2);
    expect(stepGroupIndex(2, "prev", 3)).toBe(1);
    expect(stepGroupIndex(0, "next", 0)).toBe(-1);
  });

  it("recognizes editable targets", () => {
    const input = document.createElement("input");
    const textarea = document.createElement("textarea");
    const select = document.createElement("select");
    const button = document.createElement("button");
    expect(isEditableTarget(input)).toBe(true);
    expect(isEditableTarget(textarea)).toBe(true);
    expect(isEditableTarget(select)).toBe(true);
    expect(isEditableTarget(button)).toBe(false);
    expect(isEditableTarget(null)).toBe(false);
  });
});

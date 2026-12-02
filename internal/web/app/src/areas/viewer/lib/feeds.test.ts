import { describe, expect, it } from "vitest";
import { errorClassKey } from "./feeds";

describe("errorClassKey", () => {
  it("names a known class and falls back for an unknown or empty one", () => {
    expect(errorClassKey("dns")).toBe("feedsErrorDNS");
    expect(errorClassKey("novel")).toBe("feedsErrorUnknown");
    expect(errorClassKey(null)).toBe("feedsErrorUnknown");
  });

  it("does not take an Object.prototype name for a label key", () => {
    expect(errorClassKey("constructor")).toBe("feedsErrorUnknown");
    expect(errorClassKey("toString")).toBe("feedsErrorUnknown");
  });
});

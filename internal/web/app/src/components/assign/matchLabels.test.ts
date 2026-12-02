import { describe, expect, it } from "vitest";
import { reasonLabel } from "./matchLabels";

const t = ((key: string) => `<${key}>`) as Parameters<typeof reasonLabel>[0];

describe("reasonLabel", () => {
  it("renders a known word and passes an unknown one through", () => {
    expect(reasonLabel(t, "ambiguous")).toBe("<unmatchedReasonAmbiguous>");
    expect(reasonLabel(t, "brand-new")).toBe("brand-new");
    expect(reasonLabel(t, undefined)).toBe("");
  });

  it("passes an Object.prototype name through as text, not as a string key", () => {
    expect(reasonLabel(t, "constructor")).toBe("constructor");
    expect(reasonLabel(t, "hasOwnProperty")).toBe("hasOwnProperty");
  });
});

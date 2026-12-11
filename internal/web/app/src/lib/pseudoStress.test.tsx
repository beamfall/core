// GCR-011-C-WEB: the pseudo-stress build mode. `vite build --mode pseudo-stress`
// (script/web-text-expansion-gate.sh) renders keyed-catalog and manifest
// DisplayString values at the STRESS ratio; every other mode renders them as is.
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { displayString } from "@/lib/display";
import { I18nProvider, useT } from "@/lib/i18n";
import { STRINGS } from "@/strings";
import { expandText, STRESS } from "@/test/pseudo";

function wrapper({ children }: { children: ReactNode }) {
  return <I18nProvider initialLocale="en">{children}</I18nProvider>;
}

function translate(...args: Parameters<ReturnType<typeof useT>>): string {
  const { result } = renderHook(() => useT(), { wrapper });
  return result.current(...args);
}

afterEach(() => {
  vi.unstubAllEnvs();
});

describe("pseudo-stress build mode", () => {
  it("is inactive outside the pseudo-stress mode", () => {
    expect(import.meta.env.MODE).not.toBe("pseudo-stress");
    expect(translate("appTitle")).toBe(STRINGS.en.appTitle);
    expect(displayString({ en: "Film & TV", de: "Film und TV" }, "de")).toBe("Film und TV");
    expect(displayString("Music")).toBe("Music");
  });

  it("expands keyed-catalog strings after interpolation and ICU formatting", () => {
    vi.stubEnv("MODE", "pseudo-stress");
    expect(translate("appTitle")).toBe(expandText(STRINGS.en.appTitle, STRESS));
    const key = (Object.keys(STRINGS.en) as (keyof typeof STRINGS.en)[]).find((k) =>
      /\{\w+, plural,/.test(STRINGS.en[k]),
    );
    expect(key, "an ICU plural key in the catalog").toBeDefined();
    const plain = (() => {
      vi.stubEnv("MODE", "test");
      return translate(key as keyof typeof STRINGS.en, { count: 3 });
    })();
    vi.stubEnv("MODE", "pseudo-stress");
    const stressed = translate(key as keyof typeof STRINGS.en, { count: 3 });
    // The ICU template is formatted first, so its syntax never reaches the output.
    expect(stressed).toBe(expandText(plain, STRESS));
    expect(stressed).not.toMatch(/plural|\{|\}/);
    expect(stressed.startsWith("⟦") && stressed.endsWith("⟧")).toBe(true);
    expect(stressed.length).toBeGreaterThanOrEqual(Math.ceil(plain.length * STRESS));
  });

  it("expands manifest DisplayString values after locale resolution", () => {
    vi.stubEnv("MODE", "pseudo-stress");
    expect(displayString({ en: "Film & TV", de: "Film und TV" }, "de-AT")).toBe(
      expandText("Film und TV", STRESS),
    );
    expect(displayString("Music")).toBe(expandText("Music", STRESS));
    expect(displayString(null)).toBe("");
  });
});

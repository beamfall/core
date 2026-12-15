// CORE-2106: the web client is ready for right-to-left and non-Latin locales. The document
// carries the rendered catalog's lang and dir, the right-to-left pseudo-locale (`vite build
// --mode pseudo-rtl`) mirrors the shell, shared layout primitives use logical (inline
// start/end) properties so they mirror with it, and titles and metadata isolate their own
// direction so an Arabic or Hebrew title reads correctly inside an English row.
import { readFileSync } from "node:fs";
import { render, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { localeDirection, PSEUDO_RTL_LOCALE } from "@/l10n/locales";
import { I18nProvider, useDirection, useT } from "@/lib/i18n";
import { STRINGS } from "@/strings";

afterEach(() => {
  vi.unstubAllEnvs();
  document.documentElement.removeAttribute("dir");
  document.documentElement.lang = "en";
});

function wrapper({ children }: { children: ReactNode }) {
  return <I18nProvider initialLocale="fr">{children}</I18nProvider>;
}

describe("locale direction", () => {
  it("reads declared locales and derives undeclared ones from their script", () => {
    expect(localeDirection("en")).toBe("ltr");
    expect(localeDirection("fr")).toBe("ltr");
    for (const tag of ["ar", "ar-EG", "he", "he-IL", "fa", "ur", "yi"]) {
      expect(localeDirection(tag), tag).toBe("rtl");
    }
    for (const tag of ["ja", "zh-Hant", "ko", "ru", "pl", "hi"]) {
      expect(localeDirection(tag), tag).toBe("ltr");
    }
    expect(localeDirection(PSEUDO_RTL_LOCALE)).toBe("rtl");
    expect(localeDirection("not a tag")).toBe("ltr");
  });
});

describe("document lang and dir", () => {
  it("follow the rendered catalog", () => {
    render(<I18nProvider initialLocale="fr">x</I18nProvider>);
    expect(document.documentElement.lang).toBe("fr");
    expect(document.documentElement.dir).toBe("ltr");
  });

  it("turn right-to-left under the pseudo-rtl build mode and wrap keyed copy in an override", () => {
    vi.stubEnv("MODE", "pseudo-rtl");
    const { result } = renderHook(() => ({ t: useT(), direction: useDirection() }), { wrapper });
    expect(document.documentElement.lang).toBe(PSEUDO_RTL_LOCALE);
    expect(document.documentElement.dir).toBe("rtl");
    expect(result.current.direction).toBe("rtl");
    expect(result.current.t("appTitle")).toBe(`‮${STRINGS.fr.appTitle}‬`);
  });
});

// Physical left/right in a shared primitive does not mirror under dir="rtl". The reviewed
// exceptions are centring (left 50% plus a translate) and the media transport, which keeps
// timeline order in every locale.
const PHYSICAL_TW =
  /(?:^|[\s"'`:])-?(?:ml|mr|pl|pr|left|right|scroll-ml|scroll-mr|border-l|border-r|rounded-l|rounded-r|rounded-tl|rounded-tr|rounded-bl|rounded-br)-[\w[\].%/-]+|(?:^|[\s"'`:])(?:text-left|text-right|border-l|border-r)(?=[\s"'`]|$)/g;
const PHYSICAL_CSS =
  /^\s*(?:left|right|(?:margin|padding|border)-(?:left|right)(?:-\w+)?|text-align:\s*(?:left|right))\s*:?/;
const PRIMITIVE_TSX = [
  "src/components/ui/alert-dialog.tsx",
  "src/components/ui/dialog.tsx",
  "src/components/ui/select.tsx",
  "src/components/ui/table.tsx",
  "src/components/ui/tabs.tsx",
  "src/components/ui/tooltip.tsx",
  "src/components/beamfall/workbench/index.tsx",
  "src/components/chrome/AppShell.tsx",
  "src/components/chrome/LaunchLensOverlay.tsx",
  "src/components/chrome/LibrarySidebar.tsx",
  "src/components/chrome/SectionMenu.tsx",
];
const ALLOWED_TW = new Set(["left-[50%]"]);
const CSS_EXEMPT_SELECTOR =
  /\.bf-(?:time|primary-controls|gesture-feedback|launch-popup|scrub|transport|player)/;

function physicalTailwind(text: string): string[] {
  return [...text.matchAll(PHYSICAL_TW)]
    .map((m) => m[0].replace(/^[\s"'`:]/, ""))
    .filter((cls) => !ALLOWED_TW.has(cls));
}

function physicalCss(text: string): string[] {
  const hits: string[] = [];
  let selector = "";
  for (const line of text.replace(/\/\*[\s\S]*?\*\//g, "").split("\n")) {
    if (/\{\s*$/.test(line)) selector = line;
    if (PHYSICAL_CSS.test(line) && !CSS_EXEMPT_SELECTOR.test(selector)) {
      hits.push(`${selector.trim()} ${line.trim()}`);
    }
  }
  return hits;
}

describe("shared layout primitives", () => {
  it("detects physical properties", () => {
    expect(physicalTailwind('className="absolute right-3 pl-2 text-left"')).toEqual([
      "right-3",
      "pl-2",
      "text-left",
    ]);
    expect(physicalTailwind('className="absolute end-3 ps-2 text-start left-[50%]"')).toEqual([]);
    expect(physicalCss(".a {\n  margin-left: 4px;\n  text-align: right;\n}")).toHaveLength(2);
    expect(physicalCss(".a {\n  inset-inline-start: 0;\n  text-align: start;\n}")).toEqual([]);
    expect(physicalCss(".bf-time.is-start {\n  text-align: right;\n}")).toEqual([]);
  });

  it("use logical inline-start and inline-end, so they mirror under rtl", () => {
    const hits = PRIMITIVE_TSX.flatMap((path) =>
      physicalTailwind(readFileSync(path, "utf8")).map((hit) => `${path} :: ${hit}`),
    );
    for (const path of [
      "src/components/chrome/chrome.css",
      "src/components/chrome/skip-link.css",
    ]) {
      hits.push(...physicalCss(readFileSync(path, "utf8")).map((hit) => `${path} :: ${hit}`));
    }
    expect(hits).toEqual([]);
  });
});

describe("titles and metadata", () => {
  it("isolate their own direction", () => {
    const sources: [string, RegExp][] = [
      ["src/areas/viewer/components/MediaItemCard.tsx", /className="bf-card-title" dir="auto"/],
      ["src/areas/viewer/components/MediaItemCard.tsx", /className="bf-card-sub" dir="auto"/],
      ["src/areas/viewer/components/Hero.tsx", /className="bf-hero-title" dir="auto"/],
      ["src/areas/viewer/components/Hero.tsx", /key=\{fact\} dir="auto"/],
      ["src/areas/viewer/pages/MediaDetailPage.tsx", /<DetailHeroLayout\b/],
      ["src/components/layout/DetailHeroLayout.tsx", /className="bf-page-title[^"]*" dir="auto"/],
      ["src/areas/viewer/player/PlayerTransport.tsx", /<h2 dir="auto">/],
      ["src/areas/viewer/player/PlayerTransport.tsx", /className="bf-scrub-row" dir="ltr"/],
    ];
    for (const [path, pattern] of sources) {
      expect(readFileSync(path, "utf8"), `${path} ${pattern}`).toMatch(pattern);
    }
  });
});

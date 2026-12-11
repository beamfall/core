// Shared locale declaration (CORE-2104). `locales.json` is a byte-identical copy of the producer
// file `contracts/locales/locales.json` at the repository root; `locales.test.ts` enforces the copy,
// catalog parity and the absence of hand-maintained locale lists. Add a language by declaring it
// there, copying the file here and adding its catalog to `src/strings/catalog.ts`.
import declaration from "./locales.json";

/** `shipped`: offered to users and complete. `in-progress`: built and key-parity checked, never
 *  offered; missing keys resolve per key to the source locale. */
export type LocaleStatus = "shipped" | "in-progress";

export interface LocaleEntry {
  tag: string;
  englishName: string;
  nativeName: string;
  direction: "ltr" | "rtl";
  status: LocaleStatus;
}

export interface LocaleDeclaration {
  schemaVersion: string;
  sourceLocale: string;
  locales: readonly LocaleEntry[];
}

export const LOCALE_DECLARATION = declaration as LocaleDeclaration;
export const SOURCE_LOCALE = LOCALE_DECLARATION.sourceLocale;

/** Every declared locale, in declaration order: these are built. */
export const DECLARED_LOCALE_TAGS: readonly string[] = LOCALE_DECLARATION.locales.map(
  (entry) => entry.tag,
);

/** The locales users may be given: shipped ones only. */
export const OFFERED_LOCALE_TAGS: readonly string[] = LOCALE_DECLARATION.locales
  .filter((entry) => entry.status === "shipped")
  .map((entry) => entry.tag);

/** Writing direction of a BCP-47 tag (CORE-2106). */
export type TextDirection = "ltr" | "rtl";

/** The right-to-left pseudo-locale (Android's `en-XB` convention): English copy, mirrored layout. */
export const PSEUDO_RTL_LOCALE = "en-XB";

// Primary subtags and scripts written right to left, for engines without Intl.Locale text info.
const RTL_LANGUAGES = new Set([
  "ar",
  "arc",
  "ckb",
  "dv",
  "fa",
  "he",
  "ks",
  "ps",
  "sd",
  "ug",
  "ur",
  "yi",
]);
const RTL_SCRIPTS = new Set(["arab", "adlm", "hebr", "nkoo", "rohg", "syrc", "thaa"]);

/** The declared direction wins; an undeclared tag asks Intl, then the script and language. */
export function localeDirection(tag: string): TextDirection {
  if (tag.toLowerCase() === PSEUDO_RTL_LOCALE.toLowerCase()) return "rtl";
  const declared = LOCALE_DECLARATION.locales.find(
    (entry) => entry.tag.toLowerCase() === tag.toLowerCase(),
  );
  if (declared) return declared.direction;
  try {
    const locale = new Intl.Locale(tag) as Intl.Locale & {
      getTextInfo?: () => { direction?: string };
      textInfo?: { direction?: string };
    };
    const info = locale.getTextInfo?.() ?? locale.textInfo;
    if (info?.direction === "rtl" || info?.direction === "ltr") return info.direction;
    const script = locale.maximize().script?.toLowerCase();
    if (script) return RTL_SCRIPTS.has(script) ? "rtl" : "ltr";
    return RTL_LANGUAGES.has(locale.language) ? "rtl" : "ltr";
  } catch {
    return "ltr";
  }
}

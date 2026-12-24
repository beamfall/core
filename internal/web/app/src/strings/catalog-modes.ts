// Guest link, party, radio and photo culling string shards, grouped so catalog.ts stays within the registry
// source size limit (strings.sources.test.ts). Spread once per locale in catalog.ts.
import { guestLinkStrings } from "./guest-links";
import { guestPageStrings } from "./guest-page";
import { partyStrings } from "./party";
import { photoCullStrings } from "./photo-cull";
import { photoCullCompareStrings } from "./photo-cull-compare";
import { radioStrings } from "./radio";

export const modeStrings = {
  en: {
    ...guestLinkStrings.en,
    ...guestPageStrings.en,
    ...partyStrings.en,
    ...radioStrings.en,
    ...photoCullStrings.en,
    ...photoCullCompareStrings.en,
  },
  fr: {
    ...guestLinkStrings.fr,
    ...guestPageStrings.fr,
    ...partyStrings.fr,
    ...radioStrings.fr,
    ...photoCullStrings.fr,
    ...photoCullCompareStrings.fr,
  },
  de: {
    ...guestLinkStrings.de,
    ...guestPageStrings.de,
    ...partyStrings.de,
    ...radioStrings.de,
    ...photoCullStrings.de,
    ...photoCullCompareStrings.de,
  },
  es: {
    ...guestLinkStrings.es,
    ...guestPageStrings.es,
    ...partyStrings.es,
    ...radioStrings.es,
    ...photoCullStrings.es,
    ...photoCullCompareStrings.es,
  },
  pt: {
    ...guestLinkStrings.pt,
    ...guestPageStrings.pt,
    ...partyStrings.pt,
    ...radioStrings.pt,
    ...photoCullStrings.pt,
    ...photoCullCompareStrings.pt,
  },
} as const;

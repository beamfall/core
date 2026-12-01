import { assignAudiobookStrings } from "./assign-audiobook";
import { assignPartsStrings } from "./assign-parts";
import { itemActionStrings } from "./item-actions";
import { itemMetadataStrings } from "./item-metadata";

// Strings for editing one item (actions, details, audiobook series and credits, Parts), bundled
// so catalog.ts registers them with one spread per locale. Add new item-editing string modules
// here rather than to catalog.ts.
export const itemEditingStrings = {
  en: {
    ...itemActionStrings.en,
    ...itemMetadataStrings.en,
    ...assignAudiobookStrings.en,
    ...assignPartsStrings.en,
  },
  fr: {
    ...itemActionStrings.fr,
    ...itemMetadataStrings.fr,
    ...assignAudiobookStrings.fr,
    ...assignPartsStrings.fr,
  },
  de: {
    ...itemActionStrings.de,
    ...itemMetadataStrings.de,
    ...assignAudiobookStrings.de,
    ...assignPartsStrings.de,
  },
  es: {
    ...itemActionStrings.es,
    ...itemMetadataStrings.es,
    ...assignAudiobookStrings.es,
    ...assignPartsStrings.es,
  },
  pt: {
    ...itemActionStrings.pt,
    ...itemMetadataStrings.pt,
    ...assignAudiobookStrings.pt,
    ...assignPartsStrings.pt,
  },
} as const;

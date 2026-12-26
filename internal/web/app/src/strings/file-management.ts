import { fileInspectorStrings } from "./file-inspector";
import { filePlanStrings } from "./file-plan";
import { fileTemplateStrings } from "./file-template";
import { fileWorkbenchStrings } from "./file-workbench";

// Every string of the library file manager, one file per surface.
export const fileManagementStrings = {
  en: {
    ...filePlanStrings.en,
    ...fileInspectorStrings.en,
    ...fileTemplateStrings.en,
    ...fileWorkbenchStrings.en,
  },
  fr: {
    ...filePlanStrings.fr,
    ...fileInspectorStrings.fr,
    ...fileTemplateStrings.fr,
    ...fileWorkbenchStrings.fr,
  },
  de: {
    ...filePlanStrings.de,
    ...fileInspectorStrings.de,
    ...fileTemplateStrings.de,
    ...fileWorkbenchStrings.de,
  },
  es: {
    ...filePlanStrings.es,
    ...fileInspectorStrings.es,
    ...fileTemplateStrings.es,
    ...fileWorkbenchStrings.es,
  },
  pt: {
    ...filePlanStrings.pt,
    ...fileInspectorStrings.pt,
    ...fileTemplateStrings.pt,
    ...fileWorkbenchStrings.pt,
  },
} as const;

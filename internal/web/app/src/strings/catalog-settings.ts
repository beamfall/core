// Settings help and admin area string shards, grouped so catalog.ts stays within the registry
// source size limit (strings.sources.test.ts). Spread once per locale in catalog.ts.
import { areaSplitSettingsStrings } from "./area-split-settings";
import { restrictionsSetupStrings } from "./restrictions-setup";
import { settingsHelpStrings } from "./settings-help";
import { settingsHelp2Strings } from "./settings-help-2";
import { settingsHelpAccessStrings } from "./settings-help-access";
import { settingsHelpAccess2Strings } from "./settings-help-access-2";
import { settingsHelpAccess3Strings } from "./settings-help-access-3";
import { settingsHelpManageStrings } from "./settings-help-manage";
import { settingsHelpManage2Strings } from "./settings-help-manage-2";

export const settingsStrings = {
  en: {
    ...settingsHelpStrings.en,
    ...settingsHelp2Strings.en,
    ...settingsHelpAccessStrings.en,
    ...settingsHelpAccess2Strings.en,
    ...settingsHelpAccess3Strings.en,
    ...settingsHelpManageStrings.en,
    ...settingsHelpManage2Strings.en,
    ...restrictionsSetupStrings.en,
    ...areaSplitSettingsStrings.en,
  },
  fr: {
    ...settingsHelpStrings.fr,
    ...settingsHelp2Strings.fr,
    ...settingsHelpAccessStrings.fr,
    ...settingsHelpAccess2Strings.fr,
    ...settingsHelpAccess3Strings.fr,
    ...settingsHelpManageStrings.fr,
    ...settingsHelpManage2Strings.fr,
    ...restrictionsSetupStrings.fr,
    ...areaSplitSettingsStrings.fr,
  },
  de: {
    ...settingsHelpStrings.de,
    ...settingsHelp2Strings.de,
    ...settingsHelpAccessStrings.de,
    ...settingsHelpAccess2Strings.de,
    ...settingsHelpAccess3Strings.de,
    ...settingsHelpManageStrings.de,
    ...settingsHelpManage2Strings.de,
    ...restrictionsSetupStrings.de,
    ...areaSplitSettingsStrings.de,
  },
  es: {
    ...settingsHelpStrings.es,
    ...settingsHelp2Strings.es,
    ...settingsHelpAccessStrings.es,
    ...settingsHelpAccess2Strings.es,
    ...settingsHelpAccess3Strings.es,
    ...settingsHelpManageStrings.es,
    ...settingsHelpManage2Strings.es,
    ...restrictionsSetupStrings.es,
    ...areaSplitSettingsStrings.es,
  },
  pt: {
    ...settingsHelpStrings.pt,
    ...settingsHelp2Strings.pt,
    ...settingsHelpAccessStrings.pt,
    ...settingsHelpAccess2Strings.pt,
    ...settingsHelpAccess3Strings.pt,
    ...settingsHelpManageStrings.pt,
    ...settingsHelpManage2Strings.pt,
    ...restrictionsSetupStrings.pt,
    ...areaSplitSettingsStrings.pt,
  },
} as const;

import { clientTimeZone, graphql } from "@/lib/api";
import type {
  HomeFocusMode,
  HomeFocusSettings,
  HomeFocusState,
  HomeFocusWindow,
  HomeMediaView,
} from "./types";

const MODE_FIELDS = "id name destination";
export const HOME_FOCUS_STATE_FIELDS = `activeMode { ${MODE_FIELDS} } nextChangeAt manual mediaView modes { ${MODE_FIELDS} }`;

export async function setHomeMediaView(view: HomeMediaView): Promise<HomeFocusState> {
  const result = await graphql<{ setHomeMediaView: HomeFocusState }>(
    `mutation SetHomeMediaView($view: String!, $timeZone: String) {
      setHomeMediaView(view: $view, timeZone: $timeZone) { ${HOME_FOCUS_STATE_FIELDS} }
    }`,
    { view, timeZone: clientTimeZone() },
  );
  return result.setHomeMediaView;
}
const SETTINGS_FIELDS = `modes { ${MODE_FIELDS} sectionOrder hiddenSectionIDs }
  windows { modeID days start end } sections { id title } listeningOrder watchingOrder`;

export async function fetchHomeFocus(signal?: AbortSignal): Promise<HomeFocusSettings> {
  const result = await graphql<{ homeFocus: HomeFocusSettings }>(
    `query HomeFocus { homeFocus { ${SETTINGS_FIELDS} } }`,
    {},
    signal,
  );
  return result.homeFocus;
}

export async function saveHomeFocus(
  modes: HomeFocusMode[],
  windows: HomeFocusWindow[],
  signal?: AbortSignal,
): Promise<HomeFocusSettings> {
  const result = await graphql<{ saveHomeFocus: HomeFocusSettings }>(
    `mutation SaveHomeFocus($modes: [HomeFocusModeInput!]!, $windows: [HomeFocusWindowInput!]!) {
      saveHomeFocus(modes: $modes, windows: $windows) { ${SETTINGS_FIELDS} }
    }`,
    { modes, windows },
    signal,
  );
  return result.saveHomeFocus;
}

export async function switchHomeFocus(modeID: string): Promise<HomeFocusState | null> {
  const result = await graphql<{ switchHomeFocus: HomeFocusState | null }>(
    `mutation SwitchHomeFocus($modeID: String!, $timeZone: String) {
      switchHomeFocus(modeID: $modeID, timeZone: $timeZone) {
        ${HOME_FOCUS_STATE_FIELDS}
      }
    }`,
    { modeID, timeZone: clientTimeZone() },
  );
  return result.switchHomeFocus;
}

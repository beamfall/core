import { Blend, Repeat, Sparkles, Timer } from "lucide-react";
import { NativeSelect } from "@/components/ui/select";
import { useT } from "@/lib/i18n";
import { ListeningModeSelect } from "./VisualControls";
import { VisualLibrary, VisualScope } from "./VisualLibrary";
import {
  canVisualize,
  modeFor,
  setVisualChoice,
  useFestiveSeason,
  useVisualChoice,
} from "./visualizer/visualChoice";
import {
  ROTATE_EVERY,
  type RotateEvery,
  SWITCH_LENGTHS,
  SWITCH_STYLES,
  type SwitchStyle,
  setVisualPrefs,
  useVisualPrefs,
} from "./visualizer/visualPrefs";
import { useVisualValues } from "./visualizer/visualProfile";
import { offeredVisuals } from "./visualizer/visuals";

const SWITCH_LABELS = {
  lumaKey: "visualSwitchLumaKey",
  photoKey: "visualSwitchPhotoKey",
  melt: "visualSwitchMelt",
  lightLeak: "visualSwitchLightLeak",
  beatIris: "visualSwitchBeatIris",
} as const satisfies Record<SwitchStyle, string>;

export function VisualSettings() {
  const t = useT();
  const choice = useVisualChoice();
  const prefs = useVisualPrefs();
  // The offered list changes with the season.
  useFestiveSeason();
  useVisualValues();
  // Without WebGL2 the visualizer slot stays empty, so there is nothing to choose.
  if (!canVisualize()) return null;
  return (
    <>
      <VisualScope />
      <label className="bf-settings-row">
        <span aria-hidden="true" className="bf-settings-tile">
          <Sparkles />
        </span>
        <span className="bf-settings-label">{t("listeningMode")}</span>
        <ListeningModeSelect className="bf-settings-select" />
      </label>
      {modeFor(choice) === "visualizer" && (
        <label className="bf-settings-row">
          <span aria-hidden="true" className="bf-settings-tile">
            <Sparkles />
          </span>
          <span className="bf-settings-label">{t("visualChoice")}</span>
          <NativeSelect
            aria-label={t("visualChoice")}
            className="bf-settings-select"
            value={choice}
            onValueChange={setVisualChoice}
          >
            <option value="rotate">{t("visualChoiceRotate")}</option>
            <option value="album">{t("visualChoiceAlbum")}</option>

            {offeredVisuals(undefined, choice).map((visual) => (
              <option key={visual.id} value={visual.id}>
                {visual.name}
              </option>
            ))}
          </NativeSelect>
        </label>
      )}
      {modeFor(choice) === "visualizer" && <VisualLibrary choice={choice} />}
      {choice === "rotate" && (
        <label className="bf-settings-row">
          <span aria-hidden="true" className="bf-settings-tile">
            <Repeat />
          </span>
          <span className="bf-settings-label">{t("visualRotate")}</span>
          <NativeSelect
            aria-label={t("visualRotate")}
            className="bf-settings-select"
            value={prefs.rotate}
            onValueChange={(value) => setVisualPrefs({ rotate: value as RotateEvery })}
          >
            {ROTATE_EVERY.map((every) => (
              <option key={every} value={every}>
                {every === "auto"
                  ? t("visualRotateAuto")
                  : every === "track"
                    ? t("visualRotateTrack")
                    : t("visualRotateMinutes", { count: Number(every) })}
              </option>
            ))}
          </NativeSelect>
        </label>
      )}
      {modeFor(choice) === "visualizer" && (
        <>
          <label className="bf-settings-row">
            <span aria-hidden="true" className="bf-settings-tile">
              <Blend />
            </span>
            <span className="bf-settings-label">{t("visualSwitch")}</span>
            <NativeSelect
              aria-label={t("visualSwitch")}
              className="bf-settings-select"
              value={prefs.style}
              onValueChange={(value) => setVisualPrefs({ style: value as SwitchStyle })}
            >
              {SWITCH_STYLES.map((style) => (
                <option key={style} value={style}>
                  {t(SWITCH_LABELS[style])}
                </option>
              ))}
            </NativeSelect>
          </label>
          <label className="bf-settings-row">
            <span aria-hidden="true" className="bf-settings-tile">
              <Timer />
            </span>
            <span className="bf-settings-label">{t("visualSwitchLength")}</span>
            <NativeSelect
              aria-label={t("visualSwitchLength")}
              className="bf-settings-select"
              value={String(prefs.seconds)}
              onValueChange={(value) => setVisualPrefs({ seconds: Number(value) })}
            >
              {SWITCH_LENGTHS.map((seconds) => (
                <option key={seconds} value={String(seconds)}>
                  {t("secondsShort", { seconds })}
                </option>
              ))}
            </NativeSelect>
          </label>
        </>
      )}
    </>
  );
}

import { Blend, Repeat, Sparkles, Timer } from "lucide-react";
import { NativeSelect } from "@/components/ui/select";
import { useT } from "@/lib/i18n";
import { canVisualize, setVisualChoice, useVisualChoice } from "./visualizer/visualChoice";
import {
  ROTATE_EVERY,
  type RotateEvery,
  SWITCH_LENGTHS,
  SWITCH_STYLES,
  type SwitchStyle,
  setVisualPrefs,
  useVisualPrefs,
} from "./visualizer/visualPrefs";
import { VISUALS } from "./visualizer/visuals";

const SWITCH_LABELS = {
  lumaKey: "visualSwitchLumaKey",
  photoKey: "visualSwitchPhotoKey",
  melt: "visualSwitchMelt",
  lightLeak: "visualSwitchLightLeak",
  beatIris: "visualSwitchBeatIris",
} as const satisfies Record<SwitchStyle, string>;

/**
 * The visualizer rows of the player settings sheet (CORE-2368): which Oscillux visual the audio
 * player shows. "Rotate" moves through them all, "One per album" keeps one per album, and each
 * visual can be pinned by its Oscillux catalog name; "Off" shows none (CORE-2814). With a visual
 * shown, the viewer also picks when a rotation moves on and which of Oscillux's switch
 * transitions plays, over how long (CORE-2234). The choices belong to this browser.
 */
export function VisualSettings() {
  const t = useT();
  const choice = useVisualChoice();
  const prefs = useVisualPrefs();
  // Without WebGL2 the visualizer slot stays empty, so there is nothing to choose.
  if (!canVisualize()) return null;
  return (
    <>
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
          <option value="off">{t("visualChoiceOff")}</option>
          {VISUALS.map((visual) => (
            <option key={visual.id} value={visual.id}>
              {visual.name}
            </option>
          ))}
        </NativeSelect>
      </label>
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
      {choice !== "off" && (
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

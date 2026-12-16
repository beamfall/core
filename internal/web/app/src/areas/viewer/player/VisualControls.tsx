import { ChevronLeft, ChevronRight } from "lucide-react";
import { memo } from "react";
import { NativeSelect } from "@/components/ui/select";
import { useT } from "@/lib/i18n";
import {
  canVisualize,
  modeFor,
  setListeningMode,
  stepVisual,
  useShownVisual,
  useVisualChoice,
} from "./visualizer/visualChoice";
import { visualById } from "./visualizer/visuals";

export function ListeningModeSelect({ className }: { className: string }) {
  const t = useT();
  const choice = useVisualChoice();
  return (
    <NativeSelect
      aria-label={t("listeningMode")}
      className={className}
      value={modeFor(choice)}
      onValueChange={setListeningMode}
    >
      <option value="artwork">{t("listeningArtwork")}</option>
      <option value="ambient">{t("listeningAmbient")}</option>
      <option value="visualizer">{t("visualChoice")}</option>
    </NativeSelect>
  );
}

export const VisualControls = memo(function VisualControls() {
  const t = useT();
  const choice = useVisualChoice();
  const shown = useShownVisual();
  if (!canVisualize()) return null;
  const name = visualById(choice)?.name ?? visualById(shown ?? "")?.name;
  return (
    <div role="group" aria-label={t("listeningMode")} className="bf-visual-controls">
      <ListeningModeSelect className="bf-visual-mode" />
      {modeFor(choice) === "visualizer" && (
        <>
          <button
            type="button"
            onClick={() => stepVisual(-1)}
            aria-label={t("visualPrevious")}
            className="bf-control is-icon"
          >
            <ChevronLeft aria-hidden="true" />
          </button>
          <span className="bf-visual-name" title={name}>
            {name}
          </span>
          <button
            type="button"
            onClick={() => stepVisual(1)}
            aria-label={t("visualNext")}
            className="bf-control is-icon"
          >
            <ChevronRight aria-hidden="true" />
          </button>
        </>
      )}
    </div>
  );
});

import { ChevronLeft, ChevronRight } from "lucide-react";
import { memo } from "react";
import { Segmented } from "@/components/ui/segmented";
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

function listeningModes(t: ReturnType<typeof useT>) {
  return [
    { value: "artwork", label: t("listeningArtwork") },
    { value: "ambient", label: t("listeningAmbient") },
    { value: "visualizer", label: t("visualChoice") },
  ];
}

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
      {listeningModes(t).map(({ value, label }) => (
        <option key={value} value={value}>
          {label}
        </option>
      ))}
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
    <div className="bf-visual-controls">
      <Segmented
        label={t("listeningMode")}
        value={modeFor(choice)}
        options={listeningModes(t)}
        onChange={setListeningMode}
      />
      {modeFor(choice) === "visualizer" && (
        <div className="bf-visual-stepper">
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
        </div>
      )}
    </div>
  );
});

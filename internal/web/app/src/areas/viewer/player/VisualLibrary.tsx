import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { useT } from "@/lib/i18n";
import { setVisualChoice, useShownVisual } from "./visualizer/visualChoice";
import {
  deviceOnly,
  hasVisualProfile,
  putVisual,
  setDeviceOnly,
  useVisualValues,
} from "./visualizer/visualProfile";
import {
  allAutomatic,
  controlsFor,
  inRotation,
  toggleRotation,
  visualById,
  visualParameters,
} from "./visualizer/visuals";

export function VisualScope() {
  const t = useT();
  useVisualValues();
  if (!hasVisualProfile()) return null;
  return (
    <div className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
      <span>{t("visualDevice")}</span>
      <Switch
        aria-label={t("visualDevice")}
        checked={deviceOnly()}
        onCheckedChange={setDeviceOnly}
      />
    </div>
  );
}

export function VisualLibrary({ choice }: { choice: string }) {
  const t = useT();
  const shown = useShownVisual();
  useVisualValues();
  const [filter, setFilter] = useState("");
  const options = allAutomatic();
  const selected = options.filter((v) => inRotation(v.id));
  const [adjusting, setAdjusting] = useState("");
  const target =
    visualById(choice) ?? visualById(adjusting) ?? visualById(shown ?? "") ?? selected[0];
  const params = visualParameters(target);
  const controls = controlsFor(target.id);
  return (
    <div className="grid gap-2 px-3 py-2 text-sm">
      <details>
        <summary className="cursor-pointer py-2">
          {t("visualPlaylist")} ({selected.length}/{options.length})
        </summary>
        <Input
          type="search"
          value={filter}
          aria-label={t("visualFind")}
          placeholder={t("visualFind")}
          onChange={(e) => setFilter(e.target.value)}
        />
        <div className="max-h-52 overflow-y-auto overscroll-contain">
          {options
            .filter((v) => v.name.toLowerCase().includes(filter.trim().toLowerCase()))
            .map((v) => (
              <div className="flex items-center justify-between gap-3 py-2" key={v.id}>
                <Button variant="ghost" size="sm" onClick={() => setVisualChoice(v.id)}>
                  {v.name}
                </Button>
                <Switch
                  aria-label={v.name}
                  checked={inRotation(v.id)}
                  disabled={
                    inRotation(v.id) &&
                    v.id !== "fireplace-festive" &&
                    selected.filter((x) => x.id !== "fireplace-festive").length === 1
                  }
                  onCheckedChange={() => toggleRotation(v.id)}
                />
              </div>
            ))}
        </div>
        <Button variant="ghost" size="sm" onClick={() => putVisual("rotation", "")}>
          {t("visualReset")}
        </Button>
      </details>
      {controls.length > 0 && (
        <details onToggle={(event) => setAdjusting(event.currentTarget.open ? target.id : "")}>
          <summary className="cursor-pointer py-2">
            {t("visualTune")} · {target.name}
          </summary>
          {controls.map((p) => {
            const value = params[Number(p.uniform.slice(5))];
            return (
              <label key={p.id} className="block py-1">
                <span className="flex justify-between">
                  {p.label}
                  <span>{Math.round(value * 100)}%</span>
                </span>
                <Input
                  type="range"
                  min={p.min}
                  max={p.max}
                  step={p.step}
                  value={value}
                  aria-label={p.label}
                  onChange={(e) => {
                    const next = Object.fromEntries(
                      controls.map((c) => [
                        c.id,
                        c.id === p.id ? e.target.valueAsNumber : params[Number(c.uniform.slice(5))],
                      ]),
                    );
                    putVisual("params." + target.id, JSON.stringify(next));
                  }}
                />
              </label>
            );
          })}
          <Button variant="ghost" size="sm" onClick={() => putVisual("params." + target.id, "")}>
            {t("visualReset")}
          </Button>
        </details>
      )}
    </div>
  );
}

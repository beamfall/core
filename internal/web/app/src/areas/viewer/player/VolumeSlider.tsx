import { Slider } from "@/components/ui/astryx-primitives";
import { useT } from "@/lib/i18n";
export function VolumeSlider({
  volumeLevel,
  setVolume,
  vertical = false,
}: {
  volumeLevel: number;
  setVolume: (v: number) => void;
  vertical?: boolean;
}) {
  const t = useT();
  return (
    <Slider.Root
      orientation={vertical ? "vertical" : "horizontal"}
      min={0}
      max={1}
      step={0.05}
      value={volumeLevel}
      onValueChange={setVolume}
      className="bf-slider-root"
    >
      {!vertical && (
        <input
          aria-hidden="true"
          tabIndex={-1}
          type="range"
          min={0}
          max={1}
          step={0.05}
          value={volumeLevel}
          onChange={() => undefined}
          className="bf-volume-slider"
        />
      )}
      <Slider.Control className="bf-slider-control">
        <Slider.Track className="bf-slider-track">
          <Slider.Indicator className="bf-slider-indicator" />
        </Slider.Track>
        <Slider.Thumb
          className="bf-slider-thumb"
          getAriaLabel={() => t("volume")}
          aria-valuetext={t("volumePercent", {
            volume: Math.round(volumeLevel * 100),
          })}
        />
      </Slider.Control>
    </Slider.Root>
  );
}

import {
  POSTER_SIZES,
  type PosterSize,
  SCREEN_KINDS,
  type ScreenKind,
  usePosterSize,
} from "@/components/chrome/posterSize";
import { Segmented } from "@/components/ui/segmented";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";

const SCREEN_LABELS: Record<ScreenKind, StringKey> = {
  phone: "settingsPosterSizePhone",
  tablet: "settingsPosterSizeTablet",
  desktop: "settingsPosterSizeDesktop",
};

const SIZE_LABELS: Record<PosterSize, StringKey> = {
  small: "settingsPosterSizeSmall",
  medium: "settingsPosterSizeMedium",
  large: "settingsPosterSizeLarge",
};

function ScreenRow({ screen }: { screen: ScreenKind }) {
  const t = useT();
  const [size, setSize] = usePosterSize(screen);
  const label = t(SCREEN_LABELS[screen]);
  return (
    <div className="settings-row flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <span className="text-sm leading-none font-medium">{label}</span>
      <Segmented
        label={label}
        value={size}
        options={POSTER_SIZES.map((value) => ({ value, label: t(SIZE_LABELS[value]) }))}
        onChange={setSize}
      />
    </div>
  );
}

/** The poster size for every kind of screen, set from any one of them (CORE-5010). */
export function PosterSizeSettings() {
  return SCREEN_KINDS.map((screen) => <ScreenRow key={screen} screen={screen} />);
}

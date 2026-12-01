import { ControlRow, ErrorState } from "@/components/beamfall/workbench";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { fetchConsoleConfig, setConsoleConfig } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useAsync } from "../useAsync";

// PhotoMetadataSetting is the server-wide switch that serves photos without
// location and device metadata (CORE-3805). It is on unless an admin turns it
// off; files on disk are never changed.
export function PhotoMetadataSetting() {
  const t = useT();
  const config = useAsync(fetchConsoleConfig);
  const strip = config.data?.stripPhotoMetadata ?? true;

  async function onToggle(on: boolean) {
    config.setData(await setConsoleConfig({ stripPhotoMetadata: on }));
  }

  if (config.loading) return <Skeleton className="h-12 w-full" />;
  if (config.failed)
    return <ErrorState message="consoleConfigUnavailable" onRetry={config.refresh} />;
  return (
    <fieldset className="console-fieldset" aria-label={t("stripPhotoMetadata")}>
      <div className="console-fieldset-body">
        <ControlRow
          label="stripPhotoMetadata"
          help="stripPhotoMetadataHelp"
          setting="console.libraries.stripPhotoMetadata"
          control={
            <Switch
              checked={strip}
              onCheckedChange={(on) => void onToggle(on)}
              aria-label={t("stripPhotoMetadata")}
            />
          }
        />
      </div>
    </fieldset>
  );
}

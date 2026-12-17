import { useEffect, useState } from "react";
import { useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { WorkspaceHeading } from "@/components/layout/WorkspaceHeading";
import { Input } from "@/components/ui/input";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { fetchPluginSurfaces, isPluginSurfaceAllowedForHost } from "@/lib/graphql/pluginSurfaces";
import type { PluginSurfaceDescriptor } from "@/lib/graphql/types";
import { useDisplayLocale, useI18n } from "@/lib/i18n";
import { PluginSurfaceRenderer } from "../components/PluginSurfaceRenderer";
import { ViewerActions } from "../components/ViewerActions";

// Dedicated host-rendered Viewer route for Integration Worker "workflow" surfaces
// (/plugin/:pluginID/:surfaceID). On App Store hosts, only signed official
// store-safe plugins are admitted.
export function PluginSurfacePage() {
  const { pluginID = "", surfaceID = "" } = useParams();
  const { t } = useI18n();
  const locale = useDisplayLocale();
  const appStore = isBeamfallAppStoreHost();
  const [surface, setSurface] = useState<PluginSurfaceDescriptor | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    if (!pluginID || !surfaceID) return;
    let alive = true;
    setLoaded(false);
    void fetchPluginSurfaces(undefined, locale)
      .then((list) => {
        if (!alive) return;
        const match =
          list.find(
            (s) =>
              s.pluginID === pluginID &&
              s.surfaceID === surfaceID &&
              isPluginSurfaceAllowedForHost(s, appStore),
          ) ?? null;
        setSurface(match);
        setLoaded(true);
      })
      .catch(() => {
        if (!alive) return;
        setSurface(null);
        setLoaded(true);
      });
    return () => {
      alive = false;
    };
  }, [appStore, pluginID, surfaceID, locale]);

  return (
    <AppShell actions={<ViewerActions />}>
      <div className="bf-page flex flex-col gap-6">
        {surface && (
          <WorkspaceHeading
            title={surface.title}
            actions={
              surface.searchable && (
                <Input
                  type="search"
                  aria-label={surface.searchPlaceholder || t("search")}
                  placeholder={surface.searchPlaceholder || t("search")}
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
              )
            }
          />
        )}
        {!loaded && <p className="text-sm text-[var(--text-secondary)]">{t("loading")}</p>}
        {loaded && !surface && (
          <p className="text-sm text-[var(--text-secondary)]">{t("pluginSurfaceUnavailable")}</p>
        )}
        {surface && (
          <PluginSurfaceRenderer pageHeading={surface.title} surface={surface} query={query} />
        )}
      </div>
    </AppShell>
  );
}

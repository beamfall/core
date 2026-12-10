import { Link, Navigate } from "react-router";
import { Button } from "@/components/ui/button";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { useT } from "@/lib/i18n";
import { Section } from "../Section";
import { PluginAddonCatalogPanel } from "./Plugins";

// The Plugin store (CORE-3966): browse and install from registries, manage
// registries, offline mode, sideloads and rollbacks, as its own Console page
// rather than under Plugins > Advanced. Installed plugins stay on the Plugins
// page, and each page links to the other.
//
// An App Store build has no store: the route is behind APP_STORE_FIREWALL_PATHS,
// and a direct render here still sends the operator back to the Console.
export function PluginStore({
  appStoreHost = isBeamfallAppStoreHost(),
}: {
  appStoreHost?: boolean;
} = {}) {
  const t = useT();
  if (appStoreHost) return <Navigate to="/console" replace />;
  return (
    <Section
      heading="pluginStoreHeading"
      lead="pluginStoreLead"
      actions={
        <Button asChild size="sm" variant="outline">
          <Link to="/console/plugins">{t("pluginStoreManageInstalled")}</Link>
        </Button>
      }
    >
      <PluginAddonCatalogPanel />
    </Section>
  );
}

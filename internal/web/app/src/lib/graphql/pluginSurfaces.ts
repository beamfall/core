import { graphql } from "@/lib/api";
import type {
  PluginSurfaceActionResponse,
  PluginSurfaceDescriptor,
  PluginSurfaceQueryResponse,
} from "./types";

const PLUGIN_SURFACES_QUERY = `query PluginSurfaces($placement: String, $locale: String) {
  pluginSurfaces(placement: $placement, locale: $locale) {
    pluginID
    surfaceID
    placement
    slot
    title
    navLabel
    description
    searchPlaceholder
    searchable
    adminOnly
    healthy
    officialSigned
    pluginProvenance
    pluginTrustState
    storeSensitivity
  }
}`;

const BLOCKED_STORE_PLUGIN_IDS = new Set(["adult", "livetv"]);
const BLOCKED_STORE_SENSITIVITIES = new Set(["adult", "acquisition-adjacent"]);

export function isPluginSurfaceAllowedForHost(
  surface: PluginSurfaceDescriptor,
  appStoreHost: boolean,
): boolean {
  if (!appStoreHost) return true;
  const pluginID = surface.pluginID.trim().toLowerCase();
  if (!pluginID || BLOCKED_STORE_PLUGIN_IDS.has(pluginID)) return false;
  const sensitivity = (surface.storeSensitivity ?? "").trim().toLowerCase();
  if (sensitivity && BLOCKED_STORE_SENSITIVITIES.has(sensitivity)) return false;
  if (!surface.officialSigned) return false;
  if (surface.pluginProvenance || surface.pluginTrustState) {
    return (
      surface.pluginProvenance === "First-Party" && surface.pluginTrustState === "Trusted"
    );
  }
  return true;
}

const PLUGIN_SURFACE_QUERY = `query PluginSurfaceQuery(
  $pluginID: String!
  $surfaceID: String!
  $query: String
  $filter: String
  $mediaID: String
  $entityID: String
  $limit: Int
  $locale: String
) {
  pluginSurfaceQuery(
    pluginID: $pluginID
    surfaceID: $surfaceID
    query: $query
    filter: $filter
    mediaID: $mediaID
    entityID: $entityID
    limit: $limit
    locale: $locale
  ) {
    title
    emptyMessage
    workflowSurfaceID
    filters { id label }
    headerToggles { id label description checked actionID payload }
    headerActions { id label tone disabled confirmMessage promptLabel payload }
    items {
      id
      title
      subtitle
      description
      imageURL
      badgeLabel
      badgeTone
      mediaID
      meta { label value }
      actions { id label tone disabled confirmMessage promptLabel payload }
    }
  }
}`;

const INVOKE_PLUGIN_SURFACE_ACTION_MUTATION = `mutation InvokePluginSurfaceAction(
  $pluginID: String!
  $surfaceID: String!
  $actionID: String!
  $mediaID: String
  $entityID: String
  $payload: JSON
  $note: String
  $locale: String
) {
  invokePluginSurfaceAction(
    pluginID: $pluginID
    surfaceID: $surfaceID
    actionID: $actionID
    mediaID: $mediaID
    entityID: $entityID
    payload: $payload
    note: $note
    locale: $locale
  ) {
    ok
    message
    refresh
    item {
      id
      title
      subtitle
      description
      imageURL
      badgeLabel
      badgeTone
      mediaID
      meta { label value }
      actions { id label tone disabled confirmMessage promptLabel payload }
    }
  }
}`;

export async function fetchPluginSurfaces(
  placement?: string,
  locale?: string,
): Promise<PluginSurfaceDescriptor[]> {
  const vars: Record<string, unknown> = {};
  if (placement) vars.placement = placement;
  if (locale) vars.locale = locale;
  const data = await graphql<{ pluginSurfaces: PluginSurfaceDescriptor[] }>(
    PLUGIN_SURFACES_QUERY,
    vars,
  );
  return data.pluginSurfaces ?? [];
}

export async function queryPluginSurface(vars: {
  pluginID: string;
  surfaceID: string;
  query?: string;
  filter?: string;
  mediaID?: string;
  entityID?: string;
  limit?: number;
  locale?: string;
}): Promise<PluginSurfaceQueryResponse> {
  const data = await graphql<{ pluginSurfaceQuery: PluginSurfaceQueryResponse }>(
    PLUGIN_SURFACE_QUERY,
    vars,
  );
  return data.pluginSurfaceQuery;
}

export async function invokePluginSurfaceAction(vars: {
  pluginID: string;
  surfaceID: string;
  actionID: string;
  mediaID?: string;
  entityID?: string;
  payload?: Record<string, unknown>;
  note?: string;
  locale?: string;
}): Promise<PluginSurfaceActionResponse> {
  const data = await graphql<{ invokePluginSurfaceAction: PluginSurfaceActionResponse }>(
    INVOKE_PLUGIN_SURFACE_ACTION_MUTATION,
    vars,
  );
  return data.invokePluginSurfaceAction;
}

import { ChevronDown } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import {
  CollapsibleCard,
  EmptyState,
  ErrorState,
  Fieldset,
  StatusChip,
  type StatusTone,
} from "@/components/beamfall/workbench";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Input } from "@/components/ui/input";
import {
  NativeSelect,
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Advanced, useShowAdvanced } from "@/lib/advancedSettings";
import { graphql } from "@/lib/api";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { displayString } from "@/lib/display";
import {
  applyStagedPlugins,
  fetchConsoleConfig,
  fetchLibraries,
  fetchPluginCatalog,
  fetchPluginConfig,
  fetchPluginRegistries,
  fetchPluginRegistryKeys,
  fetchProfilesAdmin,
  installPluginFromCatalog,
  type LibrarySummary,
  type PluginActionDescriptor,
  type PluginActivationInfo,
  type PluginCatalogEntryInfo,
  type PluginCatalogResultInfo,
  type PluginConfigFieldInfo,
  type PluginDiagnosticsInfo,
  type PluginHotReloadResultInfo,
  type PluginOutboundOriginInfo,
  type PluginPermissionInfo,
  type PluginRegistryConfigInfo,
  type PluginRegistryKeyInfo,
  type PluginRegistrySourceInfo,
  type PluginRegistrySourceInput,
  type PluginStatusInfo,
  type ProfileAdminInfo,
  pluginDiagnostics,
  removeInstalledPlugin,
  rollbackPlugin,
  setPluginActive,
  setPluginConfig,
  setPluginRegistries,
  sideloadPlugin,
  type UninstallPluginDataResult,
  uninstallPluginData,
} from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { groupProviderKeys, keyNeededForLibraries, libraryPluginIDs } from "@/lib/providerKeys";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { ProviderKeyRow } from "../ProviderKeys";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

const PLUGIN_STANDING_QUERY =
  "query ConsolePluginStanding { consoleConfig { plugins { id provenance trustState } } }";

const PROVENANCE_LABELS: Record<string, StringKey> = {
  "First-Party": "pluginProvenanceFirstParty",
  "Third-Party": "pluginProvenanceThirdParty",
  Sideloaded: "pluginProvenanceSideloaded",
};

type PluginStandingInfo = {
  id: string;
  provenance: string;
  trustState: string;
};

type PluginWithStanding = PluginActivationInfo & Omit<PluginStandingInfo, "id">;

function completeStanding(
  standing: Partial<PluginStandingInfo> | undefined,
): PluginStandingInfo | undefined {
  if (!standing?.id || !standing.provenance || !standing.trustState) return undefined;
  return { id: standing.id, provenance: standing.provenance, trustState: standing.trustState };
}

async function addPluginStanding(
  config: Awaited<ReturnType<typeof fetchConsoleConfig>>,
  previousPlugins: PluginWithStanding[] = [],
  signal?: AbortSignal,
) {
  const standingResult = await graphql<{
    consoleConfig: { plugins: PluginStandingInfo[] };
  }>(PLUGIN_STANDING_QUERY, {}, signal).catch(() => undefined);
  const fetchedByID = new Map(
    (standingResult?.consoleConfig?.plugins ?? []).flatMap((standing) => {
      const complete = completeStanding(standing);
      return complete ? [[complete.id, complete] as const] : [];
    }),
  );
  const previousByID = new Map(previousPlugins.map((plugin) => [plugin.id, plugin]));

  let pluginStandingUnavailable = false;
  return {
    ...config,
    plugins: config.plugins.map((plugin): PluginWithStanding => {
      const freshStanding =
        fetchedByID.get(plugin.id) ??
        completeStanding(plugin as PluginActivationInfo & Partial<PluginStandingInfo>);
      const standing = freshStanding ?? completeStanding(previousByID.get(plugin.id));
      pluginStandingUnavailable ||= freshStanding === undefined;
      return {
        ...plugin,
        provenance: standing?.provenance ?? "",
        trustState: standing?.trustState ?? "",
      };
    }),
    pluginStandingUnavailable,
  };
}

async function fetchConsoleConfigWithStanding(
  signal?: AbortSignal,
  previousPlugins: PluginWithStanding[] = [],
) {
  return addPluginStanding(await fetchConsoleConfig(signal), previousPlugins, signal);
}

function provenanceChip(provenance: string, t: ReturnType<typeof useT>): ReactNode {
  const label = PROVENANCE_LABELS[provenance];
  if (!label) return null;
  return (
    <StatusChip tone="cyan" dot={false}>
      {t(label)}
    </StatusChip>
  );
}

// A Trusted plugin's badge is Advanced detail; a warning (unsigned, tampered,
// revoked) always shows (CORE-1117). A First-Party plugin can be Unsigned only
// when it ships inside the server executable (plugin.derivePluginProvenance):
// it has no artifact to sign, so Unsigned is not a warning there (CORE-2322).
function trustBadge(
  trustState: string,
  provenance: string,
  t: ReturnType<typeof useT>,
  showAdvanced: boolean,
): ReactNode {
  if (trustState === "Trusted") {
    return showAdvanced ? <StatusChip tone="green">{t("pluginTrustTrusted")}</StatusChip> : null;
  }
  if (trustState === "Unsigned") {
    if (provenance === "First-Party") return null;
    return <StatusChip tone="neutral">{t("pluginTrustUnsigned")}</StatusChip>;
  }
  if (trustState !== "Tampered" && trustState !== "Revoked") return null;

  const detail =
    trustState === "Tampered" ? "pluginTrustSignatureInvalid" : "pluginTrustKeyRevoked";
  return (
    <details className="shrink-0">
      <summary className="cursor-pointer list-none">
        <StatusChip tone="red">{t("pluginTrustVerificationFailed")}</StatusChip>
      </summary>
      <span className="mt-1 block text-xs text-[var(--state-danger)]">{t(detail)}</span>
    </details>
  );
}

const BUNDLED_OFFICIAL_PLUGIN_IDS = new Set([
  "filmtv",
  "music",
  "podcasts",
  "photos",
  "audiobook",
  "archive",
  "familyarchive", // legacy upgrade alias
  "karaoke",
]);

const APP_STORE_DENIED_PLUGIN_IDS = new Set(["adult", "qbittorrent", "official-adult"]);

function isAppStoreAllowedPlugin(plugin: PluginWithStanding): boolean {
  if (APP_STORE_DENIED_PLUGIN_IDS.has(plugin.id) || plugin.id.startsWith("adult")) {
    return false;
  }
  if (!plugin.provenance && !plugin.trustState) {
    return BUNDLED_OFFICIAL_PLUGIN_IDS.has(plugin.id);
  }
  if (plugin.provenance !== "First-Party") {
    return false;
  }
  if (plugin.trustState === "Trusted") {
    return true;
  }
  if (plugin.trustState === "Unsigned") {
    return BUNDLED_OFFICIAL_PLUGIN_IDS.has(plugin.id);
  }
  return false;
}

// Plugins (ADR-0013 / ADR-0003, CORE-1115): one compact card per installed
// plugin. The header carries activation and standing; provider keys (scraper
// credentials grouped by AuthRef) sit directly under it so a missing key is
// never buried; everything else lives behind a Details toggle.
export function Plugins({
  suppressAddonSurfaces = isBeamfallAppStoreHost(),
}: {
  suppressAddonSurfaces?: boolean;
} = {}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const previousPlugins = useRef<PluginWithStanding[]>([]);
  const { data, loading, failed, refresh, replace } = useAsync((signal) =>
    fetchConsoleConfigWithStanding(signal, previousPlugins.current),
  );
  // "Key needed" is for plugins some Library uses (CORE-2311).
  const libraries = useAsync(fetchLibraries);
  const profiles = useAsync(fetchProfilesAdmin);
  const availableProfiles = useMemo(
    () => (profiles.data ?? []).filter((profile) => !profile.disabled),
    [profiles.data],
  );
  // No key counts as needed until the Library read answers or fails, so a slow
  // answer never opens the key list of a plugin no Library uses.
  const libraryPlugins = useMemo(
    () =>
      libraries.data || libraries.failed ? libraryPluginIDs(libraries.data) : new Set<string>(),
    [libraries.data, libraries.failed],
  );
  const librariesByPlugin = useMemo(() => {
    const map = new Map<string, LibrarySummary[]>();
    for (const lib of libraries.data ?? []) {
      if (!lib.pluginID) continue;
      const list = map.get(lib.pluginID) ?? [];
      list.push(lib);
      map.set(lib.pluginID, list);
    }
    return map;
  }, [libraries.data]);
  const [actionFailed, setActionFailed] = useState(false);
  const [uninstallNotice, setUninstallNotice] = useState<{
    pluginID: string;
    count: number;
  } | null>(null);
  const rawPlugins = data?.plugins ?? [];
  useEffect(() => {
    previousPlugins.current = rawPlugins;
  }, [rawPlugins]);
  const plugins = useMemo(
    () => (suppressAddonSurfaces ? rawPlugins.filter(isAppStoreAllowedPlugin) : rawPlugins),
    [rawPlugins, suppressAddonSurfaces],
  );
  const pluginStandingUnavailable = data?.pluginStandingUnavailable ?? false;
  const hasUnrecognizedTrust = plugins.some((plugin) => plugin.trustState === "Unrecognized");

  async function publishMutation(
    mutation: () => Promise<Awaited<ReturnType<typeof fetchConsoleConfig>>>,
  ) {
    await replace(async (signal) => addPluginStanding(await mutation(), rawPlugins, signal));
  }

  async function toggle(pluginID: string, active: boolean) {
    await publishMutation(() => setPluginActive(pluginID, active));
  }

  async function saveConfig(
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
    scope?: string,
    scopeID?: string,
  ) {
    await publishMutation(() =>
      scope && scope !== "server"
        ? setPluginConfig(pluginID, values, clear, scope, scopeID)
        : setPluginConfig(pluginID, values, clear),
    );
  }

  async function uninstall(pluginID: string) {
    let purgedCount: number | undefined;
    await publishMutation(async () => {
      const res: UninstallPluginDataResult = await uninstallPluginData(pluginID);
      if (typeof res.purged === "number") {
        purgedCount = res.purged;
      }
      return res;
    });
    if (purgedCount !== undefined) {
      setUninstallNotice({ pluginID, count: purgedCount });
    }
  }

  async function credentialAction(action: () => Promise<unknown>): Promise<boolean> {
    setActionFailed(false);
    try {
      await action();
      await refresh();
      return true;
    } catch {
      setActionFailed(true);
      return false;
    }
  }

  async function runAction(pluginID: string, actionID: string, inputs?: Record<string, unknown>) {
    const hasInputs = inputs !== undefined && Object.keys(inputs).length > 0;
    if (hasInputs) {
      await graphql(
        'mutation RunPluginAction($pluginID: String!, $actionID: String!, $inputs: JSON) { runPluginLifecycleAction(pluginID: $pluginID, action: "run-action", actionID: $actionID, inputs: $inputs) { pluginID } }',
        { pluginID, actionID, inputs },
      );
    } else {
      await graphql(
        'mutation RunPluginAction($pluginID: String!, $actionID: String!) { runPluginLifecycleAction(pluginID: $pluginID, action: "run-action", actionID: $actionID) { pluginID } }',
        { pluginID, actionID },
      );
    }
    await refresh();
  }

  return (
    <Section
      heading="consoleConfigPlugins"
      actions={
        // The store is its own page (CORE-3966); an App Store build has neither.
        !suppressAddonSurfaces && (
          <Button asChild size="sm" variant="outline">
            <Link to="/console/plugin-store">{t("pluginStoreOpen")}</Link>
          </Button>
        )
      }
    >
      {uninstallNotice && (
        <div
          role="status"
          className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2 text-sm"
        >
          {t("pluginUninstalledPurged", {
            pluginID: uninstallNotice.pluginID,
            count: uninstallNotice.count,
          })}
        </div>
      )}
      {loading && !data ? (
        // Only the first load shows a skeleton. A later refresh keeps the cards
        // mounted, so it cannot discard a typed key or an unsaved config draft.
        <Skeleton className="h-32 w-full" />
      ) : failed ? (
        <ErrorState message="consoleConfigUnavailable" />
      ) : plugins.length === 0 ? (
        <EmptyState message="none" />
      ) : (
        <>
          {pluginStandingUnavailable && (
            <div
              role="alert"
              className="rounded-xl border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/10 px-3 py-2 text-sm"
            >
              {t("pluginTrustUnavailable")}
            </div>
          )}
          {hasUnrecognizedTrust && (
            <div
              role="status"
              className="rounded-xl border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/10 px-3 py-2 text-sm"
            >
              {t("pluginTrustRefreshServer")}
            </div>
          )}
          <div className="grid gap-3">
            {plugins.map((p) => (
              <PluginCard
                key={p.id}
                plugin={p}
                displayLocale={displayLocale}
                libraryPlugins={libraryPlugins}
                boundLibraries={librariesByPlugin.get(p.id) ?? []}
                profiles={availableProfiles}
                suppressAddonSurfaces={suppressAddonSurfaces}
                onToggle={(active) => toggle(p.id, active)}
                onCredential={credentialAction}
                onSaveConfig={saveConfig}
                onRunAction={runAction}
                onUninstall={() => uninstall(p.id)}
              />
            ))}
          </div>
        </>
      )}
      {actionFailed && (
        <p role="status" className="text-sm text-[var(--state-danger)]">
          {t("consoleScraperActionFailed")}
        </p>
      )}
      {!suppressAddonSurfaces && (
        <Advanced>
          <PluginDiagnosticsPanel />
        </Advanced>
      )}
    </Section>
  );
}

const CARD =
  "rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]";

function PluginCard({
  plugin,
  displayLocale,
  libraryPlugins,
  boundLibraries,
  profiles,
  suppressAddonSurfaces,
  onToggle,
  onCredential,
  onSaveConfig,
  onRunAction,
  onUninstall,
}: {
  plugin: PluginWithStanding;
  displayLocale: string;
  libraryPlugins: Set<string> | null;
  boundLibraries: LibrarySummary[];
  profiles: ProfileAdminInfo[];
  suppressAddonSurfaces: boolean;
  onToggle: (active: boolean) => Promise<void>;
  onCredential: (action: () => Promise<unknown>) => Promise<boolean>;
  onSaveConfig: (
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
    scope?: string,
    scopeID?: string,
  ) => Promise<void>;
  onRunAction: (
    pluginID: string,
    actionID: string,
    inputs?: Record<string, unknown>,
  ) => Promise<void>;
  onUninstall: () => Promise<void>;
}) {
  const t = useT();
  const showAdvanced = useShowAdvanced();
  const [expanded, setExpanded] = useState(false);
  const name = displayString(plugin.displayName, displayLocale);
  const keys = useMemo(() => groupProviderKeys(plugin.scrapers ?? []), [plugin.scrapers]);
  const missingKey = keys.some((key) => keyNeededForLibraries(key, libraryPlugins));
  const detailsID = `plugin-details-${plugin.id}`;
  const provenance = showAdvanced ? provenanceChip(plugin.provenance, t) : null;
  const trust = trustBadge(plugin.trustState, plugin.provenance, t, showAdvanced);
  // Normal Details hold the control policy, config and status; with none of
  // those the toggle would open an empty panel, so it is left out.
  const hasDetails =
    showAdvanced ||
    Boolean(plugin.controlPolicy) ||
    (plugin.config ?? []).length > 0 ||
    (plugin.status ?? []).length > 0;

  return (
    <article className={CARD} aria-label={name}>
      <div className="console-control-row console-plugin-head">
        <div className="flex min-w-0 items-center gap-3">
          <div className="min-w-0 space-y-1">
            <div className="break-words text-[15px] font-semibold">{name}</div>
            {(provenance || trust || missingKey) && (
              <div className="flex flex-wrap items-center gap-1.5">
                {provenance}
                {trust}
                {missingKey && <StatusChip tone="amber">{t("pluginKeyNeeded")}</StatusChip>}
              </div>
            )}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {hasDetails && (
            <Button
              type="button"
              size="sm"
              variant="ghost"
              aria-expanded={expanded}
              aria-controls={detailsID}
              aria-label={t("pluginDetailsToggle", { name })}
              onClick={() => setExpanded((open) => !open)}
            >
              {t("pluginDetails")}
              <ChevronDown
                aria-hidden
                className={cn("size-4 transition-transform", expanded && "rotate-180")}
              />
            </Button>
          )}
          <Switch
            checked={plugin.active}
            onCheckedChange={(c) => void onToggle(c)}
            aria-label={name}
          />
        </div>
      </div>

      {keys.length > 0 && (
        <div className="border-t border-[var(--border-hairline)] px-4 py-1.5">
          <CollapsibleCard
            flush
            level={3}
            className="is-row"
            title={t("pluginKeysHeading")}
            lead={t("foldKeysSet", {
              set: keys.filter((key) => key.status === "configured").length,
              total: keys.length,
            })}
            defaultOpen={
              missingKey ||
              keys.some((key) => key.status === "invalid" || key.status === "unreadable")
            }
          >
            {missingKey && (
              <p className="m-0 mt-1 text-dense leading-snug text-muted-foreground">
                {t("pluginKeysLead")}
              </p>
            )}
            <div className="divide-y divide-[var(--border-hairline)]">
              {keys.map((key) => (
                <ProviderKeyRow key={key.authRef} providerKey={key} onCredential={onCredential} />
              ))}
            </div>
          </CollapsibleCard>
        </div>
      )}

      {/* Collapsed Details stay mounted and hidden, so closing them keeps an
          unsaved config draft instead of restoring the saved values. */}
      <div
        id={detailsID}
        hidden={!expanded}
        className="space-y-4 border-t border-[var(--border-hairline)] px-4 py-4"
      >
        {plugin.controlPolicy && (
          <p className="m-0 text-[12px] text-muted-foreground">
            {t("pluginControlPolicy", { policy: plugin.controlPolicy })}
          </p>
        )}
        <PluginDetail
          plugin={plugin}
          displayLocale={displayLocale}
          boundLibraries={boundLibraries}
          profiles={profiles}
          suppressAddonSurfaces={suppressAddonSurfaces}
          onSaveConfig={onSaveConfig}
          onRunAction={onRunAction}
        />
        <Advanced>
          {!suppressAddonSurfaces && <PluginWorkerPanel pluginID={plugin.id} />}
          <PluginLifecycle
            plugin={plugin}
            displayLocale={displayLocale}
            onUninstall={onUninstall}
          />
        </Advanced>
      </div>
    </article>
  );
}

// PluginDetail (WEB-5I / ADR-0003 §Plugin, ADR-0013 §5): the operator surface
// beyond bare activation, shown when a card's Details are open. Four blocks,
// each driven by the consoleConfig substrate: editable typed (non-secret)
// config saved through setPluginConfig, the Core-owned permission inventory,
// runtime/declaration status rows, and the server-declared Action Descriptors
// rendered as trusted, risk-tinted controls. Declaration-free plugins render
// only the lifecycle block (in PluginCard).
function PluginDetail({
  plugin,
  displayLocale,
  boundLibraries,
  profiles,
  suppressAddonSurfaces,
  onSaveConfig,
  onRunAction,
}: {
  plugin: PluginActivationInfo;
  displayLocale: string;
  boundLibraries: LibrarySummary[];
  profiles: ProfileAdminInfo[];
  suppressAddonSurfaces: boolean;
  onSaveConfig: (
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
    scope?: string,
    scopeID?: string,
  ) => Promise<void>;
  onRunAction: (
    pluginID: string,
    actionID: string,
    inputs?: Record<string, unknown>,
  ) => Promise<void>;
}) {
  const t = useT();
  const showAdvanced = useShowAdvanced();
  const config = plugin.config ?? [];
  const permissions = plugin.permissions ?? [];
  const status = plugin.status ?? [];
  const actions = plugin.actions ?? [];

  const hasDeclarations =
    config.length > 0 ||
    permissions.length > 0 ||
    status.length > 0 ||
    (!suppressAddonSurfaces && actions.length > 0);
  if (!hasDeclarations) return null;

  // Normal shows the config and status a plugin declares; the permission
  // inventory and actions are Advanced, and Advanced also shows empty blocks.
  return (
    <>
      {(showAdvanced || config.length > 0) && (
        <PluginConfigEditor
          plugin={plugin}
          fields={config}
          boundLibraries={boundLibraries}
          profiles={profiles}
          displayLocale={displayLocale}
          onSave={onSaveConfig}
        />
      )}

      {showAdvanced && (
        <Fieldset title="pluginPermissionsHeading" help="pluginPermissionsLead">
          {permissions.length === 0 ? (
            <p className="console-control-help">{t("pluginPermissionsEmpty")}</p>
          ) : (
            <div className="space-y-2">
              {permissions.map((perm) => (
                <PermissionRow key={perm.kind} permission={perm} displayLocale={displayLocale} />
              ))}
            </div>
          )}
        </Fieldset>
      )}

      {(showAdvanced || status.length > 0) && (
        <Fieldset title="pluginStatusHeading">
          {status.length === 0 ? (
            <p className="console-control-help">{t("pluginStatusEmpty")}</p>
          ) : (
            <div className="space-y-2">
              {status.map((row) => (
                <StatusRow key={row.id} status={row} displayLocale={displayLocale} />
              ))}
            </div>
          )}
        </Fieldset>
      )}

      {!suppressAddonSurfaces && showAdvanced && (
        <Fieldset title="pluginActionsHeading" help="pluginActionsLead">
          {actions.length === 0 ? (
            <p className="console-control-help">{t("pluginActionsEmpty")}</p>
          ) : (
            <div className="space-y-2">
              {actions.map((action) => (
                <ActionRow
                  key={action.id}
                  pluginID={plugin.id}
                  action={action}
                  permissions={permissions}
                  active={plugin.active}
                  displayLocale={displayLocale}
                  onRun={onRunAction}
                />
              ))}
            </div>
          )}
        </Fieldset>
      )}
    </>
  );
}

// PluginLifecycle (PANEL-8 / ADR-0104): Uninstall, the explicit,
// operator-confirmed purge — the only path that permanently removes the
// plugin's stored Entity data — so it routes through ConfirmButton (HARD
// invariant #6) and names the irreversibility in the dialog. It remains
// available for inactive plugins because their stored data can still be
// purged. Reversible deactivation is the card's switch alone (CORE-1117).
function PluginLifecycle({
  plugin,
  displayLocale,
  onUninstall,
}: {
  plugin: PluginActivationInfo;
  displayLocale: string;
  onUninstall: () => Promise<void>;
}) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const name = displayString(plugin.displayName, displayLocale);

  async function uninstall() {
    setBusy(true);
    setFailed(false);
    try {
      await onUninstall();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Fieldset title="pluginLifecycleHeading" help="pluginLifecycleLead">
      <div className="space-y-2">
        <div className="console-control-row">
          <div className="min-w-0">
            <div className="console-control-label">{t("pluginUninstall")}</div>
            <p className="console-control-help">{t("pluginUninstallHelp")}</p>
            {failed && (
              <p role="status" className="text-xs text-[var(--state-danger)]">
                {t("pluginUninstallFailed")}
              </p>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <StatusChip tone="red">{t("pluginLifecycleIrreversible")}</StatusChip>
            <ConfirmButton
              size="sm"
              variant="destructive"
              label={t("pluginUninstall")}
              confirm="pluginUninstallConfirm"
              disabled={busy}
              onConfirm={uninstall}
            >
              {t("pluginUninstallConfirmBody", { name })}
            </ConfirmButton>
          </div>
        </div>
      </div>
    </Fieldset>
  );
}

// PluginConfigEditor — a local-edit buffer over the plugin's typed config
// fields. The buffer starts from the persisted value (or the default), and Save
// diffs it: changed non-empty values go to setPluginConfig's `values`, fields
// emptied back out go to `clear`. Inactive plugins render read-only.
function PluginConfigEditor({
  plugin,
  fields,
  boundLibraries,
  profiles,
  displayLocale,
  onSave,
}: {
  plugin: PluginActivationInfo;
  fields: PluginConfigFieldInfo[];
  boundLibraries: LibrarySummary[];
  profiles: ProfileAdminInfo[];
  displayLocale: string;
  onSave: (
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
    scope?: string,
    scopeID?: string,
  ) => Promise<void>;
}) {
  const t = useT();
  const hasLibraryScopes =
    boundLibraries.length > 0 && fields.some((f) => f.scopes?.includes("library"));
  const hasProfileScopes = profiles.length > 0 && fields.some((f) => f.scopes?.includes("profile"));
  const hasScopes = hasLibraryScopes || hasProfileScopes;
  const [selectedScope, setSelectedScope] = useState("server");
  const activeLibraryID =
    hasLibraryScopes && selectedScope.startsWith("library:")
      ? selectedScope.slice("library:".length)
      : "";
  const effectiveLibraryID =
    activeLibraryID && boundLibraries.some((lib) => lib.id === activeLibraryID)
      ? activeLibraryID
      : "";
  const activeProfileID =
    hasProfileScopes && selectedScope.startsWith("profile:")
      ? selectedScope.slice("profile:".length)
      : "";
  const effectiveProfileID =
    activeProfileID && profiles.some((profile) => profile.id === activeProfileID)
      ? activeProfileID
      : "";
  const effectiveScope: "server" | "library" | "profile" = effectiveLibraryID
    ? "library"
    : effectiveProfileID
      ? "profile"
      : "server";
  const effectiveScopeID = effectiveLibraryID || effectiveProfileID;
  const activeScopeKey = effectiveScopeID ? `${effectiveScope}:${effectiveScopeID}` : "server";
  const [scopedResult, setScopedResult] = useState<{
    scopeKey: string;
    fields: PluginConfigFieldInfo[];
  } | null>(null);
  const [scopeLoading, setScopeLoading] = useState(false);
  const [scopeLoadFailed, setScopeLoadFailed] = useState(false);

  useEffect(() => {
    if (effectiveScope === "server" || !effectiveScopeID) {
      setScopedResult(null);
      setScopeLoading(false);
      setScopeLoadFailed(false);
      return;
    }
    const targetKey = `${effectiveScope}:${effectiveScopeID}`;
    const controller = new AbortController();
    setScopeLoading(true);
    setScopeLoadFailed(false);
    fetchPluginConfig(plugin.id, effectiveScope, effectiveScopeID, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setScopedResult({ scopeKey: targetKey, fields: res.fields ?? [] });
          setScopeLoading(false);
          setScopeLoadFailed(false);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setScopedResult(null);
          setScopeLoading(false);
          setScopeLoadFailed(true);
        }
      });
    return () => controller.abort();
  }, [effectiveScope, effectiveScopeID, plugin.id]);

  const activeFields = useMemo(() => {
    if (effectiveScope === "server" || !effectiveScopeID) return fields;
    if (scopeLoadFailed || scopedResult?.scopeKey !== activeScopeKey) return [];
    return scopedResult.fields.filter((f) => f.scopes?.includes(effectiveScope));
  }, [activeScopeKey, effectiveScope, effectiveScopeID, fields, scopeLoadFailed, scopedResult]);

  const initial = useMemo(() => fieldValues(activeFields), [activeFields]);
  const [draft, setDraft] = useState<Record<string, string>>(initial);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [failed, setFailed] = useState(false);

  // Re-seed the buffer whenever the server truth or active scope changes.
  const initialKey = `${activeScopeKey}:${JSON.stringify(initial)}`;
  const [seenKey, setSeenKey] = useState(initialKey);
  if (seenKey !== initialKey) {
    setSeenKey(initialKey);
    setDraft(initial);
  }

  const visibleFields = useMemo(
    () =>
      activeFields.filter(
        (f) => !f.visibleWhen || (draft[f.visibleWhen.field] ?? "") === f.visibleWhen.equals,
      ),
    [activeFields, draft],
  );

  const groupedStandard = useMemo(() => {
    const groups: { name: string; items: PluginConfigFieldInfo[] }[] = [];
    const byName = new Map<string, PluginConfigFieldInfo[]>();
    for (const field of visibleFields) {
      if (field.advanced) continue;
      const groupName = field.group ?? "";
      let list = byName.get(groupName);
      if (!list) {
        list = [];
        byName.set(groupName, list);
        groups.push({ name: groupName, items: list });
      }
      list.push(field);
    }
    return groups;
  }, [visibleFields]);

  const advancedFields = useMemo(
    () => visibleFields.filter((f) => Boolean(f.advanced)),
    [visibleFields],
  );

  const dirty = activeFields.some((f) => (draft[f.name] ?? "") !== (initial[f.name] ?? ""));

  async function refreshScopedView() {
    if (effectiveScope === "server" || !effectiveScopeID) return;
    const targetKey = `${effectiveScope}:${effectiveScopeID}`;
    try {
      const refreshed = await fetchPluginConfig(plugin.id, effectiveScope, effectiveScopeID);
      setScopedResult({ scopeKey: targetKey, fields: refreshed.fields ?? [] });
    } catch {
      // keep saved server state even if follow-up read fails
    }
  }

  async function save() {
    if (scopeLoadFailed || scopeLoading) return;
    const values: Record<string, unknown> = {};
    const clear: string[] = [];
    for (const field of activeFields) {
      const next = (draft[field.name] ?? "").trim();
      const prev = (initial[field.name] ?? "").trim();
      if (next === prev) continue;
      if (next === "") {
        if (!effectiveScopeID && field.required && !field.default) {
          setSaved(false);
          setFailed(true);
          return;
        }
        clear.push(field.name);
        continue;
      }
      if (field.type === "flag") {
        values[field.name] = next === "1" || next === "true";
        continue;
      }
      if (field.type === "number") {
        const number = Number(next);
        if (
          !Number.isFinite(number) ||
          (field.min !== undefined && number < field.min) ||
          (field.max !== undefined && number > field.max)
        ) {
          setSaved(false);
          setFailed(true);
          return;
        }
        values[field.name] = number;
        continue;
      }
      if (field.maxLength && field.maxLength > 0 && [...next].length > field.maxLength) {
        setSaved(false);
        setFailed(true);
        return;
      }
      if (field.type === "text" && field.pattern) {
        try {
          if (!new RegExp(field.pattern).test(next)) {
            setSaved(false);
            setFailed(true);
            return;
          }
        } catch {
          setSaved(false);
          setFailed(true);
          return;
        }
      }
      values[field.name] = next;
    }
    setBusy(true);
    setSaved(false);
    setFailed(false);
    try {
      if (effectiveScope !== "server" && effectiveScopeID) {
        await onSave(plugin.id, values, clear, effectiveScope, effectiveScopeID);
        await refreshScopedView();
      } else {
        await onSave(plugin.id, values, clear);
      }
      setSaved(true);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function resetOverride(fieldName: string) {
    if (effectiveScope === "server" || !effectiveScopeID || scopeLoadFailed || scopeLoading) return;
    setBusy(true);
    setSaved(false);
    setFailed(false);
    try {
      await onSave(plugin.id, {}, [fieldName], effectiveScope, effectiveScopeID);
      await refreshScopedView();
      setSaved(true);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Fieldset title="pluginConfigHeading" help="pluginConfigLead">
      {hasScopes && (
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <span className="console-control-label">{t("pluginConfigScopeLabel")}</span>
          <Select
            value={activeScopeKey}
            onValueChange={(nextScope) => {
              setSelectedScope(nextScope);
              setSaved(false);
              setFailed(false);
            }}
          >
            <SelectTrigger className="w-56" aria-label={t("pluginConfigScopeLabel")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="server">{t("pluginConfigScopeServer")}</SelectItem>
              {hasLibraryScopes && (
                <SelectGroup aria-label={t("pluginConfigScopeLibraries")}>
                  <div
                    aria-hidden="true"
                    className="px-2 py-1.5 text-xs font-medium text-muted-foreground"
                  >
                    {t("pluginConfigScopeLibraries")}
                  </div>
                  {boundLibraries.map((lib) => (
                    <SelectItem key={lib.id} value={`library:${lib.id}`}>
                      {lib.title}
                    </SelectItem>
                  ))}
                </SelectGroup>
              )}
              {hasProfileScopes && (
                <SelectGroup aria-label={t("pluginConfigScopeProfiles")}>
                  <div
                    aria-hidden="true"
                    className="px-2 py-1.5 text-xs font-medium text-muted-foreground"
                  >
                    {t("pluginConfigScopeProfiles")}
                  </div>
                  {profiles.map((profile) => (
                    <SelectItem key={profile.id} value={`profile:${profile.id}`}>
                      {profile.name}
                    </SelectItem>
                  ))}
                </SelectGroup>
              )}
            </SelectContent>
          </Select>
        </div>
      )}
      {scopeLoadFailed ? (
        <div className="space-y-3">
          <InlineAlert tone="danger">{t("pluginConfigScopeLoadFailed")}</InlineAlert>
          <div className="flex items-center justify-end gap-3">
            <Button type="button" size="sm" disabled>
              {t("pluginConfigSave")}
            </Button>
          </div>
        </div>
      ) : scopeLoading && activeFields.length === 0 ? (
        <Skeleton className="h-16 w-full" />
      ) : activeFields.length === 0 ? (
        <p className="console-control-help">{t("pluginConfigEmpty")}</p>
      ) : (
        <div className="space-y-3">
          {groupedStandard.map((group) => (
            <div key={group.name || "__default__"} className="space-y-2">
              {group.name && (
                <h4 className="m-0 text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                  {group.name}
                </h4>
              )}
              {group.items.map((field) => (
                <ConfigField
                  key={field.name}
                  field={field}
                  value={draft[field.name] ?? ""}
                  disabled={!plugin.active || scopeLoading || scopeLoadFailed}
                  isScoped={Boolean(effectiveScopeID)}
                  displayLocale={displayLocale}
                  onReset={
                    effectiveScopeID && field.overridden
                      ? () => void resetOverride(field.name)
                      : undefined
                  }
                  onChange={(v) => setDraft((current) => ({ ...current, [field.name]: v }))}
                />
              ))}
            </div>
          ))}
          {advancedFields.length > 0 && (
            <details className="rounded-lg border border-[var(--border-hairline)] px-3 py-2">
              <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
                {t("pluginConfigAdvancedGroup")}
              </summary>
              <div className="mt-2 space-y-2">
                {advancedFields.map((field) => (
                  <ConfigField
                    key={field.name}
                    field={field}
                    value={draft[field.name] ?? ""}
                    disabled={!plugin.active || scopeLoading || scopeLoadFailed}
                    isScoped={Boolean(effectiveScopeID)}
                    displayLocale={displayLocale}
                    onReset={
                      effectiveScopeID && field.overridden
                        ? () => void resetOverride(field.name)
                        : undefined
                    }
                    onChange={(v) => setDraft((current) => ({ ...current, [field.name]: v }))}
                  />
                ))}
              </div>
            </details>
          )}
          {!plugin.active && (
            <p className="console-control-help">{t("pluginConfigInactiveHelp")}</p>
          )}
          <div className="flex items-center justify-end gap-3">
            {saved && (
              <span
                role="status"
                className="text-xs text-[var(--state-success,var(--state-direct))]"
              >
                {t("pluginConfigSaved")}
              </span>
            )}
            {failed && (
              <span role="status" className="text-xs text-[var(--state-danger)]">
                {t("pluginConfigFailed")}
              </span>
            )}
            <Button
              type="button"
              size="sm"
              disabled={!plugin.active || busy || scopeLoading || scopeLoadFailed || !dirty}
              onClick={() => void save()}
            >
              {t("pluginConfigSave")}
            </Button>
          </div>
        </div>
      )}
    </Fieldset>
  );
}

// One typed config control: bool → Switch, enumerated (options) → Select,
// everything else → a text/number Input. Secrets never reach this surface
// (they ride the scraper-credential seam), so there is no password control.
function ConfigField({
  field,
  value,
  disabled,
  isScoped,
  displayLocale,
  onReset,
  onChange,
}: {
  field: PluginConfigFieldInfo;
  value: string;
  disabled: boolean;
  isScoped?: boolean;
  displayLocale: string;
  onReset?: () => void;
  onChange: (value: string) => void;
}) {
  const t = useT();
  const label = displayString(field.label, displayLocale) || field.name;
  const description = field.description ? displayString(field.description, displayLocale) : "";
  const rangeHint =
    field.type === "number" && field.min !== undefined && field.max !== undefined
      ? t("pluginConfigRange", { min: String(field.min), max: String(field.max) })
      : field.type === "number" && field.min !== undefined
        ? t("pluginConfigMin", { min: String(field.min) })
        : field.type === "number" && field.max !== undefined
          ? t("pluginConfigMax", { max: String(field.max) })
          : "";
  const helpParts = [
    description,
    field.required ? t("pluginConfigRequired") : "",
    rangeHint,
  ].filter(Boolean);
  const help = helpParts.join(" · ");

  let control: ReactNode;
  if (field.type === "flag") {
    control = (
      <Switch
        checked={value === "1" || value === "true"}
        disabled={disabled}
        onCheckedChange={(c) => onChange(c ? "1" : "0")}
        aria-label={label}
      />
    );
  } else if (field.options && field.options.length > 0) {
    const selectDefault = "__beamfall_default__";
    const selectValue = !field.required && value === "" ? selectDefault : value;
    control = (
      <Select
        value={selectValue}
        disabled={disabled}
        onValueChange={(v) => onChange(!field.required && v === selectDefault ? "" : v)}
      >
        <SelectTrigger className="w-48" aria-label={label}>
          <SelectValue placeholder={t("pluginConfigDefault")} />
        </SelectTrigger>
        <SelectContent>
          {!field.required && (
            <SelectItem value={selectDefault}>{t("pluginConfigDefault")}</SelectItem>
          )}
          {field.options.map((opt) => (
            <SelectItem key={opt.value} value={opt.value}>
              {displayString(opt.label, displayLocale) || opt.value}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    );
  } else {
    control = (
      <Input
        type={
          field.type === "number" || field.type === "date" || field.type === "url"
            ? field.type
            : "text"
        }
        value={value}
        disabled={disabled}
        min={field.type === "number" ? field.min : undefined}
        max={field.type === "number" ? field.max : undefined}
        maxLength={field.maxLength && field.maxLength > 0 ? field.maxLength : undefined}
        pattern={field.type === "text" && field.pattern ? field.pattern : undefined}
        placeholder={field.inheritedValue || field.default || ""}
        aria-label={label}
        className="w-48"
        onChange={(e) => onChange(e.target.value)}
      />
    );
  }

  return (
    <div className="console-control-row">
      <div className="min-w-0">
        <div className="console-control-label">
          {label}
          {field.required && <span className="ml-1 text-[var(--state-warning)]">*</span>}
          {isScoped && field.overridden && (
            <span className="ml-2 text-xs font-normal text-muted-foreground">
              {t("pluginConfigOverridden")}
            </span>
          )}
          {isScoped && !field.overridden && field.effectiveSource && (
            <span className="ml-2 text-xs font-normal text-muted-foreground">
              {t("pluginConfigInherited", { source: field.effectiveSource })}
            </span>
          )}
        </div>
        {help && <p className="console-control-help">{help}</p>}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {onReset && !disabled && (
          <Button type="button" size="sm" variant="ghost" onClick={onReset}>
            {t("pluginConfigResetOverride")}
          </Button>
        )}
        {control}
      </div>
    </div>
  );
}

function PermissionRow({
  permission,
  displayLocale,
}: {
  permission: PluginPermissionInfo;
  displayLocale: string;
}) {
  const t = useT();
  return (
    <div className="console-control-row">
      <div className="min-w-0">
        <div className="console-control-label">
          {displayString(permission.label, displayLocale) || permission.kind}{" "}
          <code className="font-mono text-xs text-muted-foreground">{permission.kind}</code>
        </div>
        {permission.description && (
          <p className="console-control-help">
            {displayString(permission.description, displayLocale)}
          </p>
        )}
      </div>
      <StatusChip tone={permission.highRisk ? "iris" : "neutral"}>
        {t(permission.highRisk ? "pluginPermissionHighRisk" : "pluginPermissionStandard")}
      </StatusChip>
    </div>
  );
}

const STATUS_TONES: Record<string, StatusTone> = {
  ok: "green",
  healthy: "green",
  enabled: "green",
  configured: "green",
  warn: "amber",
  degraded: "amber",
  missing: "amber",
  unavailable: "amber",
  error: "red",
  failed: "red",
  invalid: "red",
  unreadable: "red",
  incompatible: "red",
};

// PLUGIN_STATE_LABELS localizes the closed set of states Core reports in a
// plugin's status rows and its worker state (CORE-2222). A state outside the
// set is a plugin's own word and is shown as sent.
const PLUGIN_STATE_LABELS: Record<string, StringKey> = {
  ok: "pluginStatusOk",
  healthy: "pluginStatusOk",
  warn: "pluginStatusWarn",
  degraded: "pluginStatusWarn",
  error: "pluginStatusError",
  failed: "pluginStatusError",
  enabled: "pluginStateEnabled",
  disabled: "pluginStateDisabled",
  declared: "pluginStateDeclared",
  configured: "pluginStateConfigured",
  missing: "pluginStateMissing",
  invalid: "pluginStateInvalid",
  unreadable: "pluginStateUnreadable",
  unavailable: "pluginStateUnavailable",
  "not-required": "pluginStateNotRequired",
  incompatible: "pluginStateIncompatible",
  running: "pluginStateRunning",
  ready: "pluginStateReady",
  stopped: "pluginStateStopped",
  crashed: "pluginStateCrashed",
  "not-installed": "pluginStateNotInstalled",
};

function pluginStateLabel(state: string, t: ReturnType<typeof useT>): string {
  const key = PLUGIN_STATE_LABELS[state];
  return key ? t(key) : state;
}

function StatusRow({ status, displayLocale }: { status: PluginStatusInfo; displayLocale: string }) {
  const t = useT();
  const label = displayString(status.label, displayLocale) || status.id;
  return (
    <div className="console-control-row">
      <div className="min-w-0">
        <div className="console-control-label">{label}</div>
        {status.detail && <p className="console-control-help">{status.detail}</p>}
      </div>
      <StatusChip tone={STATUS_TONES[status.state] ?? "neutral"}>
        {pluginStateLabel(status.state, t)}
      </StatusChip>
    </div>
  );
}

const RISK_TONES: Record<string, StatusTone> = {
  info: "neutral",
  low: "neutral",
  medium: "amber",
  high: "red",
};

const RISK_LABELS: Record<
  string,
  "pluginRiskInfo" | "pluginRiskLow" | "pluginRiskMedium" | "pluginRiskHigh"
> = {
  info: "pluginRiskInfo",
  low: "pluginRiskLow",
  medium: "pluginRiskMedium",
  high: "pluginRiskHigh",
};

function buildActionInputs(
  inputFields: PluginConfigFieldInfo[],
  inputDraft: Record<string, string>,
): Record<string, unknown> | undefined | null {
  if (inputFields.length === 0) return undefined;
  const built: Record<string, unknown> = {};
  for (const field of inputFields) {
    const next = (inputDraft[field.name] ?? "").trim();
    if (next === "") {
      if (field.required && !field.default) {
        return null;
      }
      continue;
    }
    if (field.type === "flag") {
      built[field.name] = next === "1" || next === "true";
      continue;
    }
    if (field.type === "number") {
      const number = Number(next);
      if (
        !Number.isFinite(number) ||
        (field.min !== undefined && number < field.min) ||
        (field.max !== undefined && number > field.max)
      ) {
        return null;
      }
      built[field.name] = number;
      continue;
    }
    if (field.maxLength && field.maxLength > 0 && [...next].length > field.maxLength) {
      return null;
    }
    if (field.type === "text" && field.pattern) {
      try {
        if (!new RegExp(field.pattern).test(next)) {
          return null;
        }
      } catch {
        return null;
      }
    }
    built[field.name] = next;
  }
  return built;
}

// ActionRow renders one server-declared Action Descriptor as a trusted control.
// High-risk actions route through the confirm dialog (HARD invariant #6).
function ActionRow({
  pluginID,
  action,
  permissions,
  active,
  displayLocale,
  onRun,
}: {
  pluginID: string;
  action: PluginActionDescriptor;
  permissions: PluginPermissionInfo[];
  active: boolean;
  displayLocale: string;
  onRun: (pluginID: string, actionID: string, inputs?: Record<string, unknown>) => Promise<void>;
}) {
  const t = useT();
  const [notice, setNotice] = useState(false);
  const [ran, setRan] = useState(false);
  const [inputError, setInputError] = useState(false);
  const [pending, setPending] = useState(false);
  const inputFields = useMemo(() => action.inputFields ?? [], [action.inputFields]);
  const initialInputs = useMemo(() => fieldValues(inputFields), [inputFields]);
  const [inputDraft, setInputDraft] = useState<Record<string, string>>(initialInputs);
  const initialKey = useMemo(() => JSON.stringify(initialInputs), [initialInputs]);
  const [seenKey, setSeenKey] = useState(initialKey);
  if (seenKey !== initialKey) {
    setSeenKey(initialKey);
    setInputDraft(initialInputs);
  }

  const label = displayString(action.label, displayLocale) || action.id;
  const confirmText = action.confirmation ? displayString(action.confirmation, displayLocale) : "";
  const tone = RISK_TONES[action.risk] ?? "neutral";
  const riskLabel = RISK_LABELS[action.risk];
  // Name each required permission by the label the plugin declares for it,
  // falling back to the kind when the plugin declares none (CORE-2222).
  const perms = useMemo(
    () =>
      (action.requiredPermissions ?? []).map((kind) => {
        const declared = permissions.find((perm) => perm.kind === kind);
        return (declared && displayString(declared.label, displayLocale)) || kind;
      }),
    [action.requiredPermissions, permissions, displayLocale],
  );
  const highRisk = action.risk === "high";
  const needsConfirm = highRisk || confirmText !== "";
  const validatedInputs = useMemo(
    () => buildActionInputs(inputFields, inputDraft),
    [inputFields, inputDraft],
  );

  function validateBeforeConfirm(): boolean {
    if (validatedInputs === null) {
      setInputError(true);
      setNotice(false);
      return false;
    }
    setInputError(false);
    return true;
  }

  async function run() {
    if (validatedInputs === null) {
      setInputError(true);
      setNotice(false);
      return;
    }

    setPending(true);
    setInputError(false);
    setNotice(false);
    setRan(false);
    try {
      await onRun(pluginID, action.id, validatedInputs);
      setRan(true);
    } catch {
      setNotice(true);
    } finally {
      setPending(false);
    }
  }

  return (
    <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-2.5">
      <div className="console-control-row">
        <div className="min-w-0">
          <div className="console-control-label">{label}</div>
          {perms.length > 0 && (
            <p className="console-control-help">
              {t("pluginActionRequires", { permissions: perms.join(", ") })}
            </p>
          )}
          {inputError && <InlineAlert tone="danger">{t("pluginActionInvalidInputs")}</InlineAlert>}
          {notice && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("pluginActionUnavailable")}
            </p>
          )}
          {ran && (
            <p role="status" className="text-xs text-muted-foreground">
              {t("pluginActionRan")}
            </p>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <StatusChip tone={tone}>{riskLabel ? t(riskLabel) : action.risk}</StatusChip>
          {needsConfirm ? (
            <ConfirmButton
              size="sm"
              variant={highRisk ? "destructive" : "outline"}
              label={t("pluginActionRun")}
              confirm="pluginActionConfirmTitle"
              disabled={!active || pending}
              onBeforeOpen={validateBeforeConfirm}
              onConfirm={() => void run()}
            >
              {confirmText || undefined}
            </ConfirmButton>
          ) : (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!active || pending}
              onClick={() => void run()}
            >
              {t("pluginActionRun")}
            </Button>
          )}
        </div>
      </div>
      {inputFields.length > 0 && (
        <div className="space-y-2 border-t border-[var(--border-hairline)] pt-2">
          {inputFields.map((field) => (
            <ConfigField
              key={field.name}
              field={field}
              value={inputDraft[field.name] ?? ""}
              disabled={!active || pending}
              displayLocale={displayLocale}
              onChange={(v) => {
                setInputError(false);
                setNotice(false);
                setRan(false);
                setInputDraft((current) => ({ ...current, [field.name]: v }));
              }}
            />
          ))}
        </div>
      )}
    </div>
  );
}

// fieldValues seeds the config edit buffer from the persisted value, falling
// back to the declared default so the control shows the effective value.
function fieldValues(fields: PluginConfigFieldInfo[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const field of fields) {
    out[field.name] = field.value ?? field.default ?? "";
  }
  return out;
}

type PluginWorkerGrant = {
  kind: string;
  highRisk: boolean;
  approved: boolean;
  boundProfileID?: string | null;
  allLibraries: boolean;
};

type PluginWorkerUpdateSource = {
  kind: string;
  location: string;
  pinKind: string;
  pin: string;
  signingKey?: string;
  signature?: string;
};

type PluginWorkerInfo = {
  pluginID: string;
  version?: string | null;
  artifactSHA256?: string | null;
  state: string;
  lastError?: string | null;
  installed: boolean;
  grants: PluginWorkerGrant[];
  outboundOrigins?: PluginOutboundOriginInfo[];
  localOutboundOrigins?: string[];
  updateSource?: PluginWorkerUpdateSource | null;
  lifecycleActions: string[];
};

const WORKER_FIELDS =
  "pluginID version artifactSHA256 state lastError installed grants { kind highRisk approved boundProfileID allLibraries } outboundOrigins { origin approved } localOutboundOrigins updateSource { kind location pinKind pin } lifecycleActions";

const PLUGIN_WORKER_QUERY = `query PluginWorker($pluginID: String!) { pluginWorker(pluginID: $pluginID) { ${WORKER_FIELDS} } }`;

const APPROVE_PLUGIN_PERMISSION_MUTATION = `mutation ApprovePluginPermission($pluginID: String!, $kind: String!, $approved: Boolean!, $allLibraries: Boolean, $boundProfileID: String) { approvePluginPermission(pluginID: $pluginID, kind: $kind, approved: $approved, allLibraries: $allLibraries, boundProfileID: $boundProfileID) { ${WORKER_FIELDS} } }`;

const SET_PLUGIN_OUTBOUND_ORIGIN_MUTATION = `mutation SetPluginOutboundOrigin($pluginID: String!, $origin: String!, $approved: Boolean!) { setPluginOutboundOrigin(pluginID: $pluginID, origin: $origin, approved: $approved) { ${WORKER_FIELDS} } }`;

const SET_PLUGIN_LOCAL_OUTBOUND_ORIGIN_MUTATION = `mutation SetPluginLocalOutboundOrigin($pluginID: String!, $origin: String!, $approved: Boolean!) { setPluginLocalOutboundOrigin(pluginID: $pluginID, origin: $origin, approved: $approved) { ${WORKER_FIELDS} } }`;

const SET_PLUGIN_UPDATE_SOURCE_MUTATION = `mutation SetPluginUpdateSource($pluginID: String!, $kind: String!, $location: String!, $pinKind: String!, $pin: String!, $signingKey: String, $signature: String) { setPluginUpdateSource(pluginID: $pluginID, kind: $kind, location: $location, pinKind: $pinKind, pin: $pin, signingKey: $signingKey, signature: $signature) { ${WORKER_FIELDS} } }`;

const RUN_PLUGIN_LIFECYCLE_MUTATION = `mutation RunPluginLifecycle($pluginID: String!, $action: String!) { runPluginLifecycleAction(pluginID: $pluginID, action: $action) { ${WORKER_FIELDS} } }`;

function workerStateTone(state: string): StatusTone {
  if (state === "running" || state === "ready") return "green";
  if (state === "failed" || state === "crashed") return "red";
  if (state === "disabled" || state === "stopped") return "amber";
  return "neutral";
}

function PluginWorkerPanel({ pluginID }: { pluginID: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [actionFailed, setActionFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [worker, setWorker] = useState<PluginWorkerInfo | null>(null);
  const [sourceKind, setSourceKind] = useState("url");
  const [sourceLocation, setSourceLocation] = useState("");
  const [pinKind, setPinKind] = useState("hash");
  const [pinValue, setPinValue] = useState("");
  const [signingKey, setSigningKey] = useState("");
  const [signature, setSignature] = useState("");
  const [localOriginInput, setLocalOriginInput] = useState("");

  function applyWorker(next: PluginWorkerInfo) {
    setWorker(next);
    setSourceKind(next.updateSource?.kind || "url");
    setSourceLocation(next.updateSource?.location || "");
    setPinKind(next.updateSource?.pinKind || "hash");
    setPinValue(next.updateSource?.pin || "");
    if (next.updateSource?.signingKey !== undefined) {
      setSigningKey(next.updateSource.signingKey);
    }
    if (next.updateSource?.signature !== undefined) {
      setSignature(next.updateSource.signature);
    }
  }

  async function loadWorker() {
    setLoading(true);
    setLoadFailed(false);
    try {
      const res = await graphql<{ pluginWorker: PluginWorkerInfo }>(PLUGIN_WORKER_QUERY, {
        pluginID,
      });
      applyWorker(res.pluginWorker);
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }

  function toggleOpen() {
    const next = !open;
    setOpen(next);
    if (next && !worker && !loading) {
      void loadWorker();
    }
  }

  async function saveGrant(
    kind: string,
    approved: boolean,
    allLibraries: boolean,
    boundProfileID: string,
  ) {
    setBusy(true);
    setActionFailed(false);
    try {
      const res = await graphql<{ approvePluginPermission: PluginWorkerInfo }>(
        APPROVE_PLUGIN_PERMISSION_MUTATION,
        {
          pluginID,
          kind,
          approved,
          allLibraries,
          boundProfileID: allLibraries ? "" : boundProfileID.trim(),
        },
      );
      applyWorker(res.approvePluginPermission);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function saveOutboundOrigin(origin: string, approved: boolean) {
    setBusy(true);
    setActionFailed(false);
    try {
      const res = await graphql<{ setPluginOutboundOrigin: PluginWorkerInfo }>(
        SET_PLUGIN_OUTBOUND_ORIGIN_MUTATION,
        { pluginID, origin, approved },
      );
      applyWorker(res.setPluginOutboundOrigin);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function saveLocalOutboundOrigin(origin: string, approved: boolean) {
    const normalized = origin.trim();
    if (!normalized) return;
    setBusy(true);
    setActionFailed(false);
    try {
      const res = await graphql<{ setPluginLocalOutboundOrigin: PluginWorkerInfo }>(
        SET_PLUGIN_LOCAL_OUTBOUND_ORIGIN_MUTATION,
        { pluginID, origin: normalized, approved },
      );
      applyWorker(res.setPluginLocalOutboundOrigin);
      if (approved) {
        setLocalOriginInput("");
      }
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function saveUpdateSource() {
    setBusy(true);
    setActionFailed(false);
    try {
      const vars: Record<string, unknown> = {
        pluginID,
        kind: sourceKind,
        location: sourceLocation.trim(),
        pinKind,
        pin: pinValue.trim(),
      };
      if (pinKind === "signing-key") {
        vars.signingKey = signingKey.trim();
        vars.signature = signature.trim();
      }
      const res = await graphql<{ setPluginUpdateSource: PluginWorkerInfo }>(
        SET_PLUGIN_UPDATE_SOURCE_MUTATION,
        vars,
      );
      applyWorker(res.setPluginUpdateSource);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function runLifecycle(
    action:
      | "check-update"
      | "stage-update"
      | "apply-update"
      | "restart-worker"
      | "test-connection"
      | "disable",
  ) {
    setBusy(true);
    setActionFailed(false);
    try {
      const res = await graphql<{ runPluginLifecycleAction: PluginWorkerInfo }>(
        RUN_PLUGIN_LIFECYCLE_MUTATION,
        { pluginID, action },
      );
      applyWorker(res.runPluginLifecycleAction);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  const outboundOrigins = worker?.outboundOrigins ?? [];
  const localOutboundOrigins = worker?.localOutboundOrigins ?? [];
  const advertisedActions = new Set(worker?.lifecycleActions ?? []);
  const missingSigningMaterial =
    pinKind === "signing-key" && (!signingKey.trim() || !signature.trim());

  return (
    <Fieldset title="pluginWorkerHeading">
      <div className="space-y-3">
        <div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            aria-expanded={open}
            onClick={toggleOpen}
          >
            {t("pluginWorkerToggle")}
          </Button>
        </div>

        {open && (
          <div className="space-y-4">
            {loading && <p className="console-control-help">{t("pluginWorkerLoading")}</p>}
            {loadFailed && <InlineAlert tone="danger">{t("pluginWorkerError")}</InlineAlert>}
            {!loading && !loadFailed && worker && !worker.installed && (
              <p className="console-control-help">{t("pluginWorkerUnavailable")}</p>
            )}
            {!loading && !loadFailed && worker && worker.installed && (
              <>
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <span>{t("pluginWorkerState")}:</span>
                  <StatusChip tone={workerStateTone(worker.state)}>
                    {pluginStateLabel(worker.state, t)}
                  </StatusChip>
                  {worker.version && (
                    <span className="text-muted-foreground">
                      {t("pluginWorkerVersion")}: {worker.version}
                    </span>
                  )}
                </div>
                {worker.lastError && <InlineAlert tone="danger">{worker.lastError}</InlineAlert>}

                <div className="space-y-2">
                  <div className="console-control-label">{t("pluginWorkerGrantsHeading")}</div>
                  {worker.grants.length === 0 ? (
                    <p className="console-control-help">{t("pluginWorkerGrantsEmpty")}</p>
                  ) : (
                    worker.grants.map((grant) => (
                      <WorkerGrantRow
                        key={grant.kind}
                        grant={grant}
                        busy={busy}
                        onSave={saveGrant}
                      />
                    ))
                  )}
                </div>

                <div className="space-y-2 border-t border-[var(--border-hairline)] pt-3">
                  <div className="console-control-label">{t("pluginWorkerOutboundHeading")}</div>
                  {outboundOrigins.length === 0 ? (
                    <p className="console-control-help">{t("pluginWorkerOutboundEmpty")}</p>
                  ) : (
                    outboundOrigins.map((entry) => (
                      <div
                        key={entry.origin}
                        className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] px-2.5 py-2 text-xs"
                      >
                        <span className="break-all font-mono">{entry.origin}</span>
                        <Switch
                          aria-label={entry.origin}
                          checked={entry.approved}
                          disabled={busy}
                          onCheckedChange={(approved) =>
                            void saveOutboundOrigin(entry.origin, approved)
                          }
                        />
                      </div>
                    ))
                  )}
                </div>

                <div className="space-y-2 border-t border-[var(--border-hairline)] pt-3">
                  <div className="console-control-label">
                    {t("pluginWorkerLocalOutboundHeading")}
                  </div>
                  <p className="console-control-help">{t("pluginWorkerLocalOutboundHelp")}</p>
                  <div className="flex flex-wrap gap-2">
                    <Input
                      aria-label={t("pluginWorkerLocalOutboundHeading")}
                      placeholder={t("pluginWorkerLocalOutboundPlaceholder")}
                      value={localOriginInput}
                      onChange={(e) => setLocalOriginInput(e.target.value)}
                      className="min-w-48 flex-1"
                    />
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy || !localOriginInput.trim()}
                      onClick={() => void saveLocalOutboundOrigin(localOriginInput, true)}
                    >
                      {t("pluginWorkerLocalOutboundApprove")}
                    </Button>
                  </div>
                  {localOutboundOrigins.length === 0 ? (
                    <p className="console-control-help">{t("pluginWorkerLocalOutboundEmpty")}</p>
                  ) : (
                    localOutboundOrigins.map((origin) => (
                      <div
                        key={origin}
                        className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] px-2.5 py-2 text-xs"
                      >
                        <span className="break-all font-mono">{origin}</span>
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busy}
                          onClick={() => void saveLocalOutboundOrigin(origin, false)}
                        >
                          {t("pluginWorkerLocalOutboundRevoke")}
                        </Button>
                      </div>
                    ))
                  )}
                </div>
              </>
            )}

            {!loading && !loadFailed && worker && (
              <div className="space-y-2 border-t border-[var(--border-hairline)] pt-3">
                <div className="console-control-label">{t("pluginWorkerUpdateHeading")}</div>
                <div className="grid gap-2 sm:grid-cols-2">
                  <label className="space-y-1 text-xs">
                    <span className="block text-muted-foreground">
                      {t("pluginWorkerUpdateKind")}
                    </span>
                    <NativeSelect
                      aria-label={t("pluginWorkerUpdateKind")}
                      size="sm"
                      value={sourceKind}
                      onChange={(e) => setSourceKind(e.target.value)}
                      className="w-full text-xs"
                    >
                      <option value="url">{t("pluginWorkerUpdateKindUrl")}</option>
                      <option value="folder">{t("pluginWorkerUpdateKindFolder")}</option>
                    </NativeSelect>
                  </label>
                  <label className="space-y-1 text-xs">
                    <span className="block text-muted-foreground">
                      {t("pluginWorkerUpdateLocation")}
                    </span>
                    <Input
                      aria-label={t("pluginWorkerUpdateLocation")}
                      value={sourceLocation}
                      onChange={(e) => setSourceLocation(e.target.value)}
                    />
                  </label>
                  <label className="space-y-1 text-xs">
                    <span className="block text-muted-foreground">
                      {t("pluginWorkerUpdatePinKind")}
                    </span>
                    <NativeSelect
                      aria-label={t("pluginWorkerUpdatePinKind")}
                      size="sm"
                      value={pinKind}
                      onChange={(e) => setPinKind(e.target.value)}
                      className="w-full text-xs"
                    >
                      <option value="hash">{t("pluginWorkerUpdatePinKindHash")}</option>
                      <option value="signing-key">
                        {t("pluginWorkerUpdatePinKindSigningKey")}
                      </option>
                    </NativeSelect>
                  </label>
                  <label className="space-y-1 text-xs">
                    <span className="block text-muted-foreground">
                      {t("pluginWorkerUpdatePin")}
                    </span>
                    <Input
                      aria-label={t("pluginWorkerUpdatePin")}
                      value={pinValue}
                      onChange={(e) => setPinValue(e.target.value)}
                    />
                  </label>
                  {pinKind === "signing-key" && (
                    <>
                      <label className="space-y-1 text-xs">
                        <span className="block text-muted-foreground">
                          {t("pluginWorkerSigningKey")}
                        </span>
                        <Input
                          aria-label={t("pluginWorkerSigningKey")}
                          value={signingKey}
                          onChange={(e) => setSigningKey(e.target.value)}
                        />
                      </label>
                      <label className="space-y-1 text-xs">
                        <span className="block text-muted-foreground">
                          {t("pluginWorkerSignature")}
                        </span>
                        <Input
                          aria-label={t("pluginWorkerSignature")}
                          value={signature}
                          onChange={(e) => setSignature(e.target.value)}
                        />
                      </label>
                    </>
                  )}
                </div>
                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={
                      busy || !sourceLocation.trim() || !pinValue.trim() || missingSigningMaterial
                    }
                    onClick={() => void saveUpdateSource()}
                  >
                    {t("pluginWorkerUpdateSave")}
                  </Button>
                  {advertisedActions.has("check-update") && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("check-update")}
                    >
                      {t("pluginWorkerCheckUpdate")}
                    </Button>
                  )}
                  {advertisedActions.has("stage-update") && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("stage-update")}
                    >
                      {t("pluginWorkerStageUpdate")}
                    </Button>
                  )}
                  {advertisedActions.has("apply-update") && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("apply-update")}
                    >
                      {t("pluginWorkerApplyUpdate")}
                    </Button>
                  )}
                  {worker.installed && advertisedActions.has("restart-worker") && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("restart-worker")}
                    >
                      {t("pluginWorkerRestart")}
                    </Button>
                  )}
                  {advertisedActions.has("test-connection") && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("test-connection")}
                    >
                      {t("pluginWorkerTestConnection")}
                    </Button>
                  )}
                  {worker.installed && advertisedActions.has("disable") && (
                    <ConfirmButton
                      size="sm"
                      variant="destructive"
                      label={t("pluginWorkerDisable")}
                      confirm="pluginWorkerDisableConfirm"
                      disabled={busy}
                      onConfirm={() => runLifecycle("disable")}
                    />
                  )}
                </div>
              </div>
            )}
            {actionFailed && (
              <InlineAlert tone="danger">{t("pluginWorkerActionFailed")}</InlineAlert>
            )}
          </div>
        )}
      </div>
    </Fieldset>
  );
}

function WorkerGrantRow({
  grant,
  busy,
  onSave,
}: {
  grant: PluginWorkerGrant;
  busy: boolean;
  onSave: (
    kind: string,
    approved: boolean,
    allLibraries: boolean,
    boundProfileID: string,
  ) => Promise<void>;
}) {
  const t = useT();
  const [approved, setApproved] = useState(grant.approved);
  const [allLibraries, setAllLibraries] = useState(grant.allLibraries);
  const [boundProfileID, setBoundProfileID] = useState(grant.boundProfileID ?? "");

  return (
    <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="text-xs font-medium">{grant.kind}</span>
          <StatusChip tone={grant.approved ? "green" : "amber"}>
            {grant.approved ? t("pluginWorkerGrantApproved") : t("pluginWorkerGrantPending")}
          </StatusChip>
        </div>
        <div className="flex items-center gap-2">
          <Switch aria-label={grant.kind} checked={approved} onCheckedChange={setApproved} />
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void onSave(grant.kind, approved, allLibraries, boundProfileID)}
          >
            {t("pluginWorkerGrantSave")}
          </Button>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-3 text-xs">
        <label className="flex items-center gap-1.5">
          <Checkbox
            checked={allLibraries}
            onCheckedChange={(checked) => {
              const next = checked === true;
              setAllLibraries(next);
              if (next) setBoundProfileID("");
            }}
          />
          <span>{t("pluginWorkerGrantAllLibraries")}</span>
        </label>
        <Input
          aria-label={`${grant.kind} ${t("pluginWorkerGrantProfileID")}`}
          placeholder={t("pluginWorkerGrantProfileID")}
          value={boundProfileID}
          onChange={(e) => {
            const next = e.target.value;
            setBoundProfileID(next);
            if (next.trim() !== "") setAllLibraries(false);
          }}
          className="h-7 max-w-48 text-xs"
        />
      </div>
    </div>
  );
}

function parseRegistryPublicKeys(raw: string): PluginRegistrySourceInput["publicKeys"] | undefined {
  const parts = raw
    .split(/[\n,]/)
    .map((part) => part.trim())
    .filter(Boolean);
  if (parts.length === 0) return undefined;
  const out: NonNullable<PluginRegistryKeyInfo[]> = [];
  for (const part of parts) {
    const eq = part.indexOf("=");
    if (eq <= 0 || eq === part.length - 1) return undefined;
    const kid = part.slice(0, eq).trim();
    const publicKey = part.slice(eq + 1).trim();
    if (!kid || !publicKey) return undefined;
    out.push({ kid, publicKey });
  }
  return out;
}

function toRegistrySourceInput(reg: PluginRegistrySourceInfo): PluginRegistrySourceInput {
  return {
    id: reg.id,
    name: reg.name,
    baseURL: reg.baseURL,
    catalogURL: reg.catalogURL,
    revocationsURL: reg.revocationsURL,
    publicKeys: reg.publicKeys,
    authorKeys: reg.authorKeys,
    checksVersion: reg.checksVersion,
    allowThirdParty: reg.allowThirdParty,
    allowUnsigned: reg.allowUnsigned,
    allowLocal: reg.allowLocal,
    enabled: reg.enabled,
  };
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const exp = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / 1024 ** exp;
  const text = exp === 0 ? String(value) : value.toFixed(1);
  return `${text} ${units[exp]}`;
}

function readBlobArrayBuffer(blob: Blob): Promise<ArrayBuffer> {
  if (typeof blob.arrayBuffer === "function") {
    return blob.arrayBuffer();
  }
  return new Promise<ArrayBuffer>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result as ArrayBuffer);
    reader.onerror = () => reject(reader.error ?? new Error("file read failed"));
    reader.readAsArrayBuffer(blob);
  });
}

export function bytesToBase64(bytes: Uint8Array): string {
  // Process in 3-byte-aligned chunks without argument spreading (`...`) so
  // multi-MB .bfp uploads cannot overflow call-stack argument limits.
  const chunkSize = 0x6000;
  const parts: string[] = [];
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const end = Math.min(i + chunkSize, bytes.length);
    let binary = "";
    for (let j = i; j < end; j++) {
      binary += String.fromCharCode(bytes[j]);
    }
    parts.push(btoa(binary));
  }
  return parts.join("");
}

// registryHostLabel returns the host[:port] of a source URL, or "" when it does
// not parse; Fetch keys uses it to pre-fill the display name.
function registryHostLabel(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return "";
  }
}

// registryIDFromHost turns a host into a short source ID such as
// "plugins-example-com".
function registryIDFromHost(host: string): string {
  return host
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 64);
}

// Browse and install from registries, manage registries, offline mode,
// sideloads and rollbacks. Rendered by the Plugin store page (PluginStore.tsx).
export function PluginAddonCatalogPanel({ onChanged }: { onChanged?: () => void }) {
  const t = useT();
  const [registryConfig, setRegistryConfig] = useState<PluginRegistryConfigInfo | null>(null);
  const [catalog, setCatalog] = useState<PluginCatalogResultInfo | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [applying, setApplying] = useState(false);
  const [hotReloadNotice, setHotReloadNotice] = useState<PluginHotReloadResultInfo | null>(null);
  const [actionFailed, setActionFailed] = useState(false);
  const [newID, setNewID] = useState("");
  const [newName, setNewName] = useState("");
  const [newURL, setNewURL] = useState("");
  const [newKey, setNewKey] = useState("");
  const [newAuthorKey, setNewAuthorKey] = useState("");
  const [newAllowThirdParty, setNewAllowThirdParty] = useState(false);
  const [newAllowUnsigned, setNewAllowUnsigned] = useState(false);
  const [newAllowLocal, setNewAllowLocal] = useState(false);
  const [fetchingKeys, setFetchingKeys] = useState(false);
  const [fetchKeysError, setFetchKeysError] = useState<string | null>(null);
  const [artifact, setArtifact] = useState("");
  const [envelope, setEnvelope] = useState("");
  const [sideloadFile, setSideloadFile] = useState<{ name: string; size: number } | null>(null);
  const [sideloadFileError, setSideloadFileError] = useState<"empty" | "read" | null>(null);
  const sideloadInputRef = useRef<HTMLInputElement | null>(null);

  async function loadAll(
    refreshCatalog: boolean,
    signal?: AbortSignal,
  ): Promise<{ regs: PluginRegistryConfigInfo; cat: PluginCatalogResultInfo } | null> {
    setLoading(true);
    try {
      const [regs, cat] = await Promise.all([
        fetchPluginRegistries(signal),
        fetchPluginCatalog({ refresh: refreshCatalog }, signal),
      ]);
      if (signal?.aborted) return null;
      setRegistryConfig(regs);
      setCatalog(cat);
      setActionFailed(false);
      return { regs, cat };
    } catch {
      if (!signal?.aborted) {
        // A successful install may already have staged a change.
        setCatalog(null);
        setActionFailed(true);
      }
      return null;
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    void (async () => {
      const first = await loadAll(false, controller.signal);
      // A source with nothing cached yet (just added, or never refreshed) would
      // otherwise show an empty store until Refresh is pressed: fetch it now.
      if (
        first &&
        !first.regs.offlineMode &&
        (first.regs.registries ?? []).length > 0 &&
        (first.cat.entries ?? []).length === 0
      ) {
        await loadAll(true, controller.signal);
      }
    })();
    return () => controller.abort();
  }, []);

  async function runCatalogMutation(fn: () => Promise<unknown>, clearSideload = false) {
    setBusy(true);
    setActionFailed(false);
    setHotReloadNotice(null);
    try {
      await fn();
      if (clearSideload) {
        setArtifact("");
        setEnvelope("");
        setSideloadFile(null);
        setSideloadFileError(null);
        if (sideloadInputRef.current) sideloadInputRef.current.value = "";
      }
      await loadAll(false);
      onChanged?.();
    } catch {
      setActionFailed(true);
      throw new Error("plugin catalog operation failed");
    } finally {
      setBusy(false);
    }
  }

  async function toggleOfflineMode(offlineMode: boolean) {
    setBusy(true);
    setActionFailed(false);
    try {
      const next = await setPluginRegistries({ offlineMode });
      setRegistryConfig(next);
      await loadAll(false);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function discoverRegistryKeys() {
    const url = newURL.trim();
    if (!url) return;
    setFetchingKeys(true);
    setFetchKeysError(null);
    try {
      const keys = newAllowLocal
        ? await fetchPluginRegistryKeys(url, undefined, true)
        : await fetchPluginRegistryKeys(url);
      if (keys.length === 0) {
        setFetchKeysError(t("pluginCatalogFetchKeysEmpty"));
        return;
      }
      setNewKey(keys.map((k) => `${k.kid}=${k.publicKey}`).join("\n"));
      const host = registryHostLabel(url);
      if (host) {
        if (!newID.trim()) setNewID(registryIDFromHost(host));
        if (!newName.trim()) setNewName(host);
      }
    } catch {
      setFetchKeysError(t("pluginCatalogFetchKeysFailed"));
    } finally {
      setFetchingKeys(false);
    }
  }

  async function handleSideloadFile(file: File | undefined) {
    if (!file) return;
    setSideloadFileError(null);
    if (file.size === 0) {
      setArtifact("");
      setSideloadFile(null);
      setSideloadFileError("empty");
      return;
    }
    try {
      const bytes = new Uint8Array(await readBlobArrayBuffer(file));
      if (bytes.length === 0) {
        setArtifact("");
        setSideloadFile(null);
        setSideloadFileError("empty");
        return;
      }
      const lowerName = file.name.toLowerCase();
      const isZipHeader =
        bytes.length >= 4 &&
        bytes[0] === 0x50 &&
        bytes[1] === 0x4b &&
        bytes[2] === 0x03 &&
        bytes[3] === 0x04;
      const isBfp =
        lowerName.endsWith(".bfp") ||
        file.type === "application/zip" ||
        file.type === "application/x-zip-compressed" ||
        isZipHeader;
      const nextArtifact = isBfp
        ? bytesToBase64(bytes)
        : new TextDecoder("utf-8", { fatal: true }).decode(bytes);
      if (nextArtifact.trim() === "") {
        setArtifact("");
        setSideloadFile(null);
        setSideloadFileError("empty");
        return;
      }
      setArtifact(nextArtifact);
      setSideloadFile({ name: file.name, size: file.size });
    } catch {
      setArtifact("");
      setSideloadFile(null);
      setSideloadFileError("read");
    }
  }

  async function addRegistry() {
    const id = newID.trim();
    const baseURL = newURL.trim();
    if (!id || !baseURL) return;
    const entry: PluginRegistrySourceInput = {
      id,
      name: newName.trim() || id,
      baseURL,
      publicKeys: parseRegistryPublicKeys(newKey),
      authorKeys: parseRegistryPublicKeys(newAuthorKey),
      allowThirdParty: newAllowThirdParty,
      allowUnsigned: newAllowUnsigned,
      allowLocal: newAllowLocal,
      enabled: true,
    };
    const existing = (registryConfig?.registries ?? [])
      .filter((r) => r.id !== id)
      .map(toRegistrySourceInput);
    setBusy(true);
    setActionFailed(false);
    try {
      const saved = await setPluginRegistries({ registries: [...existing, entry] });
      setRegistryConfig(saved);
      setNewID("");
      setNewName("");
      setNewURL("");
      setNewKey("");
      setNewAuthorKey("");
      setNewAllowThirdParty(false);
      setNewAllowUnsigned(false);
      setNewAllowLocal(false);
      setFetchKeysError(null);
      await loadAll(true);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function removeRegistry(id: string) {
    const next = (registryConfig?.registries ?? [])
      .filter((r) => r.id !== id)
      .map(toRegistrySourceInput);
    setBusy(true);
    setActionFailed(false);
    try {
      const saved = await setPluginRegistries({ registries: next });
      setRegistryConfig(saved);
      await loadAll(false);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function installEntry(entry: PluginCatalogEntryInfo, confirm?: boolean) {
    setBusy(true);
    setActionFailed(false);
    setHotReloadNotice(null);
    try {
      await installPluginFromCatalog(entry.pluginID, {
        registryID: entry.registryID,
        version: entry.version,
        ...(confirm !== undefined ? { confirm } : {}),
      });
      await loadAll(false);
      onChanged?.();
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function applyNow() {
    setBusy(true);
    setApplying(true);
    setActionFailed(false);
    setHotReloadNotice(null);
    try {
      const result = await applyStagedPlugins();
      setHotReloadNotice(result);
      await loadAll(false);
      onChanged?.();
    } catch {
      setActionFailed(true);
    } finally {
      setApplying(false);
      setBusy(false);
    }
  }

  const registries = registryConfig?.registries ?? [];
  const entries = catalog?.entries ?? [];
  const historyCount = registryConfig?.historyCount ?? 0;
  const registryNames = new Map(registries.map((r) => [r.id, r.name || r.id]));
  const fetchedKIDs = newKey
    .split("\n")
    .map((line) => line.split("=")[0]?.trim() ?? "")
    .filter((kid) => kid.length > 0);

  return (
    <section className={`${CARD} p-4`} aria-label={t("pluginCatalogHeading")}>
      <Fieldset title="pluginCatalogHeading" help="pluginCatalogLead">
        <div className="space-y-4">
          <p className="m-0 text-xs text-muted-foreground">{t("pluginCatalogMobileNotice")}</p>
          {registryConfig?.pendingRestart && (
            <div
              role="status"
              className="rounded-lg border border-[var(--state-warning)]/45 bg-[var(--state-warning)]/10 px-3 py-2 text-xs"
            >
              {t("pluginCatalogPendingRestart")}
            </div>
          )}
          {hotReloadNotice && (
            <div
              role="status"
              className="rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2 text-xs"
            >
              <p className="m-0 font-medium">{t("pluginCatalogHotReloadApplied")}</p>
              {(
                [
                  ["pluginStoreHotReloadStarted", hotReloadNotice.loaded],
                  ["pluginStoreHotReloadRestarted", hotReloadNotice.reloaded],
                  ["pluginStoreHotReloadStopped", hotReloadNotice.unloaded],
                ] as const
              ).map(([key, ids]) =>
                (ids ?? []).length > 0 ? (
                  <p key={key} className="m-0 text-muted-foreground">
                    {t(key, { plugins: (ids ?? []).join(", ") })}
                  </p>
                ) : null,
              )}
              {hotReloadNotice.pendingRestart && (
                <p className="m-0 text-muted-foreground">{t("pluginStoreHotReloadPending")}</p>
              )}
            </div>
          )}
          {catalog?.stale && (
            <div
              role="status"
              className="rounded-lg border border-[var(--border-hairline)] px-3 py-2 text-xs text-muted-foreground"
            >
              {t("pluginCatalogStale")}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex items-center gap-2 text-xs font-medium">
              <Switch
                aria-label={t("pluginCatalogOfflineMode")}
                checked={registryConfig?.offlineMode ?? false}
                disabled={busy || loading}
                onCheckedChange={(checked) => void toggleOfflineMode(checked)}
              />
              <span>{t("pluginCatalogOfflineMode")}</span>
            </label>
            <div className="flex flex-wrap items-center gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy || loading}
                onClick={() => void loadAll(true)}
              >
                {t("pluginCatalogRefresh")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant={registryConfig?.pendingRestart ? "default" : "outline"}
                disabled={busy || loading || applying}
                onClick={() => void applyNow()}
              >
                {t(applying ? "pluginCatalogApplying" : "pluginCatalogApplyNow")}
              </Button>
              {historyCount > 0 && (
                <ConfirmButton
                  size="sm"
                  variant="outline"
                  label={t("pluginCatalogRollback", { count: historyCount })}
                  confirm="pluginCatalogRollbackConfirm"
                  disabled={busy}
                  onConfirm={() => runCatalogMutation(() => rollbackPlugin(true))}
                />
              )}
            </div>
          </div>

          {registries.length > 0 && (
            <div className="space-y-2">
              {registries.map((reg) => (
                <div
                  key={reg.id}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] px-3 py-2 text-xs"
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2 font-medium">
                      <span>
                        {reg.name} <span className="text-muted-foreground">({reg.id})</span>
                      </span>
                      {reg.official !== undefined && (
                        <StatusChip tone={reg.official ? "green" : "amber"}>
                          {t(
                            reg.official
                              ? "pluginCatalogOfficialBadge"
                              : "pluginCatalogCommunityBadge",
                          )}
                        </StatusChip>
                      )}
                    </div>
                    <div className="break-all text-muted-foreground">{reg.baseURL}</div>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    aria-label={`${t("pluginCatalogRemoveRegistry")} ${reg.id}`}
                    disabled={busy}
                    onClick={() => void removeRegistry(reg.id)}
                  >
                    {t("pluginCatalogRemoveRegistry")}
                  </Button>
                </div>
              ))}
            </div>
          )}

          <div className="space-y-2 rounded-lg border border-[var(--border-hairline)] p-3">
            <div className="console-control-label">{t("pluginStoreAddSourceHeading")}</div>
            <div className="flex gap-2">
              <Input
                aria-label={t("pluginCatalogRegistryURL")}
                placeholder={t("pluginStoreSourceURLPlaceholder")}
                value={newURL}
                onChange={(e) => {
                  setNewURL(e.target.value);
                  setFetchKeysError(null);
                }}
                className="min-w-0 flex-1"
              />
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-10 shrink-0"
                disabled={busy || fetchingKeys || newURL.trim().length === 0}
                onClick={() => void discoverRegistryKeys()}
              >
                {t(fetchingKeys ? "pluginCatalogFetchingKeys" : "pluginCatalogFetchKeys")}
              </Button>
            </div>
            {fetchKeysError && <InlineAlert tone="danger">{fetchKeysError}</InlineAlert>}
            {fetchedKIDs.length > 0 && (
              <p role="status" className="m-0 text-xs text-muted-foreground">
                {t("pluginStoreKeysFound", { kids: fetchedKIDs.join(", ") })}
              </p>
            )}
            {newURL.trim().length > 0 && (
              <div className="grid gap-2 sm:grid-cols-2">
                <Input
                  aria-label={t("pluginCatalogRegistryName")}
                  placeholder={t("pluginCatalogRegistryName")}
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                />
                <Input
                  aria-label={t("pluginCatalogRegistryID")}
                  placeholder={t("pluginCatalogRegistryID")}
                  value={newID}
                  onChange={(e) => setNewID(e.target.value)}
                />
              </div>
            )}
            <details className="text-xs">
              <summary className="cursor-pointer font-medium text-muted-foreground">
                {t("pluginStoreSourceAdvanced")}
              </summary>
              <div className="mt-2 grid gap-2">
                <Textarea
                  aria-label={t("pluginCatalogRegistryKey")}
                  placeholder={t("pluginCatalogRegistryKey")}
                  value={newKey}
                  rows={2}
                  className="min-h-10"
                  onChange={(e) => setNewKey(e.target.value)}
                />
                <Input
                  aria-label={t("pluginCatalogAuthorKey")}
                  placeholder={t("pluginCatalogAuthorKey")}
                  value={newAuthorKey}
                  onChange={(e) => setNewAuthorKey(e.target.value)}
                />
                <label className="flex items-center gap-1.5">
                  <Checkbox
                    checked={newAllowUnsigned}
                    onCheckedChange={(checked) => setNewAllowUnsigned(checked === true)}
                  />
                  <span>{t("pluginCatalogAllowUnsigned")}</span>
                </label>
                <label className="flex items-center gap-1.5">
                  <Checkbox
                    checked={newAllowLocal}
                    onCheckedChange={(checked) => setNewAllowLocal(checked === true)}
                  />
                  <span>{t("pluginCatalogAllowLocal")}</span>
                </label>
              </div>
            </details>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <label className="flex items-center gap-1.5 text-xs">
                <Checkbox
                  checked={newAllowThirdParty}
                  onCheckedChange={(checked) => setNewAllowThirdParty(checked === true)}
                />
                <span>{t("pluginCatalogAllowThirdParty")}</span>
              </label>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy || !newID.trim() || !newURL.trim()}
                onClick={() => void addRegistry()}
              >
                {t("pluginCatalogAddRegistry")}
              </Button>
            </div>
          </div>

          {loading ? (
            <p className="console-control-help">{t("pluginCatalogLoading")}</p>
          ) : entries.length === 0 ? (
            !actionFailed && (
              <p className="console-control-help">
                {t(registries.length === 0 ? "pluginStoreNoRegistries" : "pluginStoreEmpty")}
              </p>
            )
          ) : (
            <div className="space-y-2 border-t border-[var(--border-hairline)] pt-3">
              {entries.map((entry) => (
                <div
                  key={`${entry.registryID}:${entry.pluginID}:${entry.version}`}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] px-3 py-2 text-xs"
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{entry.pluginID}</span>
                      <span className="text-muted-foreground">{entry.version}</span>
                      {entry.official !== undefined && (
                        <StatusChip tone={entry.official ? "green" : "amber"}>
                          {t(
                            entry.official
                              ? "pluginCatalogOfficialBadge"
                              : "pluginCatalogCommunityBadge",
                          )}
                        </StatusChip>
                      )}
                      {entry.installed && (
                        <StatusChip tone="green">
                          {t("pluginCatalogInstalled", {
                            version: entry.installedVersion || entry.version,
                          })}
                        </StatusChip>
                      )}
                      {entry.staged && (
                        <StatusChip tone="amber">{t("pluginCatalogStaged")}</StatusChip>
                      )}
                    </div>
                    <div className="text-muted-foreground">
                      {registryNames.get(entry.registryID) ?? entry.registryID} · {entry.license}
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    {!entry.installed &&
                      !entry.staged &&
                      (entry.official === false ? (
                        <ConfirmButton
                          size="sm"
                          variant="outline"
                          label={t("pluginCatalogInstall")}
                          confirm="pluginCatalogInstallUnsignedConfirm"
                          disabled={busy}
                          actionLabel={t("pluginCatalogInstall")}
                          onConfirm={() =>
                            runCatalogMutation(() =>
                              installPluginFromCatalog(entry.pluginID, {
                                registryID: entry.registryID,
                                version: entry.version,
                                confirm: true,
                              }),
                            )
                          }
                        >
                          {t("pluginStoreInstallThirdPartyBody", {
                            plugin: entry.pluginID,
                            source: registryNames.get(entry.registryID) ?? entry.registryID,
                          })}
                        </ConfirmButton>
                      ) : (
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          disabled={busy}
                          onClick={() => void installEntry(entry)}
                        >
                          {t("pluginCatalogInstall")}
                        </Button>
                      ))}
                    {entry.updateAvailable && (
                      <Button
                        type="button"
                        size="sm"
                        disabled={busy || loading}
                        onClick={() => void installEntry(entry)}
                      >
                        {t("pluginCatalogUpdate")}
                      </Button>
                    )}
                    {(entry.installed || entry.staged) && (
                      <ConfirmButton
                        size="sm"
                        variant="destructive"
                        label={t("pluginCatalogRemoveDynamic")}
                        confirm="pluginCatalogRemoveConfirm"
                        disabled={busy}
                        onConfirm={() =>
                          runCatalogMutation(() => removeInstalledPlugin(entry.pluginID, true))
                        }
                      >
                        {t("pluginStoreRemoveBody", { plugin: entry.pluginID })}
                      </ConfirmButton>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}

          <details className="border-t border-[var(--border-hairline)] pt-3">
            <summary className="cursor-pointer text-xs font-medium text-muted-foreground">
              {t("pluginStoreDeveloperHeading")}
            </summary>
            <div className="mt-2 space-y-2">
              <div className="console-control-label">{t("pluginCatalogSideloadHeading")}</div>
              <div className="flex flex-wrap items-center gap-2">
                <input
                  ref={sideloadInputRef}
                  type="file"
                  accept=".bfp,.json,application/zip,application/json"
                  className="sr-only"
                  tabIndex={-1}
                  aria-label={t("pluginCatalogSideloadFile")}
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    e.target.value = "";
                    void handleSideloadFile(file);
                  }}
                />
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() => sideloadInputRef.current?.click()}
                >
                  {t("pluginCatalogSideloadFile")}
                </Button>
                {sideloadFile && (
                  <span className="text-xs text-muted-foreground">
                    {t("pluginCatalogSideloadSelected", {
                      name: sideloadFile.name,
                      size: formatBytes(sideloadFile.size),
                    })}
                  </span>
                )}
                {sideloadFileError && (
                  <InlineAlert tone="danger" className="w-full">
                    {t(
                      sideloadFileError === "empty"
                        ? "pluginCatalogSideloadEmpty"
                        : "pluginCatalogSideloadReadFailed",
                    )}
                  </InlineAlert>
                )}
              </div>
              <div className="grid gap-2 sm:grid-cols-2">
                <Input
                  aria-label={t("pluginCatalogSideloadArtifact")}
                  placeholder={t("pluginCatalogSideloadArtifact")}
                  value={artifact}
                  onChange={(e) => {
                    setArtifact(e.target.value);
                    setSideloadFile(null);
                    setSideloadFileError(null);
                  }}
                />
                <Input
                  aria-label={t("pluginCatalogSideloadEnvelope")}
                  placeholder={t("pluginCatalogSideloadEnvelope")}
                  value={envelope}
                  onChange={(e) => setEnvelope(e.target.value)}
                />
              </div>
              <ConfirmButton
                size="sm"
                variant="outline"
                label={t("pluginCatalogSideloadAction")}
                confirm="pluginCatalogSideloadConfirm"
                disabled={busy || !artifact.trim()}
                onConfirm={() =>
                  runCatalogMutation(
                    () => sideloadPlugin(artifact.trim(), true, envelope.trim() || undefined),
                    true,
                  )
                }
              />
            </div>
          </details>

          {actionFailed && (
            <InlineAlert tone="danger">{t("pluginCatalogActionFailed")}</InlineAlert>
          )}
        </div>
      </Fieldset>
    </section>
  );
}

function diagnosticLogTone(level: string): StatusTone {
  switch (level.toLowerCase()) {
    case "error":
      return "red";
    case "warn":
    case "warning":
      return "amber";
    case "info":
      return "cyan";
    default:
      return "neutral";
  }
}

function formatLatencyMS(value: number): string {
  if (!Number.isFinite(value) || value < 0) return "0 ms";
  return `${value.toFixed(value >= 10 ? 0 : 1)} ms`;
}

function PluginDiagnosticsPanel() {
  const t = useT();
  const [items, setItems] = useState<PluginDiagnosticsInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);

  async function load(signal?: AbortSignal) {
    setLoading(true);
    setLoadFailed(false);
    try {
      const list = await pluginDiagnostics(undefined, signal);
      if (signal?.aborted) return;
      setItems(list);
    } catch {
      if (!signal?.aborted) {
        setLoadFailed(true);
      }
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
      }
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, []);

  return (
    <section className={`${CARD} p-4`} aria-label={t("pluginDiagnosticsHeading")}>
      <Fieldset title="pluginDiagnosticsHeading">
        <div className="space-y-4">
          <div className="flex justify-end">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={loading}
              onClick={() => void load()}
            >
              {t("pluginDiagnosticsRefresh")}
            </Button>
          </div>

          {loading && items.length === 0 ? (
            <p className="console-control-help">{t("pluginDiagnosticsLoading")}</p>
          ) : loadFailed ? (
            <InlineAlert tone="danger">{t("pluginDiagnosticsLoadFailed")}</InlineAlert>
          ) : items.length === 0 ? (
            <p className="console-control-help">{t("pluginDiagnosticsEmpty")}</p>
          ) : (
            <div className="space-y-3">
              {items.map((diag) => {
                const capabilities = diag.capabilities ?? [];
                const logs = diag.recentLogs ?? [];
                const hostOpsTotal =
                  diag.outboundCalls +
                  diag.stateOps +
                  diag.extensionCalls +
                  diag.catalogOps +
                  diag.playbackOps;
                return (
                  <div
                    key={diag.pluginID}
                    className="space-y-2.5 rounded-lg border border-[var(--border-hairline)] p-3 text-xs"
                  >
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold">{diag.pluginID}</span>
                        <StatusChip tone="cyan" dot={false}>
                          {diag.runtime}
                        </StatusChip>
                        {diag.version && (
                          <span className="text-muted-foreground">{diag.version}</span>
                        )}
                      </div>
                      {capabilities.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1">
                          {capabilities.map((cap) => (
                            <StatusChip key={cap} tone="neutral" dot={false}>
                              {cap}
                            </StatusChip>
                          ))}
                        </div>
                      )}
                    </div>

                    <div className="grid gap-2 sm:grid-cols-4">
                      <div>
                        <span className="text-muted-foreground">
                          {t("pluginDiagnosticsCalls")}:{" "}
                        </span>
                        <span className="font-mono">{diag.callCount}</span>
                      </div>
                      <div>
                        <span className="text-muted-foreground">
                          {t("pluginDiagnosticsErrors")}:{" "}
                        </span>
                        <span
                          className={cn(
                            "font-mono",
                            diag.errorCount > 0 && "text-[var(--state-danger)]",
                          )}
                        >
                          {diag.errorCount}
                        </span>
                      </div>
                      <div>
                        <span className="text-muted-foreground">
                          {t("pluginDiagnosticsLatency")}:{" "}
                        </span>
                        <span className="font-mono">
                          {formatLatencyMS(diag.avgLatencyMS)} /{" "}
                          {formatLatencyMS(diag.p95LatencyMS)}
                        </span>
                      </div>
                      <div>
                        <span className="text-muted-foreground">
                          {t("pluginDiagnosticsHostOps")}:{" "}
                        </span>
                        <span className="font-mono">{hostOpsTotal}</span>
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-3 text-xs text-muted-foreground">
                      <span>outbound: {diag.outboundCalls}</span>
                      <span>state: {diag.stateOps}</span>
                      <span>extension: {diag.extensionCalls}</span>
                      <span>catalog: {diag.catalogOps}</span>
                      <span>playback: {diag.playbackOps}</span>
                    </div>

                    {diag.lastError && <InlineAlert tone="danger">{diag.lastError}</InlineAlert>}

                    <div className="space-y-1.5 border-t border-[var(--border-hairline)] pt-2">
                      <div className="font-medium text-muted-foreground">
                        {t("pluginDiagnosticsRecentLogs")}
                      </div>
                      {logs.length === 0 ? (
                        <p className="m-0 text-muted-foreground">{t("pluginDiagnosticsNoLogs")}</p>
                      ) : (
                        <ul className="m-0 list-none space-y-1 p-0">
                          {logs.map((entry, idx) => (
                            <li
                              key={`${entry.timestamp}-${idx}`}
                              className="flex flex-wrap items-baseline gap-2 font-mono text-xs"
                            >
                              <span className="text-muted-foreground">{entry.timestamp}</span>
                              <StatusChip tone={diagnosticLogTone(entry.level)} dot={false}>
                                {entry.level}
                              </StatusChip>
                              <span className="break-all">{entry.message}</span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </Fieldset>
    </section>
  );
}

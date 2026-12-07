import { ChevronDown } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import {
  EmptyState,
  ErrorState,
  Fieldset,
  StatusChip,
  type StatusTone,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Advanced, useShowAdvanced } from "@/lib/advancedSettings";
import { graphql } from "@/lib/api";
import { displayString } from "@/lib/display";
import {
  fetchConsoleConfig,
  fetchLibraries,
  type PluginActionDescriptor,
  type PluginActivationInfo,
  type PluginConfigFieldInfo,
  type PluginPermissionInfo,
  type PluginStatusInfo,
  setPluginActive,
  setPluginConfig,
  uninstallPluginData,
} from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { groupProviderKeys, keyNeededForLibraries, libraryPluginIDs } from "@/lib/providerKeys";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { ConfirmButton } from "../ConfirmButton";
import { ProviderKeyRow } from "../ProviderKeys";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// ponytail: mirror the compiled bundle list until the wire exposes installability.
const BUILT_IN_PLUGIN_IDS = new Set([
  "filmtv",
  "adult",
  "music",
  "podcasts",
  "photos",
  "audiobook",
  "familyarchive",
]);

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

// Plugins (ADR-0013 / ADR-0003, CORE-1115): one compact card per installed
// plugin. The header carries activation and standing; provider keys (scraper
// credentials grouped by AuthRef) sit directly under it so a missing key is
// never buried; everything else lives behind a Details toggle.
export function Plugins() {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const previousPlugins = useRef<PluginWithStanding[]>([]);
  const { data, loading, failed, refresh, replace } = useAsync((signal) =>
    fetchConsoleConfigWithStanding(signal, previousPlugins.current),
  );
  // "Key needed" is for plugins some Library uses (CORE-2311).
  const libraries = useAsync(fetchLibraries);
  const libraryPlugins = useMemo(() => libraryPluginIDs(libraries.data), [libraries.data]);
  const [actionFailed, setActionFailed] = useState(false);
  const plugins = data?.plugins ?? [];
  useEffect(() => {
    previousPlugins.current = plugins;
  }, [plugins]);
  const pluginStandingUnavailable = data?.pluginStandingUnavailable ?? false;
  const hasUnrecognizedTrust = plugins.some((plugin) => plugin.trustState === "Unrecognized");

  async function publishMutation(
    mutation: () => Promise<Awaited<ReturnType<typeof fetchConsoleConfig>>>,
  ) {
    await replace(async (signal) => addPluginStanding(await mutation(), plugins, signal));
  }

  async function toggle(pluginID: string, active: boolean) {
    await publishMutation(() => setPluginActive(pluginID, active));
  }

  async function saveConfig(pluginID: string, values: Record<string, unknown>, clear: string[]) {
    await publishMutation(() => setPluginConfig(pluginID, values, clear));
  }

  async function uninstall(pluginID: string) {
    await publishMutation(() => uninstallPluginData(pluginID));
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

  async function runAction(pluginID: string, actionID: string) {
    await graphql(
      'mutation RunPluginAction($pluginID: String!, $actionID: String!) { runPluginLifecycleAction(pluginID: $pluginID, action: "run-action", actionID: $actionID) { pluginID } }',
      { pluginID, actionID },
    );
    await refresh();
  }

  return (
    <Section heading="consoleConfigPlugins">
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
    </Section>
  );
}

const CARD =
  "rounded-[var(--radius-surface)] border border-[var(--border-subtle)] bg-[var(--bg-surface)]";

function PluginCard({
  plugin,
  displayLocale,
  libraryPlugins,
  onToggle,
  onCredential,
  onSaveConfig,
  onRunAction,
  onUninstall,
}: {
  plugin: PluginWithStanding;
  displayLocale: string;
  libraryPlugins: Set<string> | null;
  onToggle: (active: boolean) => Promise<void>;
  onCredential: (action: () => Promise<unknown>) => Promise<boolean>;
  onSaveConfig: (
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
  ) => Promise<void>;
  onRunAction: (pluginID: string, actionID: string) => Promise<void>;
  onUninstall: () => Promise<void>;
}) {
  const t = useT();
  const showAdvanced = useShowAdvanced();
  const [expanded, setExpanded] = useState(false);
  const name = displayString(plugin.displayName, displayLocale);
  const builtIn = BUILT_IN_PLUGIN_IDS.has(plugin.id);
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
          <div title={builtIn ? t("pluginBuiltInCannotDisable") : undefined}>
            <Switch
              checked={plugin.active}
              disabled={builtIn}
              onCheckedChange={builtIn ? undefined : (c) => void onToggle(c)}
              aria-label={name}
            />
          </div>
        </div>
      </div>

      {keys.length > 0 && (
        <div className="border-t border-[var(--border-subtle)] px-4 pt-3">
          <h3 className="m-0 text-sm font-semibold">{t("pluginKeysHeading")}</h3>
          {missingKey && (
            <p className="m-0 mt-1 text-dense leading-snug text-muted-foreground">
              {t("pluginKeysLead")}
            </p>
          )}
          <div className="divide-y divide-[var(--border-subtle)]">
            {keys.map((key) => (
              <ProviderKeyRow key={key.authRef} providerKey={key} onCredential={onCredential} />
            ))}
          </div>
        </div>
      )}

      {/* Collapsed Details stay mounted and hidden, so closing them keeps an
          unsaved config draft instead of restoring the saved values. */}
      <div
        id={detailsID}
        hidden={!expanded}
        className="space-y-4 border-t border-[var(--border-subtle)] px-4 py-4"
      >
        {plugin.controlPolicy && (
          <p className="m-0 text-[12px] text-muted-foreground">
            {t("pluginControlPolicy", { policy: plugin.controlPolicy })}
          </p>
        )}
        <PluginDetail
          plugin={plugin}
          displayLocale={displayLocale}
          onSaveConfig={onSaveConfig}
          onRunAction={onRunAction}
        />
        <Advanced>
          <PluginWorkerPanel pluginID={plugin.id} />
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
  onSaveConfig,
  onRunAction,
}: {
  plugin: PluginActivationInfo;
  displayLocale: string;
  onSaveConfig: (
    pluginID: string,
    values: Record<string, unknown>,
    clear: string[],
  ) => Promise<void>;
  onRunAction: (pluginID: string, actionID: string) => Promise<void>;
}) {
  const t = useT();
  const showAdvanced = useShowAdvanced();
  const config = plugin.config ?? [];
  const permissions = plugin.permissions ?? [];
  const status = plugin.status ?? [];
  const actions = plugin.actions ?? [];

  const hasDeclarations =
    config.length > 0 || permissions.length > 0 || status.length > 0 || actions.length > 0;
  if (!hasDeclarations) return null;

  // Normal shows the config and status a plugin declares; the permission
  // inventory and actions are Advanced, and Advanced also shows empty blocks.
  return (
    <>
      {(showAdvanced || config.length > 0) && (
        <PluginConfigEditor
          plugin={plugin}
          fields={config}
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

      {showAdvanced && (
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
  displayLocale,
  onSave,
}: {
  plugin: PluginActivationInfo;
  fields: PluginConfigFieldInfo[];
  displayLocale: string;
  onSave: (pluginID: string, values: Record<string, unknown>, clear: string[]) => Promise<void>;
}) {
  const t = useT();
  const initial = useMemo(() => fieldValues(fields), [fields]);
  const [draft, setDraft] = useState<Record<string, string>>(initial);
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  const [failed, setFailed] = useState(false);

  // Re-seed the buffer whenever the server truth changes (e.g. after a save
  // folds the fresh config back in).
  const initialKey = JSON.stringify(initial);
  const [seenKey, setSeenKey] = useState(initialKey);
  if (seenKey !== initialKey) {
    setSeenKey(initialKey);
    setDraft(initial);
  }

  const dirty = fields.some((f) => (draft[f.name] ?? "") !== (initial[f.name] ?? ""));

  async function save() {
    const values: Record<string, unknown> = {};
    const clear: string[] = [];
    for (const field of fields) {
      const next = (draft[field.name] ?? "").trim();
      const prev = (initial[field.name] ?? "").trim();
      if (next === prev) continue;
      if (next === "") {
        if (field.required && !field.default) {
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
        if (!Number.isFinite(number)) {
          setSaved(false);
          setFailed(true);
          return;
        }
        values[field.name] = number;
        continue;
      }
      values[field.name] = next;
    }
    setBusy(true);
    setSaved(false);
    setFailed(false);
    try {
      await onSave(plugin.id, values, clear);
      setSaved(true);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Fieldset title="pluginConfigHeading" help="pluginConfigLead">
      {fields.length === 0 ? (
        <p className="console-control-help">{t("pluginConfigEmpty")}</p>
      ) : (
        <div className="space-y-3">
          {fields.map((field) => (
            <ConfigField
              key={field.name}
              field={field}
              value={draft[field.name] ?? ""}
              disabled={!plugin.active}
              displayLocale={displayLocale}
              onChange={(v) => setDraft((current) => ({ ...current, [field.name]: v }))}
            />
          ))}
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
              disabled={!plugin.active || busy || !dirty}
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
  displayLocale,
  onChange,
}: {
  field: PluginConfigFieldInfo;
  value: string;
  disabled: boolean;
  displayLocale: string;
  onChange: (value: string) => void;
}) {
  const t = useT();
  const label = displayString(field.label, displayLocale) || field.name;
  const help = field.required ? t("pluginConfigRequired") : undefined;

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
    control = (
      <Select value={value} disabled={disabled} onValueChange={(v) => onChange(v)}>
        <SelectTrigger className="w-48" aria-label={label}>
          <SelectValue placeholder={t("pluginConfigDefault")} />
        </SelectTrigger>
        <SelectContent>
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
        placeholder={field.default || ""}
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
        </div>
        {help && <p className="console-control-help">{help}</p>}
      </div>
      <div className="flex shrink-0 items-center gap-2">{control}</div>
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
  warn: "amber",
  degraded: "amber",
  error: "red",
  failed: "red",
};

function StatusRow({ status, displayLocale }: { status: PluginStatusInfo; displayLocale: string }) {
  const label = displayString(status.label, displayLocale) || status.id;
  return (
    <div className="console-control-row">
      <div className="min-w-0">
        <div className="console-control-label">{label}</div>
        {status.detail && <p className="console-control-help">{status.detail}</p>}
      </div>
      <StatusChip tone={STATUS_TONES[status.state] ?? "neutral"}>{status.state}</StatusChip>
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

// ActionRow renders one server-declared Action Descriptor as a trusted control.
// High-risk actions route through the confirm dialog (HARD invariant #6).
function ActionRow({
  pluginID,
  action,
  active,
  displayLocale,
  onRun,
}: {
  pluginID: string;
  action: PluginActionDescriptor;
  active: boolean;
  displayLocale: string;
  onRun: (pluginID: string, actionID: string) => Promise<void>;
}) {
  const t = useT();
  const [notice, setNotice] = useState(false);
  const [pending, setPending] = useState(false);
  const label = displayString(action.label, displayLocale) || action.id;
  const tone = RISK_TONES[action.risk] ?? "neutral";
  const riskLabel = RISK_LABELS[action.risk];
  const perms = action.requiredPermissions ?? [];
  const highRisk = action.risk === "high";

  async function run() {
    setPending(true);
    setNotice(false);
    try {
      await onRun(pluginID, action.id);
    } catch {
      setNotice(true);
    } finally {
      setPending(false);
    }
  }

  return (
    <div className="console-control-row">
      <div className="min-w-0">
        <div className="console-control-label">{label}</div>
        {perms.length > 0 && (
          <p className="console-control-help">
            {t("pluginActionRequires", { permissions: perms.join(", ") })}
          </p>
        )}
        {notice && (
          <p role="status" className="text-xs text-muted-foreground">
            {t("pluginActionUnavailable")}
          </p>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <StatusChip tone={tone}>{riskLabel ? t(riskLabel) : action.risk}</StatusChip>
        {highRisk ? (
          <ConfirmButton
            size="sm"
            variant="destructive"
            label={t("pluginActionRun")}
            confirm={action.confirmation ? "pluginActionRun" : "pluginActionUnavailable"}
            disabled={!active || pending}
            onConfirm={() => void run()}
          />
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
};

type PluginWorkerInfo = {
  pluginID: string;
  version?: string | null;
  artifactSHA256?: string | null;
  state: string;
  lastError?: string | null;
  installed: boolean;
  grants: PluginWorkerGrant[];
  updateSource?: PluginWorkerUpdateSource | null;
  lifecycleActions: string[];
};

const WORKER_FIELDS =
  "pluginID version artifactSHA256 state lastError installed grants { kind highRisk approved boundProfileID allLibraries } updateSource { kind location pinKind pin } lifecycleActions";

const PLUGIN_WORKER_QUERY = `query PluginWorker($pluginID: String!) { pluginWorker(pluginID: $pluginID) { ${WORKER_FIELDS} } }`;

const APPROVE_PLUGIN_PERMISSION_MUTATION = `mutation ApprovePluginPermission($pluginID: String!, $kind: String!, $approved: Boolean!, $allLibraries: Boolean, $boundProfileID: String) { approvePluginPermission(pluginID: $pluginID, kind: $kind, approved: $approved, allLibraries: $allLibraries, boundProfileID: $boundProfileID) { ${WORKER_FIELDS} } }`;

const SET_PLUGIN_UPDATE_SOURCE_MUTATION = `mutation SetPluginUpdateSource($pluginID: String!, $kind: String!, $location: String!, $pinKind: String!, $pin: String!) { setPluginUpdateSource(pluginID: $pluginID, kind: $kind, location: $location, pinKind: $pinKind, pin: $pin) { ${WORKER_FIELDS} } }`;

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

  function applyWorker(next: PluginWorkerInfo) {
    setWorker(next);
    setSourceKind(next.updateSource?.kind || "url");
    setSourceLocation(next.updateSource?.location || "");
    setPinKind(next.updateSource?.pinKind || "hash");
    setPinValue(next.updateSource?.pin || "");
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

  async function saveUpdateSource() {
    setBusy(true);
    setActionFailed(false);
    try {
      const res = await graphql<{ setPluginUpdateSource: PluginWorkerInfo }>(
        SET_PLUGIN_UPDATE_SOURCE_MUTATION,
        {
          pluginID,
          kind: sourceKind,
          location: sourceLocation.trim(),
          pinKind,
          pin: pinValue.trim(),
        },
      );
      applyWorker(res.setPluginUpdateSource);
    } catch {
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function runLifecycle(action: "apply-update" | "disable") {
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
            {loadFailed && (
              <p role="alert" className="text-xs text-[var(--state-danger)]">
                {t("pluginWorkerError")}
              </p>
            )}
            {!loading && !loadFailed && worker && !worker.installed && (
              <p className="console-control-help">{t("pluginWorkerUnavailable")}</p>
            )}
            {!loading && !loadFailed && worker && worker.installed && (
              <>
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <span>{t("pluginWorkerState")}:</span>
                  <StatusChip tone={workerStateTone(worker.state)}>{worker.state}</StatusChip>
                  {worker.version && (
                    <span className="text-muted-foreground">
                      {t("pluginWorkerVersion")}: {worker.version}
                    </span>
                  )}
                </div>
                {worker.lastError && (
                  <p role="alert" className="m-0 text-xs text-[var(--state-danger)]">
                    {worker.lastError}
                  </p>
                )}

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

                <div className="space-y-2 border-t border-[var(--border-subtle)] pt-3">
                  <div className="console-control-label">{t("pluginWorkerUpdateHeading")}</div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    <label className="space-y-1 text-xs">
                      <span className="block text-muted-foreground">
                        {t("pluginWorkerUpdateKind")}
                      </span>
                      <select
                        aria-label={t("pluginWorkerUpdateKind")}
                        value={sourceKind}
                        onChange={(e) => setSourceKind(e.target.value)}
                        className="h-8 w-full rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 text-xs"
                      >
                        <option value="url">url</option>
                        <option value="folder">folder</option>
                      </select>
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
                      <select
                        aria-label={t("pluginWorkerUpdatePinKind")}
                        value={pinKind}
                        onChange={(e) => setPinKind(e.target.value)}
                        className="h-8 w-full rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-2 text-xs"
                      >
                        <option value="hash">hash</option>
                        <option value="signing-key">signing-key</option>
                      </select>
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
                  </div>
                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy || !sourceLocation.trim() || !pinValue.trim()}
                      onClick={() => void saveUpdateSource()}
                    >
                      {t("pluginWorkerUpdateSave")}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy}
                      onClick={() => void runLifecycle("apply-update")}
                    >
                      {t("pluginWorkerApplyUpdate")}
                    </Button>
                    <ConfirmButton
                      size="sm"
                      variant="destructive"
                      label={t("pluginWorkerDisable")}
                      confirm="pluginWorkerDisableConfirm"
                      disabled={busy}
                      onConfirm={() => runLifecycle("disable")}
                    />
                  </div>
                </div>
              </>
            )}
            {actionFailed && (
              <p role="alert" className="m-0 text-xs text-[var(--state-danger)]">
                {t("pluginWorkerActionFailed")}
              </p>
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
    <div className="space-y-2 rounded-lg border border-[var(--border-subtle)] p-2.5">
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
          <input
            type="checkbox"
            checked={allLibraries}
            onChange={(e) => {
              const next = e.target.checked;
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

import type { PluginCredentialHelpInfo, PluginScraperInfo } from "@/lib/graphql/types";

/** One AuthRef-scoped scraper credential, presented as a "provider key". */
export interface ProviderKey {
  authRef: string;
  /** Human label from the plugin's scraper display names; "" when it declares none. */
  label: string;
  /** Endpoint hosts the key is sent to. */
  hosts: string[];
  required: boolean;
  /** The owner's own extra key, sent beside the provider's main key. */
  personal?: boolean;
  status: string;
  error?: string;
  pluginIDs: string[];
  /** Plugin-declared credential name and sign-up link, if any (CORE-1127). */
  credentialHelp?: PluginCredentialHelpInfo;
}

// Drop a trailing parenthetical qualifier: "TMDB (Movies)" -> "TMDB".
function stripQualifier(name: string): string {
  return name.replace(/\s*\([^()]*\)\s*$/, "").trim();
}

/**
 * Label a credential from the scrapers that share it. Core knows no provider
 * names, so the label comes from plugin data: the shared base of the scraper
 * display names. Empty when none is declared: the AuthRef is an internal ref,
 * never shown (CORE-2190), so the UI supplies a localized generic name.
 */
export function providerKeyLabel(names: string[]): string {
  const bases = names.map(stripQualifier).filter(Boolean);
  if (bases.length === 0) return "";
  if (bases.every((base) => base === bases[0])) return bases[0];
  let prefix = bases[0];
  for (const base of bases.slice(1)) {
    while (prefix && !base.startsWith(prefix)) prefix = prefix.slice(0, -1);
  }
  prefix = prefix.replace(/[\s\-–—:/(]+$/, "").trim();
  return prefix.length >= 2 ? prefix : bases[0];
}

function endpointHost(endpoint: string): string {
  try {
    return new URL(endpoint).host || endpoint;
  } catch {
    return endpoint;
  }
}

interface KeyRow {
  authRef: string;
  displayName: string;
  endpoint: string;
  required: boolean;
  personal: boolean;
  status: string;
  error?: string;
  pluginID: string;
  credentialHelp?: PluginCredentialHelpInfo;
}

/** Group scrapers (and their personal clientAuth keys) by AuthRef, keeping first-seen order. */
export function groupProviderKeys(scrapers: PluginScraperInfo[]): ProviderKey[] {
  const grouped = new Map<string, KeyRow[]>();
  const push = (row: KeyRow) => {
    const rows = grouped.get(row.authRef) ?? [];
    rows.push(row);
    grouped.set(row.authRef, rows);
  };
  for (const scraper of scrapers) {
    if (scraper.authRef) {
      push({
        authRef: scraper.authRef,
        displayName: scraper.displayName || "",
        endpoint: scraper.endpoint,
        required: scraper.credentialRequired,
        personal: false,
        status: scraper.credentialStatus || "unavailable",
        error: scraper.credentialError,
        pluginID: scraper.pluginID,
        credentialHelp: scraper.credentialHelp,
      });
    }
    const client = scraper.clientAuth;
    if (client?.authRef) {
      push({
        authRef: client.authRef,
        displayName: scraper.displayName || "",
        endpoint: scraper.endpoint,
        required: false,
        personal: true,
        status: client.credentialStatus || "unavailable",
        pluginID: scraper.pluginID,
        credentialHelp: client.credentialHelp ?? undefined,
      });
    }
  }
  return [...grouped.entries()].map(([authRef, rows]) => ({
    authRef,
    label: providerKeyLabel(rows.map((row) => row.displayName)),
    hosts: [...new Set(rows.map((row) => endpointHost(row.endpoint)).filter(Boolean))],
    required: rows.some((row) => row.required),
    personal: rows.every((row) => row.personal),
    status: rows[0].status,
    error: rows.find((row) => row.error)?.error,
    pluginIDs: [...new Set(rows.map((row) => row.pluginID))],
    credentialHelp: rows.find((row) => row.credentialHelp)?.credentialHelp,
  }));
}

/**
 * True when a required key has not been configured yet. A key the owner
 * disabled on purpose (CORE-1540) is a choice, not a missing setup step.
 */
export function keyNeeded(key: ProviderKey): boolean {
  return key.required && key.status !== "configured" && key.status !== "disabled";
}

/**
 * The status to show for a key: a missing key the plugins can work without
 * reads "optional", not "missing" (CORE-2311: TheTVDB, AniList and Google Books
 * add matches but TV, anime and books still match without them).
 */
export function providerKeyDisplayStatus(key: ProviderKey): string {
  return key.status === "missing" && !key.required ? "optional" : key.status;
}

/**
 * The plugin ids that some Library uses, or null while that is unknown. A key
 * only plugins with no Library use is not a setup step yet (CORE-2311).
 */
export function libraryPluginIDs(
  libraries: { pluginID: string | null }[] | null | undefined,
): Set<string> | null {
  if (!libraries) return null;
  return new Set(libraries.flatMap((library) => (library.pluginID ? [library.pluginID] : [])));
}

/** keyNeeded, limited to keys a plugin with a Library uses when that is known. */
export function keyNeededForLibraries(key: ProviderKey, pluginIDs: Set<string> | null): boolean {
  return keyNeeded(key) && (pluginIDs === null || key.pluginIDs.some((id) => pluginIDs.has(id)));
}

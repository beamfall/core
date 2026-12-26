import { Blocks, Clapperboard, Film, type LucideIcon, RadioTower, Tv } from "lucide-react";
import { displayString } from "@/lib/display";
import type {
  DisplayString,
  LibraryInfo,
  LibraryTypeInfo,
  PluginSummary,
} from "@/lib/graphql/types";
import { libraryIcon } from "@/lib/libraryIcons";
import type { StringKey } from "@/strings";

export const LIVE_SOURCE_CAPABILITY = "live-source";

/**
 * Whether a plugin's Libraries read a lineup from an address, not folders
 * (CORE-3984, ADR-0244 D6).
 */
export function isLiveSourcePlugin(plugin: PluginSummary | undefined): boolean {
  return plugin?.capabilities?.includes(LIVE_SOURCE_CAPABILITY) ?? false;
}

// ADR-0248. Saved libraries identify their plugin, but do not retain the
// selected type on the wire. Apply only limits shared by all its types.
export function libraryControls(
  library: LibraryInfo,
  types: readonly LibraryTypeInfo[] | null,
  plugin?: PluginSummary,
  sources = false,
) {
  const live =
    isLiveSourcePlugin(plugin) || !!library.capabilities?.includes(LIVE_SOURCE_CAPABILITY);
  const choices = (types ?? []).filter((type) => type.pluginID === library.pluginID);
  // A host can omit a plugin or the plugin can offer both groups. Without
  // a saved type ID keep ambiguous entries reachable on either page and
  // let a mixed plugin replace its last folder without requiring one.
  const remote = choices.filter(isRemoteType).length;
  const mixed = remote > 0 && remote < choices.length;
  const unknownType = !!library.pluginID && !live && (!choices.length || mixed);
  const limits = choices.map((type) => type.setup.folders);
  const folders =
    !live &&
    !(mixed && sources && !library.roots?.length) &&
    (limits.length
      ? limits.some(({ min, max }) => min > 0 || max > 0)
      : !library.pluginID || !!library.roots?.length);
  const required = !unknownType && folders && limits.every(({ min }) => min > 0);
  const max =
    limits.length && limits.every((limit) => limit.max > 0)
      ? Math.max(...limits.map((limit) => limit.max))
      : 0;
  const scan = folders && (required || !!library.roots?.length);
  // Legacy unclassified libraries can hold video. A live stream also
  // declares video, but has no local file from which to extract clips.
  const clips =
    !unknownType &&
    folders &&
    (!library.mediaClasses?.length || library.mediaClasses.includes("video"));
  const source = live || !folders || (remote > 0 && remote === choices.length);
  return { live, folders, required, max, scan, clips, source, unknownType };
}

export function isRemoteType(type: LibraryTypeInfo) {
  return type.group ? type.group === "remote" : type.setup.kind !== "folder";
}

export function libraryRows(
  libraries: LibraryInfo[],
  types: LibraryTypeInfo[] | null,
  plugins: PluginSummary[],
  sources: boolean,
  downloads = false,
) {
  const allRows = libraries.map((library) => {
    const plugin = plugins.find((p) => p.id === library.pluginID);
    return { library, plugin, controls: libraryControls(library, types, plugin, sources) };
  });
  // Rescan all includes optional source downloads on both management surfaces.
  // Content, which has the file tools, also lists a source that saves downloads
  // (`downloads`). The server lists it once, with the other sources.
  return {
    rows: allRows.filter(
      ({ controls }) =>
        controls.unknownType || controls.source === sources || (downloads && controls.scan),
    ),
    scannable: allRows.filter(({ controls }) => controls.scan).map(({ library }) => library),
    allRows,
  };
}

// The media types a new Library can be (CORE-1156). One list for every surface
// that creates a Library (first-run setup, Console > Libraries), built from the
// plugins the server reports: one type per plugin, labelled with the plugin's
// own display name, except that a plugin with family scopes offers one type
// per scope. The server does not publish family scopes yet, so the scopes of
// the one first-party plugin that declares them are mirrored here as presets;
// a plugin that does publish `familyScopes` is read from the server instead.

/** A plugin family scope (ADR-0028 §1), as a plugin declares it. */
export interface FamilyScopeSummary {
  value: string;
  displayName: DisplayString;
}

/** The plugin list as this module reads it; `familyScopes` once the server publishes it. */
export type LibraryTypePlugin = PluginSummary & { familyScopes?: FamilyScopeSummary[] | null };

export interface LibraryTypeOption {
  /** Stable option id: the plugin id, or `pluginID/scope` for a scope. */
  key: string;
  pluginID: string;
  /** The family scope this type creates the Library with, or null. */
  familyScope: string | null;
  /** What the type is called. */
  label: string;
  /** The plugin behind it (the same as `label` for a plugin without scopes). */
  pluginLabel: string;
  icon: LucideIcon;
}

interface ScopePreset {
  value: string;
  label: StringKey;
  icon: LucideIcon;
}

// Mirror of the Film & TV plugin's declared family scopes (plugin-filmtv
// bundle.go FamilyScopes). Its catch-all "mixed" scope guesses movie vs episode
// per file and is not offered for new libraries (CORE-2927); the plugin still
// applies it to existing Mixed libraries and to calls that leave the scope out.
const SCOPE_PRESETS: Record<string, readonly ScopePreset[]> = {
  filmtv: [
    { value: "films", label: "setupTypeFilms", icon: Film },
    { value: "tvshows", label: "setupTypeTVShows", icon: Tv },
  ],
};

// Which Library icon (the CORE-1200 vocabulary) stands for each first-party
// plugin. Presentation only: a plugin missing here gets a generic symbol.
const PLUGIN_ICON_NAMES: Record<string, string> = {
  music: "note",
  podcasts: "broadcast",
  photos: "camera",
  audiobook: "headphones",
  archive: "people",
  familyarchive: "people", // legacy upgrade alias
  karaoke: "mic",
};

/**
 * Scopes a plugin still serves for existing libraries but that the add-library
 * pickers no longer offer (CORE-2927: Films and TV Shows replace Mixed).
 */
const HIDDEN_SCOPES: Readonly<Record<string, readonly string[]>> = { filmtv: ["mixed"] };

/** The symbol for a plugin, for lists of plugins and the types they offer. */
export function pluginIcon(pluginID: string): LucideIcon {
  if (pluginID in SCOPE_PRESETS) return Clapperboard;
  if (pluginID === "livetv") return RadioTower;
  return libraryIcon(PLUGIN_ICON_NAMES[pluginID]) ?? Blocks;
}

/** Every media type the given plugins offer, in plugin order. */
export function libraryTypeOptions(
  plugins: readonly LibraryTypePlugin[],
  t: (key: StringKey) => string,
  locale: string,
): LibraryTypeOption[] {
  return plugins.flatMap((plugin): LibraryTypeOption[] => {
    const pluginLabel = displayString(plugin.displayName, locale) || plugin.id;
    const icon = pluginIcon(plugin.id);
    const hidden = HIDDEN_SCOPES[plugin.id] ?? [];
    const served = (plugin.familyScopes ?? []).filter((scope) => !hidden.includes(scope.value));
    if (served.length > 0) {
      return served.map((scope) => ({
        key: `${plugin.id}/${scope.value}`,
        pluginID: plugin.id,
        familyScope: scope.value,
        label: displayString(scope.displayName, locale) || scope.value,
        pluginLabel,
        icon: presetFor(plugin.id, scope.value)?.icon ?? icon,
      }));
    }
    const presets = SCOPE_PRESETS[plugin.id];
    if (presets) {
      return presets.map((preset) => ({
        key: `${plugin.id}/${preset.value}`,
        pluginID: plugin.id,
        familyScope: preset.value,
        label: t(preset.label),
        pluginLabel,
        icon: preset.icon,
      }));
    }
    return [
      {
        key: plugin.id,
        pluginID: plugin.id,
        familyScope: null,
        label: pluginLabel,
        pluginLabel,
        icon,
      },
    ];
  });
}

function presetFor(pluginID: string, scope: string): ScopePreset | undefined {
  return SCOPE_PRESETS[pluginID]?.find((preset) => preset.value === scope);
}

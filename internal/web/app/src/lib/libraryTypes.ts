import { Blocks, Clapperboard, Film, type LucideIcon, RadioTower, Tv } from "lucide-react";
import { displayString } from "@/lib/display";
import type { DisplayString, PluginSummary } from "@/lib/graphql/types";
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
  familyarchive: "people",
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

// How a new Library of a type is set up (CORE-4015), read from what its plugin
// already declares, by the rules the server applies: a `live-source` plugin
// reads a provider's playlist and guide (graph liveSourceRefusesRoots), a
// plugin with a `subscriptions` importer follows feeds (graph feedLibraries),
// and anything else reads folders on the server.

export type LibrarySetupKind = "folder" | "feed" | "provider";

/** The importer category that makes a plugin's Libraries follow feeds. */
export const FEED_IMPORTER_CATEGORY = "subscriptions";

/** The plugins with a feed importer, from the server's importer list. */
export function feedPluginIDs(
  importers: readonly { pluginID: string; categories: readonly string[] | null }[],
): Set<string> {
  return new Set(
    importers
      .filter((importer) => importer.categories?.includes(FEED_IMPORTER_CATEGORY))
      .map((importer) => importer.pluginID),
  );
}

export function librarySetupKind(
  plugin: PluginSummary | undefined,
  feedPlugins: ReadonlySet<string>,
): LibrarySetupKind {
  if (isLiveSourcePlugin(plugin)) return "provider";
  if (plugin && feedPlugins.has(plugin.id)) return "feed";
  return "folder";
}

// What each first-party type is, in a line, and what to call it when its
// plugin is not installed. Presentation only: the kind still comes from the
// plugin once it is installed, and a plugin missing here gets its kind's line.
interface KnownType {
  key: string;
  pluginID: string;
  label: StringKey;
  description: StringKey;
  kind: LibrarySetupKind;
}

const KNOWN_TYPES: readonly KnownType[] = [
  {
    key: "filmtv/films",
    pluginID: "filmtv",
    label: "setupTypeFilms",
    description: "libraryDescFilms",
    kind: "folder",
  },
  {
    key: "filmtv/tvshows",
    pluginID: "filmtv",
    label: "setupTypeTVShows",
    description: "libraryDescTVShows",
    kind: "folder",
  },
  {
    key: "music",
    pluginID: "music",
    label: "libraryTypeMusic",
    description: "libraryDescMusic",
    kind: "folder",
  },
  {
    key: "audiobook",
    pluginID: "audiobook",
    label: "libraryTypeAudiobooks",
    description: "libraryDescAudiobooks",
    kind: "folder",
  },
  {
    key: "photos",
    pluginID: "photos",
    label: "libraryTypePhotos",
    description: "libraryDescPhotos",
    kind: "folder",
  },
  {
    key: "familyarchive",
    pluginID: "familyarchive",
    label: "libraryTypeArchive",
    description: "libraryDescArchive",
    kind: "folder",
  },
  {
    key: "karaoke",
    pluginID: "karaoke",
    label: "libraryTypeKaraoke",
    description: "libraryDescKaraoke",
    kind: "folder",
  },
  {
    key: "podcasts",
    pluginID: "podcasts",
    label: "libraryTypePodcasts",
    description: "libraryDescPodcasts",
    kind: "feed",
  },
  {
    key: "livetv",
    pluginID: "livetv",
    label: "libraryTypeLiveTV",
    description: "libraryDescLiveTV",
    kind: "provider",
  },
];

const KIND_DESCRIPTIONS: Record<LibrarySetupKind, StringKey> = {
  folder: "libraryDescFolder",
  feed: "libraryDescFeed",
  provider: "libraryDescProvider",
};

/** One line on what a type is, for the add-library picker. */
export function libraryTypeDescription(
  key: string,
  kind: LibrarySetupKind,
  t: (key: StringKey) => string,
): string {
  return t(KNOWN_TYPES.find((known) => known.key === key)?.description ?? KIND_DESCRIPTIONS[kind]);
}

/** A first-party type whose plugin is not installed. */
export interface MissingLibraryType {
  key: string;
  label: string;
  description: string;
  kind: LibrarySetupKind;
  icon: LucideIcon;
}

/**
 * The first-party types the given plugins do not offer, to show muted with a
 * way to install them. Provider types are left out where `hideProviders` (App
 * Store and Play hosts, ADR-0244 D6).
 */
export function missingLibraryTypes(
  plugins: readonly PluginSummary[],
  t: (key: StringKey) => string,
  hideProviders: boolean,
): MissingLibraryType[] {
  const installed = new Set(plugins.map((plugin) => plugin.id));
  return KNOWN_TYPES.filter(
    (known) => !installed.has(known.pluginID) && !(hideProviders && known.kind === "provider"),
  ).map((known) => ({
    key: known.key,
    label: t(known.label),
    description: t(known.description),
    kind: known.kind,
    icon:
      presetFor(known.pluginID, known.key.split("/")[1] ?? "")?.icon ?? pluginIcon(known.pluginID),
  }));
}

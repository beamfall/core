import type { SourceItem } from "@/lib/graphql/types";
import { choiceKey } from "./channelProgress";
import type { Entry } from "./libraryChannelGuide";

export type Rules = {
  overrides: Map<string, boolean>;
  plugins: Map<string, string>;
};
export type Suggestion = { name: string; independent: boolean; reason: string };
type Recommend = (plugin: string, title: string, samples: string[]) => Omit<Suggestion, "name">;

export function recommendations(
  entries: Entry[],
  groups: Map<string, SourceItem[]>,
  plugin: string,
  overrides: Map<string, boolean>,
  recommend: Recommend | undefined = (
    globalThis as typeof globalThis & { beamfallVirtualOrder?: Recommend }
  ).beamfallVirtualOrder,
) {
  const suggestions = new Map<string, Suggestion>();
  const independent = new Set<string>();
  for (const { group } of entries) {
    if (!group || suggestions.has(group.id)) continue;
    const children = groups.get(group.id) ?? [];
    const samples = children
      .slice(0, 40)
      .map((item) => item.title + " " + (item.summary ?? "").slice(0, 500));
    const result = plugin && recommend?.(plugin, group.title, samples);
    const suggestion = {
      name: group.title,
      ...(result || { independent: false, reason: "unknown" }),
    };
    suggestions.set(group.id, suggestion);
    const key = choiceKey(group.id);
    if (overrides.get(key) ?? suggestion.independent) independent.add(key);
  }
  return { suggestions, independent };
}

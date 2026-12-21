import { fetchLibraryFolder } from "../lib/libraryFolders";
import { channelArtwork } from "./channelArtwork";
import { orderedContainer } from "./channelProgress";
import type { Channel, Entry } from "./libraryChannelGuide";
import { programmeTitle } from "./programmeTitle";

// Visit catalog children only. A moved or inaccessible folder must never
// silently expand the station to a library root.
export async function folderVideos(
  channel: Channel,
  signal: AbortSignal,
  read = fetchLibraryFolder,
) {
  const root = channel.folder;
  if (!root) return [];
  const pending = new Set([root]);
  const videos = new Map<string, Entry>();
  for (const path of pending) {
    let offset = 0;
    for (;;) {
      signal.throwIfAborted();
      const page = await read({ libraryID: channel.libraryID, path, offset, limit: 500 }, signal);
      if (page.path !== path) break;
      if (!offset) {
        const prefix = path.endsWith("/") ? path : path + "/";
        for (const child of page.folders) {
          const part = child.path.slice(prefix.length);
          if (
            child.path.startsWith(prefix) &&
            part &&
            part !== "." &&
            part !== ".." &&
            !part.includes("/")
          )
            pending.add(child.path);
        }
      }
      for (const row of page.items) {
        if (
          row.kind !== "media" ||
          row.locked ||
          !row.id ||
          row.mediaClass !== "video" ||
          (row.libraryID && row.libraryID !== channel.libraryID)
        )
          continue;
        const duration = row.durationSeconds ?? 0;
        if (duration > 0 && Number.isSafeInteger(duration))
          videos.set(row.id, {
            id: row.id,
            ...programmeTitle(row),
            group: orderedContainer(row),
            duration,
            ...channelArtwork(row, true),
          });
      }
      offset += page.items.length;
      if (!page.items.length || offset >= page.total) break;
    }
  }
  const items = [...videos.values()];
  if (channel.shuffle) {
    // Stable permutation for this saved definition, independent of page timing.
    let seed = 2166136261;
    for (const c of channel.seed || channel.id) seed = Math.imul(seed ^ c.charCodeAt(0), 16777619);
    for (let i = items.length - 1; i > 0; i--) {
      seed = (Math.imul(1664525, seed) + 1013904223) >>> 0;
      const j = Math.floor((seed / 4294967296) * (i + 1));
      [items[i], items[j]] = [items[j], items[i]];
    }
  }
  return items;
}

// One saved rule follows the direct children as folders appear or disappear.
// A child owns its whole subtree, never files at the parent's top level.
export async function folderStations(
  rule: Channel,
  signal: AbortSignal,
  read = fetchLibraryFolder,
): Promise<Channel[]> {
  if (!rule.split || !rule.folder) return [rule];
  const page = await read(
    { libraryID: rule.libraryID, path: rule.folder, limit: 1, offset: 0 },
    signal,
  );
  if (page.path !== rule.folder) return [];
  const prefix = rule.folder.endsWith("/") ? rule.folder : rule.folder + "/";
  return page.folders.flatMap((child) => {
    const name = child.path.slice(prefix.length);
    if (
      !child.path.startsWith(prefix) ||
      !name ||
      name.includes("/") ||
      name === "." ||
      name === ".."
    )
      return [];
    return [
      {
        ...rule,
        id: JSON.stringify([rule.id, child.name]),
        name: rule.name + " · " + child.name,
        folder: child.path,
        split: false,
        parent: rule,
      },
    ];
  });
}

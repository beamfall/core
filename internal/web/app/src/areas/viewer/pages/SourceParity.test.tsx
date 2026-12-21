import { expect, it } from "vitest";
import { local, type Member } from "@/lib/circleDirectory";
import type { NavigationManifest, Section } from "@/lib/graphql/types";
import { libraryPresentation } from "../lib/libraryPresentation";
import { personalKey, viewerCopy } from "../lib/personalState";
import { type Copy, copyAllowed, coveredPlugins } from "../lib/sourceCatalog";
import { albumTrackRows } from "../lib/trackList";
import { grouped } from "./SharedLibraryPage";

const fixtures = {
  music: { kind: "album", square: true, artist: true },
  filmtv: { kind: "series", square: false, artist: false },
  audiobook: { kind: "author", square: true, artist: false },
};
for (const plugin of coveredPlugins) {
  const { kind, square, artist } = fixtures[plugin];
  const sections = [
    {
      id: "works",
      kind: "grid",
      title: "Works",
      artworkSlot: "poster",
      source: { kind: "entity-items", entityKind: kind },
    },
  ] as Section[];
  const manifest = { layouts: [{ id: "layout-" + plugin, sections }] } as NavigationManifest;
  const sources = [local, "Production"];
  it.each([
    ["local", [local]],
    ["linked", ["Production"]],
    ["merged", sources],
  ] as const)(plugin + " %s keeps layout, file scope and ordering", (mode, servers) => {
    const plan = libraryPresentation(
      manifest,
      plugin,
      mode === "linked" ? undefined : "layout-" + plugin,
      ((key) => key) as Parameters<typeof libraryPresentation>[3],
      mode === "linked" ? sections : undefined,
    );
    expect(plan.kinds).toEqual([{ kind, label: "Works" }]);
    expect(plan.square).toBe(square);
    expect(plan.expandArtist).toBe(artist);
    const owners: Member[] = servers.map((source) => ({
      source,
      id: "lib",
      title: "Library",
      pluginID: plugin,
      mode: "direct",
    }));
    const file = (source: string, index: number): Copy => ({
      source,
      libraryTitle: "Library",
      mode: "direct",
      item: {
        id: "media-sha256-" + String(index).repeat(64),
        libraryID: "lib",
        mediaClass: square ? "audio" : "video",
        title: "Work",
        summary: "Same edition",
        year: 2022,
        ...(square ? { index } : {}),
      },
    });
    const copies = owners.flatMap(({ source }) => [file(source, 2), file(source, 1)]);
    const rows = grouped(copies);
    expect(rows).toHaveLength(square ? 2 : 1);
    expect(rows.flat()).toHaveLength(copies.length);
    for (const copy of copies) {
      expect(copyAllowed(copy, owners)).toBe(true);
      expect(copyAllowed({ ...copy, mode: "browse" }, owners)).toBe(false);
      expect(copyAllowed({ ...copy, source: "unlinked" }, owners)).toBe(false);
      expect(personalKey(plugin, copy)).toBe(personalKey(plugin, { ...copy, source: local }));
      expect(personalKey(plugin, file(copy.source, 1))).not.toBe(
        personalKey(plugin, file(copy.source, 2)),
      );
      const value = { positionSeconds: 31, durationSeconds: 77, completed: false };
      const saved = viewerCopy(copy, { engagement: value });
      expect(saved.item.engagement).toEqual(copy.source === local ? undefined : value);
    }
    if (square)
      expect(
        albumTrackRows(
          rows.map(([hit]) => ({ ...hit.item, kind: "media" })),
          {},
          new Set(),
        ).map((r) => r.item.index),
      ).toEqual([1, 2]);
  });
}

it("mixes station results by owner, honoring grants and exact duplicate files", async () => {
  const { stationTracks } = await import("../components/SmartStationsShelf");
  const owners: Member[] = [local, "Production", "read-only"].map((source) => ({
    source,
    pluginID: "music",
    title: "Library",
    id: "lib",
    mode: source === "read-only" ? "browse" : "direct",
  }));
  const same = "media-sha256-1234567890abcdef";
  const batches = owners.map((m) =>
    [m.source, same].map((id) => ({
      source: m.source,
      mode: "direct",
      libraryTitle: "Library",
      item: { id, mediaClass: "audio", libraryID: "lib", title: id },
    })),
  );
  const tracks = await stationTracks(owners, batches);
  expect(tracks.map((t) => t.item.id)).toEqual([local, "Production", same]);
  expect(tracks[2].source).toBe(local);
});

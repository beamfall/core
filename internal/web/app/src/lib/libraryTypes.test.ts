import { Blocks, Camera } from "lucide-react";
import { describe, expect, it } from "vitest";
import type { StringKey } from "@/strings";
import { en } from "@/strings/catalog";
import {
  feedPluginIDs,
  librarySetupKind,
  libraryTypeDescription,
  libraryTypeOptions,
  missingLibraryTypes,
  pluginIcon,
} from "./libraryTypes";

const t = (key: StringKey) => en[key];

describe("libraryTypeOptions (CORE-1156)", () => {
  it("gives one type per plugin, labelled by the server, and the Film & TV presets", () => {
    const options = libraryTypeOptions(
      [
        { id: "filmtv", displayName: "Film & TV" },
        { id: "photos", displayName: { en: "Photos", fr: "Photos" } },
        { id: "comics", displayName: "Comics" },
      ],
      t,
      "en",
    );
    expect(options.map((o) => [o.key, o.pluginID, o.familyScope, o.label, o.pluginLabel])).toEqual([
      ["filmtv/films", "filmtv", "films", "Films", "Film & TV"],
      ["filmtv/tvshows", "filmtv", "tvshows", "TV Shows", "Film & TV"],
      ["photos", "photos", null, "Photos", "Photos"],
      ["comics", "comics", null, "Comics", "Comics"],
    ]);
    expect(options[2].icon).toBe(Camera);
    expect(options[3].icon).toBe(Blocks);
  });

  it("prefers family scopes the server publishes over the presets", () => {
    const options = libraryTypeOptions(
      [
        {
          id: "filmtv",
          displayName: "Film & TV",
          familyScopes: [
            { value: "films", displayName: "Movies" },
            { value: "mixed", displayName: "Mixed" },
          ],
        },
      ],
      t,
      "en",
    );
    expect(options.map((o) => [o.key, o.label])).toEqual([["filmtv/films", "Movies"]]);
  });

  it("returns no types without plugins", () => {
    expect(libraryTypeOptions([], t, "en")).toEqual([]);
    expect(pluginIcon("unknown")).toBe(Blocks);
  });
});

describe("library setup kinds (CORE-4015)", () => {
  const feeds = feedPluginIDs([
    { pluginID: "podcasts", categories: ["subscriptions", "item-state"] },
    { pluginID: "music", categories: ["item-state"] },
    { pluginID: "odd", categories: null },
  ]);

  it("reads feed plugins from their importers", () => {
    expect([...feeds]).toEqual(["podcasts"]);
  });

  it("sets a live source up from a provider, a feed plugin from feeds, the rest from folders", () => {
    expect(
      librarySetupKind(
        { id: "livetv", displayName: "Live TV", capabilities: ["live-source"] },
        feeds,
      ),
    ).toBe("provider");
    expect(librarySetupKind({ id: "podcasts", displayName: "Podcasts" }, feeds)).toBe("feed");
    expect(librarySetupKind({ id: "music", displayName: "Music" }, feeds)).toBe("folder");
    expect(librarySetupKind(undefined, feeds)).toBe("folder");
  });

  it("describes known types in their own words and others by kind", () => {
    expect(libraryTypeDescription("photos", "folder", t)).toBe(en.libraryDescPhotos);
    expect(libraryTypeDescription("comics", "folder", t)).toBe(en.libraryDescFolder);
    expect(libraryTypeDescription("thirdparty", "feed", t)).toBe(en.libraryDescFeed);
  });

  it("lists first-party types that are not installed, without providers on store hosts", () => {
    const plugins = [
      { id: "filmtv", displayName: "Film & TV" },
      { id: "music", displayName: "Music" },
    ];
    const keys = (hide: boolean) => missingLibraryTypes(plugins, t, hide).map((m) => m.key);
    expect(keys(false)).toEqual([
      "audiobook",
      "photos",
      "familyarchive",
      "karaoke",
      "podcasts",
      "livetv",
    ]);
    expect(keys(true)).not.toContain("livetv");
    expect(missingLibraryTypes(plugins, t, false).find((m) => m.key === "photos")?.icon).toBe(
      Camera,
    );
  });
});

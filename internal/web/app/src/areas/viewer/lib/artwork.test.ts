import { describe, expect, it } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import { artworkBucketURL, artworkSrcSet, withFallbackPoster } from "./artwork";

describe("artworkBucketURL", () => {
  it("appends the bucket query, joining an existing query with &", () => {
    expect(artworkBucketURL("/artwork/a", "w320")).toBe("/artwork/a?bucket=w320");
    expect(artworkBucketURL("/artwork/a?v=2", "w1280")).toBe("/artwork/a?v=2&bucket=w1280");
  });

  it("returns empty for missing artwork", () => {
    expect(artworkBucketURL("", "w320")).toBe("");
  });

  it("preserves data: and blob: URLs verbatim without appending bucket queries", () => {
    const svg = "data:image/svg+xml;charset=utf-8,%3Csvg%3E%3C/svg%3E";
    expect(artworkBucketURL(svg, "w640")).toBe(svg);
    expect(artworkBucketURL("blob:https://beamfall.local/1234", "w320")).toBe(
      "blob:https://beamfall.local/1234",
    );
  });
});

describe("artworkSrcSet", () => {
  it("lists each bucket with its width descriptor", () => {
    expect(artworkSrcSet("/artwork/a", ["w320", "w640"])).toBe(
      "/artwork/a?bucket=w320 320w, /artwork/a?bucket=w640 640w",
    );
    expect(artworkSrcSet("/artwork/a?v=2", ["w640", "w1280"])).toBe(
      "/artwork/a?v=2&bucket=w640 640w, /artwork/a?v=2&bucket=w1280 1280w",
    );
  });

  it("returns empty for missing artwork or inline data/blob URLs", () => {
    expect(artworkSrcSet("", ["w320", "w640"])).toBe("");
    expect(
      artworkSrcSet("data:image/svg+xml;charset=utf-8,%3Csvg%3E%3C/svg%3E", ["w320", "w640"]),
    ).toBe("");
    expect(artworkSrcSet("blob:https://beamfall.local/1234", ["w320", "w640"])).toBe("");
  });
});

describe("withFallbackPoster (CORE-3083)", () => {
  const season = (extra: Partial<SourceItem> = {}): SourceItem => ({
    id: "s2",
    kind: "entity",
    title: "Season 2",
    ...extra,
  });

  it("draws a season with no art of its own with the series poster", () => {
    expect(withFallbackPoster(season(), "/art/series").artworkSlots?.poster).toBe("/art/series");
  });

  it("keeps the season's own poster, then its own thumb, ahead of the series", () => {
    const own = season({ artworkSlots: { poster: "/art/s2" } });
    expect(withFallbackPoster(own, "/art/series")).toBe(own);
    const thumb = season({ artworkSlots: { thumb: "/art/s2-thumb" } });
    expect(withFallbackPoster(thumb, "/art/series")).toBe(thumb);
    const legacy = season({ artwork: { poster: "/art/s2-legacy" } });
    expect(withFallbackPoster(legacy, "/art/series")).toBe(legacy);
  });

  it("leaves the placeholder when neither has art, and Media untouched", () => {
    const bare = season();
    expect(withFallbackPoster(bare, "")).toBe(bare);
    expect(withFallbackPoster(bare, undefined)).toBe(bare);
    const media = season({ kind: "media" });
    expect(withFallbackPoster(media, "/art/series")).toBe(media);
  });
});

import { describe, expect, it } from "vitest";
import {
  batchItems,
  compilePattern,
  matchPattern,
  missingCdg,
  type SongRow,
  sortRows,
  swapArtistTitle,
} from "./songbook";

const values = (over: Partial<SongRow["values"]> = {}): SongRow["values"] => ({
  brand: "",
  "disc-id": "",
  track: "",
  artist: "",
  title: "",
  language: "",
  ...over,
});

describe("filename patterns", () => {
  it("fills brand, disc ID, zero-padded track, artist and title", () => {
    const regex = compilePattern("{brand}{disc}-{track} - {artist} - {title}");
    expect(regex && matchPattern(regex, "sc8125-3 - Abba - Dancing Queen")).toEqual({
      brand: "SC",
      "disc-id": "SC8125",
      track: "03",
      artist: "Abba",
      title: "Dancing Queen",
    });
  });

  it("rejects a name the pattern does not fit, and bad patterns", () => {
    const regex = compilePattern("{artist} - {title}");
    expect(regex && matchPattern(regex, "no separator")).toBeNull();
    expect(compilePattern("plain text")).toBeNull();
    expect(compilePattern("{artist}{artist}")).toBeNull();
    expect(compilePattern("{bogus}")).toBeNull();
  });
});

describe("rows", () => {
  it("swaps artist and title", () => {
    expect(swapArtistTitle(values({ artist: "Song", title: "Band" }))).toMatchObject({
      artist: "Band",
      title: "Song",
    });
  });

  it("flags rows that lack a .cdg but not video or UltraStar", () => {
    expect(missingCdg("backing")).toBe(true);
    expect(missingCdg("lrc")).toBe(true);
    expect(missingCdg("cdg")).toBe(false);
    expect(missingCdg("video")).toBe(false);
  });

  it("sorts by disc, then track, numerically", () => {
    const rows = [
      { values: values({ brand: "SC", "disc-id": "SC8125", track: "10" }) },
      { values: values({ brand: "SC", "disc-id": "SC8125", track: "02" }) },
      { values: values({ brand: "SC", "disc-id": "SC810", track: "05" }) },
      { values: values({ brand: "DK", "disc-id": "DK9", track: "01" }) },
    ];
    expect(sortRows(rows, "disc").map((r) => r.values.track)).toEqual(["01", "05", "02", "10"]);
  });

  it("emits one batch item per changed field only", () => {
    const row: SongRow = {
      id: "m1",
      basename: "x",
      format: "cdg",
      values: values({ artist: "A", title: "T" }),
    };
    expect(batchItems([row], { m1: { artist: "A", title: "U", track: "01" } })).toEqual([
      { mediaID: "m1", field: "track", value: "01" },
      { mediaID: "m1", field: "title", value: "U" },
    ]);
  });
});

import { describe, expect, it } from "vitest";
import { cardPreviewAllowed } from "./cardPreview";

const manifest = {
  libraries: [
    { id: "lib-films", pluginID: "filmtv" },
    { id: "lib-films-upper", pluginID: "FilmTV" },
    { id: "lib-clips", pluginID: "homevideo" },
    { id: "lib-karaoke", pluginID: "karaoke" },
    { id: "lib-plain", pluginID: null },
  ],
};

describe("cardPreviewAllowed (CORE-0391)", () => {
  it("never previews films and TV", () => {
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-films" })).toBe(false);
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-films-upper" })).toBe(
      false,
    );
  });

  it("previews Media from other Libraries", () => {
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-clips" })).toBe(true);
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-karaoke" })).toBe(true);
  });

  it("does not preview an item whose Library cannot be told", () => {
    expect(cardPreviewAllowed(manifest, { kind: "media" })).toBe(false);
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: " " })).toBe(false);
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-gone" })).toBe(false);
    expect(cardPreviewAllowed(manifest, { kind: "media", libraryID: "lib-plain" })).toBe(false);
    expect(cardPreviewAllowed(null, { kind: "media", libraryID: "lib-clips" })).toBe(false);
  });

  it("never previews an entity", () => {
    expect(cardPreviewAllowed(manifest, { kind: "show", libraryID: "lib-clips" })).toBe(false);
  });
});

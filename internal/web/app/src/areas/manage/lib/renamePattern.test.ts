import { describe, expect, it } from "vitest";
import {
  changedRenames,
  DEFAULT_PATTERN,
  diffFilename,
  isPatternNonDefault,
  previewRenames,
  RENAME_PRESETS,
  type RenameSource,
  validatePatternRegex,
} from "./renamePattern";

const sources: RenameSource[] = [
  { path: "/srv/a/clip one.mp4", name: "clip one.mp4" },
  { path: "/srv/a/clip two.mkv", name: "clip two.mkv" },
];

describe("previewRenames", () => {
  it("is a no-op under the default pattern", () => {
    const out = previewRenames(sources, DEFAULT_PATTERN);
    expect(out.map((p) => p.newName)).toEqual(["clip one.mp4", "clip two.mkv"]);
    expect(out.every((p) => !p.changed)).toBe(true);
  });

  it("applies literal find/replace and preserves the extension", () => {
    const out = previewRenames(sources, {
      ...DEFAULT_PATTERN,
      find: "clip",
      replace: "shot",
    });
    expect(out[0].newName).toBe("shot one.mp4");
    expect(out[1].newName).toBe("shot two.mkv");
    expect(out.every((p) => p.changed)).toBe(true);
  });

  it("numbers with a padded {n} prefix template", () => {
    const out = previewRenames(sources, {
      ...DEFAULT_PATTERN,
      prefix: "Ep{n} - ",
      startAt: 1,
      pad: 2,
    });
    expect(out[0].newName).toBe("Ep01 - clip one.mp4");
    expect(out[1].newName).toBe("Ep02 - clip two.mkv");
  });

  it("appends the number when the prefix has no {n}", () => {
    const out = previewRenames([sources[0]], {
      ...DEFAULT_PATTERN,
      prefix: "Episode ",
      startAt: 3,
      pad: 0,
    });
    expect(out[0].newName).toBe("Episode 3 clip one.mp4");
  });

  it("handles dotfiles and extensionless names without dropping content", () => {
    const out = previewRenames(
      [
        { path: "/srv/.env", name: ".env" },
        { path: "/srv/README", name: "README" },
      ],
      { ...DEFAULT_PATTERN, find: "R", replace: "X" },
    );
    expect(out[0].newName).toBe(".env");
    expect(out[1].newName).toBe("XEADME");
  });

  it("supports case-insensitive vs case-sensitive literal find/replace", () => {
    const mixed: RenameSource[] = [{ path: "/srv/Clip.mp4", name: "Clip.mp4" }];

    const insensitive = previewRenames(mixed, {
      ...DEFAULT_PATTERN,
      find: "clip",
      replace: "shot",
      caseSensitive: false,
    });
    expect(insensitive[0].newName).toBe("shot.mp4");

    const sensitive = previewRenames(mixed, {
      ...DEFAULT_PATTERN,
      find: "clip",
      replace: "shot",
      caseSensitive: true,
    });
    expect(sensitive[0].newName).toBe("Clip.mp4");
    expect(sensitive[0].changed).toBe(false);
  });

  it("remains case-sensitive when caseSensitive is omitted for backwards compatibility", () => {
    const out = previewRenames([{ path: "/srv/Clip.mp4", name: "Clip.mp4" }], {
      find: "clip",
      replace: "shot",
      prefix: "",
      startAt: 1,
      pad: 2,
    });
    expect(out[0].newName).toBe("Clip.mp4");
  });

  it("supports regex find/replace including capture groups and case flags", () => {
    const media: RenameSource[] = [
      { path: "/srv/Show.S02E01.1080p.mkv", name: "Show.S02E01.1080p.mkv" },
    ];
    const out = previewRenames(media, {
      ...DEFAULT_PATTERN,
      find: "\\.(s\\d+e\\d+)\\.1080p",
      replace: " - $1",
      useRegex: true,
      caseSensitive: false,
    });
    expect(out[0].newName).toBe("Show - S02E01.mkv");

    const sensitiveMiss = previewRenames(media, {
      ...DEFAULT_PATTERN,
      find: "s02e01",
      replace: "S02E02",
      useRegex: true,
      caseSensitive: true,
    });
    expect(sensitiveMiss[0].newName).toBe("Show.S02E01.1080p.mkv");
  });

  it("handles invalid regex gracefully without throwing", () => {
    const invalid = {
      ...DEFAULT_PATTERN,
      find: "[unclosed(",
      replace: "x",
      useRegex: true,
    };
    expect(validatePatternRegex(invalid)).not.toBeNull();
    const out = previewRenames(sources, invalid);
    expect(out.map((p) => p.newName)).toEqual(["clip one.mp4", "clip two.mkv"]);
  });

  it("validates regex patterns accurately", () => {
    expect(validatePatternRegex(DEFAULT_PATTERN)).toBeNull();
    expect(
      validatePatternRegex({ ...DEFAULT_PATTERN, find: "[unclosed", useRegex: false }),
    ).toBeNull();
    expect(
      validatePatternRegex({ ...DEFAULT_PATTERN, find: "(\\d{4})", useRegex: true }),
    ).toBeNull();
    expect(
      validatePatternRegex({ ...DEFAULT_PATTERN, find: "(\\d{4}", useRegex: true }),
    ).toBeTypeOf("string");
  });

  it("applies suffix templates with and without {n}", () => {
    const withSeq = previewRenames(sources, {
      ...DEFAULT_PATTERN,
      suffix: " ({n})",
      startAt: 5,
      pad: 2,
    });
    expect(withSeq.map((p) => p.newName)).toEqual(["clip one (05).mp4", "clip two (06).mkv"]);

    const literal = previewRenames([sources[0]], {
      ...DEFAULT_PATTERN,
      suffix: " [remastered]",
    });
    expect(literal[0].newName).toBe("clip one [remastered].mp4");
  });

  it("applies caseTransform (title, lower, upper, keep)", () => {
    const mixed: RenameSource[] = [
      { path: "/srv/the.meridian_protocol.mkv", name: "the.meridian_protocol.mkv" },
      { path: "/srv/it's_a_test_1080p.mkv", name: "it's_a_test_1080p.mkv" },
    ];

    expect(
      previewRenames(mixed, {
        ...DEFAULT_PATTERN,
        dotsToSpaces: true,
        underscoresToSpaces: true,
        caseTransform: "title",
      }).map((p) => p.newName),
    ).toEqual(["The Meridian Protocol.mkv", "It's A Test 1080p.mkv"]);

    expect(
      previewRenames([{ path: "/srv/Loud.MKV", name: "Loud.MKV" }], {
        ...DEFAULT_PATTERN,
        caseTransform: "lower",
      })[0].newName,
    ).toBe("loud.MKV");

    expect(
      previewRenames([{ path: "/srv/quiet.mkv", name: "quiet.mkv" }], {
        ...DEFAULT_PATTERN,
        caseTransform: "upper",
      })[0].newName,
    ).toBe("QUIET.mkv");
  });

  it("applies cleanup toggles (dotsToSpaces, underscoresToSpaces, collapseSpaces, stripBrackets)", () => {
    const messy: RenameSource[] = [
      {
        path: "/srv/the.meridian_protocol.2026.[x265]..[1080p].mkv",
        name: "the.meridian_protocol.2026.[x265]..[1080p].mkv",
      },
    ];
    const out = previewRenames(messy, {
      ...DEFAULT_PATTERN,
      dotsToSpaces: true,
      underscoresToSpaces: true,
      stripBrackets: true,
      collapseSpaces: true,
      caseTransform: "title",
    });
    expect(out[0].newName).toBe("The Meridian Protocol 2026.mkv");
  });
});

describe("RENAME_PRESETS & isPatternNonDefault", () => {
  it("provides the five expected presets", () => {
    expect(RENAME_PRESETS.map((p) => p.id)).toEqual([
      "clean-separators",
      "episode",
      "track",
      "strip-brackets",
      "title-case",
    ]);

    const messy: RenameSource[] = [
      {
        path: "/srv/the.meridian_protocol.[x265].mkv",
        name: "the.meridian_protocol.[x265].mkv",
      },
    ];
    const byId = Object.fromEntries(RENAME_PRESETS.map((p) => [p.id, p]));

    expect(previewRenames(messy, byId["clean-separators"].pattern)[0].newName).toBe(
      "the meridian protocol [x265].mkv",
    );
    expect(previewRenames(messy, byId.episode.pattern)[0].newName).toBe(
      "S01E01 - the.meridian_protocol.[x265].mkv",
    );
    expect(previewRenames(messy, byId.track.pattern)[0].newName).toBe(
      "01 - the.meridian_protocol.[x265].mkv",
    );
    expect(previewRenames(messy, byId["strip-brackets"].pattern)[0].newName).toBe(
      "the.meridian_protocol..mkv",
    );
    expect(
      previewRenames(
        [{ path: "/srv/Movie Name [1080p] [x265].mkv", name: "Movie Name [1080p] [x265].mkv" }],
        byId["strip-brackets"].pattern,
      )[0].newName,
    ).toBe("Movie Name.mkv");
    expect(previewRenames(messy, byId["title-case"].pattern)[0].newName).toBe(
      "The Meridian Protocol [X265].mkv",
    );
  });

  it("detects default vs non-default patterns", () => {
    expect(isPatternNonDefault(DEFAULT_PATTERN)).toBe(false);
    expect(isPatternNonDefault({ ...DEFAULT_PATTERN, suffix: "_v2" })).toBe(true);
    expect(isPatternNonDefault({ ...DEFAULT_PATTERN, useRegex: true })).toBe(true);
    expect(isPatternNonDefault({ ...DEFAULT_PATTERN, dotsToSpaces: true })).toBe(true);
    expect(isPatternNonDefault({ ...DEFAULT_PATTERN, caseTransform: "upper" })).toBe(true);
  });
});

describe("diffFilename", () => {
  it("returns full name as prefix with empty edits when unchanged", () => {
    expect(diffFilename("one.mp4", "one.mp4")).toEqual({
      prefix: "one.mp4",
      removed: "",
      added: "",
      suffix: "",
    });
  });

  it("splits prefix, removed, added, and suffix while preserving concatenation invariants", () => {
    const cases: [string, string][] = [
      ["one.mp4", "uno.mp4"],
      ["clip one.mp4", "Ep01 - clip one.mp4"],
      ["track_01_intro.flac", "track 01 intro.flac"],
      ["the.meridian.protocol.[x265].mkv", "The Meridian Protocol.mkv"],
      ["alpha", "beta"],
    ];
    for (const [oldName, newName] of cases) {
      const diff = diffFilename(oldName, newName);
      expect(`${diff.prefix}${diff.removed}${diff.suffix}`).toBe(oldName);
      expect(`${diff.prefix}${diff.added}${diff.suffix}`).toBe(newName);
    }
    expect(diffFilename("clip one.mp4", "Ep01 - clip one.mp4")).toEqual({
      prefix: "",
      removed: "",
      added: "Ep01 - ",
      suffix: "clip one.mp4",
    });
  });
});

describe("padding", () => {
  it("never pads past four digits", () => {
    const [first] = previewRenames(sources, { ...DEFAULT_PATTERN, prefix: "{n}-", pad: 1e9 });
    expect(first.newName).toBe("0001-clip one.mp4");
  });
});

describe("changedRenames", () => {
  it("emits only the (path, name) pairs that actually change", () => {
    const previews = previewRenames(sources, {
      ...DEFAULT_PATTERN,
      find: "one",
      replace: "uno",
    });
    expect(changedRenames(previews)).toEqual([
      { path: "/srv/a/clip one.mp4", name: "clip uno.mp4" },
    ]);
  });
});

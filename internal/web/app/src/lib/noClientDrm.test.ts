import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

// feature:no-client-drm-eme
// ADR-0112: no Beamfall client ships DRM/EME for media playback. The web client
// plays plain HTML media + MSE; no Encrypted Media Extensions call may appear in
// app source, and no CDM key system may be named.

const SRC = join(process.cwd(), "src");
// The markers are spelled with "~" breaks so this file does not itself trip
// script/client-drm-eme-check.sh, which scans every tracked source file.
const FORBIDDEN = new RegExp(
  [
    "request~Media~KeySystemAccess",
    "set~Media~Keys",
    "\\bMedia~Keys\\b",
    "Media~Key~Session",
    "WebKit~Media~Keys",
    "com\\.wide~vine",
    "com\\.microsoft\\.play~ready",
    "com\\.apple\\.f~ps",
    "[\"']encrypted[\"']\\s*,",
    "onencrypted",
    "eme~Enabled",
    "drm~Config",
  ]
    .map((marker) => marker.replaceAll("~", ""))
    .join("|"),
);

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return name === "node_modules" ? [] : sources(path);
    return /\.(ts|tsx)$/.test(name) && !/\.test\.tsx?$/.test(name) ? [path] : [];
  });
}

describe("no client DRM/EME (ADR-0112)", () => {
  it("scans real source files", () => {
    expect(sources(SRC).length).toBeGreaterThan(50);
  });

  it("uses no Encrypted Media Extensions API or CDM key system in web app source", () => {
    const hits = sources(SRC).filter((file) => FORBIDDEN.test(readFileSync(file, "utf8")));
    expect(hits.map((file) => relative(SRC, file))).toEqual([]);
  });
});

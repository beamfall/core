import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { PREF_KEYS } from "../viewer/lib/preferences";
import { CONSOLE_NAV_GROUPS } from "./index";

// GCR-031-B1: the `core-web` settings-placement projection
// (testing/settings-placement/core-web.json, ADR-0172) must list exactly the
// controls the Web app renders. Viewer preferences keep one scope and category
// (profile pref or device); the Console exposes DB-owned operational state
// only, never bootstrap env or secrets (Law I).

interface Record {
  id: string;
  surface: string;
  category: string;
  scope: string;
  storageClass: string;
  availability: string;
}

const CLIENT_CATEGORIES = [
  "appearance",
  "playback",
  "downloads-offline",
  "discovery-home",
  "library-browsing",
  "accessibility",
  "language-region",
  "notifications",
  "privacy",
  "security-app-lock",
  "connection-diagnostics",
  "advanced-debug",
];
const OPERATOR_CATEGORIES = [
  "library-scanning",
  "transcoding-playback",
  "network-remote-access",
  "auth-users-profiles",
  "storage-paths",
  "scheduler-maintenance",
  "privacy-telemetry",
  "notifications",
  "security",
  "backup",
  "logging",
  "plugins",
];
const SCOPE_STORAGE: { [scope: string]: string } = {
  device: "localStorage",
  profile: "profile_client_prefs",
  instance: "server_db",
};
const FORBIDDEN_ID = /(secret|token|password|credential|api.?key|env|custom.?css|ffmpeg.*path)/i;

const here = dirname(fileURLToPath(import.meta.url));
const registryPath = resolve(here, "../../../../../../testing/settings-placement/core-web.json");
const pagePath = resolve(here, "../viewer/pages/ProfileSettingsPage.tsx");

/** Every way a registry can disagree with itself or the rendered controls. */
export function placementViolations(
  records: Record[],
  renderedViewer: string[],
  renderedConsole: string[],
): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const r of records) {
    if (seen.has(r.id)) out.push(`duplicate ${r.id}`);
    seen.add(r.id);
    const console_ = r.id.startsWith("console.");
    const categories = console_ ? OPERATOR_CATEGORIES : CLIENT_CATEGORIES;
    if (!categories.includes(r.category)) out.push(`${r.id}: unknown category ${r.category}`);
    if (SCOPE_STORAGE[r.scope] !== r.storageClass) {
      out.push(`${r.id}: scope ${r.scope} cannot use storage ${r.storageClass}`);
    }
    if (console_ !== (r.scope === "instance")) out.push(`${r.id}: wrong scope ${r.scope}`);
    if (FORBIDDEN_ID.test(r.id)) out.push(`${r.id}: forbidden identifier`);
    if (r.availability !== "shipped") out.push(`${r.id}: not shipped`);
  }
  const viewerIds = new Set(records.filter((r) => r.id.startsWith("viewer.")).map((r) => r.id));
  const consoleIds = new Set(records.filter((r) => r.id.startsWith("console.")).map((r) => r.id));
  for (const id of renderedViewer)
    if (!viewerIds.has(id)) out.push(`rendered but unregistered ${id}`);
  for (const id of viewerIds)
    if (!renderedViewer.includes(id)) out.push(`registered but not rendered ${id}`);
  for (const id of renderedConsole)
    if (!consoleIds.has(id)) out.push(`rendered but unregistered ${id}`);
  for (const id of consoleIds)
    if (!renderedConsole.includes(id)) out.push(`registered but not rendered ${id}`);
  return out;
}

function renderedViewerSettings(): string[] {
  const source = readFileSync(pagePath, "utf8");
  const ids = new Set<string>(["viewer.scheme"]);
  for (const m of source.matchAll(/PREF_KEYS\.(\w+)/g)) ids.add(`viewer.${m[1]}`);
  // The skip rows persist through PREF_KEYS[direction] over these two keys.
  ids.add("viewer.skipBack");
  ids.add("viewer.skipForward");
  return [...ids].filter((id) => id.slice(7) in PREF_KEYS || id === "viewer.scheme").sort();
}

function renderedConsoleSettings(): string[] {
  return CONSOLE_NAV_GROUPS.flatMap((g) =>
    g.items.map((i) => `console.${i.path || "overview"}`),
  ).sort();
}

function consoleSources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return consoleSources(p);
    return /\.tsx?$/.test(e.name) && !/\.test\./.test(e.name) ? [p] : [];
  });
}

const registry = JSON.parse(readFileSync(registryPath, "utf8")) as { records: Record[] };
const good = registry.records;
const viewer = renderedViewerSettings();
const consoleRendered = renderedConsoleSettings();

describe("core-web settings placement (GCR-031-B1)", () => {
  it("registry and rendered controls agree both ways", () => {
    expect(placementViolations(good, viewer, consoleRendered)).toEqual([]);
  });

  it("fails an unknown rendered setting, wrong scope or category, a console secret editor, and drift", () => {
    const v = (rs: Record[], rv = viewer, rc = consoleRendered) => placementViolations(rs, rv, rc);
    expect(v(good, [...viewer, "viewer.mystery"])).toContain(
      "rendered but unregistered viewer.mystery",
    );
    const mixed = good.map((r) =>
      r.id === "viewer.reduceMotion" ? { ...r, storageClass: "localStorage" } : r,
    );
    expect(v(mixed).join()).toContain(
      "viewer.reduceMotion: scope profile cannot use storage localStorage",
    );
    const renamed = good.map((r) =>
      r.id === "viewer.trimSilence" ? { ...r, category: "audio" } : r,
    );
    expect(v(renamed)).toContain("viewer.trimSilence: unknown category audio");
    const env = [
      ...good,
      {
        ...good[0],
        id: "console.env-secret",
        scope: "instance",
        storageClass: "server_db",
        category: "security",
      },
    ];
    expect(v(env, viewer, [...consoleRendered, "console.env-secret"])).toContain(
      "console.env-secret: forbidden identifier",
    );
    expect(v(good.filter((r) => r.id !== "console.logs"))).toContain(
      "rendered but unregistered console.logs",
    );
    expect(v(good, viewer.slice(1))).toContain(`registered but not rendered ${viewer[0]}`);
  });

  it("the Console renders no bootstrap env editor", () => {
    const offenders = consoleSources(here).filter((p) =>
      /BEAMFALL_[A-Z]/.test(readFileSync(p, "utf8")),
    );
    expect(offenders).toEqual([]);
  });
});

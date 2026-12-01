// UIFIX-COREWEB-RENDER-CATALOG-1 (CORE-0057): verifies the render catalog and
// writes its evidence. `node render-catalog-verify.mjs [--root=DIR] [--write]`.
// Fails on a missing baseline, a blank or placeholder render, a duplicate
// state, id or image, a catalog entry left listed/device-only without a
// render, a missing CORE-0045 player golden, or evidence that no longer
// matches its sources (stale source). --write regenerates the evidence.
import { createHash } from "node:crypto";
import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const APP = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const { PNG } = createRequire(path.join(APP, "package.json"))("playwright-core/lib/utilsBundle");
const args = process.argv.slice(2);
const rootArg = args.find((a) => a.startsWith("--root="));
const root = path.resolve(rootArg ? rootArg.slice("--root=".length) : path.join(APP, "../../.."));
const write = args.includes("--write");
const app = path.join(root, "internal/web/app");
const evidence = path.join(root, "docs/release/evidence/UIFIX-COREWEB-RENDER-CATALOG-1");
const SOURCES = [
  "e2e/render-catalog.spec.ts",
  "e2e/lib/render-catalog.mjs",
  "playwright.config.ts",
];
const SHEET_SCALE = { "render-catalog": 4, "render-catalog-mobile": 3 };
const problems = [];
const fail = (m) => problems.push(m);
const sha = (b) => createHash("sha256").update(b).digest("hex");
const rel = (p) => path.relative(root, p);
const goldenName = (state) => `${state.replace(/[^A-Za-z0-9-]+/g, "-")}.png`;
const goldenDir = (project) => path.join(app, "e2e/goldens", project, "render-catalog.spec.ts");

// Decodes one baseline; a wrong size is a placeholder, too few colors is blank.
function inspect(file, vp) {
  let png;
  try {
    png = PNG.sync.read(fs.readFileSync(file));
  } catch {
    fail(`${rel(file)}: not a decodable PNG`);
    return undefined;
  }
  if (png.width !== vp.width || png.height !== vp.height) {
    fail(`${rel(file)}: placeholder ${png.width}x${png.height}, want ${vp.width}x${vp.height}`);
    return undefined;
  }
  const colors = new Set();
  for (let i = 0; i < png.data.length && colors.size < 16; i += 4)
    colors.add(png.data.readUInt32BE(i));
  if (colors.size < 16) fail(`${rel(file)}: blank render (${colors.size} colors)`);
  return png;
}

const table = await import(pathToFileURL(path.join(app, "e2e/lib/render-catalog.mjs")).href);
const states = new Set();
const ids = new Set();
for (const r of [...table.RENDER_STATES, ...table.PLAYER_STATES]) {
  if (states.has(r.state)) fail(`duplicate state ${r.state}`);
  states.add(r.state);
  for (const id of r.ids) {
    if (ids.has(id)) fail(`duplicate catalog id ${id}`);
    ids.add(id);
  }
  const how = r.fixture ?? r.golden ?? "";
  if (!r.path || !how || /placeholder|todo|tbd/i.test(how)) fail(`${r.state}: placeholder row`);
}

// No web catalog entry may stay listed/device-only without a rendered state,
// and no row may claim an id the catalog does not know.
const catalog = JSON.parse(fs.readFileSync(path.join(root, "ui-catalog/manifest.json"), "utf8"));
const known = new Set(catalog.map((e) => e.id));
for (const e of catalog) {
  const unrendered = e.status === "listed" || e.status === "device-only";
  if (e.surface === "web" && unrendered && !ids.has(e.id))
    fail(`${e.id}: ${e.status} with no render`);
}
for (const id of ids) if (!known.has(id)) fail(`${id}: not a ui-catalog entry`);

const player = table.PLAYER_STATES.map((r) => {
  const goldens = Object.values(table.PLAYER_GOLDEN_DIRS).map(
    (d) => `internal/web/app/${d}/${r.golden}`,
  );
  for (const g of goldens)
    if (!fs.existsSync(path.join(root, g)))
      fail(`${g}: missing ${table.PLAYER_OWNER.ticket} golden`);
  return { state: r.state, ids: r.ids, owner: table.PLAYER_OWNER, goldens };
});

// Baselines: every state at every viewport, each a distinct real render.
const images = [];
const decoded = new Map();
for (const [project, vp] of Object.entries(table.RENDER_VIEWPORTS)) {
  const seen = new Map();
  for (const r of table.RENDER_STATES) {
    const file = path.join(goldenDir(project), goldenName(r.state));
    if (!fs.existsSync(file)) {
      fail(`${rel(file)}: missing baseline for ${r.state} at ${vp.name}`);
      continue;
    }
    const bytes = fs.readFileSync(file);
    const digest = sha(bytes);
    if (seen.has(digest)) fail(`${rel(file)}: duplicate of ${seen.get(digest)}`);
    seen.set(digest, r.state);
    const png = inspect(file, vp);
    if (png) decoded.set(file, png);
    const id = r.ids.find((i) => i.endsWith(`.${vp.name}`)) ?? null;
    images.push({
      state: r.state,
      ids: r.ids,
      catalogId: id,
      viewport: vp.name,
      width: vp.width,
      height: vp.height,
      route: `/web${r.path}`,
      auth: r.auth,
      fixture: r.fixture,
      baseline: rel(file),
      sha256: digest,
      project,
    });
  }
}

// Contact sheet: every baseline of one viewport, box-downsampled into a grid
// in table order (images[].sheetIndex), 8px gutters. pngjs output is stable.
function contactSheet(project, entries) {
  const k = SHEET_SCALE[project];
  const vp = table.RENDER_VIEWPORTS[project];
  const tw = Math.floor(vp.width / k);
  const th = Math.floor(vp.height / k);
  const cols = 8;
  const gap = 8;
  const rows = Math.ceil(entries.length / cols);
  const sheet = new PNG({ width: gap + cols * (tw + gap), height: gap + rows * (th + gap) });
  for (let i = 0; i < sheet.data.length; i += 4) sheet.data.writeUInt32BE(0x202020ff, i);
  entries.forEach((e, n) => {
    const src = decoded.get(path.join(root, e.baseline));
    if (!src) return;
    const ox = gap + (n % cols) * (tw + gap);
    const oy = gap + Math.floor(n / cols) * (th + gap);
    for (let y = 0; y < th; y++) {
      for (let x = 0; x < tw; x++) {
        const acc = [0, 0, 0];
        for (let dy = 0; dy < k; dy++) {
          for (let dx = 0; dx < k; dx++) {
            const s = ((y * k + dy) * vp.width + x * k + dx) * 4;
            for (let c = 0; c < 3; c++) acc[c] += src.data[s + c];
          }
        }
        const d = ((oy + y) * sheet.width + ox + x) * 4;
        for (let c = 0; c < 3; c++) sheet.data[d + c] = Math.round(acc[c] / (k * k));
      }
    }
  });
  return PNG.sync.write(sheet);
}

const sources = SOURCES.map((s) => ({
  path: `internal/web/app/${s}`,
  sha256: sha(fs.readFileSync(path.join(app, s))),
}));
const sheets = {};
const sheetEntries = Object.keys(table.RENDER_VIEWPORTS).map((project) => {
  const entries = images.filter((e) => e.project === project);
  entries.forEach((e, n) => {
    e.sheetIndex = n;
  });
  const name = `contact-sheet-${table.RENDER_VIEWPORTS[project].name}.png`;
  sheets[name] = problems.length ? undefined : contactSheet(project, entries);
  return {
    viewport: table.RENDER_VIEWPORTS[project].name,
    path: rel(path.join(evidence, name)),
    sha256: sheets[name] ? sha(sheets[name]) : null,
    columns: 8,
    scale: `1/${SHEET_SCALE[project]}`,
  };
});
const manifest = {
  ticket: table.RENDER_CATALOG_TICKET,
  coreTicket: "CORE-0057",
  spec: "internal/web/app/e2e/render-catalog.spec.ts",
  projects: table.RENDER_VIEWPORTS,
  sources,
  images: images.map(({ project, ...e }) => e),
  player,
  contactSheets: sheetEntries,
};
const json = `${JSON.stringify(manifest, null, 2)}\n`;
const manifestFile = path.join(evidence, "manifest.json");

if (!problems.length && write) {
  fs.mkdirSync(evidence, { recursive: true });
  for (const [name, bytes] of Object.entries(sheets))
    fs.writeFileSync(path.join(evidence, name), bytes);
  fs.writeFileSync(manifestFile, json);
} else if (!problems.length) {
  const committed = fs.existsSync(manifestFile)
    ? JSON.parse(fs.readFileSync(manifestFile, "utf8"))
    : null;
  if (!committed) fail(`${rel(manifestFile)}: missing evidence manifest`);
  const at = (list, key) => new Map((list ?? []).map((e) => [e[key], e.sha256]));
  const was = at(committed?.sources, "path");
  for (const s of sources)
    if (committed && was.get(s.path) !== s.sha256)
      fail(`${s.path}: stale source (evidence recorded another revision)`);
  const shots = at(committed?.images, "baseline");
  for (const e of images)
    if (committed && shots.get(e.baseline) !== e.sha256)
      fail(`${e.baseline}: stale baseline sha256`);
  for (const c of sheetEntries) {
    const file = path.join(root, c.path);
    if (!fs.existsSync(file) || sha(fs.readFileSync(file)) !== c.sha256)
      fail(`${c.path}: stale contact sheet`);
  }
  if (committed && !problems.length && `${JSON.stringify(committed, null, 2)}\n` !== json)
    fail(`${rel(manifestFile)}: stale evidence manifest`);
}

if (problems.length) {
  for (const p of problems) console.error(`render-catalog verify: ${p}`);
  process.exit(1);
}
console.log(
  `render-catalog ${write ? "evidence written" : "verify ok"}: ${images.length} baselines, ${player.length} player states, ${ids.size} catalog ids`,
);

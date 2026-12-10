#!/usr/bin/env node
// Turns a responsive sweep's screenshots and findings.jsonl into one HTML contact sheet:
// a row per view that had findings, a cell per size with its screenshot and what failed there.
//
//   node script/web-responsive-sheet.mjs <shots dir> [--all]
//
// Writes <shots dir>/index.html. --all includes views and sizes without findings.

import { readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";

const args = process.argv.slice(2);
const dir = args.find((a) => !a.startsWith("--"));
if (!dir) {
  console.error("usage: web-responsive-sheet.mjs <shots dir> [--all]");
  process.exit(2);
}
const all = args.includes("--all");

const records = readFileSync(join(dir, "findings.jsonl"), "utf8")
  .split("\n")
  .filter(Boolean)
  .map((line) => JSON.parse(line));

const views = new Map();
for (const r of records) {
  if (!views.has(r.view)) views.set(r.view, []);
  views.get(r.view).push(r);
}

const esc = (s) =>
  String(s).replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]);

let failingCells = 0;
let totalCells = 0;
const rows = [];
for (const [view, recs] of views) {
  totalCells += recs.filter((r) => r.shot).length;
  const failing = recs.filter((r) => r.findings.length > 0);
  failingCells += failing.filter((r) => r.shot).length;
  if (!all && failing.length === 0) continue;
  const cells = (all ? recs : failing)
    .map((r) => {
      const img = r.shot
        ? `<a href="${esc(relative(dir, r.shot))}"><img loading="lazy" src="${esc(relative(dir, r.shot))}"></a>`
        : "";
      const list = r.findings
        .map((f) => `<li><b>${esc(f.check)}</b> ${esc(f.detail)}</li>`)
        .join("");
      return `<figure class="${r.findings.length ? "bad" : "ok"}">${img}<figcaption>${esc(r.size)}<ul>${list}</ul></figcaption></figure>`;
    })
    .join("");
  rows.push(`<section><h2>${esc(view)}</h2><div class="cells">${cells}</div></section>`);
}

const checks = {};
for (const r of records) for (const f of r.findings) checks[f.check] = (checks[f.check] ?? 0) + 1;

const html = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Responsive sweep</title>
<style>
body{font:14px system-ui,sans-serif;margin:24px;background:#111;color:#eee}
h1{margin:0 0 4px}h2{font-size:16px;margin:24px 0 8px}
.cells{display:flex;flex-wrap:wrap;gap:12px;align-items:flex-start}
figure{margin:0;width:260px;background:#1c1c1c;border:2px solid #333;border-radius:6px;overflow:hidden}
figure.bad{border-color:#c0392b}
img{display:block;width:100%;height:auto;max-height:420px;object-fit:contain;object-position:top;background:#000}
figcaption{padding:6px 8px;font-size:12px}ul{margin:4px 0 0;padding-left:16px}li{word-break:break-word}
</style></head><body>
<h1>Responsive sweep</h1>
<p>${views.size} views, ${totalCells} view×size checkpoints, ${failingCells} with findings.
By check: ${Object.entries(checks)
  .map(([k, v]) => `${esc(k)} ${v}`)
  .join(", ")}.</p>
${rows.join("\n")}
</body></html>
`;
writeFileSync(join(dir, "index.html"), html);
console.log(`${join(dir, "index.html")}: ${views.size} views, ${totalCells} checkpoints, ${failingCells} failing`);

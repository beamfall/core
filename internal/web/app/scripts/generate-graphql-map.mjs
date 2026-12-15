#!/usr/bin/env node
// Zero-dependency Node ESM script that scans `src/lib/graphql/` (and `../../graph/`
// when present in the core checkout) to generate a self-contained dark-theme
// interactive HTML + Mermaid GraphQL operations & type map (`graphql-map.html`).
//
//   node scripts/generate-graphql-map.mjs
//   node scripts/generate-graphql-map.mjs --out graphql-map.html

import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const APP_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const GRAPHQL_SRC_DIR = join(APP_DIR, "src", "lib", "graphql");
const GO_GRAPH_DIR = resolve(APP_DIR, "../../graph");

function parseOutFlag(argv) {
  const idx = argv.indexOf("--out");
  if (idx !== -1 && argv[idx + 1]) {
    return resolve(APP_DIR, argv[idx + 1]);
  }
  return join(APP_DIR, "graphql-map.html");
}

function escapeHtml(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

function safeJsonEmbed(data) {
  return JSON.stringify(data).replaceAll("<", "\\u003c").replaceAll(">", "\\u003e");
}

function sanitizeMermaidId(raw) {
  const cleaned = String(raw).replace(/[^A-Za-z0-9_]/g, "_");
  return /^[A-Za-z]/.test(cleaned) ? cleaned : `n_${cleaned}`;
}

/**
 * Extract top-level GraphQL root fields inside the outer `{ ... }` block of an operation.
 */
function extractRootFields(body) {
  const fields = new Set();
  let depth = 0;
  let i = 0;
  while (i < body.length) {
    const ch = body[i];
    if (ch === "{") {
      depth += 1;
      i += 1;
      continue;
    }
    if (ch === "}") {
      depth -= 1;
      if (depth < 0) break;
      i += 1;
      continue;
    }
    if (ch === "(") {
      let parenDepth = 1;
      i += 1;
      while (i < body.length && parenDepth > 0) {
        if (body[i] === "(") parenDepth += 1;
        else if (body[i] === ")") parenDepth -= 1;
        i += 1;
      }
      continue;
    }
    if (ch === "$" && body[i + 1] === "{") {
      let interpDepth = 1;
      i += 2;
      while (i < body.length && interpDepth > 0) {
        if (body[i] === "{") interpDepth += 1;
        else if (body[i] === "}") interpDepth -= 1;
        i += 1;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      const quote = ch;
      i += 1;
      while (i < body.length && body[i] !== quote) {
        if (body[i] === "\\") i += 1;
        i += 1;
      }
      i += 1;
      continue;
    }
    if (depth === 0 && /[A-Za-z_]/.test(ch)) {
      const match = body
        .slice(i)
        .match(/^([A-Za-z_][A-Za-z0-9_]*)(?:\s*:\s*([A-Za-z_][A-Za-z0-9_]*))?/);
      if (match) {
        const fieldName = match[2] ?? match[1];
        if (!fieldName.startsWith("__")) {
          fields.add(fieldName);
        }
        i += match[0].length;
        continue;
      }
    }
    i += 1;
  }
  return [...fields];
}

function scanOperationBody(source, openBraceIdx) {
  let depth = 1;
  let i = openBraceIdx + 1;
  while (i < source.length && depth > 0) {
    const ch = source[i];
    if (ch === "{") depth += 1;
    else if (ch === "}") depth -= 1;
    i += 1;
  }
  return source.slice(openBraceIdx + 1, Math.max(openBraceIdx + 1, i - 1));
}

function parseGraphqlOperations(fileName, source) {
  const operations = [];
  const seen = new Set();
  const opRe = /\b(query|mutation|subscription)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(\([^)]*\))?\s*\{/g;

  for (const match of source.matchAll(opRe)) {
    const kind = match[1];
    const name = match[2];
    const rawVars = (match[3] ?? "").trim();
    const openBraceIdx = (match.index ?? 0) + match[0].length - 1;
    const body = scanOperationBody(source, openBraceIdx);
    const rootFields = extractRootFields(body);
    const key = `${kind}:${name}`;
    if (seen.has(key)) continue;
    seen.add(key);

    const variables = [];
    if (rawVars.length > 2) {
      for (const v of rawVars.slice(1, -1).split(",")) {
        const trimmed = v.trim();
        if (trimmed) variables.push(trimmed);
      }
    }

    operations.push({
      kind,
      name,
      module: basename(fileName, ".ts"),
      file: fileName,
      variables,
      rootFields,
    });
  }
  return operations;
}

function parseGraphqlTypes(fileName, source) {
  const types = [];
  const typeRe =
    /^export\s+(interface|type|enum)\s+([A-Za-z_][A-Za-z0-9_]*)(?:\s+extends\s+([^{=]+))?/gm;

  for (const match of source.matchAll(typeRe)) {
    const kind = match[1];
    const name = match[2];
    const extendsRaw = (match[3] ?? "").trim();
    const startIdx = match.index ?? 0;
    const snippetEnd = Math.min(source.length, startIdx + 1200);
    const snippet = source.slice(startIdx, snippetEnd);

    const refs = new Set();
    if (extendsRaw) {
      for (const part of extendsRaw.split(",")) {
        const cleaned = part.trim().replace(/<.*>$/, "");
        if (/^[A-Z][A-Za-z0-9_]*$/.test(cleaned)) refs.add(cleaned);
      }
    }

    if (kind === "interface") {
      const openIdx = snippet.indexOf("{");
      if (openIdx !== -1) {
        const body = scanOperationBody(snippet, openIdx);
        for (const propMatch of body.matchAll(/:\s*(?:readonly\s+)?([A-Z][A-Za-z0-9_]*)/g)) {
          const ref = propMatch[1];
          if (
            ref !== name &&
            !["Record", "ReadonlyArray", "Array", "Promise", "Partial", "Omit", "Pick"].includes(
              ref,
            )
          ) {
            refs.add(ref);
          }
        }
      }
    }

    types.push({
      kind,
      name,
      module: basename(fileName, ".ts"),
      file: fileName,
      refs: [...refs].sort(),
    });
  }
  return types;
}

function parseExportedFunctions(fileName, source) {
  const fns = [];
  const fnRe = /^export\s+(?:async\s+)?function\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(/gm;
  for (const match of source.matchAll(fnRe)) {
    fns.push({
      name: match[1],
      module: basename(fileName, ".ts"),
      file: fileName,
    });
  }
  return fns;
}

function parseBackendGraphHandlers(graphDir) {
  if (!existsSync(graphDir)) {
    return { available: false, fields: [] };
  }
  const fields = [];
  const seen = new Set();
  const goFiles = readdirSync(graphDir)
    .filter((name) => name.endsWith(".go") && !name.endsWith("_test.go"))
    .sort();

  const handlerRe =
    /newFieldHandler\(\s*"([^"]+)"\s*,\s*"[^"]*"\s*,\s*(fieldRead|fieldMutation)\s*,\s*([^,\n)]+)/g;

  for (const file of goFiles) {
    const content = readFileSync(join(graphDir, file), "utf8");
    for (const match of content.matchAll(handlerRe)) {
      const name = match[1];
      const kind = match[2] === "fieldMutation" ? "mutation" : "query";
      const rolesRaw = match[3].trim();
      const key = `${kind}:${name}`;
      if (seen.has(key)) continue;
      seen.add(key);

      const roles = rolesRaw
        .split("|")
        .map((r) => r.trim().replace(/^role/, "").toLowerCase())
        .filter(Boolean);

      fields.push({
        name,
        kind,
        roles,
        sourceFile: `internal/graph/${file}`,
      });
    }
  }

  fields.sort((a, b) => a.name.localeCompare(b.name));
  return { available: true, fields };
}

function buildOverviewMermaid(modulesSummary, operations) {
  const lines = ["flowchart LR"];
  lines.push('  WebApp["Web GraphQL Layer<br/>src/lib/graphql"]:::root');
  for (const mod of modulesSummary) {
    const modId = sanitizeMermaidId(`mod_${mod.name}`);
    lines.push(
      `  ${modId}["${mod.name}.ts<br/>${mod.queries}Q / ${mod.mutations}M / ${mod.types}T"]:::mod`,
    );
    lines.push(`  WebApp --> ${modId}`);
  }
  const topOps = operations.slice(0, 18);
  for (const op of topOps) {
    const modId = sanitizeMermaidId(`mod_${op.module}`);
    const opId = sanitizeMermaidId(`op_${op.module}_${op.name}`);
    const cls = op.kind === "mutation" ? "mut" : op.kind === "subscription" ? "sub" : "qry";
    lines.push(`  ${opId}["${op.kind}: ${op.name}"]:::${cls}`);
    lines.push(`  ${modId} --> ${opId}`);
  }
  lines.push("  classDef root fill:#1e293b,stroke:#38bdf8,color:#f8fafc;");
  lines.push("  classDef mod fill:#0f172a,stroke:#64748b,color:#e2e8f0;");
  lines.push("  classDef qry fill:#064e3b,stroke:#34d399,color:#ecfdf5;");
  lines.push("  classDef mut fill:#4c1d95,stroke:#a78bfa,color:#f5f3ff;");
  lines.push("  classDef sub fill:#78350f,stroke:#fbbf24,color:#fffbeb;");
  return lines.join("\n");
}

function buildModuleMermaid(moduleName, moduleOps, moduleTypes) {
  const lines = ["flowchart LR"];
  const modId = sanitizeMermaidId(`m_${moduleName}`);
  lines.push(`  ${modId}["${moduleName}.ts"]:::mod`);

  for (const op of moduleOps.slice(0, 35)) {
    const opId = sanitizeMermaidId(`o_${op.name}`);
    const cls = op.kind === "mutation" ? "mut" : op.kind === "subscription" ? "sub" : "qry";
    lines.push(`  ${opId}["${op.kind} ${op.name}"]:::${cls}`);
    lines.push(`  ${modId} --> ${opId}`);
    for (const field of op.rootFields.slice(0, 4)) {
      const fId = sanitizeMermaidId(`f_${field}`);
      lines.push(`  ${fId}(["${field}"]):::fld`);
      lines.push(`  ${opId} --> ${fId}`);
    }
  }

  for (const t of moduleTypes.slice(0, 16)) {
    const tId = sanitizeMermaidId(`t_${t.name}`);
    lines.push(`  ${tId}[/"${t.kind} ${t.name}"/]:::typ`);
    for (const ref of t.refs.slice(0, 3)) {
      const rId = sanitizeMermaidId(`t_${ref}`);
      lines.push(`  ${tId} -.-> ${rId}`);
    }
  }

  lines.push("  classDef mod fill:#0f172a,stroke:#38bdf8,color:#f8fafc;");
  lines.push("  classDef qry fill:#064e3b,stroke:#34d399,color:#ecfdf5;");
  lines.push("  classDef mut fill:#4c1d95,stroke:#a78bfa,color:#f5f3ff;");
  lines.push("  classDef sub fill:#78350f,stroke:#fbbf24,color:#fffbeb;");
  lines.push("  classDef fld fill:#1e293b,stroke:#94a3b8,color:#e2e8f0;");
  lines.push("  classDef typ fill:#172554,stroke:#60a5fa,color:#eff6ff;");
  return lines.join("\n");
}

function collectGraphqlMap() {
  if (!existsSync(GRAPHQL_SRC_DIR)) {
    throw new Error(`GraphQL source directory not found: ${GRAPHQL_SRC_DIR}`);
  }

  const tsFiles = readdirSync(GRAPHQL_SRC_DIR)
    .filter((name) => name.endsWith(".ts") && !/\.(?:test|spec)\.ts$/.test(name))
    .sort();

  const operations = [];
  const types = [];
  const functions = [];

  for (const file of tsFiles) {
    const content = readFileSync(join(GRAPHQL_SRC_DIR, file), "utf8");
    operations.push(...parseGraphqlOperations(file, content));
    types.push(...parseGraphqlTypes(file, content));
    functions.push(...parseExportedFunctions(file, content));
  }

  const backend = parseBackendGraphHandlers(GO_GRAPH_DIR);
  const usedRootFields = new Set(operations.flatMap((op) => op.rootFields));
  const backendFieldsWithCoverage = backend.fields.map((f) => ({
    ...f,
    usedByWeb: usedRootFields.has(f.name),
  }));

  const moduleNames = [...new Set(tsFiles.map((f) => basename(f, ".ts")))].filter(
    (name) => name !== "index",
  );

  const modules = moduleNames.map((name) => {
    const modOps = operations.filter((op) => op.module === name);
    const modTypes = types.filter((t) => t.module === name);
    const modFns = functions.filter((fn) => fn.module === name);
    return {
      name,
      queries: modOps.filter((op) => op.kind === "query").length,
      mutations: modOps.filter((op) => op.kind === "mutation").length,
      subscriptions: modOps.filter((op) => op.kind === "subscription").length,
      types: modTypes.length,
      functions: modFns.length,
      mermaid: buildModuleMermaid(name, modOps, modTypes),
    };
  });

  const overviewMermaid = buildOverviewMermaid(modules, operations);

  return {
    generatedAt: new Date().toISOString(),
    stats: {
      modules: modules.length,
      operations: operations.length,
      queries: operations.filter((o) => o.kind === "query").length,
      mutations: operations.filter((o) => o.kind === "mutation").length,
      subscriptions: operations.filter((o) => o.kind === "subscription").length,
      types: types.length,
      functions: functions.length,
      backendAvailable: backend.available,
      backendFields: backendFieldsWithCoverage.length,
      backendCoveredByWeb: backendFieldsWithCoverage.filter((f) => f.usedByWeb).length,
    },
    modules,
    operations,
    types,
    functions,
    backendFields: backendFieldsWithCoverage,
    overviewMermaid,
  };
}

function renderHtml(model) {
  return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Beamfall GraphQL Operations &amp; Type Map</title>
  <style>
    :root {
      color-scheme: dark;
      --bg: #0b0f17;
      --surface: #111827;
      --surface-raised: #1a2335;
      --border: #273248;
      --text: #e5edf8;
      --muted: #93a4bf;
      --accent: #38bdf8;
      --query: #34d399;
      --mutation: #a78bfa;
      --subscription: #fbbf24;
      --type: #60a5fa;
      --danger: #f87171;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
      background: var(--bg);
      color: var(--text);
      line-height: 1.5;
    }
    header {
      padding: 24px 28px 18px;
      border-bottom: 1px solid var(--border);
      background: var(--surface);
    }
    h1 {
      margin: 0 0 6px;
      font-size: 20px;
      font-weight: 600;
      letter-spacing: -0.01em;
    }
    .subtitle {
      margin: 0;
      color: var(--muted);
      font-size: 13px;
    }
    .stats {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
      gap: 12px;
      padding: 18px 28px;
    }
    .stat-card {
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 12px 14px;
    }
    .stat-value {
      font-size: 22px;
      font-weight: 700;
      color: var(--text);
    }
    .stat-label {
      font-size: 12px;
      color: var(--muted);
    }
    .toolbar {
      display: flex;
      flex-wrap: wrap;
      gap: 10px;
      align-items: center;
      padding: 0 28px 16px;
    }
    input[type="search"], select {
      background: var(--surface);
      color: var(--text);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 8px 12px;
      font-size: 13px;
      outline: none;
    }
    input[type="search"] { min-width: 260px; flex: 1; max-width: 420px; }
    input[type="search"]:focus, select:focus { border-color: var(--accent); }
    .tabs {
      display: flex;
      flex-wrap: wrap;
      gap: 6px;
    }
    .tab-btn {
      background: var(--surface);
      color: var(--muted);
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 7px 12px;
      font-size: 13px;
      font-weight: 500;
      cursor: pointer;
    }
    .tab-btn[aria-selected="true"] {
      background: var(--surface-raised);
      color: var(--text);
      border-color: var(--accent);
    }
    main {
      padding: 0 28px 40px;
    }
    .panel { display: none; }
    .panel.active { display: block; }
    .card {
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: 10px;
      padding: 16px;
      margin-bottom: 16px;
      overflow-x: auto;
    }
    .card-header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 12px;
      margin-bottom: 12px;
    }
    .card-title {
      margin: 0;
      font-size: 15px;
      font-weight: 600;
    }
    .badge {
      display: inline-block;
      padding: 2px 8px;
      border-radius: 999px;
      font-size: 11px;
      font-weight: 600;
      text-transform: uppercase;
      letter-spacing: 0.03em;
      border: 1px solid transparent;
    }
    .badge-query { color: var(--query); border-color: #065f46; background: #022c22; }
    .badge-mutation { color: var(--mutation); border-color: #5b21b6; background: #2e1065; }
    .badge-subscription { color: var(--subscription); border-color: #92400e; background: #451a03; }
    .badge-type { color: var(--type); border-color: #1e40af; background: #172554; }
    .badge-covered { color: var(--query); border-color: #065f46; background: #022c22; }
    .badge-unused { color: var(--muted); border-color: var(--border); background: var(--surface-raised); }
    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 13px;
    }
    th, td {
      text-align: left;
      padding: 9px 10px;
      border-bottom: 1px solid var(--border);
      vertical-align: top;
    }
    th {
      color: var(--muted);
      font-weight: 600;
      font-size: 12px;
    }
    code {
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
      font-size: 12px;
      color: #bae6fd;
    }
    pre.mermaid-raw {
      background: #070a10;
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 12px;
      font-size: 12px;
      overflow-x: auto;
      color: var(--muted);
    }
    .mermaid-box {
      background: #070a10;
      border: 1px solid var(--border);
      border-radius: 8px;
      padding: 16px;
      overflow-x: auto;
    }
    .btn-ghost {
      background: var(--surface-raised);
      color: var(--text);
      border: 1px solid var(--border);
      border-radius: 6px;
      padding: 5px 10px;
      font-size: 12px;
      cursor: pointer;
    }
    .btn-ghost:hover { border-color: var(--accent); }
    .pill-list {
      display: flex;
      flex-wrap: wrap;
      gap: 4px;
    }
    .pill {
      background: var(--surface-raised);
      border: 1px solid var(--border);
      border-radius: 6px;
      padding: 1px 6px;
      font-size: 11px;
      font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
      color: var(--text);
    }
  </style>
</head>
<body>
  <header>
    <h1>Beamfall GraphQL Operations &amp; Type Map</h1>
    <p class="subtitle">
      Generated ${escapeHtml(model.generatedAt)} from <code>src/lib/graphql/</code>${model.stats.backendAvailable ? " and <code>internal/graph/</code>" : ""}
    </p>
  </header>

  <section class="stats" aria-label="GraphQL summary metrics">
    <div class="stat-card"><div class="stat-value">${model.stats.modules}</div><div class="stat-label">TS GraphQL Modules</div></div>
    <div class="stat-card"><div class="stat-value">${model.stats.operations}</div><div class="stat-label">Operations (${model.stats.queries}Q / ${model.stats.mutations}M / ${model.stats.subscriptions}S)</div></div>
    <div class="stat-card"><div class="stat-value">${model.stats.types}</div><div class="stat-label">Exported Types</div></div>
    <div class="stat-card"><div class="stat-value">${model.stats.functions}</div><div class="stat-label">Client Functions</div></div>
    <div class="stat-card"><div class="stat-value">${model.stats.backendAvailable ? `${model.stats.backendCoveredByWeb}/${model.stats.backendFields}` : "N/A"}</div><div class="stat-label">Backend Fields Referenced</div></div>
  </section>

  <section class="toolbar" aria-label="Filter and view controls">
    <input id="search-input" type="search" placeholder="Filter operations, root fields, or types..." aria-label="Filter GraphQL items" />
    <select id="module-filter" aria-label="Filter by module">
      <option value="all">All modules (${model.modules.length})</option>
      ${model.modules.map((m) => `<option value="${escapeHtml(m.name)}">${escapeHtml(m.name)} (${m.queries}Q/${m.mutations}M/${m.types}T)</option>`).join("")}
    </select>
    <select id="kind-filter" aria-label="Filter by operation kind">
      <option value="all">All kinds</option>
      <option value="query">Queries</option>
      <option value="mutation">Mutations</option>
      <option value="subscription">Subscriptions</option>
    </select>
    <div class="tabs" role="tablist" aria-label="Map views">
      <button class="tab-btn" role="tab" data-tab="operations" aria-selected="true">Operations</button>
      <button class="tab-btn" role="tab" data-tab="types" aria-selected="false">Types</button>
      <button class="tab-btn" role="tab" data-tab="mermaid" aria-selected="false">Mermaid Diagrams</button>
      <button class="tab-btn" role="tab" data-tab="backend" aria-selected="false">Backend Coverage</button>
    </div>
  </section>

  <main>
    <section id="panel-operations" class="panel active" role="tabpanel">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">GraphQL Operations (<span id="ops-count">${model.operations.length}</span>)</h2>
        </div>
        <table>
          <thead>
            <tr>
              <th>Kind</th>
              <th>Operation</th>
              <th>Module</th>
              <th>Root Fields</th>
              <th>Variables</th>
            </tr>
          </thead>
          <tbody id="ops-tbody"></tbody>
        </table>
      </div>
    </section>

    <section id="panel-types" class="panel" role="tabpanel">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Exported TypeScript Contracts (<span id="types-count">${model.types.length}</span>)</h2>
        </div>
        <table>
          <thead>
            <tr>
              <th>Kind</th>
              <th>Type</th>
              <th>Module</th>
              <th>Referenced Types</th>
            </tr>
          </thead>
          <tbody id="types-tbody"></tbody>
        </table>
      </div>
    </section>

    <section id="panel-mermaid" class="panel" role="tabpanel">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Overview Architecture Diagram</h2>
          <button class="btn-ghost" id="copy-overview-mermaid" type="button">Copy Mermaid</button>
        </div>
        <div id="mermaid-overview" class="mermaid-box"></div>
        <details style="margin-top: 10px;">
          <summary style="cursor: pointer; color: var(--muted); font-size: 12px;">Raw Mermaid source</summary>
          <pre id="mermaid-overview-raw" class="mermaid-raw">${escapeHtml(model.overviewMermaid)}</pre>
        </details>
      </div>
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Module Operation &amp; Type Map</h2>
          <div style="display: flex; gap: 8px; align-items: center;">
            <select id="mermaid-module-select" aria-label="Select module diagram">
              ${model.modules.map((m) => `<option value="${escapeHtml(m.name)}">${escapeHtml(m.name)}.ts</option>`).join("")}
            </select>
            <button class="btn-ghost" id="copy-module-mermaid" type="button">Copy Mermaid</button>
          </div>
        </div>
        <div id="mermaid-module" class="mermaid-box"></div>
        <details style="margin-top: 10px;">
          <summary style="cursor: pointer; color: var(--muted); font-size: 12px;">Raw Mermaid source</summary>
          <pre id="mermaid-module-raw" class="mermaid-raw"></pre>
        </details>
      </div>
    </section>

    <section id="panel-backend" class="panel" role="tabpanel">
      <div class="card">
        <div class="card-header">
          <h2 class="card-title">Go Dispatcher Coverage (<span id="backend-count">${model.backendFields.length}</span>)</h2>
        </div>
        <table>
          <thead>
            <tr>
              <th>Kind</th>
              <th>Field</th>
              <th>Roles</th>
              <th>Web Usage</th>
              <th>Source</th>
            </tr>
          </thead>
          <tbody id="backend-tbody"></tbody>
        </table>
      </div>
    </section>
  </main>

  <script id="graphql-data" type="application/json">${safeJsonEmbed(model)}</script>
  <script type="module">
    const data = JSON.parse(document.getElementById("graphql-data").textContent);
    const searchEl = document.getElementById("search-input");
    const modEl = document.getElementById("module-filter");
    const kindEl = document.getElementById("kind-filter");
    const opsBody = document.getElementById("ops-tbody");
    const typesBody = document.getElementById("types-tbody");
    const backendBody = document.getElementById("backend-tbody");
    const opsCount = document.getElementById("ops-count");
    const typesCount = document.getElementById("types-count");
    const backendCount = document.getElementById("backend-count");
    const modDiagramSelect = document.getElementById("mermaid-module-select");

    function esc(s) {
      return String(s)
        .replaceAll("&", "&amp;")
        .replaceAll("<", "&lt;")
        .replaceAll(">", "&gt;")
        .replaceAll('"', "&quot;");
    }

    function renderTables() {
      const q = searchEl.value.trim().toLowerCase();
      const mod = modEl.value;
      const kind = kindEl.value;

      const ops = data.operations.filter((op) => {
        if (mod !== "all" && op.module !== mod) return false;
        if (kind !== "all" && op.kind !== kind) return false;
        if (!q) return true;
        return (
          op.name.toLowerCase().includes(q) ||
          op.module.toLowerCase().includes(q) ||
          op.rootFields.some((f) => f.toLowerCase().includes(q))
        );
      });
      opsCount.textContent = String(ops.length);
      opsBody.innerHTML = ops
        .map(
          (op) => \`<tr>
            <td><span class="badge badge-\${esc(op.kind)}">\${esc(op.kind)}</span></td>
            <td><code>\${esc(op.name)}</code></td>
            <td><code>\${esc(op.file)}</code></td>
            <td><div class="pill-list">\${op.rootFields.map((f) => \`<span class="pill">\${esc(f)}</span>\`).join("")}</div></td>
            <td><div class="pill-list">\${op.variables.map((v) => \`<span class="pill">\${esc(v)}</span>\`).join("")}</div></td>
          </tr>\`,
        )
        .join("");

      const filteredTypes = data.types.filter((t) => {
        if (mod !== "all" && t.module !== mod) return false;
        if (!q) return true;
        return (
          t.name.toLowerCase().includes(q) ||
          t.module.toLowerCase().includes(q) ||
          t.refs.some((r) => r.toLowerCase().includes(q))
        );
      });
      typesCount.textContent = String(filteredTypes.length);
      typesBody.innerHTML = filteredTypes
        .map(
          (t) => \`<tr>
            <td><span class="badge badge-type">\${esc(t.kind)}</span></td>
            <td><code>\${esc(t.name)}</code></td>
            <td><code>\${esc(t.file)}</code></td>
            <td><div class="pill-list">\${t.refs.map((r) => \`<span class="pill">\${esc(r)}</span>\`).join("")}</div></td>
          </tr>\`,
        )
        .join("");

      const filteredBackend = data.backendFields.filter((f) => {
        if (kind !== "all" && f.kind !== kind) return false;
        if (!q) return true;
        return f.name.toLowerCase().includes(q) || f.sourceFile.toLowerCase().includes(q);
      });
      backendCount.textContent = String(filteredBackend.length);
      backendBody.innerHTML = filteredBackend
        .map(
          (f) => \`<tr>
            <td><span class="badge badge-\${esc(f.kind)}">\${esc(f.kind)}</span></td>
            <td><code>\${esc(f.name)}</code></td>
            <td><div class="pill-list">\${f.roles.map((r) => \`<span class="pill">\${esc(r)}</span>\`).join("")}</div></td>
            <td><span class="badge \${f.usedByWeb ? "badge-covered" : "badge-unused"}">\${f.usedByWeb ? "referenced" : "unreferenced"}</span></td>
            <td><code>\${esc(f.sourceFile)}</code></td>
          </tr>\`,
        )
        .join("");
    }

    let mermaidApi = null;
    async function renderMermaidBox(containerId, sourceText) {
      const box = document.getElementById(containerId);
      if (!mermaidApi) {
        try {
          const mod = await import("https://cdn.jsdelivr.net/npm/mermaid@11/dist/mermaid.esm.min.mjs");
          mermaidApi = mod.default;
          mermaidApi.initialize({ startOnLoad: false, theme: "dark", securityLevel: "loose" });
        } catch {
          box.innerHTML = \`<pre class="mermaid-raw">\${esc(sourceText)}</pre>\`;
          return;
        }
      }
      try {
        const { svg } = await mermaidApi.render(\`svg-\${containerId}-\${Date.now()}\`, sourceText);
        box.innerHTML = svg;
      } catch {
        box.innerHTML = \`<pre class="mermaid-raw">\${esc(sourceText)}</pre>\`;
      }
    }

    async function renderSelectedModuleDiagram() {
      const modName = modDiagramSelect.value;
      const found = data.modules.find((m) => m.name === modName);
      const src = found ? found.mermaid : "flowchart LR\\n  Empty[No module selected]";
      document.getElementById("mermaid-module-raw").textContent = src;
      await renderMermaidBox("mermaid-module", src);
    }

    for (const btn of document.querySelectorAll(".tab-btn")) {
      btn.addEventListener("click", async () => {
        const target = btn.dataset.tab;
        for (const b of document.querySelectorAll(".tab-btn")) {
          b.setAttribute("aria-selected", String(b === btn));
        }
        for (const p of document.querySelectorAll(".panel")) {
          p.classList.toggle("active", p.id === \`panel-\${target}\`);
        }
        if (target === "mermaid") {
          await renderMermaidBox("mermaid-overview", data.overviewMermaid);
          await renderSelectedModuleDiagram();
        }
      });
    }

    document.getElementById("copy-overview-mermaid").addEventListener("click", () => {
      navigator.clipboard?.writeText(data.overviewMermaid);
    });
    document.getElementById("copy-module-mermaid").addEventListener("click", () => {
      const src = document.getElementById("mermaid-module-raw").textContent || "";
      navigator.clipboard?.writeText(src);
    });

    modDiagramSelect.addEventListener("change", () => void renderSelectedModuleDiagram());
    searchEl.addEventListener("input", renderTables);
    modEl.addEventListener("change", renderTables);
    kindEl.addEventListener("change", renderTables);

    renderTables();
  </script>
</body>
</html>
`;
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const outPath = parseOutFlag(process.argv);
  const model = collectGraphqlMap();
  const html = renderHtml(model);
  writeFileSync(outPath, html, "utf8");
  console.log(
    `Generated ${outPath} (${model.stats.operations} operations, ${model.stats.types} types, ${model.stats.backendFields} backend fields)`,
  );
}

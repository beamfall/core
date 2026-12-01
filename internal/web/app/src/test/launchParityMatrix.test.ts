import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// GCR-001-B/GCR-001-C launch parity matrix gate (ADR-0061, CORE-0682).
// e2e/launch-parity-matrix.json maps every GCR-001-A launch task (LM-001…LM-031)
// to its served web route and the Playwright tests that exercise it. This check
// runs with the web unit suite, so it is part of `make gate`: a row whose test
// is deleted, renamed, skipped or marked fixme fails here, and a row can only be
// `closed` on named tests. Open rows name the ticket that owns closing them.
// The tests themselves run (and must pass) in the Playwright suites.
//
// feature:web-launch-parity-matrix

const here = dirname(fileURLToPath(import.meta.url));
const e2eDir = resolve(here, "../../e2e");
const LAUNCH_TASKS = 31;

interface Evidence {
  spec: string;
  test: string;
}

interface Row {
  id: string;
  task: string;
  route: string;
  status: string;
  owner?: string;
  evidence: Evidence[];
}

interface Matrix {
  rows: Row[];
}

type SpecSource = (spec: string) => string | undefined;

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

// A live Playwright test: `test("title"` with no `.skip`/`.fixme` modifier.
function declares(source: string, title: string, modifier: string): boolean {
  const quoted = `(["'\`])${escapeRegExp(title)}\\1`;
  return new RegExp(`(?<![\\w.])test${modifier}\\(\\s*${quoted}`).test(source);
}

function evidenceViolations(row: Row, specSource: SpecSource): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  for (const { spec, test } of row.evidence) {
    const key = `${spec}\u0000${test}`;
    if (seen.has(key)) out.push(`${row.id}: ${spec} "${test}" is listed twice`);
    seen.add(key);
    if (!/^[\w.-]+\.spec\.ts$/.test(spec)) {
      out.push(`${row.id}: ${spec} is not a Playwright spec under e2e/`);
      continue;
    }
    const source = specSource(spec);
    if (source === undefined) {
      out.push(`${row.id}: ${spec} does not exist`);
    } else if (declares(source, test, "\\.(?:skip|fixme)")) {
      out.push(`${row.id}: ${spec} "${test}" is skipped`);
    } else if (!declares(source, test, "")) {
      out.push(`${row.id}: ${spec} has no test "${test}"`);
    }
  }
  return out;
}

function rowViolations(row: Row, specSource: SpecSource): string[] {
  const out: string[] = [];
  if (!row.task?.trim()) out.push(`${row.id}: task is empty`);
  if (!row.route?.startsWith("/web/")) out.push(`${row.id}: route must be a served /web/ route`);
  if (row.status === "closed") {
    if (row.evidence.length === 0) out.push(`${row.id}: closed without a passing test`);
    if (row.owner) out.push(`${row.id}: a closed row has no owner ticket`);
  } else if (row.status === "open") {
    if (!/^CORE-\d{4}$/.test(row.owner ?? "")) out.push(`${row.id}: open without an owner ticket`);
  } else {
    out.push(`${row.id}: status must be open or closed`);
  }
  return [...out, ...evidenceViolations(row, specSource)];
}

function matrixViolations(matrix: Matrix, specSource: SpecSource): string[] {
  const ids = matrix.rows.map((row) => row.id);
  const want = Array.from(
    { length: LAUNCH_TASKS },
    (_, i) => `LM-${String(i + 1).padStart(3, "0")}`,
  );
  const out: string[] = [];
  if (ids.join(",") !== want.join(",")) {
    const missing = want.filter((id) => !ids.includes(id));
    const extra = ids.filter((id, i) => !want.includes(id) || ids.indexOf(id) !== i);
    out.push(
      `rows must be LM-001…${want[want.length - 1]} in order; missing [${missing}] extra [${extra}]`,
    );
  }
  return [...out, ...matrix.rows.flatMap((row) => rowViolations(row, specSource))];
}

const committed = JSON.parse(
  readFileSync(resolve(e2eDir, "launch-parity-matrix.json"), "utf8"),
) as Matrix;
const onDisk: SpecSource = (spec) => {
  const path = resolve(e2eDir, spec);
  return existsSync(path) ? readFileSync(path, "utf8") : undefined;
};

describe("launch parity matrix (GCR-001-C)", () => {
  it("maps every launch task to a served route and live Playwright tests", () => {
    expect(matrixViolations(committed, onDisk)).toEqual([]);
  });
});

describe("launch parity matrix check discriminates (red proofs)", () => {
  const spec =
    'test("saves a tag", async () => {});\ntest("restores from Trash", async () => {});\n';
  const sources: Record<string, string> = { "tags.spec.ts": spec };
  const fixture = (): Matrix => ({
    rows: Array.from({ length: LAUNCH_TASKS }, (_, i) => ({
      id: `LM-${String(i + 1).padStart(3, "0")}`,
      task: "Task",
      route: "/web/manage/tags",
      status: "open",
      owner: "CORE-0682",
      evidence: [],
    })),
  });
  const check = (matrix: Matrix, files = sources) =>
    matrixViolations(matrix, (name) => files[name]);
  const withEvidence = (title: string): Matrix => {
    const matrix = fixture();
    matrix.rows[4] = { ...matrix.rows[4], status: "closed", owner: undefined };
    matrix.rows[4].evidence = [{ spec: "tags.spec.ts", test: title }];
    return matrix;
  };

  it("accepts a closed row whose test is live", () => {
    expect(check(withEvidence("saves a tag"))).toEqual([]);
  });

  it("fails when a row's test is removed", () => {
    const removed = { "tags.spec.ts": 'test("restores from Trash", async () => {});\n' };
    expect(check(withEvidence("saves a tag"), removed)).toEqual([
      'LM-005: tags.spec.ts has no test "saves a tag"',
    ]);
  });

  it.each(["skip", "fixme"])("fails when a row's test is marked %s", (modifier) => {
    const marked = { "tags.spec.ts": spec.replace('test("saves', `test.${modifier}("saves`) };
    expect(check(withEvidence("saves a tag"), marked)).toEqual([
      'LM-005: tags.spec.ts "saves a tag" is skipped',
    ]);
  });

  it("fails when a row's spec is missing or outside e2e", () => {
    const matrix = withEvidence("saves a tag");
    matrix.rows[4].evidence = [
      { spec: "gone.spec.ts", test: "saves a tag" },
      { spec: "../src/x.spec.ts", test: "saves a tag" },
    ];
    expect(check(matrix)).toEqual([
      "LM-005: gone.spec.ts does not exist",
      "LM-005: ../src/x.spec.ts is not a Playwright spec under e2e/",
    ]);
  });

  it("fails when a row is closed with no test or open with no owner", () => {
    const matrix = fixture();
    matrix.rows[0] = { ...matrix.rows[0], status: "closed", owner: undefined };
    matrix.rows[1] = { ...matrix.rows[1], owner: undefined };
    expect(check(matrix)).toEqual([
      "LM-001: closed without a passing test",
      "LM-002: open without an owner ticket",
    ]);
  });

  it("fails when a launch task drops out of the matrix", () => {
    const matrix = fixture();
    matrix.rows.splice(6, 1);
    expect(check(matrix)).toEqual([
      "rows must be LM-001…LM-031 in order; missing [LM-007] extra []",
    ]);
  });
});

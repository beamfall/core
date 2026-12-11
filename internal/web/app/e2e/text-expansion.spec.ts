import { existsSync, readFileSync, statSync } from "node:fs";
import { relative, resolve } from "node:path";
import { expandText } from "../src/test/pseudo";
import { collectFatalErrors, expectNoHorizontalDocumentOverflow } from "./lib/spec";
import { expect, type Page, test } from "./lib/test";

// GCR-011-C-WEB: the pseudo-stress bundle that script/web-text-expansion-gate.sh
// builds with `vite build --mode pseudo-stress`. Only the release target sets
// it; the STRESS describe below runs in the `text-expansion-stress` project,
// which playwright.config.ts registers only when this is set.
const PSEUDO_DIST = process.env.BEAMFALL_WEB_PSEUDO_DIST;

const CLIP_UTILITY_SELECTOR = [
  '[class*="truncate"]',
  '[class*="line-clamp"]',
  '[class*="whitespace-nowrap"]',
  '[class*="overflow-hidden"]',
].join(",");

interface ClipViolation {
  text: string;
  className: string;
  scrollWidth: number;
  clientWidth: number;
  scrollHeight: number;
  clientHeight: number;
}

async function findUnrecoverableClips(page: Page): Promise<ClipViolation[]> {
  return page.evaluate((selector) => {
    function visible(el: Element): boolean {
      const rect = el.getBoundingClientRect();
      const style = getComputedStyle(el);
      return (
        rect.width > 0 &&
        rect.height > 0 &&
        style.visibility !== "hidden" &&
        style.display !== "none"
      );
    }

    function textOf(el: Element): string {
      return (el.textContent || "").replace(/\s+/g, " ").trim();
    }

    function recoverable(el: Element, text: string): boolean {
      const title = el.getAttribute("title") || "";
      const aria = el.getAttribute("aria-label") || "";
      return title.includes(text) || aria.includes(text);
    }

    return Array.from(document.querySelectorAll(selector))
      .filter(visible)
      .map((el) => ({ el, text: textOf(el) }))
      .filter(({ text }) => text.length > 0)
      .filter(({ el, text }) => {
        const clipped =
          el.scrollWidth - el.clientWidth > 1 || el.scrollHeight - el.clientHeight > 1;
        return clipped && !recoverable(el, text);
      })
      .map(({ el, text }) => ({
        text,
        className: el.getAttribute("class") || "",
        scrollWidth: el.scrollWidth,
        clientWidth: el.clientWidth,
        scrollHeight: el.scrollHeight,
        clientHeight: el.clientHeight,
      }));
  }, CLIP_UTILITY_SELECTOR);
}

async function expectNoUnrecoverableClip(page: Page): Promise<void> {
  const violations = await findUnrecoverableClips(page);
  expect(violations, violations.map((v) => `${v.text} :: ${v.className}`).join("\n")).toEqual([]);
}

interface OverlapViolation {
  a: string;
  b: string;
  overlap: { width: number; height: number };
}

// Overlap oracle: visible text line boxes must not overlap other text or an
// action (link, button, form control) they are not part of. Only the part of a
// pair that is on screen and topmost at its centre counts, so content under a
// dialog backdrop or scrolled out of a row never reads as a collision. Tight
// leading makes adjacent line boxes touch, so a pair counts only when it
// overlaps by more than 40% of the smaller box in both directions.
async function findOverlaps(page: Page): Promise<OverlapViolation[]> {
  return page.evaluate(() => {
    const ACTION =
      'a[href],button,input,select,textarea,[role="button"],[role="link"],[role="tab"]';
    interface Item {
      el: Element;
      label: string;
      rects: DOMRect[];
    }
    function shown(el: Element): boolean {
      for (let at: Element | null = el; at; at = at.parentElement) {
        const style = getComputedStyle(at);
        if (style.visibility === "hidden" || style.display === "none" || style.opacity === "0") {
          return false;
        }
      }
      return true;
    }
    function real(rect: DOMRect): boolean {
      return rect.width > 2 && rect.height > 2;
    }
    // What of a box is painted: its intersection with every clipping ancestor.
    // Visually hidden text (a 1px overflow-hidden box) clips to nothing, and so
    // drops out; clipped text keeps only its visible part.
    function painted(el: Element, rect: DOMRect): DOMRect {
      let { left, top, right, bottom } = rect;
      for (let at: Element | null = el; at && at !== document.body; at = at.parentElement) {
        const style = getComputedStyle(at);
        const clips =
          style.overflowX !== "visible" ||
          style.overflowY !== "visible" ||
          (style.clip !== "" && style.clip !== "auto") ||
          style.clipPath !== "none";
        if (!clips) continue;
        const box = at.getBoundingClientRect();
        left = Math.max(left, box.left);
        top = Math.max(top, box.top);
        right = Math.min(right, box.right);
        bottom = Math.min(bottom, box.bottom);
      }
      return new DOMRect(left, top, Math.max(0, right - left), Math.max(0, bottom - top));
    }
    const texts: Item[] = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (
      let node = walker.nextNode() as Text | null;
      node;
      node = walker.nextNode() as Text | null
    ) {
      const label = node.data.replace(/\s+/g, " ").trim();
      const el = node.parentElement;
      if (!label || !el || !shown(el)) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      const rects = Array.from(range.getClientRects())
        .map((rect) => painted(el, rect))
        .filter(real);
      if (rects.length) texts.push({ el, label, rects });
    }
    const actions: Item[] = Array.from(document.querySelectorAll(ACTION))
      .filter(shown)
      .map((el) => ({
        el,
        label: (el.getAttribute("aria-label") || el.textContent || el.tagName).trim(),
        rects: [painted(el, el.getBoundingClientRect())].filter(real),
      }))
      .filter((item) => item.rects.length > 0);

    function related(a: Element, b: Element): boolean {
      return a === b || a.contains(b) || b.contains(a);
    }
    function collide(a: Item, b: Item): OverlapViolation | null {
      for (const ra of a.rects) {
        for (const rb of b.rects) {
          const left = Math.max(ra.left, rb.left);
          const right = Math.min(ra.right, rb.right);
          const top = Math.max(ra.top, rb.top);
          const bottom = Math.min(ra.bottom, rb.bottom);
          const width = right - left;
          const height = bottom - top;
          if (width <= 0 || height <= 0) continue;
          if (width < 0.4 * Math.min(ra.width, rb.width)) continue;
          if (height < 0.4 * Math.min(ra.height, rb.height)) continue;
          const x = left + width / 2;
          const y = top + height / 2;
          if (x < 0 || y < 0 || x >= innerWidth || y >= innerHeight) continue;
          // One of the pair must be what is painted there, not a third box above both.
          const top1 = document.elementFromPoint(x, y);
          if (!top1 || !(a.el.contains(top1) || b.el.contains(top1))) continue;
          return {
            a: a.label.slice(0, 120),
            b: b.label.slice(0, 120),
            overlap: { width: Math.round(width), height: Math.round(height) },
          };
        }
      }
      return null;
    }

    // A text inside a button collides as text and again as the button: report the pair once.
    const violations = new Map<string, OverlapViolation>();
    function record(hit: OverlapViolation | null) {
      if (hit) violations.set(`${hit.a}\u0000${hit.b}`, hit);
    }
    for (let i = 0; i < texts.length; i++) {
      for (let j = i + 1; j < texts.length; j++) {
        if (!related(texts[i].el, texts[j].el)) record(collide(texts[i], texts[j]));
      }
      for (const action of actions) {
        if (!related(texts[i].el, action.el)) record(collide(texts[i], action));
      }
    }
    return [...violations.values()];
  });
}

async function expectNoOverlap(page: Page): Promise<void> {
  const violations = await findOverlaps(page);
  expect(
    violations,
    violations.map((v) => `${v.a} <> ${v.b} (${v.overlap.width}x${v.overlap.height})`).join("\n"),
  ).toEqual([]);
}

test.describe("ADR-0034 text-expansion browser overflow arm", () => {
  test("detects hard visual clipping without an accessible full-value fallback", async ({
    page,
  }) => {
    await page.setContent(`
      <main>
        <div class="truncate" style="width: 8ch; overflow: hidden; white-space: nowrap">
          ⟦Expanded localized label that is clipped without recovery⟧
        </div>
        <div
          class="truncate"
          title="⟦Expanded localized label that ellipsizes with its full value⟧"
          style="width: 8ch; overflow: hidden; white-space: nowrap; text-overflow: ellipsis"
        >
          ⟦Expanded localized label that ellipsizes with its full value⟧
        </div>
      </main>
    `);
    // Only the hard clip fails: the ellipsis keeps its full value in its title.
    await expect
      .poll(async () => (await findUnrecoverableClips(page)).map((v) => v.text))
      .toEqual(["⟦Expanded localized label that is clipped without recovery⟧"]);
  });

  test("detects overlapping visible text and actions", async ({ page }) => {
    await page.setContent(`
      <main style="position: relative; width: 40ch; height: 6em; font: 16px sans-serif">
        <span style="position: absolute; left: 0; top: 0; white-space: nowrap">
          ⟦Expanded localized title that runs under the action⟧
        </span>
        <button style="position: absolute; left: 10ch; top: 0">⟦Play⟧</button>
        <p style="position: absolute; left: 0; top: 3em; margin: 0">Separate line</p>
        <p style="position: absolute; left: 2ch; top: 3em; margin: 0">Overprinted line</p>
      </main>
    `);
    const overlaps = await findOverlaps(page);
    expect(overlaps.map((v) => [v.a, v.b])).toEqual([
      ["⟦Expanded localized title that runs under the action⟧", "⟦Play⟧"],
      ["Separate line", "Overprinted line"],
    ]);
  });

  test("accepts laid-out text and actions that do not overlap", async ({ page }) => {
    await page.setContent(`
      <main style="display: flex; gap: 1ch; flex-wrap: wrap; width: 40ch; font: 16px sans-serif">
        <span>⟦Expanded localized title that wraps onto more lines⟧</span>
        <button>⟦Play⟧</button>
        <p style="line-height: 1; margin: 0">Tight leading line one tight leading line two</p>
      </main>
    `);
    expect(await findOverlaps(page)).toEqual([]);
  });

  for (const surface of [
    { name: "Viewer", path: "/web/" },
    { name: "Manage", path: "/web/manage/libraries" },
    { name: "Console", path: "/web/console/config" },
  ]) {
    test(`${surface.name} clip-risk utilities stay recoverable under real layout`, async ({
      page,
    }) => {
      const errors = collectFatalErrors(page);
      await page.goto(surface.path);
      await expect(page.locator("#root")).not.toBeEmpty();
      await expectNoHorizontalDocumentOverflow(page);
      await expectNoUnrecoverableClip(page);
      expect(errors, errors.join("\n")).toEqual([]);
    });
  }
});

// GCR-011-C-WEB: serve the pseudo-stress bundle in place of the embedded one.
// The Go server still answers every API call and sends the shell's headers
// (its CSP included); only the bytes under /web/ come from the pseudo build.
async function servePseudoBundle(page: Page, dist: string): Promise<void> {
  const root = resolve(dist);
  const shell = readFileSync(resolve(root, "index.html"));
  await page.route(
    (url) => url.pathname === "/web" || url.pathname.startsWith("/web/"),
    async (route) => {
      const rel = decodeURIComponent(new URL(route.request().url()).pathname).replace(
        /^\/web\/?/,
        "",
      );
      const file = resolve(root, rel);
      const inside = !relative(root, file).startsWith("..");
      if (rel && rel !== "index.html" && inside && existsSync(file) && statSync(file).isFile()) {
        await route.fulfill({ path: file });
        return;
      }
      if (rel.startsWith("assets/")) {
        await route.fulfill({ status: 404, body: "not found" });
        return;
      }
      const response = await route.fetch();
      const headers = { ...response.headers() };
      delete headers["content-length"];
      await route.fulfill({ response, headers, body: shell });
    },
  );
}

// The setup wizard's Library step, with one extra plugin whose manifest display
// name is a locale map: the positive manifest-string case. A resumed wizard
// reads its plugins from ConsoleConfig, else from Plugins; either real answer
// gets the fixture plugin appended, active and with no preset types, so the
// Library type list shows its display name.
const MANIFEST_PLUGIN_NAME = "Fixture manifest library type";

async function routeSetupLibraryStep(page: Page): Promise<void> {
  await page.addInitScript(() => {
    window.sessionStorage.setItem("beamfall.setup.resumeStep", "library");
  });
  await page.route("**/api/setup", (route) =>
    route.fulfill({ contentType: "application/json", body: JSON.stringify({ required: false }) }),
  );
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string }).query ?? "";
    if (query.includes("SetupState")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: {
            setupState: {
              adminPasswordSet: true,
              hasLibrary: false,
              hasOwnerProfile: true,
              pluginsActivated: true,
              complete: false,
            },
          },
        }),
      });
      return;
    }
    const list = query.includes("ConsoleConfig")
      ? (data: Record<string, { plugins: Record<string, unknown>[] }>) => data.consoleConfig.plugins
      : query.includes("query Plugins")
        ? (data: { plugins: Record<string, unknown>[] }) => data.plugins
        : undefined;
    if (!list) {
      await route.continue();
      return;
    }
    const response = await route.fetch();
    const json = await response.json();
    const plugins = json.data ? list(json.data) : undefined;
    plugins?.push({
      ...(plugins[0] ?? {}),
      id: "fixture",
      displayName: { en: MANIFEST_PLUGIN_NAME, de: "Fixturtyp" },
      active: true,
      capabilities: [],
      scrapers: [],
    });
    await route.fulfill({ response, json });
  });
}

function normalize(text: string): string {
  return text.replace(/\\(["\\])/g, "$1").replace(/\s+/g, " ");
}

function count(text: string, ch: string): number {
  return text.split(ch).length - 1;
}

// Every expanded value on the page is whole (brackets balance, so no code path
// sliced one) and present in the accessibility tree.
async function expectValuesInAccessibilityTree(page: Page): Promise<number> {
  const { text, values } = await page.evaluate(() => {
    const found: string[] = [];
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const el = node.parentElement;
      if (!el || el.closest('[aria-hidden="true"],script,style,template,noscript')) continue;
      const rect = el.getBoundingClientRect();
      if (rect.width === 0 && rect.height === 0) continue;
      for (const match of (node.nodeValue ?? "").matchAll(/⟦[^⟦⟧]*⟧/g)) found.push(match[0]);
    }
    return { text: document.body.textContent ?? "", values: found };
  });
  expect(count(text, "⟦"), "every rendered value is whole").toBe(count(text, "⟧"));
  const tree = normalize(await page.locator("body").ariaSnapshot());
  expect(count(tree, "⟦"), "every value in the tree is whole").toBe(count(tree, "⟧"));
  const missing = [...new Set(values)].filter((value) => !tree.includes(normalize(value)));
  expect(missing, `values missing from the accessibility tree:\n${missing.join("\n")}`).toEqual([]);
  return values.length;
}

const STRESS_SURFACES: {
  name: string;
  path: string;
  prepare?: (page: Page) => Promise<void>;
  ready: (page: Page) => Promise<void>;
}[] = [
  {
    name: "browse",
    path: "/web/",
    ready: (page) => expect(page.locator('a[href*="/n/"]').first()).toBeVisible(),
  },
  {
    name: "detail",
    path: "/web/media/media-alpha",
    ready: (page) => expect(page.locator("h1")).toHaveCount(1),
  },
  {
    name: "player",
    path: "/web/watch/media-alpha",
    ready: (page) => expect(page.locator("h1")).toHaveCount(1),
  },
  {
    name: "setup",
    path: "/web/setup",
    prepare: routeSetupLibraryStep,
    ready: async (page) => {
      // Keyed catalog string and manifest DisplayString, both at the STRESS ratio.
      await expect(
        page.getByRole("heading", { name: expandText("Create your first Library") }),
      ).toBeVisible();
      await expect(page.getByText(expandText(MANIFEST_PLUGIN_NAME), { exact: true })).toBeVisible();
    },
  },
  {
    name: "Console",
    path: "/web/console/plugins",
    ready: (page) => expect(page.locator("h1").first()).toBeVisible(),
  },
];

test.describe("GCR-011-C-WEB STRESS pseudo-locale surfaces", () => {
  test.beforeEach(async ({ page }) => {
    expect(PSEUDO_DIST, "BEAMFALL_WEB_PSEUDO_DIST names the pseudo-stress bundle").toBeTruthy();
    await servePseudoBundle(page, PSEUDO_DIST as string);
  });

  for (const surface of STRESS_SURFACES) {
    test(`STRESS ${surface.name} keeps every value whole, reachable, unclipped and apart`, async ({
      page,
    }) => {
      const errors = collectFatalErrors(page);
      await surface.prepare?.(page);
      await page.goto(surface.path);
      await expect(page.locator("#root")).not.toBeEmpty();
      await surface.ready(page);
      // The pseudo bundle is live: keyed strings render bracketed.
      await expect.poll(() => page.locator("body").textContent()).toContain("⟦");
      const values = await expectValuesInAccessibilityTree(page);
      expect(values, "expanded values rendered on the surface").toBeGreaterThan(0);
      await expectNoHorizontalDocumentOverflow(page);
      await expectNoUnrecoverableClip(page);
      await expectNoOverlap(page);
      expect(errors, errors.join("\n")).toEqual([]);
    });
  }
});

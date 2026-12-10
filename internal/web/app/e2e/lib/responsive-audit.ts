// The in-page checks responsive.spec.ts runs at every viewport (CORE-4059). Each returns findings
// as plain strings keyed by check, so a sweep can report every breakage on a page instead of
// stopping at the first one, and a known breakage can be listed by key while its fix lands.

import type { Page } from "./test";

export type ResponsiveCheck =
  | "doc-overflow"
  | "main-overflow"
  | "content-clipped"
  | "action-offscreen"
  | "action-covered"
  | "fixed-overlap"
  | "text-squeezed"
  | "dialog-overflow"
  | "nav-unreachable"
  | "console-error"
  | "load-failed";

export interface ResponsiveFinding {
  check: ResponsiveCheck;
  detail: string;
}

// Layout findings. "top" measures with every scroller at its start; "bottom" scrolls every
// scroller to its end and reports only actions a fixed bar still hides there, since content a
// bar covers at the top of a long page is reached by scrolling.
export async function auditLayout(
  page: Page,
  phase: "top" | "bottom" = "top",
): Promise<ResponsiveFinding[]> {
  return page.evaluate((phase) => {
    const findings: { check: string; detail: string }[] = [];
    const vw = document.documentElement.clientWidth;
    const vh = window.innerHeight;
    const describe = (el: Element): string => {
      const label =
        el.getAttribute("aria-label") ||
        el.getAttribute("title") ||
        (el.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 40) ||
        el.getAttribute("name") ||
        "";
      const cls = (el.getAttribute("class") ?? "").split(/\s+/).find((c) => c.startsWith("bf-"));
      return `${el.tagName.toLowerCase()}${cls ? `.${cls}` : ""}${label ? ` "${label}"` : ""}`;
    };
    // Visible means painted with some area inside every clipping ancestor: a collapsed
    // accordion's content and a closed drawer's links are in the DOM but not on screen.
    const visible = (el: Element): boolean => {
      const rect = el.getBoundingClientRect();
      if (rect.width < 2 || rect.height < 2) return false;
      const style = getComputedStyle(el);
      if (style.visibility !== "visible" || Number(style.opacity) === 0) return false;
      if (el.closest("[aria-hidden='true'], [inert], .sr-only")) return false;
      // Closed <details> content and content-visibility: hidden subtrees still have boxes.
      if (!el.checkVisibility({ contentVisibilityAuto: true })) return false;
      if (rect.right <= 0 || rect.left >= vw || rect.bottom <= 0 || rect.top >= vh) {
        return style.position !== "fixed";
      }
      for (let a = el.parentElement; a && a !== document.body; a = a.parentElement) {
        const s = getComputedStyle(a);
        if (Number(s.opacity) === 0) return false;
        if (s.overflowX === "visible" && s.overflowY === "visible") continue;
        const r = a.getBoundingClientRect();
        const w = Math.min(r.right, rect.right) - Math.max(r.left, rect.left);
        const h = Math.min(r.bottom, rect.bottom) - Math.max(r.top, rect.top);
        if (w < 2 || h < 2) return false;
      }
      return true;
    };
    const isFixedOrSticky = (el: Element): boolean => {
      const position = getComputedStyle(el).position;
      return position === "fixed" || position === "sticky";
    };
    const barOf = (el: Element): Element | null => {
      for (let a: Element | null = el; a && a !== document.body; a = a.parentElement) {
        if (isFixedOrSticky(a)) return a;
      }
      return null;
    };
    // True when some scroller holding el (the document included) can still scroll down. Inside a
    // fixed or sticky bar only the bar's own scrollers count: the page scrolling under it does
    // not move it.
    const canScrollDown = (el: Element): boolean => {
      const bar = barOf(el);
      const stop = bar ? bar.parentElement : null;
      for (let a = el.parentElement; a && a !== stop; a = a.parentElement) {
        const oy = a === document.documentElement ? "auto" : getComputedStyle(a).overflowY;
        if ((oy === "auto" || oy === "scroll") && a.scrollTop + a.clientHeight < a.scrollHeight - 1)
          return true;
      }
      return false;
    };
    if (phase === "bottom") {
      for (const el of Array.from(document.querySelectorAll("*"))) {
        if (el.scrollHeight > el.clientHeight + 1) el.scrollTop = el.scrollHeight;
      }
      window.scrollTo(0, document.documentElement.scrollHeight);
    }

    const doc = document.documentElement;
    if (phase === "top" && doc.scrollWidth - doc.clientWidth > 1) {
      // Name the widest element so the finding points at a cause, not just a symptom.
      let widest: Element | null = null;
      let widestRight = vw;
      for (const el of Array.from(document.querySelectorAll("body *"))) {
        const right = el.getBoundingClientRect().right;
        if (right > widestRight + 1 && visible(el)) {
          widestRight = right;
          widest = el;
        }
      }
      findings.push({
        check: "doc-overflow",
        detail: `document ${doc.scrollWidth}px > ${doc.clientWidth}px${widest ? `; widest ${describe(widest)} right=${Math.round(widestRight)}` : ""}`,
      });
    }
    for (const main of Array.from(document.querySelectorAll("main"))) {
      if (phase === "bottom" || !visible(main)) continue;
      if (main.scrollWidth - main.clientWidth > 1) {
        findings.push({
          check: "main-overflow",
          detail: `main ${main.scrollWidth}px > ${main.clientWidth}px`,
        });
      }
    }

    // An element sits in a horizontal scroller (a shelf, a tab strip) on purpose when one of its
    // ancestors scrolls on x: being off screen there is the design, not a clip.
    const inHorizontalScroller = (el: Element): boolean => {
      for (let a = el.parentElement; a && a !== document.body; a = a.parentElement) {
        const ox = getComputedStyle(a).overflowX;
        if ((ox === "auto" || ox === "scroll") && a.scrollWidth > a.clientWidth + 1) return true;
      }
      return false;
    };
    // Content an ancestor clips at the right edge (overflow hidden or clip), which neither the
    // document nor main reports as overflow. Report the outermost such element once.
    if (phase === "top") {
      const clipped: string[] = [];
      for (const el of Array.from(document.querySelectorAll("main *"))) {
        const r = el.getBoundingClientRect();
        if (r.right <= vw + 1 || r.left >= vw || r.width < 2 || r.height < 2) continue;
        if (!visible(el) || inHorizontalScroller(el) || isFixedOrSticky(el)) continue;
        const parent = el.parentElement;
        if (parent && parent.getBoundingClientRect().right > vw + 1 && parent.closest("main"))
          continue;
        clipped.push(`${describe(el)} right=${Math.round(r.right)}`);
      }
      if (clipped.length > 0) {
        findings.push({
          check: "content-clipped",
          detail: `${clipped.length} clipped at the right edge: ${clipped.slice(0, 3).join("; ")}`,
        });
      }
    }
    const actions = Array.from(
      document.querySelectorAll(
        "button, a[href], [role='button'], [role='tab'], [role='menuitem'], input:not([type='hidden']), select, textarea",
      ),
    );
    const offscreen: string[] = [];
    const covered: string[] = [];
    for (const el of actions) {
      if (!visible(el) || (el as HTMLElement).closest("[data-responsive-audit='skip']")) continue;
      const rect = el.getBoundingClientRect();
      const cy = rect.top + rect.height / 2;
      if (cy < 0 || cy > vh) continue;
      if (inHorizontalScroller(el)) continue;
      if (phase === "top" && (rect.left < -1 || rect.right > vw + 1)) {
        offscreen.push(`${describe(el)} [${Math.round(rect.left)}..${Math.round(rect.right)}]`);
        continue;
      }
      const cx = rect.left + rect.width / 2;
      const hit = document.elementFromPoint(cx, cy);
      if (!hit || el.contains(hit) || hit.contains(el)) continue;
      // A label over its own control, or a decorated wrapper that forwards the click, is fine.
      const label = hit.closest("label");
      if (label && (label.contains(el) || (label as HTMLLabelElement).control === el)) continue;
      const bar = barOf(hit);
      const ownBar = barOf(el);
      // At the end of the page only a bar along the bottom edge can still hide content: the
      // header covers what was scrolled past, which is fine.
      if (
        phase === "bottom" &&
        (!bar || bar === ownBar || bar.getBoundingClientRect().top < vh / 2)
      )
        continue;
      if (phase === "top" && bar && bar !== ownBar && canScrollDown(el)) continue;
      covered.push(`${describe(el)} under ${describe(hit)}`);
    }
    for (const detail of offscreen) findings.push({ check: "action-offscreen", detail });
    for (const detail of covered) findings.push({ check: "action-covered", detail });
    if (phase === "bottom") return findings as ResponsiveFinding[];

    // Text squeezed into a sliver, one or two letters to a line, by a flex or grid track that
    // gave it no room: the text is all there but unreadable.
    for (const el of Array.from(document.querySelectorAll("body *"))) {
      const own = Array.from(el.childNodes)
        .filter((n) => n.nodeType === Node.TEXT_NODE)
        .map((n) => n.textContent ?? "")
        .join("")
        .trim();
      if (own.length < 6 || !visible(el)) continue;
      const style = getComputedStyle(el);
      const font = Number.parseFloat(style.fontSize) || 16;
      const line = Number.parseFloat(style.lineHeight) || font * 1.3;
      const rect = el.getBoundingClientRect();
      if (rect.width < font * 3 && rect.height > line * 3.5) {
        findings.push({
          check: "text-squeezed",
          detail: `${describe(el)} ${Math.round(rect.width)}x${Math.round(rect.height)}`,
        });
      }
    }

    // Fixed and sticky bars: two of them overlapping by more than a hairline hide one another.
    const bars = Array.from(document.querySelectorAll("body *")).filter((el) => {
      const position = getComputedStyle(el).position;
      if (position !== "fixed" && position !== "sticky") return false;
      if (!visible(el)) return false;
      const rect = el.getBoundingClientRect();
      // Full-viewport layers (scrims, dialogs, the player stage) cover by design.
      if (rect.width * rect.height >= vw * vh * 0.8) return false;
      return rect.bottom > 0 && rect.top < vh && rect.right > 0 && rect.left < vw;
    });
    for (let i = 0; i < bars.length; i++) {
      for (let j = i + 1; j < bars.length; j++) {
        const a = bars[i];
        const b = bars[j];
        if (a.contains(b) || b.contains(a)) continue;
        const ra = a.getBoundingClientRect();
        const rb = b.getBoundingClientRect();
        const w = Math.min(ra.right, rb.right) - Math.max(ra.left, rb.left);
        const h = Math.min(ra.bottom, rb.bottom) - Math.max(ra.top, rb.top);
        if (w <= 2 || h <= 2) continue;
        const ox = Math.max(ra.left, rb.left);
        const oy = Math.max(ra.top, rb.top);
        // Overlap matters only where it hides an action of the bar underneath that scrolling
        // cannot reveal; one still hidden at the scroll end is caught as action-covered.
        const hidden = actions.filter((el) => {
          if (!(a.contains(el) || b.contains(el)) || !visible(el) || canScrollDown(el))
            return false;
          const r = el.getBoundingClientRect();
          if (!(r.right > ox && r.left < ox + w && r.bottom > oy && r.top < oy + h)) return false;
          const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          return !!hit && !el.contains(hit) && !hit.contains(el);
        });
        if (hidden.length > 0) {
          findings.push({
            check: "fixed-overlap",
            detail: `${describe(a)} overlaps ${describe(b)} by ${Math.round(w)}x${Math.round(h)}, over ${describe(hidden[0])}`,
          });
        }
      }
    }

    // Open dialogs fit the viewport; content taller than the dialog scrolls inside it.
    for (const dialog of Array.from(
      document.querySelectorAll("[role='dialog'], [role='alertdialog']"),
    )) {
      if (!visible(dialog)) continue;
      const rect = dialog.getBoundingClientRect();
      if (rect.top < -1 || rect.left < -1 || rect.bottom > vh + 1 || rect.right > vw + 1) {
        findings.push({
          check: "dialog-overflow",
          detail: `${describe(dialog)} [${Math.round(rect.left)},${Math.round(rect.top)} ${Math.round(rect.width)}x${Math.round(rect.height)}] in ${vw}x${vh}`,
        });
      }
    }
    return findings as ResponsiveFinding[];
  }, phase);
}

// Navigation is reachable: either a visible nav landmark with a link inside the viewport, or the
// shell's Navigation button, which must open a panel with links and close again on Escape, or
// an area's section menu toggle, which must open on links.
export async function auditNavigation(page: Page): Promise<ResponsiveFinding[]> {
  const menu = page.locator("header button.bf-menu-button");
  const width = page.viewportSize()?.width ?? 0;
  const linksInView = () =>
    page.evaluate(() => {
      const vw = document.documentElement.clientWidth;
      return Array.from(
        document.querySelectorAll("nav a[href], [role='dialog'] a[href], aside a[href]"),
      ).filter((a) => {
        const r = a.getBoundingClientRect();
        return r.width > 2 && r.height > 2 && r.left >= -1 && r.right <= vw + 1 && r.top >= 0;
      }).length;
    });
  if ((await menu.count()) === 0) {
    if ((await linksInView()) > 0) return [];
    // Manage and Console fold their section rail behind SectionMenu's toggle below 768px.
    const toggle = page.locator("nav button.section-menu-toggle").first();
    if ((await toggle.count()) === 0 || !(await toggle.isVisible())) {
      return [
        { check: "nav-unreachable", detail: "no Navigation button and no nav links in view" },
      ];
    }
    try {
      await toggle.click({ timeout: 2_000 });
      const shown = await linksInView();
      await toggle.click({ timeout: 2_000 });
      return shown > 0
        ? []
        : [{ check: "nav-unreachable", detail: "section menu opens with no links in view" }];
    } catch (err) {
      return [{ check: "nav-unreachable", detail: `section menu: ${String(err).split("\n")[0]}` }];
    }
  }
  if (!(await menu.isVisible())) {
    return [{ check: "nav-unreachable", detail: "Navigation button is hidden" }];
  }
  if (width > 760) {
    // Desktop: the button only collapses the rail, which stays usable either way.
    return (await linksInView()) > 0
      ? []
      : [{ check: "nav-unreachable", detail: "sidebar shows no links in view" }];
  }
  try {
    await menu.click({ timeout: 2_000 });
  } catch (err) {
    return [
      {
        check: "nav-unreachable",
        detail: `Navigation button not clickable: ${String(err).split("\n")[0]}`,
      },
    ];
  }
  const drawer = page.getByRole("dialog", { name: "Navigation" });
  const findings: ResponsiveFinding[] = [];
  try {
    await drawer.waitFor({ state: "visible", timeout: 2_000 });
    // Measure the drawer where it comes to rest, not partway through its slide in.
    await drawer.evaluate((el) =>
      Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)),
    );
    if ((await linksInView()) === 0) {
      findings.push({
        check: "nav-unreachable",
        detail: "navigation drawer shows no links in view",
      });
    }
    findings.push(...(await auditLayout(page)).filter((f) => f.check === "dialog-overflow"));
    await page.keyboard.press("Escape");
    await drawer.waitFor({ state: "hidden", timeout: 2_000 });
  } catch (err) {
    findings.push({
      check: "nav-unreachable",
      detail: `navigation drawer: ${String(err).split("\n")[0]}`,
    });
  }
  return findings;
}

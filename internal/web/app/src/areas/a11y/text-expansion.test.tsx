import "@testing-library/jest-dom/vitest";
import { readdirSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

// ADR-0034 Decision 8 — text-expansion layout gate, the Core Web UI reference
// implementation (docs/design/text-expansion-gate.md). German and the Romance
// launch languages run 30–50% longer than English; this gate renders the shared
// surface set (the same Viewer/Manage/Console triple as the ADR-0100 a11y gate)
// against a *longest-plausible* pseudo-locale and fails if a localized string is
// dropped, blanked, or lossily truncated by component code.
//
// HONEST SCOPE (mirrors src/test/axe.ts color-contrast note): jsdom has NO
// layout/paint engine, so this file CANNOT measure pixel clipping or overlap —
// the actual "does it visually clip" check is the real-browser overflow arm
// (deferred; see the spec §Verification). What jsdom CAN prove, and what this
// file gates, is the two tractable slices of the same robustness property:
//   (1) Content survival — every expanded localized string renders IN FULL in
//       the accessible tree (no JS slice/maxLength, no blanking, no hardcoded
//       English that ignores the locale).
//   (2) Clip-surface ratchet — a static count of clip-prone Tailwind utilities
//       in the app source cannot rise without review (a new `truncate` /
//       `line-clamp` / `whitespace-nowrap` + `overflow-hidden` is a layout-clip
//       risk that the real-browser arm must verify truncates gracefully).
//
// The pseudo-locale is injected as `STRINGS.de` so the real `de` catalog (and
// en/fr/es/pt) is left intact for every other test. The mock uses an async
// factory (hoisted above imports) that pulls the real en table and expands it.
vi.mock("@/strings", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/strings")>();
  const { expandStrings, STRESS } = await import("@/test/pseudo");
  return {
    ...actual,
    STRINGS: { ...actual.STRINGS, de: expandStrings(actual.STRINGS.en, STRESS) },
  };
});

import { Plugins } from "@/areas/console/sections/Plugins";
import { TrashPage } from "@/areas/manage/pages/TrashPage";
import { SectionView } from "@/areas/viewer/components/SectionView";
import type { Section, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { STRINGS } from "@/strings";
import { expandDisplayString, STRESS } from "@/test/pseudo";

// Same combined graphql mock as the a11y gate — the two data-backed surfaces
// (Console Plugins, Manage Trash) render from it; the Viewer SectionView needs
// no graphql. A config control with a `select` type exercises the Radix Select
// value slot (a known line-clamp-1 clip surface — see the spec ledger).
vi.mock("@/lib/graphql", () => ({
  // Plugins asks for keys only for plugins a Library uses (CORE-2311).
  fetchLibraries: vi.fn().mockResolvedValue([]),
  fetchProfilesAdmin: vi.fn().mockResolvedValue([]),
  fetchPluginRegistryKeys: vi.fn().mockResolvedValue([]),
  fetchConsoleConfig: vi.fn().mockResolvedValue({
    backgroundWorkers: 2,
    updateCheckEnabled: false,
    updateCheckChannel: "stable",
    remoteEnrollmentEnabled: true,
    eventsRetentionDays: 180,
    plugins: [
      {
        id: "studio-meta",
        displayName: "Studio Metadata",
        active: true,
        controlPolicy: "managed",
        config: [
          {
            name: "fetchArtwork",
            type: "bool",
            label: "Fetch artwork",
            required: false,
            value: "true",
            configured: true,
          },
        ],
        permissions: [{ kind: "net.outbound", label: "Outbound network", highRisk: false }],
        status: [{ id: "endpoint", label: "Endpoint", state: "ok", detail: "Reachable." }],
        actions: [
          { id: "refresh", label: "Refresh catalog", risk: "info", requiredPermissions: [] },
        ],
        scrapers: [],
      },
    ],
  }),
  setPluginActive: vi.fn(),
  fetchPluginConfig: vi.fn(),
  setPluginConfig: vi.fn(),
  setScraperCredential: vi.fn(),
  validateScraperCredential: vi.fn(),
  disableScraperCredential: vi.fn(),
  fetchTrashList: vi
    .fn()
    .mockResolvedValue([
      { id: "media-9c08", title: "Untitled clip 9c08", trashedAt: "2026-06-14T09:12:00Z" },
    ]),
  restoreMedia: vi.fn().mockResolvedValue([]),
  purgeTrash: vi.fn().mockResolvedValue({ affected: 0 }),
  fetchActivityRecords: vi.fn().mockResolvedValue([]),
}));

vi.mock("@/lib/session", () => ({
  useSession: () => ({ revealed: false, reveal: vi.fn(), relock: vi.fn() }),
  useViewerIdentity: () => null,
}));

afterEach(() => cleanup());

// The expanded pseudo-locale renders under `de`: I18nProvider resolves the keyed
// catalog from STRINGS.de (mocked → expanded), and displayString() resolves the
// manifest locale map from its `de` entry.
const LOCALE = "de" as const;

const shelf: Section = {
  id: "sec-continue",
  kind: "shelf",
  // Manifest display-string (ADR-0034 locale map) — expanded so the gate
  // exercises the display.ts locale-map path, not only the keyed catalog.
  title: expandDisplayString({
    en: "Continue Watching",
    fr: "Reprendre la lecture",
  }) as Section["title"],
  artworkSlot: "poster",
  source: { kind: "recent" } as Section["source"],
};
const items: SourceItem[] = [
  { id: "media-alpha", kind: "media", title: "Alpha", artwork: { poster: "/a.jpg" } },
];

function renderExpanded(ui: React.ReactElement) {
  return render(
    <I18nProvider initialLocale={LOCALE} initialDisplayLocale={LOCALE}>
      <MemoryRouter>{ui}</MemoryRouter>
    </I18nProvider>,
  );
}

describe("ADR-0034 text-expansion gate — pseudo-locale is actually applied", () => {
  it("expands the injected catalog beyond English length", () => {
    // Guards the gate itself: if the mock silently failed, every assertion
    // below would pass trivially against un-expanded English.
    expect(STRINGS.de.seeAll).not.toBe(STRINGS.en.seeAll);
    expect(STRINGS.de.seeAll.length).toBeGreaterThan(STRINGS.en.seeAll.length * (STRESS - 0.2));
  });
});

describe("ADR-0034 text-expansion gate — Viewer (browse)", () => {
  it("renders the expanded manifest title and keyed label in full", () => {
    renderExpanded(
      <SectionView section={shelf} items={items} seeAll={{ href: "/seeall", state: null }} />,
    );
    // Manifest locale-map path (display.ts) — full expanded title, not clipped.
    const expandedTitle = expandDisplayString("Continue Watching") as string;
    expect(screen.getByRole("heading", { level: 2 })).toHaveTextContent(expandedTitle);
    // Keyed-catalog path (i18n.tsx) — the See-all control resolves the expanded de value in full.
    expect(
      screen.getByRole("link", { name: `${STRINGS.de.seeAll} ${expandedTitle}` }),
    ).toBeVisible();
  });
});

describe("ADR-0034 text-expansion gate — Console (Plugins)", () => {
  it("renders expanded keyed labels in full (incl. Select-bearing surface)", async () => {
    const { container } = renderExpanded(<Plugins />);
    await screen.findAllByText("Studio Metadata");
    // The section heading resolves the expanded de value, present in full.
    expect(container.textContent).toContain(STRINGS.de.consoleConfigPlugins);
    expect(STRINGS.de.consoleConfigPlugins).toContain("⟧"); // not truncated to a prefix
  });
});

describe("ADR-0034 text-expansion gate — Manage (Trash)", () => {
  it("renders expanded keyed labels in full", async () => {
    const { container } = renderExpanded(<TrashPage />);
    await screen.findByText("Untitled clip 9c08");
    expect(screen.getByRole("button", { name: STRINGS.de.restore })).toBeVisible();
    // The page heading lives in the Manage area chrome (CORE-1125); the purge
    // card heading is the page's own keyed heading.
    expect(container.textContent).toContain(STRINGS.de.purgeHeading);
  });
});

// ──────────────────────────────────────────────────────────────────────────
// Clip-surface ratchet. The app uses Tailwind utility classes (not global.css)
// for every truncation/clip; a CSS-file scan would be vacuously green. This
// counts clip-prone utilities across the app source and pins them to a recorded
// baseline. A NEW clip site (a `truncate` on a string slot in a future surface)
// raises the count and fails here — forcing a conscious check that it truncates
// *gracefully* (full value reachable by AT, never overlap) per the spec, and a
// baseline bump. This is a review-forcing ratchet, not a layout proof.
const CLIP_UTILITY =
  /(?:^|[\s"'`])(truncate|whitespace-nowrap|overflow-hidden|line-clamp-(?:\[|\d))(?![\w-])/;
// Baseline measured 2026-06-20 over internal/web/app/src (test/spec files
// excluded). Recompute after a reviewed change; do not silently raise.
// 2026-06-21 (WEB-6): +3 → 31 for the setup FolderPicker — 1 `overflow-hidden`
// on the picker container (no text slot) and 2 `truncate` on filesystem-derived
// slots (folder name + footer path). Both truncate gracefully: CSS ellipsis only,
// so the full value stays in the DOM text node and is reachable by AT.
// 2026-11-11 (CORE-1131): +2 → 26 for Console Libraries folder rows — 2 `truncate`
// on the folder name and full path. CSS ellipsis only; the full path stays in the
// DOM text node and a `title`, and the row's remove button names it for AT.
// 2026-11-12 (merge of CORE-1131 with CORE-1191): +2 → 28 for the header search result rows — `truncate`
// on the title and on the detail line. Both are CSS ellipsis only; the full
// text stays in the DOM and the row is a labelled gridcell.
// 2026-11-13 (CORE-1117): +2 for the setup redesign — `truncate` on the
// FolderPicker's current breadcrumb (CSS ellipsis; full name in the DOM and a
// `title`) and `overflow-hidden` on the aria-hidden setup progress bar (no text);
// -2 because the bulk-tag and marker-retag mode toggles moved to the shared
// Segmented control and dropped their `overflow-hidden` wrappers. Net 28.
// 2026-11-13 (CORE-1201): +1 → 29 for the Console Libraries Recently deleted rows —
// `truncate` on the library title. CSS ellipsis only; the full title stays in the
// DOM and a `title`, and the row's Restore and permanent-delete buttons name it.
// 2026-11-14 (CORE-1684): +3 → 32 for the viewer Collections pages — `truncate` on
// the collection name link in the list and on the member title in the reorder list
// and the add-members list. CSS ellipsis only; the full text stays in the DOM and a
// `title`, and each member row's buttons are labelled with the member title.
// 2026-11-17 (CORE-2353): -1 → 31. The Console Operations rewrite dropped the
// `console-mono truncate` span on the job row; the job name now wraps.
// 2026-11-18 (CORE-2438): -1 → 30. The viewer Collections list became a poster
// grid; the collection name under each collage wraps instead of truncating.
// 2026-11-21 (CORE-2917): +2 → 32. The Manage Tags table layout adds `truncate` on the
// tag name in the table row and in the merge picker (the old row span moved). CSS
// ellipsis only; the full name stays in the DOM and a `title`, and row actions name it.
// 2026-11-21 (CORE-2915): +6 → 38. The EntityPicker adds `truncate` on the option title and
// detail, the raw-ID option, the selected card's title and detail, and the multi-pick chip.
// CSS ellipsis inside `min-w-0` flex rows; the full text stays in the DOM for AT.
// 2026-11-21 (stack 5 merge: CORE-1662 party, CORE-1690 subtitle search): +13 → 51.
// `truncate` on the party guest's now-playing line and queue rows, the stage's
// up-next line, the host's screen, queue, request and guest rows (title and
// detail), and the subtitle result's release name. CSS ellipsis only; the full
// text stays in the DOM text node for AT.
// 2026-11-23 (stack 17, karaoke stage controls): +1 → 52. The host's new skipped-songs list
// adds `truncate` on the singer and the song (+2); the stage ticker's joined `truncate` line
// becomes per-entry parts that wrap (-1). CSS ellipsis inside `min-w-0` rows; the full
// text stays in the DOM text node for AT.
// 2026-11-26 (core-p1-stack7): +8 in origin/main were HomeEditor.tsx (2) and HomeShelfInspector.tsx (6); sidebar group and player chapter/queue (564214807, 0feafca3d) use CSS classes instead.
// 2026-11-26 (CORE-3514): -3 -> 57 after removing summary truncation in HomeEditor.tsx and whitespace-nowrap on HomeShelfInspector.tsx switches so labels wrap; the 5 remaining sites carry title attributes for graceful truncation.
// 2026-12-07 (PR #285): +2 -> 59 for PluginSurfaceRenderer.tsx item title truncate and description line-clamp-3.
// 2026-12-10 (stack 7, CORE-2962): +6 -> 65 for `whitespace-nowrap` on FeedSubscriptionRow.tsx
// table cells (last poll, counts, retention, dates). No overflow clip; the full text stays in the DOM.
// 2026-12-11 (stack 11, CORE-3138): +5 -> 70 for `truncate` on the assign-media forms: the
// audiobook credit and series titles, the KindEntityPicker item class and selected label, and
// the Parts editor row title. Each sits in a `min-w-0` flex row; CSS ellipsis only, and the
// full text stays in the DOM text node for AT.
// 2026-12-12 (stack 14, CORE-3133): +1 -> 71 for `truncate` on the track title in the Assign
// From library panel (AssignLibraryPanel.tsx). It sits in a `min-w-0` flex row; CSS ellipsis
// only, and the full title stays in the DOM text node for AT.
// 2026-12-13 (stack 24): +3 -> 74. UnmatchedPage's bulk-progress bar takes `overflow-hidden`
// to round its fill (no text inside). ThemeStudioPage takes two `truncate` spans on the theme
// name in a `min-w-0` flex row; CSS ellipsis only, and the full name stays in the DOM text node.
// 2026-12-18 (CORE-4759, photo culling): +3 -> 77. PhotoCullView's compare pane and grid card
// image wrappers take `overflow-hidden` to clip the zoomed or cropped image (no text inside). The
// pane caption takes one `truncate` on the photo title; CSS ellipsis only, and the full title
// stays in the DOM text node for AT.
// CORE-4726: +1 for the ServerSection toggle. CSS ellipsis leaves the
// full label in the button's accessible name alongside a decorative icon.
// CORE-5042: +1 -> 79 for `truncate` on the on-disk value in DualTruthInspector.tsx. It sits in a
// wrapping flex row; CSS ellipsis only, and the full value stays in the DOM text node for AT.
const CLIP_BASELINE = 79;

function tsSources(dir: string, acc: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      // `src/test/`, `src/storybook/`, and `src/components/storybook/` are dev scaffolding, not shipping UI — out of ratchet scope.
      if (entry.name === "test" || entry.name === "storybook") continue;
      tsSources(full, acc);
    } else if (/\.tsx?$/.test(entry.name) && !/\.(test|spec|stories)\.tsx?$/.test(entry.name)) {
      acc.push(full);
    }
  }
  return acc;
}

describe("ADR-0034 text-expansion gate — clip-surface ratchet", () => {
  it("does not add clip-prone Tailwind utilities beyond the reviewed baseline", () => {
    let count = 0;
    const sites: string[] = [];
    for (const file of tsSources(resolve("src"))) {
      const rel = file.slice(file.indexOf("src/"));
      for (const line of readFileSync(file, "utf8").split("\n")) {
        if (CLIP_UTILITY.test(line)) {
          count += 1;
          sites.push(rel);
        }
      }
    }
    expect(
      count,
      `clip-utility count ${count} != baseline ${CLIP_BASELINE}. New/removed clip sites:\n` +
        `${[...new Set(sites)].join("\n")}\n` +
        `If a site was added, confirm it truncates gracefully under expansion ` +
        `(full value reachable by AT, no overlap — docs/design/text-expansion-gate.md) and update CLIP_BASELINE.`,
    ).toBe(CLIP_BASELINE);
  });
});

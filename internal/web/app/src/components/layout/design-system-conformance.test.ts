import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

const appRoot = resolve(import.meta.dirname, "../../..");
const sourceRoot = join(appRoot, "src");

const skippedDirectories = new Set([
  "coverage",
  "dist",
  "node_modules",
  "playwright-report",
  "test-results",
]);

function walkSourceFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const fullPath = join(directory, entry.name);
    if (entry.isDirectory()) {
      if (skippedDirectories.has(entry.name)) return [];
      return walkSourceFiles(fullPath);
    }
    if (!/\.(?:[jt]sx?|css)$/.test(entry.name)) return [];
    if (/\.(?:test|spec)\.[jt]sx?$/.test(entry.name)) return [];
    return [fullPath];
  });
}

function toPosixRelative(root: string, target: string): string {
  return relative(root, target).replaceAll("\\", "/");
}

// ---------------------------------------------------------------------------
// Shrink-only legacy allowlists (tighten as files are migrated; never grow)
// ---------------------------------------------------------------------------

const LEGACY_CROSS_AREA_IMPORTS = [
  "areas/console/AdminGate.tsx",
  "areas/console/index.tsx",
  "areas/console/lib/previewMedia.ts",
  "areas/console/sections/Config.tsx",
  "areas/manage/index.tsx",
  "areas/manage/pages/AddFeedDialog.tsx",
  "areas/manage/pages/BackupExportPage.tsx",
  "areas/manage/pages/BackupKeySection.tsx",
  "areas/manage/pages/BackupOpsSection.tsx",
  "areas/manage/pages/BulkOpsPage.tsx",
  "areas/manage/pages/EditFeedDialog.tsx",
  "areas/manage/pages/FeedSettingsSection.tsx",
  "areas/manage/pages/FeedSubscriptionRow.tsx",
  "areas/manage/pages/ProfileSettings.tsx",
  "areas/manage/pages/SeedFolderSection.tsx",
  "areas/manage/pages/SongbookPage.tsx",
  "areas/manage/pages/SubscriptionsPage.tsx",
  "areas/slideshow/AmbientRemotePage.tsx",
  "areas/slideshow/SlideshowPage.tsx",
  "areas/slideshow/lib/slideGroup.ts",
  "areas/slideshow/lib/slideshow.ts",
  "areas/slideshow/lib/slideshowDriver.ts",
  "areas/viewer/index.tsx",
  "areas/viewer/pages/CollectionPage.tsx",
  "areas/viewer/pages/LibraryBrowsePage.tsx",
  "areas/viewer/pages/ProfilePickerPage.tsx",
] as const;

const LEGACY_AD_HOC_VIEWER_PAGE_WRAPPERS = [
  "areas/viewer/pages/ProfilePickerPage.tsx",
  "areas/viewer/pages/ThemeStudioPage.tsx",
] as const;

const LEGACY_MYDATA_BORROWERS = [
  "areas/viewer/components/CollectionShareSheet.tsx",
  "areas/viewer/components/EntityChildSearch.tsx",
  "areas/viewer/pages/CollectionListPage.tsx",
  "areas/viewer/pages/PlayOnDisplayPage.tsx",
  "areas/viewer/pages/RemotePage.tsx",
] as const;

const LEGACY_RAW_SELECTS = [
  "areas/console/sections/Config.tsx",
  "areas/console/sections/JellyfinCompat.tsx",
  "areas/console/sections/LibrarySetupFields.tsx",
  "areas/console/sections/Plugins.tsx",
  "areas/manage/pages/ProfileSettings.tsx",
  "areas/slideshow/SlideshowPage.tsx",
  "areas/viewer/components/HomeEditor.tsx",
  "areas/viewer/components/HomeFocusEditor.tsx",
  "areas/viewer/components/HomeFocusSwitcher.tsx",
  "areas/viewer/components/HomeRuleBuilder.tsx",
  "areas/viewer/components/HomeShelfInspector.tsx",
  "areas/viewer/components/SmartPlaylistEditor.tsx",
  "areas/viewer/components/StartRadio.tsx",
  "areas/viewer/components/feeds/FeedCatalogue.tsx",
  "areas/viewer/components/feeds/FeedList.tsx",
  "areas/viewer/components/feeds/FeedRouteSelect.tsx",
] as const;

const LEGACY_AD_HOC_ALERT_PARAGRAPHS = [
  "areas/console/AdminGate.tsx",
  "areas/console/sections/DevicePlayerBinding.tsx",
  "areas/console/sections/ItemReports.tsx",
  "areas/console/sections/PlayerProfiles.tsx",
  "areas/console/sections/Plugins.tsx",
  "areas/console/sections/Profiles.tsx",
  "areas/console/sections/ProfilesAccess.tsx",
  "areas/console/sections/RemoteAccess.tsx",
  "areas/enroll/AuthShell.tsx",
  "areas/manage/pages/RenamePage.tsx",
  "areas/setup/FolderPicker.tsx",
  "areas/setup/SetupWizard.tsx",
  "areas/viewer/components/AddToCollectionDialog.tsx",
  "areas/viewer/components/AddToPlaylistDialog.tsx",
  "areas/viewer/components/CollectionShareSheet.tsx",
  "areas/viewer/components/PluginSurfaceRenderer.tsx",
  "areas/viewer/components/ReportItemProblemDialog.tsx",
  "areas/viewer/components/RevealControls.tsx",
  "areas/viewer/components/SmartPlaylistEditor.tsx",
  "areas/viewer/components/SubtitleSearchDialog.tsx",
  "areas/viewer/components/feeds/FeedDiscover.tsx",
  "areas/viewer/components/feeds/FeedFollowPanel.tsx",
  "areas/viewer/pages/SmartPlaylistPage.tsx",
  "areas/viewer/player/WatchPartyPanel.tsx",
  "components/beamfall/profile/ProfilePhotoEditor.tsx",
] as const;

const LEGACY_AREA_CSS_FILES = [
  "areas/console/AdminSessionBadge.css",
  "areas/console/console.css",
  "areas/manage/manage.css",
  "areas/slideshow/ambient-remote.css",
  "areas/slideshow/slideshow.css",
  "areas/viewer/actions/hidden.css",
  "areas/viewer/components/ThemePreview.css",
  "areas/viewer/components/karaoke-library.css",
  "areas/viewer/components/library-places.css",
  "areas/viewer/components/listening.css",
  "areas/viewer/live/live-tv.css",
  "areas/viewer/pages/collection-grid.css",
  "areas/viewer/pages/entity-detail.css",
  "areas/viewer/pages/image-viewer.css",
  "areas/viewer/pages/library-categories.css",
  "areas/viewer/pages/media-detail.css",
  "areas/viewer/party/party.css",
  "areas/viewer/player/cast/cast.css",
  "areas/viewer/player/mini-player.css",
  "areas/viewer/player/player-deferred.css",
  "areas/viewer/remote/remote.css",
] as const;

// ---------------------------------------------------------------------------
// Detectors
// ---------------------------------------------------------------------------

const IMPORT_SPECIFIER_RE =
  /(?:^|\n)\s*(?:import|export)\s+(?:type\s+)?(?:[^;"']*?\s+from\s+)?["']([^"']+)["']|\bimport\(\s*["']([^"']+)["']\s*\)/g;
const AD_HOC_WRAPPER_RE =
  /\bmx-auto\b[^"'`\n]*\bflex\b[^"'`\n]*\bmax-w-|\bflex\b[^"'`\n]*\bmx-auto\b[^"'`\n]*\bmax-w-/;
const MYDATA_CLASS_RE = /(?<![/.\w-])mydata(?:-[a-z0-9-]+)?(?![.\w/-])/;
const RAW_SELECT_RE = /<select(?=[\s>])/;
const JSX_ALERT_TAG_RE = /<(?:p|div|span)\b[^>]*>/gs;
const ROLE_ALERT_ATTR_RE = /\brole=["']alert["']/;
const STATE_DANGER_TEXT_RE = /\btext-(?:\[var\(--state-danger\)\]|\(--state-danger\))/;

export function findCrossAreaTargets(sourcePath: string, source: string): string[] {
  const areaMatch = sourcePath.match(/^areas\/([^/]+)\//);
  if (!areaMatch || !/\.[jt]sx?$/.test(sourcePath)) return [];
  const sourceArea = areaMatch[1];
  const sourceFileDir = dirname(resolve(sourceRoot, sourcePath));
  const targets = new Set<string>();

  for (const match of source.matchAll(IMPORT_SPECIFIER_RE)) {
    const specifier = match[1] ?? match[2];
    if (!specifier) continue;
    let targetArea: string | null = null;
    if (specifier.startsWith("@/areas/")) {
      targetArea = specifier.slice("@/areas/".length).split("/")[0] ?? null;
    } else if (specifier.startsWith(".")) {
      const resolved = resolve(sourceFileDir, specifier);
      const targetRel = toPosixRelative(sourceRoot, resolved);
      const targetMatch = targetRel.match(/^areas\/([^/]+)\//);
      if (targetMatch) targetArea = targetMatch[1];
    }
    if (targetArea && targetArea !== sourceArea) {
      targets.add(targetArea);
    }
  }
  return [...targets].sort();
}

export function hasAdHocViewerPageWrapper(sourcePath: string, source: string): boolean {
  if (!sourcePath.startsWith("areas/viewer/pages/") || !/\.[jt]sx?$/.test(sourcePath)) {
    return false;
  }
  return AD_HOC_WRAPPER_RE.test(source);
}

export function hasMydataClassBorrowing(sourcePath: string, source: string): boolean {
  if (
    sourcePath === "areas/viewer/pages/MyDataPage.tsx" ||
    sourcePath === "components/chrome/chrome.css" ||
    !/\.[jt]sx?$/.test(sourcePath)
  ) {
    return false;
  }
  return MYDATA_CLASS_RE.test(source);
}

export function hasRawSelectElement(sourcePath: string, source: string): boolean {
  if (!sourcePath.startsWith("areas/") || !/\.[jt]sx?$/.test(sourcePath)) return false;
  return RAW_SELECT_RE.test(source);
}

export function hasAdHocAlertParagraph(sourcePath: string, source: string): boolean {
  if (
    !/\.[jt]sx?$/.test(sourcePath) ||
    sourcePath.startsWith("components/layout/") ||
    sourcePath.startsWith("components/ui/")
  ) {
    return false;
  }
  for (const match of source.matchAll(JSX_ALERT_TAG_RE)) {
    const tag = match[0];
    if (ROLE_ALERT_ATTR_RE.test(tag) && STATE_DANGER_TEXT_RE.test(tag)) {
      return true;
    }
  }
  return false;
}

function assertShrinkOnlyRatchet(actual: string[], allowlist: readonly string[]): void {
  const actualSet = new Set(actual);
  const allowSet = new Set(allowlist);
  const unexpected = actual.filter((file) => !allowSet.has(file)).sort();
  const stale = allowlist.filter((file) => !actualSet.has(file)).sort();
  expect({ unexpected, stale }).toEqual({ unexpected: [], stale: [] });
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe("design system conformance", () => {
  describe("detector unit checks", () => {
    it("detects cross-area imports via alias and relative paths", () => {
      expect(
        findCrossAreaTargets(
          "areas/manage/pages/Example.tsx",
          'import { ConfirmButton } from "@/areas/console/ConfirmButton";',
        ),
      ).toEqual(["console"]);
      expect(
        findCrossAreaTargets(
          "areas/manage/pages/Example.tsx",
          'import { helper } from "../../viewer/lib/helper";',
        ),
      ).toEqual(["viewer"]);
      expect(
        findCrossAreaTargets(
          "areas/manage/pages/Example.tsx",
          'import { PageContainer } from "@/components/layout/PageContainer";\nimport { local } from "../local";',
        ),
      ).toEqual([]);
    });

    it("detects ad-hoc mx-auto flex max-w-* wrappers in viewer pages", () => {
      expect(
        hasAdHocViewerPageWrapper(
          "areas/viewer/pages/NewPage.tsx",
          '<div className="mx-auto flex max-w-4xl flex-col gap-6">',
        ),
      ).toBe(true);
      expect(
        hasAdHocViewerPageWrapper(
          "areas/viewer/pages/NewPage.tsx",
          '<PageContainer width="medium">',
        ),
      ).toBe(false);
    });

    it("detects .mydata class borrowing outside MyDataPage.tsx", () => {
      expect(
        hasMydataClassBorrowing(
          "areas/viewer/pages/NewPage.tsx",
          '<section className="mydata-panel">',
        ),
      ).toBe(true);
      expect(
        hasMydataClassBorrowing(
          "areas/viewer/pages/MyDataPage.tsx",
          '<section className="mydata-panel">',
        ),
      ).toBe(false);
      expect(hasMydataClassBorrowing("areas/viewer/index.tsx", '<Route path="/mydata" />')).toBe(
        false,
      );
    });

    it("detects raw <select elements in src/areas/", () => {
      expect(
        hasRawSelectElement(
          "areas/viewer/pages/NewPage.tsx",
          '<select id="sort" value={sort}><option value="a">A</option></select>',
        ),
      ).toBe(true);
      expect(
        hasRawSelectElement(
          "areas/viewer/pages/NewPage.tsx",
          "<Select value={sort}><SelectTrigger /></Select>",
        ),
      ).toBe(false);
    });

    it("detects ad-hoc role=alert danger paragraphs outside Tier 1/2", () => {
      expect(
        hasAdHocAlertParagraph(
          "areas/viewer/pages/NewPage.tsx",
          '<p role="alert" className="text-sm text-[var(--state-danger)]">{err}</p>',
        ),
      ).toBe(true);
      expect(
        hasAdHocAlertParagraph(
          "areas/viewer/pages/NewPage.tsx",
          '<p role="alert" className="text-sm text-(--state-danger)">{err}</p>',
        ),
      ).toBe(true);
      expect(
        hasAdHocAlertParagraph(
          "components/layout/InlineAlert.tsx",
          '<div role="alert" className="text-sm text-[var(--state-danger)]">{children}</div>',
        ),
      ).toBe(false);
    });
  });

  describe("shrink-only codebase ratchets", () => {
    const files = walkSourceFiles(sourceRoot).map((fullPath) => ({
      path: toPosixRelative(sourceRoot, fullPath),
      content: readFileSync(fullPath, "utf8"),
    }));

    it("1. forbids new cross-area imports under src/areas/", () => {
      const actual = files
        .filter((f) => findCrossAreaTargets(f.path, f.content).length > 0)
        .map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_CROSS_AREA_IMPORTS);
    });

    it("2. forbids new ad-hoc mx-auto flex max-w-* wrappers in src/areas/viewer/pages/", () => {
      const actual = files
        .filter((f) => hasAdHocViewerPageWrapper(f.path, f.content))
        .map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_AD_HOC_VIEWER_PAGE_WRAPPERS);
    });

    it("3. forbids .mydata class borrowing outside MyDataPage.tsx", () => {
      const actual = files
        .filter((f) => hasMydataClassBorrowing(f.path, f.content))
        .map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_MYDATA_BORROWERS);
    });

    it("4. forbids new raw <select elements in src/areas/", () => {
      const actual = files.filter((f) => hasRawSelectElement(f.path, f.content)).map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_RAW_SELECTS);
    });

    it("5a. forbids new ad-hoc role=alert danger paragraphs", () => {
      const actual = files
        .filter((f) => hasAdHocAlertParagraph(f.path, f.content))
        .map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_AD_HOC_ALERT_PARAGRAPHS);
    });

    it("5b. forbids new .css files under src/areas/", () => {
      const actual = files
        .filter((f) => f.path.startsWith("areas/") && f.path.endsWith(".css"))
        .map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_AREA_CSS_FILES);
    });

    it("6. prints design-system adoption scorecard and enforces Vite main-chunk budget when built", () => {
      const pageContainerCount = files.filter(
        (f) => f.path.startsWith("areas/") && f.content.includes("<PageContainer"),
      ).length;
      const detailHeroCount = files.filter(
        (f) => f.path.startsWith("areas/") && f.content.includes("<DetailHeroLayout"),
      ).length;
      const scorecard = {
        pageContainerAdopters: pageContainerCount,
        detailHeroAdopters: detailHeroCount,
        remainingCrossAreaImports: LEGACY_CROSS_AREA_IMPORTS.length,
        remainingAdHocViewerWrappers: LEGACY_AD_HOC_VIEWER_PAGE_WRAPPERS.length,
        remainingMydataBorrowers: LEGACY_MYDATA_BORROWERS.length,
        remainingRawSelects: LEGACY_RAW_SELECTS.length,
        remainingAdHocAlerts: LEGACY_AD_HOC_ALERT_PARAGRAPHS.length,
        remainingAreaCssFiles: LEGACY_AREA_CSS_FILES.length,
      };
      console.info("[design-system scorecard]", JSON.stringify(scorecard));
      expect(detailHeroCount).toBeGreaterThanOrEqual(4);
      expect(pageContainerCount).toBeGreaterThanOrEqual(4);

      const assetsDir = resolve(appRoot, "../app-dist/production/assets");
      if (existsSync(assetsDir)) {
        const assets = readdirSync(assetsDir);
        const indexChunk = assets.find((name) => /^index-[^.]+\.js$/.test(name));
        expect(indexChunk).toBeDefined();
        const indexBytes = statSync(join(assetsDir, indexChunk!)).size;
        expect(indexBytes).toBeLessThanOrEqual(50 * 1024);
      }
    });
  });
});

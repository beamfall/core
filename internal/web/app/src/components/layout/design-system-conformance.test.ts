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

const LEGACY_AD_HOC_VIEWER_PAGE_WRAPPERS = [] as const;

const LEGACY_MYDATA_BORROWERS = [] as const;

const LEGACY_RAW_SELECTS = [] as const;

const LEGACY_AD_HOC_ALERT_PARAGRAPHS = [] as const;

// Remaining native type="radio" inputs (no RadioGroup primitive in src/components/ui yet).
const LEGACY_RAW_INPUTS = [
  "areas/console/sections/AddLibrary.tsx",
  "areas/console/sections/SignInSecurity.tsx",
  "areas/manage/pages/unmatched/SuppressionPanel.tsx",
  "areas/slideshow/SlideshowPage.tsx",
  "areas/viewer/components/HomeMediaViewControl.tsx",
  "areas/viewer/components/feeds/FeedFollowPanel.tsx",
  "areas/viewer/pages/PartyHostPage.tsx",
  "areas/viewer/pages/ProfileSettingsPage.tsx",
  "areas/viewer/player/WatchPartyPanel.tsx",
  "components/beamfall/LibraryIconPicker.tsx",
  "components/beamfall/profile/AvatarChooser.tsx",
  "components/beamfall/surface/index.tsx",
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

const LEGACY_RAW_BUTTONS = [
  "areas/console/sections/Health.tsx",
  "areas/console/sections/Profiles.tsx",
  "areas/console/sections/RemoteAccess.tsx",
  "areas/manage/pages/SongbookPage.tsx",
  "areas/manage/pages/UnmatchedPage.tsx",
  "areas/manage/pages/unmatched/RecordInbox.tsx",
  "areas/slideshow/SlideshowPage.tsx",
  "areas/viewer/actions/HiddenControls.tsx",
  "areas/viewer/actions/ItemActions.tsx",
  "areas/viewer/components/AccessRequestControl.tsx",
  "areas/viewer/components/ContainerChildren.tsx",
  "areas/viewer/components/ContainerMediaRows.tsx",
  "areas/viewer/components/DetailStage.tsx",
  "areas/viewer/components/EntityMasterDetailBrowse.tsx",
  "areas/viewer/components/ExtensionRequestControl.tsx",
  "areas/viewer/components/FilterBar.tsx",
  "areas/viewer/components/Hero.tsx",
  "areas/viewer/components/HomeAddShelfDialog.tsx",
  "areas/viewer/components/HomeEditor.tsx",
  "areas/viewer/components/HomeRuleBuilder.tsx",
  "areas/viewer/components/HomeShelfInspector.tsx",
  "areas/viewer/components/KaraokeSongbook.tsx",
  "areas/viewer/components/LibraryBrowseToolbar.tsx",
  "areas/viewer/components/LibraryDateRail.tsx",
  "areas/viewer/components/LibraryDisplayToggle.tsx",
  "areas/viewer/components/LibraryLetterRail.tsx",
  "areas/viewer/components/MediaItemCard.tsx",
  "areas/viewer/components/PosterPickerDialog.tsx",
  "areas/viewer/components/PosterSizeControl.tsx",
  "areas/viewer/components/RevealControls.tsx",
  "areas/viewer/components/SectionView.tsx",
  "areas/viewer/components/SpoilerGuard.tsx",
  "areas/viewer/components/StartRadio.tsx",
  "areas/viewer/components/TrackList.tsx",
  "areas/viewer/components/ViewerFilmstrip.tsx",
  "areas/viewer/components/WatchTogetherButton.tsx",
  "areas/viewer/components/feeds/FeedCatalogue.tsx",
  "areas/viewer/components/feeds/FeedFollowPanel.tsx",
  "areas/viewer/live/LiveGuideGrid.tsx",
  "areas/viewer/live/LiveTvView.tsx",
  "areas/viewer/pages/CastCrewPage.tsx",
  "areas/viewer/pages/EntityPage.tsx",
  "areas/viewer/pages/HistoryPage.tsx",
  "areas/viewer/pages/ImageViewerPage.tsx",
  "areas/viewer/pages/LibraryViews.tsx",
  "areas/viewer/pages/MediaDetailPage.tsx",
  "areas/viewer/pages/PlayerPage.tsx",
  "areas/viewer/pages/PlaylistPage.tsx",
  "areas/viewer/pages/ProfilePickerPage.tsx",
  "areas/viewer/pages/ProfileSettingsPage.tsx",
  "areas/viewer/pages/SearchPage.tsx",
  "areas/viewer/pages/SeeAllPage.tsx",
  "areas/viewer/pages/SmartPlaylistPage.tsx",
  "areas/viewer/player/AirPlayControl.tsx",
  "areas/viewer/player/AudioStage.tsx",
  "areas/viewer/player/ChaptersDrawer.tsx",
  "areas/viewer/player/ListeningControls.tsx",
  "areas/viewer/player/LyricsPanel.tsx",
  "areas/viewer/player/MiniPlayer.tsx",
  "areas/viewer/player/MusicQueuePanel.tsx",
  "areas/viewer/player/NextInSequenceCard.tsx",
  "areas/viewer/player/NowPlayingDetails.tsx",
  "areas/viewer/player/PlayerCustomizerPanel.tsx",
  "areas/viewer/player/PlayerTransport.tsx",
  "areas/viewer/player/PlayingNextCard.tsx",
  "areas/viewer/player/PrePlayStage.tsx",
  "areas/viewer/player/SkippedOverlay.tsx",
  "areas/viewer/player/StillWatchingPrompt.tsx",
  "areas/viewer/player/SubtitleStylePanel.tsx",
  "areas/viewer/player/SyncNudger.tsx",
  "areas/viewer/player/TransportMenu.tsx",
  "areas/viewer/player/UpNextCard.tsx",
  "areas/viewer/player/UpNextDrawer.tsx",
  "areas/viewer/player/VisualControls.tsx",
  "areas/viewer/player/cast/CastControl.tsx",
  "areas/viewer/remote/PlayOnButton.tsx",
  "areas/viewer/remote/RemoteReceiver.tsx",
  "components/assign/AssignChildColumn.tsx",
  "components/assign/AssignPanel.tsx",
  "components/beamfall/workbench/PathPickerField.tsx",
  "components/chrome/AccountMenu.tsx",
  "components/chrome/AppShell.tsx",
  "components/chrome/LaunchLensOverlay.tsx",
  "components/chrome/LibrarySidebar.tsx",
  "components/chrome/ModeLensPill.tsx",
  "components/chrome/PhoneTabBar.tsx",
  "components/chrome/SectionMenu.tsx",
  "components/layout/DetailHeroLayout.tsx",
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
const RAW_TEXTAREA_OR_DIALOG_RE = /<(?:textarea|dialog)(?=[\s>/])/;
const RAW_INPUT_OPEN_RE = /<input(?=[\s>/])/g;
const RAW_BUTTON_OPEN_RE = /<button(?=[\s>/])/;
const EXCLUDED_INPUT_TYPE_RE =
  /\btype\s*=\s*(?:"(?:file|hidden|color|range)"|'(?:file|hidden|color|range)'|\{\s*["'](?:file|hidden|color|range)["']\s*\})/;
const IMPORT_CLAUSE_RE =
  /(?:^|\n)\s*import\s+(?!type\b)([\s\S]*?)\s+from\s+["']([^"']+)["']|(?:^|\n)\s*import\s+["']([^"']+)["']/g;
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

function stripJsxComments(source: string): string {
  // Strip block comments and full-line // comments without mangling string URLs like "https://".
  return source.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");
}

function extractJsxOpeningTag(source: string, startIndex: number): string {
  let quote: '"' | "'" | "`" | null = null;
  let braceDepth = 0;
  for (let i = startIndex; i < source.length; i += 1) {
    const ch = source[i];
    if (quote) {
      if (ch === "\\") {
        i += 1;
        continue;
      }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") {
      quote = ch;
    } else if (ch === "{") {
      braceDepth += 1;
    } else if (ch === "}" && braceDepth > 0) {
      braceDepth -= 1;
    } else if (ch === ">" && braceDepth === 0) {
      return source.slice(startIndex, i + 1);
    }
  }
  return source.slice(startIndex);
}

export function hasRawTextareaOrDialog(sourcePath: string, source: string): boolean {
  if (!/\.[jt]sx?$/.test(sourcePath) || sourcePath.startsWith("components/ui/")) return false;
  return RAW_TEXTAREA_OR_DIALOG_RE.test(stripJsxComments(source));
}

export function hasRawInputElement(sourcePath: string, source: string): boolean {
  if (!/\.[jt]sx?$/.test(sourcePath) || sourcePath.startsWith("components/ui/")) return false;
  const cleaned = stripJsxComments(source);
  for (const match of cleaned.matchAll(RAW_INPUT_OPEN_RE)) {
    const tag = extractJsxOpeningTag(cleaned, match.index ?? 0);
    if (!EXCLUDED_INPUT_TYPE_RE.test(tag)) {
      return true;
    }
  }
  return false;
}

export function hasRawButtonElement(sourcePath: string, source: string): boolean {
  if (
    !/\.[jt]sx?$/.test(sourcePath) ||
    sourcePath.startsWith("components/ui/") ||
    sourcePath.startsWith("storybook/") ||
    sourcePath.startsWith("components/storybook/") ||
    sourcePath.startsWith("test/") ||
    /\.(?:test|spec|stories)\.[jt]sx?$/.test(sourcePath)
  ) {
    return false;
  }
  return RAW_BUTTON_OPEN_RE.test(stripJsxComments(source));
}

function parseNamedSpecifiers(clause: string): string[] {
  const braceMatch = clause.match(/\{([\s\S]*?)\}/);
  if (!braceMatch) return [];
  return braceMatch[1]
    .split(",")
    .map((part) => part.trim())
    .filter((part) => part && !part.startsWith("type "))
    .map((part) => part.replace(/\s+as\s+\w+$/, "").trim())
    .filter(Boolean);
}

const BARREL_REEXPORTS: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  "components/beamfall/profile": {
    AvatarChooser: "components/beamfall/profile/AvatarChooser.tsx",
    ProfileAvatar: "components/beamfall/profile/ProfileAvatar.tsx",
    ProfilePhotoEditor: "components/beamfall/profile/ProfilePhotoEditor.tsx",
  },
  "components/beamfall/workbench": {
    HelpTip: "components/beamfall/workbench/HelpTip.tsx",
    PathPickerField: "components/beamfall/workbench/PathPickerField.tsx",
    PresetSelect: "components/beamfall/workbench/PresetSelect.tsx",
    TimeOfDaySelect: "components/beamfall/workbench/PresetSelect.tsx",
  },
};

function resolveImportedComponentFiles(
  sourcePath: string,
  source: string,
  componentFileBySymbol: Map<string, string>,
): Set<string> {
  const imported = new Set<string>();
  const sourceFileDir = dirname(resolve(sourceRoot, sourcePath));
  for (const match of source.matchAll(IMPORT_CLAUSE_RE)) {
    const clause = match[1] ?? "";
    const specifier = match[2] ?? match[3];
    if (!specifier) continue;

    let targetRelNoExt: string | null = null;
    if (specifier.startsWith("@/")) {
      targetRelNoExt = specifier.slice("@/".length).replace(/\.[jt]sx?$/, "");
    } else if (specifier.startsWith(".")) {
      targetRelNoExt = toPosixRelative(sourceRoot, resolve(sourceFileDir, specifier)).replace(
        /\.[jt]sx?$/,
        "",
      );
    }
    if (!targetRelNoExt) continue;

    if (targetRelNoExt === "components/layout" || targetRelNoExt === "components/layout/index") {
      for (const name of parseNamedSpecifiers(clause)) {
        const mapped = componentFileBySymbol.get(name);
        if (mapped) imported.add(mapped);
      }
      continue;
    }

    const normalizedBarrel = targetRelNoExt.replace(/\/index$/, "");
    const barrelMap = BARREL_REEXPORTS[normalizedBarrel];
    if (barrelMap) {
      let importedDirectFromIndex = false;
      for (const name of parseNamedSpecifiers(clause)) {
        const mapped = barrelMap[name];
        if (mapped) imported.add(mapped);
        else importedDirectFromIndex = true;
      }
      if (
        importedDirectFromIndex &&
        existsSync(resolve(sourceRoot, `${normalizedBarrel}/index.tsx`))
      ) {
        imported.add(`${normalizedBarrel}/index.tsx`);
      }
      continue;
    }

    if (/^components\/(?:ui|layout|chrome|beamfall|assign)\//.test(targetRelNoExt)) {
      if (existsSync(resolve(sourceRoot, `${targetRelNoExt}.tsx`))) {
        imported.add(`${targetRelNoExt}.tsx`);
      } else if (existsSync(resolve(sourceRoot, `${targetRelNoExt}/index.tsx`))) {
        imported.add(`${targetRelNoExt}/index.tsx`);
      }
    }
  }
  return imported;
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

    it("detects raw <textarea and <dialog elements outside src/components/ui/", () => {
      expect(
        hasRawTextareaOrDialog("areas/viewer/pages/NewPage.tsx", "<textarea rows={3} />"),
      ).toBe(true);
      expect(
        hasRawTextareaOrDialog("areas/viewer/pages/NewPage.tsx", "<dialog open>hi</dialog>"),
      ).toBe(true);
      expect(
        hasRawTextareaOrDialog("components/ui/textarea.tsx", '<textarea data-slot="textarea" />'),
      ).toBe(false);
    });

    it("detects raw <input elements outside src/components/ui/ except file/hidden/color/range", () => {
      expect(
        hasRawInputElement("areas/viewer/pages/NewPage.tsx", '<input type="text" value="a" />'),
      ).toBe(true);
      expect(
        hasRawInputElement("areas/viewer/pages/NewPage.tsx", '<input type="checkbox" checked />'),
      ).toBe(true);
      expect(
        hasRawInputElement(
          "areas/viewer/pages/NewPage.tsx",
          '<input onChange={(e) => setX(e)} type="range" min={0} max={10} />',
        ),
      ).toBe(false);
      expect(
        hasRawInputElement(
          "areas/viewer/pages/NewPage.tsx",
          '<input type="file" accept="image/*" />\n// <input type="date">',
        ),
      ).toBe(false);
      expect(hasRawInputElement("components/ui/input.tsx", '<input data-slot="input" />')).toBe(
        false,
      );
    });

    it("detects raw <button elements outside src/components/ui/ and storybook/test scaffolding", () => {
      expect(
        hasRawButtonElement("areas/viewer/pages/NewPage.tsx", '<button type="button">Go</button>'),
      ).toBe(true);
      expect(
        hasRawButtonElement("components/chrome/NewBar.tsx", "<button onClick={fn}>Click</button>"),
      ).toBe(true);
      expect(hasRawButtonElement("components/ui/button.tsx", '<button data-slot="button" />')).toBe(
        false,
      );
      expect(
        hasRawButtonElement(
          "areas/viewer/components/New.stories.tsx",
          '<button type="button">Story</button>',
        ),
      ).toBe(false);
      expect(
        hasRawButtonElement(
          "storybook/Helper.tsx",
          '<button type="button">Storybook helper</button>',
        ),
      ).toBe(false);
      expect(
        hasRawButtonElement(
          "components/storybook/Gallery.tsx",
          '<button type="button">Gallery</button>',
        ),
      ).toBe(false);
      expect(
        hasRawButtonElement("test/helper.tsx", '<button type="button">Test helper</button>'),
      ).toBe(false);
      expect(
        hasRawButtonElement("areas/viewer/pages/NewPage.tsx", "// <button>commented</button>"),
      ).toBe(false);
      expect(hasRawButtonElement("areas/viewer/pages/NewPage.tsx", "<Button>Lego</Button>")).toBe(
        false,
      );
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
        remainingRawInputs: LEGACY_RAW_INPUTS.length,
        remainingRawButtons: LEGACY_RAW_BUTTONS.length,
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

    it("7. forbids raw <textarea and <dialog elements outside src/components/ui/", () => {
      const actual = files
        .filter((f) => hasRawTextareaOrDialog(f.path, f.content))
        .map((f) => f.path)
        .sort();
      expect(actual).toEqual([]);
    });

    it("8. forbids new raw <input elements outside src/components/ui/", () => {
      const actual = files.filter((f) => hasRawInputElement(f.path, f.content)).map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_RAW_INPUTS);
    });

    it("9. enforces 100% Storybook story coverage across src/components/ and 1:1 consumer coverage for ui/ and layout/", () => {
      const tier12Components = files
        .filter(
          (f) =>
            /^(?:components\/ui|components\/layout)\/[^/]+\.tsx$/.test(f.path) &&
            !f.path.endsWith(".stories.tsx") &&
            !f.path.endsWith("/index.tsx"),
        )
        .map((f) => f.path)
        .sort();

      const allComponentFiles = files
        .filter(
          (f) =>
            /^components\/(?:ui|layout|chrome|beamfall|assign)\/.*\.tsx$/.test(f.path) &&
            !f.path.endsWith(".stories.tsx"),
        )
        .map((f) => f.path)
        .sort();

      const layoutSymbolToFile = new Map<string, string>();
      for (const path of tier12Components) {
        if (path.startsWith("components/layout/")) {
          const symbol = path.slice("components/layout/".length, -".tsx".length);
          layoutSymbolToFile.set(symbol, path);
        }
      }

      const storyFiles = files.filter((f) => f.path.endsWith(".stories.tsx"));
      const prodFiles = files.filter(
        (f) =>
          (f.path.startsWith("areas/") || f.path.startsWith("components/")) &&
          !f.path.endsWith(".stories.tsx") &&
          /\.[jt]sx?$/.test(f.path),
      );

      const storyImports = new Set<string>();
      for (const sf of storyFiles) {
        for (const dep of resolveImportedComponentFiles(sf.path, sf.content, layoutSymbolToFile)) {
          storyImports.add(dep);
        }
      }

      const prodImports = new Set<string>();
      for (const pf of prodFiles) {
        const isLayoutInternal = pf.path.startsWith("components/layout/");
        for (const dep of resolveImportedComponentFiles(pf.path, pf.content, layoutSymbolToFile)) {
          if (dep === pf.path) continue;
          if (isLayoutInternal && dep.startsWith("components/layout/")) continue;
          prodImports.add(dep);
        }
      }

      const missingStories = allComponentFiles.filter((c) => !storyImports.has(c));
      const missingConsumers = tier12Components.filter((c) => !prodImports.has(c));
      expect({ missingStories, missingConsumers }).toEqual({
        missingStories: [],
        missingConsumers: [],
      });
    });

    it("10. forbids new raw <button elements outside src/components/ui/", () => {
      const actual = files.filter((f) => hasRawButtonElement(f.path, f.content)).map((f) => f.path);
      assertShrinkOnlyRatchet(actual, LEGACY_RAW_BUTTONS);
    });
  });
});

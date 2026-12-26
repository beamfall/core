import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Link } from "react-router";
import { ViewerActions } from "@/areas/viewer/components/ViewerActions";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { NavigationManifest, ViewerPluginInfo } from "@/lib/graphql/types";
import { RegisterProvider } from "@/lib/register";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { STORY_MANIFEST } from "@/storybook/fixtures";
import { AccountMenu } from "./AccountMenu";
import { AppShell } from "./AppShell";
import { AreaErrorBoundary, ShellErrorBoundary } from "./ErrorBoundary";
import { ExperienceLensProvider, useExperienceLens } from "./experienceLens";
import { LaunchLensOverlay } from "./LaunchLensOverlay";
import { LibrarySidebar } from "./LibrarySidebar";
import { ModeLensPill } from "./ModeLensPill";
import { PhoneTabBar } from "./PhoneTabBar";
import { RouteProgressBar } from "./RouteProgressBar";
import { SectionMenu } from "./SectionMenu";
import { ServerSection } from "./ServerSection";
import { RevealSetting, SettingsMenuIntro } from "./SettingsMenuIntro";
import { SharedSidebar } from "./SharedSidebar";
import { SidebarResizer } from "./SidebarResizer";
import { MAIN_CONTENT_ID, SkipLink } from "./SkipLink";

const meta: Meta = {
  title: "Tier 3 / Chrome",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

function AlwaysThrows(): never {
  throw new Error("Simulated area chunk error");
}

export const ErrorBoundaryFallback: Story = {
  render: () => {
    const [healthy, setHealthy] = useState(false);
    return (
      <div className="space-y-4">
        <div className="flex items-center gap-3">
          <Button size="sm" variant="outline" onClick={() => setHealthy((prev) => !prev)}>
            {healthy ? "Simulate error" : "Recover area"}
          </Button>
          <span className="text-dense text-[var(--text-muted)]">
            Wraps an area panel with AreaErrorBoundary resetKey recovery.
          </span>
        </div>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
          <AreaErrorBoundary resetKey={healthy ? "ok" : "fault"}>
            {healthy ? (
              <p className="m-0 text-sm text-[var(--text-secondary)]">
                Area recovered cleanly after resetKey change.
              </p>
            ) : (
              <AlwaysThrows />
            )}
          </AreaErrorBoundary>
        </div>
      </div>
    );
  },
};

export const PhoneTabBars: Story = {
  parameters: {
    viewport: { defaultViewport: "phone" },
  },
  render: () => {
    const [drawerGroup, setDrawerGroup] = useState<"libraries" | "personal" | null>(null);
    return (
      <div className="space-y-3 pb-20">
        <p className="m-0 text-dense text-[var(--text-muted)]">
          PhoneTabBar docks to the bottom edge below 761px (switch viewport to Phone to preview).
        </p>
        {drawerGroup && (
          <Badge variant="secondary" role="status">
            Drawer group requested: {drawerGroup}
          </Badge>
        )}
        <PhoneTabBar
          pathname="/"
          onHome={true}
          sidebarId="story-phone-sidebar"
          drawerGroup={drawerGroup}
          showPersonal={true}
          onOpenGroup={(group) => setDrawerGroup((prev) => (prev === group ? null : group))}
        />
      </div>
    );
  },
};

const LENS_MANIFEST: NavigationManifest = {
  profileID: "story-profile",
  revealed: false,
  generatedAt: "2026-12-15T00:00:00Z",
  libraries: [
    { id: "lib-films", title: "Movies", pluginID: "plug-video", previewClips: false, icon: "film" },
    {
      id: "lib-music",
      title: "Music",
      pluginID: "plug-audio",
      previewClips: false,
      icon: "headphones",
    },
    {
      id: "lib-photos",
      title: "Photos",
      pluginID: "plug-image",
      previewClips: false,
      icon: "image",
    },
  ],
  layouts: [],
  navigation: [],
  theme: { accentColor: "var(--beam-gold-500)" },
};

const LENS_PLUGINS: ViewerPluginInfo[] = [
  { id: "plug-video", displayName: { en: "Video" }, mediaClasses: ["video"] },
  { id: "plug-audio", displayName: { en: "Audio" }, mediaClasses: ["audio"] },
  { id: "plug-image", displayName: { en: "Photos" }, mediaClasses: ["image"] },
];

const LENS_SESSION: SessionState = {
  session: null,
  manifest: LENS_MANIFEST,
  profiles: [],
  loading: false,
  needsEnroll: false,
  accessEnded: false,
  error: null,
  isManager: false,
  revealed: false,
  refresh: async () => {},
  promote: async () => {},
  reveal: async () => false,
  relock: async () => {},
  switchProfile: async () => {},
  refreshProfiles: async () => {},
  refreshSession: async () => {},
};

export const ModeLensPills: Story = {
  render: () => (
    <SessionContext.Provider value={LENS_SESSION}>
      <ExperienceLensProvider initialPlugins={LENS_PLUGINS}>
        <div className="flex flex-col items-start gap-6">
          <div className="space-y-2">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">Sidebar (expanded)</h2>
            <div className="w-60 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3">
              <ModeLensPill variant="sidebar" />
            </div>
          </div>

          <div className="space-y-2">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
              Sidebar (collapsed rail)
            </h2>
            <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-2">
              <ModeLensPill variant="sidebar" collapsed />
            </div>
          </div>

          <div className="space-y-2">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">Inline</h2>
            <ModeLensPill variant="inline" />
          </div>
        </div>
      </ExperienceLensProvider>
    </SessionContext.Provider>
  ),
};

export const SkipLinks: Story = {
  render: () => (
    <div className="space-y-4">
      <SkipLink />
      <p className="m-0 text-dense text-[var(--text-muted)]">
        Press Tab inside the canvas to reveal the SkipLink at the top-start corner.
      </p>
      <main
        id={MAIN_CONTENT_ID}
        tabIndex={-1}
        className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4 text-sm text-[var(--text-secondary)]"
      >
        Main content region (#{MAIN_CONTENT_ID}) receives focus when SkipLink is activated.
      </main>
    </div>
  ),
};

export const RouteProgressBars: Story = {
  render: () => {
    const [active, setActive] = useState(true);
    return (
      <div className="space-y-4">
        <RouteProgressBar active={active} delayMs={0} />
        <div className="flex items-center gap-3">
          <Button size="sm" variant="outline" onClick={() => setActive((prev) => !prev)}>
            {active ? "Stop progress bar" : "Start progress bar"}
          </Button>
          <span className="text-dense text-[var(--text-muted)]">
            2px top-of-viewport indicator ({active ? "active" : "idle"}).
          </span>
        </div>
      </div>
    );
  },
};

export const ShellErrorBoundaries: Story = {
  render: () => {
    const [fault, setFault] = useState(false);
    return (
      <div className="space-y-4">
        <div className="flex items-center gap-3">
          <Button size="sm" variant="outline" onClick={() => setFault((prev) => !prev)}>
            {fault ? "Recover shell" : "Simulate shell fault"}
          </Button>
          <span className="text-dense text-[var(--text-muted)]">
            Top-level ShellErrorBoundary protecting the application chrome.
          </span>
        </div>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
          <ShellErrorBoundary key={fault ? "fault" : "ok"}>
            {fault ? (
              <AlwaysThrows />
            ) : (
              <p className="m-0 text-sm text-[var(--text-secondary)]">
                ShellErrorBoundary is guarding the root route tree.
              </p>
            )}
          </ShellErrorBoundary>
        </div>
      </div>
    );
  },
};

export const AccountMenus: Story = {
  render: () => (
    <div className="flex items-center justify-between rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-4 py-3">
      <span className="text-sm text-[var(--text-secondary)]">
        Click the profile avatar to open AccountMenu (with ServerActivity link on phones).
      </span>
      <AccountMenu showActivity />
    </div>
  ),
};

export const LibrarySidebarsAndResizers: Story = {
  render: () => {
    const [width, setWidth] = useState(256);
    const [collapsed, setCollapsed] = useState(false);
    const [resizing, setResizing] = useState(false);

    return (
      <SessionContext.Provider value={LENS_SESSION}>
        <ExperienceLensProvider initialPlugins={LENS_PLUGINS}>
          <div className="space-y-3">
            <div className="flex flex-wrap items-center gap-3">
              <Button size="sm" variant="outline" onClick={() => setCollapsed((c) => !c)}>
                {collapsed ? "Expand sidebar" : "Collapse to rail"}
              </Button>
              <span className="text-dense text-[var(--text-muted)]" role="status">
                Sidebar width: {width}px {resizing ? "(dragging)" : ""}
              </span>
            </div>
            <div className="relative flex min-h-[420px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)]">
              <LibrarySidebar
                id="story-library-sidebar"
                navigation={STORY_MANIFEST.navigation}
                libraries={STORY_MANIFEST.libraries}
                activeNodeId={STORY_MANIFEST.navigation[0]?.id ?? ""}
                collapsed={collapsed}
                drawer={false}
                onNavigate={() => {}}
                showPersonal
                pathname="/"
                style={{ width: collapsed ? undefined : `${width}px` }}
              />
              {!collapsed && (
                <SidebarResizer
                  sidebarId="story-library-sidebar"
                  width={width}
                  onChange={setWidth}
                  onCommit={setWidth}
                  onResizingChange={setResizing}
                />
              )}
              <div className="flex-1 p-6">
                <p className="m-0 text-sm text-[var(--text-secondary)]">
                  Main content area beside LibrarySidebar &amp; SidebarResizer.
                </p>
              </div>
            </div>
          </div>
        </ExperienceLensProvider>
      </SessionContext.Provider>
    );
  },
};

function LaunchLensTrigger() {
  const { openLaunchLens } = useExperienceLens();
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Button type="button" size="sm" variant="outline" onClick={openLaunchLens}>
        Open Launch Lens Overlay
      </Button>
      <span className="text-dense text-[var(--text-muted)]">
        Opens the Watch / Listen / All modality picker dialog with recent previews.
      </span>
    </div>
  );
}

export const LaunchLensOverlays: Story = {
  render: () => (
    <SessionContext.Provider value={LENS_SESSION}>
      <ExperienceLensProvider initialPlugins={LENS_PLUGINS}>
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <LaunchLensTrigger />
          <LaunchLensOverlay />
        </div>
      </ExperienceLensProvider>
    </SessionContext.Provider>
  ),
};

export const SectionMenusAndSettingsIntro: Story = {
  parameters: {
    register: "console",
  },
  render: () => (
    <div className="grid max-w-4xl gap-6 md:grid-cols-[260px_minmax(0,1fr)]">
      <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
        <SectionMenu label="Console sections" current="Health">
          <SettingsMenuIntro area="console" />
          <ul className="mt-3 list-none space-y-1 p-0 text-sm">
            <li>
              <Link to="/console" className="block rounded px-2 py-1.5 hover:bg-[var(--bg-raised)]">
                Overview
              </Link>
            </li>
            <li>
              <Link
                to="/console/health"
                aria-current="page"
                className="block rounded bg-[var(--bg-raised)] px-2 py-1.5 font-medium"
              >
                Health
              </Link>
            </li>
            <li>
              <Link
                to="/console/config"
                className="block rounded px-2 py-1.5 hover:bg-[var(--bg-raised)]"
              >
                Configuration
              </Link>
            </li>
          </ul>
        </SectionMenu>
      </div>

      <div className="space-y-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
        <RevealSetting />
        <h2 className="m-0 text-base font-semibold text-[var(--text-primary)]">
          RevealSetting Anchor Target
        </h2>
        <div
          data-setting="backgroundWorkers"
          className="rounded-lg border border-[var(--border-hairline)] p-3 text-sm text-[var(--text-secondary)]"
        >
          Searching in SettingsMenuIntro navigates with revealState and scrolls/focuses matching
          controls via RevealSetting.
        </div>
      </div>
    </div>
  ),
};

export const AppShellFrameStory: Story = {
  render: () => (
    <RegisterProvider>
      <ExperienceLensProvider initialPlugins={LENS_PLUGINS}>
        <div className="-m-6">
          <AppShell actions={<ViewerActions />}>
            <div className="mx-auto max-w-3xl space-y-2 p-4">
              <h1 className="m-0 text-xl font-semibold text-[var(--text-primary)]">
                AppShell Chrome Preview
              </h1>
              <p className="m-0 text-sm text-[var(--text-secondary)]">
                Renders the persistent header, area switcher, AccountMenu, LibrarySidebar,
                SidebarResizer, SkipLink, and main landmark together.
              </p>
            </div>
          </AppShell>
        </div>
      </ExperienceLensProvider>
    </RegisterProvider>
  ),
};

export const SharedLibrariesLoading: Story = {
  render: () => (
    <aside className="bf-side w-64">
      <SharedSidebar pathname="/circles" onNavigate={() => {}} />
    </aside>
  ),
};

export const ServerSections: Story = {
  render: () => (
    <div className="w-56">
      {["Home", "Studio"].map((label) => (
        <ServerSection key={label} label={label} serverID={"story-" + label} compact={false}>
          <ul className="bf-side-list">
            {["Library A", "Library B"].map((name) => (
              <li key={name}>
                <Link to="/" className="bf-side-link">
                  {name}
                </Link>
              </li>
            ))}
          </ul>
        </ServerSection>
      ))}
    </div>
  ),
};

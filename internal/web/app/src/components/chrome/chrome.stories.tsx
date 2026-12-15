import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { NavigationManifest, ViewerPluginInfo } from "@/lib/graphql/types";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { AreaErrorBoundary } from "./ErrorBoundary";
import { ExperienceLensProvider } from "./experienceLens";
import { ModeLensPill } from "./ModeLensPill";
import { PhoneTabBar } from "./PhoneTabBar";
import { RouteProgressBar } from "./RouteProgressBar";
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
        <div className="rounded-[var(--radius-surface)] border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4">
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
            <div className="w-60 rounded-[var(--radius-surface)] border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3">
              <ModeLensPill variant="sidebar" />
            </div>
          </div>

          <div className="space-y-2">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
              Sidebar (collapsed rail)
            </h2>
            <div className="rounded-[var(--radius-surface)] border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2">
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
        className="rounded-[var(--radius-surface)] border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-4 text-sm text-[var(--text-secondary)]"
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

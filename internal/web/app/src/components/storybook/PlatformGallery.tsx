import { CheckCircle2, Laptop, Monitor, Play, Smartphone, Tablet, Tv } from "lucide-react";
import { useState } from "react";
import { InlineAlert, PageContainer, PageHeader } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardAction,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Tabs } from "@/components/ui/tabs";

export type PlatformId = "web" | "apple" | "android";
export type PlatformFilter = "all" | PlatformId;

export type SurfaceId =
  | "web-phone"
  | "web-tablet"
  | "web-desktop"
  | "web-tv"
  | "apple-ios"
  | "apple-ipados"
  | "apple-macos"
  | "apple-tvos"
  | "android-phone"
  | "android-tablet"
  | "android-tv";

interface SurfaceCardSpec {
  id: SurfaceId;
  platform: PlatformId;
  name: string;
  target: string;
  viewport: string;
  orientation: "portrait" | "landscape";
  tokenSource: string;
  harness: string;
  parityFocus: string;
}

export const WEB_SURFACES: readonly SurfaceCardSpec[] = [
  {
    id: "web-phone",
    platform: "web",
    name: "Web · Phone",
    target: "Responsive SPA",
    viewport: "390 × 844",
    orientation: "portrait",
    tokenSource: "tokens.css (1.6.0)",
    harness: "Storybook Viewport: phone",
    parityFocus: "Bottom PhoneTabBar, single-column PageContainer, 44px touch targets",
  },
  {
    id: "web-tablet",
    platform: "web",
    name: "Web · Tablet",
    target: "Responsive SPA",
    viewport: "820 × 1180",
    orientation: "portrait",
    tokenSource: "tokens.css (1.6.0)",
    harness: "Storybook Viewport: tablet",
    parityFocus: "Collapsible rail, 2-column grid density, adaptive detail hero",
  },
  {
    id: "web-desktop",
    platform: "web",
    name: "Web · Desktop",
    target: "Viewer / Manage / Console",
    viewport: "1440 × 900",
    orientation: "landscape",
    tokenSource: "tokens.css (1.6.0)",
    harness: "Storybook Viewport: desktop",
    parityFocus: "Persistent LibrarySidebar, multi-register surfaces, keyboard focus rings",
  },
  {
    id: "web-tv",
    platform: "web",
    name: "Web · 10-Foot TV",
    target: "Cinema / Leanback Web",
    viewport: "1920 × 1080",
    orientation: "landscape",
    tokenSource: "tokens.css (1.6.0)",
    harness: "Storybook Viewport: tv10ft",
    parityFocus: "High-contrast Cinema stage, 10-foot typography & focus-ring scale",
  },
];

export const APPLE_SURFACES: readonly SurfaceCardSpec[] = [
  {
    id: "apple-ios",
    platform: "apple",
    name: "iOS",
    target: "BeamfallMobile (iPhone)",
    viewport: "390 × 844 pt",
    orientation: "portrait",
    tokenSource: "BeamfallDesignSystem (1.6.0)",
    harness: "BeamfallAppleLab · ui-catalog",
    parityFocus: "Bottom tab navigation, VoiceOver + Dynamic Type (APPLE-7)",
  },
  {
    id: "apple-ipados",
    platform: "apple",
    name: "iPadOS",
    target: "BeamfallMobile (iPad)",
    viewport: "820 × 1180 pt",
    orientation: "portrait",
    tokenSource: "BeamfallDesignSystem (1.6.0)",
    harness: "BeamfallAppleLab · ui-catalog",
    parityFocus: "Sidebar split view, multi-column shelf density, pointer hover",
  },
  {
    id: "apple-macos",
    platform: "apple",
    name: "macOS",
    target: "BeamfallManager",
    viewport: "1440 × 900 pt",
    orientation: "landscape",
    tokenSource: "BeamfallDesignSystem (1.6.0)",
    harness: "BeamfallAppleLab · UICatalogSnapshotTests",
    parityFocus: "NavigationSplitView detail stage, workbench controls, 2× Retina baselines",
  },
  {
    id: "apple-tvos",
    platform: "apple",
    name: "tvOS",
    target: "BeamfallTV",
    viewport: "1920 × 1080 pt",
    orientation: "landscape",
    tokenSource: "BeamfallDesignSystem (1.6.0)",
    harness: "BeamfallAppleLab · tvOS catalog scheme",
    parityFocus: "10-foot focus engine, transport overlay & scrubbing focus states",
  },
];

export const ANDROID_SURFACES: readonly SurfaceCardSpec[] = [
  {
    id: "android-phone",
    platform: "android",
    name: "Android Phone",
    target: ":app-mobile (Compact)",
    viewport: "412 × 915 dp",
    orientation: "portrait",
    tokenSource: "BeamfallTokens.kt (1.6.0)",
    harness: "beamfall-android-ui/lab",
    parityFocus: "Material 3 Compose Bf* primitives, bottom navigation bar",
  },
  {
    id: "android-tablet",
    platform: "android",
    name: "Android Tablet",
    target: ":app-mobile (Expanded)",
    viewport: "840 × 1200 dp",
    orientation: "portrait",
    tokenSource: "BeamfallTokens.kt (1.6.0)",
    harness: "beamfall-android-ui/lab",
    parityFocus: "Navigation rail + two-pane detail layout, Roborazzi baselines",
  },
  {
    id: "android-tv",
    platform: "android",
    name: "Google TV",
    target: ":app-tv (Leanback)",
    viewport: "1920 × 1080",
    orientation: "landscape",
    tokenSource: "BeamfallTokens.kt (1.6.0)",
    harness: "beamfall-android-ui/lab",
    parityFocus: "D-pad focus traversal, 10-foot overscan-safe cinema surfaces",
  },
];

function SurfaceIcon({ id }: { id: SurfaceId }) {
  if (id.endsWith("phone") || id === "apple-ios") {
    return <Smartphone className="size-4 text-[var(--text-muted)]" aria-hidden />;
  }
  if (id.endsWith("tablet") || id === "apple-ipados") {
    return <Tablet className="size-4 text-[var(--text-muted)]" aria-hidden />;
  }
  if (id.endsWith("tv") || id === "apple-tvos") {
    return <Tv className="size-4 text-[var(--text-muted)]" aria-hidden />;
  }
  if (id === "apple-macos") {
    return <Laptop className="size-4 text-[var(--text-muted)]" aria-hidden />;
  }
  return <Monitor className="size-4 text-[var(--text-muted)]" aria-hidden />;
}

function LiveWebPreview({ surface }: { surface: SurfaceCardSpec }) {
  const [directPlay, setDirectPlay] = useState(true);
  const switchId = `parity-direct-play-${surface.id}`;
  const isCompact = surface.orientation === "portrait";

  return (
    <div
      data-surface-preview={surface.id}
      className="flex flex-col gap-3 rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-3"
    >
      <div className="flex items-center justify-between gap-2 border-b border-[var(--border-hairline)] pb-2">
        <span className="text-xs font-semibold text-[var(--text-primary)]">Orbital Horizon</span>
        <Badge variant="secondary">Live</Badge>
      </div>

      <div
        className={
          isCompact ? "flex flex-col gap-2.5" : "grid grid-cols-[1fr_auto] items-center gap-3"
        }
      >
        <div className="flex flex-col gap-1">
          <span className="text-xs text-[var(--text-secondary)]">
            4K HDR · Direct Play ready across registers
          </span>
          <div className="flex items-center gap-2 pt-1">
            <Switch id={switchId} checked={directPlay} onCheckedChange={setDirectPlay} />
            <Label htmlFor={switchId} className="text-xs text-[var(--text-secondary)]">
              Direct play
            </Label>
          </div>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" type="button">
            <Play aria-hidden />
            Play
          </Button>
          <Button size="sm" variant="outline" type="button">
            Queue
          </Button>
        </div>
      </div>

      <div className="flex items-center justify-between text-xs text-[var(--text-muted)]">
        <span className="inline-flex items-center gap-1">
          <CheckCircle2 className="size-3.5 text-[var(--state-direct)]" aria-hidden />
          {directPlay ? "Stream: Direct" : "Stream: Transcode"}
        </span>
        <span data-numeric>{surface.viewport}</span>
      </div>
    </div>
  );
}

function NativeSnapshotSlot({
  surface,
  snapshotSrc,
}: {
  surface: SurfaceCardSpec;
  snapshotSrc?: string;
}) {
  if (snapshotSrc) {
    return (
      <div className="overflow-hidden rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-root)]">
        <img
          src={snapshotSrc}
          alt={`${surface.name} (${surface.target}) parity snapshot`}
          className="block h-44 w-full object-cover"
        />
      </div>
    );
  }

  const isPortrait = surface.orientation === "portrait";

  return (
    <div
      data-snapshot-slot={surface.id}
      className="flex flex-col justify-between gap-3 rounded-[var(--radius-field)] border border-dashed border-[var(--border-control-quiet)] contrast-more:border-[var(--border-control)] bg-[var(--bg-root)] p-3"
    >
      <div className="flex items-center justify-between gap-2">
        <Badge variant="outline">Snapshot slot</Badge>
        <span className="text-xs text-[var(--text-muted)]" data-numeric>
          {surface.viewport}
        </span>
      </div>

      <div
        aria-hidden
        className={`mx-auto flex w-full flex-col justify-between rounded-[var(--radius-control)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-2.5 ${
          isPortrait ? "max-w-[11rem] min-h-24" : "min-h-24"
        }`}
      >
        <div className="flex items-center justify-between gap-2">
          <span className="h-2 w-16 rounded-full bg-[var(--bg-raised)]" />
          <span className="h-2 w-8 rounded-full bg-[var(--accent)]" />
        </div>
        <div className={isPortrait ? "grid grid-cols-2 gap-1.5" : "grid grid-cols-3 gap-2"}>
          <span className="h-8 rounded-[var(--radius-control)] bg-[var(--bg-raised)]" />
          <span className="h-8 rounded-[var(--radius-control)] bg-[var(--bg-raised)]" />
          {!isPortrait && (
            <span className="h-8 rounded-[var(--radius-control)] bg-[var(--bg-raised)]" />
          )}
        </div>
      </div>

      <p className="m-0 text-xs text-[var(--text-muted)]">
        Awaiting exported capture from{" "}
        <code className="text-[var(--text-secondary)]">{surface.harness}</code>
      </p>
    </div>
  );
}

function SurfaceCard({ surface, snapshotSrc }: { surface: SurfaceCardSpec; snapshotSrc?: string }) {
  return (
    <Card className="justify-between">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <SurfaceIcon id={surface.id} />
          <span>{surface.name}</span>
        </CardTitle>
        <CardDescription>{surface.target}</CardDescription>
        <CardAction>
          <Badge variant={surface.platform === "web" ? "default" : "secondary"}>
            {surface.platform === "web" ? "Live" : "Parity Slot"}
          </Badge>
        </CardAction>
      </CardHeader>

      <CardContent className="flex flex-col gap-3">
        {surface.platform === "web" ? (
          <LiveWebPreview surface={surface} />
        ) : (
          <NativeSnapshotSlot surface={surface} snapshotSrc={snapshotSrc} />
        )}
        <p className="m-0 text-xs text-[var(--text-secondary)]">{surface.parityFocus}</p>
      </CardContent>

      <CardFooter className="flex-wrap justify-between gap-2 border-t border-[var(--border-hairline)] pt-4 text-xs text-[var(--text-muted)]">
        <span>{surface.tokenSource}</span>
        <span>{surface.harness}</span>
      </CardFooter>
    </Card>
  );
}

export interface PlatformGalleryProps {
  initialPlatform?: PlatformFilter;
  snapshots?: Partial<Record<SurfaceId, string>>;
}

export function PlatformGallery({ initialPlatform = "all", snapshots = {} }: PlatformGalleryProps) {
  const [platform, setPlatform] = useState<PlatformFilter>(initialPlatform);

  const showWeb = platform === "all" || platform === "web";
  const showApple = platform === "all" || platform === "apple";
  const showAndroid = platform === "all" || platform === "android";

  return (
    <PageContainer width="wide">
      <PageHeader
        title="Multi-Surface Parity Portal"
        subtitle="Live Web components alongside BeamfallAppleLab and beamfall-android-ui/lab form-factor parity slots on beamfall-design-system 1.6.0."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="secondary">Tokens 1.6.0</Badge>
            <Badge variant="outline">11 Form Factors</Badge>
          </div>
        }
      />

      <InlineAlert tone="info">
        Switch Register, Theme, Direction, and Viewport in the Storybook toolbar to inspect Web
        surfaces live across Phone (390×844), Tablet (820×1180), Desktop (1440×900), and 10-Foot TV
        (1920×1080).
      </InlineAlert>

      <Tabs.Root
        value={platform}
        onValueChange={(value) => setPlatform(value as PlatformFilter)}
        className="space-y-6"
      >
        <Tabs.List
          aria-label="Filter platform surfaces"
          className="inline-flex flex-wrap gap-1 rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-1"
        >
          {[
            { value: "all", label: "All Surfaces (11)" },
            { value: "web", label: "Web Live (4)" },
            { value: "apple", label: "Apple · BeamfallAppleLab (4)" },
            { value: "android", label: "Android · ui/lab (3)" },
          ].map((tab) => (
            <Tabs.Tab
              key={tab.value}
              value={tab.value}
              className="rounded-[var(--radius-control)] px-3 py-1.5 text-sm font-medium text-[var(--text-muted)] transition-colors data-[selected]:bg-[var(--bg-raised)] data-[selected]:text-[var(--text-primary)]"
            >
              {tab.label}
            </Tabs.Tab>
          ))}
        </Tabs.List>

        <div className="flex flex-col gap-8">
          {showWeb && (
            <section aria-labelledby="heading-web-surfaces" className="flex flex-col gap-4">
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <h2
                  id="heading-web-surfaces"
                  className="m-0 text-lg font-semibold text-[var(--text-primary)]"
                >
                  Web (Core Embedded SPA)
                </h2>
                <span className="text-xs text-[var(--text-muted)]">
                  Live interactive Tier 1 & Tier 2 primitives · Storybook 11
                </span>
              </div>
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
                {WEB_SURFACES.map((surface) => (
                  <SurfaceCard
                    key={surface.id}
                    surface={surface}
                    snapshotSrc={snapshots[surface.id]}
                  />
                ))}
              </div>
            </section>
          )}

          {showApple && (
            <section aria-labelledby="heading-apple-surfaces" className="flex flex-col gap-4">
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <h2
                  id="heading-apple-surfaces"
                  className="m-0 text-lg font-semibold text-[var(--text-primary)]"
                >
                  Apple (BeamfallAppleLab)
                </h2>
                <span className="text-xs text-[var(--text-muted)]">
                  beamfall-apple/ui-catalog · iOS, iPadOS, macOS, tvOS
                </span>
              </div>
              <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
                {APPLE_SURFACES.map((surface) => (
                  <SurfaceCard
                    key={surface.id}
                    surface={surface}
                    snapshotSrc={snapshots[surface.id]}
                  />
                ))}
              </div>
            </section>
          )}

          {showAndroid && (
            <section aria-labelledby="heading-android-surfaces" className="flex flex-col gap-4">
              <div className="flex flex-wrap items-baseline justify-between gap-2">
                <h2
                  id="heading-android-surfaces"
                  className="m-0 text-lg font-semibold text-[var(--text-primary)]"
                >
                  Android (beamfall-android-ui/lab)
                </h2>
                <span className="text-xs text-[var(--text-muted)]">
                  Compose :ui + :lab · Phone, Tablet, Google TV
                </span>
              </div>
              <div className="grid gap-4 md:grid-cols-3">
                {ANDROID_SURFACES.map((surface) => (
                  <SurfaceCard
                    key={surface.id}
                    surface={surface}
                    snapshotSrc={snapshots[surface.id]}
                  />
                ))}
              </div>
            </section>
          )}
        </div>
      </Tabs.Root>
    </PageContainer>
  );
}

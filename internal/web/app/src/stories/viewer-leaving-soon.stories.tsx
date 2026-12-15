import type { Meta, StoryObj } from "@storybook/react-vite";
import { Clock, Play } from "lucide-react";
import { useEffect, useMemo } from "react";
import { MediaItemCard } from "@/areas/viewer/components/MediaItemCard";
import { formatWatchBy, resetLeavingSoonDeadlinesCache } from "@/areas/viewer/lib/leavingSoon";
import { DetailHeroLayout } from "@/components/layout";
import { Button } from "@/components/ui/button";
import type { SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { createBackdropSvgDataUri, createPosterSvgDataUri } from "@/storybook/fixtures";
import type { StoryMockHandler } from "@/storybook/mockApi";

function isoDaysFromNow(days: number): string {
  const d = new Date();
  d.setDate(d.getDate() + days);
  d.setHours(18, 0, 0, 0);
  return d.toISOString();
}

const DEADLINES: Record<string, string> = {
  "ls-today": isoDaysFromNow(0),
  "ls-tomorrow": isoDaysFromNow(1),
  "ls-week": isoDaysFromNow(7),
};

const ITEMS: SourceItem[] = [
  {
    id: "ls-today",
    kind: "media",
    mediaClass: "video",
    title: "Solaris Drift",
    year: 2024,
    durationSeconds: 6120,
    certification: "PG-13",
    artwork: { poster: createPosterSvgDataUri("Solaris Drift", "2024 · PG-13", "ls-today") },
  },
  {
    id: "ls-tomorrow",
    kind: "media",
    mediaClass: "video",
    title: "Orbital Horizon",
    year: 2025,
    durationSeconds: 7860,
    certification: "PG",
    artwork: { poster: createPosterSvgDataUri("Orbital Horizon", "2025 · PG", "ls-tomorrow") },
  },
  {
    id: "ls-week",
    kind: "media",
    mediaClass: "video",
    title: "Meridian Crossing",
    year: 2026,
    durationSeconds: 5400,
    artwork: { poster: createPosterSvgDataUri("Meridian Crossing", "2026 · 1h 30m", "ls-week") },
  },
  {
    id: "ls-kept",
    kind: "media",
    mediaClass: "video",
    title: "Kept Archive (No Badge)",
    year: 2023,
    durationSeconds: 4920,
    artwork: { poster: createPosterSvgDataUri("Kept Archive", "2023 · Kept", "ls-kept") },
  },
];

function LeavingSoonShowcase({ enabled }: { enabled: boolean }) {
  const t = useT();
  const locale = useDisplayLocale();

  useMemo(() => {
    resetLeavingSoonDeadlinesCache();
  }, []);

  useEffect(() => {
    return () => {
      resetLeavingSoonDeadlinesCache();
    };
  }, []);

  const detailDeadline = enabled ? DEADLINES["ls-week"] : undefined;
  const watchByCallout = detailDeadline ? formatWatchBy(detailDeadline, locale, t) : "";

  return (
    <div className="space-y-8">
      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
          Leaving Soon Cards ({enabled ? "Retention Enabled" : "Retention Disabled"})
        </h2>
        <ul className="m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(160px,1fr))] gap-5 p-0">
          {ITEMS.map((item) => (
            <MediaItemCard key={item.id} item={item} showYear quickPlay={false} />
          ))}
        </ul>
      </section>

      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
          Media Detail Hero Callout
        </h2>
        <div className="bf-detail bf-media-detail max-w-4xl">
          <DetailHeroLayout
            as="section"
            hasBackdrop
            backdrop={
              <div className="bf-detail-backdrop">
                <img
                  src={createBackdropSvgDataUri("Meridian Crossing", "Leaving Soon", "ls-week-bg")}
                  alt=""
                  data-loaded="true"
                />
                <div className="bf-detail-scrim" />
              </div>
            }
            artwork={
              <img
                className="bf-detail-poster"
                src={createPosterSvgDataUri("Meridian Crossing", "2026 · 1h 30m", "ls-week")}
                alt=""
              />
            }
            title="Meridian Crossing"
            meta={
              <>
                <ul className="bf-detail-meta" aria-label={t("mediaDetailFacts")}>
                  <li>2026</li>
                  <li>1 h 30 min</li>
                  <li data-variant="rating">PG-13</li>
                </ul>
                {watchByCallout && (
                  <p className="bf-detail-watch-by">
                    <Clock size={14} aria-hidden="true" />
                    <span>{watchByCallout}</span>
                  </p>
                )}
              </>
            }
            body={
              <p className="bf-detail-overview">
                An expedition crew charts the outer boundary before the seasonal transit window
                closes.
              </p>
            }
            actions={
              <div className="bf-detail-controls">
                <div className="bf-detail-actions">
                  <Button size="lg" className="bf-detail-play">
                    <Play aria-hidden="true" />
                    {t("play")}
                  </Button>
                </div>
              </div>
            }
          />
        </div>
      </section>
    </div>
  );
}

function createDeadlinesHandler(enabled: boolean): Record<string, StoryMockHandler> {
  return {
    "/api/leaving-soon/deadlines": () => ({
      enabled,
      deadlines: enabled ? DEADLINES : {},
    }),
  };
}

const meta: Meta<typeof LeavingSoonShowcase> = {
  title: "Viewer/Leaving Soon Watch By",
  component: LeavingSoonShowcase,
  tags: ["autodocs"],
  parameters: {
    register: "viewer",
  },
};

export default meta;

type Story = StoryObj<typeof LeavingSoonShowcase>;

export const ActiveDeadlines: Story = {
  args: { enabled: true },
  parameters: {
    mockHandlers: createDeadlinesHandler(true),
  },
};

export const RetentionDisabled: Story = {
  args: { enabled: false },
  parameters: {
    mockHandlers: createDeadlinesHandler(false),
  },
};

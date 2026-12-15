import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import type { FieldFilters, Section, SourceItem } from "@/lib/graphql/types";
import {
  createBackdropSvgDataUri,
  createPosterSvgDataUri,
  createSquareArtSvgDataUri,
} from "@/storybook/fixtures";
import { WaveformBars } from "../player/WaveformBars";
import { FilterBar } from "./FilterBar";
import { MediaItemCard } from "./MediaItemCard";

const meta: Meta = {
  title: "Tier 4 / Viewer Elements",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const POSTER_ITEM: SourceItem = {
  id: "story-poster",
  kind: "media",
  mediaClass: "video",
  title: "Orbital Horizon",
  year: 2026,
  durationSeconds: 7860,
  certification: "PG-13",
  audienceScore: 8.4,
  artwork: { poster: createPosterSvgDataUri("Orbital Horizon", "2026 · PG-13", "story-poster") },
};

const WIDE_ITEM: SourceItem = {
  id: "story-wide",
  kind: "media",
  mediaClass: "video",
  title: "Signal Relay",
  year: 2025,
  durationSeconds: 2940,
  artworkSlots: { thumb: createBackdropSvgDataUri("Signal Relay", "2025 · 49m", "story-wide") },
};

const SQUARE_ITEM: SourceItem = {
  id: "story-square",
  kind: "entity",
  mediaClass: "audio",
  title: "Midnight Telemetry",
  year: 2024,
  byline: ["Clara Vance"],
  artwork: {
    poster: createSquareArtSvgDataUri("Midnight Telemetry", "Clara Vance · 2024", "story-square"),
  },
};

const WATCHED_ITEM: SourceItem = {
  id: "story-watched",
  kind: "media",
  mediaClass: "video",
  title: "Solaris Drift",
  year: 2023,
  durationSeconds: 6120,
  engagement: { completed: true },
  artwork: { poster: createPosterSvgDataUri("Solaris Drift", "2023 · Watched", "story-watched") },
};

const PROGRESS_ITEM: SourceItem = {
  id: "story-progress",
  kind: "media",
  mediaClass: "video",
  title: "Deep Field Nine",
  year: 2026,
  durationSeconds: 5400,
  engagement: { positionSeconds: 2700, durationSeconds: 5400 },
  artwork: { poster: createPosterSvgDataUri("Deep Field Nine", "2026 · 50%", "story-progress") },
};

const LOCKED_ITEM: SourceItem = {
  id: "story-locked",
  kind: "media",
  mediaClass: "video",
  title: "Restricted Archive",
  year: 2025,
  certification: "R",
  locked: true,
  artwork: { poster: createPosterSvgDataUri("Restricted Archive", "2025 · R", "story-locked") },
};

const DOMINANT_COLOR_ITEM: SourceItem = {
  id: "story-dominant-color",
  kind: "media",
  mediaClass: "video",
  title: "Amber Meridian",
  year: 2026,
  durationSeconds: 5100,
  artwork: {
    poster: createPosterSvgDataUri("Amber Meridian", "2026 · 1h 25m", "story-dominant-color"),
    dominantColor: "var(--beam-gold-500)",
  },
};

export const MediaItemCards: Story = {
  render: () => (
    <div className="space-y-8">
      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
          Poster, Square, Watched, Progress, Locked, and Dominant Color
        </h2>
        <ul className="m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(160px,1fr))] gap-5 p-0">
          <MediaItemCard item={POSTER_ITEM} showYear quickPlay={false} />
          <MediaItemCard item={SQUARE_ITEM} showYear quickPlay={false} />
          <MediaItemCard item={WATCHED_ITEM} showYear quickPlay={false} />
          <MediaItemCard item={PROGRESS_ITEM} showYear quickPlay={false} />
          <MediaItemCard item={LOCKED_ITEM} showYear quickPlay={false} />
          <MediaItemCard item={DOMINANT_COLOR_ITEM} showYear quickPlay={false} />
        </ul>
      </section>

      <section className="space-y-3">
        <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">Wide Thumbnail Card</h2>
        <ul className="m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(240px,1fr))] gap-5 p-0">
          <MediaItemCard item={WIDE_ITEM} display="thumbnail" showYear quickPlay={false} />
        </ul>
      </section>
    </div>
  ),
};

const FILTER_SECTION: Section = {
  id: "story-format-filter",
  kind: "filter-bar",
  title: { en: "Format" },
  artworkSlot: "thumb",
  source: { kind: "all-items" } as Section["source"],
  filters: [
    { field: "class", value: "video", label: { en: "Video" } },
    { field: "class", value: "audio", label: { en: "Audio" } },
    { field: "class", value: "image", label: { en: "Photos" } },
    { field: "resolution", value: "4k", label: { en: "4K UHD" } },
    { field: "resolution", value: "hdr", label: { en: "HDR10" } },
  ],
};

export const FilterBars: Story = {
  render: () => {
    const [selected, setSelected] = useState<FieldFilters>({ class: "video" });
    return (
      <FilterBar
        section={FILTER_SECTION}
        selected={selected}
        onToggle={(field, value) =>
          setSelected((prev) => {
            const next = { ...prev };
            if (next[field] === value) {
              delete next[field];
            } else {
              next[field] = value;
            }
            return next;
          })
        }
      />
    );
  },
};

const SAMPLE_PEAKS = Array.from({ length: 96 }, (_, index) => {
  const wave = 0.45 + 0.35 * Math.sin(index * 0.27) + 0.18 * Math.cos(index * 0.71);
  return Math.max(0.1, Math.min(1, Number(wave.toFixed(2))));
});

export const WaveformBarsVariants: Story = {
  render: () => (
    <div className="flex max-w-lg flex-col gap-6">
      <div className="space-y-1.5">
        <span className="block text-dense font-medium text-[var(--text-muted)]">
          Paused (42% played)
        </span>
        <div className="relative flex h-8 w-full items-center">
          <WaveformBars points={SAMPLE_PEAKS} progressPercent={42} />
        </div>
      </div>

      <div className="space-y-1.5">
        <span className="block text-dense font-medium text-[var(--text-muted)]">
          Playing with playhead bulge (65% played)
        </span>
        <div className="relative flex h-8 w-full items-center">
          <WaveformBars points={SAMPLE_PEAKS} progressPercent={65} playing />
        </div>
      </div>

      <div className="space-y-1.5">
        <span className="block text-dense font-medium text-[var(--text-muted)]">
          Placeholder (no peaks loaded)
        </span>
        <div className="relative flex h-8 w-full items-center">
          <WaveformBars points={null} progressPercent={0} />
        </div>
      </div>
    </div>
  ),
};

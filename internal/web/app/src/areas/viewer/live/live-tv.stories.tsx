import type { Meta, StoryObj } from "@storybook/react-vite";
import { useMemo } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { Badge } from "@/components/ui/badge";
import type { LiveSource, ScheduleSlot } from "@/lib/graphql/live";
import { buildStoryLiveSources } from "@/storybook/fixtures";
import { LiveGuideGrid } from "./LiveGuideGrid";
import { LiveSourceMark, slotTitle, useSlotTime } from "./LiveParts";
import { LiveTvView } from "./LiveTvView";
import "./live-tv.css";

const meta: Meta = {
  title: "Features/Live TV",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

export const LiveTvPopulated: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="m-0 text-lg font-semibold">Live TV Lineup & EPG</h1>
        <Badge variant="secondary">5 channels · 1 locked</Badge>
      </div>
      <LiveTvView libraryID="lib-live" />
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Nordic Cinema HD")).toBeInTheDocument();
      expect(canvas.getByText("Meridian News 24")).toBeInTheDocument();
    });

    const guideButton = canvas.getByRole("button", { name: "Guide" });
    await userEvent.click(guideButton);
    await waitFor(() => {
      expect(canvas.getByRole("region", { name: "Programme guide" })).toBeInTheDocument();
    });
  },
};

export const LiveGuideGridInteractive: Story = {
  render: () => {
    const now = useMemo(() => Date.now(), []);
    const sources = useMemo(() => buildStoryLiveSources(now), [now]);

    return (
      <div className="mx-auto max-w-6xl space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h1 className="m-0 text-lg font-semibold">Electronic Programme Guide</h1>
          <Badge variant="secondary">4-hour sliding window</Badge>
        </div>
        <LiveGuideGrid libraryID="lib-live" sources={sources} now={now} />
      </div>
    );
  },
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    const slotButton = await canvas.findByRole("button", { name: /^The Meridian Protocol,/ });
    await userEvent.click(slotButton);

    await waitFor(() => {
      expect(canvas.getByRole("region", { name: "Programme details" })).toBeInTheDocument();
    });

    await userEvent.click(canvas.getByRole("button", { name: "Close details" }));
    await waitFor(() => {
      expect(canvas.queryByRole("region", { name: "Programme details" })).toBeNull();
    });
  },
};

export const LivePartsGallery: Story = {
  render: () => {
    const now = Date.now();
    const sources = buildStoryLiveSources(now);
    const time = useSlotTime();

    const sampleSlots: { label: string; slot: ScheduleSlot }[] = [
      {
        label: "Regular airing",
        slot: sources[0]?.now ?? {
          liveSourceID: "live-ch-10",
          start: new Date(now - 900_000).toISOString(),
          end: new Date(now + 3_600_000).toISOString(),
          title: "The Meridian Protocol",
        },
      },
      {
        label: "Withheld rating ceiling",
        slot: {
          liveSourceID: "live-ch-21",
          start: new Date(now).toISOString(),
          end: new Date(now + 3_600_000).toISOString(),
          title: "Hidden Programme Name",
          withheld: true,
          rating: "TV-MA",
        },
      },
    ];

    const fallbackTitleOnlySource: LiveSource = {
      id: "live-ch-fallback",
      libraryID: "lib-live",
      title: "Studio Feed",
    };

    return (
      <div className="mx-auto max-w-4xl space-y-6">
        <h1 className="m-0 text-lg font-semibold">Live TV Building Blocks</h1>

        <section className="space-y-3">
          <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
            LiveSourceMark (artwork, channel number, title initials)
          </h2>
          <div className="flex flex-wrap items-center gap-4">
            {[sources[0], sources[2], fallbackTitleOnlySource].map((source) => (
              <div
                key={source.id}
                className="flex items-center gap-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3 py-2"
              >
                <LiveSourceMark source={source} />
                <div className="text-sm">
                  <div className="font-medium">{source.title}</div>
                  <div className="text-[var(--text-muted)]">
                    {source.number ? `Channel ${source.number}` : "Title initials"}
                  </div>
                </div>
              </div>
            ))}
          </div>
        </section>

        <section className="space-y-3">
          <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
            slotTitle & useSlotTime formatting
          </h2>
          <div className="grid gap-3 sm:grid-cols-2">
            {sampleSlots.map(({ label, slot }) => (
              <div
                key={label}
                className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4 text-sm"
              >
                <div className="text-xs text-[var(--text-muted)]">{label}</div>
                <div className="mt-1 font-medium">{slotTitle(slot, "Not available")}</div>
                <div className="mt-0.5 text-[var(--text-muted)]">
                  {time(Date.parse(slot.start))} – {time(Date.parse(slot.end))}
                </div>
              </div>
            ))}
          </div>
        </section>
      </div>
    );
  },
};

export const LiveTvEmpty: Story = {
  parameters: {
    dataState: "empty",
  },
  render: () => (
    <div className="mx-auto max-w-4xl space-y-4">
      <h1 className="m-0 text-lg font-semibold">Live TV (Empty)</h1>
      <LiveTvView libraryID="lib-live" />
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("No channels yet")).toBeInTheDocument();
    });
  },
};

export const LiveTvError: Story = {
  parameters: {
    dataState: "error",
  },
  render: () => (
    <div className="mx-auto max-w-4xl space-y-4">
      <h1 className="m-0 text-lg font-semibold">Live TV (Error)</h1>
      <LiveTvView libraryID="lib-live" />
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await waitFor(() => {
      expect(canvas.getByText("Channels could not be loaded")).toBeInTheDocument();
      expect(canvas.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    });
  },
};

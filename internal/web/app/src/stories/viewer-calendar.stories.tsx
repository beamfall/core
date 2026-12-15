import type { Meta, StoryObj } from "@storybook/react-vite";
import { AirCalendar } from "@/areas/viewer/components/AirCalendar";
import type { LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { createPosterSvgDataUri } from "@/storybook/fixtures";

const meta: Meta<typeof AirCalendar> = {
  title: "Viewer/Air Calendar",
  component: AirCalendar,
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj<typeof AirCalendar>;

const TODAY = new Date(Date.UTC(2026, 11, 15));

const LIBRARIES: LibrarySummary[] = [
  {
    id: "library-tv",
    title: "TV",
    pluginID: "filmtv",
    previewClips: false,
    icon: "tv",
    calendar: {
      enabled: true,
      defaultSelected: true,
      groupByContainer: true,
      artworkSlot: "poster",
      cardStyle: "episode",
      label: "Airings & Releases",
      expectedLabel: "Expected",
    },
  },
  {
    id: "library-films",
    title: "Films",
    pluginID: "filmtv",
    previewClips: false,
    icon: "film",
    calendar: {
      enabled: true,
      defaultSelected: true,
      groupByContainer: true,
      artworkSlot: "poster",
      cardStyle: "episode",
      label: "Airings & Releases",
      expectedLabel: "Expected",
    },
  },
];

const SEVERANCE_POSTER = createPosterSvgDataUri("Severance", "TV Series", "show-severance");
const STRIKE_POSTER = createPosterSvgDataUri("Strike", "TV Series", "show-strike");
const YELLOWJACKETS_POSTER = createPosterSvgDataUri(
  "Yellowjackets",
  "TV Series",
  "show-yellowjackets",
);
const DEXTER_POSTER = createPosterSvgDataUri("Dexter: Resurrection", "TV Series", "show-dexter");
const WILDWOOD_POSTER = createPosterSvgDataUri("Wildwood", "Film · 2026", "film-wildwood");

const CALENDAR_ITEMS: SourceItem[] = [
  {
    id: "ep-yj-401",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S04E01 · Cold Ground",
    summary: "54 min",
    subtitle: { en: "2026-12-13|aired" },
    engagement: { completed: true },
    container: {
      id: "show-yellowjackets",
      title: "Yellowjackets",
      artwork: { poster: YELLOWJACKETS_POSTER },
    },
  },
  {
    id: "ep-dex-108",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S01E08 · Quiet Water",
    summary: "52 min",
    subtitle: { en: "2026-12-13|aired" },
    engagement: { completed: false },
    container: {
      id: "show-dexter",
      title: "Dexter: Resurrection",
      artwork: { poster: DEXTER_POSTER },
    },
  },
  {
    id: "ep-strike-704",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S07E04 · The Running Grave Episode 4",
    summary: "59 min",
    subtitle: { en: "2026-12-14|aired" },
    engagement: { completed: false },
    container: {
      id: "show-strike",
      title: "Strike",
      artwork: { poster: STRIKE_POSTER },
    },
  },
  {
    id: "ep-strike-705",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S07E05 · The Running Grave Episode 5",
    summary: "60 min",
    subtitle: { en: "2026-12-15|aired" },
    engagement: { completed: false },
    container: {
      id: "show-strike",
      title: "Strike",
      artwork: { poster: STRIKE_POSTER },
    },
  },
  {
    id: "ep-sev-201",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S02E01 · Hello, Ms. Cobel",
    summary: "56 min",
    subtitle: { en: "2026-12-15|aired" },
    engagement: { completed: false },
    container: {
      id: "show-severance",
      title: "Severance",
      artwork: { poster: SEVERANCE_POSTER },
    },
  },
  {
    id: "film-wildwood",
    kind: "media",
    libraryID: "library-films",
    mediaClass: "video",
    title: "Wildwood",
    summary: "114 min",
    subtitle: { en: "2026-12-18|upcoming" },
    artwork: { poster: WILDWOOD_POSTER },
  },
  {
    id: "show-yellowjackets",
    kind: "entity",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "Yellowjackets",
    subtitle: { en: "2026-12-20|expected" },
    artwork: { poster: YELLOWJACKETS_POSTER },
  },
  {
    id: "show-severance",
    kind: "entity",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "Severance",
    subtitle: { en: "2026-12-22|expected" },
    artwork: { poster: SEVERANCE_POSTER },
  },
  {
    id: "show-severance-2",
    kind: "entity",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "Severance",
    subtitle: { en: "2026-12-29|expected" },
    artwork: { poster: SEVERANCE_POSTER },
  },
];

export const MonthView: Story = {
  render: () => (
    <div data-register="viewer">
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="month"
        today={TODAY}
      />
    </div>
  ),
};

export const WeekView: Story = {
  render: () => (
    <div data-register="viewer">
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="week"
        today={TODAY}
      />
    </div>
  ),
};

export const AgendaView: Story = {
  render: () => (
    <div data-register="viewer">
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="agenda"
        today={TODAY}
      />
    </div>
  ),
};

export const Horizontal: Story = {
  render: () => (
    <div data-register="viewer">
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="horizontal"
        today={TODAY}
      />
    </div>
  ),
};

export const ComingSoonFilter: Story = {
  render: () => (
    <div data-register="viewer">
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="agenda"
        initialStatus="coming-soon"
        today={TODAY}
      />
    </div>
  ),
};

export const MobileAgenda: Story = {
  parameters: {
    viewport: {
      defaultViewport: "phone",
    },
  },
  render: () => (
    <div data-register="viewer" style={{ maxWidth: 390 }}>
      <AirCalendar
        items={CALENDAR_ITEMS}
        libraries={LIBRARIES}
        defaultLibraryID=""
        initialView="agenda"
        today={TODAY}
      />
    </div>
  ),
};

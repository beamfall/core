import type { Meta, StoryObj } from "@storybook/react-vite";
import { useEffect } from "react";
import { SectionView } from "@/areas/viewer/components/SectionView";
import { WatchedByBadge } from "@/areas/viewer/components/WatchedByBadge";
import {
  type HouseholdViewerActivity,
  resetHouseholdWatchedSummaryCache,
} from "@/areas/viewer/lib/householdActivity";
import type { Section, SourceItem } from "@/lib/graphql/types";
import {
  createAvatarSvgDataUri,
  createPosterSvgDataUri,
  createSquareArtSvgDataUri,
} from "@/storybook/fixtures";

const ALEX: HouseholdViewerActivity = {
  profileID: "profile-alex",
  displayName: "Alex",
  avatar: "fox.0",
  pictureURL: createAvatarSvgDataUri("Alex"),
  watched: true,
  favorited: false,
  rating: 0,
  lastActivityAt: "2026-12-15T18:00:00Z",
};

const SAM: HouseholdViewerActivity = {
  profileID: "profile-sam",
  displayName: "Sam",
  avatar: "owl.2",
  pictureURL: createAvatarSvgDataUri("Sam"),
  watched: true,
  favorited: true,
  rating: 9,
  lastActivityAt: "2026-12-15T20:00:00Z",
};

const MIA: HouseholdViewerActivity = {
  profileID: "profile-mia",
  displayName: "Mia",
  avatar: "cat.4",
  watched: true,
  favorited: true,
  rating: 0,
  lastActivityAt: "2026-12-13T19:00:00Z",
};

const ELENA: HouseholdViewerActivity = {
  profileID: "profile-elena",
  displayName: "Elena",
  avatar: "star.1",
  pictureURL: createAvatarSvgDataUri("Elena"),
  watched: false,
  favorited: true,
  rating: 10,
  lastActivityAt: "2026-12-12T17:30:00Z",
};

const SUMMARY_RESPONSE = {
  enabled: true,
  byMedia: {
    "movie-wildwood": [SAM],
    "album-night-tides": [MIA, ALEX],
    "movie-past-lives": [ELENA, SAM, ALEX, MIA],
  },
  byEntity: {
    "show-severance": [ALEX, SAM],
  },
};

const meta: Meta<typeof WatchedByBadge> = {
  title: "Viewer/Household Activity",
  component: WatchedByBadge,
  tags: ["autodocs"],
  parameters: {
    register: "viewer",
    mockHandlers: {
      "/api/household-activity/summary": () => SUMMARY_RESPONSE,
    },
  },
};

export default meta;

type Story = StoryObj<typeof WatchedByBadge>;

export const BadgeVariants: Story = {
  render: () => (
    <div className="flex flex-col items-start gap-4 p-6">
      <WatchedByBadge viewers={[ALEX]} />
      <WatchedByBadge viewers={[SAM, ALEX]} />
      <WatchedByBadge viewers={[SAM, ALEX, MIA, ELENA]} />
    </div>
  ),
};

const FAMILY_SHELF_SECTION: Section = {
  id: "family-enjoying",
  kind: "shelf",
  title: { en: "Enjoyed by Family" },
  artworkSlot: "poster",
  source: { kind: "family-enjoying" },
};

const FAMILY_SHELF_ITEMS: SourceItem[] = [
  {
    id: "movie-wildwood",
    kind: "media",
    mediaClass: "video",
    libraryID: "library-films",
    title: "Wildwood",
    year: 2026,
    durationSeconds: 6720,
    summary: "112 min",
    subtitle: { en: "Loved by Sam" },
    artworkSlots: {
      poster: createPosterSvgDataUri("Wildwood", "Film · 2026", "fam-wildwood"),
    },
  },
  {
    id: "show-severance",
    kind: "entity",
    mediaClass: "video",
    libraryID: "library-tv",
    title: "Severance",
    year: 2022,
    subtitle: { en: "Watched by Alex +1" },
    artworkSlots: {
      poster: createPosterSvgDataUri("Severance", "Series · 2022", "fam-severance"),
    },
  },
  {
    id: "album-night-tides",
    kind: "media",
    mediaClass: "audio",
    libraryID: "library-music",
    title: "Night Tides",
    year: 2025,
    durationSeconds: 2640,
    summary: "44 min",
    subtitle: { en: "Listened by Mia" },
    artworkSlots: {
      poster: createSquareArtSvgDataUri("Night Tides", "Album · 2025", "fam-night-tides"),
    },
  },
  {
    id: "movie-past-lives",
    kind: "media",
    mediaClass: "video",
    libraryID: "library-films",
    title: "Past Lives",
    year: 2023,
    durationSeconds: 6360,
    summary: "106 min",
    subtitle: { en: "Loved by Elena +2" },
    artworkSlots: {
      poster: createPosterSvgDataUri("Past Lives", "Film · 2023", "fam-past-lives"),
    },
  },
];

function EnjoyedByFamilyShelfPreview() {
  useEffect(() => {
    resetHouseholdWatchedSummaryCache();
  }, []);
  return (
    <div className="p-6">
      <SectionView section={FAMILY_SHELF_SECTION} items={FAMILY_SHELF_ITEMS} />
    </div>
  );
}

export const EnjoyedByFamilyShelf: Story = {
  render: () => <EnjoyedByFamilyShelfPreview />,
};

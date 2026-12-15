import type { Meta, StoryObj } from "@storybook/react-vite";
import { Play, Shuffle } from "lucide-react";
import { useState } from "react";
import { DetailHeroLayout } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { MediaCredit, NavigationManifest, Section, SourceItem } from "@/lib/graphql/types";
import { LIBRARY_ICON_NAMES } from "@/lib/libraryIcons";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import {
  createAvatarSvgDataUri,
  createBackdropSvgDataUri,
  createPosterSvgDataUri,
  createSquareArtSvgDataUri,
} from "@/storybook/fixtures";
import type { LibraryItemsLetter, LibraryViewMode } from "../lib/libraryBrowse";
import type { SpoilerState } from "../lib/spoilerGuard";
import type { TrackRow } from "../lib/trackList";
import { CastRow } from "./CastRow";
import { Hero } from "./Hero";
import { LibraryDisplayToggle } from "./LibraryDisplayToggle";
import { LibraryLetterRail } from "./LibraryLetterRail";
import { LibraryPivots } from "./LibraryPivots";
import { NotAvailable } from "./NotAvailable";
import { PosterGlyph } from "./PosterGlyph";
import { PosterSizeControl } from "./PosterSizeControl";
import { SectionView } from "./SectionView";
import { SpoilerContainerToggle, SpoilerRevealButton, SpoilerStill } from "./SpoilerGuard";
import { ContainerTracks } from "./TrackList";

const meta: Meta = {
  title: "Viewer/Browse & Discovery",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

const HERO_SECTION: Section = {
  id: "hero-featured",
  kind: "hero",
  title: { en: "Featured" },
  artworkSlot: "backdrop",
  source: { kind: "recent" },
};

const HERO_MOVIE_POSTER = createPosterSvgDataUri(
  "The Meridian Protocol",
  "2026 · PG-13",
  "movie-meridian-protocol",
);
const HERO_MOVIE_BACKDROP = createBackdropSvgDataUri(
  "The Meridian Protocol",
  "Elena Rostova · 2026",
  "movie-meridian-protocol",
);
const HERO_EPISODE_POSTER = createPosterSvgDataUri(
  "Northern Array",
  "Series · 2025",
  "show-northern-array",
);
const HERO_EPISODE_BACKDROP = createBackdropSvgDataUri(
  "Station Four",
  "Northern Array · S02E04",
  "ep-signal-04",
);
const EPISODE_STILL_ART = createBackdropSvgDataUri(
  "Station Four",
  "Season 2 · Episode 4",
  "ep-signal-04-still",
);

const HERO_MOVIE: SourceItem = {
  id: "movie-meridian-protocol",
  kind: "media",
  mediaClass: "video",
  title: "The Meridian Protocol",
  year: 2026,
  durationSeconds: 8340,
  certification: "PG-13",
  audienceScore: 8.7,
  summary:
    "When an orbital relay falls silent above the Arctic Circle, a deep-space cartographer races a solar storm to recover the last analog flight log.",
  byline: ["Elena Rostova"],
  artwork: { poster: HERO_MOVIE_POSTER, dominantColor: "var(--beam-gold-500)" },
  artworkSlots: { backdrop: HERO_MOVIE_BACKDROP, poster: HERO_MOVIE_POSTER },
};

const HERO_EPISODE: SourceItem = {
  id: "ep-signal-04",
  kind: "media",
  mediaClass: "video",
  title: "Station Four",
  subtitle: { en: "Season 2 · Episode 4" },
  year: 2025,
  durationSeconds: 3180,
  certification: "TV-14",
  audienceScore: 9.1,
  summary:
    "Telemetry from the outer buoy reveals an encrypted carrier wave repeating every twelve minutes.",
  container: {
    id: "show-northern-array",
    title: "Northern Array",
    artwork: { poster: HERO_EPISODE_POSTER },
  },
  artwork: { poster: EPISODE_STILL_ART },
  artworkSlots: { backdrop: HERO_EPISODE_BACKDROP, poster: EPISODE_STILL_ART },
};

export const HeroBanner: Story = {
  render: () => (
    <div className="space-y-8">
      <Hero section={HERO_SECTION} item={HERO_MOVIE} />
      <Hero section={HERO_SECTION} item={HERO_EPISODE} />
    </div>
  ),
};

const SHELF_SECTION: Section = {
  id: "shelf-continue",
  kind: "shelf",
  title: { en: "Continue Watching & Listening" },
  artworkSlot: "poster",
  source: { kind: "continue-watching" },
};

const GRID_SECTION: Section = {
  id: "grid-catalog",
  kind: "grid",
  title: { en: "Featured Library Grid" },
  artworkSlot: "poster",
  source: { kind: "all-items" },
};

const CATALOG_ITEMS: SourceItem[] = [
  {
    id: "cat-1",
    kind: "media",
    mediaClass: "video",
    title: "Solstice Drift",
    year: 2026,
    durationSeconds: 7260,
    certification: "PG-13",
    audienceScore: 8.5,
    engagement: { positionSeconds: 2900, durationSeconds: 7260 },
    artwork: { poster: createPosterSvgDataUri("Solstice Drift", "2026 · PG-13", "cat-1") },
  },
  {
    id: "cat-2",
    kind: "entity",
    mediaClass: "video",
    title: "Northern Array",
    year: 2024,
    certification: "TV-14",
    audienceScore: 9.0,
    engagement: { totalCount: 24, remainingCount: 6 },
    artwork: { poster: createPosterSvgDataUri("Northern Array", "Series · TV-14", "cat-2") },
  },
  {
    id: "cat-3",
    kind: "entity",
    mediaClass: "audio",
    title: "Tape Loops for Late Trains",
    year: 2025,
    byline: ["Clara Vance"],
    artwork: {
      poster: createSquareArtSvgDataUri(
        "Tape Loops for Late Trains",
        "Clara Vance · 2025",
        "cat-3",
      ),
      dominantColor: "var(--beam-gold-500)",
    },
  },
  {
    id: "cat-4",
    kind: "media",
    mediaClass: "video",
    title: "Glass Harbour",
    year: 2023,
    durationSeconds: 6180,
    certification: "R",
    engagement: { completed: true },
    artwork: { poster: createPosterSvgDataUri("Glass Harbour", "2023 · R", "cat-4") },
  },
  {
    id: "cat-5",
    kind: "media",
    mediaClass: "audio",
    title: "Nocturne in Three Reels",
    year: 2026,
    durationSeconds: 412,
    byline: ["Milo Takahashi"],
  },
  {
    id: "cat-6",
    kind: "media",
    mediaClass: "video",
    title: "Quiet Telemetry",
    year: 2022,
    durationSeconds: 5400,
    audienceScore: 7.9,
  },
];

export const PosterShelfAndGrid: Story = {
  render: () => (
    <div className="space-y-10">
      <SectionView
        section={SHELF_SECTION}
        items={CATALOG_ITEMS}
        seeAll={{ href: "/node/movies/all", state: null }}
      />
      <SectionView section={GRID_SECTION} items={CATALOG_ITEMS} gridStatus="Showing 6 items" />
    </div>
  ),
};

const CAST_AND_CREW: MediaCredit[] = [
  {
    entityID: "person-1",
    title: "Nadia Morales",
    kind: "person",
    archetype: "person",
    relation: "actor",
    attributes: { character: "Cmdr. Tessa Vance", billing: "1" },
    artworkSlots: { poster: createAvatarSvgDataUri("Nadia Morales", "person-1") },
  },
  {
    entityID: "person-2",
    title: "Julian Kestrel",
    kind: "person",
    archetype: "person",
    relation: "actor",
    attributes: { character: "Dr. Aris Thorne", billing: "2" },
    artworkSlots: { poster: createAvatarSvgDataUri("Julian Kestrel", "person-2") },
  },
  {
    entityID: "person-3",
    title: "Sora Watanabe",
    kind: "person",
    archetype: "person",
    relation: "actor",
    attributes: { character: "Linnea Holm", billing: "3" },
  },
  {
    entityID: "person-4",
    title: "Devon Brooks",
    kind: "person",
    archetype: "person",
    relation: "actor",
    attributes: { character: "Chief Engineer Kael", billing: "4" },
  },
  {
    entityID: "person-5",
    title: "Elena Rostova",
    kind: "person",
    archetype: "person",
    relation: "director",
    attributes: { department: "Directing", job: "Director" },
    artworkSlots: { poster: createAvatarSvgDataUri("Elena Rostova", "person-5") },
  },
  {
    entityID: "person-6",
    title: "Henrik Lindqvist",
    kind: "person",
    archetype: "person",
    relation: "cinematographer",
    attributes: { department: "Camera", job: "Director of Photography" },
  },
];

export const CastAndCrewRow: Story = {
  render: () => (
    <div className="space-y-10">
      <CastRow credits={CAST_AND_CREW} castHeading="Cast" />
      <CastRow
        credits={CAST_AND_CREW}
        castHeading="Cast"
        preview={{ max: 3, to: "/media/movie-1/credits" }}
      />
    </div>
  ),
};

const ALBUM_CONTAINER = {
  id: "album-late-trains",
  title: "Tape Loops for Late Trains",
  artwork: {
    poster: createSquareArtSvgDataUri(
      "Tape Loops for Late Trains",
      "Clara Vance · 24-bit FLAC",
      "album-late-trains",
    ),
  },
};

const TRACK_ITEMS: SourceItem[] = [
  {
    id: "trk-1",
    kind: "media",
    mediaClass: "audio",
    title: "Platform Nine at Dusk",
    durationSeconds: 214,
    index: 1,
    libraryID: "lib-music",
    container: ALBUM_CONTAINER,
  },
  {
    id: "trk-2",
    kind: "media",
    mediaClass: "audio",
    title: "Sodium Lamps & Rain",
    durationSeconds: 268,
    index: 2,
    byline: ["Clara Vance", "Milo Takahashi"],
    libraryID: "lib-music",
    container: ALBUM_CONTAINER,
  },
  {
    id: "trk-3",
    kind: "media",
    mediaClass: "audio",
    title: "Signal Box 14",
    durationSeconds: 305,
    index: 3,
    libraryID: "lib-music",
    container: ALBUM_CONTAINER,
  },
  {
    id: "trk-4",
    kind: "media",
    mediaClass: "audio",
    title: "Last Freight East",
    durationSeconds: 189,
    index: 4,
    byline: ["Clara Vance"],
    libraryID: "lib-music",
    container: ALBUM_CONTAINER,
  },
  {
    id: "trk-5",
    kind: "media",
    mediaClass: "audio",
    title: "Amber Glass (Restricted)",
    durationSeconds: 242,
    index: 5,
    locked: true,
    libraryID: "lib-music",
    container: ALBUM_CONTAINER,
  },
];

const TRACK_ROWS: TrackRow[] = TRACK_ITEMS.map((item, idx) => ({
  item,
  number: idx + 1,
  artist: idx === 1 ? "Milo Takahashi" : undefined,
  durationSeconds: item.durationSeconds,
}));

export const AlbumTrackList: Story = {
  render: () => {
    const [query, setQuery] = useState("");
    const normalized = query.trim().toLowerCase();
    const visibleRows = normalized
      ? TRACK_ROWS.filter(
          (row) =>
            row.item.title.toLowerCase().includes(normalized) ||
            (row.artist?.toLowerCase().includes(normalized) ?? false),
        )
      : TRACK_ROWS;
    return (
      <div className="bf-detail bf-entity-detail max-w-4xl space-y-6">
        <DetailHeroLayout
          as="header"
          data-album-hero="true"
          artwork={
            <div className="bf-entity-poster">
              <img
                className="bf-detail-poster bf-entity-photo bf-entity-photo-square"
                src={createSquareArtSvgDataUri(
                  "Tape Loops for Late Trains",
                  "Clara Vance · 2024",
                  "story-album-hero",
                )}
                alt=""
              />
            </div>
          }
          title="Tape Loops for Late Trains"
          subtitle={<p className="bf-entity-people">Clara Vance</p>}
          meta={
            <ul className="bf-detail-meta bf-album-meta" aria-label="About this item">
              <li className="bf-entity-kind">Album</li>
              <li>2024</li>
              <li>5 tracks</li>
              <li>18 min</li>
            </ul>
          }
          actions={
            <div className="bf-detail-controls">
              <div className="bf-detail-actions">
                <Button size="lg" className="bf-detail-play">
                  <Play aria-hidden="true" />
                  Play
                </Button>
                <Button variant="ghost" size="lg" className="bf-detail-secondary">
                  <Shuffle aria-hidden="true" />
                  Shuffle
                </Button>
              </div>
            </div>
          }
        />
        <ContainerTracks
          tracks={visibleRows}
          currentID="trk-2"
          headerAction={
            <div className="bf-entity-child-search">
              <Input
                type="search"
                aria-label="Search Tape Loops for Late Trains"
                placeholder="Search Tape Loops for Late Trains"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
              />
            </div>
          }
        />
      </div>
    );
  },
};

const MOCK_LETTERS: LibraryItemsLetter[] = [
  { letter: "#", offset: 0, count: 6 },
  { letter: "A", offset: 6, count: 24 },
  { letter: "B", offset: 30, count: 19 },
  { letter: "C", offset: 49, count: 31 },
  { letter: "D", offset: 80, count: 14 },
  { letter: "E", offset: 94, count: 11 },
  { letter: "G", offset: 105, count: 16 },
  { letter: "H", offset: 121, count: 12 },
  { letter: "M", offset: 133, count: 28 },
  { letter: "N", offset: 161, count: 15 },
  { letter: "S", offset: 176, count: 34 },
  { letter: "T", offset: 210, count: 22 },
  { letter: "V", offset: 232, count: 8 },
];

const PIVOT_MANIFEST: NavigationManifest = {
  profileID: "story-viewer",
  revealed: false,
  generatedAt: "2026-12-15T00:00:00Z",
  libraries: [
    { id: "lib-movies", title: "Movies", pluginID: "movies", previewClips: true, icon: "film" },
    { id: "lib-photos", title: "Photos", pluginID: "photos", previewClips: false, icon: "camera" },
    { id: "lib-karaoke", title: "Karaoke", pluginID: "karaoke", previewClips: false, icon: "mic" },
  ],
  navigation: [],
  layouts: [],
  theme: { accentColor: "var(--beam-gold-500)" },
};

const PIVOT_SESSION: SessionState = {
  session: null,
  manifest: PIVOT_MANIFEST,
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

export const LibraryToolbarAndControls: Story = {
  render: () => {
    const [mode, setMode] = useState<LibraryViewMode>("poster");
    const [currentLetter, setCurrentLetter] = useState<string>("M");
    const [lastJump, setLastJump] = useState<string>("offset 133");

    return (
      <SessionContext.Provider value={PIVOT_SESSION}>
        <div className="space-y-8">
          <section className="space-y-4">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
              Library Pivots (Movies, Photos Timeline, Karaoke)
            </h2>
            <div className="space-y-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
              <LibraryPivots nodeID="node-movies" libraryID="lib-movies" />
              <LibraryPivots nodeID="node-photos" libraryID="lib-photos" />
              <LibraryPivots nodeID="node-karaoke" libraryID="lib-karaoke" />
            </div>
          </section>

          <section className="space-y-4">
            <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
              Display Mode Toggle &amp; Poster Size Controls
            </h2>
            <div className="flex flex-wrap items-center gap-4">
              <LibraryDisplayToggle mode={mode} onChange={setMode} />
              <PosterSizeControl />
              <Badge variant="secondary" role="status">
                View: {mode}
              </Badge>
            </div>
          </section>

          <section className="space-y-3">
            <div className="flex items-center gap-3">
              <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
                Library Letter Jump Rail
              </h2>
              <Badge variant="outline" role="status">
                Active: {currentLetter} ({lastJump})
              </Badge>
            </div>
            <div className="relative flex min-h-[460px] items-center justify-between rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-6">
              <p className="m-0 max-w-md text-sm text-[var(--text-secondary)]">
                Select, scrub, or use arrow keys on the A–Z jump rail to seek directly to a title
                bucket.
              </p>
              <LibraryLetterRail
                letters={MOCK_LETTERS}
                current={currentLetter}
                onJump={(offset) => {
                  const found = MOCK_LETTERS.find((entry) => entry.offset === offset);
                  if (found) setCurrentLetter(found.letter);
                  setLastJump(`offset ${offset}`);
                }}
              />
            </div>
          </section>
        </div>
      </SessionContext.Provider>
    );
  },
};

const MEDIA_CLASS_SAMPLES: readonly {
  label: string;
  mediaClass?: string;
  clip?: boolean;
  icon?: string;
}[] = [
  { label: "video (default film)", mediaClass: "video" },
  { label: "audio", mediaClass: "audio" },
  { label: "image", mediaClass: "image" },
  { label: "video (clip)", mediaClass: "video", clip: true },
  ...LIBRARY_ICON_NAMES.map((icon) => ({ label: `icon: ${icon}`, icon })),
];

export const PosterGlyphGallery: Story = {
  render: () => (
    <div className="grid grid-cols-2 gap-4 sm:grid-cols-4 md:grid-cols-6">
      {MEDIA_CLASS_SAMPLES.map((sample) => (
        <div
          key={sample.label}
          className="flex flex-col items-center gap-2 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3"
        >
          <div className="bf-poster relative flex aspect-[2/3] w-24 items-center justify-center rounded-[var(--radius-card)] bg-[var(--bg-raised)]">
            <PosterGlyph mediaClass={sample.mediaClass} clip={sample.clip} icon={sample.icon} />
          </div>
          <span className="text-center text-dense text-[var(--text-secondary)]">
            {sample.label}
          </span>
        </div>
      ))}
    </div>
  ),
};

export const NotAvailableAndSpoilerGuard: Story = {
  render: () => {
    const [itemState, setItemState] = useState<SpoilerState>("hidden");
    const [containerRevealed, setContainerRevealed] = useState(false);

    return (
      <div className="space-y-8">
        <section className="space-y-3">
          <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
            NotAvailable (Leak-safe Restricted / Missing State)
          </h2>
          <div className="rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
            <NotAvailable />
          </div>
        </section>

        <section className="space-y-4">
          <h2 className="m-0 text-sm font-medium text-[var(--text-muted)]">
            SpoilerGuard Still, Item Reveal &amp; Container Toggle
          </h2>
          <div className="flex flex-wrap items-center gap-6 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
            <div className="relative aspect-video w-56 overflow-hidden rounded-[var(--radius-card)] bg-[var(--bg-raised)]">
              <SpoilerStill itemID="ep-signal-04" art={EPISODE_STILL_ART} />
            </div>

            <div className="flex flex-col gap-3">
              <div className="flex items-center gap-3">
                <SpoilerRevealButton itemID="ep-signal-04" title="Station Four" state={itemState} />
                <button
                  type="button"
                  className="bf-chip"
                  onClick={() =>
                    setItemState((prev) => (prev === "hidden" ? "revealed" : "hidden"))
                  }
                >
                  Toggle preview state ({itemState})
                </button>
              </div>

              <div className="flex items-center gap-3">
                <SpoilerContainerToggle
                  containerID="show-northern-array"
                  revealed={containerRevealed}
                />
                <button
                  type="button"
                  className="bf-chip"
                  onClick={() => setContainerRevealed((prev) => !prev)}
                >
                  Toggle container ({containerRevealed ? "revealed" : "guarded"})
                </button>
              </div>
            </div>
          </div>
        </section>
      </div>
    );
  },
};

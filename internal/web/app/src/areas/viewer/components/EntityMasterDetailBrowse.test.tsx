import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useParams } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchSourceItems } from "@/lib/graphql";
import type { EntityInfo, GenericMediaInfo, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache, writeViewerCache } from "@/lib/viewerCache";
import {
  fetchMedia,
  fetchMediaDetailFields,
  fetchMediaTracks,
  type MediaTrackVersion,
  mediaDetailCacheKey,
} from "../lib/mediaDetail";
import { readPlayerNavState } from "../lib/watchQueue";
import { EntityMasterDetailBrowse } from "./EntityMasterDetailBrowse";

const identity = JSON.stringify(["viewer", "p1", "adult", false]);

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchEntity: vi.fn(),
  fetchSourceItems: vi.fn(),
  fetchItemState: vi.fn(async () => ({
    id: "m1",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 0,
  })),
  fetchMutes: vi.fn(async () => []),
  setWatched: vi.fn(),
  setWatchlisted: vi.fn(),
  setRating: vi.fn(),
  setMute: vi.fn(),
  clearMute: vi.fn(),
  fetchMediaFavorite: vi.fn(async () => false),
  setMediaFavorite: vi.fn(),
}));

vi.mock("../lib/mediaDetail", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/mediaDetail")>()),
  fetchMedia: vi.fn(),
  fetchMediaDetailFields: vi.fn(),
  fetchMediaTracks: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => identity,
}));

vi.mock("../player/preload", () => ({ preloadPlayer: vi.fn() }));

const genreEntity: EntityInfo = {
  id: "genre-doc",
  kind: "genre",
  archetype: "category",
  title: "Documentary",
  fields: [],
};

const sampleItems: SourceItem[] = [
  {
    id: "m1",
    kind: "media",
    title: "Alpine Horizon",
    year: 2021,
    summary: "High altitude expeditions across glacial ridges.",
    durationSeconds: 5400,
    certification: "PG",
    audienceScore: 8.4,
    artworkSlots: { poster: "/art/m1-poster", backdrop: "/art/m1-backdrop" },
    engagement: { completed: true },
  },
  {
    id: "m2",
    kind: "media",
    title: "Blue Reef",
    year: 2024,
    summary: "Deep ocean coral restoration.",
    durationSeconds: 3600,
    certification: "G",
    audienceScore: 9.1,
    artworkSlots: { poster: "/art/m2-poster" },
    engagement: { positionSeconds: 900, durationSeconds: 3600 },
  },
  {
    id: "m3",
    kind: "media",
    title: "City Transit",
    year: 1998,
    subtitle: "Subway histories",
    durationSeconds: 4200,
    audienceScore: 7.2,
  },
  {
    id: "m4",
    kind: "media",
    title: "Desert Rain",
    year: 2015,
    summary: "Seasonal monsoons in arid canyons.",
    durationSeconds: 4800,
    audienceScore: 8.8,
    artworkSlots: { poster: "/art/m4-poster" },
  },
  {
    id: "m5",
    kind: "media",
    title: "Emerald Forest",
    year: 2010,
    summary: "Temperate rainforest canopies.",
    durationSeconds: 4500,
    audienceScore: 7.9,
    artworkSlots: { poster: "/art/m5-poster" },
  },
  {
    id: "m6",
    kind: "media",
    title: "Fjord Lights",
    year: 2005,
    summary: "Winter aurora over northern fjords.",
    durationSeconds: 3900,
    audienceScore: 7.5,
    artworkSlots: { poster: "/art/m6-poster" },
  },
];

const sampleMediaDetails: Record<string, GenericMediaInfo> = {
  m1: {
    id: "m1",
    title: "Alpine Horizon",
    summary: "Full synopsis for Alpine Horizon with detailed mountaineering notes.",
    year: 2021,
    durationSeconds: 5400,
    mediaClass: "video",
    favorited: false,
    credits: [
      {
        entityID: "g-doc",
        title: "Documentary",
        kind: "genre",
        archetype: "category",
        relation: "genre",
      },
      {
        entityID: "p-dir",
        title: "Elena Vance",
        kind: "person",
        archetype: "person",
        relation: "crew",
        attributes: { job: "Director" },
      },
      {
        entityID: "p-cast",
        title: "Marcus Reed",
        kind: "person",
        archetype: "person",
        relation: "cast",
        attributes: { character: "Narrator" },
      },
    ],
  },
  m2: {
    id: "m2",
    title: "Blue Reef",
    summary: "Full synopsis for Blue Reef exploring marine conservation.",
    year: 2024,
    durationSeconds: 3600,
    mediaClass: "video",
    favorited: true,
    credits: [
      {
        entityID: "p-dir2",
        title: "Sora Takahashi",
        kind: "person",
        archetype: "person",
        relation: "crew",
        attributes: { job: "Director" },
      },
    ],
  },
};

const sampleTracks: Record<string, MediaTrackVersion[]> = {
  m2: [
    {
      id: "v1",
      label: "1080p",
      resolution: "1080p",
      audioTracks: [
        {
          streamIndex: 0,
          codec: "eac3",
          language: "eng",
          channels: 6,
          default: true,
          commentary: false,
          visualImpaired: false,
        },
      ],
      captionTracks: [],
    },
  ],
};

function WatchProbe() {
  const { "*": mediaId } = useParams();
  const location = useLocation();
  const nav = readPlayerNavState(location.state, identity);
  return (
    <output data-testid="watch-probe">
      {mediaId}|{(nav.queue ?? []).map((q) => q.id).join(",")}
    </output>
  );
}

function MediaProbe() {
  const { mediaId } = useParams();
  return <output data-testid="media-probe">{mediaId}</output>;
}

function renderBrowser(entity: EntityInfo = genreEntity, items: SourceItem[] = sampleItems) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[`/entity/${entity.id}`]}>
        <Routes>
          <Route
            path="/entity/:entityId"
            element={
              <EntityMasterDetailBrowse
                entity={entity}
                items={items}
                label={`In ${entity.title}`}
              />
            }
          />
          <Route path="/watch/*" element={<WatchProbe />} />
          <Route path="/media/:mediaId" element={<MediaProbe />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchSourceItems).mockReset().mockResolvedValue([]);
  vi.mocked(fetchMedia)
    .mockReset()
    .mockImplementation(async (id) => sampleMediaDetails[id] ?? null);
  vi.mocked(fetchMediaDetailFields).mockReset().mockResolvedValue([]);
  vi.mocked(fetchMediaTracks)
    .mockReset()
    .mockImplementation(async (id) => sampleTracks[id] ?? []);
});

afterEach(() => {
  cleanup();
  clearViewerCache();
  vi.restoreAllMocks();
});

describe("EntityMasterDetailBrowse", () => {
  it("renders 2:3 poster cards with PosterGlyph fallback and updates the sticky inspector on click without navigating", async () => {
    const user = userEvent.setup();
    const { container } = renderBrowser();

    const grid = screen.getByRole("list", { name: "In Documentary" });
    expect(container.querySelector(".bf-children")).toBeNull();
    const cards = within(grid).getAllByRole("listitem");
    expect(cards).toHaveLength(6);

    // Poster image for m1 and PosterGlyph fallback for m3 (no poster slot).
    const firstCardImg = cards[0].querySelector(".bf-poster img");
    expect(firstCardImg).toHaveAttribute("src", "/art/m1-poster?bucket=w320");
    expect(cards[2].querySelector(".bf-poster-glyph")).toBeInTheDocument();

    // First item is auto-selected in both grid and inspector.
    const firstLink = within(cards[0]).getByRole("link");
    expect(firstLink).toHaveAttribute("aria-current", "true");
    expect(cards[0]).toHaveAttribute("data-selected", "true");

    const inspector = screen.getByRole("complementary", { name: "Item details" });
    expect(within(inspector).getByRole("heading", { name: "Alpine Horizon" })).toBeInTheDocument();
    expect(
      await within(inspector).findByText(
        "Full synopsis for Alpine Horizon with detailed mountaineering notes.",
      ),
    ).toBeInTheDocument();
    expect(within(inspector).getByRole("link", { name: "Elena Vance" })).toHaveAttribute(
      "href",
      "/entity/p-dir",
    );
    expect(within(inspector).getByRole("link", { name: "Marcus Reed" })).toHaveAttribute(
      "href",
      "/entity/p-cast",
    );

    // Clicking the second card selects it in the inspector without navigating away.
    const secondLink = within(cards[1]).getByRole("link");
    await user.click(secondLink);

    expect(secondLink).toHaveAttribute("aria-current", "true");
    expect(firstLink).not.toHaveAttribute("aria-current");
    expect(screen.queryByTestId("media-probe")).not.toBeInTheDocument();
    expect(within(inspector).getByRole("heading", { name: "Blue Reef" })).toBeInTheDocument();
    expect(
      await within(inspector).findByText(
        "Full synopsis for Blue Reef exploring marine conservation.",
      ),
    ).toBeInTheDocument();
    expect(within(inspector).getByText("1080p")).toBeInTheDocument();
    expect(within(inspector).getByText("Dolby Digital Plus 5.1")).toBeInTheDocument();
    expect(within(inspector).getByRole("link", { name: "Open full page" })).toHaveAttribute(
      "href",
      "/media/m2",
    );
  });

  it("reads cached GenericMediaInfo immediately with zero flash", () => {
    writeViewerCache(identity, mediaDetailCacheKey("m1"), {
      media: {
        ...sampleMediaDetails.m1,
        summary: "Cached synopsis rendered synchronously.",
      },
      fields: [],
    });

    renderBrowser();
    const inspector = screen.getByRole("complementary", { name: "Item details" });
    expect(
      within(inspector).getByText("Cached synopsis rendered synchronously."),
    ).toBeInTheDocument();
  });

  it("filters instantly by search query across title, year, and subtitle/overview, and clears cleanly", async () => {
    const user = userEvent.setup();
    renderBrowser();

    expect(screen.getByText("6 of 6")).toBeInTheDocument();
    const search = screen.getByRole("searchbox", { name: "Filter items" });

    // Match by subtitle
    await user.type(search, "subway");
    expect(screen.getByText("1 of 6")).toBeInTheDocument();
    const grid = screen.getByRole("list", { name: "In Documentary" });
    expect(within(grid).getAllByRole("listitem")).toHaveLength(1);
    expect(within(grid).getByRole("link", { name: /City Transit/ })).toHaveAttribute(
      "aria-current",
      "true",
    );
    // Inspector auto-selects the first matching item when previous selection is filtered out.
    const inspector = screen.getByRole("complementary", { name: "Item details" });
    expect(within(inspector).getByRole("heading", { name: "City Transit" })).toBeInTheDocument();

    // Clear button restores all items
    await user.click(screen.getByRole("button", { name: "Clear search" }));
    expect(screen.getByText("6 of 6")).toBeInTheDocument();
    expect(within(grid).getAllByRole("listitem")).toHaveLength(6);

    // Match by year
    await user.type(search, "2024");
    expect(screen.getByText("1 of 6")).toBeInTheDocument();
    expect(within(grid).getByRole("link", { name: /Blue Reef/ })).toBeInTheDocument();
  });

  it("filters by All, Unwatched, Watched, and Watchlist pills with live count", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchSourceItems).mockResolvedValue([sampleItems[1], sampleItems[3]]);
    renderBrowser();

    const grid = screen.getByRole("list", { name: "In Documentary" });

    // Watched -> only m1
    await user.click(screen.getByRole("button", { name: "Watched" }));
    expect(screen.getByText("1 of 6")).toBeInTheDocument();
    expect(
      within(grid)
        .getAllByRole("link")
        .map((l) => l.getAttribute("href")),
    ).toEqual(["/media/m1"]);

    // Unwatched -> m2, m3, m4, m5, m6
    await user.click(screen.getByRole("button", { name: "Unwatched" }));
    expect(screen.getByText("5 of 6")).toBeInTheDocument();
    expect(
      within(grid)
        .getAllByRole("link")
        .map((l) => l.getAttribute("href")),
    ).toEqual(["/media/m2", "/media/m3", "/media/m4", "/media/m5", "/media/m6"]);

    // Watchlist -> lazily fetches watchlist source and filters to m2, m4
    await user.click(screen.getByRole("button", { name: "Watchlist" }));
    await screen.findByText("2 of 6");
    expect(fetchSourceItems).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "watchlist" }),
      expect.any(AbortSignal),
    );
    const watchlistGrid = screen.getByRole("list", { name: "In Documentary" });
    expect(
      within(watchlistGrid)
        .getAllByRole("link")
        .map((l) => l.getAttribute("href")),
    ).toEqual(["/media/m2", "/media/m4"]);

    // All -> back to all 6
    await user.click(screen.getByRole("button", { name: "All" }));
    expect(screen.getByText("6 of 6")).toBeInTheDocument();
  });

  it("switches sort order between Default, Title (A–Z), Newest, Oldest, and Highest rated", async () => {
    const user = userEvent.setup();
    renderBrowser();

    const grid = screen.getByRole("list", { name: "In Documentary" });
    const titles = () =>
      within(grid)
        .getAllByRole("listitem")
        .map((li) => li.querySelector(".bf-card-title")?.textContent);

    expect(titles()).toEqual([
      "Alpine Horizon",
      "Blue Reef",
      "City Transit",
      "Desert Rain",
      "Emerald Forest",
      "Fjord Lights",
    ]);

    const sortSelect = screen.getByLabelText("Sort items");

    await user.selectOptions(sortSelect, "newest");
    expect(titles()).toEqual([
      "Blue Reef",
      "Alpine Horizon",
      "Desert Rain",
      "Emerald Forest",
      "Fjord Lights",
      "City Transit",
    ]);

    await user.selectOptions(sortSelect, "oldest");
    expect(titles()).toEqual([
      "City Transit",
      "Fjord Lights",
      "Emerald Forest",
      "Desert Rain",
      "Alpine Horizon",
      "Blue Reef",
    ]);

    await user.selectOptions(sortSelect, "rating");
    expect(titles()).toEqual([
      "Blue Reef",
      "Desert Rain",
      "Alpine Horizon",
      "Emerald Forest",
      "Fjord Lights",
      "City Transit",
    ]);

    await user.selectOptions(sortSelect, "title");
    expect(titles()).toEqual([
      "Alpine Horizon",
      "Blue Reef",
      "City Transit",
      "Desert Rain",
      "Emerald Forest",
      "Fjord Lights",
    ]);
  });

  it("toggles split view, supports arrow/Enter keyboard navigation, and plays with filtered queue", async () => {
    const user = userEvent.setup();
    renderBrowser();

    // Toggle split view off hides inspector, back on restores it
    const toggle = screen.getByRole("button", { name: "Split view" });
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByRole("complementary", { name: "Item details" })).not.toBeInTheDocument();
    await user.click(toggle);
    expect(screen.getByRole("complementary", { name: "Item details" })).toBeInTheDocument();

    // Arrow key navigation moves focus & selection, Enter starts playback with filtered queue
    const grid = screen.getByRole("list", { name: "In Documentary" });
    const firstLink = within(grid).getByRole("link", { name: /Alpine Horizon/ });
    firstLink.focus();
    fireEvent.keyDown(firstLink, { key: "ArrowRight" });
    const secondLink = within(grid).getByRole("link", { name: /Blue Reef/ });
    expect(secondLink).toHaveFocus();
    expect(secondLink).toHaveAttribute("aria-current", "true");

    // Search to filter queue to just m2 and m4, then play from inspector Resume button
    await user.type(screen.getByRole("searchbox", { name: "Filter items" }), "Reef");
    const inspector = screen.getByRole("complementary", { name: "Item details" });
    await user.click(within(inspector).getByRole("button", { name: "Resume" }));
    expect(screen.getByTestId("watch-probe")).toHaveTextContent("m2|m2");
  });

  it("plays filtered list as queue when activating Play from an unfiltered list", async () => {
    const user = userEvent.setup();
    renderBrowser();

    const inspector = screen.getByRole("complementary", { name: "Item details" });
    await user.click(within(inspector).getByRole("button", { name: "Play" }));
    expect(screen.getByTestId("watch-probe")).toHaveTextContent("m1|m1,m2,m3,m4,m5,m6");
  });

  it("renders a clean poster grid without search/filter toolbar or split pane when fewer than 6 items exist", async () => {
    const user = userEvent.setup();
    renderBrowser(genreEntity, sampleItems.slice(0, 3));

    expect(screen.queryByRole("searchbox", { name: "Filter items" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Filter by watch state" })).toBeNull();
    expect(screen.queryByLabelText("Sort items")).toBeNull();
    expect(screen.queryByRole("button", { name: "Split view" })).toBeNull();
    expect(screen.queryByRole("complementary", { name: "Item details" })).toBeNull();

    const grid = screen.getByRole("list", { name: "In Documentary" });
    const cards = within(grid).getAllByRole("listitem");
    expect(cards).toHaveLength(3);
    expect(cards[0]).not.toHaveAttribute("data-selected");

    const firstLink = within(cards[0]).getByRole("link");
    expect(firstLink).not.toHaveAttribute("aria-current");
    await user.click(firstLink);
    expect(screen.getByTestId("media-probe")).toHaveTextContent("m1");
  });
});

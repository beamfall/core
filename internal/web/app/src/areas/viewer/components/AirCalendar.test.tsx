import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchSourceItems } from "@/lib/graphql";
import type { LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  AirCalendar,
  clearCalendarCache,
  defaultCalendarLibraryID,
  parseCalendarEntry,
  selectableCalendarLibraries,
} from "./AirCalendar";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchSourceItems: vi.fn(),
}));

const sessionState = vi.hoisted(() => ({
  manifest: {
    libraries: [
      { id: "library-tv", title: "TV" },
      { id: "library-films", title: "Films" },
    ],
  } as { libraries: { id: string; title: string }[] } | null,
}));

vi.mock("@/lib/session", () => ({
  useSession: () => ({
    manifest: sessionState.manifest,
  }),
}));

const TODAY = new Date(Date.UTC(2026, 11, 15));

const LIBRARIES: LibrarySummary[] = [
  { id: "library-tv", title: "TV", pluginID: "tv", previewClips: false },
  { id: "library-films", title: "Films", pluginID: "films", previewClips: false },
];

const ITEMS: SourceItem[] = [
  {
    id: "ep-strike-704",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S07E04 · Episode 4",
    summary: "59 min",
    subtitle: { en: "2026-12-14|aired" },
    engagement: { completed: true },
    container: { id: "show-strike", title: "Strike" },
  },
  {
    id: "ep-strike-705",
    kind: "media",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "S07E05 · Episode 5",
    summary: "60 min",
    subtitle: { en: "2026-12-15|aired" },
    engagement: { completed: false },
    container: { id: "show-strike", title: "Strike" },
  },
  {
    id: "film-wildwood",
    kind: "media",
    libraryID: "library-films",
    mediaClass: "video",
    title: "Wildwood",
    summary: "114 min",
    subtitle: { en: "2026-12-18|upcoming" },
  },
  {
    id: "show-strike-expected",
    kind: "entity",
    libraryID: "library-tv",
    mediaClass: "video",
    title: "Strike",
    subtitle: { en: "2026-12-22|expected" },
  },
];

beforeEach(() => {
  clearCalendarCache();
  sessionState.manifest = {
    libraries: [
      { id: "library-tv", title: "TV" },
      { id: "library-films", title: "Films" },
    ],
  };
});

afterEach(() => {
  cleanup();
  clearCalendarCache();
  vi.useRealTimers();
  vi.clearAllMocks();
});

describe("parseCalendarEntry", () => {
  it("parses pipe-tagged and plain date subtitles", () => {
    const today = parseCalendarEntry(ITEMS[1], "en", "2026-12-15");
    expect(today).toMatchObject({
      dateKey: "2026-12-15",
      status: "today",
      watched: false,
      showTitle: "Strike",
      episodeTitle: "S07E05 · Episode 5",
      playable: true,
    });

    const expected = parseCalendarEntry(ITEMS[3], "en", "2026-12-15");
    expect(expected).toMatchObject({
      dateKey: "2026-12-22",
      status: "expected",
      playable: false,
      openHref: "/entity/show-strike-expected",
    });

    const plain = parseCalendarEntry(
      { id: "p", kind: "media", title: "Plain Film", subtitle: { en: "Dec 12, 2026" } },
      "en",
      "2026-12-15",
    );
    expect(plain).toMatchObject({ dateKey: "2026-12-12", status: "aired" });
  });
});

describe("AirCalendar", () => {
  it("defaults to Agenda view when initialView is omitted", () => {
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar items={ITEMS} libraries={LIBRARIES} defaultLibraryID="" today={TODAY} />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(screen.getByRole("tab", { name: "Agenda" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Month" })).toHaveAttribute("aria-selected", "false");
    expect(screen.queryByRole("grid")).toBeNull();
    expect(screen.getByText("S07E05 · Episode 5")).toBeInTheDocument();
  });

  it("renders Month, Week, and Agenda views, filters by status/library/search, and inspects days", () => {
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar
            items={ITEMS}
            libraries={LIBRARIES}
            defaultLibraryID=""
            initialView="month"
            today={TODAY}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(screen.getByRole("heading", { name: "December 2026" })).toBeInTheDocument();
    const inspector = screen.getByRole("complementary");
    expect(within(inspector).getByText("Strike")).toBeInTheDocument();
    expect(within(inspector).getByRole("link", { name: "Play" })).toHaveAttribute(
      "href",
      "/watch/ep-strike-705",
    );

    // Click Dec 18 to inspect Wildwood
    fireEvent.click(screen.getByRole("button", { name: /December 18, 2026/i }));
    expect(within(inspector).getByText("Wildwood")).toBeInTheDocument();

    // Switch to Coming Soon filter and Agenda view
    fireEvent.click(screen.getByRole("button", { name: "Coming Soon" }));
    fireEvent.click(screen.getByRole("tab", { name: "Agenda" }));
    expect(screen.getByText("Wildwood")).toBeInTheDocument();
    expect(screen.queryByText("S07E04 · Episode 4")).toBeNull();

    // Filter by library TV
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "library-tv" } });
    expect(screen.queryByText("Wildwood")).toBeNull();
    expect(screen.getAllByText("Strike")).toHaveLength(2);

    // Switch to Week view and search
    fireEvent.click(screen.getByRole("tab", { name: "Week" }));
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "Nonexistent" } });
    expect(screen.queryByText("Strike")).toBeNull();
  });

  it("fetches calendar items live and retries on error", async () => {
    vi.mocked(fetchSourceItems)
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(ITEMS);

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar
            libraries={LIBRARIES}
            defaultLibraryID="library-tv"
            initialView="month"
            today={TODAY}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load the calendar.");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() => expect(screen.getByText("S07E05 · Episode 5")).toBeInTheDocument());
    expect(fetchSourceItems).toHaveBeenCalledWith(
      expect.objectContaining({
        kind: "calendar",
        libraryID: "library-tv",
        limit: 500,
      }),
      expect.anything(),
    );
  });

  it("reuses covering cached month window when switching to week view and keeps grid mounted while loading", async () => {
    let resolveNext!: (items: SourceItem[]) => void;
    const pendingNext = new Promise<SourceItem[]>((resolve) => {
      resolveNext = resolve;
    });

    vi.mocked(fetchSourceItems).mockResolvedValueOnce(ITEMS).mockReturnValueOnce(pendingNext);

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar
            libraries={LIBRARIES}
            defaultLibraryID="library-tv"
            initialView="month"
            today={TODAY}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    await waitFor(() => expect(screen.getByText("S07E05 · Episode 5")).toBeInTheDocument());
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);

    // Switching to Week view inside December 2026 is covered by the Month cache — zero fetches.
    fireEvent.click(screen.getByRole("tab", { name: "Week" }));
    expect(screen.getAllByText("S07E05 · Episode 5").length).toBeGreaterThan(0);
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);

    // Switching back to Month and navigating to January 2027 (uncached) keeps the grid mounted.
    fireEvent.click(screen.getByRole("tab", { name: "Month" }));
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("heading", { name: "January 2027" })).toBeInTheDocument();
    expect(screen.getByRole("grid")).toBeInTheDocument();
    expect(fetchSourceItems).toHaveBeenCalledTimes(2);

    await act(async () => {
      resolveNext([]);
      await Promise.resolve();
    });
    expect(screen.getByRole("grid")).toBeInTheDocument();
  });

  it("prefetches adjacent months and avoids fetching before manifest loads", async () => {
    vi.useFakeTimers();
    sessionState.manifest = null;
    vi.mocked(fetchSourceItems).mockResolvedValue(ITEMS);

    const { rerender } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar initialView="month" today={TODAY} />
        </MemoryRouter>
      </I18nProvider>,
    );

    // Manifest is null — must not fire an All-Libraries fetch yet.
    expect(fetchSourceItems).not.toHaveBeenCalled();

    // Manifest arrives — initializes libraryID to "library-tv" and fires 1 fetch.
    sessionState.manifest = {
      libraries: [
        { id: "library-tv", title: "TV" },
        { id: "library-films", title: "Films" },
      ],
    };
    rerender(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar initialView="month" today={TODAY} />
        </MemoryRouter>
      </I18nProvider>,
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);
    expect(fetchSourceItems).toHaveBeenLastCalledWith(
      expect.objectContaining({ libraryID: "library-tv", value: "2026-11-29..2027-01-02" }),
      expect.anything(),
    );

    // Advance past 150ms prefetch delay -> prefetches November and January.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(160);
    });
    expect(fetchSourceItems).toHaveBeenCalledTimes(3);

    // Navigating to Next month (January 2027) hits cache synchronously with 0 new fetches.
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("heading", { name: "January 2027" })).toBeInTheDocument();
    expect(fetchSourceItems).toHaveBeenCalledTimes(3);
  });

  it("renders Horizontal view anchored on Yesterday and reuses Agenda cache without re-fetching", async () => {
    vi.mocked(fetchSourceItems).mockResolvedValueOnce(ITEMS);

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar libraries={LIBRARIES} defaultLibraryID="library-tv" today={TODAY} />
        </MemoryRouter>
      </I18nProvider>,
    );

    await waitFor(() => expect(screen.getByText("S07E05 · Episode 5")).toBeInTheDocument());
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);

    // Switch Agenda -> Horizontal: reuses the [cursor - 21d .. cursor + 35d] cache with 0 extra fetches.
    fireEvent.click(screen.getByRole("tab", { name: "Horizontal" }));
    expect(screen.getByRole("tab", { name: "Horizontal" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);

    const region = screen.getByRole("region", { name: "Horizontal" });
    const yesterdayCol = region.querySelector<HTMLElement>('[data-anchor="yesterday"]');
    expect(yesterdayCol).not.toBeNull();
    expect(yesterdayCol).toHaveAttribute("data-date", "2026-12-14");
    expect(within(yesterdayCol as HTMLElement).getByText("Yesterday")).toBeInTheDocument();
    expect(within(yesterdayCol as HTMLElement).getByText("S07E04 · Episode 4")).toBeInTheDocument();

    // Past day (Nov 24), Today (Dec 15), and future coming-soon day (Dec 22) all appear in the strip.
    const pastCol = region.querySelector<HTMLElement>('[data-date="2026-11-24"]');
    const todayCol = region.querySelector<HTMLElement>('[data-date="2026-12-15"]');
    const futureCol = region.querySelector<HTMLElement>('[data-date="2026-12-22"]');
    expect(pastCol).not.toBeNull();
    expect(todayCol).not.toBeNull();
    expect(futureCol).not.toBeNull();
    expect(within(todayCol as HTMLElement).getAllByText("Today").length).toBeGreaterThanOrEqual(1);
    expect(within(todayCol as HTMLElement).getByText("S07E05 · Episode 5")).toBeInTheDocument();

    // Scroll controls exist and clicking a future day updates the Day Detail Inspector.
    expect(screen.getByRole("button", { name: "Scroll earlier" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Scroll later" })).toBeInTheDocument();
    fireEvent.click(within(futureCol as HTMLElement).getAllByRole("button")[0]);
    const inspector = screen.getByRole("complementary");
    expect(
      within(inspector).getByRole("heading", { name: /December 22, 2026/ }),
    ).toBeInTheDocument();
    expect(within(inspector).getByText("Strike")).toBeInTheDocument();

    // Switch Horizontal -> Agenda: still 0 extra fetches.
    fireEvent.click(screen.getByRole("tab", { name: "Agenda" }));
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);
  });

  it("adapts Horizontal column density (featured vs compact) and renders clickable rows with inline Play only for playable media", () => {
    const denseItems: SourceItem[] = [
      // 1 item on Yesterday (2026-12-14) -> featured, playable
      ITEMS[0],
      // 3 items on Today (2026-12-15) -> compact, playable
      ITEMS[1],
      {
        id: "ep-sev-201",
        kind: "media",
        libraryID: "library-tv",
        mediaClass: "video",
        title: "S02E01 · Hello, Ms. Cobel",
        subtitle: { en: "2026-12-15|aired" },
        container: { id: "show-sev", title: "Severance" },
      },
      {
        id: "ep-pitt-101",
        kind: "media",
        libraryID: "library-tv",
        mediaClass: "video",
        title: "S01E01 · 7:00 A.M.",
        subtitle: { en: "2026-12-15|aired" },
        container: {
          id: "show-pitt",
          title: "The Pitt: A Very Long Show Title That Wraps Two Lines Cleanly",
        },
      },
      // 1 item on Tomorrow (2026-12-16) -> featured, upcoming (not playable)
      {
        id: "ep-tomorrow-1",
        kind: "media",
        libraryID: "library-tv",
        mediaClass: "video",
        title: "S01E02 · Next Day",
        subtitle: { en: "2026-12-16|upcoming" },
        container: { id: "show-tomorrow", title: "Tomorrow Show" },
      },
      // 1 expected entity on Dec 22 -> featured, not playable
      ITEMS[3],
    ];

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar
            items={denseItems}
            libraries={LIBRARIES}
            defaultLibraryID="library-tv"
            initialView="horizontal"
            today={TODAY}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    const region = screen.getByRole("region", { name: "Horizontal" });
    const yesterdayCol = region.querySelector<HTMLElement>('[data-date="2026-12-14"]');
    const todayCol = region.querySelector<HTMLElement>('[data-date="2026-12-15"]');
    const tomorrowCol = region.querySelector<HTMLElement>('[data-date="2026-12-16"]');
    const emptyCol = region.querySelector<HTMLElement>('[data-date="2026-12-17"]');
    const futureCol = region.querySelector<HTMLElement>('[data-date="2026-12-22"]');

    expect(yesterdayCol).toHaveAttribute("data-density", "featured");
    expect(todayCol).toHaveAttribute("data-density", "compact");
    expect(tomorrowCol).toHaveAttribute("data-density", "featured");
    expect(emptyCol).not.toHaveAttribute("data-density");

    // Inline relative labels in column headers
    expect(within(tomorrowCol as HTMLElement).getByText("Tomorrow")).toBeInTheDocument();

    // No bulky "Open show" / "Open details" buttons in the horizontal strip
    expect(within(region).queryByText("Open show")).toBeNull();
    expect(within(region).queryByText("Open details")).toBeNull();

    // Row navigates to openHref, and inline Play link exists only for playable aired/today media
    const yesterdayLinks = within(yesterdayCol as HTMLElement).getAllByRole("link");
    expect(yesterdayLinks).toHaveLength(2);
    expect(yesterdayLinks[0]).toHaveAttribute("href", "/entity/show-strike");
    expect(yesterdayLinks[1]).toHaveAttribute("href", "/watch/ep-strike-704");

    const tomorrowLinks = within(tomorrowCol as HTMLElement).getAllByRole("link");
    expect(tomorrowLinks).toHaveLength(1);
    expect(tomorrowLinks[0]).toHaveAttribute("href", "/entity/show-tomorrow");

    const futureLinks = within(futureCol as HTMLElement).getAllByRole("link");
    expect(futureLinks).toHaveLength(1);
    expect(futureLinks[0]).toHaveAttribute("href", "/entity/show-strike-expected");

    // Clicking a row selects that day in the inspector
    fireEvent.click(tomorrowLinks[0]);
    const inspector = screen.getByRole("complementary");
    expect(
      within(inspector).getByRole("heading", { name: /December 16, 2026/ }),
    ).toBeInTheDocument();
  });
});

describe("AirCalendar plugin-declared metadata", () => {
  const pluginLibs: LibrarySummary[] = [
    {
      id: "library-films",
      title: "Films",
      pluginID: "filmtv",
      previewClips: false,
      calendar: {
        enabled: true,
        defaultSelected: true,
        groupByContainer: true,
        artworkSlot: "poster",
        cardStyle: "episode",
        expectedLabel: "Expected",
      },
    },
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
        expectedLabel: "Projected",
      },
    },
    {
      id: "library-music",
      title: "Music",
      pluginID: "music",
      previewClips: false,
      calendar: {
        enabled: true,
        groupByContainer: true,
        artworkSlot: "square",
        cardStyle: "release",
      },
    },
    {
      id: "library-photos",
      title: "Photos",
      pluginID: "photos",
      previewClips: false,
      calendar: { enabled: false },
    },
    {
      id: "library-archive",
      title: "Archive",
      pluginID: "archive",
      previewClips: false,
    },
  ];

  it("filters selectable libraries and picks defaultSelected preferring TV", () => {
    const selectable = selectableCalendarLibraries(pluginLibs);
    expect(selectable.map((l) => l.id)).toEqual(["library-films", "library-tv", "library-music"]);
    expect(defaultCalendarLibraryID(pluginLibs, "en")).toBe("library-tv");

    // Single non-TV defaultSelected picks that library.
    const singlePreferred: LibrarySummary[] = [
      {
        id: "library-shows",
        title: "Series",
        pluginID: "filmtv",
        previewClips: false,
        calendar: { enabled: true, defaultSelected: true },
      },
      pluginLibs[2],
    ];
    expect(defaultCalendarLibraryID(singlePreferred, "en")).toBe("library-shows");

    // No defaultSelected falls back to All Libraries ("").
    expect(defaultCalendarLibraryID([pluginLibs[2]], "en")).toBe("");
  });

  it("renders square artworkSlot, release cardStyle, and custom expectedLabel", () => {
    const items: SourceItem[] = [
      {
        id: "track-1",
        kind: "media",
        libraryID: "library-music",
        mediaClass: "video",
        title: "Track 1",
        subtitle: { en: "2026-12-15|aired" },
        container: { id: "album-1", title: "New Album" },
      },
      {
        id: "show-projected",
        kind: "entity",
        libraryID: "library-tv",
        mediaClass: "video",
        title: "Severance",
        subtitle: { en: "2026-12-16|expected" },
      },
    ];

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <AirCalendar
            items={items}
            libraries={pluginLibs}
            defaultLibraryID=""
            initialView="agenda"
            today={TODAY}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    // Library filter dropdown excludes Photos (disabled) and Archive (absent alongside calendar metadata).
    const select = screen.getByRole("combobox");
    const optionValues = within(select)
      .getAllByRole("option")
      .map((o) => (o as HTMLOptionElement).value);
    expect(optionValues).toEqual(["", "library-films", "library-tv", "library-music"]);

    // Music card uses square artworkSlot (even if mediaClass was video) and release cardStyle.
    const albumTitle = screen.getByText("New Album");
    const musicCard = albumTitle.closest("article");
    expect(musicCard).toHaveAttribute("data-artwork-slot", "square");
    expect(musicCard).toHaveAttribute("data-card-style", "release");
    expect(musicCard?.querySelector(".bf-cal-poster")).toHaveClass("is-square");
    expect(
      within(musicCard as HTMLElement).getByRole("link", { name: "Details" }),
    ).toBeInTheDocument();

    // TV expected item renders custom expectedLabel ("Projected").
    expect(screen.getByText("Projected")).toBeInTheDocument();
  });
});

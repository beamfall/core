import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchSourceItems } from "@/lib/graphql";
import type { LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { AirCalendar, parseCalendarEntry } from "./AirCalendar";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchSourceItems: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useSession: () => ({
    manifest: {
      libraries: [
        { id: "library-tv", title: "TV" },
        { id: "library-films", title: "Films" },
      ],
    },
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

afterEach(() => {
  cleanup();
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
          <AirCalendar libraries={LIBRARIES} defaultLibraryID="library-tv" today={TODAY} />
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
});

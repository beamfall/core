// feature:live-tv
import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  fetchLiveSchedule,
  fetchLiveSources,
  type LiveSource,
  type ScheduleSlot,
} from "@/lib/graphql/live";
import { I18nProvider } from "@/lib/i18n";
import { LiveTvView } from "./LiveTvView";

vi.mock("@/lib/graphql/live", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql/live")>()),
  fetchLiveSources: vi.fn(),
  fetchLiveSchedule: vi.fn(),
}));

const NOW = Date.parse("2026-11-30T20:10:00Z");
const at = (minutes: number) =>
  new Date(Date.parse("2026-11-30T20:00:00Z") + minutes * 60_000).toISOString();

function slot(
  source: string,
  from: number,
  to: number,
  extra: Partial<ScheduleSlot> = {},
): ScheduleSlot {
  return { liveSourceID: source, start: at(from), end: at(to), ...extra };
}

const news = slot("ch1", 0, 30, {
  title: "Evening News",
  artworkURL: "/art/news.jpg",
  summary: "Headlines.",
});
const film = slot("ch1", 30, 120, { title: "Late Film" });
const hidden = slot("ch2", 0, 60, {
  withheld: true,
  rating: "18",
  // A withheld slot never carries text; the UI must not show it even if it did.
  title: "Secret Title",
  artworkURL: "/art/secret.jpg",
});
const quiz = slot("ch2", 60, 90, { title: "Quiz Night" });

const sources: LiveSource[] = [
  { id: "ch1", libraryID: "tv", number: "1", title: "One", now: news, next: film },
  { id: "ch2", libraryID: "tv", number: "2", title: "Two", now: hidden, next: quiz },
  { id: "ch3", libraryID: "tv", number: "3", title: "Three", locked: true },
];

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  vi.mocked(fetchLiveSources).mockReset().mockResolvedValue(sources);
  vi.mocked(fetchLiveSchedule)
    .mockReset()
    .mockResolvedValue({
      from: at(-30),
      to: at(210),
      slots: [news, film, hidden, quiz],
      truncated: false,
    });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

function renderView() {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={["/n/tv"]}>
        <Routes>
          <Route path="/n/tv" element={<LiveTvView libraryID="tv" />} />
          <Route path="/live/:libraryId/:sourceId" element={<p>player</p>} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

async function openGuide() {
  renderView();
  fireEvent.click(await screen.findByRole("button", { name: "Guide" }));
  return screen.findByRole("region", { name: "Programme guide" });
}

describe("LiveTvView", () => {
  it("lists what is on now with next, and tunes a source from its row", async () => {
    renderView();
    const lineup = await screen.findByRole("list", { name: "Channels" });
    expect(within(lineup).getByText("Evening News")).toBeInTheDocument();
    expect(within(lineup).getByText("20 min left")).toBeInTheDocument();
    expect(within(lineup).queryByText("Secret Title")).toBeNull();
    expect(within(lineup).getByText("Not available")).toBeInTheDocument();
    // A locked source is shown but cannot be tuned.
    expect(screen.queryByRole("link", { name: "Watch Three" })).toBeNull();
    expect(within(lineup).getByText("Locked")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("link", { name: "Watch One" }));
    expect(screen.getByText("player")).toBeInTheDocument();
  });

  it("reads one bounded window for the guide", async () => {
    await openGuide();
    const params = vi.mocked(fetchLiveSchedule).mock.calls[0][0];
    expect(params.libraryID).toBe("tv");
    expect(params.from.toISOString()).toBe("2026-11-30T19:30:00.000Z");
    expect(params.to.toISOString()).toBe("2026-11-30T23:30:00.000Z");
  });

  it("renders a withheld slot with no title or artwork", async () => {
    const guide = await openGuide();
    const cell = await within(guide).findByRole("button", { name: /^Not available, / });
    expect(cell).not.toHaveTextContent("Secret Title");
    expect(guide.querySelector('img[src="/art/secret.jpg"]')).toBeNull();
    fireEvent.click(cell);
    const detail = screen.getByRole("region", { name: "Programme details" });
    expect(detail).not.toHaveTextContent("Secret Title");
    expect(detail.querySelector("img")).toBeNull();
    expect(detail).toHaveTextContent("18");
  });

  it("moves through the grid by keyboard with one tab stop", async () => {
    const guide = await openGuide();
    const start = await within(guide).findByRole("button", { name: /^Evening News, / });
    expect(start).toHaveAttribute("tabindex", "0");
    expect(within(guide).getByRole("button", { name: /^Late Film, / })).toHaveAttribute(
      "tabindex",
      "-1",
    );
    act(() => start.focus());
    fireEvent.keyDown(start, { key: "ArrowRight" });
    const late = within(guide).getByRole("button", { name: /^Late Film, / });
    expect(late).toHaveFocus();
    expect(late).toHaveAttribute("tabindex", "0");
    // Late Film runs 20:30–22:00; its middle (21:15) falls in Quiz Night on the next row.
    fireEvent.keyDown(late, { key: "ArrowDown" });
    expect(within(guide).getByRole("button", { name: /^Quiz Night, / })).toHaveFocus();
  });

  it("tunes from a slot airing now, and shows the start time of a later one", async () => {
    const guide = await openGuide();
    fireEvent.click(await within(guide).findByRole("button", { name: /^Late Film, / }));
    let detail = screen.getByRole("region", { name: "Programme details" });
    expect(within(detail).queryByRole("button", { name: "Watch live" })).toBeNull();
    expect(detail).toHaveTextContent(/Starts at/);
    fireEvent.click(within(guide).getByRole("button", { name: /^Evening News, / }));
    detail = screen.getByRole("region", { name: "Programme details" });
    expect(detail.querySelector('img[src="/art/news.jpg"]')).not.toBeNull();
    fireEvent.click(within(detail).getByRole("button", { name: "Watch live" }));
    expect(screen.getByText("player")).toBeInTheDocument();
  });

  it("pages the window later and back to now", async () => {
    const guide = await openGuide();
    await within(guide).findByRole("button", { name: /^Evening News, / });
    fireEvent.click(screen.getByRole("button", { name: /Later/ }));
    const later = vi.mocked(fetchLiveSchedule).mock.calls.at(-1)?.[0];
    expect(later?.from.toISOString()).toBe("2026-11-30T21:30:00.000Z");
    fireEvent.click(screen.getByRole("button", { name: "Now" }));
    expect(screen.getByRole("button", { name: "Now" })).toBeDisabled();
  });
});

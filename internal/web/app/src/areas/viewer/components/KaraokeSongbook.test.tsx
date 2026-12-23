import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { local } from "@/lib/circleDirectory";
import type { PartySession } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { notifyEngagementChanged } from "../actions";
import {
  DEFAULT_BROWSE_STATE,
  type LibraryItemsPage,
  type LibraryItemsRequest,
} from "../lib/libraryBrowse";
import {
  SONG_SKIP_PAGES,
  type SongCatalog,
  type SongCopy,
  songCatalog,
} from "../lib/mergedSongbook";
import { KaraokeSongbook } from "./KaraokeSongbook";

// CORE-3362: the karaoke Library's Songbook.

const fetchLibraryItems = vi.hoisted(() => vi.fn());
const partyAdd = vi.hoisted(() => vi.fn());
const fetchMutes = vi.hoisted(() => vi.fn());
vi.mock("../lib/libraryBrowse", async (original) => ({
  ...(await original<typeof import("../lib/libraryBrowse")>()),
  fetchLibraryItems,
}));
vi.mock("@/lib/graphql", async (original) => ({
  ...(await original<typeof import("@/lib/graphql")>()),
  partyAdd,
  fetchMutes,
}));

const LIBRARY = "library-karaoke";

function song(id: string, title: string, artist: string): SourceItem {
  return { id, kind: "song", title, subtitle: artist } as SourceItem;
}

const SONGS = [
  song("m1", "Dancing Queen", "ABBA"),
  song("m2", "Waterloo", "ABBA"),
  song("m3", "Total Eclipse of the Heart", "Bonnie Tyler"),
];

function page(items: SourceItem[]): LibraryItemsPage {
  return {
    total: items.length,
    items,
    facets: {} as LibraryItemsPage["facets"],
    letters: [
      { letter: "A", offset: 0, count: 2 },
      { letter: "B", offset: 2, count: 1 },
    ],
  } as LibraryItemsPage;
}

function party(overrides: Partial<PartySession> = {}): PartySession {
  return {
    id: "p1",
    libraryIDs: [LIBRARY],
    participants: [
      { id: "s1", name: "Robin", guest: true, waiting: 1, lastTurnAt: "2026-11-23T10:00:00Z" },
    ],
    entries: [],
    ...overrides,
  } as PartySession;
}

function Where() {
  return <output data-testid="where">{useLocation().pathname}</output>;
}

function renderSongbook(
  session: PartySession | null,
  run = vi.fn(async () => true),
  catalog?: SongCatalog,
) {
  render(
    <I18nProvider>
      <MemoryRouter initialEntries={["/n/karaoke"]}>
        <Where />
        <Routes>
          <Route
            path="*"
            element={
              <KaraokeSongbook catalog={catalog} libraryID={LIBRARY} session={session} run={run} />
            }
          />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
  return run;
}

const lastRequest = () => fetchLibraryItems.mock.lastCall?.[0] as LibraryItemsRequest;

beforeEach(() => {
  fetchLibraryItems.mockImplementation(async () => page(SONGS));
  partyAdd.mockResolvedValue(null);
  fetchMutes.mockResolvedValue([]);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("KaraokeSongbook", () => {
  it("lists songs by artist under artist headings", async () => {
    renderSongbook(null);
    expect(await screen.findByText("Dancing Queen")).toBeInTheDocument();
    expect(lastRequest()).toMatchObject({ libraryID: LIBRARY, fieldSort: "artist", offset: 0 });
    expect(screen.getByRole("heading", { level: 3, name: "ABBA" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 3, name: "Bonnie Tyler" })).toBeInTheDocument();
    expect(screen.getByText("3 songs")).toBeInTheDocument();
  });

  it("searches artist and title with one query", async () => {
    const user = userEvent.setup();
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    fetchLibraryItems.mockImplementation(async () => page([SONGS[2]]));
    await user.type(screen.getByRole("searchbox", { name: "Search songs" }), "tyler");
    await waitFor(() => expect(lastRequest().state.query).toBe("tyler"));
    expect(await screen.findByText("1 match")).toBeInTheDocument();
  });

  it("orders by song title without the artist field", async () => {
    const user = userEvent.setup();
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    await user.click(screen.getByRole("button", { name: "Song" }));
    await waitFor(() => expect(lastRequest().fieldSort).toBeUndefined());
    expect(lastRequest().state).toMatchObject({ sort: "title", direction: "asc" });
    expect(screen.getByRole("button", { name: "Song" })).toHaveAttribute("aria-pressed", "true");
  });

  it("plays a song", async () => {
    const user = userEvent.setup();
    renderSongbook(null);
    await user.click(await screen.findByRole("button", { name: "Play Waterloo" }));
    expect(screen.getByTestId("where").textContent).toContain("m2");
  });

  it("offers Add for a singer only while a party runs in this Library", async () => {
    renderSongbook(party({ libraryIDs: ["other"] }));
    await screen.findByText("Dancing Queen");
    expect(screen.queryByRole("button", { name: "Add Waterloo for a singer" })).toBeNull();
  });

  it("adds a song for a recent singer", async () => {
    const user = userEvent.setup();
    const run = renderSongbook(party());
    await user.click(await screen.findByRole("button", { name: "Add Waterloo for a singer" }));
    await user.click(screen.getByRole("button", { name: /Robin/ }));
    expect(run).toHaveBeenCalledTimes(1);
    const [op] = run.mock.calls[0] as unknown as [() => Promise<unknown>];
    await op();
    expect(partyAdd).toHaveBeenCalledWith({ mediaID: "m2", participantID: "s1" });
  });

  it("marks the letter of the first song showing, not the window start", async () => {
    // jsdom lays nothing out: put the ABBA rows above the header and Bonnie Tyler below it.
    const rect = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        const offset = Number(this.dataset.offset ?? -1);
        const bottom = offset < 0 ? 0 : offset < 2 ? 40 : 400;
        return { bottom, top: bottom - 60, left: 0, right: 0, width: 0, height: 60 } as DOMRect;
      });
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    await waitFor(() =>
      expect(document.querySelector('[aria-current="true"]')?.textContent).toContain("B"),
    );
    rect.mockRestore();
  });

  it("filters by the duet and format values the Library has (CORE-3369)", async () => {
    const user = userEvent.setup();
    const withFacets = (items: SourceItem[]): LibraryItemsPage => ({
      ...page(items),
      facets: {
        groupings: [],
        decades: [],
        qualities: [],
        fields: [
          { field: "class", values: ["cdg", "lrc"], counts: [2, 1] },
          { field: "singers", values: ["duet"], counts: [1] },
          { field: "vocals", values: [], counts: [] },
        ],
      },
    });
    fetchLibraryItems.mockImplementation(async () => withFacets(SONGS));
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    expect(lastRequest().facetFields).toEqual(["singers", "vocals", "class"]);
    expect(screen.getByRole("button", { name: "CDG · 2 songs" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Guide vocal/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Video/ })).toBeNull();
    cleanup();

    // A value every song has filters nothing, so it gets no chip.
    fetchLibraryItems.mockImplementation(async () => ({
      ...withFacets(SONGS),
      facets: {
        ...withFacets(SONGS).facets,
        fields: [{ field: "class", values: ["lrc"], counts: [3] }],
      },
    }));
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    expect(screen.queryByRole("button", { name: /LRC/ })).toBeNull();
    cleanup();

    fetchLibraryItems.mockImplementation(async () => withFacets(SONGS));
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    const duet = screen.getByRole("button", { name: "Duet · 1 song" });

    fetchLibraryItems.mockImplementation(async () => withFacets([SONGS[2]]));
    await user.click(duet);
    await waitFor(() => expect(lastRequest().fieldFilters).toEqual({ singers: "duet" }));
    expect(await screen.findByText("1 match")).toBeInTheDocument();
    expect(duet).toHaveAttribute("aria-pressed", "true");
    expect(duet).toHaveFocus();

    fetchLibraryItems.mockImplementation(async () => withFacets([]));
    await user.click(screen.getByRole("button", { name: "LRC · 1 song" }));
    await waitFor(() =>
      expect(lastRequest().fieldFilters).toEqual({ singers: "duet", class: "lrc" }),
    );
    expect(await screen.findByText("No songs match these filters.")).toBeInTheDocument();
    fetchLibraryItems.mockImplementation(async () => withFacets(SONGS));
    await user.click(screen.getByRole("button", { name: "Clear filters" }));
    await waitFor(() => expect(lastRequest().fieldFilters).toEqual({}));
    expect(await screen.findByText("3 songs")).toBeInTheDocument();
  });

  it("compares chip counts with the whole Library, not a search", async () => {
    const user = userEvent.setup();
    // Facets count the Library: 2 of its 3 songs are LRC, which a search for
    // ABBA's 2 songs must not mistake for "every song".
    const facets = {
      groupings: [],
      decades: [],
      qualities: [],
      fields: [{ field: "class", values: ["lrc", "cdg"], counts: [2, 1] }],
    };
    fetchLibraryItems.mockImplementation(async () => ({ ...page(SONGS), facets }));
    renderSongbook(null);
    await screen.findByText("Dancing Queen");
    fetchLibraryItems.mockImplementation(async () => ({
      ...page(SONGS.slice(0, 2)),
      facets,
    }));
    await user.type(screen.getByRole("searchbox", { name: "Search songs" }), "abba");
    expect(await screen.findByText("2 matches")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "LRC · 2 songs" })).toBeInTheDocument();
  });
});

it("keeps remote-only songs out of the host queue and honors browse-only access", async () => {
  const play = vi.fn();
  const member = { id: LIBRARY, title: "Remote", source: "Production", pluginID: "karaoke" };
  const catalog: SongCatalog = {
    supportsPlaySort: false,
    read: async () => page(SONGS),
    copy: (item) => ({ item, member: { ...member, mode: item.id === "m2" ? "browse" : "direct" } }),
    play,
  };
  renderSongbook(party(), undefined, catalog);
  expect(screen.queryByRole("button", { name: "Most sung" })).toBeNull();
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Play Dancing Queen" }));
  expect(play).toHaveBeenCalledWith(SONGS[0]);
  expect(screen.getByRole("button", { name: "Play Waterloo" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: /for a singer/ })).toBeNull();
  expect(partyAdd).not.toHaveBeenCalled();
});
it("groups matching copies and prefers host copies without losing letter seeks", async () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  const first = { ...SONGS[0], id: "media-sample1-0123456789abcdef0" };
  fetchLibraryItems.mockImplementation(async ({ libraryID, offset }) => {
    const items = libraryID === LIBRARY ? [first, SONGS[1]] : [first, SONGS[2]];
    return {
      ...page(items.slice(offset)),
      total: 2,
      letters:
        libraryID === LIBRARY
          ? [{ letter: "A", offset: 0, count: 2 }]
          : [
              { letter: "A", offset: 0, count: 1 },
              { letter: "B", offset: 1, count: 1 },
            ],
    };
  });
  const catalog = songCatalog([member, { ...member, id: "second" }], "en", vi.fn(), vi.fn());
  const request = {
    libraryID: LIBRARY,
    limit: 100,
    offset: 0,
    fieldSort: "artist",
    state: DEFAULT_BROWSE_STATE,
  };
  expect(catalog.supportsPlaySort).toBe(false);
  expect(catalog.supportsAddedSort).toBe(false);
  const result = await catalog.read(request);
  expect(result.items.map((i) => i.title)).toEqual(SONGS.map((s) => s.title));
  expect(result.total).toBe(3);
  expect(catalog.copy(result.items[0])?.member.source).toBe(local);
  const jump = await catalog.read({ ...request, offset: result.letters[1].offset });
  expect(jump.items).toEqual([SONGS[2]]);
});

function largeSongs(offset: number, count = 100) {
  const total = 50100;
  const items = Array.from({ length: Math.min(count, total - offset) }, (_, j) => {
    const n = offset + j;
    return song(
      "media-sample1-" + n.toString(16).padStart(17, "0"),
      "Song " + n,
      (n < 50000 ? "A" : "Z") + " Singer",
    );
  });
  return {
    ...page(items),
    total,
    letters: [
      { letter: "A", offset: 0, count: 50000 },
      { letter: "Z", offset: 50000, count: 100 },
    ],
  };
}
it("opens two 50,100-song libraries with two reads, jumps to Z directly and pages backward", async () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  const remote = { ...member, id: "remote", source: "Production", mode: "direct" };
  const requests: number[] = [];
  const fake = vi.fn(async (input: string | URL | Request) => {
    const offset = Number(
      new URL(String(input), "https://test.invalid").searchParams.get("offset"),
    );
    requests.push(offset);
    const data = largeSongs(offset);
    return new Response(
      JSON.stringify({
        ...data,
        index: "browse",
        library: remote.id,
        plugin: remote.pluginID,
        next: offset + data.items.length,
        items: data.items.map((item, i) => ({
          ...item,
          position: offset + i,
          libraryID: remote.id,
        })),
      }),
    );
  });
  vi.stubGlobal("fetch", fake);
  try {
    fetchLibraryItems.mockImplementation(async ({ offset, limit }) => largeSongs(offset, limit));
    const play = vi.fn();
    const catalog = songCatalog([remote, member], "en", play, vi.fn());
    const request = {
      libraryID: LIBRARY,
      limit: 100,
      offset: 0,
      fieldSort: "artist",
      state: DEFAULT_BROWSE_STATE,
    };
    expect(catalog.supportsPlaySort).toBe(false);
    const first = await catalog.read(request);
    expect(first.items).toHaveLength(100);
    expect(first.items.every((i) => catalog.copy(i)?.member.source === local)).toBe(true);
    const choices = catalog.choices!(first.items[0]);
    expect(choices.map((c) => c.member.source)).toEqual(["Production", local]);
    catalog.play(choices[0].item);
    expect(play).toHaveBeenCalledWith(choices[0]);
    expect(requests).toEqual([0]);
    expect(fetchLibraryItems).toHaveBeenCalledTimes(1);
    const last = await catalog.read({ ...request, offset: first.letters[1].offset });
    expect(last.items[0].title).toBe("Song 50000");
    expect(last.cursor?.more).toBe(false);
    const prior = await catalog.read(request, undefined, { at: last.cursor!.before, back: true });
    expect(prior.items[0].title).toBe("Song 49900");
    expect(requests).toEqual([0, 50000, 49900]);
    const second = await catalog.read(request, undefined, { at: first.cursor!.after, back: false });
    const back = await catalog.read(request, undefined, { at: second.cursor!.before, back: true });
    expect(catalog.choices!(back.items[0]).map((c) => c.member.source)).toEqual([
      "Production",
      local,
    ]);
    expect(fetchLibraryItems.mock.calls.map(([r]) => r.offset)).toEqual(requests);
  } finally {
    vi.unstubAllGlobals();
  }
});
it("stops paging when a library shrinks while the songbook is open", async () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  let total = 250;
  fetchLibraryItems.mockImplementation(async ({ libraryID, offset, limit }) => {
    const count = libraryID === LIBRARY ? total : 0;
    const items = Array.from({ length: Math.max(0, Math.min(limit, count - offset)) }, (_, i) =>
      song("song-" + (offset + i), "Song " + String(offset + i).padStart(3, "0"), "A Singer"),
    );
    return { ...page(items), total: count };
  });
  const catalog = songCatalog([member, { ...member, id: "second" }], "en", vi.fn(), vi.fn());
  const request = { libraryID: LIBRARY, limit: 100, offset: 0, state: DEFAULT_BROWSE_STATE };
  const first = await catalog.read(request);
  expect(first.total).toBe(250);
  expect(first.cursor?.more).toBe(true);
  total = 150;
  const last = await catalog.read(request, undefined, { at: first.cursor!.after, back: false });
  // The removed songs may have come before the cursor, so the list starts over.
  expect(last.reset).toBe(true);
  expect(last.items).toHaveLength(100);
  expect(last.total).toBe(150);
  const rest = await catalog.read(request, undefined, { at: last.cursor!.after, back: false });
  expect(rest.reset).toBeUndefined();
  expect(rest.items).toHaveLength(50);
  expect(rest.cursor?.more).toBe(false);
});
it.each(["one library", "merged libraries"])(
  "jumps to where a letter is now after %s shrinks while the songbook is open",
  async (kind) => {
    // jsdom has no layout, so it lacks this.
    Element.prototype.scrollIntoView = vi.fn();
    const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
    let counts = { A: 400, M: 50, Z: 50 };
    fetchLibraryItems.mockImplementation(async ({ libraryID, offset, limit }) => {
      const rows =
        libraryID === LIBRARY
          ? Object.entries(counts).flatMap(([letter, count]) =>
              Array.from({ length: count }, (_, i) => {
                const name = letter + String(i).padStart(3, "0");
                return song("song-" + name, "Song " + name, letter + " Singer");
              }),
            )
          : [];
      let at = 0;
      const letters = Object.entries(counts).flatMap(([letter, count]) => {
        const entry = { letter, offset: at, count };
        at += count;
        return count && rows.length ? [entry] : [];
      });
      return { ...page(rows.slice(offset, offset + limit)), total: rows.length, letters };
    });
    const catalog =
      kind === "merged libraries"
        ? songCatalog([member, { ...member, id: "second" }], "en", vi.fn(), vi.fn())
        : undefined;
    renderSongbook(null, undefined, catalog);
    await screen.findByText("Song A000");
    const firstShown = () => document.querySelector(".bf-song")?.textContent;
    const user = userEvent.setup();
    const rail = screen.getByRole("button", { name: /^A, / });

    counts = { A: 120, M: 50, Z: 50 };
    rail.focus();
    await user.keyboard("m");
    await waitFor(() => expect(firstShown()).toContain("Song M000"));

    // The letter itself can go: the jump lands on the next one that remains.
    await user.keyboard("a");
    await waitFor(() => expect(firstShown()).toContain("Song A000"));
    counts = { A: 110, M: 0, Z: 50 };
    await user.keyboard("m");
    await waitFor(() => expect(firstShown()).toContain("Song Z000"));

    // With nothing after it, the jump lands on the last letter there is.
    await user.keyboard("a");
    await waitFor(() => expect(firstShown()).toContain("Song A000"));
    counts = { A: 20, M: 0, Z: 0 };
    await user.keyboard("z");
    await waitFor(() => expect(document.querySelectorAll(".bf-song")).toHaveLength(20));
    expect(firstShown()).toContain("Song A000");
    expect(screen.queryByText("Show earlier songs")).toBeNull();
  },
);
type Counts = Record<string, number>;
/** Serves each library's current song counts by letter, as the server would. */
function serveCounts(counts: Record<string, Counts>) {
  // jsdom has no layout, so it lacks this.
  Element.prototype.scrollIntoView = vi.fn();
  fetchLibraryItems.mockImplementation(async ({ libraryID, offset, limit }) => {
    let at = 0;
    const letters = Object.entries(counts[libraryID]).flatMap(([letter, count]) => {
      const entry = { letter, offset: at, count };
      at += count;
      return count ? [entry] : [];
    });
    const rows = Object.entries(counts[libraryID]).flatMap(([letter, count]) =>
      Array.from({ length: count }, (_, i) => {
        const name = letter + String(i).padStart(3, "0");
        return song(libraryID + name, "Song " + name + " " + libraryID, letter + " Singer");
      }),
    );
    return { ...page(rows.slice(offset, offset + limit)), total: rows.length, letters };
  });
}
const shownSongs = () =>
  Array.from(document.querySelectorAll(".bf-song"), (row) => row.textContent ?? "");
const twoLibraries = () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  return songCatalog([member, { ...member, id: "second" }], "en", vi.fn(), vi.fn());
};
const pickLetter = async (letter: string) => {
  screen.getByRole("button", { name: /^A, / }).focus();
  await userEvent.keyboard(letter);
};

it("reloads a letter when the loaded songs predate the newest letters", async () => {
  const counts = { [LIBRARY]: { A: 100, M: 200, Z: 50 } };
  serveCounts(counts);
  renderSongbook(null);
  await screen.findByText(/Song A000/);
  counts[LIBRARY].A = 101;
  await userEvent.click(screen.getByText("Load more songs"));
  await screen.findByText(/Song M098/);
  await pickLetter("m");
  await waitFor(() => expect(shownSongs()[0]).toContain("Song M000"));
}, 15000);
it("drops a jump still loading when a loaded letter is picked", async () => {
  serveCounts({ [LIBRARY]: { A: 50, M: 150, Z: 50 } });
  renderSongbook(null);
  await screen.findByText(/Song A000/);
  let finish = () => {};
  const serve = fetchLibraryItems.getMockImplementation()!;
  fetchLibraryItems.mockImplementationOnce(async (request) => {
    await new Promise<void>((resolve) => {
      finish = resolve;
    });
    return serve(request);
  });
  await pickLetter("z");
  expect(screen.getByText("Load more songs")).toBeDisabled();
  await userEvent.keyboard("m");
  expect(screen.getByText("Load more songs")).toBeEnabled();
  finish();
  await userEvent.click(screen.getByText("Load more songs"));
  await screen.findByText(/Song M149/);
  expect(shownSongs()[0]).toContain("Song A000");
}, 15000);
it("lets the reader try again after a jump fails", async () => {
  serveCounts({ [LIBRARY]: { A: 150, M: 50 } });
  renderSongbook(null);
  await screen.findByText(/Song A000/);
  fetchLibraryItems.mockRejectedValueOnce(Error("offline"));
  await pickLetter("m");
  await screen.findByRole("alert");
  expect(shownSongs()[0]).toContain("Song A000");
  await pickLetter("m");
  await waitFor(() => expect(shownSongs()[0]).toContain("Song M000"));
  expect(screen.queryByRole("alert")).toBeNull();
});
it("finds a letter that moved in two libraries by the same number of songs", async () => {
  const counts = { [LIBRARY]: { A: 200, M: 50 }, second: { A: 50, M: 50 } };
  serveCounts(counts);
  renderSongbook(null, undefined, twoLibraries());
  await screen.findByText(/Song A000 library/);
  counts[LIBRARY].A = 190;
  counts.second.A = 60;
  await pickLetter("m");
  await waitFor(() => expect(shownSongs()[0]).toContain("Song M000"));
  expect(shownSongs().filter((title) => title.includes("Song A"))).toEqual([]);
  expect(shownSongs()).toHaveLength(100);
});
it("jumps into songs a finished library gained", async () => {
  const counts: Record<string, Counts> = { [LIBRARY]: { A: 200, Z: 5 }, second: { A: 10 } };
  serveCounts(counts);
  renderSongbook(null, undefined, twoLibraries());
  await screen.findByText(/Song A000 library/);
  counts.second.Z = 5;
  await pickLetter("z");
  await waitFor(() => expect(shownSongs()[0]).toContain("Song Z000"));
  expect(shownSongs()).toHaveLength(10);
});
it("jumps past a finished library that has gone offline, and leaves out one that never answered", async () => {
  const counts = { [LIBRARY]: { A: 200, Z: 5 }, second: { A: 10 } };
  serveCounts(counts);
  const serve = fetchLibraryItems.getMockImplementation()!;
  let offline = false;
  fetchLibraryItems.mockImplementation(async (request) => {
    if (offline && request.libraryID === "second") throw Error("offline");
    return serve(request);
  });
  const request = { libraryID: LIBRARY, limit: 100, offset: 0, state: DEFAULT_BROWSE_STATE };
  const catalog = twoLibraries();
  const first = await catalog.read(request);
  offline = true;
  const jump = { ...request, offset: first.letters[1].offset };
  expect((await catalog.read(jump)).items).toHaveLength(5);
  // A library still being read is missed, so that jump reports the failure.
  await expect(catalog.read(request)).rejects.toThrow("offline");

  const partial = twoLibraries();
  const start = await partial.read(request);
  offline = false;
  fetchLibraryItems.mockClear();
  const last = await partial.read({ ...request, offset: start.letters[1].offset });
  expect(last.items).toHaveLength(5);
  expect(fetchLibraryItems.mock.calls.map(([r]) => r.libraryID)).toEqual([LIBRARY]);
});
const more = () => userEvent.click(screen.getByText("Load more songs"));
/** Serves the songs still in `kept`, all under one letter. */
function serveKept(kept: { from: number; to: number }) {
  Element.prototype.scrollIntoView = vi.fn();
  fetchLibraryItems.mockImplementation(async ({ libraryID, offset, limit }) => {
    const count = libraryID === LIBRARY ? kept.to - kept.from : 0;
    const rows = Array.from({ length: count }, (_, i) => {
      const name = String(kept.from + i).padStart(3, "0");
      return song("song-" + name, "Song " + name, "A Singer");
    });
    const letters = count ? [{ letter: "A", offset: 0, count }] : [];
    return { ...page(rows.slice(offset, offset + limit)), total: count, letters };
  });
}
describe.each(["one library", "merged libraries"])("when %s loses songs", (kind) => {
  const catalog = () => (kind === "one library" ? undefined : twoLibraries());

  it("still reaches every song after ones already loaded are removed", async () => {
    const kept = { from: 0, to: 150 };
    serveKept(kept);
    renderSongbook(null, undefined, catalog());
    await screen.findByText("Song 000");
    kept.from = 60;
    await more();
    await screen.findByText("Song 149");
    expect(shownSongs()).toHaveLength(90);
    expect(shownSongs()[0]).toContain("Song 060");
    expect(screen.queryByText("Load more songs")).toBeNull();
    expect(screen.queryByText("Show earlier songs")).toBeNull();
  });
  it("shows what is left on the first press of Show earlier songs", async () => {
    const counts: Record<string, Counts> = { [LIBRARY]: { A: 600, Z: 100 }, second: {} };
    serveCounts(counts);
    renderSongbook(null, undefined, catalog());
    await screen.findByText(/Song A000/);
    await pickLetter("z");
    await screen.findByText(/Song Z000/);
    counts[LIBRARY] = { A: 50 };
    await userEvent.click(screen.getByText("Show earlier songs"));
    await screen.findByText(/Song A000/);
    expect(shownSongs()).toHaveLength(50);
    expect(screen.queryByText("Show earlier songs")).toBeNull();
    expect(screen.queryByText("Load more songs")).toBeNull();
  });
  it("keeps the loaded songs and recovers later when the reload fails", async () => {
    const kept = { from: 0, to: 150 };
    serveKept(kept);
    renderSongbook(null, undefined, catalog());
    await screen.findByText("Song 000");
    const serve = fetchLibraryItems.getMockImplementation()!;
    let reads = 0;
    fetchLibraryItems.mockImplementation(async (request) => {
      if (request.libraryID === LIBRARY && ++reads === 2) throw Error("offline");
      return serve(request);
    });
    kept.from = 60;
    await more();
    await screen.findByRole("alert");
    expect(shownSongs()).toHaveLength(100);
    await more();
    await screen.findByText("Song 149");
    expect(shownSongs()).toHaveLength(90);
    expect(screen.queryByRole("alert")).toBeNull();
  });
  it.each(["Load more songs", "Show earlier songs"])(
    "reaches every song with %s after a jump's corrected read fails",
    async (button) => {
      const counts: Record<string, Counts> = { [LIBRARY]: { A: 120, M: 120, Z: 20 }, second: {} };
      serveCounts(counts);
      renderSongbook(null, undefined, catalog());
      await screen.findByText(/Song A000/);
      if (button === "Show earlier songs") {
        await pickLetter("m");
        await waitFor(() => expect(shownSongs()[0]).toContain("Song M000"));
      }
      const serve = fetchLibraryItems.getMockImplementation()!;
      let reads = 0;
      fetchLibraryItems.mockImplementation(async (request) => {
        if (request.libraryID === LIBRARY && ++reads === 2) throw Error("offline");
        return serve(request);
      });
      counts[LIBRARY].A = 60;
      await pickLetter("z");
      await screen.findByRole("alert");
      await userEvent.click(screen.getByText(button));
      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      for (const name of ["Show earlier songs", "Load more songs"])
        while (screen.queryByText(name)) {
          const before = shownSongs().length;
          await userEvent.click(screen.getByText(name));
          await waitFor(() => expect(shownSongs().length).toBeGreaterThan(before));
        }
      const shown = (letter: string) =>
        new Set(shownSongs().filter((title) => title.includes("Song " + letter))).size;
      expect([shown("A"), shown("M"), shown("Z")]).toEqual([60, 120, 20]);
      expect(shownSongs()).toHaveLength(200);
    },
    15000,
  );
});
it("reaches every song when two merged libraries lose different ones", async () => {
  const counts = { [LIBRARY]: { A: 150, M: 150 }, second: { A: 40, M: 120 } };
  serveCounts(counts);
  renderSongbook(null, undefined, twoLibraries());
  await screen.findByText(/Song A000 library/);
  await more();
  await waitFor(() => expect(shownSongs().length).toBeGreaterThan(100));
  counts[LIBRARY] = { A: 30, M: 60 };
  counts.second = { A: 20, M: 100 };
  while (screen.queryByText("Load more songs")) {
    const before = shownSongs();
    await more();
    await waitFor(() => expect(shownSongs()).not.toEqual(before));
  }
  expect(new Set(shownSongs()).size).toBe(210);
  expect(shownSongs()).toHaveLength(210);
}, 15000);
it("lets the reader try again when a jump's corrected read fails", async () => {
  const counts = { [LIBRARY]: { A: 150, M: 50 } };
  serveCounts(counts);
  renderSongbook(null);
  await screen.findByText(/Song A000/);
  const serve = fetchLibraryItems.getMockImplementation()!;
  let reads = 0;
  fetchLibraryItems.mockImplementation(async (request) => {
    if (++reads === 2) throw Error("offline");
    return serve(request);
  });
  counts[LIBRARY].A = 100;
  await pickLetter("m");
  await screen.findByRole("alert");
  expect(shownSongs()[0]).toContain("Song A000");
  await pickLetter("m");
  await waitFor(() => expect(shownSongs()[0]).toContain("Song M000"));
});
it("bounds the rendered window and restores earlier pages without re-reading the catalog", async () => {
  fetchLibraryItems.mockImplementation(async ({ offset, limit }) => largeSongs(offset, limit));
  renderSongbook(null);
  await screen.findByText("Song 0");
  const user = userEvent.setup();
  for (let i = 1; i <= 4; i++) {
    await user.click(screen.getByText("Load more songs"));
    await screen.findByText("Song " + i * 100);
    expect(document.querySelectorAll(".bf-song").length).toBeLessThanOrEqual(300);
  }
  expect(screen.queryByText("Song 0")).toBeNull();
  await user.click(screen.getByText("Show earlier songs"));
  await screen.findByText("Song 100");
  expect(screen.queryByText("Song 400")).toBeNull();
  expect(document.querySelectorAll(".bf-song")).toHaveLength(300);
  expect(fetchLibraryItems.mock.calls.map(([r]) => r.offset)).toEqual([0, 100, 200, 300, 400, 100]);
}, 15000);

it("merges numbered songs using owner ordering and custom title keys", async () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  fetchLibraryItems.mockImplementation(async ({ libraryID }) =>
    page(
      libraryID === LIBRARY
        ? [
            { ...SONGS[0], id: "10", title: "Song 10" },
            { ...SONGS[1], id: "2", title: "Song 2" },
          ]
        : [{ ...SONGS[2], id: "3", title: "Custom", browseTitleKey: "song 3" }],
    ),
  );
  const catalog = songCatalog([member, { ...member, id: "second" }], "en", vi.fn(), vi.fn());
  const result = await catalog.read({
    libraryID: LIBRARY,
    limit: 100,
    offset: 0,
    state: DEFAULT_BROWSE_STATE,
  });
  expect(result.items.map((i) => i.id)).toEqual(["10", "2", "3"]);
});

it("adds differently sorted copies to a retained row and offers evicted songs again", async () => {
  const member = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
  const id = "media-sample1-0123456789abcdef0";
  const first = { ...SONGS[0], id, title: "A" };
  const others = Array.from({ length: 400 }, (_, i) => ({
    ...SONGS[0],
    title: "B" + i,
    id: "other" + i,
  }));
  const later = { ...first, title: "C" };
  let position = 100;
  fetchLibraryItems.mockImplementation(async ({ libraryID, offset }) => {
    const rows =
      libraryID === LIBRARY
        ? [first]
        : [...others.slice(0, position), later, ...others.slice(position)];
    return { ...page(rows.slice(offset, offset + 100)), total: rows.length };
  });
  const play = vi.fn();
  const catalog = songCatalog([member, { ...member, id: "second" }], "en", play, vi.fn());
  const req = { libraryID: LIBRARY, limit: 100, offset: 0, state: DEFAULT_BROWSE_STATE };
  const initial = await catalog.read(req);
  let next = initial;
  for (let i = 0; i < 2; i++)
    next = await catalog.read(req, undefined, { at: next.cursor!.after, back: false });
  expect(catalog.choices!(initial.items[0]).map((c) => c.member.id)).toEqual([LIBRARY, "second"]);
  expect(next.items.some((item) => item.id === id)).toBe(false);
  const choices = catalog.choices!(initial.items[0]);
  expect(catalog.copy(initial.items[0])?.member.id).toBe("second");
  catalog.play(choices[0].item);
  expect(play).toHaveBeenCalledWith(choices[0]);
  position = 350;
  next = await catalog.read(req);
  for (let i = 0; i < 3; i++)
    next = await catalog.read(req, undefined, { at: next.cursor!.after, back: false });
  expect(next.items.some((item) => item.id === id)).toBe(true);
});

it("starts one library's list over when a hide changes, and only then", async () => {
  renderSongbook(null);
  await screen.findByText("Waterloo");
  const asked = fetchMutes.mock.calls.length;
  act(() => notifyEngagementChanged());
  await waitFor(() => expect(fetchMutes.mock.calls.length).toBeGreaterThan(asked));
  await act(async () => {});
  expect(fetchLibraryItems).toHaveBeenCalledTimes(1);
  fetchMutes.mockResolvedValue([{ kind: "media", targetID: "m2", includeDescendants: false }]);
  fetchLibraryItems.mockImplementation(async () => page([SONGS[0], SONGS[2]]));
  act(() => notifyEngagementChanged());
  await waitFor(() => expect(screen.queryByText("Waterloo")).toBeNull());
  await screen.findByText("Dancing Queen");
  expect(fetchLibraryItems).toHaveBeenCalledTimes(2);
});

describe("when hides empty whole pages of a linked library", () => {
  const request = { libraryID: "b", limit: 100, offset: 0, state: DEFAULT_BROWSE_STATE };
  /** A linked library of `total` songs where those from `from` up to `to` are hidden. */
  function hiding(total: number, from: number, to: number, others: SongCopy["member"][] = []) {
    const reads = vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), "http://localhost");
      const start = Number(url.searchParams.get("offset"));
      const next = Math.min(total, start + 100);
      const items = Array.from({ length: next - start }, (_, i) => ({
        ...song("s" + (start + i), "Song " + String(start + i).padStart(4, "0"), "A Singer"),
        libraryID: "b",
        position: start + i,
      }));
      const letters = [{ letter: "A", offset: 0, count: total }];
      const scope = { index: "browse", library: "b", plugin: "karaoke" };
      return Response.json({ ...scope, total, next, letters, items });
    });
    vi.stubGlobal("fetch", reads);
    const member = {
      id: "b",
      title: "Songs",
      source: "Production",
      pluginID: "karaoke",
      mode: "direct" as const,
    };
    const failed = vi.fn();
    const catalog = songCatalog([member, ...others], "en", vi.fn(), failed, async (copies) => {
      const at = (id: string) => Number(id.slice(1));
      return new Set(copies.filter(({ item }) => at(item.id) >= from && at(item.id) < to));
    });
    return { catalog, reads, failed };
  }
  afterEach(() => vi.unstubAllGlobals());

  it("goes on to the next songs in both directions", async () => {
    const { catalog } = hiding(500, 100, 400);
    const first = await catalog.read(request);
    const second = await catalog.read(request, undefined, {
      at: first.cursor!.after,
      back: false,
      from: first,
    });
    expect(second.items[0].id).toBe("s400");
    expect(second.cursor).toMatchObject({ before: [100], after: [500], more: false });
    expect(second.total).toBe(200);
    const back = await catalog.read(request, undefined, { at: [400], back: true, from: second });
    expect(back.items.map((i) => i.id)).toEqual(first.items.map((i) => i.id));
    expect(back.cursor).toMatchObject({ before: [0], after: [400] });
  });
  it("opens on the first songs left", async () => {
    const { catalog } = hiding(500, 0, 300);
    const first = await catalog.read(request);
    expect(first.items[0].id).toBe("s300");
    expect(first.cursor).toMatchObject({ before: [0], after: [400], more: true });
  });
  it("stops after a bounded number of reads", async () => {
    const { catalog, reads } = hiding(5000, 0, 5000);
    const first = await catalog.read(request);
    expect(first.items).toEqual([]);
    expect(first.cursor?.more).toBe(true);
    expect(reads).toHaveBeenCalledTimes(SONG_SKIP_PAGES + 1);
  });
  it("still offers the rest once it stops", async () => {
    const { catalog } = hiding(2000, 0, 1500);
    renderSongbook(null, undefined, catalog);
    await screen.findByText("Load more songs");
    expect(shownSongs()).toHaveLength(0);
    await more();
    await screen.findByText("Song 1500");
  });
  it("stops when the read is cancelled", async () => {
    const { catalog, reads } = hiding(5000, 0, 5000);
    const controller = new AbortController();
    const serve = reads.getMockImplementation()!;
    reads.mockImplementation(async (input) => {
      if (reads.mock.calls.length === 3) controller.abort();
      return serve(input);
    });
    await expect(catalog.read(request, controller.signal)).rejects.toThrow();
    expect(reads).toHaveBeenCalledTimes(3);
  });
  it("opens on what it can read when a library fails on the way", async () => {
    const here = { id: LIBRARY, title: "Songs", source: local, pluginID: "karaoke" };
    const { catalog, failed } = hiding(500, 0, 300, [here]);
    const fields = [{ field: "language", values: ["fr"], counts: [3] }];
    fetchLibraryItems
      .mockResolvedValueOnce({
        ...page(SONGS),
        facets: { fields } as unknown as LibraryItemsPage["facets"],
      })
      .mockRejectedValue(Error("offline"));
    const first = await catalog.read(request);
    expect(first.items[0].id).toBe("s300");
    expect(first.facets.fields).toEqual([]);
    expect(first.reset).toBeUndefined();
    expect(failed).toHaveBeenLastCalledWith([local]);
    // Later pages leave it out too, as when it fails at the start.
    const next = { at: first.cursor!.after, back: false, from: first };
    expect((await catalog.read(request, undefined, next)).items[0].id).toBe("s400");
  });
  it("fails when no library can be read on the way", async () => {
    const { catalog, reads } = hiding(500, 0, 300);
    const serve = reads.getMockImplementation()!;
    reads.mockImplementation(async (input) => {
      if (reads.mock.calls.length > 1) throw Error("offline");
      return serve(input);
    });
    await expect(catalog.read(request)).rejects.toThrow();
  });
  it("starts over from the reader's place when songs go on the way", async () => {
    const { catalog, reads } = hiding(1000, 200, 500);
    const first = await catalog.read(request);
    const next = { at: first.cursor!.after, back: false, from: first };
    const second = await catalog.read(request, undefined, next);
    const serve = reads.getMockImplementation()!;
    reads.mockClear();
    reads.mockImplementation(async (input) => {
      const response = await serve(input);
      if (reads.mock.calls.length < 2) return response;
      const body = await response.json();
      const letters = [{ letter: "A", offset: 0, count: 999 }];
      return Response.json({ ...body, total: 999, letters });
    });
    const after = { at: second.cursor!.after, back: false, from: second };
    const third = await catalog.read(request, undefined, after);
    expect(third.reset).toBe(true);
    expect(third.items[0].id).toBe("s149");
  });
});

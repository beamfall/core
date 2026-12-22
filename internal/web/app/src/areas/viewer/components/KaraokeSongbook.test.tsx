import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { local } from "@/lib/circleDirectory";
import type { PartySession } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  DEFAULT_BROWSE_STATE,
  type LibraryItemsPage,
  type LibraryItemsRequest,
} from "../lib/libraryBrowse";
import { type SongCatalog, songCatalog } from "../lib/mergedSongbook";
import { KaraokeSongbook } from "./KaraokeSongbook";

// CORE-3362: the karaoke Library's Songbook.

const fetchLibraryItems = vi.hoisted(() => vi.fn());
const partyAdd = vi.hoisted(() => vi.fn());
vi.mock("../lib/libraryBrowse", async (original) => ({
  ...(await original<typeof import("../lib/libraryBrowse")>()),
  fetchLibraryItems,
}));
vi.mock("@/lib/graphql", async (original) => ({
  ...(await original<typeof import("@/lib/graphql")>()),
  partyAdd,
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

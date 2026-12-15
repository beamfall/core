import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchSourceItems } from "@/lib/graphql";
import { fetchMediaRow, fetchMediaRows } from "@/lib/graphql/browse";
import type { EntityInfo, GenericMediaInfo, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { readPlayerNavState } from "../lib/watchQueue";
import { EntityMediaBrowse } from "./EntityMediaBrowse";
import { useListingRows } from "./useListingRows";
import { useRelationProbe } from "./useRelationProbe";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchSourceItems: vi.fn(),
}));

vi.mock("@/lib/graphql/browse", () => ({
  fetchMediaRow: vi.fn(),
  fetchMediaRows: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => "viewer-1",
}));

const tracks: SourceItem[] = [
  { id: "t1", kind: "media", title: "Track One" },
  { id: "t2", kind: "media", title: "Track Two" },
  { id: "t3", kind: "media", title: "Track Three" },
];

const credit = (entityID: string, title: string, archetype: string) => ({
  entityID,
  title,
  kind: archetype === "person" ? "performer" : "record",
  archetype,
  relation: "credit",
});

const rows: Record<string, GenericMediaInfo> = {
  t1: {
    id: "t1",
    title: "Track One",
    favorited: false,
    mediaClass: "audio",
    durationSeconds: 201,
    credits: [
      credit("person-a", "Test Artist", "person"),
      credit("album-1", "Test Album", "container"),
    ],
  },
  t2: {
    id: "t2",
    title: "Track Two",
    favorited: false,
    mediaClass: "audio",
    durationSeconds: 95,
    credits: [
      credit("person-a", "Test Artist", "person"),
      credit("person-b", "Guest Artist", "person"),
      credit("album-mix", "Test Mix", "container"),
    ],
  },
  t3: {
    id: "t3",
    title: "Track Three",
    favorited: false,
    mediaClass: "audio",
    credits: [
      credit("person-a", "Test Artist", "person"),
      credit("album-1", "Test Album", "container"),
    ],
  },
};

const album: EntityInfo = {
  id: "album-1",
  kind: "record",
  title: "Test Album",
  archetype: "container",
  fields: [],
  relatedEntities: [
    {
      kind: "performer",
      archetype: "person",
      items: [{ id: "person-a", kind: "entity", title: "Test Artist" }],
    },
  ],
} as unknown as EntityInfo;

const artist: EntityInfo = {
  id: "person-a",
  kind: "performer",
  title: "Test Artist",
  archetype: "person",
  fields: [],
  relatedEntities: [
    {
      kind: "record",
      archetype: "container",
      items: [{ id: "album-1", kind: "entity", title: "Test Album" }],
    },
  ],
} as unknown as EntityInfo;

beforeEach(() => {
  vi.mocked(fetchMediaRows).mockReset().mockResolvedValue(rows);
  vi.mocked(fetchMediaRow)
    .mockReset()
    .mockImplementation(async (id) => rows[id] ?? null);
  vi.mocked(fetchSourceItems).mockReset().mockResolvedValue([]);
});

afterEach(cleanup);

function WatchProbe() {
  const location = useLocation();
  const nav = readPlayerNavState(location.state, "viewer-1");
  return (
    <output data-testid="watch">
      {location.pathname}|
      {(nav.queue ?? []).map((item) => `${item.id}:${item.mediaClass ?? ""}`).join(",")}
    </output>
  );
}

// The page reads the rows (useListingRows) and the relation probe and passes
// them in, as EntityPage does.
function Browse({ entity, items }: { entity: EntityInfo; items: SourceItem[] }) {
  const listing = useListingRows(entity, items);
  const probe = useRelationProbe(entity, items);
  return (
    <EntityMediaBrowse
      entity={entity}
      items={items}
      label="Children"
      listing={listing}
      probe={probe}
    />
  );
}

function renderBrowse(entity: EntityInfo, items: SourceItem[]) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={["/entity"]}>
        <Routes>
          <Route path="/entity" element={<Browse entity={entity} items={items} />} />
          <Route path="/watch/:id" element={<WatchProbe />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("EntityMediaBrowse", () => {
  it("lists a relation-sequenced container as a poster grid in server order, each book queued alone", async () => {
    const sequenced = (id: string, sequence: string) => ({
      ...rows[id],
      credits: [{ ...credit("album-1", "Test Album", "container"), attributes: { sequence } }],
    });
    // The first book carries no sequence; the others still order the page.
    const byId: Record<string, GenericMediaInfo> = {
      t1: rows.t1,
      t2: sequenced("t2", "1.5"),
      t3: sequenced("t3", "2"),
    };
    vi.mocked(fetchMediaRow).mockImplementation(async (id) => byId[id] ?? null);
    vi.mocked(fetchMediaRows).mockResolvedValue(byId);
    renderBrowse(album, tracks);
    const grid = await screen.findByRole("list", { name: "Children" });
    expect(within(grid).getAllByRole("listitem")).toHaveLength(3);
    expect(screen.queryByRole("list", { name: "Tracks" })).not.toBeInTheDocument();
    // A card starts its own book alone: its one-item queue runs on to no next
    // book and ends an earlier Play all queue.
    fireEvent.click(within(grid).getAllByRole("button", { name: /^Play / })[0]);
    expect(screen.getByTestId("watch")).toHaveTextContent(/^\/watch\/t1\|t1:(audio)?$/);
  });

  it("groups a person's audio Media by credited role", async () => {
    const roled = (id: string, role: string) => ({
      ...rows[id],
      credits: [{ ...credit("person-a", "Test Artist", "person"), attributes: { role } }],
    });
    const byId: Record<string, GenericMediaInfo> = {
      t1: roled("t1", "author"),
      t2: roled("t2", "narrator, author"),
      t3: roled("t3", "narrator"),
    };
    vi.mocked(fetchMediaRow).mockImplementation(async (id) => byId[id] ?? null);
    vi.mocked(fetchMediaRows).mockResolvedValue(byId);
    renderBrowse(artist, tracks);
    const wrote = await screen.findByRole("list", { name: "Wrote" });
    expect(within(wrote).getAllByRole("listitem")).toHaveLength(2);
    const narrated = screen.getByRole("list", { name: "Narrated" });
    expect(within(narrated).getAllByRole("listitem")).toHaveLength(2);
    expect(screen.queryByRole("list", { name: "Top tracks" })).not.toBeInTheDocument();
  });

  it("lists an audio container's tracks in server order with runtime and differing credits", async () => {
    renderBrowse(album, tracks);
    const list = await screen.findByRole("list", { name: "Tracks" });
    const links = within(list).getAllByRole("link");
    expect(links.map((link) => link.textContent)).toEqual([
      "1Track One3:21",
      "2Track TwoTest Artist, Guest Artist1:35",
      "3Track Three",
    ]);
  });

  it("uses the fetched track credits for links in the row menu", async () => {
    renderBrowse(album, tracks);
    fireEvent.click(await screen.findByRole("button", { name: "More actions for Track One" }));
    expect(screen.getByRole("menuitem", { name: "Go to artist" })).toHaveAttribute(
      "href",
      "/entity/person-a",
    );
    expect(screen.getByRole("menuitem", { name: "Go to album" })).toHaveAttribute(
      "href",
      "/entity/album-1",
    );
  });

  it("plays from any track with the container's tracks as the queue", async () => {
    renderBrowse(album, tracks);
    fireEvent.click(await screen.findByRole("button", { name: "Play Track Two" }));
    expect(screen.getByTestId("watch")).toHaveTextContent("/watch/t2|t1:audio,t2:audio,t3:audio");
  });

  it("reads stored positions only for a container's track list", async () => {
    renderBrowse(album, tracks);
    await screen.findByRole("list", { name: "Tracks" });
    // The relation probe's own read passes no options.
    const options = () => vi.mocked(fetchMediaRows).mock.calls.map((call) => call[2]);
    expect(options()).toContainEqual({ positions: true });
    cleanup();
    vi.mocked(fetchMediaRows).mockClear();
    renderBrowse(artist, tracks);
    await screen.findByRole("list", { name: "Tracks" });
    expect(options()).toContainEqual({ positions: false });
    expect(options()).not.toContainEqual({ positions: true });
  });

  it("groups a container's tracks under a heading per stored sequence, playing on across groups", async () => {
    vi.mocked(fetchMediaRows).mockResolvedValue({
      t1: { ...rows.t1, sequence: 2, index: 1 },
      t2: { ...rows.t2, sequence: 1, index: 2 },
      t3: { ...rows.t3, sequence: 1, index: 1 },
    });
    renderBrowse(album, tracks);
    const first = await screen.findByRole("list", { name: "Disc 1" });
    expect(screen.getByRole("heading", { level: 3, name: "Disc 1" })).toBeInTheDocument();
    expect(
      within(first)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(["1Track Three", "2Track TwoTest Artist, Guest Artist1:35"]);
    const second = screen.getByRole("list", { name: "Disc 2" });
    expect(within(second).getByRole("link").textContent).toBe("1Track One3:21");
    expect(screen.queryByRole("list", { name: "Tracks" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Play Track One" }));
    expect(screen.getByTestId("watch")).toHaveTextContent("/watch/t1|t3:audio,t2:audio,t1:audio");
  });

  it("lists a person's plays-alone Media without roles as cards, each queued alone (CORE-3147)", async () => {
    const books = tracks.map((track) => ({ ...track, playsAlone: true }));
    renderBrowse(artist, books);
    const grid = await screen.findByRole("list", { name: "Appears in" });
    expect(within(grid).getAllByRole("listitem")).toHaveLength(3);
    expect(screen.queryByRole("list", { name: "Top tracks" })).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "All tracks" })).not.toBeInTheDocument();
    fireEvent.click(within(grid).getAllByRole("button", { name: /^Play / })[0]);
    expect(screen.getByTestId("watch")).toHaveTextContent(/^\/watch\/(t\d)\|\1:(audio)?$/);
  });

  it("keeps a rolled-up container card beside plays-alone Media, each queued alone (CORE-3147)", async () => {
    const items: SourceItem[] = [
      { ...tracks[0], playsAlone: true },
      { id: "box-1", kind: "entity", title: "Rolled Box" },
    ];
    renderBrowse(album, items);
    expect(await screen.findByRole("link", { name: /^Rolled Box/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Play Track One" }));
    expect(screen.getByTestId("watch")).toHaveTextContent(/^\/watch\/t1\|t1:(audio)?$/);
  });

  it("splits an audio person's page into top tracks and the containers it appears on", async () => {
    vi.mocked(fetchSourceItems).mockResolvedValueOnce([
      { id: "t3", kind: "media", title: "Track Three" },
    ]);
    renderBrowse(artist, tracks);
    const top = await screen.findByRole("list", { name: "Top tracks" });
    await vi.waitFor(() =>
      expect(within(top).getAllByRole("button", { name: /^Play / })[0]).toHaveAccessibleName(
        "Play Track Three",
      ),
    );
    expect(screen.getByRole("heading", { name: "Appears on" })).toBeInTheDocument();
    const appearsOnGrid = screen.getByRole("list", { name: "Appears on" });
    expect(within(appearsOnGrid).getByRole("link", { name: /^Test Mix/ })).toBeInTheDocument();
    expect(appearsOnGrid.querySelector(".bf-poster.bf-poster-square")).not.toBeNull();
    expect(appearsOnGrid.querySelector('[data-glyph="audio"]')).not.toBeNull();
    expect(appearsOnGrid.querySelector('[data-glyph="film"]')).toBeNull();
    expect(screen.queryByRole("link", { name: /^Test Album/ })).not.toBeInTheDocument();
    // Every track already shows in the top list, so there is no second list.
    expect(screen.queryByRole("list", { name: "All tracks" })).not.toBeInTheDocument();
  });

  it("renders Appears on artwork from container credit or track fallback and mirrors section count when Albums are counted", async () => {
    const countedArtist: EntityInfo = {
      ...artist,
      relatedEntities: [
        {
          kind: "record",
          archetype: "container",
          kindPluralDisplayName: { en: "Albums" },
          items: [{ id: "album-1", kind: "entity", title: "Test Album" }],
          sections: [{ value: "album", displayName: { en: "Albums" }, count: 1 }],
        },
      ],
    } as unknown as EntityInfo;
    const listedItems: SourceItem[] = [
      { id: "t1", kind: "media", title: "Track One" },
      { id: "t2", kind: "media", title: "Track Two" },
      { id: "t3", kind: "media", title: "Track Three", artworkSlots: { poster: "/art/track-3" } },
    ];
    vi.mocked(fetchMediaRows).mockResolvedValue({
      t1: rows.t1,
      t2: {
        ...rows.t2,
        credits: [
          credit("person-a", "Test Artist", "person"),
          { ...credit("album-mix", "Test Mix", "container"), artworkSlots: { poster: "/art/mix" } },
        ],
      },
      t3: {
        ...rows.t3,
        credits: [
          credit("person-a", "Test Artist", "person"),
          credit("album-comp", "Test Compilation", "container"),
        ],
      },
    });
    renderBrowse(countedArtist, listedItems);
    const appearsOnGrid = await screen.findByRole("list", { name: "Appears on" });
    const heading = screen.getByRole("heading", { name: "Appears on 2" });
    expect(heading.querySelector(".bf-section-count")).toHaveTextContent("2");
    const cards = within(appearsOnGrid).getAllByRole("listitem");
    expect(cards).toHaveLength(2);
    for (const card of cards) {
      expect(card.querySelector(".bf-poster.bf-poster-square")).not.toBeNull();
    }
    expect(cards[0].querySelector("img")).toHaveAttribute("src", "/art/mix?bucket=w320");
    expect(cards[1].querySelector("img")).toHaveAttribute("src", "/art/track-3?bucket=w320");
  });

  it("displays a person's top tracks in the same ranked order as the play queue", async () => {
    vi.mocked(fetchMediaRows).mockResolvedValue({
      t1: { ...rows.t1, sequence: 1, index: 1 },
      t2: { ...rows.t2, sequence: 1, index: 2 },
      t3: { ...rows.t3, sequence: 1, index: 8 },
    });
    vi.mocked(fetchSourceItems).mockResolvedValueOnce([tracks[2], tracks[0]]);
    renderBrowse(artist, tracks);
    const top = within(await screen.findByRole("list", { name: "Top tracks" }));
    expect(fetchSourceItems).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ kind: "most-played", entityID: artist.id, offset: 0 }),
      expect.any(AbortSignal),
    );
    await vi.waitFor(() =>
      expect(top.getAllByRole("link").map((link) => link.textContent)).toEqual([
        "1Track Three",
        "2Track One3:21",
        "3Track TwoTest Artist, Guest Artist1:35",
      ]),
    );

    const first = top.getAllByRole("button", { name: /^Play / })[0];
    expect(first).toHaveAccessibleName("Play Track Three");
    fireEvent.click(first);
    expect(screen.getByTestId("watch")).toHaveTextContent("/watch/t3|t3:audio,t1:audio,t2:audio");
  });

  it("asks the server for the person's own most-played tracks, not a profile-wide scan (CORE-2780)", async () => {
    vi.mocked(fetchSourceItems).mockResolvedValue([tracks[2]]);
    renderBrowse(artist, tracks);
    expect(await screen.findByRole("list", { name: "Top tracks" })).toBeInTheDocument();
    expect(
      vi
        .mocked(fetchSourceItems)
        .mock.calls.map(([{ kind, entityID, limit, offset }]) => [kind, entityID, limit, offset]),
    ).toEqual([["most-played", artist.id, 10, 0]]);
  });

  it("lists every track under the top tracks when the top list leaves some out (CORE-2362)", async () => {
    const many: SourceItem[] = Array.from({ length: 12 }, (_, index) => ({
      id: `m${index + 1}`,
      kind: "media",
      title: `Song ${index + 1}`,
    }));
    vi.mocked(fetchMediaRows).mockResolvedValue(
      Object.fromEntries(
        many.map((item, index) => [
          item.id,
          {
            id: item.id,
            title: item.title,
            favorited: false,
            mediaClass: "audio",
            sequence: 1,
            index: many.length - index,
            credits: [credit("person-a", "Test Artist", "person")],
          } as GenericMediaInfo,
        ]),
      ),
    );
    renderBrowse(artist, many);
    const all = await screen.findByRole("list", { name: "All tracks" });
    expect(
      within(all)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(many.map((item, index) => `${index + 1}${item.title}`));
    const plays = within(all).getAllByRole("button", { name: /^Play / });
    expect(plays).toHaveLength(12);
    expect(plays[11]).toHaveAccessibleName("Play Song 12");
    const top = screen.getByRole("list", { name: "Tracks" });
    expect(
      within(top)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(many.slice(0, 10).map((item, index) => `${index + 1}${item.title}`));
    expect(screen.queryByRole("heading", { name: "Top tracks" })).toBeNull();

    fireEvent.click(plays[11]);
    const watch = await screen.findByTestId("watch");
    expect(watch).toHaveTextContent("/watch/m12|");
    expect(watch).toHaveTextContent("m1:audio");
  });

  it("lists child rows when the listed Media is not audio", async () => {
    vi.mocked(fetchMediaRows).mockResolvedValue({
      ...rows,
      t2: { ...rows.t2, mediaClass: "video" } as GenericMediaInfo,
    });
    const { container } = renderBrowse(album, tracks);
    await vi.waitFor(() => expect(container.querySelector(".bf-children")).not.toBeNull());
    expect(screen.queryByRole("list", { name: "Tracks" })).not.toBeInTheDocument();
  });

  it("reads no rows for archetypes without a listening layout", () => {
    const { container } = renderBrowse({ ...album, archetype: undefined } as EntityInfo, tracks);
    expect(fetchMediaRows).not.toHaveBeenCalled();
    expect(container.querySelector(".bf-children")).not.toBeNull();
  });
});

describe("EntityMediaBrowse person filmography (CORE-2406)", () => {
  it("lists a person's video Media as cards, newest year first and undated last", () => {
    const actor: EntityInfo = {
      id: "person-v",
      kind: "person",
      title: "Lead",
      archetype: "person",
      fields: [],
    };
    renderBrowse(actor, [
      { id: "m-old", kind: "media", title: "Old Reel", year: 1999, mediaClass: "video" },
      { id: "m-undated", kind: "media", title: "Undated Reel", mediaClass: "video" },
      { id: "m-new", kind: "media", title: "New Reel", year: 2015, mediaClass: "video" },
    ]);
    const grid = screen.getByRole("list", { name: "Appears in" });
    const cards = within(grid).getAllByRole("listitem");
    expect(cards.map((card) => card.textContent)).toEqual([
      expect.stringContaining("New Reel"),
      expect.stringContaining("Old Reel"),
      expect.stringContaining("Undated Reel"),
    ]);
  });

  it("keeps each card's own title for items a container holds (CORE-2524)", () => {
    const actor: EntityInfo = {
      id: "person-v",
      kind: "person",
      title: "Lead",
      archetype: "person",
      fields: [],
    };
    renderBrowse(actor, [
      {
        id: "m-ep",
        kind: "media",
        title: "Pilot",
        year: 2020,
        mediaClass: "video",
        container: { id: "show-1", title: "Test Show" },
      },
    ]);
    const grid = screen.getByRole("list", { name: "Appears in" });
    expect(within(grid).getByRole("link", { name: /Pilot/ })).toBeInTheDocument();
    expect(within(grid).queryByText("Test Show")).toBeNull();
  });
});

describe("EntityMediaBrowse entity poster lists", () => {
  const genre: EntityInfo = {
    id: "genre-doc",
    kind: "genre",
    archetype: "category",
    title: "Documentary",
    fields: [],
  };

  it("routes 6+ non-audio entity items through EntityMasterDetailBrowse", () => {
    const shows: SourceItem[] = Array.from({ length: 6 }, (_, index) => ({
      id: `show-${index + 1}`,
      kind: "entity",
      title: `Show ${index + 1}`,
      year: 2020 + index,
    }));
    renderBrowse(genre, shows);

    expect(screen.getByRole("searchbox", { name: "Filter items" })).toBeInTheDocument();
    expect(screen.getByRole("complementary", { name: "Item details" })).toBeInTheDocument();
    expect(
      within(screen.getByRole("list", { name: "Children" })).getAllByRole("listitem"),
    ).toHaveLength(6);
  });

  it("keeps audio entity lists as a plain poster grid without master-detail toolbar", () => {
    const albums: SourceItem[] = Array.from({ length: 6 }, (_, index) => ({
      id: `album-${index + 1}`,
      kind: "entity",
      title: `Album ${index + 1}`,
      mediaClass: "audio",
    }));
    renderBrowse(genre, albums);

    expect(screen.queryByRole("searchbox", { name: "Filter items" })).toBeNull();
    expect(screen.queryByRole("complementary", { name: "Item details" })).toBeNull();
    expect(
      within(screen.getByRole("list", { name: "Children" })).getAllByRole("listitem"),
    ).toHaveLength(6);
  });
});

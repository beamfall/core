import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ComponentProps, Suspense, use } from "react";
import { MemoryRouter, Route, Routes, useParams, useSearchParams } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import * as directory from "@/lib/circleDirectory";
import { local, memberKey } from "@/lib/circleDirectory";
import * as manage from "@/lib/graphql/manage";
import type { MuteInfo } from "@/lib/graphql/types";
import * as viewer from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import * as actions from "../actions/SourceActions";
import type { CatalogIndex } from "../lib/catalogIndexes";
import { parseBrowseState } from "../lib/libraryBrowse";
import { combineIndexes, covered } from "../lib/sourceCatalog";
import { RequestedSearchParamsProvider } from "../lib/useRequestedSearchParams";
import { useLibraryViewPlan } from "./LibraryViews";
import { browseRows, MergedLibrary as Grid, useLibrarySelection } from "./MergedLibrary";

function MergedLibrary(props: Omit<ComponentProps<typeof Grid>, "selection">) {
  const [params] = useSearchParams();
  const selection = useLibrarySelection(
    props.members,
    props.tab,
    props.entitySection,
    props.indexed?.state,
    props.group ? (params.get("source") ?? "") : "",
  );
  return (
    <RequestedSearchParamsProvider>
      <Grid
        {...props}
        selection={selection}
        rows={[...props.rows, ...selection.hiddenLocal.map((hit) => [hit])]}
      />
    </RequestedSearchParamsProvider>
  );
}

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => null,
  useSession: () => ({
    session: { profileID: "viewer", revealed: false },
    manifest: {
      navigation: [{ id: "books", libraryID: "a", view: "layout", layoutID: "books" }],
      layouts: [
        {
          id: "books",
          sections: [{ title: { en: "All Books" }, kind: "shelf", source: { kind: "all-items" } }],
        },
      ],
    },
  }),
}));
vi.mock("../components/PosterSizeControl", () => ({ PosterSizeControl: () => null }));
afterEach(cleanup);
const members = [
  { source: local, id: "a", title: "Books", pluginID: "example" },
  { source: "Production", id: "b", title: "Books", pluginID: "example" },
];
const first = {
  source: local,
  libraryTitle: "Books",
  item: {
    id: "a1",
    title: "First",
    mediaClass: "audio",
    year: 2024,
    durationSeconds: 200,
    engagement: { positionSeconds: 20, durationSeconds: 200 },
  },
};
const second = {
  ...first,
  item: {
    id: "a2",
    title: "Second",
    mediaClass: "audio",
    year: 2020,
    durationSeconds: 300,
    engagement: { completed: true },
  },
};
function Page({
  index,
  rows = [[first], [second]],
  owners = members,
}: {
  index?: "loading" | "ready";
  rows?: ComponentProps<typeof Grid>["rows"];
  owners?: typeof members;
}) {
  const { pivot } = useParams();
  const [params] = useSearchParams();
  const indexed = index
    ? { ...combineIndexes(owners, []), state: parseBrowseState(params), jump: () => {} }
    : undefined;
  return (
    <MergedLibrary
      group="test"
      allLabel="All Books"
      title="Books"
      members={owners}
      indexed={indexed}
      rows={rows}
      tab={pivot ?? ""}
      mode="poster"
      chooseMode={() => {}}
      busy={index === "loading"}
      complete={index !== "loading"}
      canPlay={() => false}
      play={() => {}}
      itemKey={(h) => h.item.id}
      footer={null}
    />
  );
}
function open(path: string, page = <Page />) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/merged/test/:pivot?" element={page} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}
it("uses native navigation and shelves, then opens the unified grid via See all", () => {
  open("/merged/test");
  expect(screen.getByRole("link", { name: "Recommended" })).toHaveAttribute("aria-current", "page");
  expect(screen.getByRole("link", { name: "Categories" })).toBeInTheDocument();
  expect(screen.getByRole("link", { name: "Collections" })).toBeInTheDocument();
  expect(screen.queryByText("All servers")).toBeNull();
  const shelf = screen.getByRole("list", { name: "All Books" });
  expect(within(shelf).getAllByRole("link")).toHaveLength(2);
  expect(shelf.querySelector(".bf-poster-square .bf-card-progress")).not.toBeNull();
  expect(screen.getByRole("list", { name: "Continue Listening" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("link", { name: "See all All Books" }));
  expect(screen.getByRole("link", { name: "Library" })).toHaveAttribute("aria-current", "page");
  expect(screen.getByRole("searchbox", { name: "Search Books" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Filters" })).toBeInTheDocument();
  expect(screen.getByRole("list", { name: "Books" })).toHaveClass("bf-grid");
});
it("keeps a selected peer on links and excludes local indexes and disallowed play actions", () => {
  const source = memberKey(members[1]);
  open("/merged/test/all?" + new URLSearchParams({ source, q: "First" }));
  expect(screen.getByRole("link", { name: "Categories" })).toHaveAttribute(
    "href",
    "/merged/test/categories?" + new URLSearchParams({ source }),
  );
  const href = screen.getByRole("link", { name: /^First/ }).getAttribute("href")!;
  const params = new URL(href, "http://localhost").searchParams;
  expect(params.get("source")).toBe(source);
  expect(params.get("q")).toBe("First");
  expect(params.get("item")).toBe(first.item.id);
  expect(screen.queryByRole("button", { name: /Play First/ })).toBeNull();
});
it("waits for a complete index before suggesting that the viewer clear a filter", () => {
  open("/merged/test/all?q=First&watch=watched", <Page index="loading" rows={[]} />);
  expect(screen.queryByText(/No matches/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull();
});

it("widens an empty search without dropping its server, query or order", async () => {
  const source = memberKey(members[1]);
  const params = new URLSearchParams({ source, q: "First", watch: "watched", sort: "year" });
  open("/merged/test/all?" + params, <Page index="ready" rows={[]} />);
  expect(await screen.findByText("No matches for “First” with these filters.")).toBeInTheDocument();
  expect(screen.queryByText("No matching titles")).toBeNull();
  await userEvent.setup().click(screen.getByRole("button", { name: "Clear filters" }));
  expect(screen.getByRole("button", { name: "Filters" })).toHaveFocus();
  expect(await screen.findByText("No matches for “First” on Production.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull();
  expect(screen.getByRole("searchbox", { name: "Search Books" })).toHaveValue("First");
  expect(screen.getByRole("combobox", { name: "Source" })).toHaveTextContent("Production");
  expect(screen.getByRole("button", { name: "Sort by Year, Ascending" })).toBeInTheDocument();
});

it("keeps a blurred search when a filter is removed during the same slow navigation", async () => {
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => {
    finish = resolve;
  });
  const requested = vi.fn();
  let slow = true;
  function SlowRoute() {
    const [params] = useSearchParams();
    if (slow && params.has("q")) {
      requested(params.get("q"), params.get("watch"));
      use(pending);
    }
    return <output data-testid="url">{params.toString()}</output>;
  }
  const user = userEvent.setup();
  open(
    "/merged/test/all?view=media&watch=watched",
    <Suspense>
      <Page index="ready" />
      <SlowRoute />
    </Suspense>,
  );
  const field = screen.getByRole("searchbox", { name: "Search Books" });
  await user.type(field, "First");
  await act(async () => {
    field.blur();
  });
  expect(requested).toHaveBeenCalledWith("First", "watched");
  await act(async () => {
    fireEvent.click(screen.getByRole("button", { name: "Remove filter: Watched" }));
  });
  await act(async () => {
    slow = false;
    finish();
    await pending;
  });
  await waitFor(() => expect(screen.getByTestId("url")).not.toHaveTextContent("watch="));
  const params = new URLSearchParams(screen.getByTestId("url").textContent ?? "");
  expect(params.get("q")).toBe("First");
  expect(params.get("view")).toBe("media");
  expect(screen.getByRole("searchbox", { name: "Search Books" })).toHaveValue("First");
});

it("waits for linked watch history and lets the viewer retry it without clearing filters", async () => {
  const linked = {
    ...first,
    source: "Production",
    item: { ...first.item, libraryID: "b" },
  };
  const owners = [{ ...members[1], pluginID: "audiobook" }];
  function LinkedPage() {
    actions.usePersonal("audiobook", [linked]);
    return <Page index="ready" owners={owners} rows={[[linked]]} />;
  }

  let finish!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  const read = vi
    .fn()
    .mockReturnValueOnce(pending)
    .mockResolvedValueOnce(Response.json([{ watched: true }]));
  vi.stubGlobal("fetch", read);
  try {
    open(
      "/merged/test/all?view=media&q=First&watch=watched",
      <actions.SourceActions>
        <LinkedPage />
      </actions.SourceActions>,
    );
    await waitFor(() => expect(read).toHaveBeenCalledWith("/circles/personal", expect.anything()));
    const grid = screen.getByRole("list", { name: "Books" });
    expect(grid).toHaveAttribute("aria-busy", "true");
    expect(screen.queryByText("0 items")).toBeNull();
    expect(screen.queryByText(/No matches/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Clear filters" })).toBeNull();
    finish(new Response(null, { status: 503 }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not load your activity for some titles.",
    );
    const retry = screen.getByRole("button", { name: "Try again" });
    expect(grid).toHaveAttribute("aria-busy", "false");
    expect(screen.queryByText(/No matches/)).toBeNull();
    expect(screen.queryByText("0 items")).toBeNull();
    await userEvent.click(retry);
    expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
    expect(screen.getByRole("searchbox", { name: "Search Books" })).toHaveValue("First");
    expect(screen.getByRole("button", { name: "Remove filter: Watched" })).toBeInTheDocument();
    expect(read).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).toBeNull();
  } finally {
    finish(Response.json([{}]));
    vi.unstubAllGlobals();
  }
});

it.each([true, false])(
  "waits for Favorites and keeps search and server when widening (favorite: %s)",
  async (favorite) => {
    const user = userEvent.setup();
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const personal = vi.spyOn(actions, "usePersonal").mockReturnValue({
      get: () => ({}),
      lists: [],
      load: vi.fn(),
      retry: vi.fn(),
      update: vi.fn(),
      pending: () => false,
      failed: () => false,
    });
    const lists = vi.spyOn(manage, "fetchCollections").mockResolvedValue([]);
    const feed = vi
      .spyOn(viewer, "fetchSourceItems")
      .mockImplementation(async ({ kind, libraryID }) => {
        if (kind !== "favorites" || libraryID !== "a") return [];
        await pending;
        return favorite ? [{ ...first.item, kind: "media", libraryID }] : [];
      });
    try {
      const params = new URLSearchParams({
        source: memberKey(members[0]),
        q: "First",
        sort: "year",
      });
      open("/merged/test/all?" + params, <Page index="ready" rows={[[first]]} />);
      expect(screen.getByRole("link", { name: /^First/ })).toBeInTheDocument();
      await user.click(screen.getByRole("combobox", { name: "My library" }));
      await user.click(await screen.findByRole("option", { name: "Favorites" }));
      expect(feed).toHaveBeenCalledWith(
        expect.objectContaining({ kind: "favorites", libraryID: "a" }),
        expect.any(AbortSignal),
      );
      expect(screen.queryByRole("link", { name: /^First/ })).toBeNull();
      const grid = screen.getByRole("list", { name: "Books" });
      expect(grid).toHaveAttribute("aria-busy", "true");
      expect(screen.queryByText(/Nothing in this library matches/)).toBeNull();
      expect(screen.queryByText("0 items")).toBeNull();
      finish();
      if (!favorite) {
        expect(
          await screen.findByText("No matches for “First” with these filters."),
        ).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Clear filters" }));
        expect(screen.getByRole("combobox", { name: "My library" })).toHaveTextContent("Any");
        expect(screen.getByRole("combobox", { name: "Source" })).toHaveTextContent("Books");
        expect(screen.getByRole("button", { name: "Sort by Year, Ascending" })).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Filters" })).toHaveFocus();
      }
      expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
      expect(grid).toHaveAttribute("aria-busy", "false");
      expect(screen.getByRole("searchbox", { name: "Search Books" })).toHaveValue("First");
    } finally {
      finish();
      feed.mockRestore();
      lists.mockRestore();
      personal.mockRestore();
    }
  },
);

it("sorts without mutating source groups or changing the preferred copy", () => {
  const rows = [[first], [second]];
  expect(browseRows(rows, new URLSearchParams("sort=year")).items).toEqual([[second], [first]]);
  expect(browseRows(rows, new URLSearchParams("sort=duration&direction=desc")).items[0][0]).toBe(
    second,
  );
  expect(browseRows(rows, new URLSearchParams("watch=in-progress")).items).toEqual([[first]]);
  expect(browseRows(rows, new URLSearchParams("watch=watched")).items).toEqual([[second]]);
  expect(rows[0][0]).toBe(first);
});

it("keeps the source restriction while switching between native browse views", () => {
  const views = ["Artists", "Albums"].map((id) => ({
    id,
    title: { en: id },
    kind: "shelf",
    artworkSlot: "poster",
    source: { kind: "entity-items", entityKind: id },
  }));
  function Harness() {
    const [params, setParams] = useSearchParams();
    const { view, switcher } = useLibraryViewPlan(
      views.map((v) => ({ kind: v.id, label: v.title })),
      undefined,
      params.get("view"),
      (view) => setParams({ source: params.get("source")!, view }),
    );
    return (
      <>
        <output data-testid="route">{params.toString()}</output>
        <MergedLibrary
          switcher={switcher}
          view={view?.id}
          group="test"
          title="Music"
          members={members}
          rows={[]}
          tab="all"
          mode="poster"
          chooseMode={() => {}}
          busy={false}
          complete
          canPlay={() => false}
          play={() => {}}
          itemKey={(h) => h.item.id}
          footer={null}
        />
      </>
    );
  }
  const source = memberKey(members[1]);
  render(
    <I18nProvider>
      <MemoryRouter
        initialEntries={["/merged/test/all?" + new URLSearchParams({ source, part: "old" })]}
      >
        <Harness />
      </MemoryRouter>
    </I18nProvider>,
  );
  for (const label of ["Albums", "Artists", "Folders"]) {
    fireEvent.click(screen.getByRole("button", { name: label }));
    const params = new URLSearchParams(screen.getByTestId("route").textContent ?? "");
    expect(params.get("view")).toBe(label === "Folders" ? "folders" : label);
    expect(params.get("source")).toBe(source);
    expect(params.has("part")).toBe(false);
  }
});

it.each(["Favorites", "Watchlist", "Road trip", "Hidden items"])(
  "includes Core membership in %s for the grid and Play All",
  async (label) => {
    const user = userEvent.setup();
    const playList = vi.fn();
    const remote = {
      ...second,
      source: "Production",
      item: { ...second.item, id: "remote", title: "Linked" },
    };
    const copies = label === "Hidden items" ? [second, remote] : [first, second, remote];
    const mutes = vi
      .spyOn(viewer, "fetchMutes")
      .mockResolvedValue([
        { kind: "media", targetID: first.item.id, includeDescendants: false, mutedAt: "now" },
      ]);
    const media = vi
      .spyOn(viewer, "fetchMedia")
      .mockResolvedValue({ ...first.item, libraryID: "a", favorited: false });
    const get = (copy: { source: string }) =>
      copy.source === local
        ? {}
        : {
            favorite: true,
            watchlisted: true,
            lists: ["Road trip"],
            hidden: label === "Hidden items",
          };
    const store = vi.spyOn(actions, "usePersonal").mockReturnValue({
      get,
      lists: [],
      load: vi.fn(),
      retry: vi.fn(),
      update: vi.fn(),
      pending: () => false,
      failed: () => false,
    });
    const items = vi
      .spyOn(viewer, "fetchSourceItems")
      .mockImplementation(async ({ kind, libraryID }) =>
        libraryID === "a" && kind === (label === "Favorites" ? "favorites" : "watchlist")
          ? [{ ...first.item, kind: "media", libraryID }]
          : [],
      );
    const lists = vi.spyOn(manage, "fetchCollections").mockResolvedValue([
      {
        id: "l",
        libraryID: "a",
        name: "Road trip",
        memberCount: 1,
        sortOrder: 0,
        members: [{ mediaID: "a1", sortOrder: 0 }],
      },
    ]);
    try {
      render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/merged/test/all"]}>
            <MergedLibrary
              group="test"
              title="Books"
              members={members.map((m) => ({ ...m, pluginID: "audiobook" }))}
              rows={copies.map((c) => [c])}
              tab="all"
              mode="poster"
              chooseMode={() => {}}
              busy={false}
              complete
              canPlay={() => true}
              play={() => {}}
              playList={playList}
              itemKey={(h) => h.item.id}
              footer={null}
            />
          </MemoryRouter>
        </I18nProvider>,
      );
      await user.click(screen.getByRole("combobox", { name: "My library" }));
      await user.click(await screen.findByRole("option", { name: label }));
      await waitFor(() => expect(screen.queryByRole("link", { name: /^Second/ })).toBeNull());
      expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
      expect(screen.getByRole("link", { name: /^Linked/ })).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: /^play all$/i }));
      expect(
        (await playList.mock.calls[0][1](copies, new AbortController().signal)).map(
          (c: typeof first) => c.item.id,
        ),
      ).toEqual(label === "Hidden items" ? ["remote", "a1"] : ["a1", "remote"]);
    } finally {
      store.mockRestore();
      items.mockRestore();
      mutes.mockRestore();
      media.mockRestore();
      lists.mockRestore();
    }
  },
);

it.each([
  ["the landing page", "", "", false],
  ["the landing page's shelves", "", "", true],
  ["a shelf", "", "?shelf=recent", true],
  ["the full list", "all", "", false],
  ["a category", "categories", "?bucket=drama", false],
] as const)(
  "offers another try when matching linked titles fails on %s",
  async (_, tab, search, shelved) => {
    const user = userEvent.setup();
    const id = "media-sha256-0123456789abcdef";
    const linked = {
      ...first,
      source: "Production",
      item: { ...first.item, libraryID: "b", id, engagement: undefined },
    };
    const card = { ...first.item, id, kind: "media", libraryID: "a" };
    const owners = members.map((m) => ({ ...m, pluginID: "audiobook" }));
    const section = {
      id: "recent",
      kind: "shelf",
      title: { en: "Recent" },
      source: { kind: "recent" },
      artworkSlot: "poster",
    };
    let fail = (_: Error) => {};
    const spies = [
      vi.spyOn(actions, "usePersonal").mockReturnValue({
        get: () => ({}),
        lists: [],
        load: vi.fn(),
        retry: vi.fn(),
        update: vi.fn(),
        pending: () => false,
        failed: () => false,
      }),
      vi.spyOn(manage, "fetchCollections").mockResolvedValue([]),
      vi.spyOn(api, "graphql").mockResolvedValue({ m0: card }),
      vi
        .spyOn(viewer, "fetchMutes")
        .mockReturnValueOnce(
          new Promise((_, reject) => {
            fail = reject;
          }),
        )
        .mockResolvedValue([]),
      vi.spyOn(viewer, "fetchSourceItems").mockResolvedValue([card]),
      vi
        .spyOn(directory, "useDirectory")
        .mockReturnValue({ members: owners } as ReturnType<typeof directory.useDirectory>),
    ];
    try {
      render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/shared/Production/b" + (tab && "/" + tab) + search]}>
            <MergedLibrary
              title="Books"
              members={[owners[1]]}
              rows={[[linked]]}
              shelves={shelved ? [{ section, rows: [[linked]] }] : undefined}
              tab={tab}
              catalog={
                tab === "categories"
                  ? ({
                      choices: [],
                      selected: { key: "drama", name: "Drama" },
                      pending: false,
                      failed: [],
                      retry: () => {},
                    } as unknown as CatalogIndex)
                  : undefined
              }
              mode="poster"
              chooseMode={() => {}}
              busy={false}
              complete
              canPlay={() => true}
              play={() => {}}
              itemKey={(h) => h.item.id}
              footer={null}
            />
          </MemoryRouter>
        </I18nProvider>,
      );
      // Nor is it an empty result while the match is still on its way.
      expect(screen.queryByText("No matching titles")).toBeNull();
      act(() => fail(Error("offline")));
      const again = await screen.findByRole("button", { name: "Try again" });
      expect(screen.queryByRole("link", { name: /^First/ })).toBeNull();
      expect(screen.queryByText("No matching titles")).toBeNull();
      await user.click(again);
      expect((await screen.findAllByRole("link", { name: /^First/ })).length).toBeGreaterThan(0);
      expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    } finally {
      for (const spy of spies) spy.mockRestore();
    }
  },
);

it("offers one try again when linked titles and hidden items both fail", async () => {
  const user = userEvent.setup();
  const id = "media-sha256-0123456789abcdef";
  const linked = {
    ...first,
    source: "Production",
    item: { ...first.item, libraryID: "b", id, engagement: undefined },
  };
  const card = { ...first.item, id, kind: "media", libraryID: "a" };
  const owners = members.map((m) => ({ ...m, pluginID: "audiobook" }));
  const mutes = vi.spyOn(viewer, "fetchMutes").mockRejectedValue(Error("offline"));
  const spies = [
    mutes,
    vi.spyOn(actions, "usePersonal").mockReturnValue({
      get: () => ({}),
      lists: [],
      load: vi.fn(),
      retry: vi.fn(),
      update: vi.fn(),
      pending: () => false,
      failed: () => false,
    }),
    vi.spyOn(manage, "fetchCollections").mockResolvedValue([]),
    vi.spyOn(api, "graphql").mockResolvedValue({ m0: card }),
    vi.spyOn(viewer, "fetchSourceItems").mockResolvedValue([card]),
    vi.spyOn(viewer, "fetchMedia").mockResolvedValue({ ...card, favorited: false }),
    vi
      .spyOn(directory, "useDirectory")
      .mockReturnValue({ members: owners } as ReturnType<typeof directory.useDirectory>),
  ];
  try {
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/shared/Production/b/all"]}>
          <MergedLibrary
            title="Books"
            members={[owners[1]]}
            rows={[[linked]]}
            tab="all"
            mode="poster"
            chooseMode={() => {}}
            busy={false}
            complete
            canPlay={() => true}
            play={() => {}}
            itemKey={(h) => h.item.id}
            footer={null}
          />
        </MemoryRouter>
      </I18nProvider>,
    );
    await screen.findByRole("button", { name: "Try again" });
    await user.click(screen.getByRole("combobox", { name: "My library" }));
    const before = mutes.mock.calls.length;
    await user.click(await screen.findByRole("option", { name: "Hidden items" }));
    await waitFor(() => expect(mutes.mock.calls.length).toBeGreaterThan(before));
    // Both reads have failed by now, and one button covers them.
    await act(async () => {});
    mutes.mockResolvedValue([
      { kind: "media", targetID: id, includeDescendants: false, mutedAt: "now" },
    ]);
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  } finally {
    for (const spy of spies) spy.mockRestore();
  }
});

it.each(["", "&q=First", "recommended", "&shelf=recent"])(
  "applies native mutes and membership to linked results %s",
  async (search) => {
    const user = userEvent.setup();
    const id = "media-sha256-0123456789abcdef";
    const shelf = search === "recommended" || search.includes("shelf");
    const linked = {
      ...first,
      source: "Production",
      item: { ...first.item, libraryID: "b", id, engagement: undefined },
    };
    const other = {
      ...second,
      source: "Production",
      item: { ...second.item, libraryID: "b", id: "unmatched", engagement: undefined },
    };
    const card = { ...first.item, id, kind: "media", libraryID: "a" };
    const owners = members.map((m) => ({ ...m, pluginID: "audiobook" }));
    const dir = directory.useDirectory;
    const store = vi.spyOn(actions, "usePersonal").mockReturnValue({
      get: () => ({}),
      lists: [],
      load: vi.fn(),
      retry: vi.fn(),
      update: vi.fn(),
      pending: () => false,
      failed: () => false,
    });
    const read = vi.spyOn(api, "graphql").mockResolvedValue({ m0: card });
    const mutes = vi
      .spyOn(viewer, "fetchMutes")
      .mockResolvedValue([
        { kind: "media", targetID: id, includeDescendants: false, mutedAt: "now" },
      ]);
    const media = vi.spyOn(viewer, "fetchMedia").mockResolvedValue({ ...card, favorited: false });
    const feed = vi.spyOn(viewer, "fetchSourceItems").mockResolvedValue([card]);
    const lists = vi.spyOn(manage, "fetchCollections").mockResolvedValue([]);
    const override = vi
      .spyOn(directory, "useDirectory")
      .mockReturnValue({ members: owners } as ReturnType<typeof dir>);
    try {
      render(
        <I18nProvider initialLocale="en">
          <MemoryRouter
            initialEntries={[
              shelf
                ? "/shared/Production/b?" + search
                : "/shared/Production/b/all?watch=in-progress" + search,
            ]}
          >
            <MergedLibrary
              title="Books"
              members={[owners[1]]}
              rows={[[linked], [other]]}
              shelves={
                shelf
                  ? [
                      {
                        section: {
                          id: "recent",
                          kind: "shelf",
                          title: { en: "Recent" },
                          source: { kind: "recent" },
                          artworkSlot: "poster",
                        },
                        rows: [[linked], [other]],
                      },
                    ]
                  : undefined
              }
              tab={shelf ? "" : "all"}
              mode="poster"
              chooseMode={() => {}}
              busy={false}
              complete
              canPlay={() => true}
              play={() => {}}
              itemKey={(h) => h.item.id}
              footer={null}
            />
          </MemoryRouter>
        </I18nProvider>,
      );
      await waitFor(() => expect(mutes).toHaveBeenCalled());
      if (shelf) {
        expect(await screen.findByRole("link", { name: /^Second/ })).toBeInTheDocument();
        expect(screen.queryByRole("link", { name: /^First/ })).toBeNull();
        return;
      }
      if (search) expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
      else expect(screen.queryByRole("link", { name: /^First/ })).toBeNull();
      expect(screen.queryByRole("link", { name: /^Second/ })).toBeNull();
      await user.click(screen.getByRole("combobox", { name: "My library" }));
      await user.click(await screen.findByRole("option", { name: "Favorites" }));
      await waitFor(() =>
        expect(feed).toHaveBeenCalledWith(
          expect.objectContaining({ kind: "favorites", libraryID: "a" }),
          expect.any(AbortSignal),
        ),
      );
      expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
      await user.click(screen.getByRole("combobox", { name: "My library" }));
      await user.click(await screen.findByRole("option", { name: "Hidden items" }));
      await waitFor(() => expect(mutes).toHaveBeenCalled());
      expect(await screen.findByRole("link", { name: /^First/ })).toBeInTheDocument();
      expect(screen.queryByRole("link", { name: /^Second/ })).toBeNull();
    } finally {
      override.mockRestore();
      media.mockRestore();
      mutes.mockRestore();
      lists.mockRestore();
      feed.mockRestore();
      read.mockRestore();
      store.mockRestore();
    }
  },
);

const direct = { kind: "entity", targetID: "series", includeDescendants: false, mutedAt: "now" };
const broad = { ...direct, includeDescendants: true };
const onMedia = { ...direct, kind: "media", targetID: "media-sha256-0123456789abcdef" };
const tagged = { ...broad, kind: "tag", targetID: "tag" };
const others = (n: number) => Array.from({ length: n }, (_, i) => "other-" + i);
it.each([
  ["hides a direct container mute", [direct], { favorites: ["self"] }, false],
  ["hides a broad mute", [broad], {}, false],
  ["keeps a favorite under a broad mute", [broad], { favorites: ["self"] }, true],
  ["keeps a started item under a broad mute", [broad], { started: ["self"] }, true],
  ["keeps a favorite past the first page", [broad], { favorites: [...others(200), "self"] }, true],
  ["hides a broad mute beside another favorite", [broad], { favorites: others(1) }, false],
  ["keeps a favorite beside a direct mute", [broad, direct], { favorites: ["self"] }, true],
  ["hides a media mute despite a favorite", [broad, onMedia], { favorites: ["self"] }, false],
  ["hides an artist mute", [{ ...broad, targetID: "artist" }], {}, false],
  ["hides a tag mute", [tagged], {}, false],
  ["keeps a favorite under a tag mute", [tagged], { favorites: ["self"] }, true],
  ["hides a tag mute without personal state", [tagged], {}, false, "karaoke"],
  ["hides a media mute without personal state", [onMedia], {}, false, "karaoke"],
] as [string, MuteInfo[], { favorites?: string[]; started?: string[] }, boolean, string?][])(
  "%s on linked results and Play All",
  async (_, targets, feeds, visible, pluginID = "audiobook") => {
    const id = "media-sha256-0123456789abcdef";
    const linked = {
      ...first,
      source: "Production",
      item: { ...first.item, libraryID: "b", id, engagement: undefined },
    };
    const other = {
      ...second,
      source: "Production",
      item: { ...second.item, libraryID: "b", id: "unmatched", engagement: undefined },
    };
    const card = { ...first.item, id, kind: "media", libraryID: "a", muted: true };
    const owners = members.map((m) => ({ ...m, pluginID }));
    const playList = vi.fn();
    const spies = [
      vi.spyOn(actions, "usePersonal").mockReturnValue(
        covered(pluginID)
          ? {
              get: () => ({}),
              lists: [],
              load: vi.fn(),
              retry: vi.fn(),
              update: vi.fn(),
              pending: () => false,
              failed: () => false,
            }
          : undefined,
      ),
      vi.spyOn(api, "graphql").mockResolvedValue({ m0: card }),
      vi.spyOn(viewer, "fetchMutes").mockResolvedValue(targets),
      // The server leaves whatever a mute still hides out of these feeds.
      vi
        .spyOn(viewer, "fetchSourceItems")
        .mockImplementation(async ({ kind, value, libraryID, offset = 0, limit = 200 }) => {
          expect(libraryID).toBe("a");
          if (kind === "all-items") return [card];
          if (kind === "resume-progress") expect(value).toBe("in-progress");
          const listed = (kind === "favorites" ? feeds.favorites : feeds.started) ?? [];
          return listed
            .slice(offset, offset + limit)
            .map((it) => (it === "self" ? card : { ...card, id: it }));
        }),
      vi.spyOn(manage, "fetchCollections").mockResolvedValue([]),
      vi
        .spyOn(directory, "useDirectory")
        .mockReturnValue({ members: owners } as ReturnType<typeof directory.useDirectory>),
    ];
    try {
      render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/shared/Production/b/all"]}>
            <MergedLibrary
              title="Books"
              members={[owners[1]]}
              rows={[[linked], [other]]}
              tab="all"
              mode="poster"
              chooseMode={() => {}}
              busy={false}
              complete
              canPlay={() => true}
              play={() => {}}
              playList={playList}
              itemKey={(h) => h.item.id}
              footer={null}
            />
          </MemoryRouter>
        </I18nProvider>,
      );
      expect(await screen.findByRole("link", { name: /^Second/ })).toBeInTheDocument();
      const link = screen.queryByRole("link", { name: /^First/ });
      if (visible) expect(link).toBeInTheDocument();
      else expect(link).toBeNull();
      await userEvent.click(screen.getByRole("button", { name: /^play all$/i }));
      const queued = await playList.mock.calls[0][1]([linked, other], new AbortController().signal);
      expect(queued.map((c: typeof first) => c.item.id)).toEqual(
        visible ? [id, "unmatched"] : ["unmatched"],
      );
    } finally {
      for (const spy of spies) spy.mockRestore();
    }
  },
);

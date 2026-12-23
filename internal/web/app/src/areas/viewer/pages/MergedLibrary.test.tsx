import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { MemoryRouter, Route, Routes, useParams, useSearchParams } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import * as directory from "@/lib/circleDirectory";
import { local, memberKey } from "@/lib/circleDirectory";
import * as manage from "@/lib/graphql/manage";
import * as viewer from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import * as actions from "../actions/SourceActions";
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
    <Grid
      {...props}
      selection={selection}
      rows={[...props.rows, ...selection.hiddenLocal.map((hit) => [hit])]}
    />
  );
}

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => null,
  useSession: () => ({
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
function Page() {
  const { pivot } = useParams();
  return (
    <MergedLibrary
      group="test"
      allLabel="All Books"
      title="Books"
      members={members}
      rows={[[first], [second]]}
      tab={pivot ?? ""}
      mode="poster"
      chooseMode={() => {}}
      busy={false}
      complete
      canPlay={() => false}
      play={() => {}}
      itemKey={(h) => h.item.id}
      footer={null}
    />
  );
}
function open(path: string) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/merged/test/:pivot?" element={<Page />} />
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

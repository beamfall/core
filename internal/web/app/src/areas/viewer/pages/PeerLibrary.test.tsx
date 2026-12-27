import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactNode, Suspense, use } from "react";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router";
import { afterEach, expect, it, onTestFinished, vi } from "vitest";
import * as directory from "@/lib/circleDirectory";
import * as manage from "@/lib/graphql/manage";
import * as viewer from "@/lib/graphql/viewer";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import { notifyEngagementChanged } from "../actions/engagementSync";
import * as actions from "../actions/SourceActions";
import { registerDockedTransport } from "../lib/dockedTransport";
import * as browse from "../lib/libraryBrowse";
import { entryKey } from "../lib/sourcePlayback";
import * as sourceQueue from "../player/SourceQueue";
import * as detail from "./MediaDetailPage";
import { SharedTracks } from "./MergedLibrary";
import { SharedLibraryPage } from "./SharedLibraryPage";

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => null,
  useSession: () => ({
    manifest: {
      layouts: [
        {
          id: "layout-special",
          sections: [
            {
              id: "other",
              kind: "grid",
              title: "Local override",
              source: { kind: "entity-items", entityKind: "different" },
            },
          ],
        },
      ],
    },
  }),
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => children,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("./CirclesPage", () => ({
  Avatar: () => null,
  avatarKey: (source: string) => "circles.avatar." + source,
  CircleCover: () => null,
  Player: ({
    choice,
    startAt,
  }: {
    choice: { source: string; item: { id: string } };
    startAt?: number;
  }) => (
    <output data-start={startAt}>
      {choice.source}/{choice.item.id}
    </output>
  ),
}));
vi.mock("@/lib/graphql/viewer", async (original) => ({
  ...(await original<typeof import("@/lib/graphql/viewer")>()),
  fetchSourceItems: vi.fn(),
}));
vi.mock("@/lib/circleDirectory", async (original) => {
  const actual = await original<typeof import("@/lib/circleDirectory")>();
  const members = [
    {
      source: "Production",
      id: "films",
      title: "Films",
      pluginID: "filmtv",
      mode: "direct",
      indexed: true,
      sections: [
        {
          id: "shows",
          kind: "grid",
          title: "Shows",
          artworkSlot: "poster",
          source: { kind: "entity-items", entityKind: "show" },
        },
      ],
    },
    { source: "Production", id: "a", title: "Library A", pluginID: "demo", mode: "direct" },
    { source: "Production", id: "songs", title: "Music", pluginID: "music", mode: "browse" },
    {
      source: "Production",
      id: "special",
      title: "Demo",
      pluginID: "special",
      mode: "browse",
      sections: [
        {
          id: "groups",
          kind: "grid",
          title: "Creators",
          artworkSlot: "poster",
          source: { kind: "entity-items", entityKind: "creator" },
        },
        {
          id: "works",
          kind: "shelf",
          title: "Works",
          artworkSlot: "poster",
          source: { kind: "all-items" },
        },
      ],
    },
    { source: actual.local, id: "b", title: "Library B", pluginID: "demo" },
  ];
  return {
    ...actual,
    useDirectory: () => ({
      bindings: [
        {
          id: "all",
          name: "All",
          plugin: "demo",
          keys: members.filter((m) => m.pluginID === "demo").map(actual.memberKey),
        },
      ],
      members,
      offline: [],
      loading: false,
    }),
  };
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
function openLibrary(mode: string, merged = false, route?: string, laterCopy = false) {
  const read = vi.fn(async (url: string) => {
    const offset = new URL(url, "http://localhost").searchParams.get("offset");
    return Response.json({
      libraries: { a: { id: "a", title: "Library A", pluginID: "demo", mode } },
      more: offset === "0",
      items: [
        {
          title: offset === "0" ? "First" : "Later",
          id:
            merged && (!laterCopy || offset !== "0")
              ? "media-sha256-same"
              : offset === "0"
                ? "one"
                : "two",
          libraryID: "a",
          year: 2025,
          mediaClass: "video",
        },
        { title: "Wrong library", libraryID: "b", id: "other" },
      ],
    });
  });
  vi.stubGlobal("fetch", read);
  renderLibrary(route ?? (merged ? "/merged/all/all" : "/shared/Production/a/all"));
  return read;
}
function renderLibrary(route: string) {
  render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[route]}>
        <Routes>
          <Route path="/merged/:group/:pivot?" element={<SharedLibraryPage />} />
          <Route path="/shared/:source/:library/:pivot?" element={<SharedLibraryPage />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}
it("opens later-page details and dispatches play only to the chosen peer", async () => {
  const read = openLibrary("direct");
  await screen.findByRole("link", { name: "First" });
  expect(screen.queryByText("Wrong library")).toBeNull();
  expect(screen.getByRole("group", { name: "Poster size" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /Load more/i }));
  fireEvent.click(await screen.findByRole("link", { name: "Later" }));
  expect(screen.getByRole("heading", { name: "Later" })).toBeVisible();
  expect(screen.queryByText("Production/two")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Play Later from Production" }));
  expect(screen.getByText("Production/two")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByRole("link", { name: "Later" })).toBeVisible();
  expect(read.mock.calls.map(([url]) => url)).toEqual([
    "/circles/catalog?library=a&q=&offset=0",
    "/circles/catalog?library=a&q=&offset=36",
  ]);
});
it.each(["browse", "unknown"])("keeps %s results readable without play controls", async (mode) => {
  openLibrary(mode);
  const link = await screen.findByRole("link", { name: "First" });
  expect(screen.queryByRole("button", { name: /^Play/ })).toBeNull();
  fireEvent.click(link);
  expect(screen.getByText(/Browse only/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Play Later from Production" })).toBeNull();
});

it.each(["direct", "browse"])(
  "shares one detail view and keeps each source permission (%s)",
  async (mode) => {
    vi.mocked(fetchSourceItems).mockResolvedValue([
      {
        kind: "media",
        id: "media-sha256-same",
        title: "First",
        libraryID: "b",
        mediaClass: "video",
      },
    ]);
    openLibrary(mode, true);
    const card = await screen.findByRole("link", { name: "First" });
    expect(screen.getAllByRole("link", { name: "First" })).toHaveLength(1);
    fireEvent.click(card);
    expect(screen.getAllByRole("heading", { name: "First" })).toHaveLength(1);
    const local = await screen.findByRole("button", { name: /Play First from Development/ });
    const peer = await screen.findByRole("button", { name: /Production/ });
    if (mode === "direct") {
      fireEvent.click(peer);
      expect(screen.getByText("Production/media-sha256-same")).toBeVisible();
    } else {
      expect(peer).toBeDisabled();
    }
    fireEvent.click(local);
    expect(screen.getByText("Development/media-sha256-same")).toBeVisible();
    expect(screen.queryByText("Production/media-sha256-same")).toBeNull();
  },
);

it("finds a playable peer copy on a later page without a second detail", async () => {
  vi.mocked(fetchSourceItems).mockResolvedValue([
    { kind: "media", id: "media-sha256-same", title: "Same", libraryID: "b", mediaClass: "video" },
  ]);
  openLibrary("direct", true, undefined, true);
  fireEvent.click(await screen.findByRole("link", { name: "Same" }));
  const peer = await screen.findByRole("button", { name: /Play .* from Production/ });
  expect(screen.getAllByRole("heading")).toHaveLength(1);
  fireEvent.click(peer);
  expect(screen.getByText("Production/media-sha256-same")).toBeVisible();
});
it("keeps a filtered search scoped through detail navigation", async () => {
  vi.mocked(fetchSourceItems).mockClear();
  const source = JSON.stringify(["production", "a"]);
  openLibrary("direct", true, "/merged/all?" + new URLSearchParams({ source, q: "First" }));
  const link = await screen.findByRole("link", { name: "First" });
  expect(new URL((link as HTMLAnchorElement).href).searchParams.get("source")).toBe(source);
  fireEvent.click(link);
  fireEvent.click(screen.getByRole("button", { name: "Back" }));
  expect(vi.mocked(fetchSourceItems)).not.toHaveBeenCalled();
});
it("does not send a missing member's search to remaining servers", async () => {
  vi.mocked(fetchSourceItems).mockClear();
  const read = openLibrary("direct", true, "/merged/all?source=missing&q=private");
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("status")).toBeNull();
  expect(read).not.toHaveBeenCalled();
  expect(vi.mocked(fetchSourceItems)).not.toHaveBeenCalled();
});

it("browses peer albums before tracks and keeps the selected server's browse-only scope", async () => {
  const read = vi.fn(async (url: string) => {
    const p = new URL(url, "http://localhost").searchParams;
    expect(p.get("library")).toBe("songs");
    if (!p.has("index"))
      return Response.json({
        libraries: { songs: { id: "songs", title: "Music", pluginID: "music", mode: "browse" } },
        items: [{ libraryID: "songs", id: "song", title: "Single", mediaClass: "audio" }],
      });
    return Response.json({
      library: "songs",
      plugin: "music",
      index: "containers",
      cards: p.has("value")
        ? [
            { id: "disc1", title: "Disc One" },
            { id: "disc2", title: "Disc Two" },
          ]
        : p.get("kind") === "album"
          ? [
              { id: "record", title: "Record" },
              { id: "other", title: "Record" },
            ]
          : [{ id: "band", title: "Band" }],
      items: [
        { id: "two", index: 2, title: "Alpha" },
        { id: "one", index: 1, title: p.get("part") === "disc2" ? "Bravo" : "Zulu" },
      ].map((i) => ({
        ...i,
        libraryID: "songs",
        mediaClass: "audio",
        container: { title: "Record" },
      })),
    });
  });
  vi.stubGlobal("fetch", read);
  renderLibrary("/shared/Production/songs/all");
  const albums = await screen.findAllByRole("link", { name: "Record" });
  expect(albums).toHaveLength(2);
  const album = albums[0];
  expect(read).toHaveBeenCalledTimes(1);
  fireEvent.click(album);
  await screen.findByRole("link", { name: "Zulu" });
  fireEvent.click(screen.getByRole("link", { name: "Disc Two" }));
  expect(await screen.findByRole("link", { name: "Bravo" })).toBeVisible();
  expect(screen.queryByRole("link", { name: "Zulu" })).toBeNull();
  fireEvent.click(screen.getByRole("link", { name: "Disc One" }));
  const first = await screen.findByRole("link", { name: "Zulu" });
  expect(first.closest("ol")).toHaveClass("bf-track-list");
  expect(first.querySelector(".bf-track-number")).toHaveTextContent("1");
  expect(first.querySelector(".bf-poster")).toBeNull();
  expect(
    first.compareDocumentPosition(screen.getByRole("link", { name: "Alpha" })) &
      Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
  expect(screen.queryByRole("button", { name: /^Play/ })).toBeNull();
  fireEvent.click(first);
  expect(screen.getByRole("heading", { name: "Zulu" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Back" }));
  fireEvent.click(screen.getByRole("button", { name: "Artists" }));
  expect(await screen.findByRole("link", { name: "Band" })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Tracks" }));
  expect(await screen.findByRole("link", { name: "Single" })).toBeVisible();
});

it("uses a peer-only plugin's layout and keeps every pivot scoped to that library", async () => {
  const read = vi.fn(async (url: string) => {
    const params = new URL(url, "http://localhost").searchParams;
    const index = params.get("index");
    return Response.json({
      library: "special",
      plugin: "special",
      index,
      cards: [{ id: "c", title: "Creator" }],
      items: [],
      folders: ["Top"],
      collections: [{ name: "Showcase", id: "one", memberCount: 2 }],
      groupings: [{ kind: "style", values: ["Classic"] }],
    });
  });
  vi.stubGlobal("fetch", read);
  renderLibrary("/shared/Production/special");
  expect(await screen.findByRole("link", { name: "Creator" })).toBeVisible();
  expect(screen.getByRole("link", { name: "Recommended" })).toHaveAttribute("aria-current", "page");
  fireEvent.click(screen.getByRole("link", { name: "Library" }));
  expect(await screen.findByRole("button", { name: "Creators" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  expect(screen.getByRole("button", { name: "Works" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Local override" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Folders" }));
  expect(await screen.findByRole("link", { name: "Top" })).toBeVisible();
  fireEvent.click(screen.getByRole("link", { name: "Collections" }));
  expect(await screen.findByRole("link", { name: "Showcase" })).toBeVisible();
  fireEvent.click(screen.getByRole("link", { name: "Categories" }));
  expect(await screen.findByRole("link", { name: "Classic" })).toBeVisible();
  for (const [url] of read.mock.calls)
    expect(url).toMatch(/^\/circles\/catalog\?library=special&index=/);
});

function openFilmSearch(route: string, pending?: ReactNode) {
  vi.stubGlobal("fetch", async (url: string) =>
    Response.json({
      index: new URL(url, "http://localhost").searchParams.get("index"),
      library: "films",
      plugin: "filmtv",
      cards: [],
      more: false,
      total: 1,
      items: [{ libraryID: "films", id: "movie", title: "A Movie", mediaClass: "video" }],
    }),
  );
  function History() {
    const { key, search } = useLocation();
    const navigate = useNavigate();
    return (
      <>
        <output data-testid="address">
          {key}
          {search}
        </output>
        <button type="button" onClick={() => navigate(-1)}>
          Back
        </button>
        <button type="button" onClick={() => navigate(1)}>
          Forward
        </button>
      </>
    );
  }
  render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={[route]}>
        <Suspense>
          <Routes>
            <Route path="/shared/:source/:library/:pivot?" element={<SharedLibraryPage />} />
            <Route path="/merged/:group/:pivot?" element={<SharedLibraryPage />} />
          </Routes>
          <History />
          {pending}
        </Suspense>
      </MemoryRouter>
    </I18nProvider>,
  );
}

it("keeps the current shared view, query and history when its pressed chip is activated", async () => {
  const user = userEvent.setup();
  const params = "?view=media&q=Movie&watch=unwatched&sort=year";
  openFilmSearch("/shared/Production/films/all" + params);
  expect(await screen.findByRole("link", { name: /A Movie/ })).toBeVisible();
  const views = screen.getByRole("group", { name: "Browse by" });
  const selected = within(views).getByRole("button", { pressed: true });
  const address = screen.getByTestId("address");
  const initial = address.textContent;
  expect(initial).toContain(params);
  await user.click(selected);
  expect(address.textContent).toBe(initial);
  await user.keyboard("{Enter}");
  expect(address.textContent).toBe(initial);
  await user.click(within(views).getByRole("button", { name: "Shows" }));
  expect(address.textContent).not.toBe(initial);
  expect(screen.getByRole("searchbox")).toHaveValue("Movie");
  expect(address).toHaveTextContent("find=Movie");
  expect(address).not.toHaveTextContent("q=");
  await user.click(screen.getByRole("button", { name: "Back" }));
  expect(address.textContent).toBe(initial);
  const field = screen.getByRole("searchbox");
  expect(field).toHaveValue("Movie");
  await user.type(field, "s");
  await user.click(
    within(screen.getByRole("group", { name: "Browse by" })).getByRole("button", { pressed: true }),
  );
  expect(screen.getByRole("searchbox")).toHaveValue("Movies");
  expect(address).toHaveTextContent("q=Movies");
  expect(address).toHaveTextContent("sort=year");
  expect(address).toHaveTextContent("watch=unwatched");
});

it("keeps typing and server scope through a slow merged view change and Back", async () => {
  const user = userEvent.setup();
  const current = directory.useDirectory();
  const peer = current.members.find((member) => member.id === "films")!;
  const source = directory.memberKey(peer);
  const members = [peer, { ...peer, source: directory.local }];
  const directoryMock = vi.spyOn(directory, "useDirectory").mockReturnValue({
    ...current,
    members,
    bindings: [
      { id: "films", name: "Films", plugin: "filmtv", keys: members.map(directory.memberKey) },
    ],
  });
  onTestFinished(() => directoryMock.mockRestore());
  vi.mocked(fetchSourceItems).mockClear();
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const switching = vi.fn();
  let slow = true;
  function HoldShows() {
    const params = new URLSearchParams(useLocation().search);
    if (slow && params.get("view") === "show") {
      switching();
      use(held);
    }
    return null;
  }
  openFilmSearch(
    "/merged/films/all?" + new URLSearchParams({ view: "media", q: "Movie", source }),
    <HoldShows />,
  );
  await screen.findByRole("link", { name: /A Movie/ });
  const field = screen.getByRole<HTMLInputElement>("searchbox");
  const views = within(screen.getByRole("group", { name: "Browse by" }));
  const mediaLabel = views.getByRole("button", { pressed: true }).textContent!;
  await act(async () => {
    fireEvent.click(views.getByRole("button", { name: "Shows" }));
  });
  expect(switching).toHaveBeenCalled();
  await act(async () => {
    field.focus();
    fireEvent.change(field, { target: { value: "Movie night" } });
    field.setSelectionRange(6, 11, "backward");
  });
  expect(field).toHaveValue("Movie night");
  await act(async () => {
    slow = false;
    release();
    await held;
  });
  const address = screen.getByTestId("address");
  await waitFor(() => expect(address).toHaveTextContent("find=Movie+night"));
  expect(address).toHaveTextContent(new URLSearchParams({ source }).toString());
  const replacement = screen.getByRole<HTMLInputElement>("searchbox");
  expect(replacement).toHaveValue("Movie night");
  expect(replacement).toHaveFocus();
  expect([
    replacement.selectionStart,
    replacement.selectionEnd,
    replacement.selectionDirection,
  ]).toEqual([6, 11, "backward"]);
  await user.click(screen.getByRole("button", { name: "Back" }));
  expect(screen.getByRole("searchbox")).toHaveValue("Movie");
  await user.click(screen.getByRole("button", { name: "Forward" }));
  expect(screen.getByRole("searchbox")).toHaveValue("Movie night");
  await user.type(screen.getByRole("searchbox"), "s");
  await user.click(screen.getByRole("button", { name: mediaLabel }));
  expect(address).toHaveTextContent("q=Movie+nights");
  expect(address).not.toHaveTextContent("find=");
  expect(screen.getByRole("searchbox")).toHaveValue("Movie nights");
  expect(address).toHaveTextContent(new URLSearchParams({ source }).toString());
  expect(fetchSourceItems).not.toHaveBeenCalled();
});

it("opens the media grid for a films-only library without overriding an explicit Shows view", async () => {
  vi.stubGlobal("fetch", async (url: string) => {
    const index = new URL(url, "http://localhost").searchParams.get("index");
    return Response.json({
      index,
      library: "films",
      plugin: "filmtv",
      cards: [],
      more: false,
      total: 1,
      items: [{ libraryID: "films", id: "movie", title: "A Movie", mediaClass: "video" }],
    });
  });
  renderLibrary("/shared/Production/films/all");
  expect(await screen.findByRole("link", { name: /A Movie/ })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Shows" }));
  expect(await screen.findByText("No matching titles")).toBeVisible();
  expect(screen.getByRole("button", { name: "Shows" })).toHaveAttribute("aria-pressed", "true");
});

it.each(["hidden", "unwatched"])("refreshes %s local films in merged pages", async (mode) => {
  const user = userEvent.setup();
  const members = [directory.local, "Production"].map((source) => ({
    source,
    id: "films",
    title: "Films",
    pluginID: "filmtv",
    mode: "direct",
    indexed: true,
  }));
  const film = {
    id: "muted",
    title: "Hidden film",
    mediaClass: "video",
    libraryID: "films",
    favorited: false,
  };
  const empty = {
    total: 0,
    items: [],
    letters: [],
    dates: [],
    facets: { groupings: [], decades: [], qualities: [] },
  };
  const mocks = [
    vi.spyOn(directory, "useDirectory").mockReturnValue({
      ...directory.useDirectory(),
      members,
      bindings: [
        {
          id: "movies",
          name: "Movies",
          plugin: "filmtv",
          keys: members.map(directory.memberKey),
        },
      ],
    }),
    vi
      .spyOn(viewer, "fetchMutes")
      .mockResolvedValue([
        { kind: "media", targetID: film.id, includeDescendants: false, mutedAt: "now" },
      ]),
    vi.spyOn(viewer, "fetchMedia").mockResolvedValue(film),
    vi.spyOn(manage, "fetchCollections").mockResolvedValue([]),
    vi.spyOn(browse, "fetchLibraryItems").mockResolvedValue(empty),
    vi.spyOn(actions, "usePersonal").mockReturnValue({
      get: () => ({}),
      lists: [],
      load: vi.fn().mockResolvedValue(undefined),
      retry: vi.fn(),
      update: vi.fn(),
      pending: () => false,
      failed: () => false,
    }),
  ];
  try {
    vi.stubGlobal("fetch", async () =>
      Response.json({ ...empty, library: "films", index: "library", plugin: "filmtv" }),
    );
    if (mode === "unwatched") {
      vi.mocked(browse.fetchLibraryItems).mockResolvedValueOnce({
        ...empty,
        total: 1,
        items: [{ ...film, kind: "media", title: "New film" }],
      });
      renderLibrary("/merged/movies/all?view=media&watch=unwatched");
      await user.click(await screen.findByRole("link", { name: /New film/ }));
      act(() => notifyEngagementChanged());
      expect(screen.getByRole("heading", { name: "New film" })).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Back" }));
      await waitFor(() => expect(browse.fetchLibraryItems).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(screen.queryByRole("link", { name: /New film/ })).toBeNull());
      return;
    }
    renderLibrary("/merged/movies/all?view=media");
    await user.click(await screen.findByRole("combobox", { name: "My library" }));
    await user.click(await screen.findByRole("option", { name: "Hidden items" }));
    const card = await screen.findByRole("link", { name: /Hidden film/ });
    await user.click(await screen.findByRole("button", { name: /Play Hidden film/ }));
    expect(await screen.findByText("Development/muted")).toBeVisible();
    await user.click(card);
    expect(await screen.findByRole("heading", { name: "Hidden film" })).toBeVisible();
  } finally {
    for (const m of mocks) m.mockRestore();
  }
});

it.each(["direct", "browse"])(
  "routes video marker seeks using the selected %s source",
  async (mode) => {
    const view = vi.spyOn(detail, "MediaDetailPage").mockImplementation(({ shared } = {}) => (
      <button disabled={!shared?.playAt} onClick={() => shared?.playAt?.(42)}>
        Chapter
      </button>
    ));
    try {
      openLibrary(mode);
      fireEvent.click(await screen.findByRole("link", { name: "First" }));
      const chapter = await screen.findByRole("button", { name: "Chapter" });
      fireEvent.click(chapter);
      if (mode === "browse") {
        expect(chapter).toBeDisabled();
        expect(screen.queryByText("Production/one")).toBeNull();
      } else {
        const first = await screen.findByText("Production/one");
        expect(first).toHaveAttribute("data-start", "42");
        fireEvent.click(chapter);
        expect(screen.getByText("Production/one")).not.toBe(first);
      }
    } finally {
      view.mockRestore();
    }
  },
);

it("toggles the docked peer track without restarting or controlling a different copy", () => {
  const copy = {
    source: "Production",
    libraryTitle: "Music",
    item: { libraryID: "songs", id: "one", title: "One", mediaClass: "audio", index: 1 },
  };
  const other = { ...copy, source: "Other", item: { ...copy.item, title: "Other copy", index: 2 } };
  const play = vi.fn(),
    toggle = vi.fn();
  const queue = vi.spyOn(sourceQueue, "useSourceQueue").mockReturnValue({
    current: { ...copy, slot: "first", plugin: "music" },
    native: {},
    start: vi.fn(),
    insert: vi.fn(),
    clear: vi.fn(),
  });
  const mediaID = entryKey(copy);
  let unregister = registerDockedTransport({ mediaID, paused: false, toggle });
  try {
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <SharedTracks
            rows={[[copy], [other]]}
            itemKey={entryKey}
            play={play}
            canPlay={() => true}
          />
        </MemoryRouter>
      </I18nProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: /Pause.*One/ }));
    act(() => {
      unregister = registerDockedTransport({ mediaID, paused: true, toggle });
    });
    fireEvent.click(screen.getByRole("button", { name: /Play.*One/ }));
    expect(toggle).toHaveBeenCalledTimes(2);
    expect(play).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /Play.*Other copy/ }));
    expect(play).toHaveBeenCalledWith(other);
  } finally {
    cleanup();
    unregister();
    queue.mockRestore();
  }
});

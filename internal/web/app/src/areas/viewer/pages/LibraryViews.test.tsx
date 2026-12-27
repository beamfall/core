import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Suspense, use } from "react";
import { BrowserRouter, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { expectNoAxeViolations } from "@/test/axe";
import { notifyEngagementChanged } from "../actions/engagementSync";
import { BROWSE_SEARCH_DEBOUNCE_MS } from "../components/LibraryBrowseToolbar";
import { DEFAULT_BROWSE_STATE, fetchLibraryItems } from "../lib/libraryBrowse";
import {
  cachedLibraryEntities,
  fetchLibraryEntities,
  type LibraryEntitiesPage,
  type LibraryEntitiesRequest,
} from "../lib/libraryViews";
import { LibraryBrowsePage } from "./LibraryBrowsePage";

vi.mock("../lib/libraryViews", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryViews")>();
  return {
    ...actual,
    fetchLibraryEntities: vi.fn(),
    cachedLibraryEntities: vi.fn(() => undefined),
  };
});
vi.mock("../lib/libraryBrowse", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryBrowse")>();
  return { ...actual, fetchLibraryItems: vi.fn() };
});
vi.mock("@/lib/graphql", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/graphql")>();
  return {
    ...actual,
    fetchClientPrefs: vi.fn(async () => []),
    fetchMutes: vi.fn(async () => []),
    setClientPref: vi.fn(async () => undefined),
  };
});
// The Library's plugin; "photos" gives it a Timeline (CORE-2985).
const sessionPlugin = vi.hoisted(() => ({ id: "music" }));
vi.mock("@/lib/session", () => ({
  useSession: () => ({
    loading: false,
    manifest: {
      navigation: [
        { id: "tunes", view: "layout", layoutID: "l", libraryID: "lib", title: { en: "Tunes" } },
      ],
      libraries: [{ id: "lib", pluginID: sessionPlugin.id }],
    },
  }),
  useViewerIdentity: () => ({ profileID: "p", revealed: false }),
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("../components/RevealControls", () => ({ RevealControls: () => null }));

// Kinds a plugin browses the Library by, in the server's order (parents first).
const KINDS = [
  { kind: "maker", label: { en: "Makers" }, archetype: "person", total: 2 },
  { kind: "record", label: { en: "Records" }, archetype: "container", total: 1 },
];

function entitiesPage(request: LibraryEntitiesRequest): LibraryEntitiesPage {
  const kind = request.kind ?? "maker";
  const items =
    kind === "maker"
      ? [
          {
            id: "m1",
            kind: "entity",
            title: "Maker A",
            mediaClass: "audio",
            childCount: 1,
            childCounts: [{ kind: "record", count: 1 }],
            mediaCount: 3,
            parents: [],
          },
          {
            id: "m2",
            kind: "entity",
            title: "Maker B",
            mediaClass: "audio",
            childCount: 0,
            childCounts: [],
            mediaCount: 1,
            parents: [],
          },
        ]
      : [
          {
            id: "r1",
            kind: "entity",
            title: "Record One",
            mediaClass: "audio",
            childCount: 0,
            childCounts: [],
            mediaCount: 3,
            parents: [{ id: "m1", title: "Maker A" }],
          },
        ];
  return {
    kinds: KINDS,
    childKinds: [],
    allLabel: { en: "Library" },
    kind,
    total: items.length,
    items: items.slice(request.offset, request.offset + request.limit),
    letters: [],
  };
}

function Where() {
  const location = useLocation();
  return <output data-testid="where">{location.pathname + location.search}</output>;
}

function renderAt(path: string) {
  return render(
    <I18nProvider>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/n/:nodeId/all" element={<LibraryBrowsePage />} />
        </Routes>
        <Where />
      </MemoryRouter>
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => entitiesPage(request));
  vi.mocked(fetchLibraryItems).mockImplementation(async () => ({
    total: 4,
    items: [{ id: "t1", kind: "media", title: "Track One", mediaClass: "audio" }],
    facets: { groupings: [], decades: [], qualities: [] },
    letters: [],
    dates: [],
  }));
});

afterEach(() => {
  cleanup();
  vi.mocked(fetchLibraryEntities).mockReset();
  vi.mocked(cachedLibraryEntities).mockReset();
  vi.mocked(fetchLibraryItems).mockReset();
  window.localStorage.clear();
  sessionPlugin.id = "music";
});

// A long user-event flow: it runs in well under a second alone but can pass 5s
// when the machine is oversubscribed (two vitest runs at once), so it gets its
// own budget rather than a raised global timeout (CORE-2890).
const SLOW_FLOW_TIMEOUT = 15_000;

describe("Library search during navigation (CORE-4980)", () => {
  const original = { url: window.location.href, state: window.history.state };
  afterEach(() => {
    vi.useRealTimers();
    window.history.replaceState(original.state, "", original.url);
  });

  // The browser URL changes immediately, but the old toolbar stays interactive
  // until the destination renders. Hold that render across the next keystroke.
  async function slowView(start: string, previous?: string) {
    if (previous) {
      window.history.replaceState(null, "", previous);
      window.history.pushState(null, "", start);
    } else {
      window.history.replaceState(null, "", start);
    }
    let slow = true;
    let finish = () => {};
    const ready = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const pending = vi.fn();
    function Destination() {
      const { pathname, search } = useLocation();
      if (slow && pathname + search !== start) {
        pending(pathname + search);
        use(ready);
      }
      return <Where />;
    }
    render(
      <I18nProvider>
        <BrowserRouter>
          <Suspense>
            <Routes>
              <Route path="/n/:nodeId/all" element={<LibraryBrowsePage />} />
            </Routes>
            <Destination />
          </Suspense>
        </BrowserRouter>
      </I18nProvider>,
    );
    await screen.findByRole("button", { name: "Records" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    return {
      pending,
      finish: () =>
        act(async () => {
          slow = false;
          finish();
          await ready;
          await vi.advanceTimersByTimeAsync(0);
        }),
      pause: (ms = BROWSE_SEARCH_DEBOUNCE_MS) =>
        act(async () => {
          await vi.advanceTimersByTimeAsync(ms);
        }),
    };
  }

  it.each([
    ["maker", "Records", "record"],
    ["maker", "Library", "media"],
    ["media", "Records", "record"],
  ])("keeps typing and focus from %s to %s while the view changes", async (from, label, to) => {
    const page = await slowView(`/n/tunes/all?watch=unwatched&view=${from}`);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: label }));
    });
    expect(page.pending).toHaveBeenCalledWith(`/n/tunes/all?watch=unwatched&view=${to}`);
    const input = screen.getByRole<HTMLInputElement>("searchbox");
    await act(async () => {
      input.focus();
      fireEvent.change(input, { target: { value: "blue moon" } });
      input.setSelectionRange(2, 4, "backward");
    });
    await page.pause(100);
    await page.finish();
    expect(screen.getByTestId("where")).toHaveTextContent(`?watch=unwatched&view=${to}`);
    expect(screen.getByRole("button", { name: label })).toHaveAttribute("aria-pressed", "true");
    const next = screen.getByRole<HTMLInputElement>("searchbox");
    expect(next).toHaveValue("blue moon");
    expect(next).toHaveFocus();
    expect([next.selectionStart, next.selectionEnd, next.selectionDirection]).toEqual([
      2,
      4,
      "backward",
    ]);
    expect(window.location.search).not.toContain("q=");
    await page.pause(BROWSE_SEARCH_DEBOUNCE_MS - 100);
    expect(screen.getByTestId("where")).toHaveTextContent(
      `?q=blue+moon&watch=unwatched&view=${to}`,
    );
    const read = to === "media" ? fetchLibraryItems : fetchLibraryEntities;
    expect(vi.mocked(read).mock.calls.at(-1)?.[0].state?.query).toBe("blue moon");
  });

  it("keeps the requested view if typing pauses before it paints, without taking focus back", async () => {
    const page = await slowView("/n/tunes/all?view=maker");
    const records = screen.getByRole("button", { name: "Records" });
    await act(async () => {
      fireEvent.click(records);
    });
    const input = screen.getByRole("searchbox");
    await act(async () => {
      input.focus();
      fireEvent.change(input, { target: { value: "sun" } });
    });
    await page.pause();
    expect(page.pending).toHaveBeenCalledWith("/n/tunes/all?q=sun&view=record");
    await act(async () => records.focus());
    await page.finish();
    expect(screen.getByTestId("where")).toHaveTextContent("?q=sun&view=record");
    expect(screen.getByRole("searchbox")).toHaveValue("sun");
    expect(screen.getByRole("searchbox")).not.toHaveFocus();
  });

  it.each([
    { query: "earlier", blur: false },
    { query: "", blur: false },
    { query: "earlier", blur: true },
  ])(
    "lets Back win over the draft with destination $query and blur=$blur",
    async ({ query, blur }) => {
      const previous = `/n/tunes/all?view=record${query ? `&q=${query}` : ""}`;
      const start = "/n/tunes/all?view=maker";
      const page = await slowView(start, previous);
      const input = screen.getByRole("searchbox");
      input.focus();
      fireEvent.change(input, { target: { value: "unfinished" } });
      // A browser can blur the old input after popstate but before the
      // destination renders. jsdom keeps it focused unless we do this.
      const leave = vi.fn(() => {
        const destination = window.location.pathname + window.location.search;
        input.blur();
        return destination;
      });
      if (blur) window.addEventListener("popstate", leave, { once: true });
      await act(async () => {
        window.history.back();
        await vi.advanceTimersByTimeAsync(10);
      });
      if (blur) {
        expect(leave).toHaveReturnedWith(previous);
        expect(input).not.toHaveFocus();
      }
      expect(page.pending).toHaveBeenCalledWith(previous);
      expect(input).toBeInTheDocument();
      await page.pause();
      await page.finish();
      expect(window.location.pathname + window.location.search).toBe(previous);
      expect(screen.getByTestId("where")).toHaveTextContent(previous);
      expect(screen.getByRole("searchbox")).toHaveValue(query);
      await act(async () => {
        window.history.forward();
        await vi.advanceTimersByTimeAsync(10);
      });
      expect(screen.getByTestId("where")).toHaveTextContent(start);
      expect(screen.getByRole("searchbox")).toHaveValue("");
    },
  );
});

describe("Library views (CORE-2362)", () => {
  it("uses the same Tracks fallback as linked Music when the index omits the label", async () => {
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => ({
      ...entitiesPage(request),
      allLabel: undefined,
    }));
    renderAt("/n/tunes/all");
    const group = await screen.findByRole("group", { name: "Browse by" });
    expect(within(group).getByRole("button", { name: "Tracks" })).toBeInTheDocument();
  });
  it("paints a Library opened again from its cached read and reads it afresh behind it (CORE-3064)", async () => {
    vi.mocked(cachedLibraryEntities).mockImplementation((request) => {
      const page = entitiesPage({ ...request, kind: request.kind ?? "maker" });
      return {
        ...page,
        items: page.items.map((item) => ({ ...item, title: `${item.title} (cached)` })),
      };
    });
    const fresh: Array<() => void> = [];
    vi.mocked(fetchLibraryEntities).mockImplementation(
      (request) => new Promise((resolve) => fresh.push(() => resolve(entitiesPage(request)))),
    );
    renderAt("/n/tunes/all");

    const grid = await screen.findByRole("list", { name: "Makers" });
    expect(within(grid).getByText("Maker A (cached)")).toBeInTheDocument();
    // The Library read names the cached kind, so it is the same read as the
    // grid's first page and the two share one request.
    expect(vi.mocked(fetchLibraryEntities).mock.calls.map(([request]) => request.kind)).toEqual([
      "maker",
      "maker",
    ]);
    await act(async () => {
      for (const resolve of fresh) resolve();
    });
    expect(await within(grid).findByText("Maker A")).toBeInTheDocument();
    expect(within(grid).queryByText("Maker A (cached)")).not.toBeInTheDocument();
  });

  it("opens on the first browse kind with a switcher for every kind, the Media and Folders views", async () => {
    renderAt("/n/tunes/all");

    const grid = await screen.findByRole("list", { name: "Makers" });
    expect(await within(grid).findByText("Maker A")).toBeInTheDocument();
    expect(within(grid).getByText("3 items")).toBeInTheDocument();
    expect(within(grid).getByText("1 item")).toBeInTheDocument();
    expect(screen.getByText("2 items")).toHaveAttribute("role", "status");

    const switcher = screen.getByRole("group", { name: "Browse by" });
    const chips = within(switcher).getAllByRole("button");
    expect(chips.map((chip) => chip.textContent)).toEqual([
      "Makers",
      "Records",
      "Library",
      "Folders",
    ]);
    expect(chips[0]).toHaveAttribute("aria-pressed", "true");
    expect(chips[1]).toHaveAttribute("aria-pressed", "false");

    // The first read already holds the opening grid, read under the URL's
    // browse state; the Media view is read once, only for the filter values.
    expect(fetchLibraryEntities).toHaveBeenCalledTimes(1);
    expect(vi.mocked(fetchLibraryEntities).mock.calls[0][0]).toEqual({
      libraryID: "lib",
      kind: undefined,
      state: DEFAULT_BROWSE_STATE,
      limit: 100,
      offset: 0,
    });
    await waitFor(() => expect(fetchLibraryItems).toHaveBeenCalledTimes(1));
    expect(vi.mocked(fetchLibraryItems).mock.calls[0][0]).toMatchObject({
      state: DEFAULT_BROWSE_STATE,
      offset: 0,
    });
  });

  it("switches to another kind by keyboard and keeps the choice in the URL", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all");
    await screen.findByRole("list", { name: "Makers" });

    screen.getByRole("button", { name: "Records" }).focus();
    await user.keyboard("{Enter}");

    const grid = await screen.findByRole("list", { name: "Records" });
    // A card under a parent names it.
    expect(within(grid).getByText("Maker A")).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("/n/tunes/all?view=record");
    expect(screen.getByRole("button", { name: "Records" })).toHaveAttribute("aria-pressed", "true");
    expect(vi.mocked(fetchLibraryEntities).mock.calls.at(-1)?.[0]).toMatchObject({
      kind: "record",
      offset: 0,
    });
  });

  it("opens the kind a shared link names", async () => {
    renderAt("/n/tunes/all?view=record");

    expect(await screen.findByRole("list", { name: "Records" })).toBeInTheDocument();
    expect(vi.mocked(fetchLibraryEntities).mock.calls[0][0]).toMatchObject({ kind: "record" });
  });

  it("shows the Media view with the switcher, and keeps the view across browse changes", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all?view=media&sort=year&dir=desc");

    expect(await screen.findByText("4 items")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Library" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Shuffle" })).toBeInTheDocument();
    // Only the kinds are read for the Media view.
    expect(vi.mocked(fetchLibraryEntities).mock.calls[0][0]).toMatchObject({ limit: 1 });

    await user.click(screen.getByRole("button", { name: "Sort by Year, Descending" }));
    await user.click(await screen.findByRole("menuitemradio", { name: "Ascending" }));
    expect(screen.getByTestId("where")).toHaveTextContent("/n/tunes/all?sort=year&view=media");

    await user.click(screen.getByRole("button", { name: "Makers" }));
    expect(await screen.findByRole("list", { name: "Makers" })).toBeInTheDocument();
  });

  it("opens a Library with a Timeline on it, leading the switcher (CORE-2985)", async () => {
    sessionPlugin.id = "photos";
    renderAt("/n/tunes/all");

    const switcher = await screen.findByRole("group", { name: "Browse by" });
    const chips = within(switcher).getAllByRole("button");
    expect(chips.map((chip) => chip.textContent)).toEqual([
      "Timeline",
      "Makers",
      "Records",
      "Folders",
    ]);
    expect(chips[0]).toHaveAttribute("aria-pressed", "true");
    // The kinds read asks for no kind's grid; the Timeline reads its items in
    // capture order, newest first.
    expect(vi.mocked(fetchLibraryEntities).mock.calls[0][0]).toMatchObject({ limit: 1 });
    await waitFor(() => expect(fetchLibraryItems).toHaveBeenCalled());
    expect(vi.mocked(fetchLibraryItems).mock.calls[0][0]).toMatchObject({
      timelineField: "capture-date",
      state: expect.objectContaining({ sort: "timeline", direction: "desc" }),
    });
    expect(screen.getByTestId("where")).toHaveTextContent("/n/tunes/all");

    await userEvent.click(chips[1]);
    expect(await screen.findByRole("list", { name: "Makers" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("view=maker");
  });

  it("opens on the Media view, with Folders beside it, when the Library has no browse kinds", async () => {
    vi.mocked(fetchLibraryEntities).mockResolvedValue({
      kinds: [],
      childKinds: [],
      kind: "",
      total: 0,
      items: [],
      letters: [],
    });
    renderAt("/n/tunes/all");

    expect(await screen.findByText("4 items")).toBeInTheDocument();
    const switcher = await screen.findByRole("group", { name: "Browse by" });
    const chips = within(switcher).getAllByRole("button");
    expect(chips.map((chip) => chip.textContent)).toEqual(["All items", "Folders"]);
    expect(chips[0]).toHaveAttribute("aria-pressed", "true");
  });

  it("falls back to the Media view, with Folders beside it, when the kinds cannot be read", async () => {
    vi.mocked(fetchLibraryEntities).mockRejectedValue(new Error("offline"));
    renderAt("/n/tunes/all");

    expect(await screen.findByText("4 items")).toBeInTheDocument();
    const switcher = await screen.findByRole("group", { name: "Browse by" });
    expect(
      within(switcher)
        .getAllByRole("button")
        .map((chip) => chip.textContent),
    ).toEqual(["All items", "Folders"]);
  });

  it("offers a retry when a kind's grid cannot be read", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all");
    await screen.findByRole("list", { name: "Makers" });

    vi.mocked(fetchLibraryEntities).mockRejectedValueOnce(new Error("offline"));
    await user.click(screen.getByRole("button", { name: "Records" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load this library.");

    await user.click(within(alert).getByRole("button"));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(
      within(screen.getByRole("list", { name: "Records" })).getByText("Record One"),
    ).toBeVisible();
  });
});

// A kind long enough for the letter rail: "#" holds 5 titles, then 70 under
// "A" and 45 under "C".
function longKindPage(request: LibraryEntitiesRequest): LibraryEntitiesPage {
  const titles = Array.from({ length: 120 }, (_, i) =>
    i < 5 ? `${i} Count` : i < 75 ? `A Maker ${i}` : `C Maker ${i}`,
  );
  return {
    kinds: KINDS,
    childKinds: [],
    allLabel: { en: "Library" },
    kind: request.kind ?? "maker",
    total: titles.length,
    items: titles.slice(request.offset, request.offset + request.limit).map((title, i) => ({
      id: `m${request.offset + i}`,
      kind: "entity",
      title,
      childCount: 0,
      childCounts: [],
      mediaCount: 1,
      parents: [],
    })),
    letters:
      request.state?.sort === "title" || !request.state
        ? [
            { letter: "#", offset: 0, count: 5 },
            { letter: "A", offset: 5, count: 70 },
            { letter: "C", offset: 75, count: 45 },
          ]
        : [],
  };
}

describe("Entity kind sort, filters and letter rail (CORE-2440)", () => {
  it("sorts a kind from the Media view's toolbar and keeps the order in the URL", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all?view=maker");
    await screen.findByRole("list", { name: "Makers" });

    await user.click(screen.getByRole("button", { name: "Sort by Title, Ascending" }));
    await user.click(await screen.findByRole("menuitemradio", { name: "Descending" }));

    expect(screen.getByTestId("where")).toHaveTextContent("/n/tunes/all?dir=desc&view=maker");
    await waitFor(() =>
      expect(vi.mocked(fetchLibraryEntities).mock.calls.at(-1)?.[0]).toMatchObject({
        kind: "maker",
        state: { sort: "title", direction: "desc" },
        offset: 0,
      }),
    );
  });

  it("reads a shared link's filters into the first read, names them, and clears them", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) =>
      request.state?.watch
        ? { ...entitiesPage(request), total: 0, items: [] }
        : entitiesPage(request),
    );
    renderAt("/n/tunes/all?view=maker&watch=unwatched&sort=year");

    expect(
      await screen.findByText("Nothing in this library matches these filters."),
    ).toBeInTheDocument();
    expect(vi.mocked(fetchLibraryEntities).mock.calls[0][0]).toMatchObject({
      kind: "maker",
      state: { sort: "year", watch: "unwatched" },
    });
    const chips = screen.getByRole("list", { name: "Active filters" });
    expect(within(chips).getByRole("button", { name: "Remove filter: Unwatched" })).toBeVisible();

    await user.click(within(chips).getByRole("button", { name: "Remove filter: Unwatched" }));
    expect(screen.getByTestId("where")).toHaveTextContent("/n/tunes/all?sort=year&view=maker");
    expect(
      await within(screen.getByRole("list", { name: "Makers" })).findByText("Maker A"),
    ).toBeVisible();
  });

  it("reads a plays-sorted kind afresh when watched state changes (CORE-2443)", async () => {
    renderAt("/n/tunes/all?view=maker&sort=plays");
    await within(await screen.findByRole("list", { name: "Makers" })).findByText("Maker A");
    const before = vi.mocked(fetchLibraryEntities).mock.calls.length;

    act(() => notifyEngagementChanged());
    await waitFor(() =>
      expect(vi.mocked(fetchLibraryEntities).mock.calls.length).toBeGreaterThan(before),
    );
    expect(vi.mocked(fetchLibraryEntities).mock.calls.at(-1)?.[0]).toMatchObject({
      kind: "maker",
      state: { sort: "plays" },
      offset: 0,
    });
  });

  it("reads an unfiltered kind again when Hide watched flips (CORE-2836)", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all?view=maker");
    await within(await screen.findByRole("list", { name: "Makers" })).findByText("Maker A");
    const toggle = screen.getByRole("button", { name: "Hide watched" });
    await waitFor(() => expect(toggle).toBeEnabled());
    const before = vi.mocked(fetchLibraryEntities).mock.calls.length;

    await user.click(toggle);
    await waitFor(() =>
      expect(vi.mocked(fetchLibraryEntities).mock.calls.length).toBeGreaterThan(before),
    );
    expect(vi.mocked(fetchLibraryEntities).mock.calls.at(-1)?.[0]).toMatchObject({
      kind: "maker",
      offset: 0,
    });
  });

  it("reads a filtered kind afresh when it opens again after a watched change (CORE-2443)", async () => {
    const user = userEvent.setup();
    let watched = false;
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) =>
      watched && request.state?.watch === "unwatched"
        ? { ...entitiesPage(request), total: 0, items: [] }
        : entitiesPage(request),
    );
    renderAt("/n/tunes/all?view=maker&watch=unwatched");
    await within(await screen.findByRole("list", { name: "Makers" })).findByText("Maker A");

    // Marking the kind's Media watched empties the unwatched filter.
    watched = true;
    act(() => notifyEngagementChanged());
    expect(
      await screen.findByText("Nothing in this library matches these filters."),
    ).toBeInTheDocument();

    // Leaving for the Media view and coming back must not repaint the
    // Library's opening read from before the change.
    await user.click(screen.getByRole("button", { name: "Library" }));
    await waitFor(() => expect(vi.mocked(fetchLibraryItems)).toHaveBeenCalled());
    const before = vi.mocked(fetchLibraryEntities).mock.calls.length;
    await user.click(screen.getByRole("button", { name: "Makers" }));
    expect(
      await screen.findByText("Nothing in this library matches these filters."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Maker A")).toBeNull();
    expect(vi.mocked(fetchLibraryEntities).mock.calls.length).toBeGreaterThan(before);
  });

  it("reads the opening kind again when a change lands while its first read is in flight (CORE-2854)", async () => {
    let release: (() => void) | undefined;
    let changed = false;
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => {
      if (!release) await new Promise<void>((resolve) => (release = resolve));
      const page = entitiesPage(request);
      return changed ? { ...page, total: 1, items: page.items.slice(1) } : page;
    });
    renderAt("/n/tunes/all?view=maker");
    await waitFor(() => expect(release).toBeDefined());

    changed = true;
    act(() => notifyEngagementChanged());
    act(() => release?.());

    const list = await screen.findByRole("list", { name: "Makers" });
    expect(await within(list).findByText("Maker B")).toBeInTheDocument();
    expect(within(list).queryByText("Maker A")).toBeNull();
  });

  it("carries the browse state across kinds and into the Media view", async () => {
    const user = userEvent.setup();
    renderAt("/n/tunes/all?view=maker&sort=added&dir=desc");
    await screen.findByRole("list", { name: "Makers" });

    await user.click(screen.getByRole("button", { name: "Records" }));
    await screen.findByRole("list", { name: "Records" });
    expect(vi.mocked(fetchLibraryEntities).mock.calls.at(-1)?.[0]).toMatchObject({
      kind: "record",
      state: { sort: "added", direction: "desc" },
    });

    await user.click(screen.getByRole("button", { name: "Library" }));
    await waitFor(() =>
      expect(vi.mocked(fetchLibraryItems).mock.calls.at(-1)?.[0]).toMatchObject({
        state: { sort: "added", direction: "desc" },
      }),
    );
  });

  it(
    "offers the letter rail on a long title-sorted kind and jumps the grid",
    async () => {
      vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => longKindPage(request));
      const scrollTo = vi.spyOn(window, "scrollTo").mockImplementation(() => {});
      const user = userEvent.setup();
      const { container } = renderAt("/n/tunes/all?view=maker");

      const rail = await screen.findByRole("navigation", { name: "Jump to letter" });
      expect(within(rail).getByRole("button", { name: "B, no titles" })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      scrollTo.mockClear();
      await user.click(within(rail).getByRole("button", { name: "C, 45 titles" }));
      expect(scrollTo).toHaveBeenCalled();
      await expectNoAxeViolations(container);
      scrollTo.mockRestore();
    },
    SLOW_FLOW_TIMEOUT,
  );

  it("offers no letter rail on a sort other than title", async () => {
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => longKindPage(request));
    renderAt("/n/tunes/all?view=maker&sort=year");

    await screen.findByRole("list", { name: "Makers" });
    expect(screen.queryByRole("navigation", { name: "Jump to letter" })).toBeNull();
  });

  it("refreshes unfiltered entity cards in place when engagement changes", async () => {
    let finished = false;
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) => {
      const page = entitiesPage(request);
      return finished
        ? {
            ...page,
            items: page.items.map((entry, idx) =>
              idx === 0 ? { ...entry, engagement: { completed: true } } : entry,
            ),
          }
        : page;
    });
    renderAt("/n/tunes/all?view=maker");
    const list = await screen.findByRole("list", { name: "Makers" });
    expect(await within(list).findByRole("link", { name: "Maker A" })).toBeInTheDocument();

    finished = true;
    act(() => notifyEngagementChanged());
    expect(
      await within(list).findByRole("link", { name: "Maker A, Finished" }),
    ).toBeInTheDocument();
  });

  it("refreshes a newly-loading entity page when engagement changes in flight", async () => {
    let finished = false;
    let releasePreFinish: (() => void) | undefined;
    vi.mocked(fetchLibraryEntities).mockImplementation((request) => {
      const page = entitiesPage(request);
      if (request.kind === "record" && !finished) {
        return new Promise((resolve) => {
          releasePreFinish = () => resolve(page);
        });
      }
      return Promise.resolve(
        finished
          ? {
              ...page,
              items: page.items.map((entry, idx) =>
                idx === 0 ? { ...entry, engagement: { completed: true } } : entry,
              ),
            }
          : page,
      );
    });

    const user = userEvent.setup();
    renderAt("/n/tunes/all?view=maker");
    await screen.findByRole("list", { name: "Makers" });

    await user.click(screen.getByRole("button", { name: "Records" }));
    await waitFor(() => expect(releasePreFinish).toBeDefined());

    finished = true;
    act(() => notifyEngagementChanged());
    act(() => releasePreFinish?.());

    const list = await screen.findByRole("list", { name: "Records" });
    expect(
      await within(list).findByRole("link", { name: "Record One, Finished" }),
    ).toBeInTheDocument();
  });

  it("drops an out-of-order pause refresh that resolves after a finish refresh", async () => {
    let phase: "initial" | "paused" | "finished" = "initial";
    let resolvePaused: (() => void) | undefined;
    vi.mocked(fetchLibraryEntities).mockImplementation((request) => {
      const page = entitiesPage(request);
      if (phase === "paused") {
        const pausedPage: LibraryEntitiesPage = {
          ...page,
          items: page.items.map((entry, idx) =>
            idx === 0
              ? { ...entry, engagement: { positionSeconds: 60, durationSeconds: 120 } }
              : entry,
          ),
        };
        return new Promise((resolve) => {
          resolvePaused = () => resolve(pausedPage);
        });
      }
      if (phase === "finished") {
        return Promise.resolve({
          ...page,
          items: page.items.map((entry, idx) =>
            idx === 0 ? { ...entry, engagement: { completed: true } } : entry,
          ),
        });
      }
      return Promise.resolve(page);
    });

    renderAt("/n/tunes/all?view=maker");
    const list = await screen.findByRole("list", { name: "Makers" });
    expect(await within(list).findByRole("link", { name: "Maker A" })).toBeInTheDocument();

    phase = "paused";
    act(() => notifyEngagementChanged());
    await waitFor(() => expect(resolvePaused).toBeDefined());

    phase = "finished";
    act(() => notifyEngagementChanged());
    expect(
      await within(list).findByRole("link", { name: "Maker A, Finished" }),
    ).toBeInTheDocument();

    await act(async () => {
      resolvePaused?.();
    });
    expect(within(list).getByRole("link", { name: "Maker A, Finished" })).toBeInTheDocument();
  });
});

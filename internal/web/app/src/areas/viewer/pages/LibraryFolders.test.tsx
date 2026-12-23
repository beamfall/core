import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { notifyEngagementChanged } from "../actions/engagementSync";
import { fetchLibraryItems } from "../lib/libraryBrowse";
import {
  fetchLibraryFolder,
  folderPath,
  folderSearch,
  isFolderView,
  type LibraryFolderPage,
  type LibraryFolderRequest,
} from "../lib/libraryFolders";
import { MAX_QUEUE } from "../lib/watchQueue";
import type { HostedPlayerProps } from "../player/PlayerHost";
import * as sourceQueue from "../player/SourceQueue";
import { LibraryBrowsePage } from "./LibraryBrowsePage";

vi.mock("../lib/libraryBrowse", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryBrowse")>();
  return { ...actual, fetchLibraryItems: vi.fn() };
});
// The Library has no browse kinds, so it opens on the Media view (CORE-2362).
vi.mock("../lib/libraryViews", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryViews")>();
  return {
    ...actual,
    fetchLibraryEntities: vi.fn(async () => ({ kinds: [], kind: "", total: 0, items: [] })),
  };
});
vi.mock("../lib/libraryFolders", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryFolders")>();
  return { ...actual, fetchLibraryFolder: vi.fn() };
});
vi.mock("@/lib/session", () => ({
  useSession: () => ({
    loading: false,
    manifest: {
      navigation: [
        {
          id: "archive",
          view: "layout",
          layoutID: "l",
          libraryID: "lib",
          title: { en: "Archive" },
        },
      ],
    },
  }),
  useViewerIdentity: () => ({ profileID: "p", revealed: false }),
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
// The player engine has its own tests; here it only reports what it was given.
vi.mock("../player/LazyPlayerPage", () => ({
  LazyPlayerPage: Object.assign(() => null, { preload: async () => {} }),
  LazyHostedPlayer: (props: HostedPlayerProps) => {
    const { queue } = props.entry.state as { queue: { id: string }[] };
    return (
      <section aria-label="Player" data-inline={props.inline}>
        <output data-testid="playing">{props.entry.mediaId}</output>
        <output data-testid="queue">{queue.map((item) => item.id).join(",")}</output>
        <button
          type="button"
          onClick={() => props.onAdvanceDocked({ ...props.entry, mediaId: "v2" })}
        >
          Test next
        </button>
        <button type="button" onClick={props.onStop}>
          Test stop
        </button>
      </section>
    );
  },
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("../components/RevealControls", () => ({ RevealControls: () => null }));

function media(id: string): SourceItem {
  return { id, kind: "media", title: `Clip ${id}` };
}

// A Library with two roots; /a holds a nested folder and three Media, and /a/Trips one more.
function folderFor(request: LibraryFolderRequest): LibraryFolderPage {
  const base = { rootCount: 2 };
  switch (request.path) {
    case "":
      return {
        ...base,
        path: "",
        crumbs: [],
        folders: [
          { path: "/a", name: "a", mediaCount: 4 },
          { path: "/b", name: "b", mediaCount: 1 },
        ],
        total: 0,
        items: [],
      };
    case "/a": {
      const all = ["m1", "m2", "m3"].map(media);
      return {
        ...base,
        path: "/a",
        crumbs: [{ path: "/a", name: "a" }],
        folders: [{ path: "/a/Trips", name: "Trips", mediaCount: 1 }],
        total: all.length,
        items: all.slice(request.offset, request.offset + 2),
      };
    }
    case "/a/Trips":
      return {
        ...base,
        path: "/a/Trips",
        crumbs: [
          { path: "/a", name: "a" },
          { path: "/a/Trips", name: "Trips" },
        ],
        folders: [],
        total: 1,
        items: [media("m4")],
      };
    default:
      return { ...base, path: request.path, crumbs: [], folders: [], total: 0, items: [] };
  }
}

function Where() {
  const location = useLocation();
  const navigate = useNavigate();
  return (
    <>
      <output data-testid="where">{location.pathname + location.search}</output>
      <button type="button" onClick={() => navigate(-1)}>
        Test back
      </button>
    </>
  );
}

function renderAt(entry: string) {
  return render(
    <I18nProvider>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route
            path="/n/:nodeId/all"
            element={
              <>
                <LibraryBrowsePage />
                <Where />
              </>
            }
          />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.mocked(fetchLibraryFolder).mockReset();
  vi.mocked(fetchLibraryItems).mockReset();
  window.localStorage.clear();
});

// A long user-event flow: it runs in well under a second alone but can pass 5s
// when the machine is oversubscribed (two vitest runs at once), so it gets its
// own budget rather than a raised global timeout (CORE-2890).
const SLOW_FLOW_TIMEOUT = 15_000;
// Its first render (and the re-render back to Media) can take over Testing
// Library's 1s default under the same load.
const FLOW_WAIT = { timeout: 5_000 };

describe("library folder URL mapping (CORE-2359)", () => {
  it("round-trips the open folder through the search string", () => {
    expect(folderSearch()).toBe("?view=folders");
    const params = new URLSearchParams(folderSearch("/srv/Home Videos/2019"));
    expect(isFolderView(params)).toBe(true);
    expect(folderPath(params)).toBe("/srv/Home Videos/2019");
    expect(isFolderView(new URLSearchParams("view=grid"))).toBe(false);
  });
});

describe("Library folder view (CORE-2359)", () => {
  it("lists the roots, then opens nested folders one level at a time with breadcrumbs", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const roots = await screen.findByRole("list", { name: "Folders" });
    expect(
      within(roots)
        .getAllByRole("link")
        .map((link) => link.textContent),
    ).toEqual(["a4 items", "b1 item"]);
    const path = screen.getByRole("navigation", { name: "Folder path" });
    expect(within(path).getByText("All folders")).toHaveAttribute("aria-current", "page");
    expect(await screen.findByRole("button", { name: "Folders" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(fetchLibraryFolder).toHaveBeenLastCalledWith(
      { libraryID: "lib", path: "", limit: 200, offset: 0 },
      expect.any(AbortSignal),
    );

    await user.click(within(roots).getByRole("link", { name: /^a/ }));
    expect(await screen.findByRole("list", { name: "a" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent(
      "/n/archive/all?view=folders&folder=%2Fa",
    );
    // The heading counts the folder's own three Media and the one in Trips.
    expect(screen.getByText("4 items")).toHaveAttribute("role", "status");
    const cards = within(screen.getByRole("list", { name: "a" })).getAllByRole("listitem");
    expect(cards).toHaveLength(2);
    expect(cards[0]).toHaveAttribute("aria-setsize", "3");
    expect(within(path).getByRole("link", { name: "All folders" })).toBeInTheDocument();
    expect(within(path).getByText("a")).toHaveAttribute("aria-current", "page");

    // The rest of a folder's Media come a page at a time.
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() =>
      expect(within(screen.getByRole("list", { name: "a" })).getAllByRole("listitem")).toHaveLength(
        3,
      ),
    );
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();

    await user.click(screen.getByRole("link", { name: /^Trips/ }));
    expect(await screen.findByRole("list", { name: "Trips" })).toBeInTheDocument();
    expect(within(path).getByText("Trips")).toHaveAttribute("aria-current", "page");

    // A breadcrumb walks back up.
    await user.click(within(path).getByRole("link", { name: "a" }));
    expect(await screen.findByRole("list", { name: "a" })).toBeInTheDocument();
    expect(screen.getByTestId("where")).toHaveTextContent("folder=%2Fa");
  });

  it("counts a folder of folders by the Media below it, never 0 items", async () => {
    // A single-root Library opens straight into its root, which holds only folders.
    vi.mocked(fetchLibraryFolder).mockResolvedValue({
      path: "/tv",
      rootCount: 1,
      crumbs: [{ path: "/tv", name: "tv" }],
      folders: [
        { path: "/tv/Shows", name: "Shows", mediaCount: 5 },
        { path: "/tv/Specials", name: "Specials", mediaCount: 2 },
      ],
      total: 0,
      items: [],
    });
    renderAt("/n/archive/all?view=folders");

    expect(await screen.findByRole("link", { name: /^Shows/ })).toBeInTheDocument();
    expect(screen.getByText("7 items")).toHaveAttribute("role", "status");
    expect(screen.queryByText("0 items")).toBeNull();
  });

  it("opens a folder by keyboard", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const first = within(await screen.findByRole("list", { name: "Folders" })).getAllByRole(
      "link",
    )[0];
    first.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("list", { name: "a" })).toBeInTheDocument();
  });

  it("says when a folder holds nothing to play", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    renderAt("/n/archive/all?view=folders&folder=%2Fa%2Fempty");

    expect(await screen.findByText("Nothing to play in this folder.")).toBeInTheDocument();
  });

  it("offers a retry when a folder fails to load", async () => {
    vi.mocked(fetchLibraryFolder)
      .mockRejectedValueOnce(new Error("folder is outside the library roots"))
      .mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load this folder.");
    await user.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("list", { name: "a" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it(
    "switches between the Media and Folders views with the view switcher",
    async () => {
      vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
      vi.mocked(fetchLibraryItems).mockImplementation(async () => ({
        total: 1,
        items: [media("m1")],
        facets: { groupings: [], decades: [], qualities: [] },
        letters: [],
        dates: [],
      }));
      const user = userEvent.setup();
      renderAt("/n/archive/all");

      expect(await screen.findByText("1 item", {}, FLOW_WAIT)).toBeInTheDocument();
      await user.click(await screen.findByRole("button", { name: "Folders" }));
      expect(await screen.findByRole("list", { name: "Folders" }, FLOW_WAIT)).toBeInTheDocument();
      expect(screen.getByTestId("where")).toHaveTextContent("/n/archive/all?view=folders");

      await user.click(screen.getByRole("button", { name: "All items" }));
      expect(await screen.findByText("1 item", {}, FLOW_WAIT)).toBeInTheDocument();
      expect(screen.getByTestId("where").textContent).toBe("/n/archive/all?view=media");
    },
    SLOW_FLOW_TIMEOUT,
  );

  it("draws an open folder's items in the remembered layout with their subtitles (CORE-2386)", async () => {
    const episodes: SourceItem[] = [1, 2].map((index) => ({
      id: `e${index}`,
      kind: "media",
      title: "The Single Life",
      subtitle: { en: `S5 · E${index} · Part ${index}` },
      sequence: 5,
      index,
      durationSeconds: 2520,
    }));
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) =>
      request.path === "/s5"
        ? {
            rootCount: 1,
            path: "/s5",
            crumbs: [{ path: "/s5", name: "Season 5" }],
            folders: [],
            total: episodes.length,
            items: episodes,
          }
        : folderFor(request),
    );
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fs5");

    const list = await screen.findByRole("list", { name: "Season 5" });
    expect(list).toHaveClass("bf-grid");
    expect(screen.getByRole("link", { name: "The Single Life, S5 · E1 · Part 1" })).toBeVisible();
    expect(screen.getByRole("link", { name: "The Single Life, S5 · E2 · Part 2" })).toBeVisible();

    await user.click(screen.getByRole("button", { name: "List" }));
    const rows = screen.getByRole("list", { name: "Season 5" });
    expect(rows).toHaveClass("bf-stack", "bf-rows");
    expect([...rows.querySelectorAll(".bf-card-ordinal")].map((n) => n.textContent)).toEqual([
      "1",
      "2",
    ]);
    expect(rows.querySelector(".bf-card-runtime")).toHaveTextContent("42:00");
    expect(window.localStorage.getItem("beamfall.libraryView.lib")).toBe("list");
  });

  it("hides the layout choice where a folder holds only folders", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    renderAt("/n/archive/all?view=folders");

    expect(await screen.findByRole("list", { name: "Folders" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Posters" })).toBeNull();
  });

  it.each(["open", "next"])(
    "recovers when a rescan removes the %s page",
    async (which) => {
      let total = 201;
      vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
        const page = folderFor(request);
        if (request.path !== "/a") return page;
        return {
          ...page,
          total,
          items: Array.from({ length: Math.min(200, total - request.offset) }, (_, i) =>
            media(String(request.offset + i)),
          ),
        };
      });
      renderAt("/n/archive/all?view=folders&folder=%2Fa");
      const more = await screen.findByRole("button", { name: "Load more" });
      if (which === "next") total = 200;
      fireEvent.click(more);
      if (which === "open") {
        await screen.findByText("Clip 200");
        total = 200;
        act(() => notifyEngagementChanged());
      }
      await waitFor(() => expect(more).not.toBeInTheDocument());
      await screen.findByText("Clip 0");
      expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
    },
    20000,
  );

  it("refreshes an open folder's cards when engagement changes", async () => {
    let engagement: SourceItem["engagement"];
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      const page = folderFor(request);
      return {
        ...page,
        items: page.items.map((entry, idx) =>
          idx === 0 && engagement ? { ...entry, engagement } : entry,
        ),
      };
    });
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    const list = await screen.findByRole("list", { name: "a" });
    expect(within(list).getByRole("link", { name: "Clip m1" })).toBeInTheDocument();

    engagement = { positionSeconds: 60, durationSeconds: 120 };
    act(() => notifyEngagementChanged());
    expect(
      await within(list).findByRole("link", { name: "Clip m1, 1 minute left" }),
    ).toBeInTheDocument();

    engagement = { completed: true };
    act(() => notifyEngagementChanged());
    expect(
      await within(list).findByRole("link", { name: "Clip m1, Finished" }),
    ).toBeInTheDocument();
  });
});

describe("Library folder tree (CORE-3853)", () => {
  it("lists the roots and opens the folder chosen in the tree", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    expect(
      within(tree)
        .getAllByRole("treeitem")
        .map((node) => node.getAttribute("aria-label")),
    ).toEqual(["a, 4 items", "b, 1 item"]);

    await user.click(within(tree).getByRole("treeitem", { name: "a, 4 items" }));
    expect(screen.getByTestId("where")).toHaveTextContent(
      "/n/archive/all?view=folders&folder=%2Fa",
    );
    expect(await screen.findByRole("list", { name: "a" })).toBeInTheDocument();
    const a = within(tree).getByRole("treeitem", { name: "a, 4 items" });
    expect(a).toHaveAttribute("aria-selected", "true");
    expect(a).toHaveAttribute("aria-expanded", "true");
    const trips = await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });
    expect(trips).toHaveAttribute("aria-level", "2");

    await user.click(trips);
    expect(screen.getByTestId("where")).toHaveTextContent("folder=%2Fa%2FTrips");
    await waitFor(() => expect(trips).toHaveAttribute("aria-selected", "true"));
    expect(a).toHaveAttribute("aria-selected", "false");
  });

  it("opens a shared folder link with its ancestors expanded", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    renderAt("/n/archive/all?view=folders&folder=%2Fa%2FTrips");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const trips = await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });
    expect(trips).toHaveAttribute("aria-selected", "true");
    // Trips has no subfolders, so it is a leaf.
    expect(trips).not.toHaveAttribute("aria-expanded");
    expect(within(tree).getByRole("treeitem", { name: "a, 4 items" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
  });

  it("expands and collapses by keyboard without opening, and opens on Enter", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const a = within(tree).getByRole("treeitem", { name: "a, 4 items" });
    a.focus();
    expect(a).toHaveAttribute("aria-expanded", "false");

    await user.keyboard("{ArrowRight}");
    expect(a).toHaveAttribute("aria-expanded", "true");
    expect(
      await within(tree).findByRole("treeitem", { name: "Trips, 1 item" }),
    ).toBeInTheDocument();
    expect(a).toHaveFocus();
    expect(screen.getByTestId("where")).toHaveTextContent("/n/archive/all?view=folders");
    expect(screen.getByTestId("where")).not.toHaveTextContent("folder=");

    await user.keyboard("{ArrowLeft}");
    expect(a).toHaveAttribute("aria-expanded", "false");
    expect(within(tree).queryByRole("treeitem", { name: "Trips, 1 item" })).toBeNull();
    expect(a).toHaveFocus();

    await user.keyboard("{ArrowDown}");
    expect(within(tree).getByRole("treeitem", { name: "b, 1 item" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(screen.getByTestId("where")).toHaveTextContent("folder=%2Fb");
  });

  it("keeps a folder the viewer collapsed closed when its open folder re-reads", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const a = within(tree).getByRole("treeitem", { name: "a, 4 items" });
    await waitFor(() => expect(a).toHaveAttribute("aria-expanded", "true"));
    a.focus();
    await user.keyboard("{ArrowLeft}");
    expect(a).toHaveAttribute("aria-expanded", "false");

    await user.click(await screen.findByRole("button", { name: "Load more" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Load more" })).toBeNull());
    expect(a).toHaveAttribute("aria-expanded", "false");
  });

  it("re-reads every shown folder when engagement changes, as the viewer left the tree", async () => {
    let hidden = false;
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      const page = folderFor(request);
      if (!hidden) return page;
      if (request.path === "")
        return { ...page, folders: [{ path: "/a", name: "a", mediaCount: 3 }, page.folders[1]] };
      return request.path === "/a" ? { ...page, folders: [] } : page;
    });
    const user = userEvent.setup();
    // /b is open, so /a is a branch beside it.
    renderAt("/n/archive/all?view=folders&folder=%2Fb");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    within(tree).getByRole("treeitem", { name: "a, 4 items" }).focus();
    await user.keyboard("{ArrowRight}");
    await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });

    hidden = true;
    act(() => notifyEngagementChanged());
    expect(await within(tree).findByRole("treeitem", { name: "a, 3 items" })).toHaveFocus();
    await waitFor(() =>
      expect(within(tree).queryByRole("treeitem", { name: "Trips, 1 item" })).toBeNull(),
    );

    // Undo brings Trips back under /a, which is still expanded.
    hidden = false;
    act(() => notifyEngagementChanged());
    await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });

    // A folder collapsed before the change is read again when expanded.
    within(tree).getByRole("treeitem", { name: "a, 4 items" }).focus();
    await user.keyboard("{ArrowLeft}");
    hidden = true;
    act(() => notifyEngagementChanged());
    await within(tree).findByRole("treeitem", { name: "a, 3 items" });
    await user.keyboard("{ArrowRight}");
    await waitFor(() =>
      expect(within(tree).getByRole("treeitem", { name: "a, 3 items" })).not.toHaveAttribute(
        "aria-expanded",
      ),
    );
    expect(within(tree).queryByRole("treeitem", { name: "Trips, 1 item" })).toBeNull();
  });

  it("lets a folder whose read failed be expanded again", async () => {
    let failures = 1;
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/b" && failures > 0) {
        failures -= 1;
        throw new Error("offline");
      }
      return folderFor(request);
    });
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const b = within(tree).getByRole("treeitem", { name: "b, 1 item" });
    b.focus();
    await user.keyboard("{ArrowRight}");
    await waitFor(() => expect(b).toHaveAttribute("aria-expanded", "false"));

    await user.keyboard("{ArrowRight}");
    // The second read finds no subfolders, so b becomes a leaf.
    await waitFor(() => expect(b).not.toHaveAttribute("aria-expanded"));
  });

  it("reads a folder again on reopening after its engagement refresh failed", async () => {
    let offline = false;
    let hidden = false;
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/a" && offline) throw new Error("offline");
      const page = folderFor(request);
      return request.path === "/a" && hidden ? { ...page, folders: [] } : page;
    });
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fb");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const a = within(tree).getByRole("treeitem", { name: "a, 4 items" });
    a.focus();
    await user.keyboard("{ArrowRight}");
    await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });

    offline = true;
    hidden = true;
    vi.mocked(fetchLibraryFolder).mockClear();
    await act(async () => notifyEngagementChanged());
    await waitFor(() =>
      expect(vi.mocked(fetchLibraryFolder).mock.calls.some(([r]) => r.path === "/a")).toBe(true),
    );
    // The old rows stay up while the server is away.
    within(tree).getByRole("treeitem", { name: "Trips, 1 item" });

    offline = false;
    await user.keyboard("{ArrowLeft}{ArrowRight}");
    await waitFor(() => expect(a).not.toHaveAttribute("aria-expanded"));
    expect(within(tree).queryByRole("treeitem", { name: "Trips, 1 item" })).toBeNull();
  });

  it("steps one level at a time in the folder pane while the Media beside it follow", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    await user.click(await screen.findByRole("button", { name: "One level" }));
    expect(window.localStorage.getItem("beamfall.folderPaneMode")).toBe("list");
    const pane = screen.getByRole("navigation", { name: "Folders" });
    expect(within(pane).getByRole("link", { name: "a" })).toHaveAttribute("aria-current", "page");
    // The pane lists the subfolders, so the content side holds only the Media.
    expect(screen.queryByRole("list", { name: "Folders" })).not.toBeInTheDocument();

    await user.click(within(pane).getByRole("link", { name: "Trips, 1 item" }));
    expect(screen.getByTestId("where")).toHaveTextContent("folder=%2Fa%2FTrips");
    expect(await screen.findByRole("link", { name: /Clip m4/ })).toBeInTheDocument();

    // Trips holds no folders, so its siblings stay listed with it marked open.
    expect(within(pane).getByRole("link", { name: "Trips, 1 item" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(within(pane).getByRole("link", { name: "a" })).not.toHaveAttribute("aria-current");
    expect(within(pane).queryByText("No subfolders")).not.toBeInTheDocument();

    await user.click(within(pane).getByRole("link", { name: "a" }));
    expect(screen.getByTestId("where")).toHaveTextContent("folder=%2Fa");
    await user.click(within(pane).getByRole("link", { name: "Up to All folders" }));
    expect(screen.getByTestId("where")).not.toHaveTextContent("folder=");
  });

  it("lists a shared leaf folder's siblings in the one-level pane", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    renderAt("/n/archive/all?view=folders&folder=%2Fa%2FTrips");

    const pane = await screen.findByRole("navigation", { name: "Folders" });
    expect(within(pane).getByRole("link", { name: "a" })).toBeInTheDocument();
    expect(within(pane).getByRole("link", { name: "Trips, 1 item" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("expands a collapsed ancestor again when Back reopens the folder from the root list", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa%2FTrips");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });
    within(tree).getByRole("treeitem", { name: "a, 4 items" }).focus();
    await user.keyboard("{ArrowLeft}");
    expect(within(tree).queryByRole("treeitem", { name: "Trips, 1 item" })).toBeNull();

    await user.click(screen.getByRole("link", { name: "All folders" }));
    await screen.findByRole("link", { name: /^b\b/ });
    await user.click(screen.getByRole("button", { name: "Test back" }));
    expect(await within(tree).findByRole("treeitem", { name: "Trips, 1 item" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("scrolls the tree to a deep-linked folder once, without moving focus", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    // jsdom has no layout: draw the open folder's row 400px down a pane of no height.
    const rect = vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (
      this: Element,
    ) {
      return new DOMRect(0, this.getAttribute("aria-selected") === "true" ? 400 : 0, 100, 30);
    });
    try {
      const user = userEvent.setup();
      renderAt("/n/archive/all?view=folders&folder=%2Fa%2FTrips");
      const tree = await screen.findByRole("tree", { name: "Folder tree" });
      await within(tree).findByRole("treeitem", { name: "Trips, 1 item" });
      const pane = tree.parentElement?.parentElement as HTMLElement;
      expect(pane.scrollTop).toBe(430);
      expect(document.body).toHaveFocus();

      // The viewer's own scrolling and expanding is left alone.
      pane.scrollTop = 10;
      within(tree).getByRole("treeitem", { name: "b, 1 item" }).focus();
      await user.keyboard("{ArrowRight}");
      expect(pane.scrollTop).toBe(10);
    } finally {
      rect.mockRestore();
    }
  });

  it("resizes the folder pane by keyboard and remembers the width", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const handle = await screen.findByRole("separator", { name: "Resize folder pane" });
    expect(handle).toHaveAttribute("aria-valuenow", "288");
    handle.focus();
    await user.keyboard("{ArrowRight}{ArrowRight}");
    expect(handle).toHaveAttribute("aria-valuenow", "320");
    expect(window.localStorage.getItem("beamfall.folderPaneWidth")).toBe("320");
    await user.keyboard("{Home}");
    expect(handle).toHaveAttribute("aria-valuenow", "192");
    await user.keyboard("{Enter}");
    expect(handle).toHaveAttribute("aria-valuenow", "288");
    expect(window.localStorage.getItem("beamfall.folderPaneWidth")).toBeNull();
  });

  it("moves the handle the way the arrow points on a right-to-left page", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    renderAt("/n/archive/all?view=folders");
    const handle = await screen.findByRole("separator", { name: "Resize folder pane" });
    handle.style.direction = "rtl";
    fireEvent.keyDown(handle, { key: "ArrowLeft" });
    expect(handle).toHaveAttribute("aria-valuenow", "304");
    fireEvent.keyDown(handle, { key: "ArrowRight" });
    expect(handle).toHaveAttribute("aria-valuenow", "288");
  });

  it("resizes from the drawn width when half the split is narrower than the saved one", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => folderFor(request));
    window.localStorage.setItem("beamfall.folderPaneWidth", "640");
    const splitWidth = vi.spyOn(Element.prototype, "clientWidth", "get").mockReturnValue(888);
    try {
      renderAt("/n/archive/all?view=folders");
      const handle = await screen.findByRole("separator", { name: "Resize folder pane" });
      expect(handle).toHaveAttribute("aria-valuenow", "444");
      expect(handle).toHaveAttribute("aria-valuemax", "444");

      // Nothing moves past the cap, so the saved width survives.
      fireEvent.keyDown(handle, { key: "ArrowRight" });
      expect(window.localStorage.getItem("beamfall.folderPaneWidth")).toBe("640");

      fireEvent.pointerDown(handle, { pointerId: 1, button: 0, clientX: 500 });
      fireEvent.pointerMove(handle, { pointerId: 1, clientX: 400 });
      expect(handle).toHaveAttribute("aria-valuenow", "344");
      fireEvent.pointerUp(handle, { pointerId: 1, clientX: 400 });
      expect(window.localStorage.getItem("beamfall.folderPaneWidth")).toBe("344");
    } finally {
      splitWidth.mockRestore();
    }
  });

  it("keeps focus in the one-level pane after a step and drops Loading when a read fails", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/a/Trips") throw new Error("offline");
      return folderFor(request);
    });
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    await user.click(await screen.findByRole("link", { name: "a, 4 items" }));
    const trips = await screen.findByRole("link", { name: "Trips, 1 item" });
    await waitFor(() => expect(screen.getByRole("navigation", { name: "Folders" })).toHaveFocus());

    await user.click(trips);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.queryByText(/^Loading/)).not.toBeInTheDocument();
  });

  it("drops Loading in the one-level pane when the first read fails", async () => {
    vi.mocked(fetchLibraryFolder).mockRejectedValue(new Error("offline"));
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.queryByText(/^Loading/)).not.toBeInTheDocument();
  });

  it("keeps the last level up while the next loads, then starts at its top", async () => {
    let land = () => {};
    const held = new Promise<void>((resolve) => {
      land = resolve;
    });
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/a") await held;
      return folderFor(request);
    });
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders");

    const a = await screen.findByRole("link", { name: "a, 4 items" });
    expect(screen.getByText("Choose a folder to see what's in it.")).toBeInTheDocument();
    const pane = screen.getByRole("navigation", { name: "Folders" });
    const scroller = pane.parentElement as HTMLElement;
    scroller.scrollTop = 120;
    await user.click(a);
    expect(a).toBeInTheDocument();
    expect(a).toHaveAttribute("aria-current", "page");
    expect(scroller.scrollTop).toBe(120);

    // Focus the viewer moved elsewhere meanwhile stays there.
    const handle = screen.getByRole("separator", { name: "Resize folder pane" });
    handle.focus();
    act(() => land());
    await within(pane).findByRole("link", { name: "Trips, 1 item" });
    expect(scroller.scrollTop).toBe(0);
    expect(handle).toHaveFocus();
    expect(screen.queryByText("Choose a folder to see what's in it.")).not.toBeInTheDocument();
  });

  it("keeps the display controls up between two folders with Media", async () => {
    let land = () => {};
    const held = new Promise<void>((resolve) => {
      land = resolve;
    });
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/a/Trips") await held;
      return folderFor(request);
    });
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    await user.click(await screen.findByRole("link", { name: "Trips, 1 item" }));
    expect(screen.queryByRole("link", { name: /Clip m1/ })).not.toBeInTheDocument();
    expect(document.querySelector(".bf-folder-display")).toBeInTheDocument();
    act(() => land());
    await screen.findByRole("link", { name: /Clip m4/ });

    // The root list holds no Media, so there is nothing to lay out.
    await user.click(screen.getByRole("link", { name: "Up to All folders" }));
    await screen.findByRole("link", { name: "b, 1 item" });
    expect(document.querySelector(".bf-folder-display")).not.toBeInTheDocument();
  });

  it("falls back to a leaf folder's own level when its parent's read fails", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      if (request.path === "/a") throw new Error("offline");
      return folderFor(request);
    });
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    renderAt("/n/archive/all?view=folders&folder=%2Fa%2FTrips");

    const pane = await screen.findByRole("navigation", { name: "Folders" });
    expect(within(pane).getByRole("link", { name: "Trips" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(within(pane).getByRole("link", { name: "Up to a" })).toBeInTheDocument();
    expect(within(pane).getByText("No subfolders")).toBeInTheDocument();
  });

  it("re-reads the one-level pane for a leaf opened after engagement changed", async () => {
    let changed = false;
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => {
      const page = folderFor(request);
      if (!changed || request.path !== "/a") return page;
      // The open folder's own re-read never lands; the pane's (one Media) does.
      if (request.limit !== 1) return new Promise<LibraryFolderPage>(() => {});
      return {
        ...page,
        folders: [...page.folders, { path: "/a/New", name: "New", mediaCount: 2 }],
      };
    });
    window.localStorage.setItem("beamfall.folderPaneMode", "list");
    const user = userEvent.setup();
    renderAt("/n/archive/all?view=folders&folder=%2Fa");

    const trips = await screen.findByRole("link", { name: "Trips, 1 item" });
    changed = true;
    act(() => notifyEngagementChanged());
    await user.click(trips);
    expect(await screen.findByRole("link", { name: "New, 2 items" })).toBeInTheDocument();
  });

  it("shows a single-root Library's root expanded", async () => {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => ({
      rootCount: 1,
      path: "/r",
      crumbs: [{ path: "/r", name: "Training" }],
      folders: request.path === "/r/x" ? [] : [{ path: "/r/x", name: "x", mediaCount: 2 }],
      total: 0,
      items: [],
    }));
    renderAt("/n/archive/all?view=folders");

    const tree = await screen.findByRole("tree", { name: "Folder tree" });
    const root = await within(tree).findByRole("treeitem", { name: "Training, 2 items" });
    expect(root).toHaveAttribute("aria-expanded", "true");
    expect(root).toHaveAttribute("aria-selected", "true");
    expect(await within(tree).findByRole("treeitem", { name: "x, 2 items" })).toHaveAttribute(
      "aria-level",
      "2",
    );
  });
});

describe("video click and watch layout (CORE-4977)", () => {
  // /a holds two videos and an image; /b one more video.
  function mixedFolder(request: LibraryFolderRequest): LibraryFolderPage {
    const page = folderFor(request);
    if (request.path === "/a") {
      const items: SourceItem[] = [
        { ...media("v1"), mediaClass: "video" },
        { ...media("p1"), mediaClass: "image" },
        { ...media("v2"), mediaClass: "video" },
      ];
      return { ...page, total: 3, items: request.offset ? [] : items };
    }
    if (request.path === "/b") {
      const items = [{ ...media("v3"), mediaClass: "video" }];
      return { ...page, crumbs: [{ path: "/b", name: "b" }], total: 1, items };
    }
    return page;
  }

  async function openMixed() {
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => mixedFolder(request));
    renderAt("/n/archive/all?view=folders&folder=%2Fa");
    return await screen.findByRole("link", { name: /Clip v1/ });
  }

  it("opens videos where the Library's choice says, and leaves images alone", async () => {
    const user = userEvent.setup();
    expect((await openMixed()).getAttribute("href")).toBe("/view/v1");
    await user.click(screen.getByRole("combobox", { name: "When you click a video" }));
    await user.click(await screen.findByRole("option", { name: "Click plays" }));
    expect(screen.getByRole("link", { name: /Clip v1/ })).toHaveAttribute("href", "/watch/v1");
    expect(screen.getByRole("link", { name: /Clip p1/ })).toHaveAttribute("href", "/view/p1");
    expect(window.localStorage.getItem("beamfall.libraryClick.lib")).toBe("play");
  });

  it("opens details from the list display when chosen", async () => {
    window.localStorage.setItem("beamfall.libraryClick.lib", "details");
    window.localStorage.setItem("beamfall.libraryView.lib", "list");
    expect((await openMixed()).getAttribute("href")).toBe("/media/v1");
  });

  it("retires linked playback before starting an inline video", async () => {
    const clear = vi.fn();
    const spy = vi
      .spyOn(sourceQueue, "useSourceQueue")
      .mockReturnValue({ native: {}, start: vi.fn(), insert: vi.fn(), clear });
    try {
      window.localStorage.setItem("beamfall.libraryWatch.lib", "true");
      fireEvent.click(await openMixed());
      expect(clear).toHaveBeenCalledOnce();
    } finally {
      spy.mockRestore();
    }
  });
  it("plays beside the folders and keeps playing in another folder", async () => {
    const user = userEvent.setup();
    await openMixed();
    await user.click(screen.getByRole("button", { name: "Folders, videos and player" }));
    expect(screen.getByText("Choose a video to play it here.")).toBeInTheDocument();
    const where = screen.getByTestId("where").textContent;
    await user.click(screen.getByRole("link", { name: /Clip v1/ }));
    expect(screen.getByTestId("playing")).toHaveTextContent("v1");
    expect(screen.getByTestId("queue")).toHaveTextContent("v1,v2");
    expect(screen.getByTestId("where").textContent).toBe(where);
    expect(screen.getByRole("link", { name: /Clip v1/ })).toHaveAttribute("aria-current", "true");

    await user.click(screen.getByText("Test next"));
    expect(screen.getByRole("link", { name: /Clip v2/ })).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("link", { name: /Clip v1/ })).not.toHaveAttribute("aria-current");

    await user.click(screen.getByRole("treeitem", { name: /^b/ }));
    await screen.findByRole("link", { name: /Clip v3/ });
    expect(screen.getByTestId("playing")).toHaveTextContent("v2");
  });

  it("queues every loaded video, past the cap for queues kept in history", async () => {
    window.localStorage.setItem("beamfall.libraryWatch.lib", "true");
    const items = Array.from({ length: MAX_QUEUE + 1 }, (_, index) => ({
      ...media(`v${index}`),
      mediaClass: "video",
    }));
    vi.mocked(fetchLibraryFolder).mockImplementation(async (request) => ({
      ...folderFor(request),
      total: items.length,
      items: request.offset ? [] : items,
    }));
    renderAt("/n/archive/all?view=folders&folder=%2Fa");
    fireEvent.click(await screen.findByText("Clip v0"));
    expect(screen.getByTestId("queue").textContent).toBe(items.map((item) => item.id).join(","));
    // Drawing this many rows takes seconds on a busy machine.
  }, 30_000);

  it("stops when another display is chosen, and remembers the layout", async () => {
    const user = userEvent.setup();
    window.localStorage.setItem("beamfall.libraryWatch.lib", "true");
    await user.click(await openMixed());
    expect(screen.getByTestId("playing")).toBeInTheDocument();
    await user.click(screen.getByText("Test stop"));
    expect(screen.queryByTestId("playing")).toBeNull();
    await user.click(screen.getByRole("link", { name: /Clip v1/ }));
    await user.click(screen.getByRole("button", { name: "List" }));
    expect(screen.queryByTestId("playing")).toBeNull();
    expect(window.localStorage.getItem("beamfall.libraryWatch.lib")).toBeNull();
    expect(screen.getByRole("link", { name: /Clip v1/ })).toBeInTheDocument();
  });

  it("leaves a click with a modifier key to the browser", async () => {
    window.localStorage.setItem("beamfall.libraryWatch.lib", "true");
    const row = await openMixed();
    expect(row).toHaveAttribute("href", "/watch/v1");
    // jsdom cannot open tabs; stop its navigation after React has seen the click.
    const stop = (event: Event) => event.preventDefault();
    window.addEventListener("click", stop);
    fireEvent.click(row, { metaKey: true });
    fireEvent.click(row, { ctrlKey: true });
    window.removeEventListener("click", stop);
    expect(screen.queryByTestId("playing")).toBeNull();
  });
});

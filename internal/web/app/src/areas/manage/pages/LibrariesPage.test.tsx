import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetRescansForTest } from "@/components/beamfall/LibraryRescan";
import {
  createLibrary,
  deleteLibrary,
  fetchFolderTree,
  fetchJobs,
  fetchLibraries,
  fetchLibraryTypes,
  fetchPlugins,
  renameManagedPath,
  scanLibrary,
  setLibraryRoots,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { setManifestRefresher } from "@/lib/manifestRefresh";
import { LibrariesPage } from "./LibrariesPage";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/lib/session", () => ({ useSession: vi.fn(() => ({ revealed: false })) }));
vi.mock("@/lib/graphql", () => ({
  createLibrary: vi.fn(),
  createManagedFolder: vi.fn(),
  deleteLibrary: vi.fn(),
  deleteManagedPath: vi.fn(),
  fetchFolderTree: vi.fn(),
  fetchJobs: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchImporters: vi.fn().mockResolvedValue([]),
  fetchLibraryTypes: vi.fn().mockResolvedValue([]),
  fetchPlugins: vi.fn(),
  moveManagedPath: vi.fn(),
  renameManagedPath: vi.fn(),
  restoreManagedPath: vi.fn(),
  scanLibrary: vi.fn(),
  setLibraryPreviewClips: vi.fn(),
  setLibraryShowOnHome: vi.fn(),
  setLibraryWatchHistory: vi.fn(),
  setLibraryRestricted: vi.fn(),
  setLibraryRoots: vi.fn(),
}));

describe("LibrariesPage folder tree", () => {
  let refreshed: ReturnType<typeof vi.fn<() => void>>;

  afterEach(() => setManifestRefresher());

  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    refreshed = vi.fn();
    setManifestRefresher(refreshed);
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/media"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [
        {
          name: "Folder A",
          path: "/media/a",
          kind: "folder",
          size: 0,
          modifiedAt: "",
          children: [
            {
              name: "Child file",
              path: "/media/a/file",
              kind: "file",
              size: 10,
              modifiedAt: "",
            },
          ],
        },
        {
          name: "Folder B",
          path: "/media/b",
          kind: "folder",
          size: 0,
          modifiedAt: "",
          children: [],
        },
      ],
    });
  });

  it("uses the source capability even when the type is hidden or the title changes", async () => {
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      {
        id: "lineup",
        title: "Channels",
        pluginID: "streams",
        capabilities: ["live-source"],
        mediaClasses: ["video"],
        roots: [],
        previewClips: true,
        restricted: false,
      },
    ]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage sourcesOnly renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await userEvent.setup().click(await screen.findByRole("button", { name: /^Channels\b/ }));
    expect(screen.queryByText(/folder|preview clips/i)).toBeNull();
    expect(screen.queryByRole("button", { name: /Rescan/ })).toBeNull();
    expect(screen.getByRole("link", { name: "Live source" })).toHaveAttribute(
      "href",
      "/console/sources#source-lineup",
    );
    expect(fetchFolderTree).not.toHaveBeenCalled();
  });

  it("follows declared folder limits and only offers clips on file video", async () => {
    const base = { previewClips: true, restricted: false, roots: [], mediaClasses: ["video"] };
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      { ...base, id: "a", pluginID: "radio", title: "Radio" },
      { ...base, id: "b", pluginID: "feeds", title: "Subscriptions", mediaClasses: ["audio"] },
      { ...base, id: "c", pluginID: "files", title: "Live TV", roots: ["/local"] },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce([
      {
        pluginID: "radio",
        id: "stations",
        displayName: "Stations",
        setup: { kind: "provider", folders: { min: 0, max: 0 }, fields: null },
      },
      {
        pluginID: "feeds",
        group: "remote",
        id: "subs",
        displayName: "Feeds",
        setup: { kind: "feed", folders: { min: 0, max: 1 }, fields: null },
      },
      {
        pluginID: "files",
        id: "video",
        displayName: "Video",
        setup: { kind: "folder", folders: { min: 1, max: 0 }, fields: null },
      },
    ]);
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage sourcesOnly renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await user.click(await screen.findByRole("button", { name: /^Radio\b/ }));
    expect(screen.queryByText(/add a folder/i)).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Library folders" })).toBeNull();
    expect(screen.queryByText("Live TV")).toBeNull();
    expect(screen.getByRole("link", { name: "Add source" })).toHaveAttribute(
      "href",
      "/console/sources#add-source",
    );
    await user.click(screen.getByRole("button", { name: /^Subscriptions\b/ }));
    expect(screen.getByRole("textbox", { name: "Library folders" })).toBeVisible();
    expect(screen.queryByRole("switch", { name: "Preview clips" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Rescan/ })).toBeNull();
  });

  it("keeps video controls in Libraries regardless of the library title", async () => {
    const base = { roots: ["/local"], previewClips: true, restricted: false };
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      { ...base, id: "c", pluginID: "files", title: "Live TV", mediaClasses: ["video"] },
      {
        ...base,
        id: "d",
        pluginID: "station",
        title: "Channels",
        capabilities: ["live-source"],
        mediaClasses: ["video"],
      },
      { ...base, id: "e", pluginID: "songs", title: "Audio", mediaClasses: ["audio"] },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce([
      {
        pluginID: "files",
        id: "video",
        displayName: "Video",
        setup: { kind: "folder", folders: { min: 1, max: 0 }, fields: null },
      },
    ]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("button", { name: /^Live TV\b/ })).toBeVisible();
    expect(screen.queryByText("Channels")).toBeNull();
    expect(screen.getAllByRole("switch", { name: "Preview clips" })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: "Rescan library" })).toHaveLength(2);
    expect(screen.getByRole("link", { name: "Create Library" })).toHaveAttribute(
      "href",
      "/console/libraries#add-library",
    );
  });

  it("keeps existing media available when the setup catalog fails and offers a retry", async () => {
    vi.mocked(fetchLibraryTypes).mockRejectedValueOnce(new Error("catalog unavailable"));
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("button", { name: /^Library\b/ })).toBeVisible();
    expect(screen.getByText("Could not load the media types.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Create Library" })).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: /try again/i }));
    expect(await screen.findByRole("button", { name: "Create Library" })).toBeEnabled();
  });

  const feedType = {
    pluginID: "combined",
    id: "feed",
    displayName: "Feed",
    group: "remote",
    setup: { kind: "feed", folders: { min: 0, max: 1 }, fields: null },
  };
  const fileType = {
    ...feedType,
    id: "files",
    displayName: "Files",
    group: "local",
    setup: { kind: "folder", folders: { min: 1, max: 0 }, fields: null },
  };
  const saved = {
    id: "saved",
    pluginID: "combined",
    title: "News",
    previewClips: true,
    restricted: false,
    roots: [],
  };

  it.each([
    { label: "missing", types: [{ ...fileType, pluginID: "another" }] },
    { label: "mixed", types: [fileType, feedType] },
  ])(
    "keeps a $label plugin entry reachable without invented controls",
    async ({ types, label }) => {
      vi.mocked(fetchLibraries).mockResolvedValueOnce([saved]);
      vi.mocked(fetchLibraryTypes).mockResolvedValueOnce(types);
      const page = (sourcesOnly: boolean) => (
        <I18nProvider>
          <MemoryRouter>
            <LibrariesPage renameEnabled sourcesOnly={sourcesOnly} />
          </MemoryRouter>
        </I18nProvider>
      );
      const view = render(page(false));
      await userEvent.setup().click(await screen.findByRole("button", { name: /^News\b/ }));
      expect(screen.queryByRole("switch", { name: "Preview clips" })).toBeNull();
      expect(screen.queryByRole("button", { name: /rescan/i })).toBeNull();
      if (label === "missing") expect(screen.queryByText("Library folders")).toBeNull();
      view.rerender(page(true));
      expect(screen.getByRole("button", { name: /^News\b/ })).toBeVisible();
      expect(screen.queryByText("Library folders")).toBeNull();
    },
  );

  it("can replace the last folder of a mixed plugin after removal", async () => {
    vi.mocked(fetchLibraries).mockResolvedValueOnce([{ ...saved, roots: ["/old"] }]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce([feedType, fileType]);
    vi.mocked(setLibraryRoots)
      .mockResolvedValueOnce({ id: saved.id, roots: [] })
      .mockResolvedValueOnce({ id: saved.id, roots: ["/new"] });
    const user = userEvent.setup();
    const { container } = render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await user.click(await screen.findByRole("button", { name: /^News\b/ }));
    await user.click(screen.getByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(setLibraryRoots).toHaveBeenCalledWith(saved.id, []);
    expect(screen.queryByRole("button", { name: /rescan/i })).toBeNull();
    const input = container.querySelector<HTMLInputElement>("#roots-saved");
    if (!input) throw new Error("missing replacement folder input");
    await user.type(input, "/new");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(setLibraryRoots).toHaveBeenLastCalledWith(saved.id, ["/new"]);
    expect(await screen.findByRole("button", { name: "Rescan library" })).toBeEnabled();
  });

  it("rescans saved downloads and file libraries once each, excluding live sources", async () => {
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      { ...saved, roots: ["/downloads"] },
      { ...saved, id: "files", pluginID: null, title: "Files", roots: ["/media"] },
      { ...saved, id: "live", pluginID: "tv", capabilities: ["live-source"], roots: ["/stale"] },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce([feedType]);
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await userEvent
      .setup()
      .click(await screen.findByRole("button", { name: "Rescan all libraries" }));
    expect(scanLibrary).toHaveBeenCalledWith("saved", "/downloads");
    expect(scanLibrary).toHaveBeenCalledWith("files", "/media");
    expect(scanLibrary).toHaveBeenCalledTimes(2);
  });

  it("keeps an optional saved folder on the feed row without an all-libraries scan", async () => {
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      {
        id: "saved",
        title: "Saved",
        pluginID: "feeds",
        mediaClasses: ["audio"],
        roots: ["/saved"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce([
      {
        pluginID: "feeds",
        id: "remote",
        displayName: "Feed",
        group: "remote",
        setup: { kind: "feed", folders: { min: 0, max: 1 }, fields: null },
      },
    ]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage sourcesOnly renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await userEvent.setup().click(await screen.findByRole("button", { name: /^Saved\b/ }));
    expect(screen.getByRole("button", { name: "Rescan library" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Rescan all libraries" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add folder" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Preview clips" })).toBeNull();
  });

  it("keeps unclassified entries reachable without guessing folder or clip support during an outage", async () => {
    vi.mocked(fetchLibraryTypes).mockRejectedValueOnce(new Error("offline"));
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      {
        id: "feed",
        pluginID: "shows",
        title: "News",
        roots: [],
        mediaClasses: ["video"],
        previewClips: true,
        restricted: false,
      },
    ]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage sourcesOnly renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByText("News")).toBeVisible();
    expect(screen.getByText("Could not load the media types.")).toBeVisible();
    expect(screen.queryByText(/folder|preview clips/i)).toBeNull();
    expect(screen.queryByRole("button", { name: /rescan/i })).toBeNull();
  });

  async function openFiles() {
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: /^Library\b/ }));
    await user.click(screen.getByText("Manage files on disk"));
  }

  it("shows the saved path and preserves an unfinished folder edit when collapsed", async () => {
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    const row = await screen.findByRole("button", { name: /^Library\b/ });
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(row).toHaveTextContent("/media");
    expect(screen.queryByRole("button", { name: "Delete library" })).toBeNull();
    await user.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    await user.type(screen.getByRole("textbox", { name: "Library folders" }), "/draft");
    await user.click(row);
    expect(screen.getByText("Unsaved changes")).toBeVisible();
    await user.click(row);
    expect(screen.getByRole("textbox", { name: "Library folders" })).toHaveValue("/draft");
    expect(fetchFolderTree).not.toHaveBeenCalled();
    expect(setLibraryRoots).not.toHaveBeenCalled();
  });

  it("ignores a stale disk tree after the library is closed and reopened", async () => {
    const user = userEvent.setup();
    let finish!: (tree: Awaited<ReturnType<typeof fetchFolderTree>>) => void;
    vi.mocked(fetchFolderTree).mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    await waitFor(() => expect(fetchFolderTree).toHaveBeenCalledTimes(1));
    const row = screen.getByRole("button", { name: /^Library\b/ });
    await user.click(row);
    await user.click(row);
    expect(await screen.findByRole("treeitem", { name: /Folder A/ })).toBeVisible();
    await act(async () =>
      finish({ name: "Old tree", path: "/old", kind: "folder", size: 0, modifiedAt: "" }),
    );
    expect(screen.getByRole("treeitem", { name: /Folder A/ })).toBeVisible();
  });

  it("keeps the browse path stable during a pending file operation", async () => {
    const user = userEvent.setup();
    let finish!: (result: Awaited<ReturnType<typeof renameManagedPath>>) => void;
    vi.mocked(renameManagedPath).mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    await user.click(await screen.findByRole("treeitem", { name: /Child file/ }));
    await user.type(screen.getByRole("textbox", { name: "Rename to" }), "updated");
    await user.click(screen.getByRole("button", { name: "Rename" }));
    expect(renameManagedPath).toHaveBeenCalledWith("library-1", "/media/a/file", "updated");
    await user.dblClick(screen.getByRole("treeitem", { name: /Folder B/ }));
    expect(fetchFolderTree).toHaveBeenCalledTimes(1);
    await act(async () => finish({ path: "/media/a/updated", kind: "file" }));
    expect(fetchFolderTree).toHaveBeenCalledTimes(2);
    await user.dblClick(screen.getByRole("treeitem", { name: /Folder B/ }));
    expect(fetchFolderTree).toHaveBeenLastCalledWith("library-1", "/media/b", 2);
  });

  it("clears the selected disk path when the last folder is removed and replaced", async () => {
    const user = userEvent.setup();
    vi.mocked(setLibraryRoots)
      .mockResolvedValueOnce({ id: "library-1", roots: [] })
      .mockResolvedValueOnce({ id: "library-1", roots: ["/new"] });
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    await user.click(await screen.findByRole("treeitem", { name: /Folder A/ }));
    await user.click(screen.getByText("Manage files on disk"));
    await user.click(screen.getByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByText("Manage files on disk")).toBeNull());
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [{ name: "New root", path: "/new", kind: "folder", size: 0, modifiedAt: "" }],
    });
    await user.type(screen.getByRole("textbox", { name: "Library folders" }), "/new");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await user.click(await screen.findByText("Manage files on disk"));
    await screen.findByRole("treeitem", { name: /New root/ });
    await user.click(screen.getByRole("button", { name: "Scan one folder" }));
    expect(scanLibrary).toHaveBeenCalledWith("library-1", "/new");
  });

  it("explains preview clips and points to the Server console for the rest", async () => {
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("button", { name: "Help: Preview clips" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open library settings" })).toHaveAttribute(
      "href",
      "/console/libraries",
    );
  });

  it("rescans every library from the section header", async () => {
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await user.click(await screen.findByRole("button", { name: "Rescan all libraries" }));
    expect(scanLibrary).toHaveBeenCalledWith("library-1", "/media");
    expect(await screen.findByRole("status", { name: "" })).toHaveTextContent("Scanning");
  });

  it("rescans the folders a save just stored, without a reload", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: [],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(setLibraryRoots).mockResolvedValue({ id: "library-1", roots: ["/fresh"] });
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    const { container } = render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    const rescan = await screen.findByRole("button", { name: "Rescan library" });
    expect(rescan).toBeDisabled();
    expect(screen.getByRole("button", { name: "Rescan all libraries" })).toBeDisabled();
    // An empty Library leads with the folder editor, not the file tools.
    expect(screen.getByText("Library folders")).toBeVisible();
    expect(screen.getByRole("button", { name: "Add folder" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Create folder" })).toBeNull();

    const input = container.querySelector<HTMLInputElement>("#roots-library-1");
    if (!input) throw new Error("roots input missing");
    fireEvent.change(input, { target: { value: "/fresh" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(setLibraryRoots).toHaveBeenCalledWith("library-1", ["/fresh"]));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Rescan library" })).toBeEnabled(),
    );
    expect(screen.getByRole("button", { name: "Rescan all libraries" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Rescan library" }));
    await waitFor(() => expect(scanLibrary).toHaveBeenCalledWith("library-1", "/fresh"));
  });

  it("keeps a folder save confirmed while a retried load is still pending", async () => {
    vi.mocked(fetchLibraryTypes).mockRejectedValueOnce(new Error("catalog unavailable"));
    let finishTypes!: (types: Awaited<ReturnType<typeof fetchLibraryTypes>>) => void;
    vi.mocked(setLibraryRoots).mockResolvedValue({ id: "library-1", roots: ["/media", "/new"] });
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    const retry = await screen.findByRole("button", { name: /try again/i });
    // The retry's library snapshot is the stale one: it still lists only /media.
    vi.mocked(fetchLibraryTypes).mockReturnValueOnce(
      new Promise((resolve) => {
        finishTypes = resolve;
      }),
    );
    await user.click(retry);
    await user.click(screen.getByRole("button", { name: /^Library\b/ }));
    await user.type(screen.getByRole("textbox", { name: "Library folders" }), "/new");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(setLibraryRoots).toHaveBeenCalledWith("library-1", ["/media", "/new"]),
    );
    await act(async () => finishTypes([]));
    expect(screen.getByText("/new")).toBeVisible();
    expect(screen.getByRole("button", { name: /^Library\b/ })).toBeVisible();
  });

  it("deletes a library from its card and reloads the list (CORE-1486)", async () => {
    const first = {
      id: "library-1",
      title: "Library One",
      pluginID: null,
      roots: ["/media"],
      previewClips: true,
      restricted: false,
    };
    const second = { ...first, id: "library-2", title: "Library Two" };
    vi.mocked(fetchLibraries).mockResolvedValueOnce([first, second]).mockResolvedValue([second]);
    vi.mocked(deleteLibrary).mockResolvedValue(undefined);
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );

    const card = (await screen.findByRole("heading", { name: "Library One" })).closest("article");
    if (!card) throw new Error("library card missing");
    await user.click(within(card).getByRole("button", { name: /^Library One\b/ }));
    await user.click(within(card).getByRole("button", { name: "Delete library" }));
    const dialog = screen.getByRole("alertdialog", { name: "Delete Library One?" });
    await user.click(within(dialog).getByRole("button", { name: "Delete library" }));

    expect(deleteLibrary).toHaveBeenCalledWith("library-1");
    await waitFor(() =>
      expect(screen.queryByRole("heading", { name: "Library One" })).not.toBeInTheDocument(),
    );
    expect(fetchLibraries).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("heading", { name: "Library Two" })).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("exposes tree a11y semantics and keyboard selection", async () => {
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    const first = await screen.findByRole("treeitem", { name: /Folder A/ });
    const child = screen.getByRole("treeitem", { name: /Child file/ });
    const last = screen.getByRole("treeitem", { name: /Folder B/ });
    expect(first).toHaveAttribute("aria-expanded", "true");
    expect(first).toHaveAttribute("aria-level", "1");
    expect(child).not.toHaveAttribute("aria-expanded");
    expect(child).toHaveAttribute("aria-level", "2");
    expect(last).not.toHaveAttribute("aria-expanded");

    fireEvent.keyDown(child, { key: "Enter" });
    await waitFor(() => expect(child).toHaveAttribute("aria-selected", "true"));

    fireEvent.keyDown(first, { key: " " });
    await waitFor(() => expect(first).toHaveAttribute("aria-selected", "true"));
    expect(child).toHaveAttribute("aria-selected", "false");
  });

  it("shows no item count for a folder the bounded tree did not read (CORE-1140)", async () => {
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [
        {
          name: "Films",
          path: "/media/films",
          kind: "folder",
          size: 0,
          modifiedAt: "",
          children: [
            { name: "Deep", path: "/media/films/deep", kind: "folder", size: 0, modifiedAt: "" },
          ],
        },
      ],
    });
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    const films = await screen.findByRole("treeitem", { name: /Films/ });
    const deep = screen.getByRole("treeitem", { name: /Deep/ });
    expect(films).toHaveTextContent("1 items");
    expect(deep).not.toHaveTextContent(/items/);
    expect(deep).not.toHaveAttribute("aria-expanded");
  });

  it("provides roving focus and complete tree arrow-key navigation", async () => {
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    await openFiles();
    const first = await screen.findByRole("treeitem", { name: /Folder A/ });
    const child = screen.getByRole("treeitem", { name: /Child file/ });
    const last = screen.getByRole("treeitem", { name: /Folder B/ });
    await waitFor(() => expect(first).toHaveAttribute("tabindex", "0"));
    expect(child).toHaveAttribute("tabindex", "-1");
    expect(last).toHaveAttribute("tabindex", "-1");

    first.focus();
    await user.keyboard("{ArrowRight}");
    expect(child).toHaveFocus();
    await user.keyboard("{ArrowRight}");
    expect(child).toHaveFocus();
    await user.keyboard("{ArrowLeft}");
    expect(first).toHaveFocus();
    await user.keyboard("{End}");
    expect(last).toHaveFocus();
    await user.keyboard("{Home}");
    expect(first).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(child).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(first).toHaveFocus();

    expect(screen.getAllByRole("treeitem").filter((item) => item.tabIndex === 0)).toHaveLength(1);
  });

  it("creates a library, requests a manifest refresh, and reloads the list", async () => {
    const existing = {
      id: "library-1",
      title: "Library",
      pluginID: null,
      roots: ["/media"],
      previewClips: true,
      restricted: false,
    };
    const created = {
      id: "library-2",
      title: "Music",
      pluginID: null,
      roots: [],
      previewClips: true,
      restricted: false,
    };
    vi.mocked(fetchLibraries)
      .mockResolvedValueOnce([existing])
      .mockResolvedValue([existing, created]);
    vi.mocked(createLibrary).mockResolvedValue({
      id: created.id,
      title: created.title,
      pluginID: created.pluginID,
    });
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );

    await screen.findByRole("heading", { name: "Library" });
    await user.click(screen.getByRole("button", { name: "Create Library" }));
    await user.type(screen.getByLabelText("Title"), "Music");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    await waitFor(() => expect(createLibrary).toHaveBeenCalledWith("Music", null));
    expect(refreshed).toHaveBeenCalledTimes(1);
    expect(await screen.findByRole("heading", { name: "Music" })).toBeInTheDocument();
  });

  it("shows the error and does not refresh the manifest when library creation fails", async () => {
    vi.mocked(createLibrary).mockRejectedValueOnce(new Error("duplicate library"));
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );

    await screen.findByRole("heading", { name: "Library" });
    await user.click(screen.getByRole("button", { name: "Create Library" }));
    await user.type(screen.getByLabelText("Title"), "Music");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("duplicate library");
    expect(refreshed).not.toHaveBeenCalled();
  });
});

describe("LibrariesPage CORE-0060 recovery", () => {
  it("offers Try again when the Libraries fails to load (CORE-0060)", async () => {
    vi.mocked(fetchLibraries).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByText("Libraries are unavailable.")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText("Libraries are unavailable.")).not.toBeInTheDocument(),
    );
    expect(vi.mocked(fetchLibraries).mock.calls.length).toBeGreaterThanOrEqual(2);
  });

  it("renders the not-answering source health note on a Library row (CORE-4556)", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "NAS Films",
        pluginID: null,
        roots: ["/mnt/nas"],
        previewClips: true,
        restricted: false,
        sourceHealth: { state: "notAnswering", lastSuccessAt: "2026-07-01T12:00:00Z" },
      },
    ]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchJobs).mockResolvedValue([]);
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [],
    });
    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("heading", { name: "NAS Films" })).toBeInTheDocument();
    expect(screen.getByText(/Not answering since/)).toHaveAttribute("role", "status");
  });
});

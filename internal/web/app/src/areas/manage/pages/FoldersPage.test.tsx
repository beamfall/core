import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { resetRescansForTest } from "@/components/beamfall/LibraryRescan";
import {
  createManagedFolder,
  deleteManagedPath,
  fetchFolderTree,
  fetchJobs,
  fetchLibraries,
  fetchLibraryTypes,
  fetchPlugins,
  moveManagedPath,
  renameManagedPath,
  restoreManagedPath,
  scanLibrary,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { FoldersPage } from "./FoldersPage";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("@/lib/session", () => ({ useSession: vi.fn(() => ({ revealed: false })) }));
vi.mock("@/lib/graphql", () => ({
  createManagedFolder: vi.fn(),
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
}));

function renderPage(renameEnabled = true) {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <FoldersPage renameEnabled={renameEnabled} />
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("FoldersPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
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

  const saved = {
    id: "saved",
    pluginID: "combined",
    title: "News",
    previewClips: true,
    restricted: false,
    roots: [],
  };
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

  it("shows saved folders read-only and points to the Library's setup", async () => {
    renderPage();
    const row = await screen.findByRole("button", { name: /^Library\b/ });
    // The only Library opens by itself, with its file tools in reach.
    expect(row).toHaveAttribute("aria-expanded", "true");
    expect(
      within(screen.getByRole("list", { name: "Library folders" })).getByText("/media"),
    ).toBeVisible();
    expect(await screen.findByRole("treeitem", { name: /Folder A/ })).toBeVisible();
    expect(screen.getByRole("link", { name: "open the Library's setup" })).toHaveAttribute(
      "href",
      "/console/libraries#folders-library-1",
    );
    expect(screen.getByRole("link", { name: "Open library settings" })).toHaveAttribute(
      "href",
      "/console/libraries",
    );
    expect(screen.queryByRole("textbox", { name: "Library folders" })).toBeNull();
    expect(screen.queryByRole("switch")).toBeNull();
    for (const name of ["Remove", "Add folder", "Delete library", "Create Library"]) {
      expect(screen.queryByRole("button", { name })).toBeNull();
    }
  });

  it("keeps several Libraries folded and reads a folder tree only when one opens", async () => {
    const library = { previewClips: true, restricted: false, pluginID: null };
    vi.mocked(fetchLibraries).mockResolvedValue([
      { ...library, id: "library-1", title: "Library One", roots: ["/media"] },
      { ...library, id: "library-2", title: "Library Two", roots: ["/other"] },
    ]);
    renderPage();
    const row = await screen.findByRole("button", { name: /^Library One\b/ });
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(row).toHaveTextContent("/media");
    expect(fetchFolderTree).not.toHaveBeenCalled();
    await userEvent.setup().click(row);
    await waitFor(() => expect(fetchFolderTree).toHaveBeenCalledWith("library-1", undefined, 2));
    expect(fetchFolderTree).toHaveBeenCalledTimes(1);
  });

  it("opens a Library with no folder to say where to add one", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([{ ...saved, pluginID: null, title: "Library" }]);
    renderPage();
    expect(await screen.findByRole("link", { name: "open the Library's setup" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Rescan library" })).toBeDisabled();
    expect(screen.queryByRole("region", { name: "Manage files on disk" })).toBeNull();
    expect(fetchFolderTree).not.toHaveBeenCalled();
  });

  it("leaves live sources to their own page whatever their title", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      { ...saved, id: "files", pluginID: null, title: "Live TV", roots: ["/local"] },
      {
        ...saved,
        id: "live",
        pluginID: "station",
        title: "Channels",
        capabilities: ["live-source"],
      },
    ]);
    renderPage();
    expect(await screen.findByRole("button", { name: /^Live TV\b/ })).toBeVisible();
    expect(screen.queryByText("Channels")).toBeNull();
  });

  it("keeps the disk tools of a feed Library that saves downloads", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      { ...saved, roots: ["/downloads"] },
      { ...saved, id: "streamed", title: "Streamed only" },
      { ...saved, id: "files", pluginID: null, title: "Files", roots: ["/media"] },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([feedType]);
    renderPage();
    await userEvent.setup().click(await screen.findByRole("button", { name: /^News\b/ }));
    expect(await screen.findByRole("region", { name: "Manage files on disk" })).toBeVisible();
    expect(screen.queryByText("Streamed only")).toBeNull();
  });

  it("keeps existing media available when the setup catalog fails and offers a retry", async () => {
    vi.mocked(fetchLibraryTypes).mockRejectedValueOnce(new Error("catalog unavailable"));
    renderPage();
    expect(await screen.findByRole("button", { name: /^Library\b/ })).toBeVisible();
    expect(screen.getByText("Could not load the media types.")).toBeVisible();
    await userEvent.setup().click(screen.getByRole("button", { name: /try again/i }));
    await waitFor(() => expect(screen.queryByText("Could not load the media types.")).toBeNull());
  });

  it.each([
    { label: "missing", types: [{ ...fileType, pluginID: "another" }] },
    { label: "mixed", types: [fileType, feedType] },
  ])("keeps a $label plugin entry reachable without invented controls", async ({ types }) => {
    vi.mocked(fetchLibraries).mockResolvedValueOnce([saved]);
    vi.mocked(fetchLibraryTypes).mockResolvedValueOnce(types);
    renderPage();
    expect(await screen.findByRole("button", { name: /^News\b/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /rescan/i })).toBeNull();
    expect(screen.queryByRole("region", { name: "Manage files on disk" })).toBeNull();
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
    renderPage();
    await userEvent
      .setup()
      .click(await screen.findByRole("button", { name: "Rescan all libraries" }));
    expect(scanLibrary).toHaveBeenCalledWith("saved", "/downloads");
    expect(scanLibrary).toHaveBeenCalledWith("files", "/media");
    expect(scanLibrary).toHaveBeenCalledTimes(2);
  });

  it("ignores a stale disk tree after the library is closed and reopened", async () => {
    const user = userEvent.setup();
    let finish!: (tree: Awaited<ReturnType<typeof fetchFolderTree>>) => void;
    vi.mocked(fetchFolderTree).mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    renderPage();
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
    renderPage();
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

  it("scans only the selected folder", async () => {
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("treeitem", { name: /Folder B/ }));
    await user.click(screen.getByRole("button", { name: "Scan one folder" }));
    expect(scanLibrary).toHaveBeenCalledExactlyOnceWith("library-1", "/media/b");
  });

  it("creates a folder in the selected one and moves the selection to it", async () => {
    vi.mocked(createManagedFolder).mockResolvedValue({ path: "/media/b/new", kind: "folder" });
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("treeitem", { name: /Folder B/ }));
    await user.type(screen.getByRole("textbox", { name: "New folder name" }), "new");
    await user.click(screen.getByRole("button", { name: "Create folder" }));
    expect(createManagedFolder).toHaveBeenCalledWith("library-1", "/media/b", "new");
    expect(await screen.findByText("/media/b/new")).toBeVisible();
    expect(fetchFolderTree).toHaveBeenCalledTimes(2);
  });

  it("shows why a move was refused and keeps the destination", async () => {
    vi.mocked(moveManagedPath).mockRejectedValue(new Error("destination exists"));
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("treeitem", { name: /Child file/ }));
    const destination = screen.getByRole("textbox", { name: "Destination folder" });
    await user.type(destination, "/media/b");
    await user.click(screen.getByRole("button", { name: "Move" }));
    expect(moveManagedPath).toHaveBeenCalledWith("library-1", "/media/a/file", "/media/b");
    expect(await screen.findByText("destination exists")).toBeVisible();
    expect(destination).toHaveValue("/media/b");
  });

  it("asks before moving a file to the trash, then restores it", async () => {
    vi.mocked(deleteManagedPath).mockResolvedValue({
      trashID: "trash-1",
      originalPath: "/media/a/file",
      kind: "file",
    });
    vi.mocked(restoreManagedPath).mockResolvedValue({ path: "/media/a/file", kind: "file" });
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("treeitem", { name: /Child file/ }));
    expect(screen.getByRole("button", { name: "Restore" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Delete" }));
    const dialog = screen.getByRole("alertdialog");
    expect(within(dialog).getByText("Delete this managed folder or file?")).toBeVisible();
    expect(deleteManagedPath).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(deleteManagedPath).toHaveBeenCalledWith("library-1", "/media/a/file");
    await waitFor(() => expect(screen.getByRole("button", { name: "Restore" })).toBeEnabled());
    await user.click(screen.getByRole("button", { name: "Restore" }));
    expect(restoreManagedPath).toHaveBeenCalledWith("library-1", "trash-1");
    await waitFor(() => expect(screen.getByRole("button", { name: "Restore" })).toBeDisabled());
  });

  it("keeps Rename off when the server does not offer it", async () => {
    const user = userEvent.setup();
    renderPage(false);
    await user.click(await screen.findByRole("treeitem", { name: /Child file/ }));
    await user.type(screen.getByRole("textbox", { name: "Rename to" }), "updated");
    expect(screen.getByRole("button", { name: "Rename" })).toBeDisabled();
  });

  it("rescans every library from the section header", async () => {
    vi.mocked(scanLibrary).mockResolvedValue({ id: "job-1", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Rescan all libraries" }));
    expect(scanLibrary).toHaveBeenCalledWith("library-1", "/media");
    expect(await screen.findByRole("status", { name: "" })).toHaveTextContent("Scanning");
  });

  it("exposes tree a11y semantics and keyboard selection", async () => {
    renderPage();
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
    renderPage();
    const films = await screen.findByRole("treeitem", { name: /Films/ });
    const deep = screen.getByRole("treeitem", { name: /Deep/ });
    expect(films).toHaveTextContent("1 items");
    expect(deep).not.toHaveTextContent(/items/);
    expect(deep).not.toHaveAttribute("aria-expanded");
  });

  it("provides roving focus and complete tree arrow-key navigation", async () => {
    const user = userEvent.setup();
    renderPage();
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

  it("offers Try again when the Libraries fails to load (CORE-0060)", async () => {
    vi.mocked(fetchLibraries).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPage();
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
    renderPage();
    expect(await screen.findByRole("heading", { name: "NAS Films" })).toBeInTheDocument();
    expect(screen.getByText(/Not answering since/)).toHaveAttribute("role", "status");
  });
});

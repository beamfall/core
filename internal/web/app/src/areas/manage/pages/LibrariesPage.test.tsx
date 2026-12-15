import "@testing-library/jest-dom/vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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
  fetchPlugins,
  scanLibrary,
  setLibraryRoots,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { setManifestRefresher } from "@/lib/manifestRefresh";
import { type SessionState, useSession } from "@/lib/session";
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
  fetchPlugins: vi.fn(),
  moveManagedPath: vi.fn(),
  renameManagedPath: vi.fn(),
  restoreManagedPath: vi.fn(),
  scanLibrary: vi.fn(),
  setLibraryPreviewClips: vi.fn(),
  setLibraryShowOnHome: vi.fn(),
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
});

describe("LibrariesPage preview clips visibility", () => {
  it("hides Preview clips header switch when manifest supportsPreviewClips is false", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-films",
        title: "Films",
        pluginID: "filmtv",
        roots: ["/media/films"],
        previewClips: true,
        restricted: false,
      },
      {
        id: "lib-music",
        title: "Music",
        pluginID: "music",
        roots: ["/media/music"],
        previewClips: false,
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
      children: [],
    });
    vi.mocked(useSession).mockReturnValue({
      revealed: false,
      manifest: {
        profileID: "profile-default",
        revealed: false,
        generatedAt: "2026-12-15T00:00:00Z",
        libraries: [
          {
            id: "lib-films",
            title: "Films",
            pluginID: "filmtv",
            previewClips: true,
            supportsPreviewClips: true,
          },
          {
            id: "lib-music",
            title: "Music",
            pluginID: "music",
            previewClips: false,
            supportsPreviewClips: false,
          },
        ],
        navigation: [],
        layouts: [],
        theme: {} as NonNullable<SessionState["manifest"]>["theme"],
      },
    } as unknown as SessionState);

    render(
      <I18nProvider>
        <MemoryRouter>
          <LibrariesPage renameEnabled />
        </MemoryRouter>
      </I18nProvider>,
    );

    const filmsCard = (await screen.findByRole("heading", { name: "Films" })).closest("article")!;
    const musicCard = (await screen.findByRole("heading", { name: "Music" })).closest("article")!;
    expect(within(filmsCard).getByRole("switch", { name: "Preview clips" })).toBeInTheDocument();
    expect(within(musicCard).queryByRole("switch", { name: "Preview clips" })).toBeNull();
    vi.mocked(useSession).mockReturnValue({ revealed: false } as SessionState);
  });
});

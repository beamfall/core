import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { uploadMediaArtwork } from "@/lib/api";
import { clearCullMarks } from "@/lib/cullMarks";
import {
  applyFilePlan,
  applyParseFilenames,
  assignTag,
  auditLibraryDiskHygiene,
  createManagedFolder,
  createTag,
  editMediaMetadata,
  fetchArtworkCandidates,
  fetchFileManagementPolicy,
  fetchFolderMetadata,
  fetchLibraries,
  fetchMediaManagerFolderTree,
  fetchMediaManagerItems,
  fetchMediaMetadata,
  fetchRecentBatches,
  fetchTagAssignments,
  fetchTags,
  pinArtworkCandidate,
  previewFilePlan,
  previewParseFilenames,
  restoreMedia,
  setFileManagementPolicy,
  setFolderMetadata,
  setMediaFieldLock,
  trashMedia,
  undoBatch,
  uploadFolderArtwork,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { SessionContext } from "@/lib/sessionContext";
import { commitMediaUploads, openMediaUpload, sendMediaUpload } from "../lib/mediaUpload";
import { planMediaUploads } from "../lib/smartUploadPlanner";
import { MediaManagerPage } from "./MediaManagerPage";

vi.mock("@/lib/api", () => ({
  uploadMediaArtwork: vi.fn(),
}));

vi.mock("@/lib/graphql", () => ({
  fetchLibraries: vi.fn(),
  fetchMediaManagerFolderTree: vi.fn(),
  fetchMediaManagerItems: vi.fn(),
  createManagedFolder: vi.fn(),
  trashMedia: vi.fn(),
  restoreMedia: vi.fn(),
  fetchFolderMetadata: vi.fn(),
  setFileManagementPolicy: vi.fn(),
  setFolderMetadata: vi.fn(),
  uploadFolderArtwork: vi.fn(),
  fetchMediaMetadata: vi.fn(),
  editMediaMetadata: vi.fn(),
  setMediaFieldLock: vi.fn(),
  fetchTags: vi.fn(),
  createTag: vi.fn(),
  fetchTagAssignments: vi.fn(),
  assignTag: vi.fn(),
  unassignTag: vi.fn(),
  fetchArtworkCandidates: vi.fn(),
  pinArtworkCandidate: vi.fn(),
  fetchRecentBatches: vi.fn(),
  auditLibraryDiskHygiene: vi.fn(),
  fetchFileManagementPolicy: vi.fn(),
  previewFilePlan: vi.fn(),
  applyFilePlan: vi.fn(),
  previewParseFilenames: vi.fn(),
  applyParseFilenames: vi.fn(),
  undoBatch: vi.fn(),
}));

vi.mock("../lib/mediaUpload", () => ({
  droppedRelativeDir: vi.fn(() => ""),
  openMediaUpload: vi.fn(),
  sendMediaUpload: vi.fn(),
  commitMediaUploads: vi.fn(),
  forgetMediaUpload: vi.fn(),
}));

vi.mock("../lib/smartUploadPlanner", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/smartUploadPlanner")>();
  return {
    ...actual,
    planMediaUploads: vi.fn(),
  };
});

const DISK_SPEC = {
  storageBacked: true,
  capabilities: [
    "manage.files.browse",
    "manage.files.rename",
    "manage.files.move",
    "manage.files.organize",
    "manage.files.trash",
  ],
  presets: [],
};

const SAMPLE_TREE = {
  name: "Films",
  path: "",
  relativePath: "",
  size: 0,
  modifiedAt: "2026-12-01T00:00:00Z",
  itemCount: 2,
  unmatchedCount: 1,
  missingArtworkCount: 1,
  children: [
    {
      name: "root",
      path: "/media/films",
      relativePath: ".",
      size: 0,
      modifiedAt: "2026-12-01T00:00:00Z",
      itemCount: 2,
      unmatchedCount: 1,
      missingArtworkCount: 1,
      children: [
        {
          name: "Inbox",
          path: "/media/films/Inbox",
          relativePath: "Inbox",
          size: 0,
          modifiedAt: "2026-12-01T00:00:00Z",
          itemCount: 1,
          unmatchedCount: 1,
          missingArtworkCount: 1,
          children: [],
        },
        {
          name: "Archive",
          path: "/media/films/Archive",
          relativePath: "Archive",
          size: 0,
          modifiedAt: "2026-12-01T00:00:00Z",
          itemCount: 1,
          unmatchedCount: 0,
          missingArtworkCount: 0,
          children: [],
        },
      ],
    },
  ],
};

const SAMPLE_ITEMS = [
  {
    id: "m-1",
    libraryID: "lib-1",
    title: "Solaris",
    sortTitle: "Solaris",
    year: 1972,
    summary: "Orbital station",
    kind: "video",
    mediaClass: "video",
    filePath: "/media/films/Inbox/Solaris (1972).mkv",
    fileName: "Solaris (1972).mkv",
    folderPath: "/media/films/Inbox",
    sizeBytes: 2048,
    artworkURL: "",
    unmatched: true,
    missingArtwork: true,
    tags: [],
    lockedFields: [],
  },
];

const applied = {
  batchID: "b1",
  planHash: "reviewed",
  kind: "rename",
  appliedCount: 1,
  skippedCount: 0,
  sidecarCount: 1,
  reversible: true,
};
async function confirmPlan() {
  const apply = await screen.findByRole("button", { name: "Apply (1)" });
  expect(applyFilePlan).not.toHaveBeenCalled();
  fireEvent.click(apply);
  expect(applyFilePlan).toHaveBeenCalledWith({
    libraryID: "lib-1",
    planHash: "reviewed",
    excludedActionIDs: [],
    collisionPolicy: "fail",
  });
}

function renderPage(path = "/", session = { profileID: "p1", revealed: false }) {
  return render(
    <I18nProvider>
      <SessionContext.Provider value={{ session } as never}>
        <MemoryRouter initialEntries={[path]}>
          <MediaManagerPage />
        </MemoryRouter>
      </SessionContext.Provider>
    </I18nProvider>,
  );
}

const twoLibraries = () =>
  vi
    .mocked(fetchLibraries)
    .mockResolvedValue([
      { id: "lib-a", title: "Library A", roots: [], fileManagementSpec: DISK_SPEC } as never,
      { id: "lib-b", title: "Library B", roots: [], fileManagementSpec: DISK_SPEC } as never,
    ]);

async function openLibrary(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(screen.getByRole("combobox", { name: "Library" }));
  await user.click(await screen.findByRole("option", { name }));
}

const manyItems = (count: number) =>
  Array.from({ length: count }, (_, i) => ({
    ...SAMPLE_ITEMS[0],
    id: `n-${i + 1}`,
    title: `Item ${i + 1}`,
    filePath: `/media/films/${i + 1}.mkv`,
    fileName: `${i + 1}.mkv`,
  }));

describe("MediaManagerPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    clearCullMarks();
    vi.mocked(previewFilePlan).mockImplementation(async ({ libraryID, kind, renames, paths }) => ({
      libraryID,
      kind,
      planHash: "reviewed",
      hasConflicts: false,
      actions: [
        {
          id: "act-0",
          kind,
          oldPath: renames?.[0].path ?? paths?.[0] ?? "",
          newPath: "/media/films/Renamed",
          conflict: false,
          sidecars: ["/media/films/Solaris.en.srt"],
        },
      ],
      summary: {
        totalActions: 1,
        moveCount: 0,
        renameCount: 0,
        tagWriteCount: 0,
        sidecarCount: 1,
        conflictCount: 0,
      },
    }));
    vi.mocked(applyFilePlan).mockReset().mockResolvedValue(applied);
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-1",
        title: "Films",
        restricted: false,
        encrypted: false,
        sealed: false,
        showOnHome: true,
        previewClips: false,
        roots: ["/media/films"],
        fileManagementSpec: DISK_SPEC,
      } as never,
    ]);
    vi.mocked(fetchMediaManagerFolderTree).mockResolvedValue(SAMPLE_TREE);
    vi.mocked(fetchMediaManagerItems).mockResolvedValue({
      total: SAMPLE_ITEMS.length,
      items: SAMPLE_ITEMS,
    });
    vi.mocked(fetchMediaMetadata).mockResolvedValue({
      mediaID: "m-1",
      title: "Solaris",
      sortTitle: "Solaris",
      summary: "Orbital station",
      year: 1972,
      refreshable: false,
      locks: [{ field: "title", locked: false }],
      operatorOrdinal: null,
    });
    vi.mocked(fetchTagAssignments).mockResolvedValue({
      targetType: "media",
      targetID: "m-1",
      libraryID: "lib-1",
      tags: [],
    });
    vi.mocked(fetchTags).mockResolvedValue([]);
    vi.mocked(fetchArtworkCandidates).mockResolvedValue([]);
    vi.mocked(fetchRecentBatches).mockResolvedValue([]);
    vi.mocked(auditLibraryDiskHygiene).mockResolvedValue({
      libraryID: "lib-1",
      auditedAt: "2026-12-23T12:00:00Z",
      tagDriftCount: 0,
      nonStandardPathCount: 0,
      duplicateCount: 0,
      orphanSidecarCount: 0,
      findings: [],
    });
    vi.mocked(fetchFileManagementPolicy).mockResolvedValue({
      libraryID: "lib-1",
      tagWritebackMode: "off",
      defaultCollisionPolicy: "fail",
      pruneEmptyDirs: true,
      coupleSidecars: true,
    });
    vi.mocked(fetchFolderMetadata).mockResolvedValue({
      libraryID: "lib-1",
      path: "/media/films/Inbox",
      relativePath: "Inbox",
      title: "",
      sortTitle: "",
      summary: "",
      year: 0,
      tags: [],
      fieldLocks: [],
      coverURL: "",
    });
  });

  it("renders 3-pane workspace, inspects items and folders, and filters cleanup tabs", async () => {
    const user = userEvent.setup();
    renderPage();

    expect(await screen.findByText("Solaris")).toBeInTheDocument();
    expect(screen.getByTestId("folder-node-Inbox")).toBeInTheDocument();

    // Inspect media item in Right Pane
    await user.click(screen.getByText("Solaris"));
    expect(await screen.findByLabelText("Display title")).toHaveValue("Solaris");

    vi.mocked(editMediaMetadata).mockResolvedValue({
      mediaID: "m-1",
      title: "Solaris (Criterion)",
      sortTitle: "Solaris",
      summary: "Orbital station",
      year: 1972,
      refreshable: false,
      locks: [{ field: "title", locked: true }],
      operatorOrdinal: null,
    });
    await user.clear(screen.getByLabelText("Display title"));
    await user.type(screen.getByLabelText("Display title"), "Solaris (Criterion)");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(editMediaMetadata).toHaveBeenCalledWith(
        "m-1",
        expect.objectContaining({ title: "Solaris (Criterion)" }),
      ),
    );

    // Add tag in Right Pane
    vi.mocked(createTag).mockResolvedValue({
      id: "tag-1",
      name: "Sci-Fi",
      createdAt: "2026-12-01T00:00:00Z",
      updatedAt: "2026-12-01T00:00:00Z",
      assignmentCount: 0,
    });
    vi.mocked(assignTag).mockResolvedValue({
      targetType: "media",
      targetID: "m-1",
      libraryID: "lib-1",
      tags: [
        {
          id: "tag-1",
          name: "Sci-Fi",
          createdAt: "2026-12-01T00:00:00Z",
          updatedAt: "2026-12-01T00:00:00Z",
          assignmentCount: 1,
        },
      ],
    });
    await user.type(screen.getByPlaceholderText("Add tag name"), "Sci-Fi");
    await user.click(screen.getByRole("button", { name: "Add tag" }));
    await waitFor(() => expect(assignTag).toHaveBeenCalledWith("tag-1", "media", "m-1"));

    // Select a folder to inspect folder metadata & upload folder cover
    await user.click(screen.getByText("Inbox"));
    expect(await screen.findByText("/media/films/Inbox")).toBeInTheDocument();
    vi.mocked(setFolderMetadata).mockResolvedValue({
      libraryID: "lib-1",
      path: "/media/films/Inbox",
      relativePath: "Inbox",
      title: "Incoming Reels",
      sortTitle: "",
      summary: "Needs review",
      year: 2026,
      tags: ["inbox"],
      fieldLocks: ["title"],
      coverURL: "",
    });
    await user.type(screen.getByLabelText("Display title"), "Incoming Reels");
    await user.click(screen.getByRole("button", { name: "Save folder metadata" }));
    await waitFor(() =>
      expect(setFolderMetadata).toHaveBeenCalledWith(
        expect.objectContaining({
          libraryID: "lib-1",
          folderPath: "/media/films/Inbox",
          title: "Incoming Reels",
        }),
      ),
    );

    // Switch cleanup filter to Trash and restore
    vi.mocked(fetchMediaManagerItems).mockResolvedValueOnce({
      total: 1,
      items: [{ ...SAMPLE_ITEMS[0], trashedAt: "2026-12-02T00:00:00Z" }],
    });
    vi.mocked(restoreMedia).mockResolvedValue([]);
    await user.click(screen.getByRole("tab", { name: "Trash" }));
    const restoreBtn = await screen.findByRole("button", { name: "Restore" });
    await user.click(restoreBtn);
    await waitFor(() => expect(restoreMedia).toHaveBeenCalledWith("m-1"));
  });

  // Rows repeat so a full page stays cheap to render: files 0 to 4 fill the first
  // 120, then 120 to 124 follow. The request ranges are what these tests check.
  const page = (from: number, count: number) =>
    Array.from({ length: count }, (_, index) => {
      const at = from + index;
      const file = at < 120 ? at % 5 : at;
      return { ...SAMPLE_ITEMS[0], id: `media-page-${file}`, title: `File ${file}` };
    });

  it("loads the files past the first page", async () => {
    vi.mocked(fetchMediaManagerItems).mockImplementation(async ({ offset }) =>
      offset ? { items: page(120, 5), total: 125 } : { items: page(0, 120), total: 125 },
    );
    render(
      <MemoryRouter>
        <I18nProvider>
          <MediaManagerPage />
        </I18nProvider>
      </MemoryRouter>,
    );
    expect(await screen.findByText("5 of 125 items")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("10 of 125 items")).toBeInTheDocument();
    expect(screen.getByText("File 124")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  });

  it("says when a later page fails, and keeps every loaded file on a refresh", async () => {
    let fail = true;
    vi.mocked(fetchMediaManagerItems).mockImplementation(async ({ offset = 0, limit = 120 }) => {
      if (offset > 0 && fail) throw new Error("offline");
      return { items: page(offset, Math.min(limit, 125 - offset)), total: 125 };
    });
    vi.mocked(trashMedia).mockResolvedValue(undefined);
    renderPage();
    expect(await screen.findByText("5 of 125 items")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("Could not load more items. Try again.")).toBeInTheDocument();
    expect(screen.getByText("File 4")).toBeInTheDocument();

    fail = false;
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("10 of 125 items")).toBeInTheDocument();
    expect(screen.queryByText("Could not load more items. Try again.")).not.toBeInTheDocument();

    fireEvent.click(screen.getAllByRole("button", { name: /Move to trash/ })[0]);
    await confirmPlan();
    await waitFor(() =>
      expect(fetchMediaManagerItems).toHaveBeenLastCalledWith(
        expect.objectContaining({ offset: 0, limit: 125 }),
      ),
    );
    expect(await screen.findByText("File 124")).toBeInTheDocument();
  });

  it("refreshes a list longer than one server answer in several requests", async () => {
    // Five distinct files stand in for 510 rows: the request ranges are what matter here.
    const row = (index: number) => ({
      ...SAMPLE_ITEMS[0],
      id: `media-page-${index % 5}`,
      title: `File ${index % 5}`,
    });
    vi.mocked(fetchMediaManagerItems).mockImplementation(async ({ offset = 0, limit = 120 }) => {
      // The first "Load more" answer carries the rest, to reach the end in one step.
      const count = offset === 120 ? 390 : Math.min(limit, 510 - offset);
      return { items: Array.from({ length: count }, (_, i) => row(offset + i)), total: 510 };
    });
    vi.mocked(trashMedia).mockResolvedValue(undefined);
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Load more" }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument(),
    );
    vi.mocked(fetchMediaManagerItems).mockClear();

    fireEvent.click(screen.getAllByRole("button", { name: /Move to trash/ })[0]);
    await confirmPlan();
    await waitFor(() => expect(fetchMediaManagerItems).toHaveBeenCalledTimes(2));
    expect(fetchMediaManagerItems).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ offset: 0, limit: 500 }),
    );
    expect(fetchMediaManagerItems).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({ offset: 500, limit: 10 }),
    );
    expect(await screen.findByText("File 4")).toBeInTheDocument();
  });

  const FILTERED = {
    ...SAMPLE_ITEMS[0],
    id: "m-2",
    title: "Stalker",
    filePath: "/media/Stalker.mkv",
  };

  it("selects nothing while the next list is still loading", async () => {
    vi.mocked(fetchMediaManagerItems).mockImplementation(({ filter }) =>
      filter === "unmatched"
        ? new Promise(() => {})
        : Promise.resolve({ items: SAMPLE_ITEMS, total: 1 }),
    );
    renderPage();
    expect(await screen.findByText("Solaris")).toBeInTheDocument();
    const selectAll = screen.getByRole("button", { name: "Select all" });
    fireEvent.click(selectAll);
    expect(screen.getByText(/^1 selected/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: /Unmatched/ }));
    await waitFor(() => expect(screen.queryByText("Solaris")).not.toBeInTheDocument());
    expect(selectAll).toBeDisabled();
    fireEvent.click(selectAll);
    expect(screen.queryByText(/selected$/)).not.toBeInTheDocument();
  });

  it("keeps the folders of the library on screen when an earlier library answers late", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      { id: "lib-a", title: "Library A", roots: [], fileManagementSpec: DISK_SPEC } as never,
      { id: "lib-b", title: "Library B", roots: [], fileManagementSpec: DISK_SPEC } as never,
    ]);
    const treeOf = (name: string) => ({
      ...SAMPLE_TREE,
      children: [{ ...SAMPLE_TREE.children[0], name, path: `/${name}`, children: [] }],
    });
    let answerFirst = () => {};
    vi.mocked(fetchMediaManagerFolderTree).mockImplementation((id) =>
      id === "lib-b"
        ? Promise.resolve(treeOf("InB") as never)
        : new Promise((resolve) => {
            answerFirst = () => resolve(treeOf("InA") as never);
          }),
    );
    renderPage();
    await waitFor(() =>
      expect(fetchMediaManagerFolderTree).toHaveBeenCalledWith("lib-a", undefined, 4),
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "Library B" }));
    expect(await screen.findByTestId("folder-node-InB")).toBeInTheDocument();
    await act(async () => answerFirst());
    expect(screen.getByTestId("folder-node-InB")).toBeInTheDocument();
    expect(screen.queryByTestId("folder-node-InA")).not.toBeInTheDocument();
  });

  it("stays in the folder opened while a rename was saving", async () => {
    let finishRename = () => {};
    vi.mocked(applyFilePlan).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishRename = () => resolve(applied);
        }),
    );
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "Inbox" }));
    fireEvent.click(screen.getByRole("button", { name: "Rename folder Inbox" }));
    fireEvent.change(screen.getByDisplayValue("Inbox"), { target: { value: "Renamed" } });
    fireEvent.click(screen.getByRole("button", { name: "Save name" }));
    expect(previewFilePlan).toHaveBeenCalledWith({
      libraryID: "lib-1",
      kind: "rename",
      renames: [{ path: "/media/films/Inbox", name: "Renamed" }],
      collisionPolicy: "fail",
    });
    await confirmPlan();
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    fireEvent.click(screen.getByRole("button", { name: "Rename folder Archive" }));
    vi.mocked(fetchMediaManagerItems).mockClear();
    await act(async () => finishRename());
    expect(screen.getByDisplayValue("Archive")).toBeInTheDocument();
    await waitFor(() => expect(fetchMediaManagerItems).toHaveBeenCalled());
    for (const [query] of vi.mocked(fetchMediaManagerItems).mock.calls) {
      expect(query.folderPath).toBe("/media/films/Archive");
    }
  });

  it("keeps a rename form opened for another file while the first one saved", async () => {
    let finishRename = () => {};
    vi.mocked(applyFilePlan).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishRename = () => resolve(applied);
        }),
    );
    const files = ["one", "two"].map((name) => ({
      ...SAMPLE_ITEMS[0],
      id: name,
      title: name,
      fileName: `${name}.mkv`,
      filePath: `/media/films/${name}.mkv`,
    }));
    vi.mocked(fetchMediaManagerItems).mockResolvedValue({ items: files, total: 2 } as never);
    renderPage();
    fireEvent.click((await screen.findAllByRole("button", { name: "Rename" }))[0]);
    fireEvent.click(screen.getByRole("button", { name: "Save name" }));
    await confirmPlan();
    fireEvent.click(screen.getByRole("button", { name: "Rename" }));
    fireEvent.change(screen.getByDisplayValue("two.mkv"), { target: { value: "Typed" } });
    await act(async () => finishRename());
    expect(screen.getByDisplayValue("Typed")).toBeInTheDocument();
  });

  it("stays in the folder opened while a new folder was saving", async () => {
    let finishCreate = () => {};
    vi.mocked(createManagedFolder).mockImplementation(
      () =>
        new Promise((resolve) => {
          finishCreate = () => resolve({ path: "/media/films/Inbox/New" } as never);
        }),
    );
    renderPage();
    fireEvent.click(await screen.findByRole("button", { name: "New folder Inbox" }));
    fireEvent.change(screen.getByPlaceholderText("Folder name"), { target: { value: "New" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    fireEvent.click(screen.getByRole("button", { name: "Archive" }));
    fireEvent.click(screen.getByRole("button", { name: "New folder Archive" }));
    fireEvent.change(screen.getByPlaceholderText("Folder name"), { target: { value: "Typed" } });
    await waitFor(() =>
      expect(vi.mocked(fetchMediaManagerItems).mock.lastCall?.[0].folderPath).toBe(
        "/media/films/Archive",
      ),
    );
    await act(async () => finishCreate());
    expect(vi.mocked(fetchMediaManagerItems).mock.lastCall?.[0].folderPath).toBe(
      "/media/films/Archive",
    );
    expect(screen.getByPlaceholderText("Folder name")).toHaveValue("Typed");
  });

  it("drops a slower answer for an earlier filter", async () => {
    let answerFirst = (_: { items: typeof SAMPLE_ITEMS; total: number }) => {};
    vi.mocked(fetchMediaManagerItems).mockImplementation(({ filter }) =>
      filter === "unmatched"
        ? Promise.resolve({ items: [FILTERED], total: 1 })
        : new Promise((resolve) => {
            answerFirst = resolve;
          }),
    );
    renderPage();
    await waitFor(() => expect(fetchMediaManagerItems).toHaveBeenCalled());
    fireEvent.click(screen.getByRole("tab", { name: /Unmatched/ }));
    expect(await screen.findByText("Stalker")).toBeInTheDocument();
    await act(async () => answerFirst({ items: SAMPLE_ITEMS, total: 1 }));
    expect(screen.getByText("Stalker")).toBeInTheDocument();
    expect(screen.queryByText("Solaris")).not.toBeInTheDocument();
  });

  it("refreshes the list on screen when the view changed during an action", async () => {
    vi.mocked(fetchMediaManagerItems).mockImplementation(async ({ filter }) => ({
      items: filter === "unmatched" ? [FILTERED] : SAMPLE_ITEMS,
      total: 1,
    }));
    let finishTrash = () => {};
    vi.mocked(applyFilePlan).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finishTrash = () => resolve(applied);
        }),
    );
    renderPage();
    expect(await screen.findByText("Solaris")).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: /Move to trash/ })[0]);
    await confirmPlan();
    fireEvent.click(screen.getByRole("tab", { name: /Unmatched/ }));
    expect(await screen.findByText("Stalker")).toBeInTheDocument();
    vi.mocked(fetchMediaManagerItems).mockClear();
    await act(async () => finishTrash());
    await waitFor(() => expect(fetchMediaManagerItems).toHaveBeenCalled());
    for (const [request] of vi.mocked(fetchMediaManagerItems).mock.calls)
      expect(request.filter).toBe("unmatched");
    expect(await screen.findByText("Stalker")).toBeInTheDocument();
    expect(screen.queryByText("Solaris")).not.toBeInTheDocument();
  });

  it("selects only files on screen, and starts a new view with none", async () => {
    vi.mocked(fetchMediaManagerItems).mockImplementation(async ({ filter }) => ({
      items: filter === "unmatched" ? [FILTERED] : SAMPLE_ITEMS,
      total: 1,
    }));
    renderPage();
    fireEvent.click(await screen.findByLabelText("Select Solaris"));
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: /Unmatched/ }));
    expect(await screen.findByText("Stalker")).toBeInTheDocument();
    expect(screen.queryByText("1 selected")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Move selected" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: /^All/ }));
    expect(await screen.findByLabelText("Select Solaris")).not.toBeChecked();
  });

  it("goes back to the item's new row after a save, or to the list if the item is gone", async () => {
    vi.stubGlobal("matchMedia", () => ({ matches: false }));
    try {
      renderPage();
      const row = async () =>
        (await screen.findByText("Solaris")).closest("button") as HTMLButtonElement;
      // Slow enough that the loading message replaces the rows, as on a real server.
      vi.mocked(fetchMediaManagerItems).mockImplementation(async () => {
        await new Promise((resolve) => setTimeout(resolve, 20));
        return { items: SAMPLE_ITEMS, total: 1 };
      });
      const before = await row();
      fireEvent.click(before);
      fireEvent.click(await screen.findByRole("button", { name: "Save" }));
      await waitFor(() => expect(before).not.toBeInTheDocument());
      const after = await row();
      fireEvent.click(screen.getByRole("button", { name: "Back to list" }));
      expect(after).toHaveFocus();

      vi.mocked(fetchMediaManagerItems).mockResolvedValue({ items: [], total: 0 });
      fireEvent.click(screen.getAllByRole("button", { name: /Move to trash/ })[0]);
      await confirmPlan();
      await screen.findByText("No items match this folder and filter.");
      fireEvent.click(screen.getByRole("button", { name: "Back to list" }));
      expect(screen.getByRole("region", { name: "Media Manager" })).toHaveFocus();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("says when the list could not be loaded", async () => {
    vi.mocked(fetchMediaManagerItems).mockRejectedValue(new Error("offline"));
    renderPage();
    expect(await screen.findByText("Could not load these items. Try again.")).toBeInTheDocument();
    expect(screen.queryByText("No items match this folder and filter.")).not.toBeInTheDocument();
    vi.mocked(fetchMediaManagerItems).mockResolvedValue({ items: SAMPLE_ITEMS, total: 1 });
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Solaris")).toBeInTheDocument();
  });

  it("supports multi-select dry-run move with companion sidecars and smart upload", async () => {
    const user = userEvent.setup();
    renderPage();

    expect(await screen.findByText("Solaris")).toBeInTheDocument();

    // Multi-select item and open Move Preview dialog
    await user.click(screen.getByLabelText("Select Solaris"));
    await user.click(screen.getByRole("button", { name: "Move selected" }));
    await user.click(await screen.findByRole("button", { name: "Preview move" }));
    expect(
      await screen.findByText("/media/films/Solaris.en.srt", { exact: false }),
    ).toBeInTheDocument();
    expect(previewFilePlan).toHaveBeenCalledWith({
      libraryID: "lib-1",
      kind: "move",
      paths: [SAMPLE_ITEMS[0].filePath],
      destinationLibraryID: "lib-1",
      destinationFolder: "/media/films",
      collisionPolicy: "fail",
    });
    vi.mocked(fetchRecentBatches).mockResolvedValueOnce([
      { batchID: "b1", kind: "move", affected: 1, reversible: true, createdAt: "" },
    ]);
    vi.mocked(undoBatch).mockResolvedValueOnce({ batchID: "b1", kind: "move", affected: 1 });
    await confirmPlan();
    await user.click(await screen.findByRole("button", { name: "Undo move batch b1" }));
    expect(undoBatch).toHaveBeenCalledWith("b1");

    // Open Smart Uploader and drop a movie file
    await user.click(screen.getByRole("button", { name: "Smart upload" }));
    const dropzone = await screen.findByTestId("smart-upload-dropzone");
    const uploadFile = new File(["video-bytes"], "Dune.2021.1080p.mkv", {
      type: "video/x-matroska",
    });
    vi.mocked(planMediaUploads).mockResolvedValue([
      {
        clientID: "up-1",
        fileName: "Dune.2021.1080p.mkv",
        relativeDir: "",
        destination: "/media/films/Dune (2021)",
        placementKind: "title-year",
        conflict: false,
      },
    ]);
    vi.mocked(openMediaUpload).mockResolvedValue({
      uploadID: "u-1",
      fileName: "Dune.2021.1080p.mkv",
      relativeDir: "",
      size: uploadFile.size,
      offset: 0,
      chunkSize: 1024,
    });
    vi.mocked(sendMediaUpload).mockResolvedValue({
      uploadID: "u-1",
      fileName: "Dune.2021.1080p.mkv",
      relativeDir: "",
      size: uploadFile.size,
      offset: uploadFile.size,
      chunkSize: 1024,
    });
    vi.mocked(commitMediaUploads).mockResolvedValue([
      { uploadID: "u-1", path: "/media/films/Dune (2021)/Dune.2021.1080p.mkv" },
    ]);

    fireEvent.drop(dropzone, {
      dataTransfer: { files: [uploadFile], items: [] },
    });

    const destInput = await screen.findByLabelText("Destination preview Dune.2021.1080p.mkv");
    await waitFor(() => expect(destInput).toHaveValue("/media/films/Dune (2021)"));

    await user.click(screen.getByRole("button", { name: "Upload & place" }));
    await waitFor(() =>
      expect(commitMediaUploads).toHaveBeenCalledWith([
        {
          uploadID: "u-1",
          destination: "/media/films/Dune (2021)",
          conflict: "keep",
        },
      ]),
    );
  });

  it("handles folder creation, inline rename, and artwork candidate pin", async () => {
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText("Solaris")).toBeInTheDocument();

    // Unused-warning guard for mocked symbols
    expect(uploadMediaArtwork).toBeDefined();
    expect(uploadFolderArtwork).toBeDefined();
    expect(setMediaFieldLock).toBeDefined();
    expect(pinArtworkCandidate).toBeDefined();

    vi.mocked(createManagedFolder).mockResolvedValue({
      path: "/media/films/NewDir",
      kind: "folder",
    });
    await user.click(screen.getByRole("button", { name: "New folder" }));
    await user.type(screen.getByPlaceholderText("Folder name"), "NewDir");
    await user.click(screen.getByRole("button", { name: "Create" }));
    await waitFor(() =>
      expect(createManagedFolder).toHaveBeenCalledWith("lib-1", "/media/films", "NewDir"),
    );

    await user.click(screen.getByRole("button", { name: "Rename" }));
    const renameInputs = screen.getAllByDisplayValue("Solaris (1972).mkv");
    await user.clear(renameInputs[0]);
    await user.type(renameInputs[0], "Solaris-Remastered.mkv");
    await user.click(screen.getByRole("button", { name: "Save name" }));
    expect(previewFilePlan).toHaveBeenCalledWith({
      libraryID: "lib-1",
      kind: "rename",
      renames: [{ path: SAMPLE_ITEMS[0].filePath, name: "Solaris-Remastered.mkv" }],
      collisionPolicy: "fail",
    });
    await confirmPlan();
  });

  it("rechecks template names in the original folder and applies only the in-place hash", async () => {
    const oldPath = SAMPLE_ITEMS[0].filePath;
    const plan = {
      libraryID: "lib-1",
      kind: "rename",
      hasConflicts: false,
      summary: {
        totalActions: 1,
        moveCount: 0,
        renameCount: 1,
        tagWriteCount: 0,
        sidecarCount: 0,
        conflictCount: 0,
      },
    };
    const action = { id: "act-0", kind: "rename", oldPath, conflict: false };
    vi.mocked(previewFilePlan)
      .mockResolvedValueOnce({
        ...plan,
        planHash: "unsafe-root",
        actions: [{ ...action, newPath: "/media/films/Solaris.mkv" }],
      })
      .mockResolvedValueOnce({
        ...plan,
        planHash: "reviewed",
        actions: [{ ...action, newPath: "/media/films/Inbox/Solaris.mkv" }],
      });
    renderPage();
    await screen.findByText("Solaris");
    fireEvent.click(screen.getByTestId("open-template-drawer-btn"));
    fireEvent.change(screen.getByLabelText("Template"), {
      target: { value: "{media.year}/{media.title}" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Preview Plan" }));
    await screen.findByText(/→ \/media\/films\/Inbox\/Solaris\.mkv/);
    expect(previewFilePlan).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({
        kind: "rename",
        template: "{media.title}",
      }),
    );
    expect(previewFilePlan).toHaveBeenNthCalledWith(2, {
      libraryID: "lib-1",
      kind: "rename",
      renames: [{ path: oldPath, name: "Solaris.mkv" }],
      collisionPolicy: "fail",
    });
    await confirmPlan();
  });

  it("previews selected trash as a single batch and leaves cancelled files untouched", async () => {
    renderPage();
    fireEvent.click(await screen.findByLabelText("Select Solaris"));
    fireEvent.click(screen.getByRole("button", { name: "Move to trash" }));
    fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(previewFilePlan).toHaveBeenCalledWith({
      libraryID: "lib-1",
      kind: "trash",
      paths: [SAMPLE_ITEMS[0].filePath],
      collisionPolicy: "fail",
    });
    expect(applyFilePlan).not.toHaveBeenCalled();
    expect(trashMedia).not.toHaveBeenCalled();
  });

  it("enables manual and sidecar writeback separately using the library policy", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-1",
        title: "Films",
        roots: [],
        fileManagementSpec: {
          storageBacked: true,
          capabilities: [
            "manage.files.browse",
            "manage.files.tags.embedded",
            "manage.files.sidecars",
          ],
          tagWriteback: { supported: true },
        },
      } as never,
    ]);
    const policy = {
      libraryID: "lib-1",
      tagWritebackMode: "off" as const,
      defaultCollisionPolicy: "fail" as const,
      coupleSidecars: false,
      pruneEmptyDirs: false,
    };
    vi.mocked(fetchFileManagementPolicy).mockResolvedValue(policy);
    vi.mocked(setFileManagementPolicy)
      .mockResolvedValueOnce({ ...policy, tagWritebackMode: "manual-only" })
      .mockResolvedValueOnce({ ...policy, tagWritebackMode: "manual-only", coupleSidecars: true })
      .mockResolvedValueOnce({ ...policy, tagWritebackMode: "on-edit", coupleSidecars: true });
    renderPage();
    fireEvent.click(await screen.findByLabelText("Select Solaris"));
    expect(screen.getByRole("button", { name: "Write tags to disk" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Move selected" })).toBeDisabled();
    fireEvent.click(await screen.findByLabelText("Allow manual tag writeback"));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Write tags to disk" })).toBeEnabled(),
    );
    fireEvent.click(screen.getByLabelText("Allow sidecar writeback"));
    await waitFor(() => expect(screen.getByLabelText("Allow sidecar writeback")).toBeChecked());
    expect(setFileManagementPolicy).toHaveBeenNthCalledWith(1, {
      libraryID: "lib-1",
      tagWritebackMode: "manual-only",
    });
    expect(setFileManagementPolicy).toHaveBeenNthCalledWith(2, {
      libraryID: "lib-1",
      coupleSidecars: true,
    });
    fireEvent.click(screen.getByLabelText("Write tags automatically after edits"));
    await waitFor(() =>
      expect(screen.getByLabelText("Write tags automatically after edits")).toBeChecked(),
    );
    expect(setFileManagementPolicy).toHaveBeenNthCalledWith(3, {
      libraryID: "lib-1",
      tagWritebackMode: "on-edit",
    });
    expect(screen.getByRole("button", { name: "Write tags to disk" })).toBeEnabled();
    expect(applyFilePlan).not.toHaveBeenCalled();
  });

  it.each([
    [["mkv", "nfo-sidecar"], true],
    [["mkv"], false],
  ])(
    "promises no write into media files without that capability: %j",
    async (formats, separate) => {
      vi.mocked(fetchLibraries).mockResolvedValue([
        {
          id: "lib-1",
          title: "Films",
          roots: [],
          fileManagementSpec: {
            storageBacked: true,
            capabilities: ["manage.files.browse", "manage.files.sidecars"],
            tagWriteback: { supported: true, formats },
          },
        } as never,
      ]);
      vi.mocked(fetchFileManagementPolicy).mockResolvedValue({
        libraryID: "lib-1",
        tagWritebackMode: "manual-only",
        defaultCollisionPolicy: "fail",
        coupleSidecars: true,
        pruneEmptyDirs: false,
      });
      renderPage();
      fireEvent.click(await screen.findByLabelText("Select Solaris"));
      const write = screen.getByRole("button", { name: "Write tags to separate files" });
      if (separate) {
        expect(await screen.findByLabelText("Allow writing tags to separate files")).toBeChecked();
        expect(
          screen.getByLabelText("Update tags in separate files automatically after edits"),
        ).toBeEnabled();
        await waitFor(() => expect(write).toBeEnabled());
      } else {
        expect(write).toBeDisabled();
        expect(screen.queryByLabelText(/separate files|sidecar/)).not.toBeInTheDocument();
      }
      expect(screen.queryByText("Write tags to disk")).not.toBeInTheDocument();
      expect(screen.queryByLabelText("Allow manual tag writeback")).not.toBeInTheDocument();
    },
  );

  it.each([
    null,
    undefined,
    { storageBacked: true },
    { storageBacked: true, capabilities: ["move", "rename"] },
    { storageBacked: false, capabilities: [] },
  ])("hides filesystem chrome without explicit disk support: %j", async (fileManagementSpec) => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-livetv",
        title: "Live TV",
        pluginID: "livetv",
        restricted: false,
        showOnHome: true,
        previewClips: false,
        roots: [],
        fileManagementSpec,
      } as never,
    ]);

    renderPage();
    expect(await screen.findByText("Solaris")).toBeInTheDocument();

    // Non-storage banner shown; folder tree, uploader, template drawer, and disk-hygiene tabs hidden.
    expect(screen.getByTestId("non-storage-library-banner")).toBeInTheDocument();
    expect(screen.queryByRole("complementary", { name: "Folders" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("open-template-drawer-btn")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Upload files" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Tag Drift/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Non-Standard Paths/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Duplicates/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Trash/i })).not.toBeInTheDocument();

    // Catalog tabs remain visible.
    expect(screen.getByRole("tab", { name: /All/i })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /Unmatched/i })).toBeInTheDocument();
    expect(fetchMediaManagerFolderTree).not.toHaveBeenCalled();
    expect(fetchFileManagementPolicy).not.toHaveBeenCalled();
    expect(auditLibraryDiskHygiene).not.toHaveBeenCalled();
    expect(fetchRecentBatches).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Move to trash Solaris" })).toBeDisabled();
  });

  it("keeps disk actions unavailable after library discovery fails", async () => {
    vi.mocked(fetchLibraries).mockRejectedValueOnce(new Error("offline"));
    renderPage();
    await screen.findByRole("alert");
    expect(screen.queryByTestId("open-template-drawer-btn")).not.toBeInTheDocument();
    expect(fetchMediaManagerFolderTree).not.toHaveBeenCalled();
    expect(previewFilePlan).not.toHaveBeenCalled();
  });

  it("renders UndoHistoryBar, disk-hygiene filter tabs, and supports Keyboard Cull Mode", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchRecentBatches).mockResolvedValue([
      {
        batchID: "batch-99",
        libraryID: "lib-1",
        kind: "organize",
        affected: 4,
        createdAt: "2026-12-23T12:00:00Z",
        reversible: true,
      },
    ]);
    vi.mocked(auditLibraryDiskHygiene).mockResolvedValue({
      libraryID: "lib-1",
      auditedAt: "2026-12-23T12:00:00Z",
      tagDriftCount: 2,
      nonStandardPathCount: 3,
      duplicateCount: 1,
      orphanSidecarCount: 0,
      findings: [],
    });
    vi.mocked(undoBatch).mockResolvedValue({
      batchID: "batch-99",
      kind: "organize",
      affected: 4,
      notRestored: [
        { path: "/media/in/a.mp4", reason: "another file is in its place" },
        { path: "/media/in/b.srt", reason: "it stays with its file" },
      ],
    });

    // Guard unused imported mocks
    expect(previewFilePlan).toBeDefined();
    expect(applyFilePlan).toBeDefined();
    expect(previewParseFilenames).toBeDefined();
    expect(applyParseFilenames).toBeDefined();

    renderPage();
    expect(await screen.findByText("Solaris")).toBeInTheDocument();

    // UndoHistoryBar renders and triggers undoBatch
    expect(await screen.findByTestId("undo-history-bar")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /undo organize batch batch-99/i }));
    await waitFor(() => expect(undoBatch).toHaveBeenCalledWith("batch-99"));
    // Files that could not go back are named, each with its reason.
    expect(
      await screen.findByText(
        "Undone, but these files could not be put back: /media/in/a.mp4 (another file is in its place); /media/in/b.srt (it stays with its file)",
      ),
    ).toBeInTheDocument();

    // Disk-hygiene tabs with count badges are present
    expect(screen.getByRole("tab", { name: /Tag Drift/i })).toHaveTextContent("2");
    expect(screen.getByRole("tab", { name: /Non-Standard Paths/i })).toHaveTextContent("3");
    expect(screen.getByRole("tab", { name: /Duplicates/i })).toHaveTextContent("1");

    // Keyboard Cull Mode toggle + shortcuts (5 stars, P pick)
    await user.click(screen.getByTestId("cull-mode-toggle"));
    expect(screen.getByTestId("cull-mode-hint")).toBeInTheDocument();
    fireEvent.keyDown(window, { key: "5" });
    fireEvent.keyDown(window, { key: "p" });
    expect(screen.getByText("★★★★★")).toBeInTheDocument();
    expect(screen.getByText("Pick")).toBeInTheDocument();
  });

  it("drops the previous library's undo buttons and counts as soon as another one opens", async () => {
    twoLibraries();
    vi.mocked(fetchRecentBatches).mockImplementation((id) =>
      id === "lib-a"
        ? Promise.resolve([
            {
              batchID: "batch-a",
              libraryID: "lib-a",
              kind: "organize",
              affected: 1,
              createdAt: "2026-12-23T12:00:00Z",
              reversible: true,
            },
          ])
        : new Promise(() => {}),
    );
    vi.mocked(auditLibraryDiskHygiene).mockImplementation((id) =>
      id === "lib-a"
        ? Promise.resolve({ libraryID: "lib-a", tagDriftCount: 7 } as never)
        : new Promise(() => {}),
    );
    const user = userEvent.setup();
    renderPage();
    const undo = { name: /undo organize batch batch-a/i };
    expect(await screen.findByRole("button", undo)).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: /Tag Drift/i })).toHaveTextContent("7"),
    );
    await openLibrary(user, "Library B");
    await waitFor(() => expect(screen.queryByRole("button", undo)).not.toBeInTheDocument());
    expect(screen.getByRole("tab", { name: /Tag Drift/i })).not.toHaveTextContent("7");
  });

  it("starts the template drawer afresh for another library", async () => {
    const spec = (id: string) => ({
      ...DISK_SPEC,
      presets: [{ id, label: id, template: `${id} {media.title}`, folderUnit: id === "preset-a" }],
    });
    vi.mocked(fetchLibraries).mockResolvedValue([
      { id: "lib-a", title: "Library A", roots: [], fileManagementSpec: spec("preset-a") } as never,
      { id: "lib-b", title: "Library B", roots: [], fileManagementSpec: spec("preset-b") } as never,
    ]);
    const user = userEvent.setup();
    renderPage("/?tool=organize");
    expect(await screen.findByLabelText("Template")).toHaveValue("preset-a {media.title}");
    await user.click(screen.getByRole("button", { name: "Close drawer" }));
    await openLibrary(user, "Library B");
    await user.click(screen.getByRole("button", { name: /Organize/ }));
    expect(await screen.findByLabelText("Template")).toHaveValue("preset-b {media.title}");
    expect(screen.getByRole("switch", { name: "Organize into subfolders" })).not.toBeChecked();
  });

  it("keeps queued uploads with the library they were dropped on", async () => {
    twoLibraries();
    vi.mocked(planMediaUploads).mockResolvedValue([]);
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("Solaris");
    await user.click(screen.getByRole("button", { name: "Smart upload" }));
    fireEvent.drop(await screen.findByTestId("smart-upload-dropzone"), {
      dataTransfer: { files: [new File(["x"], "Dune.mkv")], items: [] },
    });
    const queued = "Destination preview Dune.mkv";
    expect(await screen.findByLabelText(queued)).toBeInTheDocument();
    await openLibrary(user, "Library B");
    await waitFor(() => expect(screen.queryByLabelText(queued)).not.toBeInTheDocument());
    await openLibrary(user, "Library A");
    expect(await screen.findByLabelText(queued)).toBeInTheDocument();
  });

  it("does not wait for the disk audit after an action, and marks its old counts", async () => {
    const audit = (tagDriftCount: number) => ({ libraryID: "lib-1", tagDriftCount }) as never;
    const finish: ((value: never) => void)[] = [];
    vi.mocked(auditLibraryDiskHygiene)
      .mockResolvedValueOnce(audit(7))
      .mockImplementation(() => new Promise((resolve) => finish.push(resolve)));
    vi.mocked(fetchRecentBatches).mockResolvedValue([
      { batchID: "b1", kind: "move", affected: 1, reversible: true, createdAt: "" },
    ]);
    vi.mocked(undoBatch).mockResolvedValue({ batchID: "b1", kind: "move", affected: 1 });
    const user = userEvent.setup();
    renderPage();
    const drift = () => screen.getByRole("tab", { name: /Tag Drift/i });
    await waitFor(() => expect(drift()).toHaveTextContent("7"));
    const old = /Disk counts are from before your last change/;
    expect(screen.queryByText(old)).not.toBeInTheDocument();

    const undo = await screen.findByRole("button", { name: "Undo move batch b1" });
    await user.click(undo);
    await waitFor(() => expect(undo).toBeEnabled());
    expect(screen.getByText(old)).toBeInTheDocument();
    expect(drift()).toHaveTextContent("7");

    // A second change during the audit makes that audit old too, and one more follows it.
    await user.click(undo);
    await waitFor(() => expect(undoBatch).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(undo).toBeEnabled());
    expect(auditLibraryDiskHygiene).toHaveBeenCalledTimes(2);
    finish[0](audit(5));
    await waitFor(() => expect(drift()).toHaveTextContent("5"));
    expect(screen.getByText(old)).toBeInTheDocument();
    await waitFor(() => expect(finish).toHaveLength(2));
    finish[1](audit(4));
    await waitFor(() => expect(drift()).toHaveTextContent("4"));
    expect(screen.queryByText(old)).not.toBeInTheDocument();
  });

  it("marks a library's counts old when its plan finished while another was open", async () => {
    twoLibraries();
    const audit = (libraryID: string, tagDriftCount: number) =>
      ({ libraryID, tagDriftCount }) as never;
    const finishA: ((value: never) => void)[] = [];
    vi.mocked(auditLibraryDiskHygiene).mockImplementation((id) =>
      id === "lib-a"
        ? new Promise((resolve) => finishA.push(resolve))
        : Promise.resolve(audit("lib-b", 3)),
    );
    let finishPlan: (value: typeof applied) => void = () => {};
    vi.mocked(applyFilePlan).mockReturnValue(
      new Promise((resolve) => {
        finishPlan = resolve;
      }),
    );
    const user = userEvent.setup();
    renderPage();
    const drift = () => screen.getByRole("tab", { name: /Tag Drift/i });
    const old = /Disk counts are from before your last change/;
    await user.click(await screen.findByLabelText("Select Solaris"));
    await user.click(screen.getByRole("button", { name: "Move selected" }));
    await user.click(await screen.findByRole("button", { name: "Preview move" }));
    await user.click(await screen.findByRole("button", { name: "Apply (1)" }));
    await openLibrary(user, "Library B");
    await waitFor(() => expect(drift()).toHaveTextContent("3"));
    await act(async () => finishPlan(applied));
    expect(drift()).toHaveTextContent("3");
    expect(screen.queryByText(old)).not.toBeInTheDocument();

    await openLibrary(user, "Library A");
    await act(async () => finishA[0](audit("lib-a", 7)));
    expect(drift()).toHaveTextContent("7");
    expect(screen.getByText(old)).toBeInTheDocument();
    await act(async () => finishA[1](audit("lib-a", 6)));
    expect(drift()).toHaveTextContent("6");
    expect(screen.queryByText(old)).not.toBeInTheDocument();
  });

  it("loads the policy without waiting for the disk audit or the history", async () => {
    vi.mocked(auditLibraryDiskHygiene).mockReturnValue(new Promise(() => {}));
    vi.mocked(fetchRecentBatches).mockReturnValue(new Promise(() => {}));
    renderPage();
    await waitFor(() => expect(fetchFileManagementPolicy).toHaveBeenCalledWith("lib-1"));
  });

  it("moves with J and K from the item that was clicked", async () => {
    vi.mocked(fetchMediaManagerItems).mockResolvedValue({ total: 7, items: manyItems(7) });
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByTestId("cull-mode-toggle"));
    await user.click(await screen.findByRole("button", { name: /Item 5/, description: "" }));
    fireEvent.keyDown(window, { key: "j" });
    await waitFor(() => expect(fetchMediaMetadata).toHaveBeenLastCalledWith("n-6"));
    fireEvent.keyDown(window, { key: "k" });
    fireEvent.keyDown(window, { key: "k" });
    await waitFor(() => expect(fetchMediaMetadata).toHaveBeenLastCalledWith("n-4"));
  });

  it("leaves browser shortcuts and handled keys alone in cull mode", async () => {
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("Solaris");
    await user.click(screen.getByRole("button", { name: "Table" }));
    await user.click(screen.getByTestId("cull-mode-toggle"));
    for (const modifier of ["ctrlKey", "metaKey", "altKey"])
      expect(fireEvent.keyDown(window, { key: "4", [modifier]: true })).toBe(true);
    const handled = new KeyboardEvent("keydown", { key: "4", cancelable: true });
    handled.preventDefault();
    fireEvent(window, handled);
    expect(screen.queryByText("★★★★")).not.toBeInTheDocument();
    fireEvent.keyDown(window, { key: "4" });
    expect(screen.getByText("★★★★")).toBeInTheDocument();
  });

  it("shows the server's preview of a folder mask before it is applied", async () => {
    const user = userEvent.setup();
    vi.mocked(previewParseFilenames).mockImplementation(async ({ libraryID, mask }) => ({
      libraryID,
      mask,
      matchedCount: 0,
      unmatchedCount: 0,
      ambiguousCount: 0,
      rows: [],
    }));
    renderPage("/?tool=file-to-tag");
    await screen.findByText("Solaris");
    fireEvent.change(await screen.findByLabelText("Reverse filename mask"), {
      target: { value: "{album}/{title}" },
    });
    const drawer = within(screen.getByTestId("template-builder-drawer"));
    const apply = drawer.getByRole("button", { name: "Apply Parsed Tags" });
    expect(apply).toBeDisabled();
    await user.click(drawer.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(apply).toBeEnabled());
  });

  it("shows cull marks in the table and keeps them per library when the page is left", async () => {
    twoLibraries();
    const user = userEvent.setup();
    const first = renderPage();
    await screen.findByText("Solaris");
    await user.click(screen.getByRole("button", { name: "Table" }));
    await user.click(screen.getByTestId("cull-mode-toggle"));
    fireEvent.keyDown(window, { key: "4" });
    fireEvent.keyDown(window, { key: "x" });
    const row = screen.getByRole("row", { name: /Solaris/ });
    expect(row).toHaveTextContent("★★★★");
    expect(row).toHaveTextContent("Reject");

    first.unmount();
    const second = renderPage();
    expect(await screen.findByText("★★★★")).toBeInTheDocument();
    await openLibrary(user, "Library B");
    await waitFor(() => expect(screen.queryByText("★★★★")).not.toBeInTheDocument());

    second.unmount();
    renderPage("/", { profileID: "p2", revealed: false });
    await screen.findByText("Solaris");
    expect(screen.queryByText("★★★★")).not.toBeInTheDocument();
  });

  it("reloads the inspector after parsed tags are applied, keeping an unsaved edit", async () => {
    const user = userEvent.setup();
    renderPage("/?tool=file-to-tag");
    await user.click(await screen.findByRole("button", { name: "Close drawer" }));
    await user.click(await screen.findByText("Solaris"));
    const field = (name: string) => screen.findByLabelText(name) as Promise<HTMLInputElement>;
    expect(await field("Display title")).toHaveValue("Solaris");
    fireEvent.change(await field("Overview"), { target: { value: "My note" } });

    const meta = await fetchMediaMetadata("m-1");
    vi.mocked(fetchMediaMetadata).mockResolvedValue({ ...meta, title: "Solyaris", year: 1973 });
    vi.mocked(applyParseFilenames).mockResolvedValue({
      batchID: "b2",
      updatedCount: 1,
      lockedCount: 0,
    });
    await user.click(screen.getByTestId("open-template-drawer-btn"));
    await user.click(await screen.findByRole("tab", { name: "Filename → Tag" }));
    await user.click(screen.getByRole("button", { name: "Apply Parsed Tags" }));
    await waitFor(async () => expect(await field("Display title")).toHaveValue("Solyaris"));
    expect(await field("Overview")).toHaveValue("My note");

    vi.mocked(editMediaMetadata).mockResolvedValue({ ...meta, title: "Solyaris", year: 1973 });
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(editMediaMetadata).toHaveBeenCalledWith("m-1", {
      title: "Solyaris",
      sortTitle: "Solaris",
      summary: "My note",
      year: 1973,
    });
  });

  it("keeps the drawer open under the plan preview, and after it is cancelled", async () => {
    const user = userEvent.setup();
    renderPage("/?tool=find-replace");
    const drawer = await screen.findByTestId("template-builder-drawer");
    await screen.findByText("Solaris");
    await user.type(screen.getByLabelText("Find"), "Solaris");
    await user.type(screen.getByLabelText("Replace"), "Solyaris");
    await user.click(screen.getByRole("button", { name: /Preview Plan \(1\)/ }));
    const modal = await screen.findByTestId("file-plan-diff-modal");
    await user.click(within(modal).getByRole("button", { name: "Cancel" }));
    await waitFor(() =>
      expect(screen.queryByTestId("file-plan-diff-modal")).not.toBeInTheDocument(),
    );
    expect(drawer).toBeInTheDocument();
    expect(screen.getByLabelText("Find")).toHaveValue("Solaris");
  });

  // Opens an MKV whose tags the list left out, in a library that writes tags on request.
  async function openTagItem(user: ReturnType<typeof userEvent.setup>) {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-1",
        title: "Films",
        roots: [],
        fileManagementSpec: {
          ...DISK_SPEC,
          capabilities: [...DISK_SPEC.capabilities, "manage.files.tags.embedded"],
          tagWriteback: { supported: true, formats: ["mkv"] },
        },
      } as never,
    ]);
    vi.mocked(fetchFileManagementPolicy).mockResolvedValue({
      libraryID: "lib-1",
      tagWritebackMode: "manual-only",
      defaultCollisionPolicy: "fail",
      pruneEmptyDirs: false,
      coupleSidecars: true,
    });
    vi.mocked(fetchMediaManagerItems).mockResolvedValue({ total: 1, items: manyItems(1) });
    renderPage();
    await user.click(await screen.findByText("Item 1"));
  }

  it("says there is nothing to read instead of offering an empty plan", async () => {
    const user = userEvent.setup();
    await openTagItem(user);
    await user.click(await screen.findByRole("button", { name: "Read all" }));
    expect(await screen.findByText(/^No tags to read/)).toBeInTheDocument();
    expect(previewFilePlan).toHaveBeenCalledWith(
      expect.objectContaining({ kind: "tag-readback", mediaIDs: ["n-1"] }),
    );
    expect(screen.queryByTestId("file-plan-diff-modal")).not.toBeInTheDocument();
  });

  it.each([
    [0, 1, 1],
    [1, 2, 1],
    [1, 1, 0],
  ])(
    "reports refused tag writes: %i applied, %i skipped",
    async (appliedCount, skippedCount, refused) => {
      const user = userEvent.setup();
      await openTagItem(user);
      const plan = await previewFilePlan({ libraryID: "lib-1", kind: "tag-writeback" });
      // One row was already marked as skipped in the plan, unless nothing was applied.
      const known = skippedCount - refused;
      vi.mocked(previewFilePlan).mockResolvedValue({
        ...plan,
        actions: [
          ...plan.actions,
          ...Array.from({ length: known }, () => ({
            ...plan.actions[0],
            id: "act-1",
            kind: "skip",
          })),
        ],
      });
      vi.mocked(applyFilePlan).mockResolvedValue({
        ...applied,
        kind: "tag-writeback",
        appliedCount,
        skippedCount,
      });
      await user.click(await screen.findByRole("button", { name: "Write all" }));
      await confirmPlan();
      const refusal = `The server refused to write some tags. Files left unchanged: ${refused}.`;
      if (refused) expect(await screen.findByText(refusal)).toBeInTheDocument();
      if (appliedCount) expect(await screen.findByText(/^Applied /)).toBeInTheDocument();
      else expect(screen.queryByText(/^Applied /)).not.toBeInTheDocument();
      if (!refused) expect(screen.queryByText(/refused/)).not.toBeInTheDocument();
    },
  );

  it("opens bulk tagging for a tags link", async () => {
    const user = userEvent.setup();
    renderPage("/?tool=tags");
    await user.click(await screen.findByRole("checkbox", { name: "Select Solaris" }));
    expect(screen.getByPlaceholderText("Add tag to selected items…")).toBeInTheDocument();
  });

  const BATCH = {
    batchID: "batch-1",
    libraryID: "lib-1",
    kind: "tag-readback",
    affected: 1,
    createdAt: "2026-12-23T12:00:00Z",
    reversible: true,
  };
  const undoButton = { name: /undo .* batch batch-1/i };
  const titleField = () => screen.findByLabelText("Display title");

  // Opens the item with an unsaved overview, then lets storage move on to another title.
  async function editThenChangeStorage(user: ReturnType<typeof userEvent.setup>) {
    vi.mocked(fetchRecentBatches).mockResolvedValue([BATCH]);
    renderPage();
    await user.click(await screen.findByText("Solaris"));
    fireEvent.change(await screen.findByLabelText("Overview"), { target: { value: "My note" } });
    const meta = { ...(await fetchMediaMetadata("m-1")), title: "Solyaris" };
    vi.mocked(fetchMediaMetadata).mockResolvedValue(meta);
  }

  it("keeps unsaved edits when a reload fails, and blocks Save until one works", async () => {
    const user = userEvent.setup();
    await editThenChangeStorage(user);
    vi.mocked(undoBatch).mockResolvedValue({
      batchID: "batch-1",
      kind: "tag-readback",
      affected: 1,
    });
    vi.mocked(fetchMediaMetadata).mockRejectedValueOnce(new Error("offline"));
    await user.click(await screen.findByRole("button", undoButton));
    expect(await screen.findByText("Could not load this item.")).toBeInTheDocument();
    expect(screen.getByLabelText("Overview")).toHaveValue("My note");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(async () => expect(await titleField()).toHaveValue("Solyaris"));
    expect(screen.getByLabelText("Overview")).toHaveValue("My note");
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled();
    expect(screen.queryByText("Could not load this item.")).not.toBeInTheDocument();
  });

  it("offers a retry when an item cannot be loaded at first", async () => {
    vi.mocked(fetchMediaMetadata).mockRejectedValueOnce(new Error("offline"));
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByText("Solaris"));
    expect(await screen.findByText("Could not load this item.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await titleField()).toHaveValue("Solaris");
  });

  it.each([
    ["succeeds", () => Promise.resolve({ batchID: "batch-1", kind: "tag-readback", affected: 1 })],
    ["loses its answer", () => Promise.reject(new Error("offline"))],
  ])("reloads the inspector when an undo %s", async (_, answer) => {
    const user = userEvent.setup();
    await editThenChangeStorage(user);
    vi.mocked(undoBatch).mockImplementation(answer);
    await user.click(await screen.findByRole("button", undoButton));
    await waitFor(async () => expect(await titleField()).toHaveValue("Solyaris"));
    expect(screen.getByLabelText("Overview")).toHaveValue("My note");
  });

  it("reloads the inspector when a file plan loses its answer", async () => {
    const user = userEvent.setup();
    await editThenChangeStorage(user);
    vi.mocked(applyFilePlan).mockRejectedValue(new Error("offline"));
    await user.click(screen.getByRole("button", { name: "Move to trash Solaris" }));
    await confirmPlan();
    await waitFor(async () => expect(await titleField()).toHaveValue("Solyaris"));
  });

  it("reloads the inspector's tags after bulk tagging", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByText("Solaris"));
    await titleField();
    vi.mocked(createTag).mockResolvedValue({ id: "t-1", name: "Space" } as never);
    vi.mocked(fetchTagAssignments).mockResolvedValue({
      tags: [{ id: "t-1", name: "Space" }],
    } as never);
    await user.click(screen.getByLabelText("Select Solaris"));
    await user.click(screen.getByRole("button", { name: "Tags" }));
    await user.type(screen.getByPlaceholderText("Add tag to selected items…"), "Space");
    await user.click(screen.getByRole("button", { name: "Apply Tag" }));
    expect(await screen.findByRole("button", { name: "Space ×" })).toBeInTheDocument();
  });

  it("ignores cull keys until the new library's list has loaded", async () => {
    twoLibraries();
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("Solaris");
    await user.click(screen.getByTestId("cull-mode-toggle"));
    let answer = () => {};
    vi.mocked(fetchMediaManagerItems).mockReturnValue(
      new Promise((resolve) => {
        answer = () => resolve({ total: 1, items: SAMPLE_ITEMS });
      }),
    );
    await openLibrary(user, "Library B");
    fireEvent.keyDown(window, { key: "5" });
    await act(async () => answer());
    expect(await screen.findByText("Solaris")).toBeInTheDocument();
    expect(screen.queryByText("★★★★★")).not.toBeInTheDocument();
    fireEvent.keyDown(window, { key: "5" });
    expect(screen.getByText("★★★★★")).toBeInTheDocument();
  });
});

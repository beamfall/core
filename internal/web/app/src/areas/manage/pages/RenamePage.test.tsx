import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { fetchFolderTree, fetchLibraries, fetchPathPicker } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { batchRenameManagedPaths, undoBatchRename } from "../lib/powertools";
import { RenamePage } from "./RenamePage";

vi.mock("@/lib/graphql", () => ({
  fetchLibraries: vi.fn(),
  fetchFolderTree: vi.fn(),
  fetchPathPicker: vi.fn().mockResolvedValue({ roles: ["libraryRoot"], roots: [], entries: [] }),
  addPathPickerRoot: vi.fn(),
}));
vi.mock("../lib/powertools", () => ({
  batchRenameManagedPaths: vi.fn(),
  undoBatchRename: vi.fn(),
}));

beforeEach(() => {
  vi.clearAllMocks();
  delete (window as { beamfallHost?: unknown }).beamfallHost;
  vi.mocked(fetchLibraries).mockResolvedValue([
    { id: "library-local", title: "Local", pluginID: null, previewClips: false, restricted: false },
  ]);
  vi.mocked(fetchFolderTree).mockResolvedValue({
    name: "Movies",
    path: "/srv/Movies",
    kind: "folder",
    size: 0,
    modifiedAt: "",
    children: [
      { name: "one.mp4", path: "/srv/Movies/one.mp4", kind: "file", size: 1, modifiedAt: "" },
      { name: "two.mp4", path: "/srv/Movies/two.mp4", kind: "file", size: 1, modifiedAt: "" },
    ],
  });
});

function renderPage() {
  return render(
    <I18nProvider>
      <RenamePage />
    </I18nProvider>,
  );
}

async function loadFiles(user: ReturnType<typeof userEvent.setup>) {
  await screen.findByText("Batch rename");
  await user.type(screen.getByLabelText("Folder"), "/srv/Movies");
  await user.click(screen.getByRole("button", { name: "Load files" }));
  // Under the default (no-op) pattern each file shows in both the Current and
  // New columns, so wait on the row count rather than a single unique match.
  await screen.findAllByText("one.mp4");
}

describe("RenamePage", () => {
  it("picks the number width from a list, defaulting to two digits", async () => {
    const user = userEvent.setup();
    renderPage();
    await loadFiles(user);

    const digits = screen.getByRole("combobox", { name: "Number digits" });
    expect(digits).toHaveTextContent("01");
    expect(screen.getByRole("button", { name: "Help: Find" })).toBeInTheDocument();

    await user.type(screen.getByLabelText("Prefix ({n} = number)"), "Part ");
    expect(await screen.findByText("Part 01 one.mp4")).toBeInTheDocument();

    await user.click(digits);
    await user.click(await screen.findByRole("option", { name: "001" }));
    expect(await screen.findByText("Part 001 one.mp4")).toBeInTheDocument();
  });

  it("starts with the empty preview catalog state", async () => {
    renderPage();
    expect(await screen.findByText("Load a folder to preview renames.")).toBeInTheDocument();
  });

  it("previews a find/replace pattern over the loaded files", async () => {
    const user = userEvent.setup();
    renderPage();
    await loadFiles(user);

    await user.type(screen.getByLabelText("Find"), "one");
    await user.type(screen.getByLabelText("Replace"), "uno");

    await waitFor(() => expect(screen.getByText("uno.mp4")).toBeInTheDocument());
    // Apply button reflects the single changed file.
    expect(screen.getByRole("button", { name: /^Apply \(1\)$/ })).toBeEnabled();
  });

  it("shows the server's refusal when renaming is disabled", async () => {
    const refusal = "This workflow is disabled in Console → Optional features.";
    vi.mocked(batchRenameManagedPaths).mockRejectedValueOnce(new ApiError(refusal, 200));
    const user = userEvent.setup();
    renderPage();
    await loadFiles(user);
    await user.type(screen.getByLabelText("Find"), "one");
    await user.type(screen.getByLabelText("Replace"), "uno");
    await user.click(screen.getByRole("button", { name: /^Apply \(1\)$/ }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: /^Apply \(1\)$/ }));

    expect(await screen.findByRole("alert")).toHaveTextContent(refusal);
    expect(screen.getByRole("button", { name: "Undo" })).toBeDisabled();
  });

  it("keeps Apply off after the folder changes until the new folder loads (CORE-0755)", async () => {
    const user = userEvent.setup();
    renderPage();
    await loadFiles(user);
    await user.type(screen.getByLabelText("Find"), "one");
    await user.type(screen.getByLabelText("Replace"), "uno");
    expect(await screen.findByRole("button", { name: /^Apply \(1\)$/ })).toBeEnabled();

    await user.type(screen.getByLabelText("Folder"), "/Other");
    expect(screen.getByRole("button", { name: /^Apply \(1\)$/ })).toBeDisabled();

    vi.mocked(fetchFolderTree).mockResolvedValueOnce({
      name: "Other",
      path: "/srv/Movies/Other",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [
        {
          name: "one.mkv",
          path: "/srv/Movies/Other/one.mkv",
          kind: "file",
          size: 1,
          modifiedAt: "",
        },
      ],
    });
    await user.click(screen.getByRole("button", { name: "Load files" }));
    expect(await screen.findByText("uno.mkv")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Apply \(1\)$/ })).toBeEnabled();
    expect(fetchFolderTree).toHaveBeenLastCalledWith("library-local", "/srv/Movies/Other", 1);
  });

  it("applies a journaled batch then undoes it", async () => {
    vi.mocked(batchRenameManagedPaths).mockResolvedValue({
      batchID: "batch-7",
      kind: "rename",
      affected: 1,
    });
    vi.mocked(undoBatchRename).mockResolvedValue({
      batchID: "batch-7",
      kind: "rename",
      affected: 1,
    });
    const user = userEvent.setup();
    renderPage();
    await loadFiles(user);

    await user.type(screen.getByLabelText("Find"), "one");
    await user.type(screen.getByLabelText("Replace"), "uno");
    await user.click(screen.getByRole("button", { name: /^Apply \(1\)$/ }));
    // The batch is destructive: nothing is renamed until the dialog confirms.
    expect(batchRenameManagedPaths).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: /^Apply \(1\)$/ }));

    await waitFor(() =>
      expect(batchRenameManagedPaths).toHaveBeenCalledWith("library-local", [
        { path: "/srv/Movies/one.mp4", name: "uno.mp4" },
      ]),
    );
    await screen.findByText(/Renamed 1 file/);

    // Undo is enabled once a batch landed; it targets the kept batch id.
    const undoBtn = screen.getByRole("button", { name: "Undo" });
    expect(undoBtn).toBeEnabled();
    await user.click(undoBtn);
    await waitFor(() => expect(undoBatchRename).toHaveBeenCalledWith("batch-7"));
  });

  it("browses source folders with incomingFolder so library folders are selectable", async () => {
    vi.mocked(fetchPathPicker).mockImplementation(async ({ role, path }) => ({
      runtime: "bare",
      roles: ["libraryRoot", "incomingFolder"],
      role,
      purposeKey: `pathPicker.${role}`,
      previewTimeoutMs: 75,
      maxPreviewEntries: 5,
      roots: [{ name: "srv", path: "/srv", entryClass: "ordinary" }],
      entries: path
        ? [
            {
              name: "Movies",
              path,
              kind: "folder",
              accessError: "none",
              entryClass: "ordinary",
              selectable: role !== "libraryRoot",
              reasonCode: role === "libraryRoot" ? "overlaps-library-root" : undefined,
              mediaCount: 2,
              previewTimeoutMs: 75,
              maxPreviewEntries: 5,
              truncated: false,
              children: [],
            },
          ]
        : [],
    }));
    const user = userEvent.setup();
    renderPage();
    await screen.findByText("Batch rename");

    await user.type(screen.getByLabelText("Folder"), "/srv/Movies");
    await user.click(screen.getByRole("button", { name: "Browse" }));

    const browser = await screen.findByRole("group", { name: "Folder browser" });
    const useBtn = await within(browser).findByRole("button", { name: "Use this folder" });
    expect(useBtn).toBeEnabled();
    expect(fetchPathPicker).toHaveBeenCalledWith(
      expect.objectContaining({
        role: "incomingFolder",
        libraryID: "library-local",
        path: "/srv/Movies",
      }),
    );
  });
});

describe("RenamePage CORE-0060 recovery", () => {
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
});

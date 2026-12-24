import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, MemoryRouter, RouterProvider } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetRescansForTest } from "@/components/beamfall/LibraryRescan";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import { ApiError } from "@/lib/api";
import {
  browseServerFolders,
  createTypedLibrary,
  deleteLibrary,
  disableScraperCredential,
  fetchConsoleConfig,
  fetchFolderTree,
  fetchJobs,
  fetchLibraries,
  fetchLibraryTypes,
  fetchLiveSourceConfig,
  fetchPathPicker,
  fetchPlugins,
  fetchSchedules,
  fetchSkipDetectionEnabled,
  fetchSonicAnalysisEnabled,
  fetchWatcherStatus,
  followFeed,
  refreshLibraryMetadata,
  scanLibrary,
  searchFeeds,
  setLibraryPreviewClips,
  setLibraryRestricted,
  setLibraryRoots,
  setLibraryShowOnHome,
  setLibraryWatchHistory,
  setLiveSourceConfig,
  setScheduleEnabled,
  setScheduleTrigger,
  setScraperCredential,
  setSonicAnalysisEnabled,
} from "@/lib/graphql";
import type {
  ConsoleConfigInfo,
  CreatedLibraryInfo,
  LibraryInfo,
  LibrarySetupFieldInfo,
  LibrarySetupInfo,
  LibraryTypeInfo,
  PathPickerEntryInfo,
  PathPickerInfo,
  ScheduleInfo,
} from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { setManifestRefresher } from "@/lib/manifestRefresh";
import { type SessionState, useSession } from "@/lib/session";
import { setAdminEpochSignal } from "../adminEpoch";
import { AddLibrary } from "./AddLibrary";
import { Libraries, Sources } from "./Libraries";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

type User = ReturnType<typeof userEvent.setup>;

/** Step one of Add a library: pick the type, then Continue to its setup. */
async function chooseType(user: User, name: RegExp) {
  await user.click(await screen.findByRole("radio", { name }));
  await user.click(screen.getByRole("button", { name: "Continue" }));
}

vi.mock("@/lib/session", () => ({ useSession: vi.fn(() => ({ revealed: false })) }));
vi.mock("@/lib/graphql", async () => ({
  addPathPickerRoot: vi.fn(),
  browseServerFolders: vi.fn(),
  createLibrary: vi.fn(),
  createTypedLibrary: vi.fn(),
  deleteLibrary: vi.fn(),
  disableScraperCredential: vi.fn(),
  fetchConsoleConfig: vi.fn().mockResolvedValue({ plugins: [] }),
  fetchEncryptedLibraryStatus: vi
    .fn()
    .mockResolvedValue({ libraryID: "", provisioned: false, sealed: false }),
  fetchFolderTree: vi.fn(),
  fetchImporters: vi.fn().mockResolvedValue([]),
  fetchJobs: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchLibraryTypes: vi.fn().mockResolvedValue([]),
  fetchLiveSourceConfig: vi.fn(),
  fetchPathPicker: vi.fn(),
  fetchPlugins: vi.fn(),
  fetchSchedules: vi.fn().mockResolvedValue([]),
  fetchSkipDetectionEnabled: vi.fn(),
  fetchSonicAnalysisEnabled: vi.fn(async () => []),
  followFeed: vi.fn(),
  // The refusal parser is pure: the real one reads the mocked errors.
  librarySetupRefusals: (
    await vi.importActual<typeof import("@/lib/graphql/manage")>("@/lib/graphql/manage")
  ).librarySetupRefusals,
  fetchTrashedLibraries: vi.fn().mockResolvedValue([]),
  fetchWatcherStatus: vi
    .fn()
    .mockResolvedValue([{ libraryID: "library-1", title: "Library", state: "watching" }]),
  refreshLibraryMetadata: vi.fn(),
  scanLibrary: vi.fn(),
  searchFeeds: vi.fn(),
  setLibraryPreviewClips: vi.fn(),
  setLibraryShowOnHome: vi.fn(),
  setLibraryWatchHistory: vi.fn(),
  setLibraryRestricted: vi.fn(),
  setLibraryRoots: vi.fn(),
  setLiveSourceConfig: vi.fn(),
  setScheduleEnabled: vi.fn(),
  setScheduleTrigger: vi.fn(),
  setScraperCredential: vi.fn(),
  setSkipDetectionEnabled: vi.fn(),
  setSonicAnalysisEnabled: vi.fn(),
  validateScraperCredential: vi.fn(),
}));

function pickerEntry(path: string, children?: PathPickerEntryInfo[]): PathPickerEntryInfo {
  return {
    name: path.slice(path.lastIndexOf("/") + 1),
    path,
    kind: "folder",
    accessError: "none",
    entryClass: "ordinary",
    selectable: true,
    mediaCount: 0,
    previewTimeoutMs: 1000,
    maxPreviewEntries: 50,
    truncated: false,
    children,
  };
}

// The folder browser's server answer: /mnt is the one location and holds /mnt/tv.
function pickerAnswer(path?: string): PathPickerInfo {
  const children: Record<string, PathPickerEntryInfo[]> = {
    "/mnt": [pickerEntry("/mnt/tv")],
    "/mnt/tv": [],
  };
  return {
    runtime: "bare",
    roles: ["libraryRoot"],
    role: "libraryRoot",
    purposeKey: "pathPicker.libraryRoot",
    previewTimeoutMs: 1000,
    maxPreviewEntries: 50,
    roots: [{ name: "mnt", path: "/mnt", entryClass: "mount-point" }],
    entries: path ? [pickerEntry(path, children[path])] : [pickerEntry("/mnt")],
  };
}

describe("Console Libraries scan", () => {
  let refreshed: ReturnType<typeof vi.fn<() => void>>;

  afterEach(() => {
    localStorage.clear();
    setAdvancedSettings(false);
    setManifestRefresher();
  });

  beforeEach(() => {
    // The one-folder scan is an Advanced control (CORE-1117).
    setAdvancedSettings(true);
    vi.clearAllMocks();
    resetRescansForTest();
    refreshed = vi.fn();
    setManifestRefresher(refreshed);
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/Volumes/library"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([]);
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [
        {
          name: "library",
          path: "/Volumes/library",
          kind: "folder",
          size: 0,
          modifiedAt: "",
          children: [
            {
              name: "incoming",
              path: "/Volumes/library/incoming",
              kind: "folder",
              size: 0,
              modifiedAt: "",
            },
          ],
        },
      ],
    });
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    vi.mocked(browseServerFolders).mockResolvedValue({
      name: "library",
      path: "/Volumes/library",
      kind: "folder",
    } as never);
  });

  function renderLibraries() {
    return render(
      <MemoryRouter>
        <I18nProvider>
          <Libraries />
        </I18nProvider>
      </MemoryRouter>,
    );
  }

  async function openFolderScan() {
    await screen.findByText("Scan one folder");
  }

  it("marks a folder the server cannot find on the library card (CORE-1606)", async () => {
    vi.mocked(browseServerFolders).mockRejectedValue(new Error("folder does not exist"));
    renderLibraries();

    expect(await screen.findByText("Folder not found", {}, { timeout: 5000 })).toBeVisible();
    expect(screen.getByText(/Remove this folder and add the right one below/)).toBeVisible();
    expect(browseServerFolders).toHaveBeenCalledWith("/Volumes/library", 0);
  });

  it("opens the Library's folders when a Needs attention link targets them (CORE-2309)", async () => {
    const scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView = scrollIntoView;
    render(
      <MemoryRouter initialEntries={["/console/libraries#folders-library-1"]}>
        <I18nProvider>
          <Libraries />
        </I18nProvider>
      </MemoryRouter>,
    );

    await screen.findByRole("button", { name: "Rescan library" });
    const folders = document.getElementById("folders-library-1");
    expect(folders?.closest("details")).toHaveAttribute("open");
    expect(scrollIntoView).toHaveBeenCalled();
    delete (Element.prototype as Partial<Element>).scrollIntoView;
  });

  it("keeps a healthy Library's card folded without a folders link", async () => {
    renderLibraries();

    await screen.findByRole("button", { name: "Rescan library" });
    await waitFor(() => expect(browseServerFolders).toHaveBeenCalled());
    expect(document.getElementById("folders-library-1")?.closest("details")).not.toHaveAttribute(
      "open",
    );
  });

  it("shows no folder warning when the server can read the folder", async () => {
    renderLibraries();

    await screen.findByRole("button", { name: "Rescan library" });
    await waitFor(() => expect(browseServerFolders).toHaveBeenCalled());
    expect(screen.queryByText("Folder not found")).toBeNull();
  });

  it("rescans every library folder in one click and follows the jobs", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/Volumes/library", "/Volumes/more"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(scanLibrary)
      .mockResolvedValueOnce({ id: "job-a", status: "queued" })
      .mockResolvedValueOnce({ id: "job-b", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([
      {
        id: "job-a",
        kind: "scan",
        status: "completed",
        progress: { current: 4, total: 4, unit: "files" },
      },
      {
        id: "job-b",
        kind: "scan",
        status: "completed",
        progress: { current: 2, total: 2, unit: "files" },
      },
    ]);
    renderLibraries();

    await user.click(await screen.findByRole("button", { name: "Rescan library" }));

    expect(scanLibrary).toHaveBeenCalledWith("library-1", "/Volumes/library");
    expect(scanLibrary).toHaveBeenCalledWith("library-1", "/Volumes/more");
    expect(await screen.findByRole("status")).toHaveTextContent("Scanning");
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Scan finished"), {
      timeout: 4000,
    });
  });

  it("reports a rescan with a folder that failed to queue as failed, not finished", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/Volumes/library", "/Volumes/gone"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(scanLibrary)
      .mockResolvedValueOnce({ id: "job-a", status: "queued" })
      .mockRejectedValueOnce(new Error("folder is missing"));
    vi.mocked(fetchJobs).mockResolvedValue([
      {
        id: "job-a",
        kind: "scan",
        status: "completed",
        progress: { current: 4, total: 4, unit: "files" },
      },
    ]);
    renderLibraries();

    await user.click(await screen.findByRole("button", { name: "Rescan library" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Scanning");
    await waitFor(() => expect(fetchJobs).toHaveBeenCalled(), { timeout: 4000 });
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("folder is missing"), {
      timeout: 4000,
    });
    expect(screen.getByRole("status")).not.toHaveTextContent("Scan finished");
  });

  it("offers only the Library roots and descendants", async () => {
    const user = userEvent.setup();
    renderLibraries();
    await openFolderScan();

    const picker = await screen.findByLabelText("Folder to scan");
    await waitFor(() => expect(picker).toHaveTextContent("/Volumes/library"));
    await user.click(picker);

    expect(await screen.findByRole("option", { name: "/Volumes/library" })).toBeVisible();
    expect(screen.getByRole("option", { name: "/Volumes/library/incoming" })).toBeVisible();
    expect(screen.queryByRole("option", { name: "/" })).toBeNull();
    expect(screen.queryByText("/Volumes/sibling")).toBeNull();
    expect(fetchFolderTree).toHaveBeenCalledWith("library-1", undefined, 2);
  });

  it("renders a rejected scan without leaking an unhandled rejection", async () => {
    const user = userEvent.setup();
    const unhandled = vi.fn();
    window.addEventListener("unhandledrejection", unhandled);
    vi.mocked(scanLibrary).mockRejectedValueOnce(new Error("folder is outside the library roots"));
    renderLibraries();
    await openFolderScan();

    await user.click(await screen.findByRole("button", { name: "Scan" }));

    // The card's scan status reports the failure (CORE-2012).
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Scan failed"));
    expect(screen.getByRole("status")).toHaveTextContent("folder is outside the library roots");
    expect(unhandled).not.toHaveBeenCalled();
    window.removeEventListener("unhandledrejection", unhandled);
  });

  it("enqueues a valid in-root scan", async () => {
    const user = userEvent.setup();
    renderLibraries();
    await openFolderScan();

    await user.click(await screen.findByRole("button", { name: "Scan" }));

    await waitFor(() => expect(scanLibrary).toHaveBeenCalledWith("library-1", "/Volumes/library"));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("acknowledges a one-folder scan and follows it to the end (CORE-2012)", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchJobs).mockResolvedValue([
      {
        id: "scan-job",
        kind: "scan",
        status: "completed",
        progress: { current: 3, total: 3, unit: "files" },
      },
    ]);
    renderLibraries();
    await openFolderScan();

    await user.click(await screen.findByRole("button", { name: "Scan" }));

    expect(await screen.findByRole("status")).toHaveTextContent("Scanning");
    // The folder's Scan button turns into a disabled "Scanning…" like the rescan buttons.
    expect(screen.queryByRole("button", { name: "Scan" })).toBeNull();
    for (const button of screen.getAllByRole("button", { name: "Scanning…" })) {
      expect(button).toBeDisabled();
    }
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Scan finished"), {
      timeout: 4000,
    });
    expect(screen.getByRole("status")).toHaveTextContent("Checked 3 files.");
  });

  it("asks to unlock the Console when a one-folder scan is refused (CORE-2012)", async () => {
    const user = userEvent.setup();
    vi.mocked(scanLibrary).mockRejectedValueOnce(new ApiError("admin session required", 403));
    renderLibraries();
    await openFolderScan();

    await user.click(await screen.findByRole("button", { name: "Scan" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Unlock server settings, then scan again.",
    );
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("saves an added folder at once", async () => {
    const user = userEvent.setup();
    renderLibraries();

    await user.type(await screen.findByLabelText("Add a folder"), "/Volumes/more");
    await user.click(screen.getByRole("button", { name: "Add folder" }));

    await waitFor(() =>
      expect(setLibraryRoots).toHaveBeenCalledWith("library-1", [
        "/Volumes/library",
        "/Volumes/more",
      ]),
    );
  });

  it("serializes folder saves so a quick second edit keeps the first", async () => {
    const user = userEvent.setup();
    let finishSave: () => void = () => {};
    vi.mocked(setLibraryRoots).mockImplementationOnce(
      () => new Promise<void>((resolve) => (finishSave = resolve)) as never,
    );
    renderLibraries();

    const field = await screen.findByLabelText("Add a folder");
    await user.type(field, "/Volumes/a");
    await user.click(screen.getByRole("button", { name: "Add folder" }));
    // The first save is still in flight, so the folder controls wait for it.
    await user.type(field, "x");
    expect(screen.getByRole("button", { name: "Add folder" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Remove /Volumes/library" })).toBeDisabled();

    finishSave();
    await waitFor(() => expect(screen.getByLabelText("Add a folder")).toHaveValue(""));
    // The library refresh still reports the old roots; the next save builds on the saved list.
    await user.type(field, "/Volumes/b");
    await user.click(screen.getByRole("button", { name: "Add folder" }));

    await waitFor(() =>
      expect(setLibraryRoots).toHaveBeenLastCalledWith("library-1", [
        "/Volumes/library",
        "/Volumes/a",
        "/Volumes/b",
      ]),
    );
    expect(setLibraryRoots).toHaveBeenCalledTimes(2);
  });

  it("keeps a path typed in another card and its folder browser through a folder save", async () => {
    const user = userEvent.setup();
    const second: LibraryInfo = {
      id: "library-2",
      title: "Second",
      pluginID: null,
      roots: ["/Volumes/second"],
      previewClips: true,
      restricted: false,
    };
    const first = (await fetchLibraries())[0];
    vi.mocked(fetchLibraries).mockClear().mockResolvedValue([first, second]);
    renderLibraries();

    const [firstField, secondField] = await screen.findAllByLabelText("Add a folder");
    await user.type(secondField, "/Volumes/unfinished");
    // The save starts a library refresh; hold it so its loading state is observable.
    let finishRefresh: (libraries: LibraryInfo[]) => void = () => {};
    vi.mocked(fetchLibraries).mockReturnValueOnce(
      new Promise<LibraryInfo[]>((resolve) => {
        finishRefresh = resolve;
      }),
    );
    await user.type(firstField, "/Volumes/more");
    await user.click(screen.getAllByRole("button", { name: "Add folder" })[0]);

    await waitFor(() => expect(fetchLibraries).toHaveBeenCalledTimes(2));
    expect(secondField).toBeInTheDocument();
    expect(secondField).toHaveValue("/Volumes/unfinished");

    finishRefresh([{ ...first, roots: ["/Volumes/library", "/Volumes/more"] }, second]);
    expect(await screen.findByText("/Volumes/more")).toBeInTheDocument();
    expect(screen.getAllByLabelText("Add a folder")[1]).toBe(secondField);
    expect(secondField).toHaveValue("/Volumes/unfinished");
  });

  it("holds the folder browser's Add while a save runs, so a second folder is not dropped", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchPathPicker).mockImplementation(({ path }) =>
      Promise.resolve(pickerAnswer(path ?? undefined)),
    );
    let finishSave: () => void = () => {};
    vi.mocked(setLibraryRoots).mockImplementationOnce(
      () => new Promise<void>((resolve) => (finishSave = resolve)) as never,
    );
    renderLibraries();

    await user.click(await screen.findByRole("button", { name: "Browse" }));
    const browser = screen.getByRole("group", { name: "Folder browser" });
    await user.click(await within(browser).findByRole("button", { name: "/mnt" }));
    const add = within(browser).getByRole("button", { name: "Add this folder" });
    await waitFor(() => expect(add).toBeEnabled());
    await user.click(add);
    // The first save is in flight: open the next folder and try to add it too.
    await user.click(await within(browser).findByRole("button", { name: "tv" }));
    await within(browser).findByText("No folders inside this one.");
    expect(add).toBeDisabled();
    await user.click(add);
    expect(setLibraryRoots).toHaveBeenCalledTimes(1);

    finishSave();
    // The browser is still on the second folder, and it can now be added.
    await waitFor(() => expect(add).toBeEnabled());
    expect(browser).toBeInTheDocument();
    await user.click(add);

    await waitFor(() =>
      expect(setLibraryRoots).toHaveBeenLastCalledWith("library-1", [
        "/Volumes/library",
        "/mnt",
        "/mnt/tv",
      ]),
    );
    await waitFor(() => expect(browser).not.toBeInTheDocument());
  });

  it("keeps the folder browser open when its folder could not be saved", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchPathPicker).mockImplementation(({ path }) =>
      Promise.resolve(pickerAnswer(path ?? undefined)),
    );
    vi.mocked(setLibraryRoots).mockRejectedValueOnce(new Error("folder overlaps another library"));
    renderLibraries();

    await user.click(await screen.findByRole("button", { name: "Browse" }));
    const browser = screen.getByRole("group", { name: "Folder browser" });
    await user.click(await within(browser).findByRole("button", { name: "/mnt" }));
    const add = within(browser).getByRole("button", { name: "Add this folder" });
    await waitFor(() => expect(add).toBeEnabled());
    await user.click(add);

    expect(await screen.findByRole("alert")).toHaveTextContent("folder overlaps another library");
    expect(browser).toBeInTheDocument();
    expect(add).toBeEnabled();
  });

  it("removes a folder only after the confirm", async () => {
    const user = userEvent.setup();
    renderLibraries();

    await user.click(await screen.findByRole("button", { name: "Remove /Volumes/library" }));
    expect(setLibraryRoots).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Remove" }));

    await waitFor(() => expect(setLibraryRoots).toHaveBeenCalledWith("library-1", []));
  });

  it("deletes a library through the confirm dialog and reloads the list (CORE-1171)", async () => {
    const user = userEvent.setup();
    vi.mocked(deleteLibrary).mockResolvedValue(undefined);
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    await user.click(within(card).getByRole("button", { name: "Delete library" }));
    const dialog = screen.getByRole("alertdialog", { name: "Delete Library?" });
    expect(deleteLibrary).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Delete library" }));

    await waitFor(() => expect(deleteLibrary).toHaveBeenCalledWith("library-1"));
    await waitFor(() =>
      expect(screen.queryByRole("article", { name: "Library" })).not.toBeInTheDocument(),
    );
  });

  it("refreshes all of a Library's metadata only after a confirm that warns it takes a while (CORE-1136)", async () => {
    const user = userEvent.setup();
    vi.mocked(refreshLibraryMetadata).mockResolvedValue({ id: "job-1", status: "queued" });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    await user.click(within(card).getByRole("button", { name: "Refresh all metadata" }));
    const dialog = screen.getByRole("alertdialog", {
      name: "Refresh metadata for every item in this library?",
    });
    expect(within(dialog).getByText(/Locked fields keep their values/)).toBeInTheDocument();
    expect(within(dialog).getByText(/may take a while/)).toBeInTheDocument();
    expect(refreshLibraryMetadata).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Refresh all metadata" }));

    await waitFor(() => expect(refreshLibraryMetadata).toHaveBeenCalledWith("library-1"));
    const status = await within(card).findByRole("status");
    expect(status).toHaveTextContent("Metadata refresh queued.");
    expect(within(status).getByRole("link", { name: "Follow it in Operations" })).toHaveAttribute(
      "href",
      "/console/operations",
    );
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("keeps the refresh dialog open and says so when the server refuses (CORE-1136)", async () => {
    const user = userEvent.setup();
    vi.mocked(refreshLibraryMetadata).mockRejectedValue(new Error("admin session required"));
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    await user.click(within(card).getByRole("button", { name: "Refresh all metadata" }));
    const dialog = screen.getByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Refresh all metadata" }));

    expect(await within(dialog).findByText("admin session required")).toBeInTheDocument();
    expect(within(card).queryByText("Metadata refresh queued.")).not.toBeInTheDocument();
  });

  it("keeps a Library off Home with its Show on Home switch and reloads the list (CORE-2360)", async () => {
    const user = userEvent.setup();
    vi.mocked(setLibraryShowOnHome).mockResolvedValue({ id: "library-1", showOnHome: false });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    // A Library the server sends without the field is shown on Home (the default).
    const toggle = within(card).getByRole("switch", { name: /Show on Home/ });
    expect(toggle).toBeChecked();
    expect(within(card).getByText(/stays in the menu and in search/)).toBeInTheDocument();
    const loads = vi.mocked(fetchLibraries).mock.calls.length;

    toggle.focus();
    await user.keyboard(" ");

    await waitFor(() => expect(setLibraryShowOnHome).toHaveBeenCalledWith("library-1", false));
    await waitFor(() => expect(vi.mocked(fetchLibraries).mock.calls.length).toBeGreaterThan(loads));
  });

  it("changes a Library's Preview clips with its switch and reloads the list", async () => {
    const user = userEvent.setup();
    vi.mocked(setLibraryPreviewClips).mockResolvedValue({ id: "library-1", previewClips: false });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = within(card).getByRole("switch", { name: /Preview clips/ });
    const before = toggle.getAttribute("aria-checked") === "true";
    const loads = vi.mocked(fetchLibraries).mock.calls.length;

    toggle.focus();
    await user.keyboard(" ");

    await waitFor(() => expect(setLibraryPreviewClips).toHaveBeenCalledWith("library-1", !before));
    await waitFor(() => expect(vi.mocked(fetchLibraries).mock.calls.length).toBeGreaterThan(loads));
  });

  it("shows a Library already hidden from Home with its switch off (CORE-2360)", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/Volumes/library"],
        previewClips: true,
        showOnHome: false,
        restricted: false,
      },
    ]);
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    expect(within(card).getByRole("switch", { name: /Show on Home/ })).not.toBeChecked();
  });

  it("stops recording a Library's plays with its Keep watch history switch (CORE-5034)", async () => {
    const user = userEvent.setup();
    vi.mocked(setLibraryWatchHistory).mockResolvedValue({ id: "library-1", watchHistory: false });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    // A Library the server sends without the field keeps history (the default).
    const toggle = within(card).getByRole("switch", { name: /Keep watch history/ });
    expect(toggle).toBeChecked();
    expect(within(card).getByText(/start from the beginning/)).toBeInTheDocument();
    const loads = vi.mocked(fetchLibraries).mock.calls.length;

    toggle.focus();
    await user.keyboard(" ");

    await waitFor(() => expect(setLibraryWatchHistory).toHaveBeenCalledWith("library-1", false));
    await waitFor(() => expect(vi.mocked(fetchLibraries).mock.calls.length).toBeGreaterThan(loads));
  });

  it("says so when the Keep watch history switch could not be saved (CORE-5034)", async () => {
    const user = userEvent.setup();
    vi.mocked(setLibraryWatchHistory).mockRejectedValue(new Error("offline"));
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = within(card).getByRole("switch", { name: /Keep watch history/ });
    toggle.focus();
    await user.keyboard(" ");

    expect(
      await within(card).findByText("The change was not saved. Try again."),
    ).toBeInTheDocument();
    expect(toggle).toBeChecked();
  });

  it("shows a Library that keeps no watch history with its switch off (CORE-5034)", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: null,
        roots: ["/Volumes/library"],
        previewClips: true,
        watchHistory: false,
        restricted: false,
      },
    ]);
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    expect(within(card).getByRole("switch", { name: /Keep watch history/ })).not.toBeChecked();
  });

  it("turns sonic analysis on per Library and reloads the toggle (CORE-3113)", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([
      { libraryID: "library-1", enabled: false, available: true },
    ]);
    vi.mocked(setSonicAnalysisEnabled).mockResolvedValue({
      libraryID: "library-1",
      enabled: true,
      available: true,
    });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = await within(card).findByRole("switch", { name: /Analyze music/ });
    await waitFor(() => expect(toggle).toBeEnabled());
    expect(toggle).not.toBeChecked();
    const loads = vi.mocked(fetchSonicAnalysisEnabled).mock.calls.length;

    toggle.focus();
    await user.keyboard(" ");

    await waitFor(() => expect(setSonicAnalysisEnabled).toHaveBeenCalledWith("library-1", true));
    await waitFor(() =>
      expect(vi.mocked(fetchSonicAnalysisEnabled).mock.calls.length).toBeGreaterThan(loads),
    );
  });

  it("disables sonic analysis with an explanation while no analyser is available (CORE-3113)", async () => {
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([
      { libraryID: "library-1", enabled: false, available: false },
    ]);
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = await within(card).findByRole("switch", { name: /Analyze music/ });
    expect(toggle).toBeDisabled();
    expect(within(card).getByText(/no analyzer is installed/)).toBeInTheDocument();
  });

  describe("scan timer (CORE-1134)", () => {
    function scanSchedule(overrides: Partial<ScheduleInfo> = {}): ScheduleInfo {
      return {
        id: "scan:library-1",
        jobKind: "scan",
        enabled: true,
        orphaned: false,
        nextDue: "",
        lastEnqueued: "",
        trigger: { kind: "every", n: 12, unit: "hours", weekday: 0, hour: 0, minute: 0 },
        ...overrides,
      };
    }

    beforeEach(() => {
      vi.mocked(fetchSchedules).mockResolvedValue([scanSchedule()]);
    });

    it("turns a Library's scan timer off and says so on the card", async () => {
      const user = userEvent.setup();
      vi.mocked(fetchWatcherStatus).mockResolvedValueOnce([
        { libraryID: "library-1", title: "Library", state: "unavailable" },
      ]);
      vi.mocked(setScheduleEnabled).mockResolvedValue({ id: "scan:library-1", enabled: false });
      renderLibraries();

      const card = await screen.findByRole("article", { name: "Library" });
      const toggle = await within(card).findByRole("switch", { name: /Scan on a timer/ });
      expect(toggle).toBeChecked();
      expect(within(card).getByText("Rescans every 12 hours")).toBeInTheDocument();

      toggle.focus();
      await user.keyboard(" ");

      await waitFor(() => expect(setScheduleEnabled).toHaveBeenCalledWith("scan:library-1", false));
      await waitFor(() =>
        expect(within(card).getByRole("switch", { name: /Scan on a timer/ })).not.toBeChecked(),
      );
      expect(within(card).getByText("Rescan after adding files")).toBeInTheDocument();
      expect(within(card).queryByLabelText("How often")).toBeNull();
    });

    it("changes how often a Library's scan timer runs", async () => {
      const user = userEvent.setup();
      vi.mocked(setScheduleTrigger).mockResolvedValue(
        scanSchedule({
          trigger: { kind: "every", n: 6, unit: "hours", weekday: 0, hour: 0, minute: 0 },
        }),
      );
      renderLibraries();

      const card = await screen.findByRole("article", { name: "Library" });
      const interval = await within(card).findByLabelText("How often");
      expect(interval).toHaveTextContent("Every 12 hours");
      await user.click(interval);
      await user.click(await screen.findByRole("option", { name: "Every 6 hours" }));

      await waitFor(() =>
        expect(setScheduleTrigger).toHaveBeenCalledWith("scan:library-1", {
          kind: "every",
          n: 6,
          unit: "hours",
        }),
      );
      await waitFor(() =>
        expect(within(card).getByLabelText("How often")).toHaveTextContent("Every 6 hours"),
      );
    });

    it("keeps the switch where it was when the server refuses the change", async () => {
      const user = userEvent.setup();
      vi.mocked(setScheduleEnabled).mockRejectedValue(new Error("admin session required"));
      renderLibraries();

      const card = await screen.findByRole("article", { name: "Library" });
      const toggle = await within(card).findByRole("switch", { name: /Scan on a timer/ });
      toggle.focus();
      await user.keyboard(" ");

      expect(
        await within(card).findByText("The scan timer was not saved. Try again."),
      ).toBeInTheDocument();
      expect(within(card).getByRole("switch", { name: /Scan on a timer/ })).toBeChecked();
    });
  });

  it("restricts a Library from an unlocked session and reloads the list (CORE-2463)", async () => {
    const user = userEvent.setup();
    vi.mocked(useSession).mockReturnValue({ revealed: true } as SessionState);
    vi.mocked(setLibraryRestricted).mockResolvedValue({ id: "library-1", restricted: true });
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = within(card).getByRole("switch", { name: /Restricted/ });
    expect(toggle).not.toBeChecked();
    expect(toggle).toBeEnabled();
    const loads = vi.mocked(fetchLibraries).mock.calls.length;

    toggle.focus();
    await user.keyboard(" ");

    await waitFor(() => expect(setLibraryRestricted).toHaveBeenCalledWith("library-1", true));
    await waitFor(() => expect(vi.mocked(fetchLibraries).mock.calls.length).toBeGreaterThan(loads));
    expect(refreshed).toHaveBeenCalledTimes(1);
  });

  it("holds the Restricted switch until the session is unlocked (CORE-2463)", async () => {
    vi.mocked(useSession).mockReturnValue({ revealed: false } as SessionState);
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    expect(within(card).getByRole("switch", { name: /Restricted/ })).toBeDisabled();
    expect(within(card).getByText(/Unlock with the Restrictions PIN first/)).toBeInTheDocument();
    expect(setLibraryRestricted).not.toHaveBeenCalled();
  });

  it("says so when the server refuses a restriction change (CORE-2463)", async () => {
    const user = userEvent.setup();
    vi.mocked(useSession).mockReturnValue({ revealed: true } as SessionState);
    vi.mocked(setLibraryRestricted).mockRejectedValue(
      new Error("reveal required to change library restriction"),
    );
    renderLibraries();

    const card = await screen.findByRole("article", { name: "Library" });
    const toggle = within(card).getByRole("switch", { name: /Restricted/ });
    toggle.focus();
    await user.keyboard(" ");

    expect(
      await within(card).findByText("The change was not saved. Try again."),
    ).toBeInTheDocument();
    expect(refreshed).not.toHaveBeenCalled();
  });
});

// Evidence — WEBUI-CONSOLE-SCAN-ERROR-SILENT-1 (2026-08-21)
// Mutation check: `npm run test -- src/areas/console/sections/Libraries.test.tsx` exited 1 after
// changing the required in-root path to `/Volumes/outside`. Observed failure:
// `expected "vi.fn()" to be called with arguments: [ 'library-1', '/Volumes/outside' ]`; received
// `[ "library-1", "/Volumes/library" ]`. The assertion above was then restored.
// Verify receipt: `npm run test`, head 70ee3aa6dc5e17f00caa9c57831714317cbb746a plus this
// ticket's working-tree diff, exit 0, elapsed 13.8 seconds, UTC 2026-08-21T21:48:09Z through
// 2026-08-21T21:48:31Z, log `/tmp/WEBUI-CONSOLE-SCAN-ERROR-SILENT-1-npm-test.log`;
// 93 files and 619 tests passed.

// Library types as the server lists them (ADR-0248): Add a library draws both
// steps from these alone (CORE-4028).
function libraryType(
  pluginID: string,
  id: string,
  displayName: string,
  group: "local" | "remote",
  setup: Partial<LibrarySetupInfo> = {},
  extra: Partial<LibraryTypeInfo> = {},
): LibraryTypeInfo {
  return {
    pluginID,
    id,
    displayName,
    group,
    setup: { kind: "folder", folders: { min: 1, max: 0 }, fields: [], ...setup },
    ...extra,
  };
}

function setupField(
  name: string,
  type: string,
  label: string,
  extra: Partial<LibrarySetupFieldInfo> = {},
): LibrarySetupFieldInfo {
  return { name, type, label, required: false, secret: false, advanced: false, ...extra };
}

const FILMS = libraryType(
  "filmtv",
  "films",
  "Films",
  "local",
  {},
  {
    familyScope: "films",
    icon: "film",
  },
);
const SHOWS = libraryType(
  "filmtv",
  "shows",
  "TV Shows",
  "local",
  {},
  {
    familyScope: "shows",
    icon: "tv",
  },
);
const MUSIC = libraryType(
  "music",
  "music",
  "Music",
  "local",
  {},
  {
    icon: "note",
    description: { en: "Albums and artists, with lyrics and radio." },
  },
);
const KARAOKE = libraryType("karaoke", "karaoke", "Karaoke", "local", {}, { icon: "unknown" });
const PODCASTS = libraryType("podcasts", "podcasts", "Podcasts", "remote", {
  kind: "feed",
  folders: { min: 0, max: 1 },
  folderLabel: "Save episodes in",
  fields: [setupField("feeds", "url-list", "Feeds", { search: "opml" })],
});
const LIVE_TV = libraryType("livetv", "channels", "Live TV", "remote", {
  kind: "provider",
  folders: { min: 0, max: 0 },
  fields: [
    setupField("playlist", "url", "Playlist address", { required: true }),
    setupField("guide", "url", "Guide address"),
    setupField("token", "secret", "Access token", { secret: true }),
    setupField("headers", "header-list", "Request headers", { advanced: true }),
  ],
});

function createdLibrary(
  id: string,
  title: string,
  roots: string[] = [],
  setupRefused: CreatedLibraryInfo["setupRefused"] = [],
): CreatedLibraryInfo {
  return { id, title, roots, setupRefused };
}

/** The one createLibrary request's input. */
function createInput() {
  expect(createTypedLibrary).toHaveBeenCalledTimes(1);
  return vi.mocked(createTypedLibrary).mock.calls[0][0];
}

function renderAddLibraries(section: "libraries" | "sources" | "picker" = "libraries") {
  return render(
    <MemoryRouter
      initialEntries={[
        section === "sources" ? "/console/sources#add-source" : "/console/" + section,
      ]}
    >
      <I18nProvider>
        {section === "picker" ? (
          <AddLibrary onCreated={async () => {}} />
        ) : section === "sources" ? (
          <Sources />
        ) : (
          <Libraries />
        )}
      </I18nProvider>
    </MemoryRouter>,
  );
}

describe("Console Libraries add (CORE-1156, CORE-4028)", () => {
  let refreshed: ReturnType<typeof vi.fn<() => void>>;

  afterEach(() => {
    setManifestRefresher();
    setAdminEpochSignal();
  });

  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    refreshed = vi.fn();
    setManifestRefresher(refreshed);
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([FILMS, SHOWS, MUSIC, KARAOKE, PODCASTS]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([]);
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    vi.mocked(fetchJobs).mockResolvedValue([]);
  });

  it("offers every type the server lists, grouped by where its media comes from", async () => {
    renderAddLibraries("picker");
    const files = await screen.findByRole("group", { name: "From files on this server" });
    const internet = screen.getByRole("group", { name: "From the internet or a provider" });
    for (const name of ["Films", "TV Shows", "Music", "Karaoke"]) {
      expect(within(files).getByRole("radio", { name })).toBeInTheDocument();
    }
    expect(within(internet).getByRole("radio", { name: "Podcasts" })).toBeInTheDocument();
    expect(within(files).queryByRole("radio", { name: "Podcasts" })).not.toBeInTheDocument();
    expect(within(files).getByRole("radio", { name: "Music" })).toHaveAccessibleDescription(
      "Albums and artists, with lyrics and radio.",
    );
    expect(screen.queryByRole("radio", { checked: true })).toBeNull();
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
  });

  it("moves between the types with the arrow keys across groups", async () => {
    const user = userEvent.setup();
    renderAddLibraries("picker");
    await user.click(await screen.findByRole("radio", { name: "Karaoke" }));
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("radio", { name: "Podcasts" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Podcasts" })).toHaveFocus();
    await user.keyboard("{ArrowUp}");
    expect(screen.getByRole("radio", { name: "Karaoke" })).toBeChecked();
    await user.keyboard("{Enter}");
    expect(await screen.findByLabelText("Name")).toHaveFocus();
  });

  it("shows a placeholder while the types load and holds Continue", async () => {
    vi.mocked(fetchLibraryTypes).mockReturnValue(new Promise(() => {}));
    renderAddLibraries();
    expect(await screen.findByTestId("library-types-loading")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
  });

  it("says the types could not be read and reads them again on Try again", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraryTypes).mockRejectedValueOnce(new Error("offline"));
    renderAddLibraries();
    const message = await screen.findByText("Could not load the media types.");
    const alert = message.closest<HTMLElement>("[role=alert]");
    if (!alert) throw new Error("the failure is not announced");
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();

    await user.click(within(alert).getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("radio", { name: "Films" })).toBeInTheDocument();
    expect(fetchLibraryTypes).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
  });

  it("points to Plugins and holds Continue when no type is offered", async () => {
    vi.mocked(fetchLibraryTypes).mockResolvedValue([]);
    renderAddLibraries();
    const link = await screen.findByRole("link", { name: "Open Plugins" });
    expect(link).toHaveAttribute("href", "/console/plugins");
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
  });

  it("asks for the type and then a folder, and sends nothing until both are given", async () => {
    const user = userEvent.setup();
    renderAddLibraries();
    await screen.findByRole("radio", { name: "Music" });
    expect(screen.queryByLabelText("Folder")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(screen.getByText("Choose the kind of media this library holds.")).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Films" })).toHaveFocus();

    await chooseType(user, /^Music/);
    expect(screen.getByLabelText("Name")).toHaveFocus();
    await user.click(screen.getByRole("button", { name: "Create Library" }));
    expect(screen.getByText("Add the folder this library's media is in.")).toBeInTheDocument();
    expect(screen.getByLabelText("Folder")).toHaveFocus();
    expect(screen.getByLabelText("Folder")).toHaveAttribute("aria-invalid", "true");
    expect(createTypedLibrary).not.toHaveBeenCalled();
  });

  it("creates the library with its folders in one call and starts the scan", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockResolvedValue(
      createdLibrary("lib-new", "Films", ["/media/films", "/media/more-films"]),
    );
    renderAddLibraries();

    await chooseType(user, /^Films/);
    await user.type(screen.getByLabelText("Folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Add another folder" }));
    await user.type(screen.getByLabelText("Folder 2"), "/media/more-films");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(createInput()).toEqual({
      title: "Films",
      pluginID: "filmtv",
      libraryType: "films",
      familyScope: "films",
      roots: ["/media/films", "/media/more-films"],
      setup: [],
    });
    expect(refreshed).toHaveBeenCalledTimes(1);
    expect(setLibraryRoots).not.toHaveBeenCalled();
    await waitFor(() => {
      expect(scanLibrary).toHaveBeenCalledWith("lib-new", "/media/films");
    });
    expect(scanLibrary).toHaveBeenCalledWith("lib-new", "/media/more-films");
    expect(await screen.findByText("Added Films. Scanning its folders now.")).toHaveFocus();
  });

  it("shows the new library's card without a manual Refresh (CORE-1102)", async () => {
    const user = userEvent.setup();
    const created: LibraryInfo = {
      id: "lib-new",
      title: "Films",
      pluginID: "filmtv",
      roots: ["/media/films"],
      previewClips: true,
      restricted: false,
    };
    // The server lists the library only once the create has committed.
    vi.mocked(createTypedLibrary).mockImplementation(async () => {
      vi.mocked(fetchLibraries).mockResolvedValue([created]);
      return createdLibrary(created.id, created.title, created.roots);
    });
    renderAddLibraries();

    await chooseType(user, /^Films/);
    await user.type(screen.getByLabelText("Folder"), "/media/films");
    expect(screen.queryByRole("article", { name: "Films" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    expect(await screen.findByRole("article", { name: "Films" })).toBeInTheDocument();
  });

  it("keeps what was typed and shows the server's reason when the create is refused", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValue(new Error("folder is not readable"));
    renderAddLibraries();

    await chooseType(user, /^Karaoke/);
    await user.type(screen.getByLabelText("Name"), "Party songs");
    await user.type(screen.getByLabelText("Folder"), "/media/karaoke");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    const alert = await screen.findByRole("alert", { name: "" });
    await waitFor(() => expect(alert).toHaveTextContent("folder is not readable"));
    expect(alert).toHaveTextContent("Could not");
    expect(createInput()).toMatchObject({
      title: "Party songs",
      pluginID: "karaoke",
      libraryType: "karaoke",
      roots: ["/media/karaoke"],
    });
    expect(screen.getByLabelText("Name")).toHaveValue("Party songs");
    expect(screen.getByLabelText("Folder")).toHaveValue("/media/karaoke");
    expect(scanLibrary).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByRole("radio", { name: "Karaoke" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Karaoke" })).toHaveFocus();
    expect(refreshed).not.toHaveBeenCalled();
  });

  it("shows a refused folder on the folder, not as a bare message", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValue(
      new ApiError("library setup refused: folders: folders-min", 200, {
        errors: [{ message: "library setup refused: folders: folders-min" }],
      }),
    );
    renderAddLibraries();
    await chooseType(user, /^Films/);
    await user.type(screen.getByLabelText("Folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    expect(await screen.findByText("Add the folder this library's media is in.")).toBeVisible();
    expect(screen.getByLabelText("Folder")).toHaveAttribute("aria-invalid", "true");
    expect(screen.queryByText(/library setup refused/)).not.toBeInTheDocument();
  });

  it("sends nothing more once the Admin Session ends mid-create", async () => {
    const user = userEvent.setup();
    const epoch = new AbortController();
    setAdminEpochSignal(epoch.signal);
    vi.mocked(createTypedLibrary).mockImplementation(async () => {
      epoch.abort();
      return createdLibrary("lib-new", "Films", ["/media/films"]);
    });
    renderAddLibraries();
    await chooseType(user, /^Films/);
    await user.type(screen.getByLabelText("Folder"), "/media/films");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalledTimes(1));
    expect(vi.mocked(createTypedLibrary).mock.calls[0][1]).toBe(epoch.signal);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(refreshed).not.toHaveBeenCalled();
    expect(scanLibrary).not.toHaveBeenCalled();
    expect(screen.queryByText(/^Added Films/)).not.toBeInTheDocument();
  });
});

// A provider type (CORE-3984's live source, now declared by its plugin): its
// setup is a playlist address and secrets that are never shown again.
describe("Console Libraries provider setup (CORE-3984, CORE-4028)", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    setManifestRefresher(vi.fn());
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([
      { id: "livetv", displayName: "Live TV", capabilities: ["live-source"] },
    ]);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([FILMS, LIVE_TV]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([]);
    vi.mocked(fetchJobs).mockResolvedValue([]);
    vi.mocked(createTypedLibrary).mockResolvedValue(createdLibrary("lib-live", "Live TV"));
    vi.mocked(setLiveSourceConfig).mockResolvedValue({ libraryID: "lib-live", configured: true });
    vi.mocked(fetchLiveSourceConfig).mockResolvedValue({
      libraryID: "lib-live",
      configured: false,
    });
  });

  afterEach(() => setManifestRefresher());

  function renderDestination(url: string) {
    const router = createMemoryRouter(
      [
        { path: "/console/libraries", element: <Libraries /> },
        { path: "/console/sources", element: <Sources /> },
      ],
      { initialEntries: [url] },
    );
    render(
      <I18nProvider>
        <RouterProvider router={router} />
      </I18nProvider>,
    );
    return router;
  }

  const files = {
    id: "local",
    title: "Cinema",
    pluginID: "filmtv",
    roots: ["/films"],
    previewClips: true,
    restricted: false,
  };
  const lineup = { ...files, id: "lineup", title: "Channels", pluginID: "livetv", roots: [] };

  it("keeps file setup and source settings on separate Console pages", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([files, lineup]);
    const router = renderDestination("/console/libraries");
    expect(await screen.findByRole("article", { name: "Cinema" })).toBeVisible();
    expect(screen.queryByRole("article", { name: "Channels" })).toBeNull();
    expect(fetchLiveSourceConfig).not.toHaveBeenCalled();
    await act(async () => router.navigate("/console/sources"));
    expect(await screen.findByLabelText("Playlist address")).toBeVisible();
    expect(screen.queryByRole("article", { name: "Cinema" })).toBeNull();
    expect(screen.queryByText(/Preview clips|Rescan all libraries|add a folder/i)).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "Add source" }));
    expect(await screen.findByRole("radio", { name: "Live TV" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Films" })).toBeNull();
  });

  it("returns to the previous section on Back after cancelling toolbar setup", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraries).mockResolvedValue([files, lineup]);
    const router = renderDestination("/console/libraries");
    await act(async () => router.navigate("/console/sources#source-lineup"));
    await screen.findByRole("article", { name: "Channels" });
    await user.click(screen.getByRole("button", { name: "Add source" }));
    await user.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(router.state.location.hash).toBe("#source-lineup");
    await act(async () => router.navigate(-1));
    expect(router.state.location.pathname).toBe("/console/libraries");
  });

  it("preserves a mixed plugin's folder bookmark and offers each type on its own page", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraryTypes).mockResolvedValue([
      { ...PODCASTS, pluginID: files.pluginID },
      FILMS,
    ]);
    vi.mocked(fetchLibraries).mockResolvedValue([files]);
    const router = renderDestination("/console/libraries#folders-local");
    expect(await screen.findByRole("article", { name: "Cinema" })).toBeVisible();
    expect(document.getElementById("folders-local")).toBeVisible();
    expect(screen.getByRole("button", { name: "Remove /films" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Rescan library" })).toBeEnabled();
    expect(screen.queryByText("Preview clips")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Add a library" }));
    expect(await screen.findByRole("radio", { name: "Films" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Podcasts" })).toBeNull();
    await act(async () => router.navigate("/console/sources#add-source"));
    expect(await screen.findByRole("article", { name: "Cinema" })).toBeVisible();
    expect(await screen.findByRole("radio", { name: "Podcasts" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Films" })).toBeNull();
  });

  it("keeps downloads in the server-wide rescan and skips live streams", async () => {
    vi.mocked(fetchLibraryTypes).mockResolvedValue([FILMS, LIVE_TV, PODCASTS]);
    vi.mocked(fetchLibraries).mockResolvedValue([
      files,
      lineup,
      { ...files, id: "feed", pluginID: "podcasts", title: "Shows", roots: ["/downloads"] },
    ]);
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    renderDestination("/console/libraries");
    await userEvent
      .setup()
      .click(await screen.findByRole("button", { name: "Rescan all libraries" }));
    expect(scanLibrary).toHaveBeenCalledWith("local", "/films");
    expect(scanLibrary).toHaveBeenCalledWith("feed", "/downloads");
    expect(scanLibrary).toHaveBeenCalledTimes(2);
    // The feed's own settings stay on the Sources page alone.
    expect(screen.queryByText("Shows")).toBeNull();
  });

  it("offers source setup on an empty Sources page even when file libraries exist", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([files]);
    renderDestination("/console/sources");
    // The form waits for its button, so the page starts short (CORE-5036).
    expect(await screen.findByText("No sources yet.")).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Live TV" })).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "Add source" }));
    expect(await screen.findByRole("radio", { name: "Live TV" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Films" })).toBeNull();
    expect(screen.queryByText("Cinema")).toBeNull();
  });

  it("keeps legacy source bookmarks working without moving file links", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([files, lineup]);
    const router = renderDestination("/console/libraries#folders-lineup");
    await waitFor(() => expect(router.state.location.pathname).toBe("/console/sources"));
    expect(router.state.location.hash).toBe("#source-lineup");
    expect(await screen.findByLabelText("Playlist address")).toBeVisible();
    await act(async () => router.navigate("/console/libraries#folders-local"));
    expect(await screen.findByRole("article", { name: "Cinema" })).toBeVisible();
    expect(router.state.location.pathname).toBe("/console/libraries");
  });

  it("follows source and file links within Console and drops a cancelled source draft", async () => {
    const user = userEvent.setup();
    const router = renderDestination("/console/libraries#add-library");
    expect(await screen.findByRole("radio", { name: "Films" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Live TV" })).toBeNull();
    await act(async () => router.navigate("/console/libraries#add-source"));
    await waitFor(() => expect(router.state.location.pathname).toBe("/console/sources"));
    await chooseType(user, /^Live TV/);
    await user.type(screen.getByLabelText("Playlist address"), "https://example.org/draft");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await user.click(await screen.findByRole("button", { name: "Add source" }));
    expect(await screen.findByRole("radio", { name: "Live TV" })).toBeVisible();
    expect(screen.queryByRole("radio", { name: "Films" })).toBeNull();
    await chooseType(user, /^Live TV/);
    expect(screen.getByLabelText("Playlist address")).toHaveValue("");
    expect(createTypedLibrary).not.toHaveBeenCalled();
  });

  it.each(["switch", "back"])(
    "keeps the newer setup draft when an earlier save finishes after %s",
    async (transition) => {
      let complete!: (value: CreatedLibraryInfo) => void;
      vi.mocked(createTypedLibrary).mockReturnValueOnce(
        new Promise((resolve) => {
          complete = resolve;
        }),
      );
      const user = userEvent.setup();
      const refreshed = vi.fn();
      setManifestRefresher(refreshed);
      const router = renderDestination("/console/libraries#add-library");
      await chooseType(user, /^Films/);
      await user.type(screen.getByLabelText("Folder"), "/media/films");
      await user.click(screen.getByRole("button", { name: "Create Library" }));
      expect(createTypedLibrary).toHaveBeenCalledTimes(1);
      await act(async () => router.navigate("/console/sources#add-source"));
      expect(await screen.findByRole("radio", { name: "Live TV" })).toBeVisible();
      const back = transition === "back";
      if (back) await act(async () => router.navigate(-1));
      await chooseType(user, back ? /^Films/ : /^Live TV/);
      const label = back ? "Folder" : "Playlist address";
      const value = back ? "/media/new" : "https://example.org/draft";
      await user.type(screen.getByLabelText(label), value);
      const loads = vi.mocked(fetchLibraries).mock.calls.length;
      await act(async () => complete(createdLibrary("film-id", "Films")));
      expect(refreshed).toHaveBeenCalledTimes(1);
      expect(fetchLibraries).toHaveBeenCalledTimes(loads);
      expect(screen.queryByText(/Added Films/)).toBeNull();
      expect(screen.getByLabelText(label)).toHaveValue(value);
    },
  );

  it("asks for a playlist instead of a folder and sends it with the library in one call", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Live TV/);
    expect(screen.queryByLabelText("Folder")).not.toBeInTheDocument();
    expect(screen.getByText(/Connect a channel playlist/)).toBeInTheDocument();

    await user.type(screen.getByLabelText("Playlist address"), "http://127.0.0.1:8099/lineup.m3u");
    await user.type(screen.getByLabelText("Guide address"), "http://127.0.0.1:8099/guide.xml");
    await user.type(screen.getByLabelText("Access token"), "tok3n");
    await user.click(screen.getByText("Advanced settings"));
    await user.click(screen.getByRole("button", { name: "Add a header" }));
    await user.type(screen.getByLabelText("Header 1 name"), "X-Token");
    await user.type(screen.getByLabelText("Header 1 value"), "s3cret");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(createInput()).toEqual({
      title: "Live TV",
      pluginID: "livetv",
      libraryType: "channels",
      familyScope: undefined,
      roots: [],
      setup: [
        { name: "playlist", value: "http://127.0.0.1:8099/lineup.m3u" },
        { name: "guide", value: "http://127.0.0.1:8099/guide.xml" },
        { name: "token", value: "tok3n" },
        { name: "headers", headers: [{ name: "X-Token", value: "s3cret" }] },
      ],
    });
    expect(setLiveSourceConfig).not.toHaveBeenCalled();
    expect(scanLibrary).not.toHaveBeenCalled();
    expect(await screen.findByText("Added Live TV. Reading its channels now.")).toHaveFocus();
  });

  it("sends nothing for a file address", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Live TV/);
    await user.type(screen.getByLabelText("Playlist address"), "file:///etc/passwd");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    expect(screen.getByLabelText("Playlist address")).toHaveFocus();
    expect(screen.getByLabelText("Playlist address")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByLabelText("Playlist address")).toHaveAccessibleDescription(
      "Enter an http or https address.",
    );
    expect(createTypedLibrary).not.toHaveBeenCalled();
  });

  it("never prefills a secret, and does not keep one after the server refuses", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValueOnce(
      new ApiError("library setup refused: playlist: invalid-url", 200, {
        errors: [{ message: "library setup refused: playlist: invalid-url" }],
      }),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Live TV/);
    const token = screen.getByLabelText("Access token");
    expect(token).toHaveValue("");
    expect(token).toHaveAttribute("type", "password");
    expect(token).toHaveAttribute("autocomplete", "off");

    await user.type(screen.getByLabelText("Playlist address"), "https://lineup.example/list");
    await user.type(token, "tok3n");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    const playlist = screen.getByLabelText("Playlist address");
    await waitFor(() => expect(playlist).toHaveAttribute("aria-invalid", "true"));
    expect(playlist).toHaveFocus();
    expect(playlist).toHaveValue("https://lineup.example/list");
    expect(screen.getByLabelText("Access token")).toHaveValue("");
    expect(screen.queryByDisplayValue("tok3n")).not.toBeInTheDocument();
  });

  it("offers no live source on a library card inside a store host (ADR-0244 D6)", async () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "ipad",
      clientClass: "ipad-manager-app-store",
    };
    try {
      vi.mocked(fetchLibraries).mockResolvedValue([
        {
          id: "lib-live",
          title: "Live TV",
          pluginID: "livetv",
          roots: [],
          previewClips: true,
          restricted: false,
        },
      ]);
      renderAddLibraries("sources");
      const card = await screen.findByRole("article", { name: "Live TV" });
      expect(within(card).queryByLabelText("Playlist address")).not.toBeInTheDocument();
      expect(within(card).queryByText("Folders")).not.toBeInTheDocument();
      expect(fetchLiveSourceConfig).not.toHaveBeenCalled();
    } finally {
      delete window.beamfallHost;
    }
  });

  it("replaces a saved source from the library card without showing it", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "lib-live",
        title: "Live TV",
        pluginID: "livetv",
        roots: [],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchLiveSourceConfig).mockResolvedValue({ libraryID: "lib-live", configured: true });
    renderAddLibraries("sources");
    const card = await screen.findByRole("article", { name: "Live TV" });
    expect(await within(card).findByText(/A source is saved/)).toBeInTheDocument();
    expect(within(card).queryByText("Folders")).not.toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Rescan library" })).not.toBeInTheDocument();
    expect(within(card).queryByText(/folder/i)).not.toBeInTheDocument();
    expect(within(card).getByText("Source and options")).toBeInTheDocument();
    expect(within(card).queryByText("Preview clips")).toBeNull();
    const playlist = within(card).getByLabelText("Playlist address");
    expect(playlist).toHaveValue("");

    await user.type(playlist, "https://lineup.example/new.m3u");
    await user.click(within(card).getByRole("button", { name: "Save source" }));

    await waitFor(() =>
      expect(setLiveSourceConfig).toHaveBeenCalledWith("lib-live", {
        playlistURL: "https://lineup.example/new.m3u",
        guideURL: "",
        headers: [],
        groups: [],
      }),
    );
    expect(
      await within(card).findByText("Source saved. Reading channels now."),
    ).toBeInTheDocument();
    expect(playlist).toHaveValue("");
  });
});

// CORE-1534: the Libraries page names a missing metadata-provider key and sets
// it in place; the stored value is never echoed back.
describe("Console Libraries provider keys (CORE-1534)", () => {
  function keyConfig(status: string, active = true): ConsoleConfigInfo {
    return {
      plugins: [
        {
          id: "catalog",
          active,
          scrapers: ["catalog-a", "catalog-b"].map((scraperID) => ({
            pluginID: "catalog",
            scraperID,
            displayName: "Example Catalog",
            kind: "metadata",
            endpoint: "https://api.example.org/3",
            authRef: "example-api-key",
            authStyle: "query",
            credentialRequired: true,
            credentialConfigured: status === "configured",
            credentialStatus: status,
          })),
        },
      ],
    } as unknown as ConsoleConfigInfo;
  }

  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    vi.mocked(fetchLibraries).mockResolvedValue([
      {
        id: "library-1",
        title: "Library",
        pluginID: "catalog",
        roots: ["/Volumes/library"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([]);
  });

  function renderPage() {
    return render(
      <MemoryRouter>
        <I18nProvider>
          <Libraries />
        </I18nProvider>
      </MemoryRouter>,
    );
  }

  it("asks for no key when no Library uses the plugin (CORE-2311)", async () => {
    const [library] = await fetchLibraries();
    vi.mocked(fetchLibraries).mockResolvedValue([{ ...library, pluginID: null }]);
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("missing"));
    renderPage();

    await screen.findByText("Library");
    await waitFor(() => expect(fetchConsoleConfig).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: "Metadata provider keys needed" })).toBeNull();
  });

  it("shows a missing key, sets it without echoing it back, then clears it", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("missing"));
    renderPage();

    const panel = await screen.findByRole("region", { name: "Metadata provider keys needed" });
    expect(within(panel).getByText("Example Catalog")).toBeInTheDocument();
    expect(within(panel).getByText("Missing")).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "Disable" })).toBeNull();

    // Set: the value goes to the server once and the field empties.
    vi.mocked(setScraperCredential).mockResolvedValue({
      authRef: "example-api-key",
      credentialConfigured: true,
      credentialStatus: "configured",
      scraperIDs: ["catalog-a", "catalog-b"],
    });
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("configured"));
    const field = within(panel).getByLabelText("Example Catalog API key");
    await user.type(field, "example-secret-value");
    await user.click(within(panel).getByRole("button", { name: "Save" }));

    expect(setScraperCredential).toHaveBeenCalledWith("example-api-key", "example-secret-value");
    const configuredPanel = await screen.findByRole("region", { name: "Metadata provider keys" });
    expect(await within(configuredPanel).findByText("Configured")).toBeInTheDocument();
    expect(within(configuredPanel).getByLabelText("Example Catalog API key")).toHaveValue("");
    expect(screen.queryByDisplayValue("example-secret-value")).toBeNull();
    expect(document.body.textContent).not.toContain("example-secret-value");

    // Clear: Disable stores an empty key and the row reports it missing again.
    vi.mocked(disableScraperCredential).mockResolvedValue({
      authRef: "example-api-key",
      credentialConfigured: false,
      credentialStatus: "missing",
      scraperIDs: ["catalog-a", "catalog-b"],
    });
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("missing"));
    await user.click(within(configuredPanel).getByRole("button", { name: "Disable" }));

    expect(disableScraperCredential).toHaveBeenCalledWith("example-api-key");
    const clearedPanel = await screen.findByRole("region", {
      name: "Metadata provider keys needed",
    });
    expect(await within(clearedPanel).findByText("Missing")).toBeInTheDocument();
    expect(within(clearedPanel).getByLabelText("Example Catalog API key")).toHaveValue("");
  });

  it("shows no provider-key panel when every required key is configured", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("configured"));
    renderPage();
    await screen.findByText("Library");
    await waitFor(() => expect(fetchConsoleConfig).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: /Metadata provider keys/ })).toBeNull();
  });

  it("ignores keys of inactive plugins", async () => {
    vi.mocked(fetchConsoleConfig).mockResolvedValue(keyConfig("missing", false));
    renderPage();
    await screen.findByText("Library");
    await waitFor(() => expect(fetchConsoleConfig).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: /Metadata provider keys/ })).toBeNull();
  });
});

// A feed type (CORE-4015's podcasts, now declared by its plugin): feeds go in
// with the library in one call; one the new library could not follow is
// retried against that library only.
describe("Console Libraries feed setup (CORE-4015, CORE-4028)", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    setManifestRefresher(vi.fn());
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([FILMS, PODCASTS]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchSonicAnalysisEnabled).mockResolvedValue([]);
    vi.mocked(fetchJobs).mockResolvedValue([]);
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    vi.mocked(createTypedLibrary).mockResolvedValue(
      createdLibrary("lib-pods", "Podcasts", ["/media/podcasts"]),
    );
    vi.mocked(followFeed).mockResolvedValue({} as Awaited<ReturnType<typeof followFeed>>);
    vi.mocked(searchFeeds).mockResolvedValue([
      { title: "Ocean Hour", feedURL: "https://ocean.example/feed.xml" },
    ]);
  });

  afterEach(() => setManifestRefresher());

  it("sends pasted and searched feeds with the new library and its download folder", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Podcasts/);
    expect(screen.queryByLabelText("Folder")).not.toBeInTheDocument();

    const box = screen.getByLabelText("Feeds");
    await user.type(box, "https://pod.example/rss{Enter}");
    expect(screen.getByText("https://pod.example/rss")).toBeInTheDocument();
    expect(createTypedLibrary).not.toHaveBeenCalled();

    await user.type(box, "ocean");
    await user.click(screen.getByRole("button", { name: "Search" }));
    await user.click(await screen.findByRole("button", { name: "Add Ocean Hour" }));
    await user.type(screen.getByLabelText("Save episodes in"), "/media/podcasts");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(createInput()).toMatchObject({
      pluginID: "podcasts",
      libraryType: "podcasts",
      roots: ["/media/podcasts"],
      setup: [
        { name: "feeds", values: ["https://pod.example/rss", "https://ocean.example/feed.xml"] },
      ],
    });
    expect(followFeed).not.toHaveBeenCalled();
    expect(await screen.findByText(/^Added Podcasts/)).toBeInTheDocument();
  });

  it("creates a feed library from feeds alone, leaving the folder to the server (CORE-4017)", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Podcasts/);
    await user.type(screen.getByLabelText("Feeds"), "https://pod.example/rss{Enter}");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(createInput().roots ?? []).toEqual([]);
    expect(createInput()).toMatchObject({
      pluginID: "podcasts",
      setup: [{ name: "feeds", values: ["https://pod.example/rss"] }],
    });
  });

  it("refuses a non-web address before sending anything", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Podcasts/);
    await user.type(screen.getByLabelText("Feeds"), "ftp://x.example/f");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    expect(screen.getByLabelText("Feeds")).toHaveFocus();
    expect(screen.getByLabelText("Feeds")).toHaveAccessibleDescription(
      expect.stringContaining("Enter an http or https address."),
    );
    expect(createTypedLibrary).not.toHaveBeenCalled();
  });

  it("names a feed the new library could not follow and retries only it, on that library", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockResolvedValue(
      createdLibrary(
        "lib-pods",
        "Podcasts",
        ["/media/podcasts"],
        [{ field: "feeds", index: 1, code: "rejected" }],
      ),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Podcasts/);
    const box = screen.getByLabelText("Feeds");
    await user.type(box, "https://good.example/rss{Enter}");
    await user.type(box, "https://bad.example/rss{Enter}");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    const status = await screen.findByRole("status", {}, { timeout: 3000 });
    expect(status).toHaveTextContent("Podcasts was created, but some values were not accepted.");
    const refused = screen.getByText("https://bad.example/rss").closest("li");
    expect(refused).toHaveTextContent("This was not accepted.");
    expect(screen.queryByText("https://good.example/rss")).not.toBeInTheDocument();
    // The made library is shown, not edited: no setup field is left to change.
    expect(screen.queryByLabelText("Feeds")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add source" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Retry failed values" }));
    await waitFor(() => expect(followFeed).toHaveBeenCalledTimes(1));
    expect(followFeed).toHaveBeenCalledWith("https://bad.example/rss", { libraryID: "lib-pods" });
    expect(createTypedLibrary).toHaveBeenCalledTimes(1);
    expect(await screen.findByText(/^Added Podcasts/)).toBeInTheDocument();
  });

  it("keeps a feed that still fails listed, and Finish leaves it for later", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockResolvedValue(
      createdLibrary("lib-pods", "Podcasts", [], [{ field: "feeds", index: 0, code: "rejected" }]),
    );
    vi.mocked(followFeed).mockRejectedValue(new Error("feed did not parse"));
    renderAddLibraries("sources");
    await chooseType(user, /^Podcasts/);
    await user.type(screen.getByLabelText("Feeds"), "https://bad.example/rss{Enter}");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await user.click(await screen.findByRole("button", { name: "Retry failed values" }));
    await waitFor(() => expect(followFeed).toHaveBeenCalledTimes(1));
    expect(await screen.findByRole("button", { name: "Retry failed values" })).toBeEnabled();
    expect(screen.getByText("https://bad.example/rss")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Finish" }));
    expect(await screen.findByText(/^Added Podcasts/)).toBeInTheDocument();
    expect(createTypedLibrary).toHaveBeenCalledTimes(1);
  });
});

// Focus on refusals, and which setup values a hidden field may send (CORE-4047).
describe("Console Libraries add setup details (CORE-4047)", () => {
  const SHOP = libraryType("shopfeed", "shop", "Shop", "remote", {
    kind: "provider",
    folders: { min: 0, max: 0 },
    fields: [
      setupField("mode", "select", "Mode", {
        default: "plain",
        options: [
          { value: "plain", label: "Plain" },
          { value: "keyed", label: "Keyed" },
        ],
      }),
      setupField("plainnote", "text", "Plain note", {
        visibleWhen: { field: "mode", equals: "plain" },
      }),
      setupField("keynote", "text", "Key note", {
        visibleWhen: { field: "mode", equals: "keyed" },
      }),
      setupField("headers", "header-list", "Request headers", { advanced: true }),
    ],
  });
  const TINY_FEEDS = libraryType("tinyfeeds", "tiny", "Tiny feeds", "remote", {
    kind: "feed",
    folders: { min: 0, max: 1 },
    fields: [setupField("feeds", "url-list", "Feeds", { maxItems: 1 })],
  });

  beforeEach(() => {
    vi.clearAllMocks();
    resetRescansForTest();
    setManifestRefresher(vi.fn());
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchLibraryTypes).mockResolvedValue([SHOP, TINY_FEEDS]);
    vi.mocked(fetchSkipDetectionEnabled).mockResolvedValue([]);
    vi.mocked(fetchJobs).mockResolvedValue([]);
    vi.mocked(scanLibrary).mockResolvedValue({ id: "scan-job", status: "queued" });
    vi.mocked(createTypedLibrary).mockResolvedValue(createdLibrary("lib-shop", "Shop"));
  });

  afterEach(() => setManifestRefresher());

  function refusal(message: string) {
    return new ApiError(message, 200, { errors: [{ message }] });
  }

  it("shows the fields a blank select with a default controls, and sends them", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    expect(screen.getByLabelText("Mode")).toHaveValue("plain");
    expect(screen.getByLabelText("Plain note")).toBeInTheDocument();
    expect(screen.queryByLabelText("Key note")).not.toBeInTheDocument();
    await user.type(screen.getByLabelText("Plain note"), "hello");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(createInput().setup).toEqual(
      expect.arrayContaining([{ name: "plainnote", value: "hello" }]),
    );
  });

  it("leaves a hidden field's value out of the request", async () => {
    const user = userEvent.setup();
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    await user.selectOptions(screen.getByLabelText("Mode"), "keyed");
    await user.type(screen.getByLabelText("Key note"), "secret-note");
    await user.selectOptions(screen.getByLabelText("Mode"), "plain");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(createTypedLibrary).toHaveBeenCalled());
    expect(JSON.stringify(createInput().setup)).not.toContain("secret-note");
  });

  it("shows a refusal on a hidden field on the failure line", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValueOnce(
      refusal("library setup refused: keynote: invalid"),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    await user.click(screen.getByRole("button", { name: "Add source" }));

    expect(await screen.findByText("Could not create the library.")).toBeInTheDocument();
  });

  it("creates only one library when Create is pressed twice at once", async () => {
    const user = userEvent.setup();
    let release: (value: ReturnType<typeof createdLibrary>) => void = () => {};
    vi.mocked(createTypedLibrary).mockReturnValue(
      new Promise((resolve) => {
        release = resolve;
      }),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    const create = screen.getByRole("button", { name: "Add source" });
    await user.click(create);
    await user.click(create);
    release(createdLibrary("lib-shop", "Shop"));

    await screen.findByText(/^Added Shop/);
    expect(createTypedLibrary).toHaveBeenCalledTimes(1);
  });

  it("moves focus to the refused header row", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValueOnce(
      refusal("library setup refused: headers[0]: invalid"),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    await user.click(screen.getByText("Advanced settings"));
    await user.click(screen.getByRole("button", { name: "Add a header" }));
    await user.type(screen.getByLabelText("Header 1 name"), "X-Token");
    await user.type(screen.getByLabelText("Header 1 value"), "v");
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(screen.getByLabelText("Header 1 name")).toHaveFocus());
  });

  it("moves focus to a refused header list as a whole", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValueOnce(
      refusal("library setup refused: headers: invalid"),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Shop/);
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() =>
      expect(screen.getByRole("group", { name: "Request headers" })).toHaveFocus(),
    );
  });

  it("moves focus to a full list when its box is disabled", async () => {
    const user = userEvent.setup();
    vi.mocked(createTypedLibrary).mockRejectedValueOnce(
      refusal("library setup refused: feeds: invalid"),
    );
    renderAddLibraries("sources");
    await chooseType(user, /^Tiny feeds/);
    await user.type(screen.getByLabelText("Feeds"), "https://a.example/rss{Enter}");
    expect(screen.getByLabelText("Feeds")).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Add source" }));

    await waitFor(() => expect(screen.getByRole("group", { name: "Feeds" })).toHaveFocus());
  });
});

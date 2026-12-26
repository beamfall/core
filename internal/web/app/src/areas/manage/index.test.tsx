import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactNode, useEffect } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import { ApiError } from "@/lib/api";
import {
  createManagedFolder,
  fetchCapabilityStates,
  fetchFolderTree,
  fetchLibraries,
  fetchPlugins,
  renameManagedPath,
} from "@/lib/graphql";
import type { CapabilityStateInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { MENU_PAGES } from "@/lib/settingsIndex";
import { MANAGE_NAV_GROUPS, ManageArea, MOVED_PAGES } from ".";
import { MOVED_TO_ITEM_EDITOR } from "./pages/item-editor/MovedToItemEditor";

const sessionState = vi.hoisted(() => ({
  current: {
    isManager: true,
    loading: false,
    needsEnroll: false,
    session: { deviceRole: "manager", profile: "adult", profileID: "p1" },
  },
}));
const setRegister = vi.hoisted(() => vi.fn());

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("@/lib/register", () => ({ useRegister: () => ({ setRegister }) }));
vi.mock("@/lib/session", () => ({ useSession: () => sessionState.current }));
vi.mock("@/lib/graphql", () => ({
  createManagedFolder: vi.fn(),
  deleteManagedPath: vi.fn(),
  fetchCapabilityStates: vi.fn(),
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
vi.mock("./pages/BulkOpsPage", () => ({ BulkOpsPage: () => null }));
vi.mock("./pages/CollectionsPage", () => ({ CollectionsPage: () => null }));
vi.mock("./pages/ConvertPage", () => ({ ConvertPage: () => <p>Conversion workflow</p> }));
vi.mock("./pages/item-editor/ItemEditorPage", async () => {
  const { useState } = await import("react");
  const { Link } = await import("react-router");
  return {
    ItemEditorPage: () => {
      const [draft, setDraft] = useState("");
      return (
        <>
          <input aria-label="Draft" value={draft} onChange={(e) => setDraft(e.target.value)} />
          <Link to="/manage/items/media-1/artwork">Artwork tab</Link>
        </>
      );
    },
  };
});
vi.mock("./pages/MediaManagerPage", () => ({ MediaManagerPage: () => null }));
vi.mock("./pages/RenamePage", () => ({ RenamePage: () => <p>Rename workflow</p> }));
vi.mock("./pages/SubscriptionsPage", () => ({ SubscriptionsPage: () => null }));
vi.mock("./pages/TagsPage", () => ({ TagsPage: () => null }));
vi.mock("./pages/TrashPage", () => ({ TrashPage: () => null }));
vi.mock("./pages/UnmatchedPage", () => ({ UnmatchedPage: () => null }));

const MANAGE_NAV = [
  ["Folders", "/manage/folders"],
  ["Media Manager", "/manage/media-manager"],
  ["Rename", "/manage/rename"],
  ["Trash", "/manage/trash"],
  ["Subscriptions", "/manage/subscriptions"],
  ["Unmatched records", "/manage/unmatched"],
  ["Collections", "/manage/collections"],
  ["Bulk edit & file operations", "/manage/bulk"],
  ["Tags", "/manage/tags"],
  ["Edit item", "/manage/items"],
] as const;

function workflowStates(conversion = true, rename = true): CapabilityStateInfo[] {
  return [
    { id: "conversion", kind: "workflow", enabled: conversion, flippable: true },
    { id: "rename", kind: "workflow", enabled: rename, flippable: true },
  ];
}

beforeEach(() => {
  vi.mocked(fetchCapabilityStates).mockResolvedValue(workflowStates());
});

function LocationProbe({ paths }: { paths: string[] }) {
  const { pathname } = useLocation();
  useEffect(() => {
    paths.push(pathname);
  }, [pathname, paths]);
  return null;
}

function manageRouter(path: string, paths: string[], children?: ReactNode) {
  return (
    <MemoryRouter initialEntries={[path]}>
      <I18nProvider>
        <LocationProbe paths={paths} />
        {children ?? (
          <Routes>
            <Route path="/manage/*" element={<ManageArea />} />
          </Routes>
        )}
      </I18nProvider>
    </MemoryRouter>
  );
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function manageNode() {
  return (
    <MemoryRouter initialEntries={["/folders"]}>
      <I18nProvider>
        <ManageArea />
      </I18nProvider>
    </MemoryRouter>
  );
}

describe("Manage identity boundary", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    sessionState.current = {
      isManager: true,
      loading: false,
      needsEnroll: false,
      session: { deviceRole: "manager", profile: "adult", profileID: "p1" },
    };
  });

  it("clears rows/loading/error across transition and ignores a late rejection", async () => {
    const departedMutation = deferred<never>();
    const currentLoad = deferred<never>();
    vi.mocked(fetchLibraries)
      .mockResolvedValueOnce([
        {
          id: "departed-library",
          title: "Departed library",
          pluginID: null,
          roots: ["/media"],
          previewClips: false,
          restricted: false,
        },
      ])
      .mockReturnValueOnce(currentLoad.promise);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(fetchFolderTree).mockResolvedValue({
      name: "roots",
      path: "",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [{ name: "media", path: "/media", kind: "folder", size: 0, modifiedAt: "" }],
    });
    vi.mocked(createManagedFolder).mockReturnValueOnce(departedMutation.promise);

    const user = userEvent.setup();
    const view = render(manageNode());
    expect(await screen.findByText("Departed library")).toBeVisible();

    await screen.findByRole("treeitem", { name: /media/ });
    await user.type(screen.getByRole("textbox", { name: "New folder name" }), "Late create");
    await user.click(screen.getByRole("button", { name: "Create folder" }));
    expect(createManagedFolder).toHaveBeenCalledOnce();

    sessionState.current = { ...sessionState.current, loading: true };
    view.rerender(manageNode());
    expect(screen.getByText("Loading...")).toBeVisible();
    expect(screen.queryByText("Departed library")).toBeNull();
    expect(screen.queryByText(/late create failed/i)).toBeNull();

    await act(async () => {
      departedMutation.reject(new Error("late create failed"));
      await departedMutation.promise.catch(() => {});
    });
    expect(screen.getByText("Loading...")).toBeVisible();
    expect(screen.queryByText(/late create failed/i)).toBeNull();

    sessionState.current = {
      ...sessionState.current,
      loading: false,
      session: { ...sessionState.current.session, profileID: "p2" },
    };
    view.rerender(manageNode());
    await waitFor(() => expect(fetchLibraries).toHaveBeenCalledTimes(2));
    expect(screen.queryByText("Departed library")).toBeNull();
    expect(screen.queryByText(/late create failed/i)).toBeNull();
    expect(document.querySelectorAll("[data-library-skeleton]")).toHaveLength(1);

    await act(async () => {
      currentLoad.reject(new Error("current load failed"));
      await currentLoad.promise.catch(() => {});
    });
    expect(await screen.findByText("Libraries are unavailable.")).toBeVisible();
    expect(document.querySelectorAll("[data-library-skeleton]")).toHaveLength(0);
    expect(screen.queryByText("Departed library")).toBeNull();
  });
});

// Each case walks every Manage route; a loaded gate host can take well past the
// default 5s per case, so these get a wider budget (CORE-1884).
describe("Manage navigation", { timeout: 20_000 }, () => {
  // Regression proof (2026-08-22): a relative menu target nested itself under
  // the current page, so its path was visited twice.
  beforeEach(() => {
    vi.clearAllMocks();
    sessionState.current = {
      isManager: true,
      loading: false,
      needsEnroll: false,
      session: { deviceRole: "manager", profile: "adult", profileID: "p1" },
    };
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    // Every destination is in the nav once Advanced is on (CORE-1117).
    setAdvancedSettings(true);
  });

  afterEach(() => {
    localStorage.clear();
    setAdvancedSettings(false);
  });

  it.each(MANAGE_NAV)("lands on %s from every Manage route", async (label, expectedPath) => {
    const longestRouteLength = Math.max(...MANAGE_NAV.map(([, path]) => path.length));

    for (const [, startingPath] of MANAGE_NAV) {
      const paths: string[] = [];
      const user = userEvent.setup();
      const view = render(manageRouter(startingPath, paths));

      await user.click(await screen.findByRole("link", { name: label }));
      await waitFor(() => expect(paths.at(-1)).toBe(expectedPath));

      expect(paths.filter((path) => path === expectedPath)).toHaveLength(1);
      expect(paths.every((path) => path.length <= longestRouteLength)).toBe(true);
      view.unmount();
    }
  });

  // CORE-0058: the rail announces where the manager is, on every route.
  it.each(MANAGE_NAV)("marks only %s as the current page at its route", async (label, path) => {
    render(manageRouter(path, []));
    const nav = await screen.findByRole("navigation", { name: "Content" });
    expect(await within(nav).findByRole("link", { name: label })).toHaveAttribute(
      "aria-current",
      "page",
    );
    const current = within(nav)
      .getAllByRole("link")
      .filter((link) => link.hasAttribute("aria-current"));
    expect(current).toHaveLength(1);
  });

  it("renders one h1 naming the current route (CORE-0089)", async () => {
    render(manageRouter("/manage/trash", []));

    const headings = await screen.findAllByRole("heading", { level: 1 });
    expect(headings).toHaveLength(1);
    expect(headings[0]).toHaveTextContent("Trash");
  });

  it.each([
    {
      slug: "convert",
      url: "/manage/%63onvert",
      label: "Convert",
      other: "Rename",
      states: workflowStates(false, true),
    },
    {
      slug: "rename",
      url: "/manage/Rename",
      label: "Rename",
      other: "Trash",
      states: workflowStates(true, false),
    },
  ])(
    "leaves disabled $label out of navigation and search and redirects its URL",
    async ({ slug, url, label, other, states }) => {
      const pending = deferred<typeof states>();
      vi.mocked(fetchCapabilityStates).mockReturnValueOnce(pending.promise);
      const paths: string[] = [];
      render(manageRouter(url, paths));

      expect(screen.getByText("Loading...")).toBeVisible();
      expect(screen.queryByText(/^(Conversion|Rename) workflow$/)).not.toBeInTheDocument();
      await act(async () => pending.resolve(states));
      await waitFor(() => expect(paths).toEqual([url, "/manage/folders"]));
      expect(screen.getByRole("link", { name: other })).toBeVisible();
      expect(screen.queryByRole("link", { name: label })).not.toBeInTheDocument();

      const search = screen.getByRole("searchbox");
      await userEvent.type(search, label);
      expect(
        document.querySelector(`.settings-search-results a[href="/manage/${slug}"]`),
      ).toBeNull();
      expect(screen.queryByText(/^(Conversion|Rename) workflow$/)).not.toBeInTheDocument();
    },
  );

  it("keeps workflow links and pages available without an Admin Session", async () => {
    vi.mocked(fetchCapabilityStates).mockRejectedValueOnce(
      new ApiError("admin session required", 403),
    );
    const paths: string[] = [];
    render(manageRouter("/manage/rename", paths));

    expect(await screen.findByText("Rename workflow")).toBeVisible();
    expect(screen.getByRole("link", { name: "Rename" })).toBeVisible();
    expect(fetchCapabilityStates).toHaveBeenCalledWith(expect.any(AbortSignal), {
      adminUnlock: false,
    });
    expect(paths).toEqual(["/manage/rename"]);
  });

  it("refreshes visible workflows when returning to Manage", async () => {
    render(manageRouter("/manage/folders", []));
    const search = screen.getByRole("searchbox");
    expect(await screen.findByRole("link", { name: "Rename" })).toBeVisible();
    await userEvent.type(search, "Rename");
    const searchLink = '.settings-search-results a[href="/manage/rename"]';
    expect(document.querySelector(searchLink)).toBeVisible();

    vi.mocked(fetchCapabilityStates).mockResolvedValueOnce(workflowStates(true, false));
    await act(async () => window.dispatchEvent(new Event("focus")));

    expect(screen.queryByRole("link", { name: "Rename" })).not.toBeInTheDocument();
    expect(document.querySelector(searchLink)).toBeNull();
    expect(screen.getByRole("link", { name: "Trash" })).toBeVisible();
  });

  it("shows workflows again when a later capability read fails (CORE-2633)", async () => {
    vi.mocked(fetchCapabilityStates).mockResolvedValueOnce(workflowStates(true, false));
    render(manageRouter("/manage/folders", []));
    expect(await screen.findByRole("link", { name: "Trash" })).toBeVisible();
    // Every workflow shows while the first read is pending; wait for it to hide Rename.
    await waitFor(() =>
      expect(screen.queryByRole("link", { name: "Rename" })).not.toBeInTheDocument(),
    );

    vi.mocked(fetchCapabilityStates).mockRejectedValueOnce(
      new ApiError("admin session required", 403),
    );
    await act(async () => window.dispatchEvent(new Event("focus")));

    expect(await screen.findByRole("link", { name: "Rename" })).toBeVisible();
  });

  it("opens Convert by its address without listing it in the menu (CORE-5036)", async () => {
    render(manageRouter("/manage/convert", []));

    expect(await screen.findByText("Conversion workflow")).toBeVisible();
    const nav = screen.getByRole("navigation", { name: "Content" });
    expect(within(nav).queryByRole("link", { name: "Convert" })).toBeNull();
    await userEvent.type(screen.getByRole("searchbox"), "Convert");
    expect(document.querySelector('.settings-search-results a[href="/manage/convert"]')).toBeNull();
  });

  it("heads the menu's three groups (CORE-5036)", async () => {
    render(manageRouter("/manage/folders", []));

    const nav = await screen.findByRole("navigation", { name: "Content" });
    for (const heading of ["Files", "Organize", "Fix"]) {
      expect(within(nav).getByText(heading, { exact: true })).toBeVisible();
    }
  });

  it("disables File tools Rename and sends no mutation when Rename is off", async () => {
    vi.mocked(fetchCapabilityStates).mockResolvedValueOnce(workflowStates(true, false));
    vi.mocked(fetchLibraries).mockResolvedValueOnce([
      {
        id: "lib",
        title: "Library",
        pluginID: null,
        roots: ["/media"],
        previewClips: true,
        restricted: false,
      },
    ]);
    vi.mocked(fetchPlugins).mockResolvedValueOnce([]);
    vi.mocked(fetchFolderTree).mockResolvedValueOnce({
      name: "media",
      path: "/media",
      kind: "folder",
      size: 0,
      modifiedAt: "",
      children: [
        { name: "Clip.mkv", path: "/media/Clip.mkv", kind: "file", size: 10, modifiedAt: "" },
      ],
    });
    const user = userEvent.setup();
    render(manageRouter("/manage/folders", []));

    const file = await screen.findByRole("treeitem", { name: /Clip\.mkv/ });
    await user.click(file);
    expect(file).toHaveAttribute("aria-selected", "true");
    await user.type(screen.getByRole("textbox", { name: "Rename to" }), "Renamed.mkv");
    const rename = screen.getByRole("button", { name: "Rename" });
    expect.soft(rename).toBeDisabled();
    await user.click(rename);

    expect(renameManagedPath).not.toHaveBeenCalled();
  });

  it("redirects an unknown Manage path to Folders in one bounded hop", async () => {
    const paths: string[] = [];
    render(manageRouter("/manage/not-a-route", paths));

    await waitFor(() => expect(paths.at(-1)).toBe("/manage/folders"));

    expect(paths).toEqual(["/manage/not-a-route", "/manage/folders"]);
    expect(paths.at(-1)).not.toMatch(/\/(folders)(?:\/\1)+$/);
    expect(Math.max(...paths.map((path) => path.length))).toBeLessThanOrEqual(
      "/manage/not-a-route".length,
    );
  });
});

describe("Manage navigation in the Normal view (CORE-1117)", () => {
  const ADVANCED_NAV = ["Rename", "Bulk edit & file operations"];

  beforeEach(() => {
    vi.clearAllMocks();
    sessionState.current = {
      isManager: true,
      loading: false,
      needsEnroll: false,
      session: { deviceRole: "manager", profile: "adult", profileID: "p1" },
    };
    vi.mocked(fetchLibraries).mockResolvedValue([]);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    localStorage.clear();
    setAdvancedSettings(false);
  });

  it("leaves expert destinations out until the switch is on", async () => {
    const user = userEvent.setup();
    render(manageRouter("/manage/folders", []));

    expect(screen.getByRole("link", { name: "Folders" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Trash" })).toBeVisible();
    for (const label of ADVANCED_NAV) {
      expect(screen.queryByRole("link", { name: label })).toBeNull();
    }

    await user.click(screen.getByRole("switch", { name: "Show advanced settings" }));
    for (const label of ADVANCED_NAV) {
      expect(screen.getByRole("link", { name: label })).toBeVisible();
    }
    expect(localStorage.getItem("beamfall.settings.advanced")).toBe("1");
  });

  it("keeps an Advanced page in the nav while it is the page being viewed", () => {
    render(manageRouter("/manage/bulk", []));

    expect(screen.getByRole("link", { name: "Bulk edit & file operations" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.queryByRole("link", { name: "Rename" })).toBeNull();
  });
});

describe("Manage pages that moved (CORE-2014, CORE-5036)", () => {
  it.each(MOVED_PAGES)("redirects /manage/$path to $to", async ({ path, to }) => {
    const paths: string[] = [];
    render(manageRouter(`/manage/${path}`, paths));

    await waitFor(() => expect(paths.at(-1)).toBe(to));
    expect(paths).toEqual([`/manage/${path}`, to]);
  });
});

describe("Edit item addresses (CORE-5036)", () => {
  it.each(MOVED_TO_ITEM_EDITOR)(
    "redirects /manage/$path to the $tab tab",
    async ({ path, tab }) => {
      const paths: string[] = [];
      render(manageRouter(`/manage/${path}?open=media-1`, paths));

      await waitFor(() => expect(paths.at(-1)).toBe(`/manage/items/media-1/${tab}`));
      expect(paths).toEqual([`/manage/${path}`, `/manage/items/media-1/${tab}`]);
    },
  );

  it("keeps the page, and so its unsaved edits, when the tab in the address changes", async () => {
    const user = userEvent.setup();
    const paths: string[] = [];
    render(manageRouter("/manage/items/media-1", paths));

    await user.type(await screen.findByLabelText("Draft"), "unsaved");
    await user.click(screen.getByRole("link", { name: "Artwork tab" }));
    expect(paths.at(-1)).toBe("/manage/items/media-1/artwork");
    expect(screen.getByLabelText("Draft")).toHaveValue("unsaved");
  });
});

describe("Manage settings search pages", () => {
  it("lists every named Manage menu page, and no other, in MENU_PAGES", () => {
    const nav = MANAGE_NAV_GROUPS.flatMap((group) => group.items).flatMap((item) =>
      !item.label
        ? []
        : [{ path: item.to.replace("/manage/", ""), label: item.label, lead: item.lead }],
    );
    const indexed = MENU_PAGES.filter((p) => p.area === "manage").map(({ path, label, lead }) => ({
      path,
      label,
      lead,
    }));
    expect(indexed).toEqual(nav);
  });
});

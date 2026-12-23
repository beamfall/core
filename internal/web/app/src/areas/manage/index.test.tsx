import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactNode, useEffect } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import { ApiError } from "@/lib/api";
import {
  createLibrary,
  fetchCapabilityStates,
  fetchFolderTree,
  fetchLibraries,
  fetchPlugins,
  renameManagedPath,
} from "@/lib/graphql";
import type { CapabilityStateInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { MENU_PAGES } from "@/lib/settingsIndex";
import { MANAGE_NAV_GROUPS, ManageArea, MOVED_TO_CONSOLE } from ".";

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
  createLibrary: vi.fn(),
  createManagedFolder: vi.fn(),
  deleteManagedPath: vi.fn(),
  fetchCapabilityStates: vi.fn(),
  fetchFolderTree: vi.fn(),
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
  setLibraryRoots: vi.fn(),
}));
vi.mock("./pages/ArtworkPage", () => ({ ArtworkPage: () => null }));
vi.mock("./pages/BulkOpsPage", () => ({ BulkOpsPage: () => null }));
vi.mock("./pages/CollectionsPage", () => ({ CollectionsPage: () => null }));
vi.mock("./pages/ConvertPage", () => ({ ConvertPage: () => <p>Conversion workflow</p> }));
vi.mock("./pages/CurationPage", () => ({ CurationPage: () => null }));
vi.mock("./pages/EntityPage", () => ({ EntityPage: () => null }));
vi.mock("./pages/FieldLocksPage", () => ({ FieldLocksPage: () => null }));
vi.mock("./pages/MarkersPage", () => ({ MarkersPage: () => null }));
vi.mock("./pages/MediaManagerPage", () => ({ MediaManagerPage: () => null }));
vi.mock("./pages/NavOverridePage", () => ({ NavOverridePage: () => null }));
vi.mock("./pages/ProfilePage", () => ({ ProfilePage: () => null }));
vi.mock("./pages/RenamePage", () => ({ RenamePage: () => <p>Rename workflow</p> }));
vi.mock("./pages/RestrictionsPage", () => ({ RestrictionsPage: () => null }));
vi.mock("./pages/SubscriptionsPage", () => ({ SubscriptionsPage: () => null }));
vi.mock("./pages/TagsPage", () => ({ TagsPage: () => null }));
vi.mock("./pages/TrashPage", () => ({ TrashPage: () => null }));
vi.mock("./pages/UnmatchedPage", () => ({ UnmatchedPage: () => null }));

const MANAGE_NAV = [
  ["Libraries", "/manage/libraries"],
  ["Sources", "/manage/sources"],
  ["Media Manager", "/manage/media-manager"],
  ["Convert", "/manage/convert"],
  ["Rename", "/manage/rename"],
  ["Trash", "/manage/trash"],
  ["Subscriptions", "/manage/subscriptions"],
  ["Unmatched records", "/manage/unmatched"],
  ["Collections", "/manage/collections"],
  ["Bulk edit & file operations", "/manage/bulk"],
  ["Tags", "/manage/tags"],
  ["Versions & links", "/manage/curation"],
  ["Entity lookup", "/manage/entities"],
  ["Artwork candidates", "/manage/artwork"],
  ["Markers", "/manage/markers"],
  ["Field locks", "/manage/field-locks"],
  ["Navigation", "/manage/navigation"],
  ["Restrictions", "/manage/restrictions"],
  ["Switch profile", "/manage/profile"],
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
    <MemoryRouter initialEntries={["/libraries"]}>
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
          roots: [],
          previewClips: false,
          restricted: false,
        },
      ])
      .mockReturnValueOnce(currentLoad.promise);
    vi.mocked(fetchPlugins).mockResolvedValue([]);
    vi.mocked(createLibrary).mockReturnValueOnce(departedMutation.promise);

    const user = userEvent.setup();
    const view = render(manageNode());
    expect(await screen.findByText("Departed library")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Create Library" }));
    await user.type(screen.getByLabelText("Title"), "Late create");
    await user.click(screen.getByRole("button", { name: "Create Library" }));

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
  // Regression proof (2026-08-22): with the Libraries target restored to
  // `to="libraries"`, the focused test failed at line 218 with:
  // "expected ['/manage/libraries', …(1)] to have a length of 1 but got 2".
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
    const nav = await screen.findByRole("navigation", { name: "Manage" });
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
      other: "Convert",
      states: workflowStates(true, false),
    },
  ])(
    "hides disabled $label in Advanced navigation and search and redirects its URL",
    async ({ slug, url, label, other, states }) => {
      const pending = deferred<typeof states>();
      vi.mocked(fetchCapabilityStates).mockReturnValueOnce(pending.promise);
      const paths: string[] = [];
      render(manageRouter(url, paths));

      expect(screen.getByText("Loading...")).toBeVisible();
      expect(screen.queryByText(/^(Conversion|Rename) workflow$/)).not.toBeInTheDocument();
      await act(async () => pending.resolve(states));
      await waitFor(() => expect(paths).toEqual([url, "/manage/libraries"]));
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
    expect(screen.getByRole("link", { name: "Convert" })).toBeVisible();
    expect(fetchCapabilityStates).toHaveBeenCalledWith(expect.any(AbortSignal), {
      adminUnlock: false,
    });
    expect(paths).toEqual(["/manage/rename"]);
  });

  it("refreshes visible workflows when returning to Manage", async () => {
    render(manageRouter("/manage/libraries", []));
    const search = screen.getByRole("searchbox");
    expect(await screen.findByRole("link", { name: "Convert" })).toBeVisible();
    await userEvent.type(search, "Convert");
    const searchLink = '.settings-search-results a[href="/manage/convert"]';
    expect(document.querySelector(searchLink)).toBeVisible();

    vi.mocked(fetchCapabilityStates).mockResolvedValueOnce(workflowStates(false, true));
    await act(async () => window.dispatchEvent(new Event("focus")));

    expect(screen.queryByRole("link", { name: "Convert" })).not.toBeInTheDocument();
    expect(document.querySelector(searchLink)).toBeNull();
    expect(screen.getByRole("link", { name: "Rename" })).toBeVisible();
  });

  it("shows workflows again when a later capability read fails (CORE-2633)", async () => {
    vi.mocked(fetchCapabilityStates).mockResolvedValueOnce(workflowStates(true, false));
    render(manageRouter("/manage/libraries", []));
    expect(await screen.findByRole("link", { name: "Convert" })).toBeVisible();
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
    render(manageRouter("/manage/libraries", []));

    await user.click(await screen.findByRole("button", { name: /^Library\b/ }));
    await user.click(await screen.findByText("Manage files on disk"));
    const file = await screen.findByRole("treeitem", { name: /Clip\.mkv/ });
    await user.click(file);
    expect(file).toHaveAttribute("aria-selected", "true");
    await user.type(screen.getByRole("textbox", { name: "Rename to" }), "Renamed.mkv");
    const rename = screen.getByRole("button", { name: "Rename" });
    expect.soft(rename).toBeDisabled();
    await user.click(rename);

    expect(renameManagedPath).not.toHaveBeenCalled();
  });

  it.each([
    [false, "Set a Restrictions PIN to control who can show restricted content."],
    [true, "Enter this profile's PIN to show restricted content for this session."],
    [undefined, "Enter this profile's PIN to show restricted content for this session."],
  ])("shows the Restrictions subtitle for revealPinSet=%s (CORE-2585)", (revealPinSet, lead) => {
    Object.assign(sessionState.current.session, { revealPinSet });
    render(manageRouter("/manage/restrictions", []));

    expect(screen.getByText(lead)).toBeVisible();
  });

  it("does not ask for the PIN again in the Restrictions subtitle while unlocked", () => {
    Object.assign(sessionState.current.session, { revealPinSet: true, revealed: true });
    render(manageRouter("/manage/restrictions", []));

    expect(
      screen.getByText("Restricted content is showing for this session. Lock it when you're done."),
    ).toBeVisible();
    expect(screen.queryByText(/Enter this profile's PIN/)).toBeNull();
  });

  it("redirects an unknown Manage path to Libraries in one bounded hop", async () => {
    const paths: string[] = [];
    render(manageRouter("/manage/not-a-route", paths));

    await waitFor(() => expect(paths.at(-1)).toBe("/manage/libraries"));

    expect(paths).toEqual(["/manage/not-a-route", "/manage/libraries"]);
    expect(paths.at(-1)).not.toMatch(/\/(libraries)(?:\/\1)+$/);
    expect(Math.max(...paths.map((path) => path.length))).toBeLessThanOrEqual(
      "/manage/not-a-route".length,
    );
  });
});

describe("Manage navigation in the Normal view (CORE-1117)", () => {
  const ADVANCED_NAV = [
    "Convert",
    "Rename",
    "Bulk edit & file operations",
    "Versions & links",
    "Markers",
    "Field locks",
    "Navigation",
  ];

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
    render(manageRouter("/manage/libraries", []));

    expect(screen.getByRole("link", { name: "Libraries" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Restrictions" })).toBeVisible();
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
    render(manageRouter("/manage/field-locks", []));

    expect(screen.getByRole("link", { name: "Field locks" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.queryByRole("link", { name: "Markers" })).toBeNull();
  });
});

describe("Manage pages that moved to the Console (CORE-2014)", () => {
  it.each(MOVED_TO_CONSOLE)("redirects /manage/$path to $to", async ({ path, to }) => {
    const paths: string[] = [];
    render(manageRouter(`/manage/${path}`, paths));

    await waitFor(() => expect(paths.at(-1)).toBe(to));
    expect(paths).toEqual([`/manage/${path}`, to]);
  });
});

describe("Manage settings search pages", () => {
  it("lists every named Manage menu page, and no other, in MENU_PAGES", () => {
    const nav = MANAGE_NAV_GROUPS.flat().flatMap((item) =>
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

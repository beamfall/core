import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import { type Binding, type Member, mergedLibraries } from "@/lib/circleDirectory";
import { I18nProvider } from "@/lib/i18n";
import { LibrarySidebar } from "./LibrarySidebar";
import { SharedSidebar } from "./SharedSidebar";
import { parseSidebarPrefs, type SidebarLibraryPrefs, serializeSidebarPrefs } from "./sidebarPrefs";

const state = vi.hoisted(() => ({
  members: ["Development", "Production"].map(
    (source): Member => ({
      source,
      id: "library",
      pluginID: "demo",
      title: "Samples",
    }),
  ),
  bindings: [] as Binding[],
  save: vi.fn(),
  bindingState: "ready",
  saving: false,
  offline: [],
}));
vi.mock("@/lib/session", () => ({ useSession: () => ({}) }));
vi.mock("@/lib/circleDirectory", async (original) => ({
  ...(await original<typeof import("@/lib/circleDirectory")>()),
  enabled: true,
  useDirectory: () => state,
}));
afterEach(() => {
  cleanup();
  state.bindings = [];
  state.save.mockClear();
});
async function open() {
  const [group] = mergedLibraries(state.members, state.bindings);
  const pathname = "/merged/" + group.id;
  render(
    <MemoryRouter initialEntries={[pathname]}>
      <I18nProvider initialLocale="en">
        <SharedSidebar pathname={pathname} onNavigate={() => {}} />
      </I18nProvider>
    </MemoryRouter>,
  );
  expect(screen.getByRole("link", { name: group.name })).toHaveAttribute("href", pathname);
  fireEvent.click(screen.getByRole("button", { name: "Merge libraries" }));
  return within(await screen.findByRole("dialog"));
}
it("customizes an automatic view only after Save and can restore the original pairing", async () => {
  const dialog = await open();
  const input = dialog.getByRole("textbox");
  expect(input).toHaveValue("Samples");
  expect(dialog.getAllByRole("checkbox", { checked: true })).toHaveLength(2);
  expect(state.save).not.toHaveBeenCalled();
  const save = dialog.getByRole("button", { name: "Save library" });
  expect(save).toBeDisabled();
  fireEvent.change(input, { target: { value: "My picks" } });
  fireEvent.click(save);
  await waitFor(() =>
    expect(state.save).toHaveBeenCalledWith(
      undefined,
      expect.objectContaining({ name: "My picks", plugin: "demo" }),
    ),
  );
  const custom = state.save.mock.calls[0][1];
  expect(custom.id).not.toContain("auto.");
  state.bindings = [custom];
  cleanup();
  const edited = await open();
  fireEvent.click(edited.getByRole("button", { name: "Restore automatic grouping (Samples)" }));
  await waitFor(() => expect(state.save).toHaveBeenLastCalledWith(custom, undefined));
});
it("edits the automatic and server lists independently and preserves local choices", async () => {
  const save = vi.fn(async (_p: SidebarLibraryPrefs) => {});
  const more = state.members.map((m) => ({ ...m, id: "other", title: "Second" }));
  state.members.push(...more);
  const prefs = { order: ["main"], hidden: [], personal: { order: ["history"], hidden: [] } };
  const view = (value: SidebarLibraryPrefs) => (
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <LibrarySidebar
          id="side"
          navigation={[]}
          libraries={[]}
          activeNodeId=""
          collapsed={false}
          drawer={false}
          onNavigate={() => {}}
          prefs={value}
          prefsReady
          onSavePrefs={save}
        />
      </MemoryRouter>
    </I18nProvider>
  );
  try {
    const { rerender } = render(view(prefs));
    const settings = screen.getByRole("button", { name: "Sidebar settings" });
    expect(settings).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("link", { name: "Samples · Production" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Reorder sections" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Merge libraries" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Sidebar layout" })).toBeNull();
    expect(screen.queryByRole("link", { name: "Server settings" })).toBeNull();
    fireEvent.click(settings);
    expect(screen.getByRole("group", { name: "Sidebar layout" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Merge libraries" })).toBeVisible();
    expect(screen.getByRole("link", { name: "Server settings" })).toBeVisible();
    const edit = (name: string) =>
      fireEvent.click(screen.getByRole("button", { name: "Edit libraries · " + name }));
    edit("Merged libraries");
    fireEvent.click(screen.getByRole("button", { name: "Move Second up" }));
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    const next = parseSidebarPrefs(serializeSidebarPrefs(save.mock.calls[0][0]));
    expect(next).toMatchObject(prefs);
    expect(next.sectionOrders?.["circle:merged"]).toEqual(
      mergedLibraries(state.members, [])
        .map((g) => g.id)
        .reverse(),
    );
    rerender(view(next));
    edit("Production");
    const name = () => screen.getByRole("textbox", { name: "Sidebar name for Samples" });
    fireEvent.change(name(), { target: { value: "Discarded" } });
    fireEvent.click(screen.getByRole("button", { name: "Move Second up" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(save).toHaveBeenCalledTimes(1);
    edit("Production");
    expect(name()).toHaveValue("");
    fireEvent.change(name(), { target: { value: "  My Samples  " } });
    fireEvent.click(screen.getByRole("button", { name: "Hide Second" }));
    fireEvent.click(screen.getByRole("button", { name: "Move Second up" }));
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
    expect(save.mock.calls[1][0].sectionOrders).toEqual({
      ...next.sectionOrders,
      "circle:peer:production": ["other", "library"],
    });
    const stored = parseSidebarPrefs(serializeSidebarPrefs(save.mock.calls[1][0]));
    expect(stored.sectionNames).toEqual({ "circle:peer:production": { library: "My Samples" } });
    rerender(view(stored));
    expect(screen.getByRole("link", { name: "My Samples · Production" })).toHaveAttribute(
      "href",
      "/shared/Production/library",
    );
    expect(screen.getByRole("link", { name: "Samples" })).toBeVisible();
    expect(screen.queryByRole("link", { name: "Second · Production" })).toBeNull();
    edit("Production");
    expect(name()).toHaveValue("My Samples");
    fireEvent.change(name(), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Show Second" }));
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(save).toHaveBeenCalledTimes(3));
    expect(save.mock.calls[2][0].sectionNames).toBeUndefined();
  } finally {
    state.members.splice(2);
  }
});
it("puts the merged section between servers, retains collapsed and list choices, and cancels a later change", async () => {
  const save = vi.fn(async (_p: SidebarLibraryPrefs) => {});
  const view = (prefs: SidebarLibraryPrefs) => (
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <LibrarySidebar
          id="side"
          navigation={[
            { id: "n", title: "Example", view: "layout", layoutID: "test", libraryID: "library" },
          ]}
          libraries={[{ id: "library", title: "Example", pluginID: "demo", previewClips: false }]}
          activeNodeId=""
          collapsed={false}
          drawer={false}
          onNavigate={() => {}}
          prefs={prefs}
          prefsReady
          onSavePrefs={save}
        />
      </MemoryRouter>
    </I18nProvider>
  );
  const start = {
    order: ["library"],
    hidden: [],
    sectionOrders: { "circle:peer:production": ["library"] },
  };
  const button = (name: string) => screen.getByRole("button", { name });
  const { unmount } = render(view(start));
  fireEvent.click(screen.getByRole("button", { name: "Sidebar settings" }));
  fireEvent.click(button("Production"));
  fireEvent.click(button("Reorder sections"));
  fireEvent.click(button("Move Development up"));
  fireEvent.click(button("Move Development up"));
  fireEvent.click(button("Done"));
  await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
  const stored = parseSidebarPrefs(serializeSidebarPrefs(save.mock.calls[0][0]));
  expect(stored.sectionOrders).toEqual({
    ...start.sectionOrders,
    "circle:sections": ["local", "merged", "peer:production"],
  });
  unmount();
  render(view(stored));
  fireEvent.click(screen.getByRole("button", { name: "Sidebar settings" }));
  const headings = () =>
    screen
      .getAllByRole("heading")
      .map((h) => h.textContent)
      .slice(0, 3);
  expect(headings()).toEqual(["Development", "Merged libraries", "Production"]);
  expect(button("Production")).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(button("Reorder sections"));
  fireEvent.click(button("Move Merged libraries down"));
  fireEvent.click(button("Cancel"));
  expect(headings()).toEqual(["Development", "Merged libraries", "Production"]);
  expect(save).toHaveBeenCalledTimes(1);
  fireEvent.click(button("Production"));
});
it("hides both server sections without changing merged membership, then restores just one", async () => {
  const save = vi.fn(async (_p: SidebarLibraryPrefs) => {});
  const view = (prefs: SidebarLibraryPrefs) => (
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <LibrarySidebar
          id="side"
          navigation={[
            { id: "n", title: "Example", view: "layout", layoutID: "test", libraryID: "library" },
          ]}
          libraries={[{ id: "library", title: "Example", pluginID: "demo", previewClips: false }]}
          activeNodeId=""
          collapsed={false}
          drawer={false}
          onNavigate={() => {}}
          prefs={prefs}
          prefsReady
          onSavePrefs={save}
        />
      </MemoryRouter>
    </I18nProvider>
  );
  const button = (name: string) => screen.getByRole("button", { name });
  const click = (name: string) => fireEvent.click(button(name));
  const start = {
    order: [],
    hidden: [],
    sectionOrders: { "circle:sections": ["local", "peer:production", "merged"] },
  };
  const { rerender } = render(view(start));
  fireEvent.click(screen.getByRole("button", { name: "Sidebar settings" }));
  click("Reorder sections");
  click("Hide Development");
  click("Hide Production");
  expect(screen.queryByRole("button", { name: "Hide Merged libraries" })).toBeNull();
  click("Cancel");
  expect(save).not.toHaveBeenCalled();
  expect(button("Production")).toBeVisible();
  click("Reorder sections");
  click("Hide Development");
  click("Hide Production");
  click("Done");
  await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
  const stored = parseSidebarPrefs(serializeSidebarPrefs(save.mock.calls[0][0]));
  expect(stored).toEqual({ ...start, hiddenServers: ["local", "peer:production"] });
  rerender(view(stored));
  expect(screen.queryByText("Production")).toBeNull();
  expect(screen.queryByText("Development")).toBeNull();
  expect(screen.queryByText("Server settings")).toBeNull();
  expect(screen.getByRole("link", { name: "Samples" })).toBeVisible();
  click("Reorder sections");
  click("Show Production");
  click("Done");
  await waitFor(() => expect(save).toHaveBeenCalledTimes(2));
  expect(save.mock.calls[1][0]).toEqual({ ...start, hiddenServers: ["local"] });
  rerender(view(save.mock.calls[1][0]));
  expect(button("Production")).toBeVisible();
  expect(screen.queryByText("Development")).toBeNull();
  expect(state.save).not.toHaveBeenCalled();
});
it("can hide and restore the only link independently in merged, peer, and local lists", async () => {
  const save = vi.fn(async (_p: SidebarLibraryPrefs) => {});
  const view = (prefs: SidebarLibraryPrefs) => (
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <LibrarySidebar
          id="side"
          navigation={[
            { id: "n", title: "Example", view: "layout", layoutID: "test", libraryID: "library" },
          ]}
          libraries={[{ id: "library", title: "Example", pluginID: "demo", previewClips: false }]}
          activeNodeId=""
          collapsed={false}
          drawer={false}
          onNavigate={() => {}}
          prefs={prefs}
          prefsReady
          onSavePrefs={save}
        />
      </MemoryRouter>
    </I18nProvider>
  );
  const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  let prefs: SidebarLibraryPrefs = { order: ["library"], hidden: [] };
  const { rerender } = render(view(prefs));
  fireEvent.click(screen.getByRole("button", { name: "Sidebar settings" }));
  const choices = [
    ["Edit libraries · Merged libraries", "Samples", "Samples"],
    ["Edit libraries · Production", "Samples", "Samples · Production"],
    ["Edit libraries", "Example", "Example"],
  ];
  for (const action of ["Hide", "Show"]) {
    for (const [edit, title, link] of choices) {
      click(edit);
      click(action + " " + title);
      click("Done");
      await waitFor(() => expect(screen.getByRole("button", { name: edit })).toBeEnabled());
      prefs = parseSidebarPrefs(serializeSidebarPrefs(save.mock.lastCall![0]));
      rerender(view(prefs));
      const entry = screen.queryByRole("link", { name: link });
      if (action === "Hide") expect(entry).toBeNull();
      else expect(entry).toBeVisible();
      if (edit === "Edit libraries · Merged libraries" && action === "Hide")
        expect(screen.getByRole("link", { name: "Samples · Production" })).toBeVisible();
    }
  }
  expect(prefs.hiddenLibraries).toBeUndefined();
  expect(prefs.hidden).toEqual([]);
  expect(state.save).not.toHaveBeenCalled();
});

it("keeps the linked library selected across its pivots", () => {
  const pathname = "/shared/Production/library/categories";
  render(
    <MemoryRouter initialEntries={[pathname]}>
      <I18nProvider initialLocale="en">
        <SharedSidebar pathname={pathname} onNavigate={() => {}} />
      </I18nProvider>
    </MemoryRouter>,
  );
  expect(screen.getByRole("link", { name: "Samples · Production" })).toHaveAttribute(
    "aria-current",
    "page",
  );
});

it.each([
  { mode: "watch", visible: "Films", hidden: "Music" },
  { mode: "listen", visible: "Music", hidden: "Films" },
] as const)(
  "keeps matching merged and Production libraries in $mode",
  ({ mode, visible, hidden }) => {
    const prior = state.members;
    state.members = ["Development", "Production"].flatMap((source) => [
      { source, id: "films", pluginID: "video", title: "Films", icon: "film" },
      { source, id: "music", pluginID: "audio", title: "Music", icon: "note" },
    ]);
    try {
      render(
        <MemoryRouter>
          <I18nProvider initialLocale="en">
            <SharedSidebar
              pathname="/"
              onNavigate={() => {}}
              lens={{ id: mode, kind: mode, fallbackLabel: mode, libraryIDs: [], mediaClasses: [] }}
            />
          </I18nProvider>
        </MemoryRouter>,
      );
      expect(screen.getByRole("heading", { name: /merged libraries/i })).toBeVisible();
      expect(screen.getByRole("link", { name: visible })).toBeVisible();
      expect(screen.getByRole("link", { name: visible + " · Production" })).toHaveAttribute(
        "href",
        expect.stringContaining("?mode=" + mode),
      );
      expect(screen.queryByRole("link", { name: hidden })).not.toBeInTheDocument();
      expect(
        screen.queryByRole("link", { name: hidden + " · Production" }),
      ).not.toBeInTheDocument();
    } finally {
      state.members = prior;
    }
  },
);

it("keeps shared submenus and a mixed-source Freeform layout independently", async () => {
  const save = vi.fn(async (_prefs: SidebarLibraryPrefs) => {});
  const view = (prefs: SidebarLibraryPrefs) => (
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <LibrarySidebar
          id="side"
          navigation={[
            {
              id: "nav",
              title: "Local library",
              view: "layout",
              layoutID: "test",
              libraryID: "library",
            },
          ]}
          libraries={[
            { id: "library", title: "Local library", pluginID: "demo", previewClips: false },
          ]}
          activeNodeId=""
          collapsed={false}
          drawer={false}
          onNavigate={() => {}}
          prefs={prefs}
          prefsReady
          onSavePrefs={save}
        />
      </MemoryRouter>
    </I18nProvider>
  );
  const { rerender } = render(view({ order: [], hidden: [] }));
  fireEvent.click(screen.getByRole("button", { name: "Sidebar settings" }));
  const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  const saved = async (count: number) => {
    await waitFor(() => expect(save).toHaveBeenCalledTimes(count));
    const prefs = parseSidebarPrefs(serializeSidebarPrefs(save.mock.calls[count - 1][0]));
    rerender(view(prefs));
    return prefs;
  };
  const addGroup = (name: string) => {
    click("New group");
    const input = screen.getByRole("textbox", { name: "Group name" });
    fireEvent.change(input, { target: { value: name } });
    fireEvent.keyDown(input, { key: "Enter" });
  };
  const assign = (label: string, groupID: string) =>
    fireEvent.change(screen.getByRole("combobox", { name: "Group for " + label }), {
      target: { value: groupID },
    });
  click("Edit libraries · Production");
  addGroup("Peer picks");
  assign("Samples", "grp-1");
  click("Done");
  const grouped = await saved(1);
  expect(grouped.sectionLayouts?.["circle:peer:production"]?.groups[0].libraries).toEqual([
    "library",
  ]);
  const layouts = within(screen.getByRole("group", { name: "Sidebar layout" }));
  const byServer = () => layouts.getByRole("button", { name: "By server" });
  const freeformChoice = () => layouts.getByRole("button", { name: "Freeform" });
  expect(byServer()).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(byServer());
  expect(save).toHaveBeenCalledTimes(1);
  fireEvent.click(freeformChoice());
  await saved(2);
  expect(freeformChoice()).toHaveAttribute("aria-pressed", "true");
  expect(screen.queryByRole("heading", { name: "Merged libraries" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Production" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Development" })).toBeNull();
  click("Edit sidebar");
  addGroup("Discarded");
  click("Cancel");
  expect(save).toHaveBeenCalledTimes(2);
  click("Edit sidebar");
  addGroup("My shelf");
  assign("Local library · Development", "grp-1");
  assign("Samples · Production", "grp-1");
  assign("Samples · Merged libraries", "grp-1");
  click("Done");
  const freeform = await saved(3);
  const submenu = screen.getByText("My shelf").closest("details");
  expect(submenu).not.toBeNull();
  const links = within(submenu!).getAllByRole("link");
  expect(links).toHaveLength(3);
  expect(links.some((link) => link.getAttribute("href") === "/shared/Production/library")).toBe(
    true,
  );
  expect(links.some((link) => link.getAttribute("href")?.startsWith("/merged/"))).toBe(true);
  expect(freeform.sectionLayouts?.["circle:peer:production"]).toEqual(
    grouped.sectionLayouts?.["circle:peer:production"],
  );
  fireEvent.click(byServer());
  await saved(4);
  expect(screen.getByText("Peer picks")).toBeVisible();
  expect(screen.queryByText("My shelf")).toBeNull();
  fireEvent.click(freeformChoice());
  await saved(5);
  expect(screen.getByText("My shelf")).toBeVisible();
});

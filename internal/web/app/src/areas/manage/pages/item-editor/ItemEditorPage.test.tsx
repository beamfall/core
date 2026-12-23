import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useEffect, useState } from "react";
import { Link, MemoryRouter, Route, Routes, useLocation } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { SettingsMenuIntro } from "@/components/chrome/SettingsMenuIntro";
import { setAdvancedSettings } from "@/lib/advancedSettings";
import { fetchEntity, fetchLibraries, fetchMedia, searchResult } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { ItemEditorPage } from "./ItemEditorPage";
import { MOVED_TO_ITEM_EDITOR, MovedToItemEditor } from "./MovedToItemEditor";
import type { ItemPanelProps } from "./types";

vi.mock("@/lib/session", () => ({ useSession: () => ({ isManager: true }) }));
vi.mock("@/lib/graphql", () => ({
  fetchEntity: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchMedia: vi.fn(),
  searchResult: vi.fn(),
}));

// Each panel has its own test. Here a stand-in records its mounts and has one
// field, one save and one link to another item.
const mounts = vi.hoisted(() => [] as string[]);

function FakePanel({
  name,
  mediaID,
  refresh = 0,
  onDirtyChange,
  onWritten,
}: ItemPanelProps & { name: string }) {
  const [draft, setDraft] = useState("");
  useEffect(() => {
    mounts.push(`${name}:${mediaID}`);
  }, [name, mediaID]);
  return (
    <div data-testid={name} data-refresh={refresh}>
      <input
        aria-label={`${name} draft`}
        value={draft}
        onChange={(event) => {
          setDraft(event.target.value);
          onDirtyChange?.(event.target.value !== "");
        }}
      />
      <button type="button" onClick={() => onWritten?.()}>
        {`${name} write`}
      </button>
      <Link to="/manage/items/media-2">{`${name} link`}</Link>
    </div>
  );
}

vi.mock("./DetailsPanel", () => ({
  DetailsPanel: (props: ItemPanelProps) => <FakePanel name="details" {...props} />,
}));
vi.mock("./ArtworkPanel", () => ({
  ArtworkPanel: (props: ItemPanelProps) => <FakePanel name="artwork" {...props} />,
}));
vi.mock("./MarkersPanel", () => ({
  MarkersPanel: (props: ItemPanelProps) => <FakePanel name="markers" {...props} />,
}));
vi.mock("./VersionsPanel", () => ({
  VersionsPanel: (props: ItemPanelProps) => <FakePanel name="versions" {...props} />,
}));
vi.mock("./FieldLocksPanel", () => ({
  FieldLocksPanel: (props: ItemPanelProps) => <FakePanel name="field-locks" {...props} />,
}));

function Address() {
  const { pathname, search, hash, state } = useLocation();
  return (
    <>
      <output data-testid="address">{`${pathname}${search}${hash}`}</output>
      <output data-testid="route-state">{JSON.stringify(state)}</output>
    </>
  );
}

// Like a settings-search result: it carries route state and goes when clicked.
function VanishingLink() {
  const [shown, setShown] = useState(true);
  if (!shown) return null;
  return (
    <Link to="/manage/health" state={{ revealSetting: "scan" }} onClick={() => setShown(false)}>
      Search result
    </Link>
  );
}

function renderAt(path: string, basename = "") {
  return render(
    <MemoryRouter basename={basename || undefined} initialEntries={[basename + path]}>
      <I18nProvider>
        <Address />
        <Link to="/manage/health">Menu link</Link>
        <Link to="/">Home</Link>
        <SettingsMenuIntro area="manage" />
        <VanishingLink />
        <Routes>
          <Route path="/manage/items" element={<ItemEditorPage />} />
          <Route path="/manage/items/:mediaID/:tab?" element={<ItemEditorPage />} />
          {MOVED_TO_ITEM_EDITOR.map(({ path: old, tab }) => (
            <Route key={old} path={`/manage/${old}`} element={<MovedToItemEditor tab={tab} />} />
          ))}
        </Routes>
      </I18nProvider>
    </MemoryRouter>,
  );
}

const address = () => screen.getByTestId("address").textContent;
const tabNames = () => screen.getAllByRole("tab").map((tab) => tab.textContent);

beforeEach(() => {
  mounts.length = 0;
  localStorage.clear();
  setAdvancedSettings(false);
  vi.mocked(fetchMedia)
    .mockReset()
    .mockImplementation(
      async (id) =>
        (id.startsWith("media")
          ? { id, title: `Title of ${id}`, libraryID: "lib-1", favorited: false }
          : null) as Awaited<ReturnType<typeof fetchMedia>>,
    );
  vi.mocked(fetchEntity)
    .mockReset()
    .mockImplementation(async (id) => {
      if (!id.startsWith("entity")) throw new Error("unknown entity");
      return { id, kind: "Series", title: "The Series", fields: [] };
    });
  vi.mocked(fetchLibraries)
    .mockReset()
    .mockResolvedValue([{ id: "lib-1", title: "Films" }] as Awaited<
      ReturnType<typeof fetchLibraries>
    >);
  vi.mocked(searchResult)
    .mockReset()
    .mockResolvedValue({
      mode: "keyword",
      hasMore: false,
      restrictedResultsPresent: false,
      items: [
        { id: "media-9", kind: "media", title: "Found film" },
        { id: "entity-9", kind: "entity", title: "Found series" },
      ],
    } as unknown as Awaited<ReturnType<typeof searchResult>>);
});

describe("ItemEditorPage item", () => {
  it("asks for an item once and opens the picked one", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items");
    await user.type(screen.getByRole("combobox", { name: "Item or group" }), "found");
    await user.click(await screen.findByRole("option", { name: /Found film/ }));

    expect(address()).toBe("/manage/items/media-9");
    expect(await screen.findByRole("heading", { name: "Title of media-9" })).toBeVisible();
    expect(await screen.findByText("Films")).toBeVisible();
    expect(screen.getByRole("link", { name: "Open" })).toBeVisible();
    expect(screen.queryByRole("combobox", { name: "Item or group" })).toBeNull();
  });

  it("keeps the tab when another item is picked", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1/artwork");
    await user.click(await screen.findByRole("button", { name: "Choose another" }));
    const input = screen.getByRole("combobox", { name: "Item or group" });
    expect(input).toHaveFocus();
    await user.type(input, "media-2{Enter}");
    await waitFor(() => expect(address()).toMatch(/^\/manage\/items\/media-(2|9)\/artwork$/));
  });

  it("opens a picked group on a tab that groups have", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items");
    await user.type(screen.getByRole("combobox", { name: "Item or group" }), "found");
    await user.click(await screen.findByRole("option", { name: /Found series/ }));

    expect(await screen.findByRole("heading", { name: "The Series", level: 2 })).toBeVisible();
    expect(address()).toBe("/manage/items/entity-9/lookup?as=entity");
    expect(tabNames()).toEqual(["Entity lookup"]);
  });

  it("recognises an entity ID in an address that does not say so", async () => {
    renderAt("/manage/items/entity-1/versions");
    await waitFor(() => expect(address()).toBe("/manage/items/entity-1/versions?as=entity"));
  });

  it("names the item by its ID when it cannot be read", async () => {
    vi.mocked(fetchMedia).mockRejectedValue(new Error("down"));
    renderAt("/manage/items/media-1");
    expect(await screen.findByRole("heading", { name: "media-1" })).toBeVisible();
    expect(screen.getByTestId("details")).toBeVisible();
  });
});

describe("ItemEditorPage tabs", () => {
  it("keeps the item and unsaved edits, and leaves unvisited tabs unmounted", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    expect(mounts).toEqual(["details:media-1"]);

    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    expect(address()).toBe("/manage/items/media-1/artwork");
    expect(screen.getByTestId("artwork")).toBeVisible();
    expect(screen.getByTestId("details")).not.toBeVisible();
    expect(mounts).toEqual(["details:media-1", "artwork:media-1"]);

    await user.click(screen.getByRole("tab", { name: "Details" }));
    expect(address()).toBe("/manage/items/media-1");
    expect(screen.getByLabelText("details draft")).toHaveValue("unsaved");
    expect(mounts).toHaveLength(2);
  });

  it("reloads a tab that another tab's save made stale, but never an unsaved one", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    await user.click(screen.getByRole("button", { name: "artwork write" }));
    await user.click(screen.getByRole("tab", { name: "Details" }));
    await waitFor(() => expect(mounts.filter((m) => m === "details:media-1")).toHaveLength(2));

    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    await user.click(screen.getByRole("button", { name: "artwork write" }));
    await user.click(screen.getByRole("tab", { name: "Details" }));
    expect(screen.getByLabelText("details draft")).toHaveValue("unsaved");
  });

  it("asks a tab with unsaved edits to read the saved state again", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    await user.click(screen.getByRole("button", { name: "artwork write" }));
    await user.click(screen.getByRole("tab", { name: "Details" }));

    await waitFor(() => expect(screen.getByTestId("details")).toHaveAttribute("data-refresh", "1"));
    expect(screen.getByLabelText("details draft")).toHaveValue("unsaved");
    expect(mounts.filter((m) => m === "details:media-1")).toHaveLength(1);
  });

  it("reloads Versions & links after a save in Details", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1/versions");
    await user.click(screen.getByRole("tab", { name: "Details" }));
    await user.click(screen.getByRole("button", { name: "details write" }));
    await user.click(screen.getByRole("tab", { name: "Versions & links" }));
    await waitFor(() => expect(mounts.filter((m) => m === "versions:media-1")).toHaveLength(2));
  });

  it("reloads a stale tab once its own unsaved edits are saved", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    await user.click(screen.getByRole("button", { name: "artwork write" }));
    await user.click(screen.getByRole("tab", { name: "Details" }));
    await user.click(screen.getByRole("button", { name: "details write" }));
    expect(screen.getByLabelText("details draft")).toHaveValue("unsaved");
    await user.clear(screen.getByLabelText("details draft"));
    await user.click(screen.getByRole("tab", { name: "Artwork" }));
    await user.click(screen.getByRole("tab", { name: "Details" }));
    await waitFor(() => expect(mounts.filter((m) => m === "details:media-1")).toHaveLength(2));
  });

  it("shows expert tabs in the Advanced view only, unless the address names one", async () => {
    const view = renderAt("/manage/items/media-1");
    expect(tabNames()).toEqual(["Details", "Artwork", "Entity lookup"]);
    view.unmount();

    const addressed = renderAt("/manage/items/media-1/field-locks");
    expect(tabNames()).toEqual(["Details", "Artwork", "Field locks", "Entity lookup"]);
    addressed.unmount();

    setAdvancedSettings(true);
    renderAt("/manage/items/media-1");
    expect(tabNames()).toEqual([
      "Details",
      "Artwork",
      "Markers",
      "Versions & links",
      "Field locks",
      "Entity lookup",
    ]);
  });

  it("falls back to Details for an unknown tab", async () => {
    renderAt("/manage/items/media-1/nonsense");
    await waitFor(() => expect(address()).toBe("/manage/items/media-1"));
  });
});

describe("ItemEditorPage unsaved edits", () => {
  it.each([
    ["picking another item", "pick"],
    ["following a link to another item", "link"],
  ])("asks first when %s", async (_name, how) => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    const leave = async () => {
      if (how === "link") {
        await user.click(screen.getByRole("link", { name: "details link" }));
        return;
      }
      await user.click(screen.getByRole("button", { name: "Choose another" }));
      await user.type(screen.getByRole("combobox", { name: "Item or group" }), "found");
      await user.click(await screen.findByRole("option", { name: /Found film/ }));
    };

    await leave();
    let dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Keep editing" }));
    expect(address()).toBe("/manage/items/media-1");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByLabelText("details draft")).toHaveValue("unsaved");

    await leave();
    dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Leave without saving" }));
    await waitFor(() => expect(address()).toMatch(/^\/manage\/items\/media-[29]$/));
    expect(screen.getByLabelText("details draft")).toHaveValue("");
  });

  it("asks before a link outside the page, and before a reload", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    const reload = () => {
      const event = new Event("beforeunload", { cancelable: true });
      window.dispatchEvent(event);
      return event.defaultPrevented;
    };
    expect(reload()).toBe(false);

    await user.type(screen.getByLabelText("details draft"), "unsaved");
    expect(reload()).toBe(true);
    await user.click(screen.getByRole("link", { name: "Menu link" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(address()).toBe("/manage/items/media-1");
    await user.click(within(dialog).getByRole("button", { name: "Leave without saving" }));
    await waitFor(() => expect(address()).toBe("/manage/health"));
  });

  it("keeps a held link's route state", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.click(screen.getByRole("link", { name: "Search result" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(address()).toBe("/manage/items/media-1");
    await user.click(within(dialog).getByRole("button", { name: "Leave without saving" }));
    await waitFor(() => expect(address()).toBe("/manage/health"));
    expect(screen.getByTestId("route-state")).toHaveTextContent('{"revealSetting":"scan"}');
  });

  it("asks before going home from the address the app is served at", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1", "/web");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.click(screen.getByRole("link", { name: "Home" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(address()).toBe("/manage/items/media-1");
    await user.click(within(dialog).getByRole("button", { name: "Leave without saving" }));
    await waitFor(() => expect(address()).toBe("/"));
  });

  it("asks before Enter in the settings search opens a result", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.type(screen.getByLabelText("details draft"), "unsaved");
    await user.type(screen.getByRole("searchbox", { name: "Search settings" }), "trash{Enter}");
    const dialog = await screen.findByRole("alertdialog");
    expect(address()).toBe("/manage/items/media-1");
    await user.click(within(dialog).getByRole("button", { name: "Leave without saving" }));
    await waitFor(() => expect(address()).toBe("/manage/trash"));
  });

  it("does not ask when nothing is unsaved", async () => {
    const user = userEvent.setup();
    renderAt("/manage/items/media-1");
    await user.click(screen.getByRole("link", { name: "details link" }));
    expect(address()).toBe("/manage/items/media-2");
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });
});

describe("addresses of the pages that became tabs", () => {
  it.each([
    ["/manage/artwork", "/manage/items?tab=artwork"],
    ["/manage/field-locks", "/manage/items?tab=field-locks"],
    ["/manage/entities", "/manage/items?tab=lookup"],
    ["/manage/markers?media=media-1", "/manage/items/media-1/markers"],
    ["/manage/curation?open=media-1&as=media", "/manage/items/media-1/versions"],
    ["/manage/curation?open=entity-1&as=entity", "/manage/items/entity-1/versions?as=entity"],
  ])("opens %s at %s", async (from, to) => {
    renderAt(from);
    await waitFor(() => expect(address()).toBe(to));
  });
});

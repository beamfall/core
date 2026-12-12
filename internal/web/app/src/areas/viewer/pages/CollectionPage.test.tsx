import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  addCollectionMedia,
  deleteCollection,
  fetchCollectionShares,
  fetchHouseholdProfiles,
  removeCollectionMedia,
  reorderCollectionMedia,
  searchResult,
  setCollectionShares,
  updateCollection,
} from "@/lib/graphql";
import type { CollectionInfo, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { fetchCollection, fetchCollectionItems } from "../lib/collections";
import { fullCatalogQueueFor, MAX_QUEUE } from "../lib/watchQueue";
import { CollectionPage } from "./CollectionPage";

const session = vi.hoisted(() => ({ isManager: true }));

vi.mock("@/lib/session", () => ({
  useSession: () => ({ isManager: session.isManager }),
  useViewerIdentity: () => "viewer-1",
}));
vi.mock("@/lib/graphql", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/graphql")>();
  return {
    ...actual,
    addCollectionMedia: vi.fn(),
    deleteCollection: vi.fn(),
    fetchCollectionShares: vi.fn(),
    fetchHouseholdProfiles: vi.fn(),
    setCollectionShares: vi.fn(),
    removeCollectionMedia: vi.fn(),
    reorderCollectionMedia: vi.fn(),
    searchResult: vi.fn(),
    updateCollection: vi.fn(),
  };
});
vi.mock("../lib/collections", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/collections")>();
  return { ...actual, fetchCollection: vi.fn(), fetchCollectionItems: vi.fn() };
});
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("../player/preload", () => ({ preloadPlayer: vi.fn() }));

// Members in curated order; "m-hidden" is a member the session cannot see.
const COLLECTION: CollectionInfo = {
  id: "c1",
  libraryID: "lib-a",
  name: "Weekend set",
  sortOrder: 0,
  memberCount: 4,
  members: [
    { mediaID: "m1", sortOrder: 1, addedAt: "" },
    { mediaID: "m-hidden", sortOrder: 2, addedAt: "" },
    { mediaID: "m2", sortOrder: 3, addedAt: "" },
    { mediaID: "m3", sortOrder: 4, addedAt: "" },
  ],
};
const ITEMS: SourceItem[] = [
  { id: "m1", kind: "media", title: "Opening" },
  { id: "m2", kind: "media", title: "Middle" },
  { id: "m3", kind: "media", title: "Closing" },
];

function Probe() {
  const location = useLocation();
  return (
    <>
      <p data-testid="path">{location.pathname}</p>
      <p data-testid="state">{JSON.stringify(location.state)}</p>
    </>
  );
}

function renderPage() {
  render(
    <I18nProvider>
      <MemoryRouter initialEntries={["/collections/lib-a/c1"]}>
        <Routes>
          <Route path="/collections/:libraryId/:collectionId" element={<CollectionPage />} />
          <Route path="*" element={<Probe />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

beforeEach(() => {
  session.isManager = true;
  vi.mocked(fetchCollection).mockResolvedValue(COLLECTION);
  vi.mocked(fetchCollectionItems).mockResolvedValue(ITEMS);
});

afterEach(() => {
  cleanup();
  vi.mocked(fetchCollection).mockReset();
  vi.mocked(fetchCollectionItems).mockReset();
  vi.mocked(addCollectionMedia).mockReset();
  vi.mocked(removeCollectionMedia).mockReset();
  vi.mocked(reorderCollectionMedia).mockReset();
  vi.mocked(searchResult).mockReset();
  vi.mocked(updateCollection).mockReset();
  vi.mocked(deleteCollection).mockReset();
  vi.mocked(setCollectionShares).mockReset();
});

describe("CollectionPage", () => {
  it("shows the collection's entries in curated order", async () => {
    renderPage();

    expect(await screen.findByRole("heading", { level: 1, name: "Weekend set" })).toBeVisible();
    expect(screen.getByText("3 items")).toBeInTheDocument();
    const cards = document.querySelectorAll(".bf-card");
    expect([...cards].map((card) => card.textContent)).toEqual([
      expect.stringContaining("Opening"),
      expect.stringContaining("Middle"),
      expect.stringContaining("Closing"),
    ]);
    expect(fetchCollection).toHaveBeenCalledWith("lib-a", "c1");
    expect(fetchCollectionItems).toHaveBeenCalledWith("c1", undefined, expect.any(Number));
  });

  it("plays the whole collection in order as the player's queue", async () => {
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Play all" }));

    expect(screen.getByTestId("path")).toHaveTextContent("/watch/m1");
    const state = JSON.parse(screen.getByTestId("state").textContent ?? "{}");
    expect(state.title).toBe("Opening");
    expect(state.queueIdentity).toBe("viewer-1");
    expect(state.queue.map((entry: { id: string }) => entry.id)).toEqual(["m1", "m2", "m3"]);
  });

  it("keeps every member of a collection past the queue window reachable from Play all (CORE-1861)", async () => {
    const many: SourceItem[] = Array.from({ length: MAX_QUEUE + 100 }, (_, index) => ({
      id: `big-${index}`,
      kind: "media",
      title: `Entry ${index}`,
    }));
    vi.mocked(fetchCollectionItems).mockResolvedValue(many);
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Play all" }));

    const state = JSON.parse(screen.getByTestId("state").textContent ?? "{}");
    expect(state.queue).toHaveLength(MAX_QUEUE);
    expect(state.catalogKey).toBeTruthy();
    expect(fullCatalogQueueFor("viewer-1", state.queue, state.catalogKey)).toHaveLength(
      many.length,
    );
  });

  it("reorders with the full member order, keeping hidden members in place", async () => {
    const reordered: CollectionInfo = { ...COLLECTION };
    vi.mocked(reorderCollectionMedia).mockResolvedValue(reordered);
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.click(screen.getByRole("button", { name: "Move Opening down" }));

    await waitFor(() =>
      expect(reorderCollectionMedia).toHaveBeenCalledWith("c1", ["m2", "m-hidden", "m1", "m3"]),
    );
    await waitFor(() => expect(fetchCollectionItems).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("button", { name: "Move Opening up" })).toBeDisabled();
  });

  it("removes an entry and reports a failed save", async () => {
    vi.mocked(removeCollectionMedia).mockRejectedValueOnce(new Error("refused"));
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.click(screen.getByRole("button", { name: "Remove Middle" }));

    expect(removeCollectionMedia).toHaveBeenCalledWith("c1", ["m2"]);
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not save the change.");
  });

  it("adds an entry found in the collection's own library only", async () => {
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      restrictedResultsPresent: false,
      items: [
        { id: "m9", kind: "media", title: "Encore", mode: "keyword", score: 1, libraryID: "lib-a" },
        {
          id: "x1",
          kind: "media",
          title: "Elsewhere",
          mode: "keyword",
          score: 1,
          libraryID: "lib-b",
        },
        {
          id: "m1",
          kind: "media",
          title: "Opening",
          mode: "keyword",
          score: 1,
          libraryID: "lib-a",
        },
      ],
    });
    vi.mocked(addCollectionMedia).mockResolvedValue(COLLECTION);
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("searchbox", { name: "Search this library" }), "enc{Enter}");

    const add = await screen.findByRole("button", { name: "Add Encore" });
    expect(screen.queryByRole("button", { name: "Add Elsewhere" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Add Opening" })).toBeNull();
    await user.click(add);

    await waitFor(() => expect(addCollectionMedia).toHaveBeenCalledWith("c1", ["m9"]));
    expect(await screen.findByText("Added Encore.")).toBeInTheDocument();
  });

  it("keeps the screensaver away while a search term waits for its submit", async () => {
    const user = userEvent.setup();
    renderPage();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    expect(screen.getByRole("searchbox", { name: "Search this library" })).toHaveAttribute(
      "data-unsaved-until-submit",
    );
  });

  it("renames the collection (CORE-2992)", async () => {
    vi.mocked(updateCollection).mockResolvedValue({ ...COLLECTION, name: "Sunday set" });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const field = screen.getByRole("textbox", { name: "Name" });
    await user.clear(field);
    await user.type(field, "Sunday set");
    await user.click(screen.getByRole("button", { name: "Rename" }));

    expect(updateCollection).toHaveBeenCalledWith({ id: "c1", name: "Sunday set" });
    expect(await screen.findByRole("heading", { level: 1, name: "Sunday set" })).toBeVisible();
  });

  it("moves the collection to the trash after a confirmation (CORE-2992)", async () => {
    vi.mocked(deleteCollection).mockResolvedValue(undefined as never);
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    await user.click(screen.getByRole("button", { name: "Move to trash" }));
    expect(deleteCollection).not.toHaveBeenCalled();
    const confirm = screen.getByRole("group", { name: "Move to trash" });
    expect(confirm).toHaveTextContent("You can restore it from Manage.");
    await user.click(within(confirm).getByRole("button", { name: "Move to trash" }));

    expect(deleteCollection).toHaveBeenCalledWith("c1");
    expect(await screen.findByTestId("path")).toHaveTextContent("/collections");
  });

  it("offers no editing on a viewer device", async () => {
    session.isManager = false;
    renderPage();

    await screen.findByRole("heading", { level: 1, name: "Weekend set" });
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
  });

  it("lets its owner edit a private collection and pick its cover on a viewer device", async () => {
    session.isManager = false;
    vi.mocked(fetchCollection).mockResolvedValue({ ...COLLECTION, private: true });
    vi.mocked(updateCollection)
      .mockResolvedValueOnce({ ...COLLECTION, private: true, coverMediaID: "m2" })
      .mockResolvedValueOnce({ ...COLLECTION, private: true });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const cover = screen.getByRole("button", { name: "Use Middle as cover" });
    expect(cover).toHaveAttribute("aria-pressed", "false");
    await user.click(cover);
    expect(updateCollection).toHaveBeenCalledWith({ id: "c1", coverMediaID: "m2" });
    expect(await screen.findByRole("button", { name: "Middle is the cover" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    await user.click(screen.getByRole("button", { name: "Middle is the cover" }));
    expect(updateCollection).toHaveBeenLastCalledWith({ id: "c1", coverMediaID: "" });
  });

  it("lets the owner share a private collection with profiles and Ambient displays", async () => {
    session.isManager = false;
    vi.mocked(fetchCollection).mockResolvedValue({
      ...COLLECTION,
      private: true,
      ownerProfileID: "profile-me",
    });
    vi.mocked(fetchHouseholdProfiles).mockResolvedValue([
      { id: "profile-me", name: "Me", kind: "adult" },
      { id: "profile-kid", name: "Robin", kind: "managed" },
      { id: "profile-room", name: "Karaoke Room", kind: "player" },
    ]);
    vi.mocked(fetchCollectionShares).mockResolvedValue({
      collectionID: "c1",
      profileIDs: [],
      ambient: false,
    });
    vi.mocked(setCollectionShares).mockResolvedValue({
      collectionID: "c1",
      profileIDs: ["profile-kid"],
      ambient: true,
    });
    const user = userEvent.setup();
    renderPage();

    await user.click(await screen.findByRole("button", { name: "Share" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(await within(dialog).findByRole("checkbox", { name: "Robin" }));
    expect(within(dialog).queryByRole("checkbox", { name: "Me" })).toBeNull();
    expect(within(dialog).queryByRole("checkbox", { name: "Karaoke Room" })).toBeNull();
    await user.click(within(dialog).getByRole("switch", { name: /Show on Ambient displays/ }));
    await user.click(within(dialog).getByRole("button", { name: "Save" }));
    expect(setCollectionShares).toHaveBeenCalledWith({
      id: "c1",
      profileIDs: ["profile-kid"],
      ambient: true,
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows a collection shared with the viewer read-only, naming who shared it", async () => {
    session.isManager = true;
    vi.mocked(fetchCollection).mockResolvedValue({
      ...COLLECTION,
      private: true,
      sharedWithMe: true,
      ownerProfileID: "profile-parent",
    });
    vi.mocked(fetchHouseholdProfiles).mockResolvedValue([
      { id: "profile-parent", name: "Alex", kind: "adult" },
    ]);
    renderPage();

    expect(await screen.findByText(/Shared by Alex/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Share" })).toBeNull();
    expect(screen.getByRole("button", { name: "Play all" })).toBeInTheDocument();
  });

  it("says when the collection is not visible", async () => {
    vi.mocked(fetchCollection).mockResolvedValue(null);
    renderPage();

    expect(await screen.findByText("This collection is not available.")).toBeInTheDocument();
  });
});

// feature:tag-manager feature:tag-assignment
import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  assignTag,
  bulkAssignTags,
  createTag,
  deleteTag,
  fetchTagAssignments,
  fetchTags,
  restoreTag,
  unassignTag,
  updateTag,
} from "@/lib/graphql";
import type { TagInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { TagsPage } from "./TagsPage";

vi.mock("@/lib/graphql", () => ({
  searchResult: vi.fn(async () => ({
    mode: "keyword",
    items: [],
    hasMore: false,
    restrictedResultsPresent: false,
  })),
  fetchTags: vi.fn(),
  createTag: vi.fn(),
  updateTag: vi.fn(),
  deleteTag: vi.fn(),
  restoreTag: vi.fn(),
  fetchTagAssignments: vi.fn(),
  assignTag: vi.fn(),
  unassignTag: vi.fn(),
  bulkAssignTags: vi.fn(),
}));

const favorites: TagInfo = {
  id: "tag-fav",
  name: "Favorites",
  createdAt: "1718000000000",
  updatedAt: "1718000000000",
  assignmentCount: 42,
};
const child: TagInfo = {
  id: "tag-week",
  name: "This week",
  parentTagID: "tag-fav",
  createdAt: "1718000000000",
  updatedAt: "1718000000000",
  assignmentCount: 5,
};
const archive: TagInfo = {
  id: "tag-arc",
  name: "Archive",
  createdAt: "1718000000000",
  updatedAt: "1718000000000",
  assignmentCount: 96,
};
const trashed: TagInfo = {
  id: "tag-old",
  name: "Holiday 2025",
  trashedAt: "1718100000000",
  createdAt: "1718000000000",
  updatedAt: "1718100000000",
};

// Radix Select drives PointerEvents that jsdom does not implement; stub the
// capture probes so the dropdown opens under the test renderer.
beforeEach(() => {
  if (!Element.prototype.hasPointerCapture) {
    Element.prototype.hasPointerCapture = () => false;
    Element.prototype.setPointerCapture = () => {};
    Element.prototype.releasePointerCapture = () => {};
  }
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = () => {};
  }
});

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(fetchTags).mockResolvedValue([favorites, child, archive, trashed]);
  vi.mocked(createTag).mockResolvedValue({
    ...archive,
    id: "tag-new",
    name: "New",
  });
  vi.mocked(deleteTag).mockResolvedValue({ ...favorites, trashedAt: "1" });
  vi.mocked(restoreTag).mockResolvedValue({ ...trashed, trashedAt: undefined });
  vi.mocked(updateTag).mockResolvedValue({ ...archive, name: "Kept" });
  vi.mocked(fetchTagAssignments).mockResolvedValue({
    targetType: "media",
    targetID: "media-7f3a",
    libraryID: "lib-1",
    tags: [favorites],
  });
  vi.mocked(assignTag).mockResolvedValue({
    targetType: "media",
    targetID: "media-7f3a",
    libraryID: "lib-1",
    tags: [favorites, archive],
  });
  vi.mocked(unassignTag).mockResolvedValue({
    targetType: "media",
    targetID: "media-7f3a",
    libraryID: "lib-1",
    tags: [],
  });
  vi.mocked(bulkAssignTags).mockResolvedValue({ affected: 3, tags: [archive] });
});

function renderPage() {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <TagsPage />
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("TagsPage", () => {
  // "Favorites"/"Archive" appear in both the tree and the bulk chip row, so
  // anchor render-readiness on the live tag count instead (three live tags).
  const ready = () => screen.findByText("3 tags");

  it("renders the live tag hierarchy from the tags query", async () => {
    renderPage();
    await ready();
    // "This week" is a child tag; its presence proves the hierarchy renders.
    expect((await screen.findAllByText("This week")).length).toBeGreaterThan(0);
    expect(screen.getAllByText("Favorites").length).toBeGreaterThan(0);
    // Always fetched including trashed so live + deleted share one query.
    expect(fetchTags).toHaveBeenCalledWith(true);
  });

  it("shows per-tag assignment count badges and the total chip", async () => {
    renderPage();
    await ready();
    // Mockup: each tree node trails an inline count badge; the panel head
    // carries a total chip ("3 tags" — Favorites/This week/Archive are live).
    expect(screen.getByText("42")).toBeVisible();
    expect(screen.getByText("96")).toBeVisible();
    expect(screen.getByText("3 tags")).toBeVisible();
  });

  it("offers a Move action that opens the reparent editor", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();
    // Mockup row-actions are Rename / Move / Delete; Move opens the same
    // editor focused on the parent select.
    const moveButtons = screen.getAllByRole("button", { name: "Move" });
    await user.click(moveButtons[0]);
    expect(await screen.findByRole("combobox", { name: "Move" })).toBeVisible();
  });

  it("creates a tag and reloads", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.type(screen.getByLabelText("New tag"), "Rewatch");
    await user.click(screen.getByRole("button", { name: "Create tag" }));

    expect(createTag).toHaveBeenCalledWith("Rewatch", undefined);
    await waitFor(() => expect(fetchTags).toHaveBeenCalledTimes(2));
  });

  it("loads a target's assignments and unassigns a tag", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.type(screen.getByLabelText("Item to tag"), "media-7f3a{Enter}");
    // Picking loads at once; there is no separate Load button (CORE-4062).
    expect(screen.queryByRole("button", { name: "Load" })).toBeNull();

    expect(fetchTagAssignments).toHaveBeenCalledWith("media", "media-7f3a");
    const unassign = await screen.findByRole("button", {
      name: "Unassign Favorites",
    });
    await user.click(unassign);
    expect(unassignTag).toHaveBeenCalledWith("tag-fav", "media", "media-7f3a");
  });

  it("drops an assignment response that arrives after the target changed", async () => {
    let resolveFirst: (value: Awaited<ReturnType<typeof fetchTagAssignments>>) => void = () => {};
    vi.mocked(fetchTagAssignments)
      .mockImplementationOnce(() => new Promise((resolve) => (resolveFirst = resolve)))
      .mockResolvedValueOnce({
        targetType: "media",
        targetID: "media-b",
        libraryID: "lib-1",
        tags: [],
      });
    const user = userEvent.setup();
    renderPage();
    await ready();

    // Picking a target loads it at once; picking another drops the first load.
    const target = screen.getByLabelText("Item to tag");
    await user.type(target, "media-a{Enter}");
    await user.clear(target);
    await user.type(target, "media-b{Enter}");
    expect(await screen.findByText("No tags assigned.")).toBeInTheDocument();
    await act(async () => {
      resolveFirst({
        targetType: "media",
        targetID: "media-a",
        libraryID: "lib-1",
        tags: [favorites],
      });
    });

    expect(fetchTagAssignments).toHaveBeenCalledTimes(2);
    expect(fetchTagAssignments).toHaveBeenLastCalledWith("media", "media-b");
    expect(screen.queryByRole("button", { name: "Unassign Favorites" })).not.toBeInTheDocument();
  });

  it("bulk-assigns selected tags across targets in the chosen mode", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.type(
      screen.getByLabelText("Target IDs (comma-separated)"),
      "media-7f3a, media-22b1, media-9c08{Enter}",
    );
    // Pick "replace" mode, then add the Archive tag via the bulk add-picker
    // (the selection renders as a removable ×-pill, matching the mockup).
    await user.click(screen.getByRole("button", { name: "Replace" }));
    await user.click(screen.getByRole("combobox", { name: "Tags" }));
    await user.click(await screen.findByRole("option", { name: "Archive" }));
    await user.click(screen.getByRole("button", { name: "Apply" }));
    const dialog = await screen.findByRole("alertdialog");
    await user.click(within(dialog).getByRole("button", { name: "Apply" }));

    expect(bulkAssignTags).toHaveBeenCalledWith(
      ["tag-arc"],
      "media",
      ["media-7f3a", "media-22b1", "media-9c08"],
      "replace",
    );
    expect(await screen.findByText(/3 affected/)).toBeVisible();
  });

  it("reveals trashed tags and restores one", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    // Deleted tags fold away behind their heading until opened.
    expect(screen.getByText("Holiday 2025")).not.toBeVisible();
    await user.click(screen.getByText("Deleted tags"));
    expect(await screen.findByText("Holiday 2025")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Restore" }));

    expect(restoreTag).toHaveBeenCalledWith("tag-old");
    await waitFor(() => expect(fetchTags).toHaveBeenCalledTimes(2));
  });

  it("renames a tag with Enter and cancels an edit with Escape", async () => {
    const user = userEvent.setup();
    renderPage();
    await ready();

    const [rename] = screen.getAllByRole("button", { name: "Rename" });
    await user.click(rename);
    const field = screen.getByRole("textbox", { name: "Rename" });
    await user.keyboard("{Escape}");
    expect(field).not.toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "Rename" })[0]);
    await user.clear(screen.getByRole("textbox", { name: "Rename" }));
    await user.type(screen.getByRole("textbox", { name: "Rename" }), "Kept{Enter}");
    expect(updateTag).toHaveBeenCalledWith("tag-arc", "Kept", undefined);
  });

  it("keeps an assign failure inside the assign section", async () => {
    vi.mocked(fetchTagAssignments).mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    renderPage();
    await ready();

    await user.type(screen.getByLabelText("Item to tag"), "media-1{Enter}");
    const alert = await screen.findByRole("alert");
    expect(alert.closest("[data-slot='card']")).toHaveTextContent("Assign");
  });

  it("shows the unavailable error when the query fails", async () => {
    vi.mocked(fetchTags).mockRejectedValue(new Error("boom"));
    renderPage();
    expect(await screen.findByText("Tags are unavailable right now.")).toBeVisible();
  });
});

describe("TagsPage CORE-0060 recovery", () => {
  it("offers Try again when tags fails to load (CORE-0060)", async () => {
    vi.mocked(fetchTags).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPage();
    expect(await screen.findByText("Tags are unavailable right now.")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() =>
      expect(screen.queryByText("Tags are unavailable right now.")).not.toBeInTheDocument(),
    );
    expect(vi.mocked(fetchTags).mock.calls.length).toBeGreaterThanOrEqual(2);
  });
});

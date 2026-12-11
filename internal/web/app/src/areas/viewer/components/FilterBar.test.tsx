import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Section } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { fetchLibraryItems, type LibraryItemsPage } from "../lib/libraryBrowse";
import { FilterBar } from "./FilterBar";

vi.mock("../lib/libraryBrowse", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/libraryBrowse")>();
  return { ...actual, fetchLibraryItems: vi.fn() };
});

afterEach(() => {
  vi.mocked(fetchLibraryItems).mockReset();
});

// The karaoke plugin's Format bar (CORE-1155): five static class options.
const formatBar: Section = {
  id: "format",
  kind: "filter-bar",
  title: { en: "Format" },
  artworkSlot: "thumb",
  source: { kind: "all-items" } as Section["source"],
  filters: [
    { field: "class", value: "cdg", label: { en: "CD+G" } },
    { field: "class", value: "video", label: { en: "Video" } },
    { field: "class", value: "ultrastar", label: { en: "UltraStar" } },
    { field: "class", value: "lrc", label: { en: "Lyrics" } },
    { field: "class", value: "backing", label: { en: "Backing" } },
  ],
};

function page(fields: LibraryItemsPage["facets"]["fields"]): LibraryItemsPage {
  return {
    total: 3,
    items: [],
    facets: { groupings: [], decades: [], qualities: [], fields },
    letters: [],
    dates: [],
  };
}

function renderBar(libraryID?: string) {
  return render(
    <I18nProvider>
      <FilterBar section={formatBar} libraryID={libraryID} selected={{}} onToggle={() => {}} />
    </I18nProvider>,
  );
}

describe("FilterBar option counts (CORE-1155)", () => {
  it("shows a chip only for a value the Library holds", async () => {
    vi.mocked(fetchLibraryItems).mockResolvedValue(
      page([{ field: "class", values: ["cdg", "lrc"], counts: [2, 1] }]),
    );
    renderBar("karaoke-1");

    expect(await screen.findByRole("button", { name: "CD+G" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Lyrics" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Video" })).toBeNull();
    expect(screen.queryByRole("button", { name: "UltraStar" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Backing" })).toBeNull();
    expect(fetchLibraryItems).toHaveBeenCalledWith(
      expect.objectContaining({ libraryID: "karaoke-1", facetFields: ["class"] }),
      expect.anything(),
    );
  });

  it("collapses when the Library holds none of the values", async () => {
    vi.mocked(fetchLibraryItems).mockResolvedValue(
      page([{ field: "class", values: [], counts: [] }]),
    );
    const { container } = renderBar("karaoke-1");

    await waitFor(() => expect(fetchLibraryItems).toHaveBeenCalled());
    await waitFor(() => expect(container.querySelector("section")).toBeNull());
  });

  it("keeps every chip when the counts cannot be read", async () => {
    vi.mocked(fetchLibraryItems).mockRejectedValue(new Error("unsupported field"));
    renderBar("karaoke-1");

    expect(await screen.findByRole("button", { name: "Backing" })).toBeVisible();
    expect(screen.getAllByRole("button")).toHaveLength(5);
  });

  it("keeps every chip outside a Library, where nothing is counted", () => {
    renderBar();

    expect(screen.getAllByRole("button")).toHaveLength(5);
    expect(fetchLibraryItems).not.toHaveBeenCalled();
  });
});

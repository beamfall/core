import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchMedia } from "@/areas/viewer/lib/mediaDetail";
import {
  combineMedia,
  entitySearch,
  fetchLibraries,
  fetchMediaFiles,
  removeMediaRelation,
  reorderParts,
  searchResult,
  setMediaRelation,
  splitMedia,
  undoBatch,
} from "@/lib/graphql";
import type { GenericMediaInfo, LibraryInfo, MediaCredit } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { AudiobookTools } from "./AudiobookTools";

vi.mock("@/areas/viewer/lib/mediaDetail", () => ({ fetchMedia: vi.fn() }));
vi.mock("@/lib/graphql", () => ({
  combineMedia: vi.fn(),
  entitySearch: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchMediaFiles: vi.fn(),
  removeMediaRelation: vi.fn(),
  reorderParts: vi.fn(),
  searchResult: vi.fn(),
  setMediaRelation: vi.fn(),
  splitMedia: vi.fn(),
  undoBatch: vi.fn(),
}));

const library = (pluginID: string) =>
  ({ id: "lib-books", title: "Books", pluginID, previewClips: false }) as LibraryInfo;
const narrator: MediaCredit = {
  entityID: "p-ann",
  title: "Ann Reader",
  kind: "person",
  relation: "credited-on",
  attributes: { role: "narrator" },
} as MediaCredit;

function book(credits: MediaCredit[]): GenericMediaInfo {
  return {
    id: "book-1",
    title: "The Long Road",
    libraryID: "lib-books",
    credits,
  } as GenericMediaInfo;
}

const file = (path: string, fingerprint: string, partOrdinal: number) => ({
  mediaID: "book-1",
  path,
  contentFingerprint: fingerprint,
  versionLabel: "",
  partOrdinal,
});

const batch = (kind: string) => ({ batchID: `batch-${kind}`, kind, affected: 1 });

function renderTools(onDirtyChange?: (dirty: boolean) => void, onWritten?: () => void) {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <AudiobookTools mediaID="book-1" onDirtyChange={onDirtyChange} onWritten={onWritten} />
      </MemoryRouter>
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(fetchLibraries).mockResolvedValue([library("audiobook")]);
  vi.mocked(fetchMedia).mockResolvedValue(book([narrator]));
  vi.mocked(entitySearch).mockResolvedValue([]);
  vi.mocked(fetchMediaFiles).mockResolvedValue([
    file("/books/road/01.mp3", "fp-1", 1),
    file("/books/road/02.mp3", "fp-2", 2),
  ]);
  vi.mocked(setMediaRelation).mockResolvedValue({ relation: "", sourceID: "", targetID: "" });
  vi.mocked(removeMediaRelation).mockResolvedValue({ relation: "", sourceID: "", targetID: "" });
});

afterEach(cleanup);

describe("AudiobookTools", () => {
  it("renders nothing for an item outside an audiobook Library", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([library("filmtv")]);
    const { container } = renderTools();
    await waitFor(() => expect(fetchMedia).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it("assigns the book to a series at number 4.5", async () => {
    vi.mocked(entitySearch).mockResolvedValue([
      { id: "s-saga", title: "Road Saga", kind: "series", libraryID: "lib-books" },
    ]);
    renderTools();
    expect(await screen.findByText("Not in a series.")).toBeInTheDocument();
    await userEvent.type(screen.getByRole("combobox", { name: "Series" }), "Road");
    await userEvent.click(await screen.findByRole("option", { name: "Road Saga" }));
    await userEvent.type(screen.getByLabelText("Number in series"), "4.5");
    await userEvent.click(screen.getByRole("button", { name: "Add to series" }));
    await waitFor(() =>
      expect(setMediaRelation).toHaveBeenCalledWith({
        mediaID: "book-1",
        relation: "contains-book",
        entityID: "s-saga",
        attributes: { sequence: "4.5" },
        sortOrder: 4500,
      }),
    );
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    expect(fetchMedia).toHaveBeenCalledTimes(2);
  });

  it("creates a new series and refuses a non-numeric number", async () => {
    renderTools();
    await userEvent.type(await screen.findByRole("combobox", { name: "Series" }), "Fresh Saga");
    await userEvent.click(await screen.findByRole("option", { name: "Create “Fresh Saga”" }));
    expect(screen.getByText("New: Fresh Saga")).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("Number in series"), "4b");
    expect(screen.getByText("Use a number such as 4 or 4.5.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add to series" })).toBeDisabled();
    await userEvent.clear(screen.getByLabelText("Number in series"));
    await userEvent.click(screen.getByRole("button", { name: "Add to series" }));
    await waitFor(() =>
      expect(setMediaRelation).toHaveBeenCalledWith({
        mediaID: "book-1",
        relation: "contains-book",
        newEntity: { kind: "series", name: "Fresh Saga" },
        attributes: undefined,
        sortOrder: undefined,
      }),
    );
  });

  it("adds an author credit beside an existing narrator role and removes a role", async () => {
    vi.mocked(entitySearch).mockResolvedValue([
      { id: "p-ann", title: "Ann Reader", kind: "person", libraryID: "lib-books" },
    ]);
    renderTools();
    await userEvent.click(await screen.findByRole("tab", { name: "Credits" }));
    await userEvent.type(screen.getByRole("combobox", { name: "Person" }), "Ann");
    await userEvent.click(await screen.findByRole("option", { name: "Ann Reader" }));
    await userEvent.selectOptions(screen.getByLabelText("Role"), "author");
    await userEvent.click(screen.getByRole("button", { name: "Add credit" }));
    await waitFor(() =>
      expect(setMediaRelation).toHaveBeenCalledWith({
        mediaID: "book-1",
        relation: "credited-on",
        entityID: "p-ann",
        attributes: { role: "author,narrator" },
      }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Remove Ann Reader as Narrator" }));
    await waitFor(() =>
      expect(removeMediaRelation).toHaveBeenCalledWith({
        mediaID: "book-1",
        relation: "credited-on",
        entityID: "p-ann",
      }),
    );
  });

  it("reorders Parts and undoes the reorder", async () => {
    vi.mocked(reorderParts).mockResolvedValue(batch("reorder"));
    vi.mocked(undoBatch).mockResolvedValue(batch("undo"));
    renderTools();
    await userEvent.click(await screen.findByRole("tab", { name: "Parts" }));
    const save = await screen.findByRole("button", { name: "Save order" });
    expect(save).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Move 01.mp3 down" }));
    const rows = screen.getAllByTestId("assign-part-row");
    expect(within(rows[0]).getByText("02.mp3")).toBeInTheDocument();
    await userEvent.click(save);
    await waitFor(() => expect(reorderParts).toHaveBeenCalledWith("book-1", ["fp-2", "fp-1"]));
    expect(await screen.findByText("Parts reordered.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(undoBatch).toHaveBeenCalledWith("batch-reorder"));
    expect(await screen.findByText("Change undone.")).toBeInTheDocument();
  });

  it("keeps an unsaved Part order across its tabs and reports it until saved (CORE-5036)", async () => {
    vi.mocked(reorderParts).mockResolvedValue(batch("reorder"));
    const onDirtyChange = vi.fn();
    renderTools(onDirtyChange);
    await userEvent.click(await screen.findByRole("tab", { name: "Parts" }));
    await userEvent.click(await screen.findByRole("button", { name: "Move 01.mp3 down" }));
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);

    await userEvent.click(screen.getByRole("tab", { name: "Credits" }));
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    await userEvent.click(screen.getByRole("tab", { name: "Parts" }));
    expect(within(screen.getAllByTestId("assign-part-row")[0]).getByText("02.mp3")).toBeVisible();

    vi.mocked(fetchMediaFiles).mockResolvedValue([
      file("/books/road/02.mp3", "fp-2", 1),
      file("/books/road/01.mp3", "fp-1", 2),
    ]);
    await userEvent.click(screen.getByRole("button", { name: "Save order" }));
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(false));
  });

  it("reports an unsaved series number and an unadded credit (CORE-5036)", async () => {
    vi.mocked(entitySearch).mockResolvedValue([]);
    const onDirtyChange = vi.fn();
    renderTools(onDirtyChange);
    const number = await screen.findByLabelText("Number in series");
    await userEvent.type(number, "4");
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    await userEvent.clear(number);
    expect(onDirtyChange).toHaveBeenLastCalledWith(false);

    await userEvent.click(screen.getByRole("tab", { name: "Credits" }));
    await userEvent.type(await screen.findByRole("combobox", { name: "Person" }), "Bo");
    await userEvent.click(await screen.findByRole("option", { name: "Create “Bo”" }));
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
  });

  it("drops the unsaved order when the Parts cannot be read again after a save", async () => {
    vi.mocked(reorderParts).mockResolvedValue(batch("reorder"));
    const onDirtyChange = vi.fn();
    const onWritten = vi.fn();
    renderTools(onDirtyChange, onWritten);
    await userEvent.click(await screen.findByRole("tab", { name: "Parts" }));
    await userEvent.click(await screen.findByRole("button", { name: "Move 01.mp3 down" }));
    vi.mocked(fetchMediaFiles).mockRejectedValue(new Error("offline"));
    await userEvent.click(screen.getByRole("button", { name: "Save order" }));
    await waitFor(() => expect(onWritten).toHaveBeenCalled());
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(false));
  });

  it("forgets an unsaved series number when the series is removed", async () => {
    const inSeries = {
      entityID: "s-road",
      title: "Road Saga",
      kind: "series",
      relation: "contains-book",
      attributes: { sequence: "1" },
    } as unknown as MediaCredit;
    vi.mocked(fetchMedia).mockResolvedValue(book([inSeries]));
    renderTools();
    const number = await screen.findByDisplayValue("1");
    await userEvent.clear(number);
    await userEvent.type(number, "7");
    // The series is still listed after the reload, as if it had been added back.
    await userEvent.click(screen.getByRole("button", { name: /Remove.*Road Saga/ }));
    await waitFor(() => expect(removeMediaRelation).toHaveBeenCalled());
    expect(await screen.findByDisplayValue("1")).toBeInTheDocument();
  });

  it("splits selected Parts but always leaves one", async () => {
    vi.mocked(splitMedia).mockResolvedValue(batch("split"));
    renderTools();
    await userEvent.click(await screen.findByRole("tab", { name: "Parts" }));
    await userEvent.click(await screen.findByRole("checkbox", { name: "Select 01.mp3" }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Select 02.mp3" }));
    const split = screen.getByRole("button", { name: "Split selected into a new book" });
    expect(split).toBeDisabled();
    expect(screen.getByText("Leave at least one Part in this book.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Select 01.mp3" }));
    await userEvent.click(split);
    await waitFor(() => expect(splitMedia).toHaveBeenCalledWith("book-1", ["fp-2"]));
    expect(await screen.findByText("Parts split into a new book.")).toBeInTheDocument();
  });

  it("combines another book into this one and refuses the book itself", async () => {
    vi.mocked(combineMedia).mockResolvedValue(batch("combine"));
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [],
      hasMore: false,
      restrictedResultsPresent: false,
    } as unknown as Awaited<ReturnType<typeof searchResult>>);
    renderTools();
    await userEvent.click(await screen.findByRole("tab", { name: "Parts" }));
    const input = await screen.findByRole("combobox", { name: "Books to combine" });
    await userEvent.type(input, "book-1");
    await userEvent.click(await screen.findByRole("option", { name: "Use this ID: book-1" }));
    expect(screen.getByText("This book can’t be combined into itself.")).toBeInTheDocument();
    const apply = screen.getByRole("button", { name: "Combine into this book" });
    expect(apply).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: /Remove book-1/ }));
    await userEvent.type(input, "book-2");
    await userEvent.click(await screen.findByRole("option", { name: "Use this ID: book-2" }));
    await userEvent.click(screen.getByRole("button", { name: "Move 01.mp3 down" }));
    expect(apply).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Move 01.mp3 up" }));
    await userEvent.click(apply);
    await waitFor(() => expect(combineMedia).toHaveBeenCalledWith("book-1", ["book-2"]));
    expect(await screen.findByText("Books combined.")).toBeInTheDocument();
  });
});

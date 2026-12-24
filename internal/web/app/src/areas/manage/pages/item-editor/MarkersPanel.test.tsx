import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  createMarker,
  deleteMarker,
  fetchMarkers,
  fetchTrashedMarkers,
  restoreMarker,
  updateMarker,
} from "@/lib/graphql";
import type { MarkerInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { MarkersPanel } from "./MarkersPanel";

vi.mock("@/lib/graphql", () => ({
  searchResult: vi.fn(async () => ({
    mode: "keyword",
    items: [],
    hasMore: false,
    restrictedResultsPresent: false,
  })),
  fetchMarkers: vi.fn(),
  fetchTrashedMarkers: vi.fn(),
  createMarker: vi.fn(),
  updateMarker: vi.fn(),
  deleteMarker: vi.fn(),
  restoreMarker: vi.fn(),
}));

const intro: MarkerInfo = {
  id: "marker-1",
  mediaID: "media-7f3a",
  title: "Opening titles",
  startSeconds: 0,
  endSeconds: 62,
  segmentKind: "intro",
  tags: ["skippable"],
};

const recap: MarkerInfo = {
  id: "marker-2",
  mediaID: "media-7f3a",
  title: "Previously on",
  startSeconds: 62,
  endSeconds: 118,
  segmentKind: "recap",
  tags: [],
};

const trashedMarker: MarkerInfo = {
  id: "marker-9",
  mediaID: "media-7f3a",
  title: "Sponsor read",
  startSeconds: 410,
  endSeconds: 430,
  segmentKind: "",
  tags: [],
  trashedAt: "2026-06-18T14:02:00Z",
};

beforeEach(() => {
  vi.mocked(fetchMarkers).mockReset().mockResolvedValue([intro, recap]);
  vi.mocked(fetchTrashedMarkers).mockReset().mockResolvedValue([trashedMarker]);
  vi.mocked(createMarker).mockReset().mockResolvedValue(intro);
  vi.mocked(updateMarker).mockReset().mockResolvedValue(intro);
  vi.mocked(deleteMarker).mockReset().mockResolvedValue(intro);
  vi.mocked(restoreMarker).mockReset().mockResolvedValue(trashedMarker);
});

function renderPanel() {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <MarkersPanel mediaID="media-7f3a" />
      </MemoryRouter>
    </I18nProvider>,
  );
}

async function openPanel() {
  renderPanel();
  await screen.findByDisplayValue("Opening titles");
}

describe("MarkersPanel", () => {
  it("loads markers and trashed markers for a media id", async () => {
    await openPanel();

    expect(fetchMarkers).toHaveBeenCalledWith("media-7f3a");
    expect(fetchTrashedMarkers).toHaveBeenCalledWith("media-7f3a");
    expect(screen.getByDisplayValue("Opening titles")).toBeVisible();
    expect(screen.getByDisplayValue("Previously on")).toBeVisible();
    // Trashed marker shows in the restore table.
    expect(screen.getByText("Sponsor read")).toBeVisible();
  });

  it("drops rows another tab deleted and keeps the other unsaved edits on refresh", async () => {
    const user = userEvent.setup();
    const panel = (refresh: number) => (
      <I18nProvider>
        <MemoryRouter>
          <MarkersPanel mediaID="media-7f3a" refresh={refresh} />
        </MemoryRouter>
      </I18nProvider>
    );
    const { rerender } = render(panel(0));
    const titleField = await screen.findByDisplayValue("Opening titles");
    await user.clear(titleField);
    await user.type(titleField, "Main titles");

    vi.mocked(fetchMarkers).mockResolvedValue([intro]);
    rerender(panel(1));

    await waitFor(() => expect(screen.queryByDisplayValue("Previously on")).toBeNull());
    expect(screen.getByDisplayValue("Main titles")).toBeVisible();
  });

  it("saves a marker's edited title through updateMarker", async () => {
    const user = userEvent.setup();
    await openPanel();

    const titleField = screen.getByDisplayValue("Opening titles");
    await user.clear(titleField);
    await user.type(titleField, "Main titles");
    // First Save button belongs to the first marker row.
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]);

    await waitFor(() => {
      expect(updateMarker).toHaveBeenCalledWith(
        "marker-1",
        expect.objectContaining({ title: "Main titles", segmentKind: "intro" }),
      );
    });
  });

  it("keeps another marker's unsaved title when one marker is saved", async () => {
    const user = userEvent.setup();
    await openPanel();
    vi.mocked(fetchMarkers).mockClear();
    vi.mocked(fetchMarkers).mockResolvedValue([{ ...intro, title: "Main titles" }, { ...recap }]);

    await user.type(screen.getByDisplayValue(recap.title as string), " draft");
    const saved = screen.getByDisplayValue("Opening titles");
    await user.clear(saved);
    await user.type(saved, "Main titles");
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]);

    await waitFor(() => expect(fetchMarkers).toHaveBeenCalled());
    expect(await screen.findByDisplayValue("Main titles")).toBeInTheDocument();
    expect(screen.getByDisplayValue(`${recap.title} draft`)).toBeInTheDocument();
  });

  // After a ↑/↓ swap the reload hands each row new seconds; the draft must
  // follow, or the next Save would write the pre-swap values back.
  it("resyncs the marker draft to the post-swap seconds", async () => {
    const user = userEvent.setup();
    await openPanel();

    vi.mocked(fetchMarkers).mockResolvedValue([
      { ...recap, startSeconds: 0, endSeconds: 56 },
      { ...intro, startSeconds: 62, endSeconds: 124 },
    ]);
    await user.click(screen.getAllByRole("button", { name: "Move later" })[0]);

    await waitFor(() => expect(updateMarker).toHaveBeenCalledTimes(2));
    const introRow = screen.getByDisplayValue("Opening titles").closest(".manage-section")!;
    await waitFor(() =>
      expect(within(introRow as HTMLElement).getByLabelText("Start (s)")).toHaveValue(62),
    );
    expect(within(introRow as HTMLElement).getByLabelText("End (s)")).toHaveValue(124);

    vi.mocked(updateMarker).mockClear();
    await user.click(within(introRow as HTMLElement).getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(updateMarker).toHaveBeenCalledWith(
        "marker-1",
        expect.objectContaining({ startSeconds: 62, endSeconds: 124 }),
      ),
    );
  });

  it("creates a blank marker on the loaded media item", async () => {
    const user = userEvent.setup();
    await openPanel();

    await user.click(screen.getByRole("button", { name: "New marker" }));

    await waitFor(() => {
      expect(createMarker).toHaveBeenCalledWith(
        "media-7f3a",
        expect.objectContaining({ startSeconds: 0 }),
      );
    });
  });

  it("bulk-retags the selected markers in add mode", async () => {
    const user = userEvent.setup();
    await openPanel();

    // Select the first marker.
    await user.click(screen.getAllByRole("checkbox")[0]);
    expect(screen.getByText("1 selected")).toBeVisible();

    // Add a bulk tag, then apply. The bulk panel's tag input is the last
    // "Add tag…" field (after each marker row's own tag input).
    const tagInputs = screen.getAllByPlaceholderText("Add tag…");
    await user.type(tagInputs[tagInputs.length - 1], "review{enter}");
    await user.click(screen.getByRole("button", { name: "Retag 1" }));

    await waitFor(() => {
      expect(updateMarker).toHaveBeenCalledWith(
        "marker-1",
        expect.objectContaining({ tags: expect.arrayContaining(["review"]) }),
      );
    });
  });

  it("restores a soft-deleted marker", async () => {
    const user = userEvent.setup();
    await openPanel();

    const restoreRow = screen.getByText("Sponsor read").closest("tr")!;
    await user.click(within(restoreRow as HTMLElement).getByRole("button", { name: "Restore" }));

    await waitFor(() => {
      expect(restoreMarker).toHaveBeenCalledWith("marker-9");
    });
  });
});

describe("MarkersPanel editor guards (CORE-2221)", () => {
  // The server rejects a Marker with no title, kind or tag, so New must not
  // send a blank draft.
  it("creates a new marker with a placeholder title the server accepts", async () => {
    const user = userEvent.setup();
    await openPanel();

    await user.click(screen.getByRole("button", { name: "New marker" }));

    await waitFor(() =>
      expect(createMarker).toHaveBeenCalledWith(
        "media-7f3a",
        expect.objectContaining({ title: "Untitled marker", startSeconds: 0 }),
      ),
    );
  });

  it("blocks Save and names the problem when a range ends before it starts", async () => {
    const user = userEvent.setup();
    await openPanel();

    const introRow = screen.getByDisplayValue("Opening titles").closest(".manage-section")!;
    const row = within(introRow as HTMLElement);
    const end = row.getByLabelText("End (s)");
    await user.clear(end);
    await user.type(end, "0");

    expect(row.getByText("End must be after start.")).toBeVisible();
    expect(end).toHaveAttribute("aria-invalid", "true");
    expect(row.getByRole("button", { name: "Save" })).toBeDisabled();

    await user.clear(end);
    await user.type(end, "40");
    expect(row.queryByText("End must be after start.")).not.toBeInTheDocument();
    expect(row.getByRole("button", { name: "Save" })).toBeEnabled();
  });

  it("reloads and counts failures when part of a bulk delete fails", async () => {
    vi.mocked(deleteMarker).mockImplementation(async (id) => {
      if (id === "marker-2") throw new Error("denied");
      return intro;
    });
    const user = userEvent.setup();
    await openPanel();

    await user.click(screen.getByRole("button", { name: "Select all (2)" }));
    vi.mocked(fetchMarkers).mockResolvedValue([recap]);
    await user.click(screen.getByRole("button", { name: "Delete 2" }));
    await user.click(
      within(screen.getByRole("alertdialog")).getByRole("button", { name: "Delete 2" }),
    );

    expect(await screen.findByText("1 of 2 markers could not be changed.")).toBeVisible();
    expect(deleteMarker).toHaveBeenCalledTimes(2);
    // The marker that did go is gone from the editor after the reload.
    await waitFor(() =>
      expect(screen.queryByDisplayValue("Opening titles")).not.toBeInTheDocument(),
    );
    expect(fetchMarkers).toHaveBeenCalledTimes(2);
  });

  it("shows a detector-authored kind it does not offer for authoring", async () => {
    vi.mocked(fetchMarkers).mockResolvedValue([
      { ...intro, id: "marker-ad", title: "Sponsor", segmentKind: "ad" },
    ]);
    const user = userEvent.setup();
    renderPanel();
    await screen.findByDisplayValue("Sponsor");

    const kind = screen.getByRole("combobox", { name: "Kind" });
    expect(kind).toHaveTextContent(/^ad/);
    kind.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("option", { name: "ad" })).toBeInTheDocument();
  });
});

describe("MarkersPanel unsaved edits (CORE-5036)", () => {
  it("reports an edited marker until it is put back", async () => {
    const user = userEvent.setup();
    const onDirtyChange = vi.fn();
    render(
      <I18nProvider>
        <MemoryRouter>
          <MarkersPanel mediaID="media-7f3a" onDirtyChange={onDirtyChange} />
        </MemoryRouter>
      </I18nProvider>,
    );
    const title = await screen.findByDisplayValue("Opening titles");
    await user.type(title, "x");
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    await user.type(title, "{Backspace}");
    expect(onDirtyChange).toHaveBeenLastCalledWith(false);

    // Tags queued for a bulk retag are unsaved until they are applied.
    await user.click(screen.getAllByRole("checkbox")[0]);
    const tagInputs = screen.getAllByPlaceholderText("Add tag…");
    await user.type(tagInputs[tagInputs.length - 1], "review{enter}");
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    await user.click(screen.getByRole("button", { name: "Retag 1" }));
    await waitFor(() => expect(onDirtyChange).toHaveBeenLastCalledWith(false));
    // The same tags in the other mode are a new edit.
    await user.click(screen.getByRole("button", { name: "Replace" }));
    expect(onDirtyChange).toHaveBeenLastCalledWith(true);
    await user.click(
      within(screen.getByRole("group", { name: "Retag mode" })).getByRole("button", {
        name: "Add",
      }),
    );
    expect(onDirtyChange).toHaveBeenLastCalledWith(false);
  });
});

describe("MarkersPanel recovery", () => {
  it("offers Try again when markers fail to load (CORE-0060)", async () => {
    vi.mocked(fetchMarkers).mockRejectedValueOnce(new Error("down"));
    const user = userEvent.setup();
    renderPanel();
    expect(await screen.findByText("Markers are unavailable right now.")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByDisplayValue("Opening titles")).toBeVisible();
    expect(screen.queryByText("Markers are unavailable right now.")).not.toBeInTheDocument();
  });
});

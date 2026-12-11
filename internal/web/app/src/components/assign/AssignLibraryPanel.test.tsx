import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { entitySearch, fetchEntity, setMediaOrdinal, setMediaRelation } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { AssignLibraryPanel } from "./AssignLibraryPanel";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  entitySearch: vi.fn(),
  fetchEntity: vi.fn(),
  setMediaOrdinal: vi.fn(),
  setMediaRelation: vi.fn(),
}));

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(entitySearch).mockResolvedValue([
    { id: "artist-1", title: "Radiohead", kind: "artist", libraryID: "lib" },
  ]);
  vi.mocked(fetchEntity).mockResolvedValue({
    relatedEntities: [
      { kind: "album", items: [{ id: "album-1", kind: "album", title: "The Bends" }] },
    ],
  } as never);
  vi.mocked(setMediaRelation).mockResolvedValue({ relation: "album-track" } as never);
  vi.mocked(setMediaOrdinal).mockResolvedValue(true);
});

describe("AssignLibraryPanel", () => {
  it("moves a track onto an existing album with its disc and track", async () => {
    const user = userEvent.setup();
    const onFinished = vi.fn();
    render(
      <I18nProvider>
        <AssignLibraryPanel
          items={[{ mediaID: "m1", title: "Fake Plastic Trees" }]}
          onFinished={onFinished}
        />
      </I18nProvider>,
    );
    await user.type(screen.getByLabelText("Search artists in the library"), "Radio");
    await user.click(screen.getByRole("button", { name: "Search" }));
    await user.click(await screen.findByRole("button", { name: "Radiohead" }));
    await user.click(await screen.findByRole("button", { name: "The Bends" }));
    await user.clear(screen.getByLabelText("Track"));
    await user.type(screen.getByLabelText("Track"), "7");
    await user.click(screen.getByRole("button", { name: "Move to The Bends" }));
    await waitFor(() => expect(onFinished).toHaveBeenCalled());
    expect(entitySearch).toHaveBeenCalledWith({ kind: "artist", query: "Radio", limit: 20 });
    expect(setMediaRelation).toHaveBeenCalledWith({
      mediaID: "m1",
      relation: "album-track",
      entityID: "album-1",
      sortOrder: 7,
    });
    expect(setMediaOrdinal).toHaveBeenCalledWith({ mediaID: "m1", sequence: "1", index: 7 });
  });

  it("pairs every selected file with its own slot", async () => {
    const user = userEvent.setup();
    render(
      <I18nProvider>
        <AssignLibraryPanel
          items={[
            { mediaID: "m1", title: "One", sequence: 1, index: 1 },
            { mediaID: "m2", title: "Two", sequence: 1, index: 2 },
          ]}
          onFinished={vi.fn()}
        />
      </I18nProvider>,
    );
    await user.type(screen.getByLabelText("Search artists in the library"), "Radio");
    await user.click(screen.getByRole("button", { name: "Search" }));
    await user.click(await screen.findByRole("button", { name: "Radiohead" }));
    await user.click(await screen.findByRole("button", { name: "The Bends" }));
    await user.click(screen.getByRole("button", { name: "Move to The Bends" }));
    await waitFor(() => expect(setMediaOrdinal).toHaveBeenCalledTimes(2));
    expect(setMediaOrdinal).toHaveBeenNthCalledWith(2, { mediaID: "m2", sequence: "1", index: 2 });
    expect(screen.getByRole("status")).toHaveTextContent("Moved 2 to The Bends.");
  });
});

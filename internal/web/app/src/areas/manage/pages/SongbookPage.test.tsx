import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  batchEditApply,
  batchEditPreview,
  fetchLibraries,
  fetchMediaFields,
  fetchMediaFiles,
} from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { SongbookPage } from "./SongbookPage";

vi.mock("@/areas/viewer/lib/libraryBrowse", () => ({
  DEFAULT_BROWSE_STATE: {},
  fetchLibraryItems: vi.fn(async () => ({
    total: 2,
    items: [
      { id: "m1", title: "Dancing Queen" },
      { id: "m2", title: "Abba" },
    ],
  })),
}));

vi.mock("@/lib/graphql", () => ({
  batchEditApply: vi.fn(),
  batchEditPreview: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchMediaFields: vi.fn(),
  fetchMediaFiles: vi.fn(),
}));

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(fetchLibraries).mockResolvedValue([
    { id: "lib", title: "Karaoke", pluginID: "karaoke" },
  ] as never);
  vi.mocked(fetchMediaFields).mockImplementation(async (id: string) =>
    id === "m1"
      ? [
          { name: "class", type: "text", value: "cdg" },
          { name: "artist", type: "text", value: "Abba" },
        ]
      : [{ name: "class", type: "text", value: "backing" }],
  );
  vi.mocked(fetchMediaFiles).mockImplementation(async (id: string) => [
    {
      mediaID: id,
      path:
        id === "m1"
          ? "/k/SC8125-03 - Abba - Dancing Queen.cdg"
          : "/k/SC8125-04 - Dancing Queen - Abba.mp3",
      contentFingerprint: "",
      versionLabel: "",
      partOrdinal: 0,
    },
  ]);
  vi.mocked(batchEditPreview).mockResolvedValue([]);
  vi.mocked(batchEditApply).mockResolvedValue([
    { mediaID: "m2", field: "artist", ok: true, error: "" },
  ]);
});

describe("SongbookPage", () => {
  it("flags songs without a .cdg and filters to them", async () => {
    render(
      <I18nProvider>
        <SongbookPage />
      </I18nProvider>,
    );
    await screen.findByLabelText(/for Dancing Queen/, { selector: "input" }).catch(() => null);
    await waitFor(() => expect(screen.getAllByText("No .cdg")).toHaveLength(1));
    await userEvent.click(screen.getByLabelText("Only songs missing a .cdg"));
    expect(screen.queryAllByRole("checkbox", { name: /Select Dancing Queen/ })).toHaveLength(0);
  });

  it("reads a pattern into a selected row, swaps, previews and saves the edits", async () => {
    render(
      <I18nProvider>
        <SongbookPage />
      </I18nProvider>,
    );
    const row = await screen.findByRole("checkbox", { name: "Select Abba" });
    await userEvent.click(row);
    await userEvent.click(screen.getByRole("button", { name: "Use pattern on selected" }));
    await userEvent.click(screen.getByRole("button", { name: "Swap artist and title" }));
    await userEvent.click(screen.getByRole("button", { name: "Preview edits" }));
    expect(batchEditPreview).toHaveBeenCalledWith(
      expect.arrayContaining([
        { mediaID: "m2", field: "brand", value: "SC" },
        { mediaID: "m2", field: "track", value: "04" },
        { mediaID: "m2", field: "artist", value: "Abba" },
      ]),
    );
    await userEvent.click(screen.getByRole("button", { name: "Save edits" }));
    expect(batchEditApply).toHaveBeenCalled();
    expect(await screen.findByRole("status")).toHaveTextContent("1 edit saved");
  });
});

import "@testing-library/jest-dom/vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  dismissUnmatched,
  fetchLibraries,
  fetchMediaFiles,
  fetchUnmatchedQueuePages,
  fetchUnmatchedRecords,
  fetchUnmatchedSuppressions,
  fixMatch,
  fixMatchCandidates,
  fixMatchPreview,
  identifyLookup,
  runHealthBulkOp,
} from "@/lib/graphql";
import type { UnmatchedItemInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { UnmatchedPage } from "./UnmatchedPage";

vi.mock("@/lib/graphql", () => ({
  fetchUnmatchedQueuePages: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchMediaFiles: vi.fn(),
  dismissUnmatched: vi.fn(),
  runHealthBulkOp: vi.fn(),
  fixMatch: vi.fn(),
  fixMatchCandidates: vi.fn(),
  fixMatchPreview: vi.fn(),
  identifyLookup: vi.fn(),
  fetchUnmatchedRecords: vi.fn(),
  fetchUnmatchedSuppressions: vi.fn(),
  createMediaFromUnmatched: vi.fn(),
  suppressUnmatched: vi.fn(),
  resetUnmatchedSuppression: vi.fn(),
}));

// Three items under one folder that tied between same-named entries, and one
// unrelated item that fell below the threshold.
const tied = (n: number): UnmatchedItemInfo => ({
  mediaID: `media-part-${n}`,
  libraryID: "lib-1",
  title: `Part ${n}`,
  pluginID: "filmtv",
  scraperID: "tmdb",
  confidence: 0.9,
  threshold: 0.75,
  candidateID: "",
  candidateTitle: "The Outsider",
  failureReason: "ambiguous",
});
const below: UnmatchedItemInfo = {
  mediaID: "media-thing",
  libraryID: "lib-1",
  title: "The Thing 2011",
  pluginID: "filmtv",
  scraperID: "tmdb",
  confidence: 0.52,
  threshold: 0.8,
  candidateID: "wrong",
  candidateTitle: "The Thing",
  failureReason: "below-threshold",
};

const queue = (items: UnmatchedItemInfo[], complete = true) => ({ items, complete });

const candidates = [
  {
    id: "outsider-2018",
    title: "The Outsider",
    year: 2018,
    pluginID: "filmtv",
    scraperID: "tmdb",
    confidence: 0.95,
    threshold: 0.75,
    scored: true,
  },
  {
    id: "outsider-2020",
    title: "The Outsider",
    year: 2020,
    pluginID: "filmtv",
    scraperID: "tmdb",
    confidence: 0.95,
    threshold: 0.75,
    scored: true,
  },
];

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([tied(1), below, tied(2), tied(3)]));
  vi.mocked(fetchLibraries).mockResolvedValue([
    {
      id: "lib-1",
      title: "TV",
      pluginID: "filmtv",
      previewClips: false,
      restricted: false,
      roots: [],
    },
    {
      id: "lib-2",
      title: "Films",
      pluginID: "filmtv",
      previewClips: false,
      restricted: false,
      roots: [],
    },
  ]);
  vi.mocked(fetchMediaFiles).mockImplementation(async (mediaID) => [
    {
      mediaID,
      path:
        mediaID === "media-thing"
          ? "/media/The Thing/The Thing 2011.mkv"
          : "/media/The Outsider (2020)/Disc 1/part.mkv",
      contentFingerprint: "",
      versionLabel: "",
      partOrdinal: 0,
    },
  ]);
  vi.mocked(dismissUnmatched).mockResolvedValue(true);
  vi.mocked(runHealthBulkOp).mockResolvedValue({ affected: 1 });
  vi.mocked(fixMatchCandidates).mockResolvedValue(candidates);
  vi.mocked(fixMatchPreview).mockResolvedValue([
    { field: "title", current: "Part 1", proposed: "The Outsider · 2020", changed: true },
    { field: "summary", current: "", proposed: "", changed: false },
  ]);
  vi.mocked(identifyLookup).mockResolvedValue({
    id: "tt-pasted",
    title: "The Outsider",
    year: 2020,
  });
  vi.mocked(fixMatch).mockResolvedValue({
    id: "media-part-1",
    title: "The Outsider",
    year: 2020,
    favorited: false,
  });
  vi.mocked(fetchUnmatchedRecords).mockResolvedValue([]);
  vi.mocked(fetchUnmatchedSuppressions).mockResolvedValue([]);
});

function renderPage() {
  return render(
    <MemoryRouter>
      <I18nProvider>
        <UnmatchedPage />
      </I18nProvider>
    </MemoryRouter>,
  );
}

async function openedOnGroup() {
  // The panel opens on the largest group, already searched with its folder.
  // The first render of a run is slow and the panel debounces its search.
  await screen.findAllByRole("button", { name: "Match all 3" }, { timeout: 3000 });
  await waitFor(() => expect(fixMatchCandidates).toHaveBeenCalled(), { timeout: 3000 });
}

function bestMatchButton(name: string) {
  return screen.getAllByRole("button", { name })[0];
}

// Every bulk write asks first; this answers the one confirmation dialog.
async function confirmWith(user: ReturnType<typeof userEvent.setup>, action: string | RegExp) {
  const dialog = await screen.findByRole("alertdialog");
  await user.click(within(dialog).getByRole("button", { name: action }));
  return dialog;
}

// The summary also lands in the screen-reader live region; this finds the visible copy.
async function findSummary(text: string | RegExp) {
  await screen.findAllByText(text);
  const visible = screen.getAllByText(text).find((node) => !node.classList.contains("sr-only"));
  if (!visible) throw new Error("no visible summary");
  return visible;
}

function liveRegion() {
  const region = screen.getAllByRole("status").find((node) => node.classList.contains("sr-only"));
  if (!region) throw new Error("no live region");
  return region;
}

describe("UnmatchedPage", () => {
  it("groups items, shows the best candidate first and collapses search and per-file disclosures", async () => {
    renderPage();
    await openedOnGroup();

    const outsiderRow = screen
      .getByRole("checkbox", { name: "Select The Outsider (2020)" })
      .closest("li")!;
    expect(within(outsiderRow).getByText("3")).toBeVisible();
    expect(within(outsiderRow).getByText("best: The Outsider")).toBeVisible();
    expect(within(outsiderRow).getByText("90%")).toBeVisible();

    expect(screen.getByText(/Several catalog entries fit this name equally well/)).toBeVisible();
    expect(
      screen.getByText("The folder says 2020, so entries from 2020 are suggested first."),
    ).toBeVisible();

    expect(screen.getByText("Best candidate")).toBeVisible();
    expect(screen.getByText("Other candidates")).toBeVisible();
    expect(screen.getByText("Not a catalog title?")).toBeVisible();
    expect(screen.getByRole("button", { name: "Ignore this folder" })).toBeVisible();
    expect(screen.queryByRole("button", { name: /Keep as personal/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Move to another/i })).not.toBeInTheDocument();

    const searchDetails = screen.getByText("Search the catalog").closest("details");
    const filesDetails = screen.getByText("Fix files one by one (3)").closest("details");
    expect(searchDetails).not.toHaveAttribute("open");
    expect(filesDetails).not.toHaveAttribute("open");
  });

  it("filters by library, drops rows missing libraryID, and names the rescan target", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([
        {
          ...below,
          mediaID: "m-tv",
          libraryID: "lib-1",
          candidateID: "c1",
          candidateTitle: "TV Show",
        },
        {
          ...below,
          mediaID: "m-film",
          libraryID: "lib-2",
          candidateID: "c2",
          candidateTitle: "Film Title",
        },
        {
          ...below,
          mediaID: "m-legacy",
          libraryID: undefined,
          candidateID: "c3",
          candidateTitle: "Legacy Row",
        },
      ]),
    );
    vi.mocked(fetchMediaFiles).mockImplementation(async (mediaID) => [
      {
        mediaID,
        path: `/media/${mediaID}/file.mkv`,
        contentFingerprint: "",
        versionLabel: "",
        partOrdinal: 0,
      },
    ]);

    renderPage();
    await screen.findByRole("button", { name: /m-tv/ });
    expect(screen.getByRole("button", { name: /m-film/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /m-legacy/ })).toBeInTheDocument();

    // Rescan is disabled when "All libraries" is selected.
    const rescanAll = screen.getByRole("button", { name: "Rescan library" });
    expect(rescanAll).toBeDisabled();

    // Select TV library.
    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "TV" }));

    expect(screen.getByRole("button", { name: /m-tv/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /m-legacy/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /m-film/ })).not.toBeInTheDocument();

    const rescanTV = screen.getByRole("button", { name: "Rescan TV" });
    expect(rescanTV).toBeEnabled();
    await user.click(rescanTV);
    await waitFor(() => expect(runHealthBulkOp).toHaveBeenCalledWith("rescanUnmatched", "lib-1"));
  });

  it("renames the hide-all button and shows the nothing-is-deleted sentence beside it", async () => {
    renderPage();
    await openedOnGroup();

    expect(screen.getByRole("button", { name: "Hide all from this list…" })).toBeVisible();
    expect(
      screen.getByText("Nothing is deleted. Files stay on disk and in the library."),
    ).toBeVisible();
  });

  it("searches with the folder's title and year and preselects the matching year", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    expect(fixMatchCandidates).toHaveBeenCalledWith(
      {
        mediaID: "media-part-1",
        pluginID: "filmtv",
        scraperID: "tmdb",
        query: "The Outsider",
        year: 2020,
      },
      expect.anything(),
    );
    await user.click(screen.getByText("Search the catalog"));
    expect(screen.getByLabelText("Search title")).toHaveValue("The Outsider");
    expect(screen.getByLabelText("Year")).toHaveValue("2020");
    expect(screen.getByLabelText("Year")).toHaveAttribute("placeholder", "YYYY");
    expect(
      await screen.findByRole("heading", { name: /The Outsider \(2020\) · tmdb/ }),
    ).toBeVisible();
  });

  it("matches every item in the group, shows progress and summary with Show failures and no Undo", async () => {
    const user = userEvent.setup();
    let releaseFirst: () => void = () => {};
    vi.mocked(fixMatch).mockImplementation(({ mediaID }) => {
      if (mediaID === "media-part-1") {
        return new Promise((resolve) => {
          releaseFirst = () =>
            resolve({ id: mediaID, title: "The Outsider", year: 2020, favorited: false });
        });
      }
      if (mediaID === "media-part-2") return Promise.reject(new Error("refused"));
      return Promise.resolve({ id: mediaID, title: "The Outsider", year: 2020, favorited: false });
    });
    renderPage();
    await openedOnGroup();
    await screen.findByText("Best candidate");

    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([below, tied(2)]));
    await user.click(bestMatchButton("Match all 3"));
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText("3 files will be matched to The Outsider (2020)."),
    ).toBeVisible();
    expect(fixMatch).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Match all 3" }));

    const progressbar = await screen.findByRole("progressbar");
    expect(progressbar).toHaveAttribute("aria-valuemax", "3");
    expect(progressbar).toHaveAttribute("aria-valuenow", "0");
    expect(screen.getByText("Matching 0 of 3…")).toBeVisible();
    // Stop sits beside the track, not inside the progressbar.
    expect(within(progressbar).queryByRole("button")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Stop" })).toBeVisible();

    releaseFirst();

    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(3));
    for (const n of [1, 2, 3]) {
      expect(fixMatch).toHaveBeenCalledWith(
        {
          mediaID: `media-part-${n}`,
          pluginID: "filmtv",
          scraperID: "tmdb",
          candidateID: "outsider-2020",
        },
        undefined,
      );
    }

    expect(await findSummary("2 files matched to The Outsider (2020) (1 failed).")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Undo" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show failures" }));
    expect(screen.getByText(/Part 2/)).toBeVisible();
    expect(screen.getByText(/: refused/)).toBeVisible();
    expect(fetchUnmatchedQueuePages).toHaveBeenCalledTimes(2);
  });

  it("expands inline Preview and fetches field diffs without writing, and fetches a pasted ID", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(await screen.findByText("3 files → The Outsider (2020)")).toBeVisible();
    expect(await screen.findByText("The Outsider · 2020")).toBeVisible();
    expect(fixMatchPreview).toHaveBeenCalledWith({
      mediaID: "media-part-1",
      pluginID: "filmtv",
      scraperID: "tmdb",
      candidateID: "outsider-2020",
    });
    expect(fixMatch).not.toHaveBeenCalled();

    await user.click(screen.getByText("Search the catalog"));
    await user.type(screen.getByLabelText("Paste a provider ID"), "tt-pasted");
    await user.click(screen.getByRole("button", { name: "Fetch by ID" }));
    expect(identifyLookup).toHaveBeenCalledWith({
      mediaID: "media-part-1",
      pluginID: "filmtv",
      scraperID: "tmdb",
      candidateID: "tt-pasted",
    });
    expect(await screen.findAllByText("Not scored")).not.toHaveLength(0);
    // A new candidate drops the old preview.
    expect(screen.queryByText("The Outsider · 2020")).not.toBeInTheDocument();
  });

  it("switching groups never carries a selection across and omits Other candidates when absent", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    // The search finds only the pipeline's own candidate, which lends it a year.
    vi.mocked(fixMatchCandidates).mockResolvedValue([
      { ...candidates[0], id: "wrong", title: "The Thing", year: 1982 },
    ]);
    await user.click(screen.getByRole("button", { name: /The Thing/ }));
    await screen.findAllByRole("button", { name: "Apply + pin" });
    const apply = bestMatchButton("Apply + pin");
    await waitFor(() =>
      expect(fixMatchCandidates).toHaveBeenLastCalledWith(
        {
          mediaID: "media-thing",
          pluginID: "filmtv",
          scraperID: "tmdb",
          query: "The Thing",
        },
        expect.anything(),
      ),
    );
    await screen.findAllByText(/1982/);
    expect(screen.queryByText("Other candidates")).not.toBeInTheDocument();
    await user.click(apply);
    await waitFor(() =>
      expect(fixMatch).toHaveBeenCalledWith(
        {
          mediaID: "media-thing",
          pluginID: "filmtv",
          scraperID: "tmdb",
          candidateID: "wrong",
        },
        undefined,
      ),
    );
    expect(fixMatch).toHaveBeenCalledTimes(1);
  });

  it("keeps the pipeline's candidate as best and lists search results under Other candidates", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    vi.mocked(fixMatchCandidates).mockResolvedValue([
      { ...candidates[0], id: "thing-1982", title: "The Thing", year: 1982 },
    ]);
    await user.click(screen.getByRole("button", { name: /The Thing/ }));
    expect(await screen.findByText("Other candidates")).toBeVisible();
    const thingRow = screen.getByRole("checkbox", { name: "Select The Thing" }).closest("li")!;
    expect(within(thingRow).getByText("best: The Thing")).toBeVisible();
    await user.click(bestMatchButton("Apply + pin"));
    await waitFor(() =>
      expect(fixMatch).toHaveBeenCalledWith(
        expect.objectContaining({ candidateID: "wrong" }),
        undefined,
      ),
    );
  });

  it("shows the path and links to Rename and Libraries inside the per-file disclosure", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByText("Fix files one by one (3)"));
    expect(screen.getByText("/media/The Outsider (2020)/Disc 1/part.mkv")).toBeVisible();
    expect(screen.getByRole("link", { name: "Open Rename" })).toHaveAttribute(
      "href",
      "/manage/rename",
    );
    expect(screen.getByRole("link", { name: "Open Libraries" })).toHaveAttribute(
      "href",
      "/manage/libraries",
    );
  });

  it("selects the entry for the year that was searched, not the folder's", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByText("Search the catalog"));
    const year = screen.getByLabelText("Year");
    await user.clear(year);
    await user.type(year, "2018");
    await user.click(screen.getByRole("button", { name: "Search" }));

    expect(
      await screen.findByRole("heading", { name: /The Outsider \(2018\) · tmdb/ }),
    ).toBeVisible();
    const others = screen.getByText("Other candidates").parentElement!;
    expect(within(others).getByText("(2020)")).toBeVisible();
  });

  it("drops a preview that arrives after the selection changed", async () => {
    const user = userEvent.setup();
    let release: (value: Awaited<ReturnType<typeof fixMatchPreview>>) => void = () => {};
    vi.mocked(fixMatchPreview).mockReturnValueOnce(
      new Promise((resolve) => {
        release = resolve;
      }),
    );
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByRole("button", { name: "Preview" }));
    await user.click(screen.getByText("Search the catalog"));
    const year = screen.getByLabelText("Year");
    await user.clear(year);
    await user.type(year, "2018");
    await user.click(screen.getByRole("button", { name: "Search" }));
    await screen.findByRole("heading", { name: /The Outsider \(2018\)/ });
    release([{ field: "title", current: "Part 1", proposed: "Stale preview", changed: true }]);
    await waitFor(() => expect(fixMatchPreview).toHaveBeenCalledTimes(1));
    expect(screen.queryByText("Stale preview")).not.toBeInTheDocument();
  });

  it("locks the group list while a batch writes", async () => {
    const user = userEvent.setup();
    let finish: () => void = () => {};
    vi.mocked(fixMatch).mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = () =>
            resolve({ id: "media-part-1", title: "The Outsider", year: 2020, favorited: false });
        }),
    );
    renderPage();
    await openedOnGroup();

    await user.click(bestMatchButton("Match all 3"));
    await confirmWith(user, "Match all 3");
    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(1));
    // Rows stay focusable during a batch; they only refuse to act.
    const thingRow = screen.getByRole("button", { name: /The Thing/ });
    expect(thingRow).toBeEnabled();
    expect(thingRow).toHaveAttribute("aria-disabled", "true");
    await user.click(thingRow);
    expect(thingRow).not.toHaveAttribute("aria-current");
    expect(screen.getByRole("button", { name: "Hide all from this list…" })).toBeDisabled();
    vi.mocked(fixMatch).mockResolvedValue({
      id: "media-part-2",
      title: "The Outsider",
      year: 2020,
      favorited: false,
    });
    finish();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /The Thing/ })).not.toHaveAttribute(
        "aria-disabled",
      ),
    );
  });

  it("keeps the panel locked until the reload after a batch", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    let reload: (value: ReturnType<typeof queue>) => void = () => {};
    vi.mocked(fetchUnmatchedQueuePages).mockReturnValueOnce(
      new Promise((resolve) => {
        reload = resolve;
      }),
    );
    await user.click(bestMatchButton("Match all 3"));
    await confirmWith(user, "Match all 3");
    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(3));
    await waitFor(() => expect(fetchUnmatchedQueuePages).toHaveBeenCalledTimes(2));
    expect(bestMatchButton("Match all 3")).toBeDisabled();
    expect(screen.getByRole("button", { name: "Ignore this folder" })).toBeDisabled();
    reload(queue([below]));
    await screen.findByRole("button", { name: "Apply + pin" });
    expect(fixMatch).toHaveBeenCalledTimes(3);
  });

  it("searches the folder's title ahead of the failed catalog guess", async () => {
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([{ ...below, candidateTitle: "The Arrival" }]),
    );
    vi.mocked(fetchMediaFiles).mockResolvedValue([
      {
        mediaID: "media-thing",
        path: "/media/Arrival (2016)/file.mkv",
        contentFingerprint: "",
        versionLabel: "",
        partOrdinal: 0,
      },
    ]);
    renderPage();
    await waitFor(() =>
      expect(fixMatchCandidates).toHaveBeenCalledWith(
        {
          mediaID: "media-thing",
          pluginID: "filmtv",
          scraperID: "tmdb",
          query: "Arrival",
          year: 2016,
        },
        expect.anything(),
      ),
    );
  });

  it("drops the stale rows when the reload after a batch fails", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    vi.mocked(fetchUnmatchedQueuePages).mockRejectedValueOnce(new Error("offline"));
    await user.click(bestMatchButton("Match all 3"));
    await confirmWith(user, "Match all 3");
    await screen.findByText("Could not load unmatched records.");
    expect(screen.queryByRole("button", { name: "Match all 3" })).not.toBeInTheDocument();
    expect(fixMatch).toHaveBeenCalledTimes(3);
  });

  it("looks up the opened group's path ahead of the others", async () => {
    const user = userEvent.setup();
    const many = Array.from({ length: 12 }, (_, n) => ({
      ...below,
      mediaID: `media-${n}`,
      candidateID: `guess-${n}`,
      candidateTitle: `Guess ${n}`,
    }));
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue(many));
    const pending = new Map<string, () => void>();
    vi.mocked(fetchMediaFiles).mockImplementation(
      (mediaID) =>
        new Promise((resolve) => {
          pending.set(mediaID, () =>
            resolve([
              {
                mediaID,
                path: `/media/${mediaID}/file.mkv`,
                contentFingerprint: "",
                versionLabel: "",
                partOrdinal: 0,
              },
            ]),
          );
        }),
    );
    renderPage();
    await waitFor(() => expect(fetchMediaFiles).toHaveBeenCalledTimes(4));
    await user.click(screen.getByRole("button", { name: /Guess 11/ }));
    pending.get("media-1")?.();
    await waitFor(() => expect(fetchMediaFiles).toHaveBeenCalledTimes(5));
    expect(fetchMediaFiles).toHaveBeenLastCalledWith("media-11");
  });

  it("reloads the queue after a rescan", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "TV" }));

    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([below]));
    await user.click(screen.getByRole("button", { name: "Rescan TV" }));
    await waitFor(() => expect(runHealthBulkOp).toHaveBeenCalledWith("rescanUnmatched", "lib-1"));
    await screen.findAllByRole("button", { name: "Apply + pin" });
    expect(screen.queryByRole("button", { name: "Match all 3" })).not.toBeInTheDocument();
  });

  it("locks the panel while a rescan runs", async () => {
    const user = userEvent.setup();
    let done: () => void = () => {};
    vi.mocked(runHealthBulkOp).mockReturnValueOnce(
      new Promise((resolve) => {
        done = () => resolve({ affected: 0 });
      }),
    );
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByRole("combobox", { name: "Library" }));
    await user.click(await screen.findByRole("option", { name: "TV" }));
    await user.click(screen.getByRole("button", { name: "Rescan TV" }));
    expect(bestMatchButton("Match all 3")).toBeDisabled();
    done();
    await waitFor(() => expect(bestMatchButton("Match all 3")).toBeEnabled());
  });

  it("explains instead of searching for a source with no catalog", async () => {
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([{ ...below, scraperID: "manual", candidateID: "", candidateTitle: "" }]),
    );
    renderPage();
    expect(await screen.findByText(/This source has no catalog to search/)).toBeVisible();
    expect(screen.queryByLabelText("Search title")).not.toBeInTheDocument();
    expect(fixMatchCandidates).not.toHaveBeenCalled();
    expect(screen.queryByText("Search the catalog")).not.toBeInTheDocument();
  });

  it("says when the queue holds more rows than one load reads", async () => {
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([tied(1), below], false));
    renderPage();
    expect(
      await screen.findByText("Showing the first 2 items. Fix or hide some to see the rest."),
    ).toBeVisible();
  });

  it("hides one item from the per-file disclosure, or ignores the whole folder after a confirm", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByText("Fix files one by one (3)"));
    await user.click(screen.getByRole("button", { name: "Hide: Part 2" }));
    expect(dismissUnmatched).toHaveBeenCalledWith("media-part-2");

    await user.click(await screen.findByRole("button", { name: "Ignore this folder" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/nothing is deleted/)).toBeVisible();
    expect(dismissUnmatched).toHaveBeenCalledTimes(1);
    await user.click(within(dialog).getByRole("button", { name: "Hide all 3" }));
    await waitFor(() => expect(dismissUnmatched).toHaveBeenCalledTimes(4));
  });

  it("reloads the queue from the server when Hide all from this list partially fails", async () => {
    const user = userEvent.setup();
    vi.mocked(dismissUnmatched).mockImplementation(async (mediaID) => {
      if (mediaID === "media-thing") throw new Error("refused");
      return true;
    });
    renderPage();
    await openedOnGroup();

    await user.click(screen.getByRole("button", { name: "Hide all from this list…" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/4 items/)).toBeVisible();
    expect(within(dialog).getByRole("button", { name: "Hide all 4" })).not.toHaveClass(
      "bg-destructive",
    );
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([below]));
    await user.click(within(dialog).getByRole("button", { name: "Hide all 4" }));

    await waitFor(() => expect(dismissUnmatched).toHaveBeenCalledTimes(4));
    expect(await screen.findByText("Could not load unmatched records.")).toBeVisible();
    await waitFor(() =>
      expect(
        screen.queryByRole("checkbox", { name: "Select The Outsider (2020)" }),
      ).not.toBeInTheDocument(),
    );
    await screen.findAllByRole("button", { name: "Apply + pin" });
    expect(bestMatchButton("Apply + pin")).toBeInTheDocument();
  });

  it("filters by search and reason chips with counts, and sorts groups", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([
        {
          mediaID: "m-near-1",
          title: "Office S01E01",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.64,
          threshold: 0.75,
          candidateID: "office-us",
          candidateTitle: "The Office (2005)",
          failureReason: "below-threshold",
        },
        {
          mediaID: "m-near-2",
          title: "Office S01E02",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.64,
          threshold: 0.75,
          candidateID: "office-us",
          candidateTitle: "The Office (2005)",
          failureReason: "below-threshold",
        },
        {
          mediaID: "m-none",
          title: "Yellowstone S01E01",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0,
          threshold: 0.75,
          candidateID: "",
          candidateTitle: "",
          failureReason: "no-candidates",
        },
        {
          mediaID: "m-amb",
          title: "Traitors S01E01",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.9,
          threshold: 0.75,
          candidateID: "traitors-uk",
          candidateTitle: "The Traitors",
          failureReason: "ambiguous",
        },
      ]),
    );
    vi.mocked(fetchMediaFiles).mockImplementation(async (mediaID) => {
      const folder =
        mediaID === "m-none"
          ? "Yellowstone (2018)"
          : mediaID === "m-amb"
            ? "The Traitors (UK)"
            : "The Office (US)";
      return [
        {
          mediaID,
          path: `/tv/${folder}/ep.mkv`,
          contentFingerprint: "",
          versionLabel: "",
          partOrdinal: 0,
        },
      ];
    });

    renderPage();
    await screen.findByRole("button", { name: "All 3" });
    expect(screen.getByRole("button", { name: "Just under 75% · 1" })).toBeVisible();
    expect(screen.getByRole("button", { name: "No result · 1" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Ambiguous · 1" })).toBeVisible();

    // Filter by chip.
    await user.click(screen.getByRole("button", { name: "No result · 1" }));
    expect(screen.getByRole("button", { name: /Yellowstone \(2018\)/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /The Office \(US\)/ })).not.toBeInTheDocument();

    // Back to All and search by folder / candidate.
    await user.click(screen.getByRole("button", { name: "All 3" }));
    const search = screen.getByPlaceholderText("Search names or folders");
    await user.type(search, "Traitors");
    expect(screen.getByRole("button", { name: /The Traitors \(UK\)/ })).toBeVisible();
    expect(screen.queryByRole("button", { name: /The Office \(US\)/ })).not.toBeInTheDocument();

    await user.clear(search);
    // Sort by Name -> The Office (US), The Traitors (UK), Yellowstone (2018)
    await user.click(screen.getByRole("combobox", { name: /Sort/ }));
    await user.click(await screen.findByRole("option", { name: "Name" }));
    const rows = screen
      .getAllByRole("button", { name: /The Office|The Traitors|Yellowstone/ })
      .map((el) => el.textContent ?? "");
    expect(rows[0]).toContain("The Office (US)");
    expect(rows[1]).toContain("The Traitors (UK)");
    expect(rows[2]).toContain("Yellowstone (2018)");
  });

  it("supports multi-select bulk Match best and Hide after a confirm, matching only groups with a best candidate", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([
        {
          mediaID: "m-a1",
          title: "Office 1",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.64,
          threshold: 0.75,
          candidateID: "cand-office",
          candidateTitle: "The Office (2005)",
          failureReason: "below-threshold",
        },
        {
          mediaID: "m-a2",
          title: "Office 2",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.64,
          threshold: 0.75,
          candidateID: "cand-office",
          candidateTitle: "The Office (2005)",
          failureReason: "below-threshold",
        },
        {
          mediaID: "m-b1",
          title: "Dogs 1",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0.49,
          threshold: 0.75,
          candidateID: "cand-dogs",
          candidateTitle: "Dogs Behaving (Very) Badly (2019)",
          failureReason: "below-threshold",
        },
        {
          mediaID: "m-none",
          title: "No Cand",
          pluginID: "filmtv",
          scraperID: "tmdb",
          confidence: 0,
          threshold: 0.75,
          candidateID: "",
          candidateTitle: "",
          failureReason: "no-candidates",
        },
      ]),
    );
    vi.mocked(fetchMediaFiles).mockImplementation(async (mediaID) => [
      {
        mediaID,
        path: `/tv/${mediaID}/file.mkv`,
        contentFingerprint: "",
        versionLabel: "",
        partOrdinal: 0,
      },
    ]);

    renderPage();
    await screen.findByRole("checkbox", { name: "Select m-a1" });

    // Select group with candidate (2 files) + group without candidate (1 file).
    await user.click(screen.getByRole("checkbox", { name: "Select m-a1" }));
    await user.click(screen.getByRole("checkbox", { name: "Select m-none" }));
    expect(screen.getByText("2 groups · 3 files")).toBeVisible();
    // Only 2 files have a candidateID.
    expect(screen.getByRole("button", { name: "Match best (2)" })).toBeEnabled();

    // Uncheck no-candidate group and check the second candidate-bearing group (1 file).
    await user.click(screen.getByRole("checkbox", { name: "Select m-none" }));
    await user.click(screen.getByRole("checkbox", { name: "Select m-b1" }));
    expect(screen.getByText("2 groups · 3 files")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Match best (3)" }));
    const matchDialog = await screen.findByRole("alertdialog");
    expect(
      within(matchDialog).getByText(
        "3 files in 2 groups will each be matched to their group’s best candidate.",
      ),
    ).toBeVisible();
    await user.click(within(matchDialog).getByRole("button", { name: "Match best (3)" }));
    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(3));
    expect(fixMatch).toHaveBeenCalledWith(
      {
        mediaID: "m-a1",
        pluginID: "filmtv",
        scraperID: "tmdb",
        candidateID: "cand-office",
      },
      undefined,
    );
    expect(fixMatch).toHaveBeenCalledWith(
      {
        mediaID: "m-b1",
        pluginID: "filmtv",
        scraperID: "tmdb",
        candidateID: "cand-dogs",
      },
      undefined,
    );
    expect(
      await findSummary(/2 files matched to The Office \(2005\).*1 file matched to Dogs/),
    ).toBeVisible();

    // Bulk Hide.
    await user.click(screen.getByRole("checkbox", { name: "Select m-none" }));
    await user.click(screen.getByRole("button", { name: "Hide" }));
    let hideDialog = await screen.findByRole("alertdialog");
    expect(within(hideDialog).getByText(/1 file in 1 group will leave this list/)).toBeVisible();
    expect(within(hideDialog).getByText(/Nothing is deleted/)).toBeVisible();
    await user.click(within(hideDialog).getByRole("button", { name: "Cancel" }));
    expect(dismissUnmatched).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Hide" }));
    hideDialog = await screen.findByRole("alertdialog");
    await user.click(within(hideDialog).getByRole("button", { name: "Hide all 1" }));
    await waitFor(() => expect(dismissUnmatched).toHaveBeenCalledWith("m-none"));
  });

  it("always shows select-all, which goes indeterminate and selects or clears every visible group", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();

    const selectAll = screen.getByRole("checkbox", { name: "Select all groups" });
    expect(selectAll).not.toBeChecked();
    expect(screen.queryByRole("button", { name: /Match best/ })).not.toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: "Select The Thing" }));
    expect(selectAll).toHaveAttribute("aria-checked", "mixed");
    expect(screen.getByRole("button", { name: /Match best/ })).toBeVisible();

    await user.click(selectAll);
    expect(selectAll).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select The Outsider (2020)" })).toBeChecked();
    expect(screen.getByText("2 groups · 4 files")).toBeVisible();

    await user.click(selectAll);
    expect(selectAll).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select The Thing" })).not.toBeChecked();
    expect(screen.queryByRole("button", { name: /Match best/ })).not.toBeInTheDocument();
  });

  it("reports a stopped batch with its progress and no success tone, in an always-mounted live region", async () => {
    const user = userEvent.setup();
    let failFirst: () => void = () => {};
    vi.mocked(fixMatch).mockImplementation(
      () =>
        new Promise((_, reject) => {
          failFirst = () => reject(new Error("refused"));
        }),
    );
    renderPage();
    await openedOnGroup();
    const region = liveRegion();
    expect(region).toBeEmptyDOMElement();

    await user.click(bestMatchButton("Match all 3"));
    await confirmWith(user, "Match all 3");
    await user.click(await screen.findByRole("button", { name: "Stop" }));
    failFirst();

    await waitFor(() =>
      expect(region).toHaveTextContent("Matching stopped. Files matched: 0 of 3."),
    );
    expect(liveRegion()).toBe(region);
    expect(fixMatch).toHaveBeenCalledTimes(1);
    const summary = screen
      .getAllByText(/Matching stopped\. Files matched: 0 of 3\./)
      .find((node) => !node.classList.contains("sr-only"))!
      .closest("[data-tone]")!;
    expect(summary).toHaveAttribute("data-tone", "warning");
    expect(summary).not.toHaveAttribute("role");
  });

  it("names the generic just-under chip when near groups do not share a threshold", async () => {
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([
        { ...below, mediaID: "m-1", candidateID: "c-1", confidence: 0.7, threshold: 0.75 },
        { ...below, mediaID: "m-2", candidateID: "c-2", confidence: 0.55, threshold: 0.6 },
      ]),
    );
    renderPage();
    expect(await screen.findByRole("button", { name: "Just under threshold · 2" })).toBeVisible();
  });

  it("waits for the panel's search before Enter matches a group with no pipeline candidate", async () => {
    const user = userEvent.setup();
    let answer: (value: typeof candidates) => void = () => {};
    vi.mocked(fixMatchCandidates).mockReturnValue(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    renderPage();
    const row = await screen.findByRole("button", { name: /The Outsider \(2020\)/ });
    await waitFor(() => expect(fixMatchCandidates).toHaveBeenCalled());
    act(() => row.focus());

    await user.keyboard("{Enter}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    await act(async () => answer(candidates));
    await screen.findByRole("heading", { name: /The Outsider \(2020\)/ });
    act(() => row.focus());
    await user.keyboard("{Enter}");
    const dialog = await screen.findByRole("alertdialog");
    expect(
      within(dialog).getByText("3 files will be matched to The Outsider (2020)."),
    ).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Match all 3" }));
    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(3));
    expect(fixMatch).toHaveBeenCalledWith(
      expect.objectContaining({ candidateID: "outsider-2020" }),
      undefined,
    );
  });

  it("supports j/k, ArrowDown/ArrowUp, x, and Enter keyboard navigation and ignores input keys", async () => {
    const user = userEvent.setup();
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(
      queue([
        { ...below, mediaID: "m-1", candidateID: "c-1", candidateTitle: "First" },
        { ...below, mediaID: "m-2", candidateID: "c-2", candidateTitle: "Second" },
        { ...below, mediaID: "m-3", candidateID: "c-3", candidateTitle: "Third" },
      ]),
    );
    vi.mocked(fetchMediaFiles).mockImplementation(async (mediaID) => [
      {
        mediaID,
        path: `/tv/${mediaID}/file.mkv`,
        contentFingerprint: "",
        versionLabel: "",
        partOrdinal: 0,
      },
    ]);

    renderPage();
    await screen.findByRole("button", { name: /m-1/ });
    expect(screen.getByText(/move/)).toBeInTheDocument();

    // Typing j/x inside search input must be ignored by list shortcuts.
    const search = screen.getByPlaceholderText("Search names or folders");
    await user.click(search);
    await user.keyboard("jx");
    expect(search).toHaveValue("jx");
    expect(screen.queryByText(/groups ·/)).not.toBeInTheDocument();
    await user.clear(search);

    const firstRow = await screen.findByRole("button", { name: /m-1/ });
    const secondRow = screen.getByRole("button", { name: /m-2/ });
    const thirdRow = screen.getByRole("button", { name: /m-3/ });

    // Click the first row in the list, press j twice, toggle with x, then match with Enter.
    await user.click(firstRow);
    await user.keyboard("j");
    expect(secondRow).toHaveFocus();
    await user.keyboard("j");
    expect(thirdRow).toHaveFocus();

    await user.keyboard("{ArrowUp}");
    expect(secondRow).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(thirdRow).toHaveFocus();

    await user.keyboard("x");
    expect(screen.getByRole("checkbox", { name: "Select m-3" })).toBeChecked();

    await waitFor(() =>
      expect(fixMatchCandidates).toHaveBeenLastCalledWith(
        expect.objectContaining({ mediaID: "m-3" }),
        expect.anything(),
      ),
    );
    // Enter on a checkbox toggles it and never matches.
    const firstBox = screen.getByRole("checkbox", { name: "Select m-1" });
    act(() => firstBox.focus());
    await user.keyboard("{Enter}");
    expect(firstBox).toBeChecked();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    // x acts on the row that has focus, not the open group.
    await user.keyboard("x");
    expect(firstBox).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Select m-3" })).toBeChecked();

    // Enter on a focused row matches that row's group to its pipeline candidate, after a confirm.
    act(() => thirdRow.focus());
    await user.keyboard("{Enter}");
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText("1 file will be matched to Third.")).toBeVisible();
    expect(fixMatch).not.toHaveBeenCalled();
    await user.click(within(dialog).getByRole("button", { name: "Apply + pin" }));
    await waitFor(() => expect(fixMatch).toHaveBeenCalledTimes(1));
    expect(fixMatch).toHaveBeenCalledWith(
      {
        mediaID: "m-3",
        pluginID: "filmtv",
        scraperID: "tmdb",
        candidateID: "c-3",
      },
      undefined,
    );
  });

  it("ignores Shift chords in the list", async () => {
    const user = userEvent.setup();
    renderPage();
    await openedOnGroup();
    const row = screen.getByRole("button", { name: /The Thing/ });
    act(() => row.focus());
    await user.keyboard("{Shift>}x{/Shift}");
    expect(screen.getByRole("checkbox", { name: "Select The Thing" })).not.toBeChecked();
  });

  it("shows the empty state", async () => {
    vi.mocked(fetchUnmatchedQueuePages).mockResolvedValue(queue([]));
    renderPage();
    expect(await screen.findByText("No unmatched records.")).toBeVisible();
  });
});

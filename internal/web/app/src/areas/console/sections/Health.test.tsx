import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchLibraries, fetchLibraryHealth } from "@/lib/graphql";
import type { LibraryHealthInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { Health } from "./Health";

vi.mock("@/lib/graphql", () => ({
  fetchDuplicateGroups: vi.fn(),
  fetchHealthDrilldown: vi.fn(),
  fetchLibraries: vi.fn(),
  fetchLibraryHealth: vi.fn(),
  runHealthBulkOp: vi.fn(),
  runHealthBulkOpSelected: vi.fn(),
}));

function renderHealth(rows: LibraryHealthInfo[]) {
  vi.mocked(fetchLibraryHealth).mockResolvedValue(rows);
  return render(
    <I18nProvider>
      <MemoryRouter>
        <Health />
      </MemoryRouter>
    </I18nProvider>,
  );
}

vi.mock("./AudiobookHealth", () => ({
  AUDIOBOOK_PLUGIN_ID: "audiobook",
  AudiobookHealth: () => <div>audiobook-checks</div>,
}));

beforeEach(() => {
  vi.mocked(fetchLibraries).mockResolvedValue([]);
});

describe("Audiobook checks", () => {
  const library = (pluginID: string) =>
    ({ id: pluginID, title: pluginID, pluginID }) as Awaited<
      ReturnType<typeof fetchLibraries>
    >[number];

  it("show when a Library uses the audiobook plugin", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([library("filmtv"), library("audiobook")]);
    renderHealth([]);
    expect(await screen.findByText("audiobook-checks")).toBeInTheDocument();
  });

  it("stay out without one", async () => {
    vi.mocked(fetchLibraries).mockResolvedValue([library("filmtv")]);
    renderHealth([]);
    expect(await screen.findByText("Library health")).toBeInTheDocument();
    await waitFor(() => expect(fetchLibraries).toHaveBeenCalled());
    expect(screen.queryByText("audiobook-checks")).toBeNull();
  });
});

async function libraryRow(title: string): Promise<HTMLElement> {
  const cell = await screen.findByText(title);
  const row = cell.closest("tr");
  if (!row) throw new Error(`no table row for ${title}`);
  return row;
}

// CORE-2340, CORE-2383: counts follow the Library's plugin. The server omits a
// dimension that does not apply; the dashboard shows it as not applicable and
// offers no remediation for it. CORE-4061: a Library with none of the scraper
// dimensions gets one spanning note; any other not-applicable cell is a dash
// announced as "Not applicable".
describe("Console Library health dimensions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("spans one note across the scraper dimensions of a Library no plugin identifies", async () => {
    renderHealth([
      {
        libraryID: "library-plain",
        title: "Home videos",
        counts: { broken: 1, duplicate: 0, "no-scraper": 3 },
      },
    ]);
    const row = await libraryRow("Home videos");
    const note = within(row).getByText(
      "No plugin identifies this library, so these checks do not apply",
    );
    expect(note.closest("td")).toHaveAttribute("colspan", "3");
    expect(within(row).getAllByRole("cell")).toHaveLength(5);
    expect(within(row).queryByText("No plugin identifies this library")).not.toBeInTheDocument();
    expect(within(row).queryByText("Not applicable")).not.toBeInTheDocument();
    expect(screen.queryByText(/^Not applicable:/)).not.toBeInTheDocument();
    // The real counts and their remediation stay.
    expect(within(row).getByRole("button", { name: "Broken: 1" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Trash broken" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "No scraper: 3" })).toBeInTheDocument();
    expect(within(row).queryByRole("link", { name: "Fix match" })).not.toBeInTheDocument();
    expect(within(row).queryByRole("button", { name: "Rescan unmatched" })).not.toBeInTheDocument();
    expect(
      within(row).queryByRole("button", { name: "Rescrape failures" }),
    ).not.toBeInTheDocument();
    expect(
      within(row).queryByRole("button", { name: "Fetch missing artwork" }),
    ).not.toBeInTheDocument();
  });

  it("offers every remediation when the plugin auto-identifies", async () => {
    renderHealth([
      {
        libraryID: "library-scraped",
        title: "Films",
        counts: {
          unmatched: 2,
          broken: 0,
          "scrape-failure": 1,
          "missing-artwork": 4,
          duplicate: 0,
        },
      },
    ]);
    const row = await libraryRow("Films");
    expect(within(row).queryByText("No plugin identifies this library")).not.toBeInTheDocument();
    // No scraper does not apply: a dash with an accessible label, and one legend.
    const dash = within(row).getByText("Not applicable");
    expect(dash).toHaveClass("sr-only");
    expect(dash.closest("td")).toHaveClass("is-not-applicable");
    expect(within(row).getAllByText("—")).toHaveLength(1);
    expect(
      screen.getByText("Not applicable: the library's plugin does not run this check"),
    ).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "Fix match" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Rescan unmatched" })).toBeEnabled();
    expect(within(row).getByRole("button", { name: "Rescrape failures" })).toBeEnabled();
    expect(within(row).getByRole("button", { name: "Fetch missing artwork" })).toBeEnabled();
  });

  it("disables rescans with a reason when the plugin is searchable but never auto-identifies", async () => {
    renderHealth([
      {
        libraryID: "library-manual",
        title: "Tapes",
        counts: { unmatched: 2, broken: 0, "missing-artwork": 0, duplicate: 0 },
      },
    ]);
    const row = await libraryRow("Tapes");
    expect(within(row).getByRole("link", { name: "Fix match" })).toBeInTheDocument();
    const rescan = within(row).getByRole("button", { name: "Rescan unmatched" });
    expect(rescan).toBeDisabled();
    expect(rescan).toHaveAttribute("title", "Rescans need a plugin that identifies automatically");
  });

  it("sums only the Libraries a dimension applies to", async () => {
    renderHealth([
      {
        libraryID: "library-plain",
        title: "Home videos",
        counts: { broken: 1, duplicate: 0, "no-scraper": 3 },
      },
      {
        libraryID: "library-other",
        title: "Clips",
        counts: { broken: 2, duplicate: 0, "no-scraper": 1 },
      },
    ]);
    const aggregate = await libraryRow("All libraries");
    expect(
      within(aggregate).getByText("No plugin identifies any library, so these checks do not apply"),
    ).toBeInTheDocument();
    expect(within(aggregate).queryByText("Not applicable")).not.toBeInTheDocument();
    expect(within(aggregate).getByText("3")).toBeInTheDocument();
    expect(within(aggregate).getByText("4")).toBeInTheDocument();
  });
});

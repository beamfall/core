import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { commentItemReport, fetchItemReports, setItemReportStatus } from "@/lib/graphql";
import type { ItemReportInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { ItemReports } from "./ItemReports";

vi.mock("@/lib/graphql", () => ({
  commentItemReport: vi.fn(),
  fetchItemReports: vi.fn(),
  setItemReportStatus: vi.fn(),
}));

const report: ItemReportInfo = {
  id: "r-1",
  mediaID: "m-1",
  mediaTitle: "Test tone",
  libraryID: "lib-1",
  category: "audio",
  comment: "No sound after the intro",
  status: "open",
  reporterProfileID: "p-1",
  reporterName: "Sam",
  createdAt: "2026-12-11T10:00:00Z",
  updatedAt: "2026-12-11T10:00:00Z",
  resolvedAt: "",
  comments: [],
};

function renderSection() {
  render(
    <I18nProvider initialLocale="en">
      <ItemReports />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.mocked(fetchItemReports).mockResolvedValue([report]);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ItemReports", () => {
  it("lists open reports with the reporter, category and details", async () => {
    renderSection();
    const card = await screen.findByRole("listitem", { name: "Test tone" });
    expect(fetchItemReports).toHaveBeenCalledWith("open", expect.any(AbortSignal));
    expect(within(card).getByText("Audio")).toBeVisible();
    expect(within(card).getByText("Open")).toBeVisible();
    expect(within(card).getByText(/Reported by: Sam/)).toBeVisible();
    expect(within(card).getByText("No sound after the intro")).toBeVisible();
  });

  it("refetches when the filter changes", async () => {
    const user = userEvent.setup();
    renderSection();
    await screen.findByRole("listitem", { name: "Test tone" });
    await user.selectOptions(screen.getByRole("combobox", { name: /^Show/ }), "");
    await waitFor(() =>
      expect(fetchItemReports).toHaveBeenLastCalledWith("", expect.any(AbortSignal)),
    );
  });

  it("sends a comment and shows it on the report", async () => {
    vi.mocked(commentItemReport).mockResolvedValue({
      ...report,
      comments: [
        { id: "c-1", authorName: "Admin", body: "Fixed the file", createdAt: report.createdAt },
      ],
    });
    const user = userEvent.setup();
    renderSection();
    const card = await screen.findByRole("listitem", { name: "Test tone" });
    const send = within(card).getByRole("button", { name: "Send comment" });
    expect(send).toBeDisabled();
    await user.type(within(card).getByLabelText("Comment to the reporter"), " Fixed the file ");
    await user.click(send);
    expect(commentItemReport).toHaveBeenCalledWith("r-1", "Fixed the file");
    expect(await within(card).findByText("Fixed the file")).toBeVisible();
    expect(within(card).getByLabelText("Comment to the reporter")).toHaveValue("");
  });

  it("resolves and reopens a report", async () => {
    vi.mocked(setItemReportStatus).mockResolvedValueOnce({
      ...report,
      status: "resolved",
      resolvedAt: report.createdAt,
    });
    vi.mocked(setItemReportStatus).mockResolvedValueOnce(report);
    const user = userEvent.setup();
    renderSection();
    const card = await screen.findByRole("listitem", { name: "Test tone" });
    await user.click(within(card).getByRole("button", { name: "Resolve" }));
    expect(setItemReportStatus).toHaveBeenLastCalledWith("r-1", "resolved");
    await user.click(await within(card).findByRole("button", { name: "Reopen" }));
    expect(setItemReportStatus).toHaveBeenLastCalledWith("r-1", "open");
    expect(await within(card).findByRole("button", { name: "Resolve" })).toBeVisible();
  });

  it("says when a change fails", async () => {
    vi.mocked(setItemReportStatus).mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    renderSection();
    const card = await screen.findByRole("listitem", { name: "Test tone" });
    await user.click(within(card).getByRole("button", { name: "Resolve" }));
    expect(await within(card).findByRole("alert")).toHaveTextContent(
      "Could not update the report.",
    );
  });

  it("shows the empty and unavailable states", async () => {
    vi.mocked(fetchItemReports).mockResolvedValueOnce([]);
    renderSection();
    expect(await screen.findByText("No problem reports.")).toBeVisible();
    cleanup();
    vi.mocked(fetchItemReports).mockRejectedValueOnce(new Error("down"));
    renderSection();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Problem reports are unavailable right now.",
    );
  });
});

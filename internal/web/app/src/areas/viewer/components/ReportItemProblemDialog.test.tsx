import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { reportItemProblem } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { ReportItemProblemDialog } from "./ReportItemProblemDialog";

vi.mock("@/lib/graphql", () => ({ reportItemProblem: vi.fn() }));

function renderDialog(locale: "en" | "fr" = "en", onClose = vi.fn()) {
  render(
    <I18nProvider initialLocale={locale}>
      <ReportItemProblemDialog mediaID="m-1" title="Test tone" onClose={onClose} />
    </I18nProvider>,
  );
  return onClose;
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("ReportItemProblemDialog", () => {
  it("sends the chosen category and the trimmed details, then confirms", async () => {
    vi.mocked(reportItemProblem).mockResolvedValue({
      id: "r-1",
      mediaID: "m-1",
      category: "subtitles",
      comment: "Out of sync",
      status: "open",
      createdAt: "2026-12-11T00:00:00Z",
    });
    const user = userEvent.setup();
    renderDialog();
    expect(screen.getByRole("heading", { name: "Report a problem with Test tone" })).toBeVisible();
    await user.selectOptions(screen.getByLabelText("What is wrong?"), "subtitles");
    await user.type(screen.getByLabelText("Details (optional)"), "  Out of sync  ");
    await user.click(screen.getByRole("button", { name: "Send report" }));
    expect(reportItemProblem).toHaveBeenCalledWith("m-1", "subtitles", "Out of sync");
    expect(await screen.findByRole("status")).toHaveTextContent("Report sent. Thank you.");
  });

  it("offers every category and keeps the form when sending fails", async () => {
    vi.mocked(reportItemProblem).mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    renderDialog();
    const options = Array.from(
      (screen.getByLabelText("What is wrong?") as HTMLSelectElement).options,
    ).map((o) => o.value);
    expect(options).toEqual(["video", "audio", "subtitles", "metadata", "other"]);
    await user.click(screen.getByRole("button", { name: "Send report" }));
    expect(reportItemProblem).toHaveBeenCalledWith("m-1", "video", "");
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not send the report.");
    expect(screen.getByRole("button", { name: "Send report" })).toBeEnabled();
  });

  it("renders in Canadian French", () => {
    renderDialog("fr");
    expect(
      screen.getByRole("heading", { name: "Signaler un problème avec Test tone" }),
    ).toBeVisible();
    expect(screen.getByRole("button", { name: "Envoyer le signalement" })).toBeVisible();
  });
});

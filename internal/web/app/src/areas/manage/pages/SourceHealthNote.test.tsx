import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { formatDateTime } from "../lib/schedule";
import { SourceHealthNote } from "./SourceHealthNote";

function renderNote(
  sourceHealth?: { state: "healthy" | "notAnswering"; lastSuccessAt?: string | null } | null,
) {
  return render(
    <I18nProvider>
      <SourceHealthNote sourceHealth={sourceHealth} />
    </I18nProvider>,
  );
}

describe("SourceHealthNote", () => {
  it("renders nothing when sourceHealth is absent", () => {
    const { container } = renderNote(undefined);
    expect(container).toBeEmptyDOMElement();
  });

  it("renders nothing when sourceHealth is healthy", () => {
    const { container } = renderNote({
      state: "healthy",
      lastSuccessAt: "2026-07-01T12:00:00Z",
    });
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the since-time text when notAnswering with a valid lastSuccessAt", () => {
    const iso = "2026-07-01T12:00:00Z";
    renderNote({ state: "notAnswering", lastSuccessAt: iso });
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(`Not answering since ${formatDateTime(iso)}`);
    expect(status).toHaveClass("text-xs", "text-muted-foreground");
  });

  it("shows plain text when notAnswering without a valid lastSuccessAt", () => {
    const { rerender } = renderNote({ state: "notAnswering" });
    expect(screen.getByRole("status")).toHaveTextContent(/^Not answering$/);

    rerender(
      <I18nProvider>
        <SourceHealthNote sourceHealth={{ state: "notAnswering", lastSuccessAt: null }} />
      </I18nProvider>,
    );
    expect(screen.getByRole("status")).toHaveTextContent(/^Not answering$/);

    rerender(
      <I18nProvider>
        <SourceHealthNote sourceHealth={{ state: "notAnswering", lastSuccessAt: "not-a-date" }} />
      </I18nProvider>,
    );
    expect(screen.getByRole("status")).toHaveTextContent(/^Not answering$/);
  });
});

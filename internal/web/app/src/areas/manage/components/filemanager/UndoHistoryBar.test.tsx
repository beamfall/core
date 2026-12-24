import "@testing-library/jest-dom/vitest";
import { fireEvent, render as renderBare, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import type { RecentBatchInfo } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import type { Locale } from "@/strings";
import { UndoHistoryBar } from "./UndoHistoryBar";

function render(ui: ReactElement, locale: Locale = "en") {
  return renderBare(<I18nProvider initialLocale={locale}>{ui}</I18nProvider>);
}

const SAMPLE_BATCHES: RecentBatchInfo[] = [
  {
    batchID: "b-1",
    libraryID: "lib-1",
    kind: "organize",
    affected: 12,
    createdAt: "2026-12-23T12:00:00Z",
    reversible: true,
  },
  {
    batchID: "b-2",
    libraryID: "lib-1",
    kind: "rename",
    affected: 1,
    createdAt: "2026-12-23T11:45:00Z",
    reversible: true,
    undoneAt: "2026-12-23T11:50:00Z",
  },
  {
    batchID: "b-3",
    libraryID: "lib-1",
    kind: "tag-writeback",
    affected: 3,
    createdAt: "2026-12-23T11:30:00Z",
    reversible: false,
  },
];

describe("UndoHistoryBar", () => {
  it("renders only reversible, non-undone batches with kind, count, and Undo action", () => {
    const onUndo = vi.fn();
    render(<UndoHistoryBar batches={SAMPLE_BATCHES} onUndo={onUndo} />);

    expect(screen.getByTestId("undo-history-bar")).toBeInTheDocument();
    expect(screen.getByTestId("undo-batch-b-1")).toBeInTheDocument();
    expect(screen.queryByTestId("undo-batch-b-2")).not.toBeInTheDocument();
    expect(screen.queryByTestId("undo-batch-b-3")).not.toBeInTheDocument();

    expect(screen.getByText("organize")).toBeInTheDocument();
    expect(screen.getByText("12 items")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /undo organize batch b-1/i }));
    expect(onUndo).toHaveBeenCalledWith("b-1");
  });

  it("renders nothing when no reversible batches exist", () => {
    const { container } = render(
      <UndoHistoryBar batches={[SAMPLE_BATCHES[1], SAMPLE_BATCHES[2]]} onUndo={vi.fn()} />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("disables Undo buttons while a batch is being undone", () => {
    render(<UndoHistoryBar batches={[SAMPLE_BATCHES[0]]} undoingBatchID="b-1" onUndo={vi.fn()} />);
    const btn = screen.getByRole("button", { name: /undo organize batch b-1/i });
    expect(btn).toBeDisabled();
    expect(btn).toHaveTextContent("Undoing…");
  });

  it("names batches and counts in the display language", () => {
    render(<UndoHistoryBar batches={[SAMPLE_BATCHES[0]]} onUndo={vi.fn()} />, "fr");
    expect(screen.getByText("organisation")).toBeInTheDocument();
    expect(screen.getByText("12 éléments")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Annuler le lot organisation b-1" }),
    ).toBeInTheDocument();
  });
});

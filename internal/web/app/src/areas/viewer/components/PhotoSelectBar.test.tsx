import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { trashMedia } from "../lib/imageViewer";
import { PhotoSelectBar } from "./PhotoSelectBar";

vi.mock("../lib/imageViewer", () => ({ trashMedia: vi.fn() }));
vi.mock("./AddToCollectionDialog", () => ({
  AddToCollectionDialog: ({ mediaIDs }: { mediaIDs: string[] }) => (
    <div data-testid="dialog">{mediaIDs.join(",")}</div>
  ),
}));

afterEach(() => {
  cleanup();
  vi.mocked(trashMedia).mockReset();
});

function renderBar(ids: string[], onTrashed = vi.fn()) {
  render(
    <I18nProvider initialLocale="en">
      <PhotoSelectBar mediaIDs={ids} onDone={() => {}} onTrashed={onTrashed} />
    </I18nProvider>,
  );
  return onTrashed;
}

describe("PhotoSelectBar (CORE-2992)", () => {
  it("opens the collection dialog for the ticked items", () => {
    renderBar(["a", "b"]);
    expect(screen.getByText("2 selected")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add to collection" }));
    expect(screen.getByTestId("dialog")).toHaveTextContent("a,b");
  });

  it("disables the actions with nothing ticked", () => {
    renderBar([]);
    expect(screen.getByRole("button", { name: "Add to collection" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Move to trash" })).toBeDisabled();
  });

  it("trashes only after confirmation and reports what moved", async () => {
    vi.mocked(trashMedia).mockResolvedValue(undefined);
    const onTrashed = renderBar(["a", "b"]);
    fireEvent.click(screen.getByRole("button", { name: "Move to trash" }));
    expect(trashMedia).not.toHaveBeenCalled();
    expect(screen.getByText(/Move 2 items to the trash/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Move to trash" })[0] as HTMLElement);
    expect(await screen.findByText("Moved 2 items to the trash.")).toBeInTheDocument();
    expect(onTrashed).toHaveBeenCalledWith(["a", "b"]);
  });

  it("names a partial failure and still reports the ones that moved", async () => {
    vi.mocked(trashMedia).mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("no"));
    const onTrashed = renderBar(["a", "b"]);
    fireEvent.click(screen.getByRole("button", { name: "Move to trash" }));
    fireEvent.click(screen.getAllByRole("button", { name: "Move to trash" })[0] as HTMLElement);
    expect(
      await screen.findByText("Could not move 1 of the items to the trash."),
    ).toBeInTheDocument();
    expect(onTrashed).toHaveBeenCalledWith(["a"]);
  });
});

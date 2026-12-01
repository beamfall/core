import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import type { LibraryItemsDate } from "../lib/libraryBrowse";
import { LibraryDateRail } from "./LibraryDateRail";

// Newest first, as a descending Timeline reports them.
const DATES: LibraryItemsDate[] = [
  { key: "2026-03", offset: 0, count: 40 },
  { key: "2026-01", offset: 40, count: 10 },
  { key: "2025-12", offset: 50, count: 25 },
  { key: "2025-06", offset: 75, count: 5 },
  { key: "2023-08", offset: 80, count: 120 },
];

function renderRail(current = 0) {
  const onJump = vi.fn();
  render(
    <I18nProvider>
      <LibraryDateRail dates={DATES} current={current} onJump={onJump} />
    </I18nProvider>,
  );
  return onJump;
}

afterEach(() => cleanup());

describe("LibraryDateRail (CORE-2985)", () => {
  it("is one slider that names the month on screen and how many items it holds", () => {
    renderRail(2);
    const slider = screen.getByRole("slider", { name: "Jump to date" });
    expect(slider).toHaveAttribute("aria-valuenow", "2");
    expect(slider).toHaveAttribute("aria-valuemax", "4");
    expect(slider.getAttribute("aria-valuetext")).toMatch(/December 2025.*25 items/);
  });

  it("labels each year where its first month starts", () => {
    renderRail();
    expect(screen.getByText("2026")).toBeInTheDocument();
    expect(screen.getByText("2025")).toBeInTheDocument();
    expect(screen.getByText("2023")).toBeInTheDocument();
  });

  it("moves a month with the arrows, a year with Page keys, and to either end", async () => {
    const user = userEvent.setup();
    const onJump = renderRail(0);
    screen.getByRole("slider").focus();

    await user.keyboard("{ArrowDown}");
    expect(onJump).toHaveBeenLastCalledWith(40, false);
    await user.keyboard("{PageDown}");
    expect(onJump).toHaveBeenLastCalledWith(50, false);
    await user.keyboard("{PageDown}");
    expect(onJump).toHaveBeenLastCalledWith(80, false);
    await user.keyboard("{PageUp}");
    expect(onJump).toHaveBeenLastCalledWith(50, false);
    await user.keyboard("{Home}");
    expect(onJump).toHaveBeenLastCalledWith(0, false);
    await user.keyboard("{End}");
    expect(onJump).toHaveBeenLastCalledWith(80, false);
    await user.keyboard("{Enter}");
    expect(onJump).toHaveBeenLastCalledWith(80, true);
  });

  it("holds its own month until the grid reports a new one", async () => {
    const user = userEvent.setup();
    renderRail(0);
    const slider = screen.getByRole("slider");
    slider.focus();
    await user.keyboard("{ArrowDown}{ArrowDown}");
    expect(slider).toHaveAttribute("aria-valuenow", "2");
    await user.keyboard("{ArrowUp}");
    expect(slider).toHaveAttribute("aria-valuenow", "1");
  });

  it("offers a sheet of years on a narrow viewport", async () => {
    const user = userEvent.setup();
    const matchMedia = window.matchMedia;
    window.matchMedia = ((query: string) => ({
      matches: query === "(max-width: 359px)",
      media: query,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
    })) as unknown as typeof window.matchMedia;
    try {
      const onJump = renderRail(0);
      expect(screen.queryByRole("slider")).toBeNull();
      await user.click(screen.getByRole("button", { name: "Dates" }));
      await user.click(await screen.findByRole("button", { name: /2025/ }));
      expect(onJump).toHaveBeenLastCalledWith(50, true);
    } finally {
      window.matchMedia = matchMedia;
    }
  });
});

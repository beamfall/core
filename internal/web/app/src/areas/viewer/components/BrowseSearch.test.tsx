import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { BROWSE_SEARCH_DEBOUNCE_MS, BrowseSearch } from "./LibraryBrowseToolbar";

describe("BrowseSearch with a page slower than the typing (CORE-2568)", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function setup() {
    const onCommit = vi.fn();
    const at = (value: string) => (
      <I18nProvider>
        <BrowseSearch value={value} label="Search Films" onCommit={onCommit} />
      </I18nProvider>
    );
    const { rerender } = render(at(""));
    const box = screen.getByRole("searchbox", { name: "Search Films" });
    return {
      box,
      onCommit,
      arrive: (value: string) => rerender(at(value)),
      type: (value: string) => fireEvent.change(box, { target: { value } }),
      pause: () => act(() => vi.advanceTimersByTime(BROWSE_SEARCH_DEBOUNCE_MS)),
    };
  }

  it("keeps what was typed after a search it sent", () => {
    const { box, onCommit, arrive, type, pause } = setup();
    type("n");
    pause();
    expect(onCommit).toHaveBeenLastCalledWith("n");
    type("no");
    pause();
    type("not");
    arrive("n");
    expect(box).toHaveValue("not");
    arrive("no");
    expect(box).toHaveValue("not");
    pause();
    expect(onCommit).toHaveBeenLastCalledWith("not");
  });

  it("still takes a value from elsewhere, including one it sent before", () => {
    const { box, arrive, type, pause } = setup();
    type("moon");
    pause();
    arrive("moon");
    arrive("");
    expect(box).toHaveValue("");
    arrive("moon");
    expect(box).toHaveValue("moon");
  });

  it("takes a clear that lands on top of its own search", () => {
    const { box, onCommit, arrive, type, pause } = setup();
    arrive("moon");
    // The box's own clear is still on its way when more is typed.
    type("");
    pause();
    type("sun");
    fireEvent.blur(box);
    expect(onCommit).toHaveBeenLastCalledWith("sun");
    // Clear all, clicked next, reaches the page together with "sun".
    onCommit.mockClear();
    arrive("");
    expect(box).toHaveValue("");
    pause();
    expect(onCommit).not.toHaveBeenCalled();
  });

  it("drops a draft that a clear overtook without changing the value", () => {
    const { box, onCommit, type, pause } = setup();
    type("moon");
    fireEvent.blur(box);
    expect(onCommit).toHaveBeenLastCalledWith("moon");
    onCommit.mockClear();
    pause();
    expect(box).toHaveValue("");
    expect(onCommit).not.toHaveBeenCalled();
  });
});

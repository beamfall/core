import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { NowPlayingDetails } from "./NowPlayingDetails";

const queue = ["One", "Two", "Three", "Four", "Five"].map((title) => ({ id: title, title }));

afterEach(cleanup);

describe("NowPlayingDetails Up next (CORE-3233)", () => {
  it("lists the whole queue when there is no drawer to open", () => {
    render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails upNext={queue} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(5);
    expect(screen.queryByRole("button", { name: "Up next" })).toBeNull();
  });

  it("shows a three-item glance whose heading opens the drawer", () => {
    const onSeeAll = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails upNext={queue} onSeeAll={onSeeAll} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(3);
    fireEvent.click(screen.getByRole("button", { name: "Up next" }));
    expect(onSeeAll).toHaveBeenCalledTimes(1);
  });
});

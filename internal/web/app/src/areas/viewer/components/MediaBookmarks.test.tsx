import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchClientPrefs } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import { bookmarksKey } from "../lib/bookmarks";
import { MediaBookmarks } from "./MediaBookmarks";

vi.mock("@/lib/graphql", () => ({ fetchClientPrefs: vi.fn() }));

function mount(playable?: boolean, onPlayAt?: (seconds: number) => void) {
  render(
    <MemoryRouter>
      <I18nProvider initialLocale="en">
        <MediaBookmarks mediaID="m1" playable={playable} onPlayAt={onPlayAt} />
      </I18nProvider>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.mocked(fetchClientPrefs).mockResolvedValue([
    {
      key: bookmarksKey("m1"),
      value: JSON.stringify([
        [754.2, "Guest intro", 2],
        [90, "", 1],
      ]),
    },
    { key: bookmarksKey("other"), value: JSON.stringify([[5, "Not this one", 3]]) },
  ]);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("MediaBookmarks", () => {
  it("lists the Profile's bookmarks for this item, each opening the player at it", async () => {
    mount();
    expect(await screen.findByText("Guest intro")).toBeInTheDocument();
    expect(screen.queryByText("Not this one")).not.toBeInTheDocument();
    const links = screen.getAllByRole("link");
    expect(links).toHaveLength(2);
    expect(links[0].getAttribute("href")).toMatch(/\?t=90$/);
    expect(links[1].getAttribute("href")).toMatch(/\?t=754$/);
  });

  it("lists bookmarks without links when the item is ask-only", async () => {
    mount(false);
    expect(await screen.findByText("Guest intro")).toBeInTheDocument();
    expect(screen.queryAllByRole("link")).toHaveLength(0);
  });

  it("renders nothing when the item has no bookmarks", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    mount();
    await vi.waitFor(() => expect(fetchClientPrefs).toHaveBeenCalled());
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
  });
});

it("uses the chosen playback source instead of a local watch link", async () => {
  const play = vi.fn();
  mount(true, play);
  fireEvent.click(await screen.findByText("Guest intro"));
  expect(play).toHaveBeenCalledWith(754);
  expect(screen.queryByRole("link")).toBeNull();
});

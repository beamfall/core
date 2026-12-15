import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fetchItemState } from "@/lib/graphql";
import type { ItemStateInfo } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { setMediaFavorite } from "../lib/imageViewer";
import { fetchMedia } from "../lib/mediaDetail";
import { isEngagementInvalidation, notifyEngagementChanged } from "./engagementSync";
import { ItemActions } from "./ItemActions";
import { itemTargetFor } from "./useItemActions";

const server = vi.hoisted(() => ({
  state: { id: "entity-1", kind: "entity", watched: false, watchlisted: false, rating: 0 },
  calls: [] as Array<[string, unknown, unknown]>,
}));

vi.mock("@/lib/graphql", () => {
  const apply = (name: string, patch: (value: never) => Partial<ItemStateInfo>) =>
    vi.fn(async (target: unknown, value: never) => {
      server.calls.push([name, target, value]);
      server.state = { ...server.state, ...patch(value) };
      return server.state;
    });
  return {
    fetchItemState: vi.fn(async () => server.state),
    setWatched: apply("setWatched", (watched) => ({ watched })),
    setWatchlisted: apply("setWatchlisted", (watchlisted) => ({ watchlisted })),
    setRating: apply("setRating", (rating) => ({ rating })),
    fetchMutes: vi.fn(async () => []),
  };
});

vi.mock("../lib/mediaDetail", () => ({ fetchMedia: vi.fn() }));
vi.mock("../lib/imageViewer", () => ({ setMediaFavorite: vi.fn() }));

afterEach(() => {
  cleanup();
  server.state = { id: "entity-1", kind: "entity", watched: false, watchlisted: false, rating: 0 };
  server.calls = [];
});

function renderActions(isAudio = false) {
  return render(
    <I18nProvider>
      <ItemActions target={{ entityID: "entity-1" }} isAudio={isAudio} />
    </I18nProvider>,
  );
}

describe("ItemActions", () => {
  it("offers only Hide, reading no watch state, without watch actions (CORE-3058)", async () => {
    vi.mocked(fetchItemState).mockClear();
    render(
      <I18nProvider>
        <ItemActions target={{ entityID: "entity-1" }} hideTitle="Drama" watchActions={false} />
      </I18nProvider>,
    );
    await waitFor(() => expect(screen.getByRole("button", { name: "Hide" })).toBeEnabled());
    expect(screen.queryByRole("button", { name: /watch|rate/i })).toBeNull();
    expect(screen.queryByRole("group", { name: "Your rating" })).toBeNull();
    expect(fetchItemState).not.toHaveBeenCalled();
  });

  it("renders nothing without watch actions or a Hide title", () => {
    const { container } = render(
      <I18nProvider>
        <ItemActions target={{ entityID: "entity-1" }} watchActions={false} />
      </I18nProvider>,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("marks watched, adds to the watchlist, and sets then clears a rating", async () => {
    renderActions();
    const watched = await screen.findByRole("button", { name: "Mark watched" });
    await waitFor(() => expect(watched).toBeEnabled());

    fireEvent.click(watched);
    await screen.findByRole("button", { name: "Mark unwatched", pressed: true });

    fireEvent.click(screen.getByRole("button", { name: "Add to watchlist" }));
    await screen.findByRole("button", { name: "Remove from watchlist", pressed: true });

    fireEvent.click(screen.getByRole("button", { name: "Rate 4 out of 5" }));
    const clear = await screen.findByRole("button", { name: "Clear your rating" });
    await waitFor(() => expect(clear).toBeEnabled());
    fireEvent.click(clear);
    await screen.findByRole("button", { name: "Rate 4 out of 5", pressed: false });

    expect(server.calls).toEqual([
      ["setWatched", { entityID: "entity-1" }, true],
      ["setWatchlisted", { entityID: "entity-1" }, true],
      ["setRating", { entityID: "entity-1" }, 8],
      ["setRating", { entityID: "entity-1" }, 0],
    ]);
  });

  it("marks audio played and unplayed without offering watchlist controls", async () => {
    renderActions(true);
    const markPlayed = screen.getByRole("button", { name: "Mark played" });
    await waitFor(() => expect(markPlayed).toBeEnabled());
    expect(screen.queryByRole("button", { name: /watchlist|mark watched/i })).toBeNull();

    fireEvent.click(markPlayed);
    const markUnplayed = await screen.findByRole("button", {
      name: "Mark unplayed",
      pressed: true,
    });
    fireEvent.click(markUnplayed);
    await screen.findByRole("button", { name: "Mark played", pressed: false });
    expect(server.calls).toEqual([
      ["setWatched", { entityID: "entity-1" }, true],
      ["setWatched", { entityID: "entity-1" }, false],
    ]);
  });

  it("marks every book in a series finished and unfinished (CORE-3645)", async () => {
    render(
      <I18nProvider>
        <ItemActions target={{ entityID: "series-1" }} isAudio bulk />
      </I18nProvider>,
    );
    const markAll = screen.getByRole("button", { name: "Mark all finished" });
    await waitFor(() => expect(markAll).toBeEnabled());
    fireEvent.click(markAll);
    const unmarkAll = await screen.findByRole("button", {
      name: "Mark all unfinished",
      pressed: true,
    });
    fireEvent.click(unmarkAll);
    await screen.findByRole("button", { name: "Mark all finished", pressed: false });
    expect(server.calls).toEqual([
      ["setWatched", { entityID: "series-1" }, true],
      ["setWatched", { entityID: "series-1" }, false],
    ]);
  });

  it("marks every episode in a season watched and unwatched (CORE-4552)", async () => {
    render(
      <I18nProvider>
        <ItemActions target={{ entityID: "season-1" }} season />
      </I18nProvider>,
    );
    const mark = screen.getByRole("button", { name: "Mark season watched" });
    await waitFor(() => expect(mark).toBeEnabled());
    fireEvent.click(mark);
    const unmark = await screen.findByRole("button", {
      name: "Mark season unwatched",
      pressed: true,
    });
    fireEvent.click(unmark);
    await screen.findByRole("button", { name: "Mark season watched", pressed: false });
    expect(server.calls).toEqual([
      ["setWatched", { entityID: "season-1" }, true],
      ["setWatched", { entityID: "season-1" }, false],
    ]);
  });

  it("follows a change made on another client", async () => {
    renderActions();
    await screen.findByRole("button", { name: "Mark watched" });
    server.state = { ...server.state, watched: true };
    act(() => notifyEngagementChanged());
    await screen.findByRole("button", { name: "Mark unwatched", pressed: true });
  });

  it("offers a retry when the first load fails, and recovers", async () => {
    const { fetchItemState } = await import("@/lib/graphql");
    vi.mocked(fetchItemState).mockRejectedValueOnce(new Error("offline"));
    renderActions();
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByRole("button", { name: "Mark watched" })).toBeDisabled();
    fireEvent.click(retry);
    await waitFor(() => expect(screen.getByRole("button", { name: "Mark watched" })).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });
});

describe("item action helpers", () => {
  it("targets a media item as Media and anything else as an Entity", () => {
    expect(itemTargetFor({ id: "m1", kind: "media" })).toEqual({ mediaID: "m1" });
    expect(itemTargetFor({ id: "e1", kind: "series" })).toEqual({ entityID: "e1" });
  });

  it("recognises only the engagement-changed invalidation", () => {
    const frame = (reason: string) =>
      JSON.stringify({ kind: "client.invalidate", payload: { profileID: "p", reason } });
    expect(isEngagementInvalidation(frame("engagement-changed"))).toBe(true);
    expect(isEngagementInvalidation(frame("access-changed"))).toBe(false);
    expect(isEngagementInvalidation("not json")).toBe(false);
  });
});

describe("ItemActions favourite (CORE-3727)", () => {
  it("toggles the Media's favourite when offered", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({ id: "m1", title: "M", favorited: false });
    vi.mocked(setMediaFavorite).mockResolvedValue(true);
    render(
      <I18nProvider>
        <ItemActions target={{ mediaID: "m1" }} favorite />
      </I18nProvider>,
    );
    const add = await screen.findByRole("button", { name: "Add to favorites" });
    await waitFor(() => expect(add).toBeEnabled());
    fireEvent.click(add);
    expect(await screen.findByRole("button", { name: "Remove from favorites" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(setMediaFavorite).toHaveBeenCalledWith("m1", true);
  });

  it("takes a favourite the page already read without a second read", async () => {
    vi.mocked(fetchMedia).mockClear();
    render(
      <I18nProvider>
        <ItemActions target={{ mediaID: "m1" }} favorite favorited />
      </I18nProvider>,
    );
    expect(await screen.findByRole("button", { name: "Remove from favorites" })).toBeEnabled();
    expect(fetchMedia).not.toHaveBeenCalled();
  });

  it("offers no favourite unless asked or for an Entity", () => {
    render(
      <I18nProvider>
        <ItemActions target={{ mediaID: "m1" }} />
        <ItemActions target={{ entityID: "e1" }} favorite />
      </I18nProvider>,
    );
    expect(screen.queryByRole("button", { name: /favourites/ })).toBeNull();
  });

  it("updates watched, rating, and favorite optimistically in 0ms and rolls back on rejection", async () => {
    const { setWatched, setRating } = await import("@/lib/graphql");
    let rejectWatched!: (err: Error) => void;
    let rejectRating!: (err: Error) => void;
    let rejectFavorite!: (err: Error) => void;
    vi.mocked(setWatched).mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectWatched = reject;
        }),
    );
    vi.mocked(setRating).mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectRating = reject;
        }),
    );
    vi.mocked(setMediaFavorite).mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectFavorite = reject;
        }),
    );

    render(
      <I18nProvider>
        <ItemActions target={{ mediaID: "m1" }} favorite favorited={false} />
      </I18nProvider>,
    );
    const watchedBtn = await screen.findByRole("button", { name: "Mark watched" });
    await waitFor(() => expect(watchedBtn).toBeEnabled());

    // Watched: flips immediately while promise is still pending, then rolls back on reject.
    fireEvent.click(watchedBtn);
    expect(screen.getByRole("button", { name: "Mark unwatched", pressed: true })).toBeDisabled();
    await act(async () => rejectWatched(new Error("fail")));
    expect(
      await screen.findByRole("button", { name: "Mark watched", pressed: false }),
    ).toBeEnabled();

    // Star rating: flips immediately while promise is pending, then rolls back on reject.
    fireEvent.click(screen.getByRole("button", { name: "Rate 4 out of 5" }));
    expect(screen.getByRole("button", { name: "Clear your rating", pressed: true })).toBeDisabled();
    await act(async () => rejectRating(new Error("fail")));
    expect(
      await screen.findByRole("button", { name: "Rate 4 out of 5", pressed: false }),
    ).toBeEnabled();

    // Favorite: flips immediately while promise is pending, then rolls back on reject.
    fireEvent.click(screen.getByRole("button", { name: "Add to favorites" }));
    expect(
      screen.getByRole("button", { name: "Remove from favorites", pressed: true }),
    ).toBeDisabled();
    await act(async () => rejectFavorite(new Error("fail")));
    expect(
      await screen.findByRole("button", { name: "Add to favorites", pressed: false }),
    ).toBeEnabled();
  });
});

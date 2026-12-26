import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import { setExpectedProfile } from "@/lib/api";
import {
  fetchClientPrefs,
  fetchCollections,
  fetchItemState,
  fetchMedia,
  fetchMutes,
  fetchTagAssignments,
  setClientPref,
} from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { expectNoAxeViolations } from "@/test/axe";
import { resetQueueCoordinatorForTest } from "../lib/musicQueue";
import { resetPlayNextForTest, setActivePlayingMediaID } from "../lib/watchQueue";
import { resetAlwaysSkipForTest } from "../player/alwaysSkip";
import { MiniPlayer } from "../player/MiniPlayer";
import { usePlayerHost } from "../player/PlayerHost";
import { preloadPlayer } from "../player/preload";
import { ContainerTracks, TrackList } from "./TrackList";

vi.mock("../player/PlayerHost", () => ({
  usePlayerHost: vi.fn(() => null),
}));

vi.mock("../player/preload", () => ({
  preloadPlayer: vi.fn(),
}));

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchClientPrefs: vi.fn(),
  fetchCollections: vi.fn(),
  fetchItemState: vi.fn(),
  fetchMedia: vi.fn(),
  fetchMutes: vi.fn(),
  fetchTagAssignments: vi.fn(),
  setClientPref: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => "viewer-1",
  useSession: () => ({ manifest: { libraries: [{ id: "lib-1" }] }, isManager: false }),
}));

function makeTrack(id: string, title: string, locked = false): SourceItem {
  return {
    id,
    kind: "media",
    title,
    mediaClass: "audio",
    locked,
    durationSeconds: 180,
  } as unknown as SourceItem;
}

describe("TrackList queue actions (CORE-2845)", () => {
  beforeEach(() => {
    window.localStorage.clear();
    resetAlwaysSkipForTest();
    vi.mocked(usePlayerHost).mockReset().mockReturnValue(null);
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    vi.mocked(setClientPref).mockResolvedValue({ key: "player.alwaysSkipTracks" });
    vi.mocked(fetchMedia).mockResolvedValue(null);
    vi.mocked(fetchItemState).mockResolvedValue({
      id: "t1",
      kind: "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    });
    vi.mocked(fetchCollections).mockResolvedValue([]);
    vi.mocked(fetchMutes).mockResolvedValue([]);
    vi.mocked(fetchTagAssignments).mockResolvedValue({
      targetType: "media",
      targetID: "t1",
      libraryID: "lib-1",
      tags: [],
    });
  });

  afterEach(() => {
    cleanup();
    resetAlwaysSkipForTest();
    window.localStorage.clear();
    resetPlayNextForTest();
    resetQueueCoordinatorForTest();
    setExpectedProfile(undefined);
    vi.restoreAllMocks();
  });

  it("follows the docked transport without restarting the album or changing the page marker", async () => {
    const video = document.createElement("video");
    const ref = { current: video };
    let paused = false;
    Object.defineProperty(video, "paused", { get: () => paused });
    video.pause = vi.fn(() => {
      paused = true;
      fireEvent.pause(video);
    });
    video.play = vi.fn(async () => {
      paused = false;
      fireEvent.play(video);
    });
    const playDocked = vi.fn();
    vi.mocked(usePlayerHost).mockReturnValue({
      attach: vi.fn(),
      detach: vi.fn(),
      stop: vi.fn(),
      playDocked,
    });
    const tracks = ["One", "Two"].map((title, index) => ({
      number: index + 1,
      item: makeTrack(title, title),
      durationSeconds: 180,
    }));
    const view = (id: string) => (
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <ContainerTracks tracks={tracks} currentID="Two" />
          <MiniPlayer
            mediaID={id}
            videoRef={ref}
            title={id}
            artworkURL=""
            credits={[]}
            songScale={1}
            onOpen={vi.fn()}
            onStop={vi.fn()}
          />
        </MemoryRouter>
      </I18nProvider>
    );
    setActivePlayingMediaID("One");
    const { container, rerender } = render(view("One"));
    const rows = container.querySelectorAll(".bf-track");
    expect(rows[0]).toHaveAttribute("data-playback", "playing");
    expect(rows[1]).toHaveAttribute("data-current");
    expect(screen.getByText("Playing now").closest(".bf-track-heading")).toHaveTextContent("One");
    expect(rows[0].querySelector(".bf-track-duration")).toHaveTextContent(/^3:00$/);
    fireEvent.click(screen.getByRole("button", { name: "Pause · One" }));
    expect(video.pause).toHaveBeenCalledOnce();
    expect(rows[0]).toHaveAttribute("data-playback", "paused");
    fireEvent.click(rows[0].querySelector(".bf-track-row")!);
    expect(video.play).toHaveBeenCalledOnce();
    expect(playDocked).not.toHaveBeenCalled();
    act(() => setActivePlayingMediaID("Two"));
    rerender(view("Two"));
    expect(rows[0]).not.toHaveAttribute("data-playback");
    expect(rows[1]).toHaveAttribute("data-playback", "playing");
    act(() => setActivePlayingMediaID(null));
    expect(rows[1]).not.toHaveAttribute("data-playback");
  });

  it("offers Play next and Add to queue on unlocked rows and disables the active track", async () => {
    setExpectedProfile("profile-a");
    let holdWrite!: () => void;
    let queueIDs = ["t1"];
    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      if (query.startsWith("query MusicQueue")) {
        return {
          currentSession: { profileID: "profile-a", revealed: true },
          sourceItems: queueIDs.map((id) => ({ id, title: `Title ${id}`, mediaClass: "audio" })),
          playQueue: {
            currentEntryID: "e-0",
            entries: queueIDs.map((id, i) => ({ id: `e-${i}`, mediaID: id })),
          },
        };
      }
      if (query.startsWith("mutation QueueAddAt")) {
        await new Promise<void>((resolve) => {
          holdWrite = resolve;
        });
        const mediaID = String((variables as Record<string, unknown>).mediaID);
        queueIDs = [...queueIDs, mediaID];
        return { queueAdd: { id: mediaID } };
      }
      return {};
    });

    setActivePlayingMediaID("t1");
    render(
      <I18nProvider>
        <MemoryRouter>
          <TrackList
            label="Album tracks"
            queue={[
              { id: "t1", title: "Track One", mediaClass: "audio" },
              { id: "t2", title: "Track Two", mediaClass: "audio" },
            ]}
            rows={[
              { number: 1, item: makeTrack("t1", "Track One"), durationSeconds: 180 },
              { number: 2, item: makeTrack("t2", "Track Two"), durationSeconds: 200 },
              { number: 3, item: makeTrack("t3", "Locked Track", true), durationSeconds: 150 },
            ]}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    // Locked track exposes no action controls.
    expect(screen.queryByRole("button", { name: "More actions for Locked Track" })).toBeNull();

    // Active playing track has disabled queue actions.
    fireEvent.click(screen.getByRole("button", { name: "More actions for Track One" }));
    const playNextOne = await screen.findByRole("menuitem", { name: "Play next" });
    const addToQueueOne = await screen.findByRole("menuitem", { name: "Add to queue" });
    expect(playNextOne).toHaveAttribute("aria-disabled", "true");
    expect(addToQueueOne).toHaveAttribute("aria-disabled", "true");

    // Close the active track menu before opening Track Two's menu.
    fireEvent.keyDown(playNextOne, { key: "Escape" });
    await vi.waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    // Unlocked non-playing track waits for confirmed write before status appears.
    fireEvent.click(screen.getByRole("button", { name: "More actions for Track Two" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Add to queue" }));
    await vi.waitFor(() => expect(holdWrite).toBeTypeOf("function"));
    expect(screen.queryByRole("status")).toBeNull();

    holdWrite();
    expect(await screen.findByRole("status")).toHaveTextContent("Track Two added to the queue.");
  });

  it("toggles Always skip per track, marks skipped rows, and persists to clientPrefs", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: "player.alwaysSkipTracks", value: '["t1"]' },
    ]);

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <TrackList
            label="Album tracks"
            queue={[
              { id: "t1", title: "Track One", mediaClass: "audio" },
              { id: "t2", title: "Track Two", mediaClass: "audio" },
            ]}
            rows={[
              { number: 1, item: makeTrack("t1", "Track One"), durationSeconds: 180 },
              { number: 2, item: makeTrack("t2", "Track Two"), durationSeconds: 200 },
              { number: 3, item: makeTrack("t3", "Locked Track", true), durationSeconds: 150 },
            ]}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    const stopBtn = await screen.findByRole("button", { name: "Stop skipping Track One" });
    expect(stopBtn).toHaveAttribute("aria-pressed", "true");
    expect(stopBtn).toHaveAttribute("title", "Stop skipping");
    expect(stopBtn.closest("li")).toHaveAttribute("data-skipped", "true");

    // Locked track exposes no always-skip button.
    expect(screen.queryByRole("button", { name: /Locked Track/ })).toBeNull();

    const skipTwo = screen.getByRole("button", { name: "Always skip Track Two" });
    expect(skipTwo).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(skipTwo);

    expect(screen.getByRole("button", { name: "Stop skipping Track Two" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(skipTwo.closest("li")).toHaveAttribute("data-skipped", "true");
    await vi.waitFor(() =>
      expect(setClientPref).toHaveBeenCalledWith("player.alwaysSkipTracks", '["t1","t2"]'),
    );
  });

  it("plays unlocked rows directly with the full album queue while keeping locked rows and menu Details on /media", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: "player.alwaysSkipTracks", value: '["t2"]' },
    ]);
    vi.mocked(preloadPlayer).mockClear();

    function RouteProbe({ label }: { label: string }) {
      const location = useLocation();
      return (
        <output aria-label={label}>
          {`${location.pathname} ${JSON.stringify(location.state)}`}
        </output>
      );
    }

    const albumQueue = [
      { id: "t1", title: "Track One", mediaClass: "audio" },
      { id: "t2", title: "Track Two", mediaClass: "audio" },
    ];

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route
              path="/"
              element={
                <TrackList
                  label="Album tracks"
                  queue={albumQueue}
                  rows={[
                    { number: 1, item: makeTrack("t1", "Track One"), durationSeconds: 180 },
                    { number: 2, item: makeTrack("t2", "Track Two"), durationSeconds: 200 },
                    {
                      number: 3,
                      item: makeTrack("t3", "Locked Track", true),
                      durationSeconds: 150,
                    },
                  ]}
                />
              }
            />
            <Route path="/watch/:id" element={<RouteProbe label="watch route" />} />
            <Route path="/media/:id" element={<RouteProbe label="media route" />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    const unlockedOne = screen.getByRole("link", { name: /Track One/ });
    const unlockedTwo = screen.getByRole("link", { name: /Track Two/ });
    const lockedThree = screen.getByRole("link", { name: /Locked Track/ });
    expect(unlockedOne).toHaveAttribute("href", "/watch/t1");
    expect(unlockedTwo).toHaveAttribute("href", "/watch/t2");
    expect(lockedThree).toHaveAttribute("href", "/media/t3");

    // Preloading triggers on pointer enter / focus for unlocked rows only.
    fireEvent.pointerEnter(lockedThree);
    fireEvent.focus(lockedThree);
    expect(preloadPlayer).not.toHaveBeenCalled();
    fireEvent.pointerEnter(unlockedOne);
    fireEvent.focus(unlockedOne);
    expect(preloadPlayer).toHaveBeenCalledTimes(2);

    // Wait for always-skip prefs to hydrate so t2 carries allowSkipped: true.
    await screen.findByRole("button", { name: "Stop skipping Track Two" });

    // Clicking an unlocked skipped row navigates straight to /watch/t2 with the full album queue.
    fireEvent.click(unlockedTwo);
    const watchOut = (await screen.findByRole("status", { name: "watch route" })).textContent ?? "";
    expect(watchOut.startsWith("/watch/t2 ")).toBe(true);
    const watchState = JSON.parse(watchOut.slice("/watch/t2 ".length));
    expect(watchState.queue).toEqual(albumQueue);
    expect(watchState.allowSkipped).toBe(true);
  });

  it("opens /media details for locked rows and via the overflow menu Details action", async () => {
    function RouteProbe({ label }: { label: string }) {
      const location = useLocation();
      return (
        <output aria-label={label}>
          {`${location.pathname} ${JSON.stringify(location.state)}`}
        </output>
      );
    }

    const albumQueue = [{ id: "t1", title: "Track One", mediaClass: "audio" }];
    const rows = [
      { number: 1, item: makeTrack("t1", "Track One"), durationSeconds: 180 },
      { number: 2, item: makeTrack("t2", "Locked Track", true), durationSeconds: 150 },
    ];

    const first = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route
              path="/"
              element={<TrackList label="Album tracks" queue={albumQueue} rows={rows} />}
            />
            <Route path="/watch/:id" element={<RouteProbe label="watch route" />} />
            <Route path="/media/:id" element={<RouteProbe label="media route" />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("link", { name: /Locked Track/ }));
    const lockedOut =
      (await screen.findByRole("status", { name: "media route" })).textContent ?? "";
    expect(lockedOut.startsWith("/media/t2 ")).toBe(true);
    first.unmount();

    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route
              path="/"
              element={<TrackList label="Album tracks" queue={albumQueue} rows={rows} />}
            />
            <Route path="/watch/:id" element={<RouteProbe label="watch route" />} />
            <Route path="/media/:id" element={<RouteProbe label="media route" />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "More actions for Track One" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Details" }));
    const detailOut =
      (await screen.findByRole("status", { name: "media route" })).textContent ?? "";
    expect(detailOut.startsWith("/media/t1 ")).toBe(true);
    const detailState = JSON.parse(detailOut.slice("/media/t1 ".length));
    expect(detailState.queue).toEqual(albumQueue);
  });

  it("plays unlocked rows and play buttons docked in PlayerHost without leaving the page and passes axe", async () => {
    const playDocked = vi.fn();
    vi.mocked(usePlayerHost).mockReturnValue({
      attach: vi.fn(),
      playDocked,
      detach: vi.fn(),
      stop: vi.fn(),
    });
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: "player.alwaysSkipTracks", value: '["t2"]' },
    ]);

    function RouteProbe({ label }: { label: string }) {
      const location = useLocation();
      return <output aria-label={label}>{location.pathname}</output>;
    }

    const albumQueue = [
      { id: "t1", title: "Track One", mediaClass: "audio" },
      { id: "t2", title: "Track Two", mediaClass: "audio" },
    ];
    const rows = [
      { number: 1, item: makeTrack("t1", "Track One"), durationSeconds: 180 },
      { number: 2, item: makeTrack("t2", "Track Two"), durationSeconds: 200 },
      { number: 3, item: makeTrack("t3", "Locked Track", true), durationSeconds: 150 },
    ];

    const { container } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route
              path="/"
              element={
                <ContainerTracks
                  tracks={rows}
                  currentID="t1"
                  headerAction={<input type="search" aria-label="Search album" />}
                />
              }
            />
            <Route path="/watch/:id" element={<RouteProbe label="watch route" />} />
            <Route path="/media/:id" element={<RouteProbe label="media route" />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    await screen.findByRole("button", { name: "Stop skipping Track Two" });

    // Row click plays docked with the full album queue and allowSkipped for skipped rows.
    fireEvent.click(screen.getByRole("link", { name: /Track Two/ }));
    expect(playDocked).toHaveBeenCalledTimes(1);
    expect(playDocked.mock.calls[0]?.[0]).toMatchObject({
      mediaId: "t2",
      search: "",
      state: {
        queue: albumQueue,
        allowSkipped: true,
      },
    });
    expect(typeof playDocked.mock.calls[0]?.[0]?.titleSelectionEpoch).toBe("number");
    expect(screen.queryByRole("status", { name: "watch route" })).toBeNull();

    // Hover/focus play glyph button also plays docked.
    fireEvent.click(screen.getByRole("button", { name: "Play Track One" }));
    expect(playDocked).toHaveBeenCalledTimes(2);
    expect(playDocked.mock.calls[1]?.[0]).toMatchObject({
      mediaId: "t1",
      search: "",
      state: {
        queue: albumQueue,
      },
    });
    expect(screen.queryByRole("status", { name: "watch route" })).toBeNull();

    await expectNoAxeViolations(container);

    // Locked rows still link to /media/<id>.
    fireEvent.click(screen.getByRole("link", { name: /Locked Track/ }));
    expect(await screen.findByRole("status", { name: "media route" })).toHaveTextContent(
      "/media/t3",
    );
  });
});

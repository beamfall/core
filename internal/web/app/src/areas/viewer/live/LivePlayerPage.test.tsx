import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchLiveSources, type LiveSource } from "@/lib/graphql/live";
import { I18nProvider } from "@/lib/i18n";
import { usePlayerHost } from "../player/PlayerHost";
import { LivePlayerPage } from "./LivePlayerPage";
import { LiveTuneError, releaseLiveTune, requestLiveTune } from "./liveTune";

vi.mock("@/lib/graphql/live", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql/live")>()),
  fetchLiveSources: vi.fn(),
}));
vi.mock("./liveTune", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./liveTune")>()),
  requestLiveTune: vi.fn(),
  releaseLiveTune: vi.fn(),
}));
vi.mock("./liveEngine", async (importOriginal) => ({
  ...(await importOriginal<typeof import("./liveEngine")>()),
  liveEngineFor: () => "native",
}));
vi.mock("../player/PlayerHost", () => ({ usePlayerHost: vi.fn() }));
vi.mock("@/lib/session", () => ({ useSession: () => ({ manifest: null }) }));

const NOW = Date.parse("2026-11-30T20:10:00Z");
const source: LiveSource = {
  id: "ch1",
  libraryID: "tv",
  number: "1",
  title: "One",
  now: {
    liveSourceID: "ch1",
    start: "2026-11-30T20:00:00Z",
    end: "2026-11-30T20:30:00Z",
    title: "Evening News",
  },
};
const stop = vi.fn();

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  stop.mockReset();
  vi.mocked(usePlayerHost).mockReturnValue({ attach: vi.fn(), detach: vi.fn(), stop });
  vi.mocked(fetchLiveSources).mockReset().mockResolvedValue([source]);
  vi.mocked(requestLiveTune)
    .mockReset()
    .mockResolvedValue({ liveSourceID: "ch1", url: "/live/ch1.m3u8" });
  vi.mocked(releaseLiveTune).mockReset();
  vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

function renderPlayer() {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter initialEntries={["/live/tv/ch1"]}>
        <Routes>
          <Route path="/live/:libraryId/:sourceId" element={<LivePlayerPage />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

describe("LivePlayerPage", () => {
  it("stops the docked player, tunes the source and plays its live window", async () => {
    const { container } = renderPlayer();
    expect(stop).toHaveBeenCalledTimes(1);
    expect(await screen.findByRole("heading", { name: "One" })).toBeInTheDocument();
    expect(await screen.findByText("Evening News")).toBeInTheDocument();
    expect(requestLiveTune).toHaveBeenCalledWith("ch1", expect.any(AbortSignal));
    const video = container.querySelector("video");
    await vi.waitFor(() => expect(video?.getAttribute("src")).toBe("/live/ch1.m3u8"));
    expect(screen.getByText("Live")).toBeInTheDocument();
    // No seek bar: the only slider is volume.
    expect(screen.getAllByRole("slider").map((el) => el.getAttribute("aria-label"))).toEqual([
      "Volume",
    ]);
  });

  it("hides the header and controls together when idle and shows them on pointer movement", async () => {
    const { container } = renderPlayer();
    const stage = container.querySelector(".bf-live-player") as HTMLElement;
    await vi.waitFor(() =>
      expect(container.querySelector("video")?.getAttribute("src")).toBe("/live/ch1.m3u8"),
    );
    const video = container.querySelector("video") as HTMLVideoElement;
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    fireEvent.pointerMove(stage);
    fireEvent.play(video);
    expect(stage).not.toHaveAttribute("data-idle");
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(stage).toHaveAttribute("data-idle");
    // The header and controls both live under the stage that carries the idle flag.
    expect(stage.querySelector(".bf-live-player-top")).not.toBeNull();
    expect(stage.querySelector(".bf-live-player-controls")).not.toBeNull();
    fireEvent.pointerMove(screen.getByRole("heading", { name: "One" }));
    expect(stage).not.toHaveAttribute("data-idle");
    // A touch tap on hidden chrome reveals it and leaves playback alone.
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(stage).toHaveAttribute("data-idle");
    const play = vi.spyOn(video, "play").mockResolvedValue();
    const pause = vi.spyOn(video, "pause").mockImplementation(() => {});
    // The setup already mocks play, so drop calls from tuning.
    play.mockClear();
    pause.mockClear();
    fireEvent.pointerDown(video, { pointerType: "touch" });
    fireEvent.click(video);
    expect(stage).not.toHaveAttribute("data-idle");
    expect(play).not.toHaveBeenCalled();
    expect(pause).not.toHaveBeenCalled();
    // With the chrome up, a tap toggles playback.
    fireEvent.pointerDown(video, { pointerType: "touch" });
    fireEvent.click(video);
    expect(play.mock.calls.length + pause.mock.calls.length).toBe(1);
    // A mouse click toggles playback even while the chrome is hidden.
    play.mockClear();
    pause.mockClear();
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(stage).toHaveAttribute("data-idle");
    fireEvent.pointerDown(video, { pointerType: "mouse" });
    fireEvent.click(video);
    expect(play.mock.calls.length + pause.mock.calls.length).toBe(1);
    // Paused, the chrome stays up.
    fireEvent.pause(video);
    await act(() => vi.advanceTimersByTimeAsync(3000));
    expect(stage).not.toHaveAttribute("data-idle");
  });

  it("names a busy refusal and tunes again on Try again", async () => {
    vi.mocked(requestLiveTune).mockRejectedValueOnce(new LiveTuneError("busy"));
    renderPlayer();
    expect(await screen.findByRole("alert")).toHaveTextContent("Every tuner is in use");
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await vi.waitFor(() => expect(requestLiveTune).toHaveBeenCalledTimes(2));
    expect(releaseLiveTune).toHaveBeenCalledWith("ch1");
  });

  it("offers no retry for a locked source", async () => {
    vi.mocked(requestLiveTune).mockRejectedValueOnce(new LiveTuneError("locked"));
    renderPlayer();
    expect(await screen.findByRole("alert")).toHaveTextContent("locked for this profile");
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("releases the tune when the player closes", async () => {
    const view = renderPlayer();
    await screen.findByRole("heading", { name: "One" });
    view.unmount();
    expect(releaseLiveTune).toHaveBeenCalledWith("ch1");
  });
});

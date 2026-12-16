import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { fetchMediaLyrics, type MediaLyrics } from "../lib/mediaDetail";
import { LyricsPanel, lineAt } from "./LyricsPanel";
import {
  handBack,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  seekGapless,
} from "./useGaplessAudio";

vi.mock("../lib/mediaDetail", () => ({ fetchMediaLyrics: vi.fn() }));
vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    handBack: vi.fn(actual.handBack),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
    pauseGapless: vi.fn(actual.pauseGapless),
    seekGapless: vi.fn(actual.seekGapless),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");
const fetchLyrics = vi.mocked(fetchMediaLyrics);

const synced: MediaLyrics = {
  synced: true,
  source: "sidecar-lrc",
  lines: [
    { startMs: 1000, text: "First" },
    { startMs: 4000, text: "Second" },
    { startMs: 8000, text: "Third" },
  ],
};

function pausedVideo(currentTime: number) {
  const video = document.createElement("video");
  Object.defineProperty(video, "paused", { value: true });
  video.currentTime = currentTime;
  return video;
}

async function renderPanel(lyrics: MediaLyrics | Error, video = pausedVideo(0), songScale = 1) {
  if (lyrics instanceof Error) fetchLyrics.mockRejectedValue(lyrics);
  else fetchLyrics.mockResolvedValue(lyrics);
  const videoRef = createRef<HTMLVideoElement>() as { current: HTMLVideoElement | null };
  videoRef.current = video;
  render(
    <I18nProvider>
      <LyricsPanel mediaID="media-1" videoRef={videoRef} songScale={songScale} />
    </I18nProvider>,
  );
  await act(async () => {});
  return video;
}

describe("LyricsPanel", () => {
  beforeEach(() => {
    fetchLyrics.mockReset();
    vi.mocked(handBack).mockImplementation(actualGapless.handBack);
    vi.mocked(heardTime).mockImplementation(actualGapless.heardTime);
    vi.mocked(isGaplessPlaying).mockImplementation(actualGapless.isGaplessPlaying);
    vi.mocked(pauseGapless).mockImplementation(actualGapless.pauseGapless);
    vi.mocked(seekGapless).mockImplementation(actualGapless.seekGapless);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("brightens the line playing now and dims the rest", async () => {
    const video = await renderPanel(synced, pausedVideo(5));
    expect(fetchLyrics).toHaveBeenCalledWith("media-1", expect.any(AbortSignal));
    expect(screen.getByRole("button", { name: "First" })).toHaveAttribute("data-state", "past");
    expect(screen.getByRole("button", { name: "Second" })).toHaveAttribute("data-state", "current");
    expect(screen.getByRole("button", { name: "Second" })).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("button", { name: "Third" })).toHaveAttribute("data-state", "upcoming");

    video.currentTime = 9;
    act(() => {
      video.dispatchEvent(new Event("seeked"));
    });
    expect(screen.getByRole("button", { name: "Third" })).toHaveAttribute("data-state", "current");
  });

  it("seeks to a line when it is clicked, in stream time under a tempo", async () => {
    const video = await renderPanel(synced, pausedVideo(0), 1.25);
    fireEvent.click(screen.getByRole("button", { name: "Third" }));
    expect(video.currentTime).toBeCloseTo(8 / 1.25);
  });

  it("shows plain lyrics as text", async () => {
    await renderPanel({
      synced: false,
      source: "metadata",
      lines: [{ text: "Verse one" }, { text: "" }, { text: "Chorus" }],
    });
    expect(screen.getByText("Verse one").tagName).toBe("P");
    expect(screen.getByText("Chorus")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("shows a loading skeleton while lyrics are being fetched", async () => {
    vi.useFakeTimers();
    let resolveLyrics!: (v: MediaLyrics) => void;
    fetchLyrics.mockReturnValue(
      new Promise<MediaLyrics>((resolve) => {
        resolveLyrics = resolve;
      }),
    );
    const { container } = render(
      <I18nProvider>
        <LyricsPanel mediaID="media-loading" />
      </I18nProvider>,
    );
    const loading = container.querySelector(".bf-lyrics.is-loading");
    expect(loading).toHaveAttribute("aria-busy", "true");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(119);
    });
    expect(container.querySelector(".bf-lyrics-skeleton-line")).toBeNull();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(container.querySelectorAll(".bf-lyrics-skeleton-line").length).toBeGreaterThan(0);

    await act(async () => {
      resolveLyrics(synced);
    });
    expect(container.querySelector(".bf-lyrics.is-loading")).toBeNull();
    expect(screen.getByRole("button", { name: "First" })).toBeInTheDocument();
  });

  it("says No lyrics with an icon when there are none", async () => {
    fetchLyrics.mockResolvedValueOnce({ synced: false, source: "", lines: [] });
    const { container } = render(
      <I18nProvider>
        <LyricsPanel mediaID="media-empty" />
      </I18nProvider>,
    );
    await act(async () => {});
    expect(screen.getByText("No lyrics")).toBeInTheDocument();
    expect(container.querySelector(".bf-lyrics.is-empty .bf-lyrics-empty-icon")).toBeTruthy();
  });

  it("says No lyrics when there are none", async () => {
    await renderPanel({ synced: false, source: "", lines: [] });
    expect(screen.getByText("No lyrics")).toBeInTheDocument();
  });

  it("says No lyrics when the read fails", async () => {
    await renderPanel(new Error("network"));
    expect(screen.getByText("No lyrics")).toBeInTheDocument();
  });

  it("tracks heardTime via rAF (waking on the 250ms check) and seeks via seekGapless when gapless plays on a paused shadow video", async () => {
    vi.useFakeTimers();
    let gaplessActive = false;
    let webAudioTime = 0;
    vi.mocked(isGaplessPlaying).mockImplementation((_v, id) => gaplessActive && id === "media-1");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);
    vi.mocked(seekGapless).mockImplementation(() => true);

    const video = pausedVideo(0);
    const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);
    await renderPanel(synced, video);
    expect(screen.getByRole("button", { name: "First" })).toHaveAttribute("data-state", "upcoming");

    // Start gapless playback while shadow <video> stays paused at 0; the 250ms wake timer kicks off rAF.
    gaplessActive = true;
    webAudioTime = 5;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(300);
    });
    expect(screen.getByRole("button", { name: "Second" })).toHaveAttribute("data-state", "current");

    // Clicking a lyric line seeks directly via seekGapless.
    fireEvent.click(screen.getByRole("button", { name: "Third" }));
    expect(seekGapless).toHaveBeenCalledWith(video, "media-1", 8);

    // Fallback when seekGapless returns false.
    vi.mocked(seekGapless).mockImplementation(() => false);
    vi.mocked(pauseGapless).mockClear();
    vi.mocked(handBack).mockClear();
    playSpy.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "First" }));
    expect(pauseGapless).toHaveBeenCalledWith(video, "media-1");
    expect(handBack).toHaveBeenCalledWith(video);
    expect(video.currentTime).toBe(1);
    expect(playSpy).toHaveBeenCalled();
  });
});

describe("lineAt", () => {
  it("finds the last line that has started", () => {
    expect(lineAt(synced.lines, 0)).toBe(-1);
    expect(lineAt(synced.lines, 1000)).toBe(0);
    expect(lineAt(synced.lines, 7999)).toBe(1);
    expect(lineAt(synced.lines, 60000)).toBe(2);
    expect(lineAt([], 5)).toBe(-1);
  });
});

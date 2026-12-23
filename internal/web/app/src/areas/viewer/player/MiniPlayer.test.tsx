import { takeViewerSeek } from "./viewerSeek";
import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Mic } from "lucide-react";
import { createRef, type RefObject } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { MediaCredit } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { holdMute, listenerMuted, releaseMute, setListenerMuted } from "./listenerMute";
import { MiniPlayer } from "./MiniPlayer";
import * as playerVolume from "./playerVolume";
import {
  heardDuration,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  seekGapless,
} from "./useGaplessAudio";
import { loadWaveform, resetWaveformCache, type WaveformInput } from "./useWaveform";
import * as viewerIntent from "./viewerIntent";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    heardDuration: vi.fn(actual.heardDuration),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
    pauseGapless: vi.fn(actual.pauseGapless),
    seekGapless: vi.fn(actual.seekGapless),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

beforeEach(() => resetWaveformCache());
afterEach(() => {
  vi.useRealTimers();
  vi.mocked(heardDuration).mockImplementation(actualGapless.heardDuration);
  vi.mocked(heardTime).mockImplementation(actualGapless.heardTime);
  vi.mocked(isGaplessPlaying).mockImplementation(actualGapless.isGaplessPlaying);
  vi.mocked(pauseGapless).mockImplementation(actualGapless.pauseGapless);
  vi.mocked(seekGapless).mockImplementation(actualGapless.seekGapless);
  vi.restoreAllMocks();
});

function mockWaveformFetch(byURL: Record<string, number[]>) {
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const points = byURL[String(input)];
    if (!points) return new Response("missing", { status: 404 });
    return new Response(JSON.stringify({ version: 1, points }), { status: 200 });
  });
}

function Mini({
  mediaID,
  waveform,
  durationSeconds,
  videoRef = createRef<HTMLVideoElement>(),
  artworkURL = "",
  fallbackIcon,
}: {
  artworkURL?: string;
  fallbackIcon?: typeof Mic;
  mediaID: string;
  waveform?: Omit<WaveformInput, "mediaID">;
  durationSeconds?: number;
  videoRef?: RefObject<HTMLVideoElement | null>;
}) {
  return (
    <I18nProvider initialLocale="en">
      <video ref={videoRef} />
      <MiniPlayer
        videoRef={videoRef}
        title="Long Weekend"
        credits={[]}
        artworkURL={artworkURL}
        fallbackIcon={fallbackIcon}
        mediaID={mediaID}
        songScale={1}
        durationSeconds={durationSeconds}
        onOpen={() => {}}
        onStop={() => {}}
        waveform={waveform}
      />
    </I18nProvider>
  );
}

describe("MiniPlayer waveform strip (CORE-2404)", () => {
  it("shows peaks the full player already cached without fetching again", async () => {
    const fetchMock = mockWaveformFetch({ "/w/a": [0.2, 0.8] });
    await loadWaveform("a", "/w/a");
    render(<Mini mediaID="a" waveform={{ infoMediaID: "a", url: "/w/a" }} />);

    const bar = screen.getByRole("slider", { name: "Playback position" });
    expect(bar).toHaveClass("has-waveform");
    expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("falls back to the plain strip when the waveform cannot load", async () => {
    mockWaveformFetch({});
    render(<Mini mediaID="a" waveform={{ infoMediaID: "a", url: "/w/a" }} />);
    await waitFor(() => expect(screen.queryByTestId("scrubber-waveform")).not.toBeInTheDocument());
    expect(screen.getByRole("slider", { name: "Playback position" })).not.toHaveClass(
      "has-waveform",
    );
  });

  it("shows the prefetched next track's peaks at once after advancing while docked", async () => {
    mockWaveformFetch({ "/w/a": [0.2, 0.5], "/w/b": [0.7, 0.3] });
    const waveform = { infoMediaID: "a", url: "/w/a", nextMediaID: "b", nextURL: "/w/b" };
    const view = render(<Mini mediaID="a" waveform={waveform} />);
    await waitFor(() =>
      expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder"),
    );
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalledTimes(2));

    view.rerender(<Mini mediaID="b" waveform={{}} />);
    expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder");
  });

  it("keeps the plain strip without a waveform", () => {
    render(<Mini mediaID="v" />);
    expect(screen.queryByTestId("scrubber-waveform")).not.toBeInTheDocument();
  });
});

describe("MiniPlayer seek strip (CORE-3340)", () => {
  it("seeks within the server's length, not a live transcode's encoded prefix, and marks viewer intent", () => {
    const intent = vi.spyOn(viewerIntent, "markViewerIntent");
    const videoRef = createRef<HTMLVideoElement>();
    render(<Mini mediaID="a" durationSeconds={200} videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    Object.defineProperty(video, "duration", { configurable: true, value: 20 });
    fireEvent(video, new Event("durationchange"));

    const bar = screen.getByRole("slider", { name: "Playback position" });
    expect(bar).toHaveAttribute("aria-valuemax", "200");
    fireEvent.keyDown(bar, { key: "End" });
    expect(video.currentTime).toBe(200);
    expect(takeViewerSeek(video)).toBe(200);
    expect(intent).toHaveBeenCalled();
  });
});

describe("MiniPlayer artist and album links (CORE-3349)", () => {
  const credits: MediaCredit[] = [
    {
      entityID: "p1",
      title: "Bon Iver",
      kind: "artist",
      archetype: "person",
      relation: "performer",
    },
    { entityID: "p2", title: "Guest", kind: "artist", archetype: "person", relation: "performer" },
    {
      entityID: "c1",
      title: "22, A Million",
      kind: "album",
      archetype: "container",
      relation: "in",
    },
  ];

  function Linked({ credits }: { credits: MediaCredit[] }) {
    const videoRef = createRef<HTMLVideoElement>();
    return (
      <MemoryRouter>
        <I18nProvider initialLocale="en">
          <video ref={videoRef} />
          <MiniPlayer
            videoRef={videoRef}
            title="10 dEAThbREasT"
            credits={credits}
            artworkURL="/art.jpg"
            mediaID="m"
            songScale={1}
            onOpen={() => {}}
            onStop={() => {}}
          />
        </I18nProvider>
      </MemoryRouter>
    );
  }

  it("links every credited person and the album, and the artwork to the album", () => {
    const { container } = render(<Linked credits={credits} />);
    expect(screen.getByRole("link", { name: "Bon Iver" })).toHaveAttribute("href", "/entity/p1");
    expect(screen.getByRole("link", { name: "Guest" })).toHaveAttribute("href", "/entity/p2");
    const albumLinks = screen.getAllByRole("link", { name: "22, A Million" });
    expect(albumLinks).toHaveLength(2);
    for (const link of albumLinks) expect(link).toHaveAttribute("href", "/entity/c1");
    const artwork = container.querySelector("a.bf-mini-artwork");
    expect(albumLinks).toContain(artwork);
    expect(artwork).toHaveAttribute("tabindex", "-1");
    expect(artwork).not.toHaveAttribute("aria-hidden");
  });

  it("keeps names plain when a credit names no Entity", () => {
    const { container } = render(
      <Linked credits={credits.map((credit) => ({ ...credit, entityID: "" }))} />,
    );
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("Bon Iver")).toBeInTheDocument();
    expect(container.querySelector("a.bf-mini-artwork")).toBeNull();
  });
});

describe("MiniPlayer artwork fallback", () => {
  it("draws the fallback icon when there is no artwork", () => {
    const { container } = render(<Mini mediaID="a" fallbackIcon={Mic} />);
    expect(container.querySelector(".bf-mini-artwork .bf-mini-artwork-icon")).not.toBeNull();
  });

  it("prefers the artwork over the fallback icon", () => {
    const { container } = render(<Mini mediaID="a" artworkURL="/a.jpg" fallbackIcon={Mic} />);
    expect(container.querySelector(".bf-mini-artwork img")).not.toBeNull();
    expect(container.querySelector(".bf-mini-artwork-icon")).toBeNull();
  });

  it("leaves the square empty without a fallback icon", () => {
    const { container } = render(<Mini mediaID="a" />);
    expect(container.querySelector(".bf-mini-artwork")?.childElementCount).toBe(0);
  });
});

describe("MiniPlayer gapless Web Audio playback", () => {
  it("shows playing state and advances progress from heardTime while the shadow <video> is paused", () => {
    vi.useFakeTimers();
    let gaplessActive = true;
    let webAudioTime = 12;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);

    const videoRef = createRef<HTMLVideoElement>();
    const { container } = render(<Mini mediaID="m2" durationSeconds={180} videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    Object.defineProperty(video, "paused", { configurable: true, value: true });

    expect(screen.getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(container.querySelector(".bf-mini-time")).toHaveTextContent("0:12 / 3:00");
    expect(screen.getByRole("slider", { name: "Playback position" })).toHaveAttribute(
      "aria-valuenow",
      "12",
    );

    webAudioTime = 65;
    act(() => {
      vi.advanceTimersByTime(250);
    });
    expect(container.querySelector(".bf-mini-time")).toHaveTextContent("1:05 / 3:00");
    expect(screen.getByRole("slider", { name: "Playback position" })).toHaveAttribute(
      "aria-valuenow",
      "65",
    );

    gaplessActive = false;
    act(() => {
      vi.advanceTimersByTime(250);
    });
    expect(screen.getByRole("button", { name: "Play" })).toBeInTheDocument();
  });

  it("pauses Web Audio via pauseGapless and syncs currentTime when video.paused is true", () => {
    let gaplessActive = true;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 34);
    vi.mocked(pauseGapless).mockImplementation(() => {
      gaplessActive = false;
    });

    const videoRef = createRef<HTMLVideoElement>();
    render(<Mini mediaID="m2" durationSeconds={180} videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    Object.defineProperty(video, "paused", { configurable: true, value: true });
    const pauseSpy = vi.spyOn(video, "pause").mockImplementation(() => {});
    const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);

    fireEvent.click(screen.getByRole("button", { name: "Pause" }));

    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(video.currentTime).toBe(34);
    expect(pauseSpy).toHaveBeenCalledOnce();
    expect(playSpy).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Play" })).toBeInTheDocument();
  });

  it("pauses gapless and resumes <video> when seeking a paused shadow <video>", () => {
    let gaplessActive = true;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 40);
    vi.mocked(pauseGapless).mockImplementation(() => {
      gaplessActive = false;
    });

    const videoRef = createRef<HTMLVideoElement>();
    render(<Mini mediaID="m2" durationSeconds={180} videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    Object.defineProperty(video, "paused", { configurable: true, value: true });
    const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);

    fireEvent.keyDown(screen.getByRole("slider", { name: "Playback position" }), {
      key: "ArrowRight",
    });

    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(video.currentTime).toBe(45);
    expect(playSpy).toHaveBeenCalledOnce();
  });

  it("falls back to heardDuration when video.duration is NaN during gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 30);
    vi.mocked(heardDuration).mockImplementation(() => 150);

    const videoRef = createRef<HTMLVideoElement>();
    const { container } = render(<Mini mediaID="m2" videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    Object.defineProperty(video, "duration", { configurable: true, value: Number.NaN });
    fireEvent(video, new Event("canplay"));

    expect(container.querySelector(".bf-mini-time")).toHaveTextContent("0:30 / 2:30");
    expect(screen.getByRole("slider", { name: "Playback position" })).toHaveAttribute(
      "aria-valuemax",
      "150",
    );
  });

  it("seeks via seekGapless and expands duration to heardDuration during gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 185);
    vi.mocked(heardDuration).mockImplementation(() => 200);
    vi.mocked(seekGapless).mockImplementation(() => true);

    const videoRef = createRef<HTMLVideoElement>();
    const { container } = render(<Mini mediaID="m2" durationSeconds={180} videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;

    expect(container.querySelector(".bf-mini-time")).toHaveTextContent("3:05 / 3:20");
    const slider = screen.getByRole("slider", { name: "Playback position" });
    expect(slider).toHaveAttribute("aria-valuemax", "200");
    vi.mocked(pauseGapless).mockClear();
    vi.mocked(seekGapless).mockClear();

    fireEvent.keyDown(slider, { key: "ArrowRight" });
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 190);
    expect(pauseGapless).not.toHaveBeenCalled();
  });
});

describe("MiniPlayer maximize control", () => {
  it("exposes an accessible Open player button with title and calls onOpen", () => {
    const videoRef = createRef<HTMLVideoElement>();
    const onOpen = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <video ref={videoRef} />
        <MiniPlayer
          videoRef={videoRef}
          title="Track One"
          credits={[]}
          artworkURL=""
          mediaID="m1"
          songScale={1}
          onOpen={onOpen}
          onStop={() => {}}
        />
      </I18nProvider>,
    );

    const openBtn = screen.getByRole("button", { name: "Open player" });
    expect(openBtn).toHaveAttribute("title", "Open player");
    expect(openBtn).toHaveClass("bf-mini-open");
    fireEvent.click(openBtn);
    expect(onOpen).toHaveBeenCalledTimes(1);
  });
});

describe("MiniPlayer mute control", () => {
  it("renders Mute button, toggles listenerMuted, updates aria-label and aria-pressed, and persists via savePlayerVolume", () => {
    const saveSpy = vi.spyOn(playerVolume, "savePlayerVolume");
    const videoRef = createRef<HTMLVideoElement>();
    render(<Mini mediaID="m1" videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    video.volume = 0.65;

    const muteBtn = screen.getByRole("button", { name: "Mute" });
    expect(muteBtn).toHaveClass("bf-mini-mute");
    expect(muteBtn).toHaveAttribute("title", "Mute");
    expect(muteBtn).toHaveAttribute("aria-pressed", "false");
    expect(listenerMuted(video)).toBe(false);

    fireEvent.click(muteBtn);

    expect(listenerMuted(video)).toBe(true);
    const unmuteBtn = screen.getByRole("button", { name: "Unmute" });
    expect(unmuteBtn).toHaveAttribute("title", "Unmute");
    expect(unmuteBtn).toHaveAttribute("aria-pressed", "true");
    expect(saveSpy).toHaveBeenLastCalledWith({ muted: true, volume: 0.65 });

    fireEvent.click(unmuteBtn);

    expect(listenerMuted(video)).toBe(false);
    expect(screen.getByRole("button", { name: "Mute" })).toHaveAttribute("aria-pressed", "false");
    expect(saveSpy).toHaveBeenLastCalledWith({ muted: false, volume: 0.65 });
  });

  it("toggles listenerMuted while shadow <video> mute is held for gapless playback", () => {
    const saveSpy = vi.spyOn(playerVolume, "savePlayerVolume");
    const videoRef = createRef<HTMLVideoElement>();
    render(<Mini mediaID="m1" videoRef={videoRef} />);
    const video = videoRef.current as HTMLVideoElement;
    video.volume = 0.8;
    holdMute(video);
    try {
      expect(video.muted).toBe(true);
      expect(listenerMuted(video)).toBe(false);

      fireEvent.click(screen.getByRole("button", { name: "Mute" }));
      expect(listenerMuted(video)).toBe(true);
      expect(screen.getByRole("button", { name: "Unmute" })).toHaveAttribute(
        "aria-pressed",
        "true",
      );
      expect(saveSpy).toHaveBeenLastCalledWith({ muted: true, volume: 0.8 });

      fireEvent.click(screen.getByRole("button", { name: "Unmute" }));
      expect(listenerMuted(video)).toBe(false);
      expect(screen.getByRole("button", { name: "Mute" })).toHaveAttribute("aria-pressed", "false");
      expect(saveSpy).toHaveBeenLastCalledWith({ muted: false, volume: 0.8 });
    } finally {
      releaseMute(video);
    }
  });

  it("syncs mute state on mount and when an external volumechange event fires", () => {
    const videoRef = createRef<HTMLVideoElement>();
    const view = render(
      <I18nProvider initialLocale="en">
        <video ref={videoRef} muted />
      </I18nProvider>,
    );
    const video = videoRef.current as HTMLVideoElement;
    expect(video.muted).toBe(true);

    view.rerender(
      <I18nProvider initialLocale="en">
        <video ref={videoRef} muted />
        <MiniPlayer
          videoRef={videoRef}
          title="Long Weekend"
          credits={[]}
          artworkURL=""
          mediaID="m1"
          songScale={1}
          onOpen={() => {}}
          onStop={() => {}}
        />
      </I18nProvider>,
    );

    expect(screen.getByRole("button", { name: "Unmute" })).toHaveAttribute("aria-pressed", "true");

    act(() => {
      setListenerMuted(video, false);
      fireEvent(video, new Event("volumechange"));
    });
    expect(screen.getByRole("button", { name: "Mute" })).toHaveAttribute("aria-pressed", "false");

    act(() => {
      setListenerMuted(video, true);
      fireEvent(video, new Event("volumechange"));
    });
    expect(screen.getByRole("button", { name: "Unmute" })).toHaveAttribute("aria-pressed", "true");
  });
});

it("steps through the queue and accumulates configured skips in song time", () => {
  const videoRef = createRef<HTMLVideoElement>();
  const previous = vi.fn(),
    next = vi.fn();
  const { container } = render(
    <I18nProvider initialLocale="en">
      <video ref={videoRef} />
      <MiniPlayer
        videoRef={videoRef}
        title="Book"
        credits={[]}
        artworkURL=""
        mediaID="book"
        songScale={2}
        durationSeconds={100}
        skipBack={15}
        skipForward={30}
        onPrevious={previous}
        onNext={next}
        onOpen={vi.fn()}
        onStop={vi.fn()}
      />
    </I18nProvider>,
  );
  const [prev, back, , forward, advance] = container.querySelectorAll(".bf-mini-controls button");
  fireEvent.click(prev);
  fireEvent.click(advance);
  expect(previous).toHaveBeenCalledOnce();
  expect(next).toHaveBeenCalledOnce();
  expect(back.getAttribute("aria-label")).toContain("15");
  expect(forward.getAttribute("aria-label")).toContain("30");
  fireEvent.click(back);
  expect(videoRef.current?.currentTime).toBe(0);
  fireEvent.click(forward);
  fireEvent.click(forward);
  expect(videoRef.current?.currentTime).toBe(30);
  fireEvent.click(back);
  expect(videoRef.current?.currentTime).toBe(22.5);
  fireEvent.click(forward);
  fireEvent.click(forward);
  expect(videoRef.current?.currentTime).toBe(50);
});

it("offers Start over for a standalone book without a previous item", () => {
  const ref = createRef<HTMLVideoElement>();
  render(<Mini mediaID="book" durationSeconds={100} videoRef={ref} />);
  ref.current!.currentTime = 63;
  fireEvent.click(screen.getByRole("button", { name: "Start over" }));
  expect(ref.current!.currentTime).toBe(0);
});

describe("mini player volume picker", () => {
  it("reveals the vertical slider, applies keyboard changes and dismisses on Escape", () => {
    const ref = createRef<HTMLVideoElement>();
    render(<Mini mediaID="track" videoRef={ref} />);
    const speaker = screen.getByRole("button", { name: "Mute" });
    expect(screen.queryByRole("slider", { name: "Volume" })).toBeNull();
    fireEvent(
      speaker,
      Object.assign(new MouseEvent("pointerover", { bubbles: true }), { pointerType: "mouse" }),
    );
    const slider = screen.getByRole("slider", { name: "Volume" });
    expect(slider).toHaveAttribute("aria-orientation", "vertical");
    fireEvent.keyDown(slider, { key: "ArrowDown" });
    expect(ref.current!.volume).toBeCloseTo(0.95);
    expect(playerVolume.loadPlayerVolume().volume).toBeCloseTo(0.95);
    fireEvent.keyDown(slider, { key: "Escape" });
    expect(screen.queryByRole("slider", { name: "Volume" })).toBeNull();
  });
  it("opens on a first touch without muting and closes outside", () => {
    const ref = createRef<HTMLVideoElement>();
    render(<Mini mediaID="track" videoRef={ref} />);
    const speaker = screen.getByRole("button", { name: "Mute" });
    fireEvent(
      speaker,
      Object.assign(new MouseEvent("pointerdown", { bubbles: true }), { pointerType: "touch" }),
    );
    fireEvent.click(speaker, { detail: 1 });
    expect(listenerMuted(ref.current!)).toBe(false);
    expect(screen.getByRole("slider", { name: "Volume" })).toBeVisible();
    fireEvent.pointerDown(document.body);
    expect(screen.queryByRole("slider", { name: "Volume" })).toBeNull();
  });
});

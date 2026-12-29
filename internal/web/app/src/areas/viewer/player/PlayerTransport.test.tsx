import { takeViewerSeek } from "./viewerSeek";
import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ComponentProps, createRef, type ReactNode, type RefObject, useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { type Locale, STRINGS } from "@/strings";
import { episodeCreditsRanges } from "../lib/transport";
import { PlayerTransport } from "./PlayerTransport";
import {
  INFO_OVERLAY_MS,
  INFO_OVERLAY_STORAGE_KEY,
  savePlaybackInfoOverlayEnabled,
} from "./playbackInfoOverlay";
import { getTrackChangeMotion, resetTrackChangeMotionForTest } from "./trackChangeMotion";
import { UpNextCard } from "./UpNextCard";
import {
  hasDecodedTrack,
  heardDuration,
  heardTime,
  isGaplessPlaying,
  pauseGapless,
  seekGapless,
} from "./useGaplessAudio";
import type { PlayerState } from "./usePlayer";
import { useUpNext } from "./useUpNext";
import { resetWaveformCache } from "./useWaveform";
import { lastViewerIntent } from "./viewerIntent";
import { foldPeaks } from "./WaveformBars";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    hasDecodedTrack: vi.fn(actual.hasDecodedTrack),
    heardDuration: vi.fn(actual.heardDuration),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
    pauseGapless: vi.fn(actual.pauseGapless),
    seekGapless: vi.fn(actual.seekGapless),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

const state: PlayerState = {
  phase: "playing",
  message: "",
  terminal: false,
  info: null,
  stream: { kind: "direct-play", url: "/api/media/token" },
  decision: "direct-play",
  markers: [],
  trickplay: null,
  trickplayBaseURL: "",
  hlsActive: false,
  tracksVersion: 0,
};

beforeEach(() => {
  HTMLElement.prototype.setPointerCapture = vi.fn();
  HTMLElement.prototype.releasePointerCapture = vi.fn();
  HTMLElement.prototype.hasPointerCapture = vi.fn(() => false);
});

afterEach(() => {
  vi.restoreAllMocks();
  Reflect.deleteProperty(document, "pictureInPictureEnabled");
  Reflect.deleteProperty(document, "pictureInPictureElement");
  Reflect.deleteProperty(document, "exitPictureInPicture");
  Reflect.deleteProperty(HTMLVideoElement.prototype, "requestPictureInPicture");
});

describe("PlayerTransport neighbours and Now Playing toggles (CORE-3216)", () => {
  it("names Previous and Next after their neighbours and shows them as visual labels", () => {
    render(
      <Harness
        extra={{
          onPreviousInQueue: vi.fn(),
          onNextInQueue: vi.fn(),
          previousTitle: "Opening Track",
          nextTitle: "Closing Track",
        }}
      />,
    );
    expect(screen.getByRole("button", { name: "Previous: Opening Track" })).toBeInTheDocument();
    const next = screen.getByRole("button", { name: "Next: Closing Track" });
    const tip = next.parentElement?.querySelector(".bf-neighbour-tip");
    expect(tip).toHaveAttribute("aria-hidden", "true");
    expect(tip).toHaveTextContent("Closing Track");
  });

  it("keeps the plain names when no neighbour title is known", () => {
    render(<Harness extra={{ onPreviousInQueue: vi.fn(), onNextInQueue: vi.fn() }} />);
    expect(screen.getByRole("button", { name: "Previous" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toBeInTheDocument();
    expect(document.querySelector(".bf-neighbour-tip")).toBeNull();
  });

  it("toggles OLED mode and the Up next list as pressed buttons", async () => {
    const onAmbientChange = vi.fn();
    const onUpNextToggle = vi.fn();
    render(
      <Harness extra={{ ambient: false, onAmbientChange, upNextOpen: true, onUpNextToggle }} />,
    );
    const ambient = screen.getByRole("button", { name: "OLED mode" });
    expect(ambient).toHaveAttribute("aria-pressed", "false");
    await userEvent.click(ambient);
    expect(onAmbientChange).toHaveBeenCalledWith(true);
    const list = screen.getByRole("button", { name: "Up next list" });
    expect(list).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(list);
    expect(onUpNextToggle).toHaveBeenCalledOnce();
  });

  it("hides both toggles when the page offers neither", () => {
    render(<Harness />);
    expect(screen.queryByRole("button", { name: "OLED mode" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Up next list" })).toBeNull();
  });

  it("arranges audio sessions into the 3-zone Studio transport layout with active Playlist state", () => {
    const { container } = render(
      <Harness
        playerState={{ ...state, info: { mediaClass: "audio", assets: {}, streams: [] } as never }}
        extra={{
          audioStage: true,
          shuffle: { on: false, onToggle: vi.fn() },
          repeat: { mode: "off", onCycle: vi.fn() },
          onPreviousInQueue: vi.fn(),
          onNextInQueue: vi.fn(),
          onAmbientChange: vi.fn(),
          onLyricsOpenChange: vi.fn(),
          upNextOpen: true,
          onUpNextToggle: vi.fn(),
        }}
      />,
    );

    const row = container.querySelector<HTMLElement>(".bf-controls.bf-transport-row");
    expect(row).toHaveClass("is-audio");

    const leftZone = row?.querySelector<HTMLElement>(".bf-transport-zone-left");
    const centerZone = row?.querySelector<HTMLElement>(".bf-primary-controls");
    const rightZone = row?.querySelector<HTMLElement>(".bf-transport-zone-right");
    expect(leftZone).not.toBeNull();
    expect(centerZone).not.toBeNull();
    expect(rightZone).not.toBeNull();

    expect(leftZone).toContainElement(screen.getByRole("button", { name: "Shuffle" }));
    expect(leftZone).toContainElement(screen.getByRole("button", { name: "Repeat off" }));
    expect(leftZone).toContainElement(screen.getByRole("button", { name: "OLED mode" }));
    expect(leftZone).toContainElement(screen.getByRole("button", { name: "Lyrics" }));

    expect(centerZone).toContainElement(screen.getByRole("button", { name: "Previous" }));
    expect(centerZone).toContainElement(screen.getByRole("button", { name: "Play" }));
    expect(centerZone).toContainElement(screen.getByRole("button", { name: "Next" }));

    const playlistBtn = screen.getByRole("button", { name: "Playlist" });
    expect(rightZone).toContainElement(screen.getByRole("slider", { name: "Volume" }));
    expect(rightZone).toContainElement(playlistBtn);
    expect(rightZone).toContainElement(screen.getByRole("button", { name: "Settings" }));
    expect(playlistBtn).toHaveClass("is-playlist-toggle");
    expect(playlistBtn).toHaveAttribute("aria-pressed", "true");
    expect(playlistBtn).toHaveAttribute("aria-pressed", "true");
  });
});

describe("PlayerTransport", () => {
  it("keeps the meta, seek, and single transport row hierarchy (CORE-1141)", () => {
    render(<Harness />);

    const title = screen.getByRole("heading", { name: "Long Weekend" });
    // Route detail lives in the Info overlay, not under the title (CORE-2011).
    expect(screen.queryByText("Direct play")).not.toBeInTheDocument();
    const seek = screen.getByRole("slider", { name: "Playback position" }).closest(".bf-scrub-row");
    const row = screen
      .getByRole("button", { name: "Back 10 seconds" })
      .closest(".bf-transport-row");
    const primary = screen
      .getByRole("button", { name: "Back 10 seconds" })
      .closest<HTMLElement>(".bf-primary-controls");

    if (!seek || !row || !primary) throw new Error("player hierarchy groups are missing");
    expect(row).toContainElement(primary);
    expect(row).toContainElement(screen.getByRole("slider", { name: "Volume" }));
    expect(row).toContainElement(screen.getByRole("button", { name: "Settings" }));
    expect(title.compareDocumentPosition(seek) & Node.DOCUMENT_POSITION_FOLLOWING).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING,
    );
    expect(seek.compareDocumentPosition(row) & Node.DOCUMENT_POSITION_FOLLOWING).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING,
    );
  });

  it("exposes a keyboard-operable fullscreen control", () => {
    Object.defineProperty(HTMLElement.prototype, "requestFullscreen", {
      configurable: true,
      value: vi.fn(),
    });
    Object.defineProperty(document, "exitFullscreen", {
      configurable: true,
      value: vi.fn(),
    });
    const requestFullscreen = vi
      .spyOn(HTMLElement.prototype, "requestFullscreen")
      .mockResolvedValue(undefined);
    const exitFullscreen = vi.spyOn(document, "exitFullscreen").mockResolvedValue(undefined);
    let fullscreenElement: Element | null = null;
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      get: () => fullscreenElement,
    });

    render(<Harness />);
    const stage = screen.getByTestId("stage");
    expect(screen.getByRole("slider", { name: "Playback position" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Fullscreen" }));
    expect(requestFullscreen).toHaveBeenCalled();

    fullscreenElement = stage;
    fireEvent(document, new Event("fullscreenchange"));
    fireEvent.click(screen.getByRole("button", { name: "Exit fullscreen" }));
    expect(exitFullscreen).toHaveBeenCalled();
  });

  it("shares the current playback offset", () => {
    const onShare = vi.fn();
    render(<Harness onShare={onShare} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "currentTime", { configurable: true, value: 83.8 });

    fireEvent.timeUpdate(video);
    fireEvent.click(screen.getByRole("button", { name: "Copy link at current time" }));

    expect(onShare).toHaveBeenCalledWith(83);
  });

  it("maps unmodified non-interactive keyboard shortcuts and clamps seek and volume", () => {
    Object.defineProperty(HTMLElement.prototype, "requestFullscreen", {
      configurable: true,
      value: vi.fn().mockResolvedValue(undefined),
    });
    Object.defineProperty(document, "fullscreenElement", {
      configurable: true,
      value: null,
    });
    const { play, pause, video } = renderHarnessVideo({
      currentTime: 5,
      duration: 100,
      volume: 0.98,
    });

    expect(dispatchKey(" ").defaultPrevented).toBe(true);
    expect(play).toHaveBeenCalledOnce();
    expect(dispatchKey("K").defaultPrevented).toBe(true);
    expect(pause).toHaveBeenCalledOnce();

    expect(dispatchKey("ArrowLeft").defaultPrevented).toBe(true);
    expect(video.currentTime).toBe(0);
    video.currentTime = 95;
    dispatchKey("ArrowRight");
    expect(video.currentTime).toBe(100);

    dispatchKey("ArrowUp");
    expect(video.volume).toBe(1);
    video.volume = 0.02;
    dispatchKey("ArrowDown");
    expect(video.volume).toBe(0);

    dispatchKey("f");
    expect(HTMLElement.prototype.requestFullscreen).toHaveBeenCalledOnce();
    video.volume = 0.65;
    dispatchKey("m");
    expect(video.muted).toBe(true);
    expect(video.volume).toBe(0.65);
    dispatchKey("m");
    expect(video.muted).toBe(false);
    expect(video.volume).toBe(0.65);
  });

  it("leaves modified, unknown, and interactive keyboard input native", () => {
    const { play, video } = renderHarnessVideo({ currentTime: 50, duration: 100 });
    const volume = screen.getByRole("slider", { name: "Volume" });

    const modified = dispatchKey("ArrowRight", { ctrlKey: true });
    expect(modified.defaultPrevented).toBe(false);
    expect(video.currentTime).toBe(50);

    const unknown = dispatchKey("Escape");
    expect(unknown.defaultPrevented).toBe(false);

    volume.focus();
    const sliderKey = dispatchKey("k");
    expect(sliderKey.defaultPrevented).toBe(false);
    expect(play).not.toHaveBeenCalled();

    const settingsButton = screen.getByRole("button", { name: "Settings" });
    settingsButton.focus();
    const buttonSpace = dispatchKey(" ", { code: "Space" });
    expect(buttonSpace.defaultPrevented).toBe(false);
    expect(play).not.toHaveBeenCalled();

    const editable = document.createElement("div");
    editable.setAttribute("contenteditable", "true");
    editable.tabIndex = 0;
    document.body.append(editable);
    editable.focus();
    const contenteditable = dispatchKey("k");
    expect(contenteditable.defaultPrevented).toBe(false);
    editable.remove();
  });

  it("toggles play/pause on Space when focused on scrubber or volume sliders", () => {
    const { play, pause } = renderHarnessVideo({ currentTime: 50, duration: 100 });
    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const volume = screen.getByRole("slider", { name: "Volume" });

    scrubber.focus();
    expect(dispatchKey(" ", { code: "Space" }).defaultPrevented).toBe(true);
    expect(play).toHaveBeenCalledOnce();

    volume.focus();
    expect(dispatchKey(" ", { code: "Space" }).defaultPrevented).toBe(true);
    expect(pause).toHaveBeenCalledOnce();
  });

  it("removes shortcut and gesture listeners on unmount", () => {
    const { stage, unmount, video } = renderHarnessVideo({ currentTime: 50, duration: 100 });
    mockStageRect(stage);
    unmount();

    expect(dispatchKey("ArrowRight").defaultPrevented).toBe(false);
    fireTouch(stage, "pointerdown", { pointerId: 1, clientX: 75, clientY: 50 });
    fireTouch(stage, "pointerup", { pointerId: 1, clientX: 75, clientY: 50 });
    expect(video.currentTime).toBe(50);
  });

  it("opens the keyboard shortcut sheet on ? and closes it on Escape (CORE-1682)", async () => {
    const onMenuOpenChange = vi.fn();
    render(<Harness onMenuOpenChange={onMenuOpenChange} skipBack={15} skipForward={30} />);

    expect(dispatchKey("?", { shiftKey: true }).defaultPrevented).toBe(true);
    const sheet = await screen.findByRole("dialog", { name: "Keyboard shortcuts" });
    expect(sheet).toHaveTextContent("Back or forward 10 seconds");
    expect(sheet).toHaveTextContent("Back 15 seconds");
    expect(sheet).toHaveTextContent("Forward 30 seconds");
    expect(screen.getByTestId("stage")).toContainElement(sheet);
    await waitFor(() => expect(onMenuOpenChange).toHaveBeenLastCalledWith(true));

    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(onMenuOpenChange).toHaveBeenLastCalledWith(false);
  });

  it("omits the fullscreen shortcut from the sheet on the audio stage (CORE-3144)", async () => {
    render(<Harness extra={{ audioStage: true }} />);
    dispatchKey("?", { shiftKey: true });
    const sheet = await screen.findByRole("dialog", { name: "Keyboard shortcuts" });
    expect(sheet).toHaveTextContent("Mute");
    expect(sheet).not.toHaveTextContent(/fullscreen/i);
  });

  it("marks shuffle and repeat as on with a dot as well as colour (CORE-3144)", () => {
    const { rerender } = render(
      <Harness
        extra={{
          shuffle: { on: false, onToggle: vi.fn() },
          repeat: { mode: "off", onCycle: vi.fn() },
        }}
      />,
    );
    expect(document.querySelectorAll(".bf-control-dot")).toHaveLength(0);
    rerender(
      <Harness
        extra={{
          shuffle: { on: true, onToggle: vi.fn() },
          repeat: { mode: "all", onCycle: vi.fn() },
        }}
      />,
    );
    expect(document.querySelectorAll(".bf-control-dot")).toHaveLength(2);
  });

  it("offers the track-change motion styles for audio items only (CORE-2331, CORE-2332)", async () => {
    window.localStorage.clear();
    resetTrackChangeMotionForTest();
    const user = userEvent.setup();
    const view = renderHarnessVideo();
    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.queryByRole("combobox", { name: "Track change words" })).toBeNull();
    view.unmount();

    renderHarnessVideo({
      playerState: { ...state, info: { mediaClass: "audio" } as PlayerState["info"] },
    });
    await user.click(screen.getByRole("button", { name: "Settings" }));
    const words = screen.getByRole("combobox", { name: "Track change words" });
    const art = screen.getByRole("combobox", { name: "Track change artwork" });
    expect(words).toHaveTextContent("Mix");
    expect(art).toHaveTextContent("Mix");
    await user.click(words);
    await user.click(await screen.findByRole("option", { name: "Split-flap" }));
    await user.click(art);
    await user.click(await screen.findByRole("option", { name: "Dissolve" }));
    expect(getTrackChangeMotion()).toEqual({ words: "flap", art: "dissolve" });
    expect(JSON.parse(window.localStorage.getItem("beamfall.trackChangeMotion")!)).toEqual({
      words: "flap",
      art: "dissolve",
    });
    expect(words).toHaveTextContent("Split-flap");
    window.localStorage.clear();
    resetTrackChangeMotionForTest();
  });

  it("mirrors live volume and speed, exposes their values, and restores muted volume", async () => {
    const { video } = renderHarnessVideo({ volume: 0.4, playbackRate: 1 });
    const user = userEvent.setup();
    const volume = screen.getByRole("slider", { name: "Volume" });
    await user.click(screen.getByRole("button", { name: "Settings" }));
    const speed = screen.getByRole("combobox", { name: "Playback speed" });

    expect(volume).toHaveAttribute("aria-valuetext", "40% volume");
    fireEvent.change(volume, { target: { value: "0.8" } });
    expect(video.volume).toBe(0.8);

    video.volume = 0.35;
    fireEvent(video, new Event("volumechange"));
    expect(volume).toHaveValue("0.35");

    await user.click(speed);
    await user.click(await screen.findByRole("option", { name: "1.5×" }));
    expect(video.playbackRate).toBe(1.5);
    video.playbackRate = 0.75;
    fireEvent(video, new Event("ratechange"));
    expect(speed).toHaveTextContent("0.75×");

    fireEvent.click(screen.getByRole("button", { name: "Mute" }));
    expect(video.muted).toBe(true);
    expect(video.volume).toBe(0.35);
    fireEvent.click(screen.getByRole("button", { name: "Unmute" }));
    expect(video.muted).toBe(false);
    expect(video.volume).toBe(0.35);
  });

  it("renders an honest disabled Picture in Picture state when unavailable", () => {
    render(<Harness />);

    expect(screen.getByRole("button", { name: "Picture in Picture" })).toBeDisabled();
    expect(screen.getByText("Picture in Picture is unavailable in this browser.")).toBeVisible();
  });

  it("tracks Picture in Picture entry, exit, and browser leave events", async () => {
    let pictureInPictureElement: Element | null = null;
    Object.defineProperty(document, "pictureInPictureEnabled", {
      configurable: true,
      value: true,
    });
    Object.defineProperty(document, "pictureInPictureElement", {
      configurable: true,
      get: () => pictureInPictureElement,
    });
    Object.defineProperty(HTMLVideoElement.prototype, "requestPictureInPicture", {
      configurable: true,
      value: vi.fn(function (this: HTMLVideoElement) {
        pictureInPictureElement = this;
        this.dispatchEvent(new Event("enterpictureinpicture"));
        return Promise.resolve({});
      }),
    });
    Object.defineProperty(document, "exitPictureInPicture", {
      configurable: true,
      value: vi.fn(() => {
        pictureInPictureElement?.dispatchEvent(new Event("leavepictureinpicture"));
        pictureInPictureElement = null;
        return Promise.resolve();
      }),
    });
    const { video } = renderHarnessVideo();

    const enter = await screen.findByRole("button", { name: "Picture in Picture" });
    await waitFor(() => expect(enter).toBeEnabled());
    fireEvent.click(enter);
    await screen.findByRole("button", { name: "Exit Picture in Picture" });

    fireEvent.click(screen.getByRole("button", { name: "Exit Picture in Picture" }));
    await screen.findByRole("button", { name: "Picture in Picture" });
    expect(document.exitPictureInPicture).toHaveBeenCalledOnce();

    pictureInPictureElement = video;
    fireEvent(video, new Event("enterpictureinpicture"));
    expect(screen.getByRole("button", { name: "Exit Picture in Picture" })).toBeVisible();
    pictureInPictureElement = null;
    fireEvent(video, new Event("leavepictureinpicture"));
    expect(screen.getByRole("button", { name: "Picture in Picture" })).toBeVisible();
  });

  it("reports Picture in Picture rejection without claiming an active state", async () => {
    Object.defineProperty(document, "pictureInPictureEnabled", {
      configurable: true,
      value: true,
    });
    Object.defineProperty(document, "pictureInPictureElement", {
      configurable: true,
      value: null,
    });
    Object.defineProperty(document, "exitPictureInPicture", {
      configurable: true,
      value: vi.fn().mockResolvedValue(undefined),
    });
    Object.defineProperty(HTMLVideoElement.prototype, "requestPictureInPicture", {
      configurable: true,
      value: vi.fn().mockRejectedValue(new Error("denied")),
    });
    render(<Harness />);

    const button = screen.getByRole("button", { name: "Picture in Picture" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Picture in Picture could not be started.",
    );
    expect(button).toHaveAccessibleName("Picture in Picture");
  });

  it("reports Picture in Picture exit rejection without claiming it stopped", async () => {
    let pictureInPictureElement: Element | null = null;
    Object.defineProperty(document, "pictureInPictureEnabled", {
      configurable: true,
      value: true,
    });
    Object.defineProperty(document, "pictureInPictureElement", {
      configurable: true,
      get: () => pictureInPictureElement,
    });
    Object.defineProperty(HTMLVideoElement.prototype, "requestPictureInPicture", {
      configurable: true,
      value: vi.fn(function (this: HTMLVideoElement) {
        pictureInPictureElement = this;
        this.dispatchEvent(new Event("enterpictureinpicture"));
        return Promise.resolve({});
      }),
    });
    Object.defineProperty(document, "exitPictureInPicture", {
      configurable: true,
      value: vi.fn().mockRejectedValue(new Error("denied")),
    });
    render(<Harness />);

    const enter = screen.getByRole("button", { name: "Picture in Picture" });
    await waitFor(() => expect(enter).toBeEnabled());
    fireEvent.click(enter);

    const exit = await screen.findByRole("button", { name: "Exit Picture in Picture" });
    fireEvent.click(exit);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Picture in Picture could not be exited.",
    );
    expect(exit).toHaveAccessibleName("Exit Picture in Picture");
  });

  it("double-taps either stage half to seek with accumulation and excludes controls", () => {
    let now = 1_000;
    vi.spyOn(Date, "now").mockImplementation(() => now);
    const { stage, video } = renderHarnessVideo({ currentTime: 50, duration: 100 });
    mockStageRect(stage);

    tap(stage, 75, 1);
    now += 100;
    tap(stage, 75, 2);
    expect(video.currentTime).toBe(60);
    now += 100;
    tap(stage, 75, 3);
    expect(video.currentTime).toBe(70);
    expect(screen.getByText("Forward 20 seconds")).toBeVisible();

    now += 500;
    tap(stage, 25, 4);
    now += 100;
    tap(stage, 25, 5);
    expect(video.currentTime).toBe(60);

    const control = screen.getByRole("button", { name: "Play" });
    now += 500;
    tap(control, 75, 6);
    now += 100;
    tap(control, 75, 7);
    expect(video.currentTime).toBe(60);
    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    now += 500;
    tap(scrubber, 75, 8);
    now += 100;
    tap(scrubber, 75, 9);
    expect(video.currentTime).toBe(60);
  });

  it("uses only threshold-crossing right-half vertical swipes and clamps volume", () => {
    const { stage, video } = renderHarnessVideo({ volume: 0.5 });
    mockStageRect(stage);

    fireTouch(stage, "pointerdown", { pointerId: 1, clientX: 75, clientY: 60 });
    fireTouch(stage, "pointermove", { pointerId: 1, clientX: 75, clientY: 40 });
    expect(video.volume).toBe(0.5);
    fireTouch(stage, "pointermove", { pointerId: 1, clientX: 75, clientY: -20 });
    expect(video.volume).toBe(1);
    fireTouch(stage, "pointerup", { pointerId: 1, clientX: 75, clientY: -20 });

    video.volume = 0.5;
    fireTouch(stage, "pointerdown", { pointerId: 2, clientX: 75, clientY: 40 });
    fireTouch(stage, "pointermove", { pointerId: 2, clientX: 75, clientY: 140 });
    expect(video.volume).toBe(0);

    video.volume = 0.5;
    fireTouch(stage, "pointerdown", { pointerId: 3, clientX: 25, clientY: 60 });
    fireTouch(stage, "pointermove", { pointerId: 3, clientX: 25, clientY: 0 });
    expect(video.volume).toBe(0.5);
  });

  it("gives every icon-only transport button a non-empty accessible name (CORE-0045)", () => {
    const { container } = render(<Harness onShare={vi.fn()} />);

    const icons = [...container.querySelectorAll<HTMLButtonElement>("button.is-icon")];
    // back, play/pause, forward, previous/next chapter, mute, share, settings, PiP, fullscreen
    expect(icons).toHaveLength(10);
    for (const button of icons) {
      expect(button.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
      expect(button.getAttribute("aria-label")?.trim()).toBeTruthy();
      expect(button.querySelector(".sr-only")?.textContent?.trim()).toBeTruthy();
      expect(screen.getByRole("button", { name: button.getAttribute("aria-label") ?? "" })).toBe(
        button,
      );
    }
  });

  const settingsLabel = {
    en: "Settings",
    fr: "Réglages",
    de: "Einstellungen",
    es: "Ajustes",
    pt: "Configurações",
  } as const;

  it.each([
    ["en", "Volume", "Playback speed", "Picture in Picture"],
    ["fr", "Volume", "Vitesse de lecture", "Image dans l’image"],
    ["de", "Lautstärke", "Wiedergabegeschwindigkeit", "Bild-in-Bild"],
    ["es", "Volumen", "Velocidad de reproducción", "Imagen en imagen"],
    ["pt", "Volume", "Velocidade de reprodução", "Imagem em imagem"],
  ] as const)("localizes accessible player controls for %s", async (locale, volume, speed, pip) => {
    render(<Harness locale={locale} />);

    expect(screen.getByRole("slider", { name: volume })).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: settingsLabel[locale] }));
    expect(screen.getByRole("combobox", { name: speed })).toBeVisible();
    expect(screen.getByRole("button", { name: pip })).toBeVisible();
  });
  it.each([
    ["en", "Playback position", "1 minute 1 second of 1 hour 2 minutes 5 seconds"],
    ["fr", "Position de lecture", "1 minute 1 seconde sur 1 heure 2 minutes 5 secondes"],
    ["de", "Wiedergabeposition", "1 Minute 1 Sekunde von 1 Stunde 2 Minuten 5 Sekunden"],
    ["es", "Posición de reproducción", "1 minuto 1 segundo de 1 hora 2 minutos 5 segundos"],
    ["pt", "Posição de reprodução", "1 minuto 1 segundo de 1 hora 2 minutos 5 segundos"],
  ] as const)("announces the scrubber time in %s (CORE-0557)", (locale, name, spoken) => {
    const { video } = renderHarnessVideo({ currentTime: 61, duration: 3725, locale });
    fireEvent.timeUpdate(video);

    expect(screen.getByRole("slider", { name })).toHaveAttribute("aria-valuetext", spoken);
  });

  it("spans the probed duration while a transcode is still encoding (CORE-2314)", () => {
    const { video } = renderHarnessVideo({
      currentTime: 100,
      duration: 268,
      playerState: {
        ...state,
        info: { timeline: { durationSeconds: 7200 } } as PlayerState["info"],
      },
    });
    fireEvent.timeUpdate(video);
    fireEvent.durationChange(video);

    expect(screen.getByRole("slider", { name: "Playback position" })).toHaveAttribute(
      "aria-valuetext",
      expect.stringContaining("2 hours"),
    );
    expect(screen.getByText("-1:58:20")).toBeInTheDocument();

    // A forward skip past the encoded part targets the real timeline.
    video.currentTime = 260;
    dispatchKey("ArrowRight");
    expect(video.currentTime).toBeGreaterThan(260);
  });

  it("previews a scrubber drag and seeks once on release (CORE-1360)", () => {
    const { video } = renderHarnessVideo({ currentTime: 10, duration: 100 });
    const seeks: number[] = [];
    let time = 10;
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => time,
      set: (value: number) => {
        time = value;
        seeks.push(value);
      },
    });
    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const control = scrubber.closest(".bf-slider-control") as HTMLElement;
    mockStageRect(control);

    fireMouse(control, "pointerdown", 20);
    fireMouse(document, "pointermove", 40);
    fireMouse(document, "pointermove", 60);
    expect(seeks).toEqual([]);
    expect(scrubber).toHaveAttribute("aria-valuetext", expect.stringContaining("1 minute"));
    expect(screen.getAllByText("1:00").length).toBeGreaterThan(0);
    // Playback moving on underneath does not pull the previewed thumb back.
    fireEvent.timeUpdate(video);
    expect(scrubber).toHaveAttribute("aria-valuetext", expect.stringContaining("1 minute"));

    const beforeRelease = performance.now();
    fireMouse(document, "pointerup", 60);
    expect(seeks).toEqual([60]);
    // The seek marks the viewer's intent, so a Watch Party sends it however long the drag took.
    expect(lastViewerIntent()).toBeGreaterThanOrEqual(beforeRelease);
  });

  it("seeks on a touch tap of the scrubber (CORE-1360)", () => {
    const { video } = renderHarnessVideo({ currentTime: 10, duration: 100 });
    const seeks: number[] = [];
    let time = 10;
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => time,
      set: (value: number) => {
        time = value;
        seeks.push(value);
      },
    });
    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const control = scrubber.closest(".bf-slider-control") as HTMLElement;
    mockStageRect(control);
    const touch = { identifier: 0, clientX: 20, clientY: 5 };

    // A finger fires touchstart and pointerdown at the same spot; the slider
    // skips its own commit for that pair, so the release must still seek.
    fireEvent.touchStart(control, { changedTouches: [touch], touches: [touch] });
    fireTouch(control, "pointerdown", { pointerId: 2, clientX: 20, clientY: 5 });
    fireTouch(control, "pointerup", { pointerId: 2, clientX: 20, clientY: 5 });
    fireEvent.touchEnd(control, { changedTouches: [touch], touches: [] });
    expect(seeks).toEqual([20]);
  });

  it("seeks straight away on scrubber keyboard steps (CORE-1360)", () => {
    const { video } = renderHarnessVideo({ currentTime: 50, duration: 100 });
    const scrubber = screen.getByRole("slider", { name: "Playback position" });

    fireEvent.keyDown(scrubber, { key: "ArrowRight" });
    expect(video.currentTime).toBe(55);
    fireEvent.keyDown(scrubber, { key: "End" });
    expect(video.currentTime).toBe(100);
  });

  it("routes button and keyboard seeks through the directional intervals", () => {
    render(<Harness skipBack={15} skipForward={30} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "duration", { configurable: true, value: 600 });
    video.currentTime = 100;

    expect(dispatchKey("ArrowRight").defaultPrevented).toBe(true);
    expect(video.currentTime).toBe(130);
    dispatchKey("ArrowLeft");
    expect(video.currentTime).toBe(115);
    fireEvent.click(screen.getByRole("button", { name: "Forward 30 seconds" }));
    expect(video.currentTime).toBe(145);
    expect(takeViewerSeek(video)).toBe(145);
    fireEvent.click(screen.getByRole("button", { name: "Back 15 seconds" }));
    expect(video.currentTime).toBe(130);
  });

  it("offers a Version menu for two or more Versions and reports the pick (CORE-1676)", async () => {
    const onSelectVersion = vi.fn();
    const user = userEvent.setup();
    render(
      <Harness
        onSelectVersion={onSelectVersion}
        playerState={{
          ...state,
          info: {
            versions: [
              { id: "v-default", label: "", selected: true },
              { id: "v-uhd", label: "4K", hdr: "hdr10", selected: false },
            ],
          } as PlayerState["info"],
        }}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Settings" }));
    const version = screen.getByRole("combobox", { name: "Version" });
    expect(version).toHaveTextContent("Default");

    await user.click(version);
    await user.click(await screen.findByRole("option", { name: "4K" }));
    expect(onSelectVersion).toHaveBeenCalledWith("v-uhd");
  });

  it("shows no Version menu for a single Version (CORE-1676)", async () => {
    const user = userEvent.setup();
    render(
      <Harness
        onSelectVersion={vi.fn()}
        playerState={{
          ...state,
          info: {
            versions: [{ id: "v-default", label: "", selected: true }],
          } as PlayerState["info"],
        }}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.queryByRole("combobox", { name: "Version" })).not.toBeInTheDocument();
  });

  it("offers the sleep timer row in the video settings sheet (CORE-3696)", async () => {
    const user = userEvent.setup();
    const sleepTimer = vi.fn((_container: unknown, side: string) => (
      <button type="button" data-side={side}>
        Sleep timer row
      </button>
    ));
    render(<Harness extra={{ sleepTimer }} />);
    expect(screen.queryByRole("button", { name: "Sleep timer row" })).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.getByRole("button", { name: "Sleep timer row" })).toBeInTheDocument();
    expect(sleepTimer).toHaveBeenCalled();
    expect(sleepTimer.mock.calls.at(-1)?.[0]).toHaveProperty("current");
  });

  it("leaves the sleep timer to the listening controls on the audio stage (CORE-3696)", async () => {
    const user = userEvent.setup();
    const sleepTimer = vi.fn(() => <button type="button">Sleep timer row</button>);
    render(
      <Harness
        extra={{ audioStage: true, sleepTimer }}
        playerState={{ ...state, info: { mediaClass: "audio", assets: {}, streams: [] } as never }}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.queryByRole("button", { name: "Sleep timer row" })).not.toBeInTheDocument();
    expect(sleepTimer).not.toHaveBeenCalled();
  });

  it("reports the menu closed when the transport unmounts", async () => {
    const onMenuOpenChange = vi.fn();
    const view = render(<Harness onMenuOpenChange={onMenuOpenChange} />);
    await userEvent.click(screen.getByRole("button", { name: "Settings" }));
    await waitFor(() => expect(onMenuOpenChange).toHaveBeenLastCalledWith(true));

    view.unmount();
    expect(onMenuOpenChange).toHaveBeenLastCalledWith(false);
  });
});

describe("PlayerTransport waveform seek bar (CORE-2401)", () => {
  beforeEach(() => resetWaveformCache());

  function audioState(
    mediaID: string,
    waveform?: string,
    next?: { mediaID: string; waveform: string },
  ) {
    return {
      ...state,
      mediaID,
      info: {
        mediaClass: "audio",
        assets: waveform ? { waveform } : {},
        next: next ? { mediaID: next.mediaID, assets: { waveform: next.waveform } } : null,
      },
    } as unknown as PlayerState;
  }

  function mockWaveformFetch(byURL: Record<string, number[] | null>) {
    return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const points = byURL[String(input)];
      if (!points) return new Response("missing", { status: 404 });
      return new Response(JSON.stringify({ version: 1, points }), { status: 200 });
    });
  }

  it("draws the track's peaks inside the accessible seek slider", async () => {
    const fetchMock = mockWaveformFetch({ "/w/a": [0.1, 0.9, 0.4] });
    render(<Harness mediaID="a" playerState={audioState("a", "/w/a")} />);

    const slider = screen.getByRole("slider", { name: "Playback position" });
    await waitFor(() =>
      expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder"),
    );
    expect(slider.closest(".bf-scrub-wrap")).toHaveClass("has-waveform");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("falls back to the plain bar when the waveform cannot load", async () => {
    mockWaveformFetch({});
    render(<Harness mediaID="a" playerState={audioState("a", "/w/a")} />);

    // Placeholder while loading, then the plain bar.
    expect(screen.getByTestId("scrubber-waveform")).toHaveClass("is-placeholder");
    await waitFor(() => expect(screen.queryByTestId("scrubber-waveform")).not.toBeInTheDocument());
    const slider = screen.getByRole("slider", { name: "Playback position" });
    expect(slider.closest(".bf-scrub-wrap")).not.toHaveClass("has-waveform");
  });

  it("keeps the plain bar for media without a waveform", () => {
    const fetchMock = mockWaveformFetch({});
    render(<Harness mediaID="v" playerState={{ ...state, mediaID: "v" } as PlayerState} />);
    expect(screen.queryByTestId("scrubber-waveform")).not.toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("shows the prefetched next track's peaks at once after an advance", async () => {
    mockWaveformFetch({ "/w/a": [0.2, 0.5], "/w/b": [0.7, 0.3] });
    const view = render(
      <Harness
        mediaID="a"
        playerState={audioState("a", "/w/a", { mediaID: "b", waveform: "/w/b" })}
      />,
    );
    await waitFor(() =>
      expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder"),
    );

    // The route moved to b while the player state still describes a.
    view.rerender(
      <Harness
        mediaID="b"
        playerState={audioState("a", "/w/a", { mediaID: "b", waveform: "/w/b" })}
      />,
    );
    expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder");
  });

  it("keeps the waveform layout while the next track's info loads", async () => {
    mockWaveformFetch({ "/w/a": [0.2, 0.5] });
    const view = render(<Harness mediaID="a" playerState={audioState("a", "/w/a")} />);
    await waitFor(() =>
      expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder"),
    );

    // usePlayer resets to emptyState(), which describes no Media yet.
    view.rerender(<Harness mediaID="c" playerState={{ ...state, info: null, phase: "loading" }} />);
    expect(screen.getByTestId("scrubber-waveform")).toHaveClass("is-placeholder");
  });

  it("folds peaks into bars keeping each bucket's maximum", () => {
    expect(foldPeaks([0.1, 0.9, 0.2, 0.3], 2)).toEqual([0.9, 0.3]);
    expect(foldPeaks([], 3)).toEqual([0.06, 0.06, 0.06]);
    expect(foldPeaks([0.5], 2)).toEqual([0.5, 0.5]);
  });
});

describe("CORE-5285 authored credits through exact EOF", () => {
  const duration = 100;
  const markers = [
    { segmentKind: "credits", title: "Credits", startSeconds: 60, endSeconds: duration },
    { segmentKind: "", title: "First ending studio bumper", startSeconds: 92, endSeconds: 96 },
    {
      segmentKind: "",
      title: "Second ending studio bumper",
      startSeconds: 96,
      endSeconds: duration,
    },
  ];
  const credits = episodeCreditsRanges(markers, duration);
  const next = {
    mediaID: "next-episode",
    title: "Next episode",
    streams: state.stream ? [state.stream] : [],
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function Overlay({
    videoRef,
    onAdvance,
    onAutoAdvance,
  }: {
    videoRef: RefObject<HTMLVideoElement | null>;
    onAdvance: () => void;
    onAutoAdvance: () => void;
  }) {
    const card = useUpNext({
      videoRef,
      mediaID: "episode",
      next,
      credits,
      autoplay: true,
      onAdvance,
      onAutoAdvance,
    });
    return card.visible ? (
      <UpNextCard
        title={card.title}
        countdown={card.countdown}
        onPlay={card.advance}
        onDismiss={card.dismiss}
      />
    ) : null;
  }

  function mount() {
    const onAdvance = vi.fn();
    const onAutoAdvance = vi.fn();
    const { video } = renderHarnessVideo({
      currentTime: 94,
      duration,
      playerState: { ...state, markers },
      renderOverlay: (videoRef) => (
        <Overlay videoRef={videoRef} onAdvance={onAdvance} onAutoAdvance={onAutoAdvance} />
      ),
    });
    act(() => {
      void video.play();
      fireEvent.timeUpdate(video);
    });
    expect(screen.getByRole("region", { name: "Up Next" })).toBeVisible();
    return { video, onAdvance, onAutoAdvance };
  }

  function finish(video: HTMLVideoElement) {
    Object.defineProperty(video, "ended", { configurable: true, value: true });
    fireEvent.ended(video);
  }

  it("keeps Dismiss through Skip Credits at the authored end after both ending bumpers", () => {
    const { video, onAdvance, onAutoAdvance } = mount();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    video.currentTime = 98;
    fireEvent.timeUpdate(video);
    fireEvent.click(screen.getByRole("button", { name: "Skip Credits" }));
    expect(video.currentTime).toBe(duration);
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    finish(video);
    act(() => vi.advanceTimersByTime(10_000));
    expect(screen.queryByRole("region", { name: "Up Next" })).not.toBeInTheDocument();
    expect(onAdvance).not.toHaveBeenCalled();
    expect(onAutoAdvance).not.toHaveBeenCalled();
  });

  it.each([true, false])("advances once when EOF before timer is %s", (eofFirst) => {
    const { video, onAdvance, onAutoAdvance } = mount();
    act(() => vi.advanceTimersByTime(9000));
    expect(onAdvance).not.toHaveBeenCalled();
    act(() => {
      if (eofFirst) {
        video.currentTime = duration;
        finish(video);
      }
      vi.advanceTimersByTime(1000);
      video.currentTime = duration;
      finish(video);
      vi.advanceTimersByTime(10_000);
    });
    expect(onAdvance).toHaveBeenCalledExactlyOnceWith(next);
    expect(onAutoAdvance).toHaveBeenCalledExactlyOnceWith(next);
    expect(screen.queryByRole("region", { name: "Up Next" })).not.toBeInTheDocument();
  });
});

function Harness({
  onShare,
  onMenuOpenChange,
  skipBack,
  skipForward,
  locale = "en",
  onSelectVersion,
  playerState = state,
  mediaID,
  extra,
  renderOverlay,
}: {
  onShare?: (seconds: number) => void;
  onMenuOpenChange?: (open: boolean) => void;
  skipBack?: number;
  skipForward?: number;
  locale?: Locale;
  onSelectVersion?: (versionID: string) => void;
  playerState?: PlayerState;
  mediaID?: string;
  extra?: Partial<ComponentProps<typeof PlayerTransport>>;
  renderOverlay?: (videoRef: RefObject<HTMLVideoElement | null>) => ReactNode;
}) {
  const videoRef = createRef<HTMLVideoElement>();
  const hlsRef = createRef<null>();
  const stageRef = useRef<HTMLDivElement | null>(null);
  return (
    <I18nProvider initialLocale={locale}>
      <div ref={stageRef} data-testid="stage">
        <video data-testid="video" ref={videoRef} />
        {renderOverlay?.(videoRef)}
        <PlayerTransport
          videoRef={videoRef}
          hlsRef={hlsRef}
          state={playerState}
          stageRef={stageRef}
          mediaTitle="Long Weekend"
          onShare={onShare}
          onMenuOpenChange={onMenuOpenChange}
          skipBack={skipBack}
          skipForward={skipForward}
          onSelectVersion={onSelectVersion}
          mediaID={mediaID}
          {...extra}
        />
      </div>
    </I18nProvider>
  );
}

function renderHarnessVideo({
  currentTime = 0,
  duration = 100,
  volume = 1,
  playbackRate = 1,
  locale,
  playerState,
  mediaID,
  extra,
  renderOverlay,
}: {
  currentTime?: number;
  duration?: number;
  volume?: number;
  playbackRate?: number;
  locale?: Locale;
  playerState?: PlayerState;
  mediaID?: string;
  extra?: Partial<ComponentProps<typeof PlayerTransport>>;
  renderOverlay?: (videoRef: RefObject<HTMLVideoElement | null>) => ReactNode;
} = {}) {
  const rendered = render(
    <Harness
      locale={locale}
      playerState={playerState}
      mediaID={mediaID}
      extra={extra}
      renderOverlay={renderOverlay}
    />,
  );
  const video = screen.getByTestId("video") as HTMLVideoElement;
  const stage = screen.getByTestId("stage");
  let paused = true;
  Object.defineProperties(video, {
    currentTime: { configurable: true, writable: true, value: currentTime },
    duration: { configurable: true, writable: true, value: duration },
    volume: { configurable: true, writable: true, value: volume },
    muted: { configurable: true, writable: true, value: false },
    playbackRate: { configurable: true, writable: true, value: playbackRate },
    paused: { configurable: true, get: () => paused },
  });
  const play = vi.fn(() => {
    paused = false;
    fireEvent.play(video);
    return Promise.resolve();
  });
  const pause = vi.fn(() => {
    paused = true;
    fireEvent.pause(video);
  });
  video.play = play;
  video.pause = pause;
  fireEvent.loadedMetadata(video);
  return { ...rendered, pause, play, stage, video };
}

function dispatchKey(key: string, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  fireEvent(window, event);
  return event;
}

function mockStageRect(stage: HTMLElement) {
  vi.spyOn(stage, "getBoundingClientRect").mockReturnValue({
    bottom: 100,
    height: 100,
    left: 0,
    right: 100,
    top: 0,
    width: 100,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  });
}

function fireTouch(
  target: Element,
  type: "pointerdown" | "pointermove" | "pointerup",
  init: { pointerId: number; clientX: number; clientY: number },
) {
  const event = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    clientX: init.clientX,
    clientY: init.clientY,
  });
  Object.defineProperties(event, {
    pointerId: { value: init.pointerId },
    pointerType: { value: "touch" },
  });
  fireEvent(target, event);
}

function tap(target: Element, clientX: number, pointerId: number) {
  fireTouch(target, "pointerdown", { pointerId, clientX, clientY: 50 });
  fireTouch(target, "pointerup", { pointerId, clientX, clientY: 50 });
}

function fireMouse(
  target: Element | Document,
  type: "pointerdown" | "pointermove" | "pointerup",
  clientX: number,
) {
  const event = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    button: 0,
    buttons: type === "pointerup" ? 0 : 1,
    clientX,
    clientY: 5,
  });
  Object.defineProperties(event, {
    pointerId: { value: 1 },
    pointerType: { value: "mouse" },
  });
  fireEvent(target, event);
}

describe("PlayerTransport lyrics toggle", () => {
  function renderAudio(onLyricsOpenChange?: (open: boolean) => void, lyricsOpen = false) {
    function AudioHarness() {
      const videoRef = createRef<HTMLVideoElement>();
      const hlsRef = createRef<null>();
      const stageRef = useRef<HTMLDivElement | null>(null);
      return (
        <I18nProvider>
          <div ref={stageRef}>
            <video ref={videoRef} />
            <PlayerTransport
              videoRef={videoRef}
              hlsRef={hlsRef}
              state={state}
              stageRef={stageRef}
              mediaTitle="Long Weekend"
              audioStage
              lyricsOpen={lyricsOpen}
              onLyricsOpenChange={onLyricsOpenChange}
            />
          </div>
        </I18nProvider>
      );
    }
    render(<AudioHarness />);
  }

  it("opens and closes the lyrics view from the audio transport", () => {
    const onLyricsOpenChange = vi.fn();
    renderAudio(onLyricsOpenChange);
    const toggle = screen.getByRole("button", { name: "Lyrics" });
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(toggle);
    expect(onLyricsOpenChange).toHaveBeenCalledWith(true);
  });

  it("shows the toggle pressed while the lyrics are open", () => {
    renderAudio(vi.fn(), true);
    expect(screen.getByRole("button", { name: "Lyrics" })).toHaveAttribute("aria-pressed", "true");
  });

  it("has no toggle when the page offers no lyrics view", () => {
    renderAudio(undefined);
    expect(screen.queryByRole("button", { name: "Lyrics" })).not.toBeInTheDocument();
  });
});

describe("PlayerTransport audiobook chapters drawer and waveform ticks", () => {
  it("renders container chapters as ticks without range fill overlays", () => {
    const markers = [
      { title: "Chapter 1", startSeconds: 0, endSeconds: 600, segmentKind: "" },
      { title: "Chapter 2", startSeconds: 600, endSeconds: 1200, segmentKind: "" },
    ];
    const { container } = render(
      <Harness
        extra={{ audioStage: true }}
        playerState={{
          ...state,
          markers,
          info: { mediaClass: "audio", assets: {}, streams: [] } as never,
        }}
      />,
    );
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "duration", { configurable: true, writable: true, value: 1200 });
    fireEvent.loadedMetadata(video);

    expect(container.querySelector(".bf-marker-range")).toBeNull();
    expect(container.querySelectorAll(".bf-marker-tick")).toHaveLength(1);
  });

  it("toggles the right-hand Chapters drawer on standalone audio stage and seeks on chapter click", () => {
    const markers = [
      { title: "Opening", startSeconds: 0, endSeconds: 300, segmentKind: "" },
      { title: "Middle", startSeconds: 300, endSeconds: 900, segmentKind: "" },
    ];
    render(
      <Harness
        extra={{ audioStage: true }}
        playerState={{
          ...state,
          markers,
          info: { mediaClass: "audio", assets: {}, streams: [] } as never,
        }}
      />,
    );
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "duration", { configurable: true, writable: true, value: 900 });
    fireEvent.loadedMetadata(video);

    const chaptersButton = screen.getByRole("button", { name: STRINGS.en.chapters });
    expect(chaptersButton).toHaveAttribute("aria-pressed", "false");
    const transportRow = chaptersButton.closest(".bf-transport-row");
    const spacer = transportRow?.querySelector(".bf-transport-spacer");
    expect(spacer).not.toBeNull();
    expect(
      (spacer?.compareDocumentPosition(chaptersButton) ?? 0) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();

    fireEvent.click(chaptersButton);
    expect(chaptersButton).toHaveAttribute("aria-pressed", "true");

    const drawer = screen.getByRole("complementary", { name: STRINGS.en.chapters });
    expect(within(drawer).getByText("Opening")).toBeInTheDocument();
    expect(within(drawer).getByText("Middle")).toBeInTheDocument();
    const openingButton = within(drawer).getByRole("button", { name: /Opening/ });
    const middleButton = within(drawer).getByRole("button", { name: /Middle/ });
    expect(openingButton).toHaveAttribute("aria-current", "true");
    expect(within(openingButton).getByText("5:00")).toBeInTheDocument();
    expect(within(middleButton).getByText("10:00")).toBeInTheDocument();

    fireEvent.click(middleButton);
    expect(video.currentTime).toBe(300);

    fireEvent.keyDown(drawer, { key: "Escape" });
    expect(screen.queryByRole("complementary", { name: STRINGS.en.chapters })).toBeNull();
  });
});

describe("PlayerTransport settings rows follow the media", () => {
  it("leaves out Subtitles, Quality and skip rows for an audio session", () => {
    render(
      <Harness
        extra={{ audioStage: true }}
        playerState={{ ...state, info: { mediaClass: "audio", assets: {}, streams: [] } as never }}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playbackSettings }));
    const dialog = screen.getByRole("dialog", { name: STRINGS.en.playbackSettings });
    expect(within(dialog).queryByText(STRINGS.en.subtitles)).toBeNull();
    expect(within(dialog).queryByText(STRINGS.en.quality)).toBeNull();
  });

  it("keeps Subtitles and Quality for a video session", () => {
    render(<Harness />);
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playbackSettings }));
    const dialog = screen.getByRole("dialog", { name: STRINGS.en.playbackSettings });
    expect(within(dialog).getByText(STRINGS.en.subtitles)).toBeInTheDocument();
    expect(within(dialog).getByText(STRINGS.en.quality)).toBeInTheDocument();
  });
});

describe("PlayerTransport start playback-info overlay and reload action (CORE-4551, CORE-4553)", () => {
  const videoInfo: PlayerState["info"] = {
    mediaClass: "video",
    decision: "direct-play",
    sourceVideo: { resolution: "4K", hdr: "hdr10" },
    audioTracks: [{ streamIndex: 1, codec: "aac", channels: 6, selected: true }],
  };

  beforeEach(() => {
    window.localStorage.clear();
  });

  afterEach(() => {
    vi.useRealTimers();
    window.localStorage.clear();
  });

  it("shows the brief playback-info overlay on first playing, hides after 3s, and shows again after reload", () => {
    vi.useFakeTimers();
    const view = render(<Harness playerState={{ ...state, info: videoInfo }} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;
    const stage = screen.getByTestId("stage");

    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();

    fireEvent(video, new Event("playing"));
    const overlay = screen.getByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel });
    expect(overlay).toHaveTextContent("4K · HDR10 · AAC 5.1 · Direct play");
    expect(stage).toContainElement(overlay);

    act(() => {
      vi.advanceTimersByTime(INFO_OVERLAY_MS - 1);
    });
    expect(
      screen.getByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();

    // Resuming the same loaded item does not show the overlay again.
    fireEvent(video, new Event("playing"));
    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();

    // Reloading replaces playback-info, so the next playing event shows it again.
    const reloadedInfo: PlayerState["info"] = {
      mediaClass: "video",
      decision: "transcode",
      sourceVideo: { resolution: "1080p" },
      audioTracks: [{ streamIndex: 1, codec: "aac", channels: 2, selected: true }],
    };
    view.rerender(<Harness playerState={{ ...state, info: null }} />);
    view.rerender(<Harness playerState={{ ...state, info: reloadedInfo }} />);
    fireEvent(video, new Event("playing"));
    expect(
      screen.getByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).toHaveTextContent("1080p · AAC Stereo · Transcode");
  });

  it("hides the overlay when the setting is turned off and suppresses future loads", () => {
    vi.useFakeTimers();
    render(<Harness playerState={{ ...state, info: videoInfo }} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;

    fireEvent(video, new Event("playing"));
    expect(
      screen.getByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Settings" }));
    const setting = screen.getByRole("combobox", { name: STRINGS.en.playbackInfoSetting });
    expect(setting).toHaveValue("on");

    fireEvent.change(setting, { target: { value: "off" } });
    expect(window.localStorage.getItem(INFO_OVERLAY_STORAGE_KEY)).toBe("off");
    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();
  });

  it("does not show the overlay when the device setting starts off or on audio-only items", () => {
    savePlaybackInfoOverlayEnabled(false);
    const offView = render(<Harness playerState={{ ...state, info: videoInfo }} />);
    fireEvent(screen.getByTestId("video"), new Event("playing"));
    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();
    offView.unmount();

    savePlaybackInfoOverlayEnabled(true);
    render(
      <Harness
        playerState={{
          ...state,
          info: {
            mediaClass: "audio",
            decision: "direct-play",
            audioTracks: [{ streamIndex: 1, codec: "flac", channels: 2, selected: true }],
          },
        }}
      />,
    );
    fireEvent(screen.getByTestId("video"), new Event("playing"));
    expect(
      screen.queryByRole("status", { name: STRINGS.en.playbackInfoOverlayLabel }),
    ).not.toBeInTheDocument();
  });

  it("offers Reload this stream in settings, closes the sheet, and calls onRenegotiate (CORE-4553)", async () => {
    const user = userEvent.setup();
    const onRenegotiate = vi.fn();
    render(<Harness extra={{ onRenegotiate }} playerState={{ ...state, info: videoInfo }} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "paused", { configurable: true, value: false });

    await user.click(screen.getByRole("button", { name: "Settings" }));
    const reload = screen.getByRole("button", { name: STRINGS.en.reloadStream });
    await user.click(reload);

    expect(onRenegotiate).toHaveBeenCalledOnce();
    expect(onRenegotiate).toHaveBeenCalledWith({ paused: false });
    expect(screen.queryByRole("dialog", { name: "Settings" })).not.toBeInTheDocument();
  });

  it("hides Reload this stream when onRenegotiate is not provided and shows it for audio", async () => {
    const user = userEvent.setup();
    const withoutCallback = render(<Harness playerState={{ ...state, info: videoInfo }} />);
    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.queryByRole("button", { name: STRINGS.en.reloadStream })).not.toBeInTheDocument();
    withoutCallback.unmount();

    const onRenegotiate = vi.fn();
    render(
      <Harness
        extra={{ onRenegotiate }}
        playerState={{ ...state, info: { mediaClass: "audio" } }}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Settings" }));
    await user.click(screen.getByRole("button", { name: STRINGS.en.reloadStream }));
    expect(onRenegotiate).toHaveBeenCalledOnce();
  });
});

describe("PlayerTransport skip interval hover selector, movie chapters, drag trickplay, and subtitle preview", () => {
  beforeEach(() => window.localStorage.clear());
  afterEach(() => window.localStorage.clear());

  it("reveals the [10, 15, 30, 45, 60] interval pill on hover/focus, applies immediately, and persists per profile", async () => {
    const user = userEvent.setup();
    const first = render(<Harness extra={{ profileID: "profile-a" }} />);
    const video = screen.getByTestId("video") as HTMLVideoElement;
    let time = 100;
    Object.defineProperties(video, {
      currentTime: {
        configurable: true,
        get: () => time,
        set: (value: number) => {
          time = value;
        },
      },
      duration: { configurable: true, value: 300 },
    });

    expect(screen.queryByRole("menu", { name: "Skip back interval" })).toBeNull();

    await user.hover(screen.getByRole("button", { name: "Back 10 seconds" }));
    const backPill = await screen.findByRole("menu", { name: "Skip back interval" });
    expect(backPill).toBeVisible();
    for (const seconds of ["10", "15", "30", "45", "60"]) {
      expect(within(backPill).getByRole("menuitemradio", { name: `${seconds}s` })).toBeVisible();
    }

    await user.click(within(backPill).getByRole("menuitemradio", { name: "30s" }));
    const backButton = screen.getByRole("button", { name: "Back 30 seconds" });
    expect(backButton.querySelector(".bf-seek-amount")).toHaveTextContent("30");

    // Clicking Skip Back skips by the newly selected 30s immediately.
    await user.click(backButton);
    expect(time).toBe(70);

    // ArrowLeft shortcut also uses the updated 30s interval (when no interactive control holds focus).
    backButton.blur();
    dispatchKey("ArrowLeft");
    expect(time).toBe(40);

    // Hovering Skip Forward and picking 45s updates live skip & double-tap gesture.
    await user.hover(screen.getByRole("button", { name: "Forward 10 seconds" }));
    const forwardPill = await screen.findByRole("menu", { name: "Skip forward interval" });
    expect(forwardPill).toBeVisible();
    await user.click(within(forwardPill).getByRole("menuitemradio", { name: "45s" }));
    expect(
      screen.getByRole("button", { name: "Forward 45 seconds" }).querySelector(".bf-seek-amount"),
    ).toHaveTextContent("45");

    const stage = screen.getByTestId("stage");
    mockStageRect(stage);
    vi.spyOn(Date, "now").mockReturnValueOnce(1000).mockReturnValueOnce(1150);
    fireTouch(stage, "pointerdown", { pointerId: 1, clientX: 80, clientY: 50 });
    fireTouch(stage, "pointerup", { pointerId: 1, clientX: 80, clientY: 50 });
    fireTouch(stage, "pointerdown", { pointerId: 2, clientX: 80, clientY: 50 });
    fireTouch(stage, "pointerup", { pointerId: 2, clientX: 80, clientY: 50 });
    expect(time).toBe(85);

    // Persists per profile across remount/reload, while another profile keeps defaults.
    first.unmount();
    const second = render(<Harness extra={{ profileID: "profile-a" }} />);
    expect(screen.getByRole("button", { name: "Back 30 seconds" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Forward 45 seconds" })).toBeInTheDocument();
    second.unmount();

    render(<Harness extra={{ profileID: "profile-b" }} />);
    expect(screen.getByRole("button", { name: "Back 10 seconds" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Forward 10 seconds" })).toBeInTheDocument();
  });

  it("keeps Tab moving between primary transport buttons and opens skip interval options via ArrowUp", async () => {
    const user = userEvent.setup();
    render(<Harness extra={{ profileID: "profile-tab" }} />);

    const play = screen.getByRole("button", { name: "Play" });
    const back = screen.getByRole("button", { name: "Back 10 seconds" });
    const forward = screen.getByRole("button", { name: "Forward 10 seconds" });

    play.focus();
    expect(play).toHaveFocus();

    await user.tab({ shift: true });
    expect(back).toHaveFocus();

    // Tabbing back forward must return straight to Play, not enter the pill options.
    await user.tab();
    expect(play).toHaveFocus();

    await user.tab();
    expect(forward).toHaveFocus();

    // ArrowUp enters the interval pill and Enter applies the choice and returns focus.
    await user.keyboard("{ArrowUp}");
    const forwardPill = await screen.findByRole("menu", { name: "Skip forward interval" });
    await waitFor(() => {
      expect(within(forwardPill).getByRole("menuitemradio", { name: "10s" })).toHaveFocus();
    });
    await user.keyboard("{ArrowUp}");
    expect(within(forwardPill).getByRole("menuitemradio", { name: "15s" })).toHaveFocus();
    await user.keyboard("{Enter}");
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Forward 15 seconds" })).toHaveFocus();
    });
  });

  it("wires Previous and Next transport buttons to chapter navigation for standalone movies with chapters", () => {
    const markers = [
      { title: "Opening", startSeconds: 0, endSeconds: 300, segmentKind: "" },
      { title: "Act II", startSeconds: 300, endSeconds: 900, segmentKind: "" },
      { title: "Finale", startSeconds: 900, endSeconds: 1200, segmentKind: "" },
    ];
    const { video } = renderHarnessVideo({
      currentTime: 0,
      duration: 1200,
      playerState: { ...state, info: { mediaClass: "video" } as PlayerState["info"], markers },
    });

    const prevButton = screen.getByRole("button", { name: STRINGS.en.previousChapter });
    const nextButton = screen.getByRole("button", { name: STRINGS.en.nextChapter });
    expect(prevButton).toBeDisabled();
    expect(nextButton).toBeEnabled();
    expect(prevButton).toHaveAttribute("title", STRINGS.en.previousChapter);
    expect(nextButton).toHaveAttribute("title", STRINGS.en.nextChapter);

    // Next jumps to Act II (300s).
    fireEvent.click(nextButton);
    expect(video.currentTime).toBe(300);

    // At 310s both previous (start of current chapter at 300s) and next (Finale at 900s) are enabled;
    // within 1s of Act II start (300.5s), previous jumps back to Opening (0s).
    video.currentTime = 310;
    fireEvent.timeUpdate(video);
    expect(prevButton).toBeEnabled();
    expect(nextButton).toBeEnabled();
    video.currentTime = 300.5;
    fireEvent.timeUpdate(video);
    fireEvent.click(prevButton);
    expect(video.currentTime).toBe(0);

    // At the final chapter (950s), Next is cleanly disabled.
    video.currentTime = 950;
    fireEvent.timeUpdate(video);
    expect(prevButton).toBeEnabled();
    expect(nextButton).toBeDisabled();
  });

  it("tracks trickplay preview during scrubber drag and clears it on drag release", () => {
    renderHarnessVideo({
      currentTime: 10,
      duration: 100,
      playerState: {
        ...state,
        trickplayBaseURL: "https://media.test/assets/trickplay.json",
        trickplay: {
          intervalSeconds: 10,
          columns: 10,
          rows: 10,
          tileWidth: 320,
          tileHeight: 180,
          sheets: ["sheet-0.jpg"],
        },
      },
    });
    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const control = scrubber.closest(".bf-slider-control") as HTMLElement;
    mockStageRect(control);

    expect(document.querySelector(".bf-trickplay")).toBeNull();

    fireMouse(control, "pointerdown", 20);
    fireMouse(document, "pointermove", 60);
    const preview = document.querySelector(".bf-trickplay") as HTMLElement;
    expect(preview).not.toBeNull();
    expect(preview).toHaveTextContent("1:00");

    // Leaving the thin scrubber track mid-drag keeps the drag trickplay preview visible.
    fireEvent.pointerLeave(control);
    expect(document.querySelector(".bf-trickplay")).not.toBeNull();

    fireMouse(document, "pointerup", 60);
    expect(document.querySelector(".bf-trickplay")).toBeNull();
  });

  it("renders a live subtitle styling preview in the subtitle styling dialog", async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <Harness
        playerState={{
          ...state,
          tracksVersion: 1,
          info: {
            mediaClass: "video",
            captionTracks: [{ id: "en", format: "subrip", language: "en", url: "/sub.vtt" }],
          } as PlayerState["info"],
        }}
      />,
    );
    const video = screen.getByTestId("video") as HTMLVideoElement;
    Object.defineProperty(video, "textTracks", {
      configurable: true,
      value: [
        {
          kind: "subtitles",
          mode: "showing",
          cues: [],
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
        },
      ],
    });
    rerender(
      <Harness
        playerState={{
          ...state,
          tracksVersion: 2,
          info: {
            mediaClass: "video",
            captionTracks: [{ id: "en", format: "subrip", language: "en", url: "/sub.vtt" }],
          } as PlayerState["info"],
        }}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Settings" }));
    await user.click(screen.getByRole("button", { name: STRINGS.en.subtitleStyling }));

    const preview = screen.getByTestId("subtitle-style-preview");
    expect(preview).toHaveTextContent(STRINGS.en.subtitlePreviewSample);
    expect(preview).toHaveAttribute("data-bg", "dark");
    expect(preview).toHaveAttribute("data-position", "auto");
    expect(preview.style.getPropertyValue("--bf-subtitle-size-scale")).toBe("1");
    expect(preview.style.getPropertyValue("--bf-subtitle-color")).toBe("rgb(255 255 255 / 1)");

    rerender(
      <Harness
        playerState={{
          ...state,
          tracksVersion: 2,
          info: {
            mediaClass: "video",
            captionTracks: [{ id: "en", format: "subrip", language: "en", url: "/sub.vtt" }],
          } as PlayerState["info"],
        }}
        extra={{
          subtitleAppearance: {
            size: "1.5",
            background: "solid",
            font: "mono",
            color: "#ffff00",
            opacity: "0.75",
            edge: "outline",
            position: "50",
          },
        }}
      />,
    );
    expect(preview).toHaveAttribute("data-bg", "solid");
    expect(preview).toHaveAttribute("data-position", "50");
    expect(preview.style.getPropertyValue("--bf-subtitle-size-scale")).toBe("1.5");
    expect(preview.style.getPropertyValue("--bf-subtitle-color")).toBe("rgb(255 255 0 / 0.75)");
    expect(preview.style.getPropertyValue("--bf-subtitle-font")).toContain("monospace");
    expect(preview.style.getPropertyValue("--bf-subtitle-edge")).not.toBe("none");
  });

  it("toggles Gapless playback in the audio stage settings menu", async () => {
    const user = userEvent.setup();
    const onGaplessPlaybackChange = vi.fn();
    const audioInfo: PlayerState["info"] = {
      mediaClass: "audio",
      decision: "direct-play",
      audioTracks: [{ streamIndex: 1, codec: "flac", channels: 2, selected: true }],
    };
    const { rerender } = render(
      <Harness
        playerState={{ ...state, info: audioInfo }}
        extra={{
          audioStage: true,
          gaplessPlayback: true,
          onGaplessPlaybackChange,
        }}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Settings" }));
    const toggle = screen.getByRole("menuitemcheckbox", {
      name: new RegExp(STRINGS.en.playerGaplessPlayback, "i"),
    });
    expect(toggle).toHaveAttribute("aria-checked", "true");

    await user.click(toggle);
    expect(onGaplessPlaybackChange).toHaveBeenCalledWith(false);

    rerender(
      <Harness
        playerState={{ ...state, info: audioInfo }}
        extra={{
          audioStage: true,
          gaplessPlayback: false,
          onGaplessPlaybackChange,
        }}
      />,
    );
    expect(
      screen.getByRole("menuitemcheckbox", {
        name: new RegExp(STRINGS.en.playerGaplessPlayback, "i"),
      }),
    ).toHaveAttribute("aria-checked", "false");
    await user.click(
      screen.getByRole("menuitemcheckbox", {
        name: new RegExp(STRINGS.en.playerGaplessPlayback, "i"),
      }),
    );
    expect(onGaplessPlaybackChange).toHaveBeenLastCalledWith(true);
  });

  it("omits Gapless playback outside the audio stage", async () => {
    const user = userEvent.setup();
    render(
      <Harness
        playerState={{
          ...state,
          info: { mediaClass: "video", decision: "direct-play" },
        }}
        extra={{
          audioStage: false,
          gaplessPlayback: true,
          onGaplessPlaybackChange: vi.fn(),
        }}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Settings" }));
    expect(
      screen.queryByRole("menuitemcheckbox", {
        name: new RegExp(STRINGS.en.playerGaplessPlayback, "i"),
      }),
    ).toBeNull();
  });
});

describe("PlayerTransport gapless Web Audio playback", () => {
  const audioInfo: PlayerState["info"] = {
    mediaClass: "audio",
    decision: "direct-play",
    audioTracks: [{ streamIndex: 1, codec: "flac", channels: 2, selected: true }],
  };

  afterEach(() => {
    vi.useRealTimers();
    vi.mocked(hasDecodedTrack).mockImplementation(actualGapless.hasDecodedTrack);
    vi.mocked(heardDuration).mockImplementation(actualGapless.heardDuration);
    vi.mocked(heardTime).mockImplementation(actualGapless.heardTime);
    vi.mocked(isGaplessPlaying).mockImplementation(actualGapless.isGaplessPlaying);
    vi.mocked(pauseGapless).mockImplementation(actualGapless.pauseGapless);
    vi.mocked(seekGapless).mockImplementation(actualGapless.seekGapless);
  });

  it("shows playing and advances currentTime from heardTime while the shadow <video> is paused at 0:00", () => {
    vi.useFakeTimers();
    let gaplessActive = true;
    let webAudioTime = 12;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);

    const { stage } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true },
    });

    expect(screen.getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(stage.querySelector(".bf-time.is-start")).toHaveTextContent("0:12");
    expect(screen.getByRole("slider", { name: "Playback position" })).toHaveAttribute(
      "aria-valuenow",
      "12",
    );

    webAudioTime = 65;
    act(() => {
      vi.advanceTimersByTime(250);
    });
    expect(stage.querySelector(".bf-time.is-start")).toHaveTextContent("1:05");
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

  it("pauses Web Audio via pauseGapless when clicking Pause or pressing Space with a paused shadow <video>", () => {
    let gaplessActive = true;
    const webAudioTime = 34;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);
    vi.mocked(pauseGapless).mockImplementation(() => {
      gaplessActive = false;
    });

    const { pause, play, video } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true },
    });

    const pauseButton = screen.getByRole("button", { name: "Pause" });
    fireEvent.click(pauseButton);

    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(video.currentTime).toBe(34);
    expect(pause).toHaveBeenCalledOnce();
    expect(play).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Play" })).toBeInTheDocument();

    // Pressing Space while gapless is playing again with a paused shadow <video> also pauses Web Audio.
    gaplessActive = true;
    fireEvent(video, new Event("timeupdate"));
    expect(screen.getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(dispatchKey(" ").defaultPrevented).toBe(true);
    expect(pauseGapless).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("button", { name: "Play" })).toBeInTheDocument();
  });

  it("interrupts gapless, seeks from heardTime, and resumes <video> on skip when shadow <video> is paused", () => {
    let gaplessActive = true;
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 40);
    vi.mocked(pauseGapless).mockImplementation(() => {
      gaplessActive = false;
    });

    const { play, video } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true, skipForward: 15 },
    });

    fireEvent.click(screen.getByRole("button", { name: "Forward 15 seconds" }));

    expect(pauseGapless).toHaveBeenCalledWith(video, "m2");
    expect(video.currentTime).toBe(55);
    expect(play).toHaveBeenCalledOnce();
  });

  it("falls back to heardDuration when video.duration is NaN during gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 30);
    vi.mocked(heardDuration).mockImplementation(() => 150);

    const { stage, video } = renderHarnessVideo({
      currentTime: 0,
      duration: Number.NaN,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true },
    });

    fireEvent(video, new Event("playing"));

    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    expect(scrubber).toHaveAttribute("aria-valuenow", "30");
    expect(scrubber).toHaveAttribute("aria-valuetext", "30 seconds of 2 minutes 30 seconds");
    expect(stage.querySelector('.bf-scrub-row input[type="range"]')).toHaveAttribute("max", "150");
    expect(stage.querySelector(".bf-time.is-start")).toHaveTextContent("0:30");
    expect(stage.querySelector(".bf-time.is-end")).toHaveTextContent("-2:00");
  });

  it("seeks the waveform during gapless playback via seekGapless to the exact position", async () => {
    resetWaveformCache();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ version: 1, points: [0.2, 0.7, 0.4, 0.9] }), { status: 200 }),
    );
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 20);
    vi.mocked(heardDuration).mockImplementation(() => 200);
    vi.mocked(seekGapless).mockImplementation(() => true);

    const { video } = renderHarnessVideo({
      currentTime: 0,
      duration: 200,
      mediaID: "m2",
      playerState: {
        ...state,
        mediaID: "m2",
        info: {
          ...audioInfo,
          timeline: { durationSeconds: 200 },
          assets: { waveform: "/w/m2" },
        },
      },
      extra: { audioStage: true },
    });

    await waitFor(() =>
      expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-placeholder"),
    );

    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const control = scrubber.closest(".bf-slider-control") as HTMLElement;
    mockStageRect(control);
    vi.mocked(pauseGapless).mockClear();
    vi.mocked(seekGapless).mockClear();

    fireMouse(control, "pointerdown", 40);
    fireMouse(document, "pointerup", 40);

    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 80);
    expect(pauseGapless).not.toHaveBeenCalled();
    expect(video.currentTime).toBe(0);
    expect(scrubber).toHaveAttribute("aria-valuenow", "80");
  });

  it("expands duration to heardDuration when heardDuration exceeds serverDuration during gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 185);
    vi.mocked(heardDuration).mockImplementation(() => 200);

    const { stage, video } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: {
        ...state,
        mediaID: "m2",
        info: {
          ...audioInfo,
          timeline: { durationSeconds: 180 },
        },
      },
      extra: { audioStage: true },
    });

    fireEvent(video, new Event("playing"));

    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    expect(scrubber).toHaveAttribute("aria-valuenow", "185");
    expect(scrubber).toHaveAttribute(
      "aria-valuetext",
      "3 minutes 5 seconds of 3 minutes 20 seconds",
    );
    expect(stage.querySelector('.bf-scrub-row input[type="range"]')).toHaveAttribute("max", "200");
    expect(stage.querySelector(".bf-time.is-start")).toHaveTextContent("3:05");
    expect(stage.querySelector(".bf-time.is-end")).toHaveTextContent("-0:15");
  });

  it("routes digit percentage and chapter shortcuts through seekGapless during gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 40);
    vi.mocked(heardDuration).mockImplementation(() => 200);
    vi.mocked(seekGapless).mockImplementation(() => true);

    const { video } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: {
        ...state,
        mediaID: "m2",
        markers: [
          { title: "Opening", startSeconds: 0, segmentKind: "chapter" },
          { title: "Chorus", startSeconds: 90, segmentKind: "chapter" },
        ],
        info: {
          ...audioInfo,
          timeline: { durationSeconds: 180 },
        },
      },
      extra: { audioStage: true },
    });

    vi.mocked(seekGapless).mockClear();
    fireEvent(window, new KeyboardEvent("keydown", { key: "5", bubbles: true, cancelable: true }));
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 100);
    expect(video.currentTime).toBe(0);

    fireEvent(
      window,
      new KeyboardEvent("keydown", { key: "PageDown", bubbles: true, cancelable: true }),
    );
    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 90);
  });

  it("pauses video before setting currentTime when pausing gapless playback", () => {
    vi.mocked(isGaplessPlaying).mockImplementation((_video, id) => id === "m2");
    vi.mocked(heardTime).mockImplementation(() => 42);
    vi.mocked(pauseGapless).mockImplementation(() => {});

    const order: string[] = [];
    const { video } = renderHarnessVideo({
      currentTime: 0,
      duration: 180,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true },
    });
    vi.spyOn(video, "pause").mockImplementation(() => {
      order.push("pause");
    });
    let time = 0;
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => time,
      set: (value: number) => {
        time = value;
        order.push(`seek:${value}`);
      },
    });

    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    expect(order).toEqual(["pause", "seek:42"]);
  });

  it("routes scrubber seeks through seekGapless when hasDecodedTrack is true even if gapless is paused", () => {
    vi.mocked(isGaplessPlaying).mockImplementation(() => false);
    vi.mocked(hasDecodedTrack).mockImplementation((_video, id) => id === "m2");
    vi.mocked(seekGapless).mockImplementation(() => true);

    const { video } = renderHarnessVideo({
      currentTime: 0,
      duration: 200,
      mediaID: "m2",
      playerState: { ...state, mediaID: "m2", info: audioInfo },
      extra: { audioStage: true },
    });

    const scrubber = screen.getByRole("slider", { name: "Playback position" });
    const control = scrubber.closest(".bf-slider-control") as HTMLElement;
    mockStageRect(control);
    vi.mocked(seekGapless).mockClear();

    fireMouse(control, "pointerdown", 50);
    fireMouse(document, "pointerup", 50);

    expect(seekGapless).toHaveBeenCalledWith(video, "m2", 100);
    expect(video.currentTime).toBe(0);
  });
});

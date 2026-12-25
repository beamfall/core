import "@testing-library/jest-dom/vitest";
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  within,
} from "@testing-library/react";
import { type ComponentProps, createRef, createElement as h } from "react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { setClientPref } from "@/lib/graphql";
import type { MediaCredit } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { STRINGS } from "@/strings";
import { compiledPreset } from "../lib/playerSpec";
import { AudioStage } from "./AudioStage";
import { NowPlayingDetails } from "./NowPlayingDetails";
import { PlayerCustomizerPanel } from "./PlayerCustomizerPanel";
import { PlayerTransport } from "./PlayerTransport";
import {
  clampPlayerLook,
  defaultPlayerLookFor,
  normalizeLibraryType,
  PLAYER_LOOK_PRESETS,
  playerLookCapabilitiesFor,
  playerLookPrefKey,
  playerLookStorageKey,
  resolvePlayerLibraryType,
  resolvePlayerLookCapabilities,
  usePlayerLook,
} from "./playerLook";
import { resetTrackChangeMotionForTest, setTrackChangeMotion } from "./trackChangeMotion";
import { UpNextDrawer } from "./UpNextDrawer";
import type { PlayerState } from "./usePlayer";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  setClientPref: vi.fn().mockResolvedValue({ key: "" }),
}));

const credit = (title: string, archetype: string, kind = "k"): MediaCredit => ({
  entityID: title,
  title,
  kind,
  archetype,
  relation: "r",
});

const basePlayerState: PlayerState = {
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
  window.localStorage.clear();
  vi.mocked(setClientPref).mockClear();
  resetTrackChangeMotionForTest();
  setTrackChangeMotion({ words: "wipe", art: "zoom" });
  HTMLElement.prototype.setPointerCapture = vi.fn();
  HTMLElement.prototype.releasePointerCapture = vi.fn();
  HTMLElement.prototype.hasPointerCapture = vi.fn(() => false);
});

describe("playerLook data model & resolution", () => {
  it("normalizes library types and resolves filmtv movies vs tv", () => {
    expect(normalizeLibraryType("music")).toBe("music");
    expect(normalizeLibraryType("audiobook")).toBe("audiobooks");
    expect(normalizeLibraryType("podcasts")).toBe("podcasts");
    expect(normalizeLibraryType("karaoke")).toBe("karaoke");
    expect(normalizeLibraryType("livetv")).toBe("live");
    expect(normalizeLibraryType("familyarchive")).toBe("archive");
    expect(normalizeLibraryType("video")).toBe("default");
    expect(normalizeLibraryType(null)).toBe("default");

    expect(resolvePlayerLibraryType({ pluginID: "filmtv", libraryIcon: "film" })).toBe("movies");
    expect(resolvePlayerLibraryType({ pluginID: "filmtv", libraryIcon: "tv" })).toBe("tv");
    expect(
      resolvePlayerLibraryType({
        pluginID: "filmtv",
        credits: [credit("The Show", "container", "series")],
      }),
    ).toBe("tv");
    expect(resolvePlayerLibraryType({ pluginID: null, isAudio: true })).toBe("music");
    expect(resolvePlayerLibraryType({ pluginID: null, isAudio: false })).toBe("default");
  });

  it("returns studio defaults for every library type", () => {
    for (const type of [
      "music",
      "audiobooks",
      "podcasts",
      "movies",
      "tv",
      "karaoke",
      "live",
      "archive",
      "default",
    ]) {
      expect(defaultPlayerLookFor(type)).toEqual(PLAYER_LOOK_PRESETS.studio);
    }
  });
});

describe("usePlayerLook persistence & per-library isolation", () => {
  it("hydrates from localStorage at 0ms and isolates per libraryType", () => {
    window.localStorage.setItem(
      playerLookStorageKey("music"),
      JSON.stringify({ layout: "centered", accent: "gold" }),
    );
    window.localStorage.setItem(
      playerLookStorageKey("audiobooks"),
      JSON.stringify({ layout: "compact", showAlbum: false }),
    );

    const { result, rerender } = renderHook(
      ({ type }: { type: string }) => usePlayerLook(type, []),
      { initialProps: { type: "music" } },
    );

    expect(result.current.look.layout).toBe("centered");
    expect(result.current.look.accent).toBe("gold");
    expect(result.current.isCustomized).toBe(true);

    rerender({ type: "audiobooks" });
    expect(result.current.look.layout).toBe("compact");
    expect(result.current.look.showAlbum).toBe(false);
    expect(result.current.look.accent).toBe("theme");

    rerender({ type: "podcasts" });
    expect(result.current.look).toEqual(PLAYER_LOOK_PRESETS.studio);
    expect(result.current.isCustomized).toBe(false);
  });

  it("hydrates from server clientPrefs and syncs updates/presets/reset", () => {
    const { result, rerender } = renderHook(
      ({ prefs }: { prefs: { key: string; value: string }[] }) => usePlayerLook("movies", prefs),
      {
        initialProps: {
          prefs: [{ key: playerLookPrefKey("movies"), value: JSON.stringify({ accent: "ice" }) }],
        },
      },
    );

    expect(result.current.look.accent).toBe("ice");
    expect(window.localStorage.getItem(playerLookStorageKey("movies"))).toContain('"ice"');

    act(() => {
      result.current.applyPreset("cinema");
    });
    expect(result.current.look.preset).toBe("cinema");
    expect(result.current.look.chromeStyle).toBe("floating");
    expect(setClientPref).toHaveBeenLastCalledWith(
      playerLookPrefKey("movies"),
      expect.stringContaining('"cinema"'),
    );

    // A stale clientPrefs re-render must not clobber local edits in the same session.
    rerender({
      prefs: [{ key: playerLookPrefKey("movies"), value: JSON.stringify({ accent: "ice" }) }],
    });
    expect(result.current.look.preset).toBe("cinema");

    act(() => {
      result.current.updateLook({ showSkipButtons: false });
    });
    expect(result.current.look.showSkipButtons).toBe(false);
    expect(result.current.look.preset).toBe("custom");

    act(() => {
      result.current.resetLook();
    });
    expect(result.current.look).toEqual(PLAYER_LOOK_PRESETS.studio);
    expect(result.current.isCustomized).toBe(false);
    expect(window.localStorage.getItem(playerLookStorageKey("movies"))).toBeNull();
    expect(setClientPref).toHaveBeenLastCalledWith(playerLookPrefKey("movies"), "");
  });
});

describe("per-plugin PlayerLookCapabilities & clampPlayerLook", () => {
  it("exposes full audio capabilities for music", () => {
    const caps = playerLookCapabilitiesFor("music", true);
    expect(caps.supportsStageLayout).toBe(true);
    expect(caps.supportsArtwork).toBe(true);
    expect(caps.supportsQueueProgress).toBe(true);
    expect(caps.supportsArtist).toBe(true);
    expect(caps.supportsAlbum).toBe(true);
    expect(caps.supportsQualityBadge).toBe(true);
    expect(caps.supportsUpNextGlance).toBe(true);
    expect(caps.supportsWaveform).toBe(true);
    expect(caps.supportsVisualizer).toBe(true);
    expect(caps.supportsSkipButtons).toBe(true);
    expect(caps.supportsQueueControls).toBe(true);
    expect(caps.supportsShuttleControls).toBe(true);
    expect(caps.supportsSleepTimer).toBe(true);
    expect(caps.supportsLyricsButton).toBe(true);
    expect(caps.supportsPlaylistButton).toBe(true);
    expect(caps.supportsCastButton).toBe(true);
    expect(caps.supportsWatchPartyButton).toBe(true);
    expect(caps.supportsPiPButton).toBe(true);
    expect(caps.supportsFloatingUpNext).toBe(true);
  });

  it("disables shuffle/repeat, visualizer, lyrics, watch party, and PiP for audiobooks", () => {
    const caps = playerLookCapabilitiesFor("audiobooks", true);
    expect(caps.supportsStageLayout).toBe(true);
    expect(caps.supportsArtwork).toBe(true);
    expect(caps.supportsQueueProgress).toBe(true);
    expect(caps.supportsArtist).toBe(true);
    expect(caps.supportsAlbum).toBe(true);
    expect(caps.supportsQualityBadge).toBe(true);
    expect(caps.supportsWaveform).toBe(true);
    expect(caps.supportsSkipButtons).toBe(true);
    expect(caps.supportsShuttleControls).toBe(true);
    expect(caps.supportsSleepTimer).toBe(true);
    expect(caps.supportsPlaylistButton).toBe(true);
    expect(caps.supportsQueueControls).toBe(false);
    expect(caps.supportsVisualizer).toBe(false);
    expect(caps.supportsLyricsButton).toBe(false);
    expect(caps.supportsWatchPartyButton).toBe(false);
    expect(caps.supportsPiPButton).toBe(false);

    const clamped = clampPlayerLook(PLAYER_LOOK_PRESETS.studio, caps);
    expect(clamped.showQueueControls).toBe(false);
    expect(clamped.showVisualizerStrip).toBe(false);
    expect(clamped.showLyricsButton).toBe(false);
    expect(clamped.showWatchPartyButton).toBe(false);
    expect(clamped.showPiPButton).toBe(false);
    expect(clamped.showArtwork).toBe(true);
    expect(clamped.scrubberStyle).toBe("waveform");
  });

  it("clamps movies to video capabilities (no waveform, visualizer, audio stage, or playlist)", () => {
    const caps = playerLookCapabilitiesFor("movies", false);
    expect(caps.supportsStageLayout).toBe(false);
    expect(caps.supportsArtwork).toBe(false);
    expect(caps.supportsWaveform).toBe(false);
    expect(caps.supportsVisualizer).toBe(false);
    expect(caps.supportsQueueControls).toBe(false);
    expect(caps.supportsPlaylistButton).toBe(false);
    expect(caps.supportsSkipButtons).toBe(true);
    expect(caps.supportsShuttleControls).toBe(true);
    expect(caps.supportsSleepTimer).toBe(true);
    expect(caps.supportsWatchPartyButton).toBe(true);
    expect(caps.supportsPiPButton).toBe(true);

    const clamped = clampPlayerLook(PLAYER_LOOK_PRESETS.vinyl, caps);
    expect(clamped.scrubberStyle).toBe("bar");
    expect(clamped.showArtwork).toBe(false);
    expect(clamped.showQueueControls).toBe(false);
    expect(clamped.showPlaylistButton).toBe(false);
    expect(clamped.artworkShape).toBe("rounded");
    expect(clamped.accent).toBe("gold");
    expect(clamped.chromeBehavior).toBe("always-visible");
  });

  it("clamps live to live-only capabilities (no skip, shuttle, shuffle, waveform, or floating up next)", () => {
    const caps = playerLookCapabilitiesFor("live", false);
    expect(caps.supportsSkipButtons).toBe(false);
    expect(caps.supportsShuttleControls).toBe(false);
    expect(caps.supportsQueueControls).toBe(false);
    expect(caps.supportsWaveform).toBe(false);
    expect(caps.supportsVisualizer).toBe(false);
    expect(caps.supportsStageLayout).toBe(false);
    expect(caps.supportsSleepTimer).toBe(false);
    expect(caps.supportsWatchPartyButton).toBe(false);
    expect(caps.supportsFloatingUpNext).toBe(false);
    expect(caps.supportsCastButton).toBe(true);
    expect(caps.supportsPiPButton).toBe(true);

    const clamped = clampPlayerLook(PLAYER_LOOK_PRESETS.studio, caps);
    expect(clamped.showSkipButtons).toBe(false);
    expect(clamped.showShuttleControls).toBe(false);
    expect(clamped.showFloatingUpNext).toBe(false);
    expect(clamped.showCastButton).toBe(true);
    expect(clamped.showPiPButton).toBe(true);
    expect(clamped.scrubberStyle).toBe("bar");
  });

  it("intersects library capabilities with live PlayerSpec, hasLyrics, and hasQueue", () => {
    const baseSpec = compiledPreset("audio-track");
    const restrictedSpec = {
      ...baseSpec,
      transport: {
        primary: ["previous-item", "play-pause", "next-item"],
        secondary: ["up-next", "more"],
      },
      sheet: {
        tabs: [{ tab: "info" }, { tab: "queue" }],
      },
      playbackOptions: {
        ...baseSpec.playbackOptions,
        "sleep-timer": { offered: false },
      },
    };
    const caps = resolvePlayerLookCapabilities({
      libraryType: "music",
      hasAudioStage: true,
      playerSpec: restrictedSpec,
    });
    expect(caps.supportsVisualizer).toBe(false);
    expect(caps.supportsLyricsButton).toBe(false);
    expect(caps.supportsSleepTimer).toBe(false);
    expect(caps.supportsPlaylistButton).toBe(true);

    const noQueueOrLyrics = resolvePlayerLookCapabilities({
      libraryType: "music",
      hasAudioStage: true,
      playerSpec: baseSpec,
      hasLyrics: false,
      hasQueue: false,
    });
    expect(noQueueOrLyrics.supportsLyricsButton).toBe(false);
    expect(noQueueOrLyrics.supportsQueueProgress).toBe(false);
    expect(noQueueOrLyrics.supportsUpNextGlance).toBe(false);
    expect(noQueueOrLyrics.supportsQueueControls).toBe(false);
    expect(noQueueOrLyrics.supportsPlaylistButton).toBe(false);
  });
});

describe("PlayerCustomizerPanel UI & capability filtering", () => {
  function renderPanel(overrides: Partial<ComponentProps<typeof PlayerCustomizerPanel>> = {}) {
    const onUpdate = vi.fn();
    const onApplyPreset = vi.fn();
    const onReset = vi.fn();
    const onClose = vi.fn();
    render(
      h(I18nProvider, {
        initialLocale: "en",
        children: h(PlayerCustomizerPanel, {
          open: true,
          onClose,
          libraryType: "music",
          hasAudioStage: true,
          look: PLAYER_LOOK_PRESETS.studio,
          isCustomized: false,
          onUpdate,
          onApplyPreset,
          onReset,
          ...overrides,
        }),
      }),
    );
    return { onUpdate, onApplyPreset, onReset, onClose };
  }

  it("renders scope badge, 4 tabs, and invokes preset/layout/elements/style callbacks", () => {
    const { onUpdate, onApplyPreset, onReset } = renderPanel({ isCustomized: true });
    expect(screen.getByTestId("player-customizer-scope")).toHaveTextContent("Music");
    expect(screen.getByRole("tab", { name: "Presets" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Layout" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Elements" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Style" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Vinyl/i }));
    expect(onApplyPreset).toHaveBeenCalledWith("vinyl");

    fireEvent.click(screen.getByRole("tab", { name: "Layout" }));
    fireEvent.click(screen.getByRole("button", { name: "Floating pill" }));
    expect(onUpdate).toHaveBeenCalledWith({ chromeStyle: "floating" });

    fireEvent.click(screen.getByRole("tab", { name: "Elements" }));
    fireEvent.click(screen.getByRole("switch", { name: "Lyrics button" }));
    expect(onUpdate).toHaveBeenCalledWith({ showLyricsButton: false });

    fireEvent.click(screen.getByRole("tab", { name: "Style" }));
    fireEvent.click(screen.getByRole("button", { name: "Emerald" }));
    expect(onUpdate).toHaveBeenCalledWith({ accent: "emerald" });

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(onReset).toHaveBeenCalledOnce();
  });

  it("filters unsupported options for audiobooks, movies, and live", () => {
    renderPanel({ libraryType: "audiobooks", hasAudioStage: true });
    expect(screen.getByTestId("player-customizer-scope")).toHaveTextContent("Audiobooks");
    fireEvent.click(screen.getByRole("tab", { name: "Elements" }));
    expect(screen.getByRole("switch", { name: "Sleep timer" })).toBeInTheDocument();
    expect(screen.queryByRole("switch", { name: "Shuffle & repeat" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Visualizer strip" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Lyrics button" })).toBeNull();
  });

  it("hides waveform and audio stage options on movies, and hides Elements tab when none apply", () => {
    renderPanel({ libraryType: "movies", hasAudioStage: false });
    expect(screen.getByTestId("player-customizer-scope")).toHaveTextContent("Movies");
    expect(screen.queryByRole("button", { name: /Vinyl/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /Centered/i })).toBeNull();

    fireEvent.click(screen.getByRole("tab", { name: "Layout" }));
    expect(screen.queryByRole("button", { name: "Waveform" })).toBeNull();
    expect(screen.getByRole("button", { name: "Bar" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Minimal" })).toBeInTheDocument();
    expect(screen.queryByText("Stage layout")).toBeNull();

    cleanup();
    renderPanel({
      libraryType: "live",
      hasAudioStage: false,
      capabilities: {
        ...playerLookCapabilitiesFor("live", false),
        supportsCastButton: false,
        supportsPiPButton: false,
      },
    });
    expect(screen.queryByRole("tab", { name: "Elements" })).toBeNull();
  });

  it("hides plugin-unsupported controls in PlayerCustomizerPanel via playerSpec", () => {
    const baseSpec = compiledPreset("audio-track");
    const noVisualizerOrLyricsSpec = {
      ...baseSpec,
      transport: {
        primary: ["previous-item", "play-pause", "next-item"],
        secondary: ["up-next"],
      },
      sheet: { tabs: [{ tab: "info" }, { tab: "queue" }] },
    };
    renderPanel({
      libraryType: "music",
      hasAudioStage: true,
      playerSpec: noVisualizerOrLyricsSpec,
      hasLyrics: false,
    });
    fireEvent.click(screen.getByRole("tab", { name: "Elements" }));
    expect(screen.queryByRole("switch", { name: "Visualizer strip" })).toBeNull();
    expect(screen.queryByRole("switch", { name: "Lyrics button" })).toBeNull();
    expect(screen.getByRole("switch", { name: "Playlist / queue button" })).toBeInTheDocument();
  });
});

describe("Live look application on AudioStage, NowPlayingDetails & PlayerTransport", () => {
  it("applies look attributes, fieldOrder, and visibility toggles on AudioStage and NowPlayingDetails", () => {
    const look = {
      ...PLAYER_LOOK_PRESETS.studio,
      layout: "artwork-right" as const,
      fieldOrder: "title-artist-album" as const,
      artworkShape: "vinyl" as const,
      accent: "gold" as const,
      showArtwork: false,
      showQueueProgress: false,
      showAlbum: false,
      showQualityBadge: false,
      showUpNextGlance: false,
    };
    const { container } = render(
      h(
        MemoryRouter,
        null,
        h(I18nProvider, {
          initialLocale: "en",
          children: h(
            AudioStage,
            {
              title: "Track One",
              artworkURL: "/art.jpg",
              queuePosition: "1 of 4",
              credits: [credit("Artist Name", "person"), credit("Album Name", "container")],
              look,
            },
            h(NowPlayingDetails, {
              quality: {
                codec: "flac",
                bitDepth: 24,
                sampleRate: 96000,
                delivery: "direct",
              },
              upNext: [{ id: "2", title: "Track Two" }],
              look,
            }),
          ),
        }),
      ),
    );

    const stage = container.querySelector(".bf-audio-stage");
    expect(stage).toHaveAttribute("data-look-layout", "artwork-right");
    expect(stage).toHaveAttribute("data-look-art-shape", "vinyl");
    expect(stage).toHaveAttribute("data-look-accent", "gold");
    expect(container.querySelector(".bf-audio-artwork")).toBeNull();
    expect(container.querySelector(".bf-audio-position-row")).toBeNull();
    expect(screen.queryByText("Album Name")).toBeNull();
    expect(screen.queryByText("Track Two")).toBeNull();
    expect(screen.getByText("Track One")).toBeInTheDocument();
    expect(screen.getByText("Artist Name")).toBeInTheDocument();

    const metaText = container.querySelector(".bf-audio-meta")?.textContent ?? "";
    expect(metaText.indexOf("Track One")).toBeLessThan(metaText.indexOf("Artist Name"));
  });

  it("opens Customize player from PlayerTransport settings and updates transport live", () => {
    const videoRef = createRef<HTMLVideoElement | null>();
    const hlsRef = createRef<never>();
    const stageRef = createRef<HTMLDivElement | null>();

    render(
      h(I18nProvider, {
        initialLocale: "en",
        children: h(
          "div",
          { ref: stageRef },
          h("video", { ref: videoRef }),
          h(PlayerTransport, {
            videoRef,
            hlsRef,
            stageRef,
            state: basePlayerState,
            audioStage: true,
            libraryType: "music",
            onPreviousInQueue: vi.fn(),
            onNextInQueue: vi.fn(),
            onLyricsOpenChange: vi.fn(),
            onUpNextToggle: vi.fn(),
          }),
        ),
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playbackSettings }));
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playerCustomizerOpen }));

    const customizer = screen.getByRole("dialog", { name: STRINGS.en.playerCustomizerTitle });
    expect(customizer).toBeInTheDocument();
    expect(within(customizer).getByTestId("player-customizer-scope")).toHaveTextContent("Music");

    fireEvent.click(within(customizer).getByRole("tab", { name: "Layout" }));
    fireEvent.click(within(customizer).getByRole("button", { name: "Floating pill" }));
    expect(document.querySelector(".bf-transport")).toHaveAttribute("data-look-chrome", "floating");

    fireEvent.click(within(customizer).getByRole("tab", { name: "Elements" }));
    fireEvent.click(within(customizer).getByRole("switch", { name: "Lyrics button" }));
    expect(screen.queryByRole("button", { name: STRINGS.en.lyrics })).toBeNull();

    fireEvent.click(within(customizer).getByRole("switch", { name: "Skip buttons" }));
    expect(screen.queryByRole("button", { name: /Back 10 seconds/i })).toBeNull();
  });

  it("scrolls only the inner tracklist in UpNextDrawer without calling scrollIntoView", () => {
    const items = [
      { id: "t1", title: "Track 1" },
      { id: "t2", title: "Track 2" },
      { id: "t3", title: "Track 3" },
    ];
    const scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView = scrollIntoView;
    const { container, rerender } = render(
      h(I18nProvider, {
        initialLocale: "en",
        children: h(UpNextDrawer, {
          items,
          currentID: "t1",
          onPick: vi.fn(),
          onClose: vi.fn(),
        }),
      }),
    );

    const tracklist = container.querySelector<HTMLElement>(".bf-queue-drawer-tracklist")!;
    const scrollTo = vi.fn();
    tracklist.scrollTo = scrollTo;
    Object.defineProperty(tracklist, "clientHeight", { configurable: true, value: 80 });
    Object.defineProperty(tracklist, "scrollTop", { configurable: true, writable: true, value: 0 });

    const targetRow = screen.getByRole("button", { name: /Track 3/i });
    Object.defineProperty(targetRow, "offsetTop", { configurable: true, value: 120 });
    Object.defineProperty(targetRow, "offsetHeight", { configurable: true, value: 40 });

    rerender(
      h(I18nProvider, {
        initialLocale: "en",
        children: h(UpNextDrawer, {
          items,
          currentID: "t3",
          onPick: vi.fn(),
          onClose: vi.fn(),
        }),
      }),
    );

    expect(scrollIntoView).not.toHaveBeenCalled();
    expect(scrollTo).toHaveBeenCalledWith({ top: 80, behavior: "smooth" });
  });
});

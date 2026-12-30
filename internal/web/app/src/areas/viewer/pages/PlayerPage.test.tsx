import * as sourceQueues from "../player/SourceQueue";
import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import {
  MemoryRouter,
  type NavigateFunction,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  type MockInstance,
  onTestFinished,
  vi,
} from "vitest";
import * as api from "@/lib/api";
import { ApiError, setIdentityEpochSignal } from "@/lib/api";
import {
  acceptWatchParty,
  calibrateWatchPartyClock,
  createWatchParty,
  decideWatchPartyRequest,
  fetchClientPrefs,
  fetchMedia,
  fetchMediaForEntity,
  fetchMemberOrder,
  fetchNotifications,
  fetchPlaybackAdjustmentRanges,
  fetchPlaybackMarkers,
  fetchPrePlayQueue,
  leaveWatchParty,
  leaveWatchPartyKeepalive,
  reportWatchPartyLeadPosition,
  requestWatchPartyTransport,
  setClientPref,
  watchPartyAutoSkip,
  watchPartyTransport,
} from "@/lib/graphql";
import * as browse from "@/lib/graphql/browse";
import type { GenericMediaInfo, NavigationManifest } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { RegisterProvider } from "@/lib/register";
import { clearViewerCache } from "@/lib/viewerCache";
import { STRINGS } from "@/strings";
import { TrackList } from "../components/TrackList";
import { mediaPath } from "../lib/mediaAddress";
import {
  fetchMedia as fetchAddressMedia,
  fetchMediaDetailFields,
  fetchMediaRelations,
  fetchMediaTracks,
  mediaLinkState,
} from "../lib/mediaDetail";
import {
  fetchPlaybackInfo,
  type PlaybackAdjustment,
  type PlaybackInfo,
  unavailableReason,
} from "../lib/playback";
import { readVersionChoice, writeVersionChoice } from "../lib/versionChoice";
import { listenerMuted, setListenerMuted } from "../player/listenerMute";
import { PlayerHost } from "../player/PlayerHost";
import { PlayerTransport } from "../player/PlayerTransport";
import { attachCaptionElements, captionElement, showCaptionElement } from "../player/streamTracks";
import { TRACK_FADE_MS, volumeHeld } from "../player/trackFade";
import {
  heardTime,
  isGaplessPlaying,
  rejoinSkip,
  START_LOOKAHEAD_SECONDS,
  seekGapless,
  skipJoin,
  useGaplessAudio,
} from "../player/useGaplessAudio";
import type { PlayerState } from "../player/usePlayer";
import { DEFAULT_ADJUSTMENT, usePlayer } from "../player/usePlayer";
import {
  getWatchParty,
  joinWatchParty,
  PARTY_TRANSPORT_TIMEOUT_MS,
  pendingPartyTransport,
  resetWatchPartyForTest,
  sendPartyTransport,
  startWatchParty,
  useWatchPartyState,
  watchPartyDefersUpNext,
} from "../player/watchPartyStore";
import { deliverPlayerCommand } from "../remote/remoteControl";
import { MediaDetailPage } from "./MediaDetailPage";
import { NotificationsPage } from "./NotificationsPage";
import { HostedPlayer, PlayerPage, playbackSharePath } from "./PlayerPage";

const viewer = vi.hoisted(() => ({
  profileID: "profile-a",
  revealed: true,
  identity: "viewer-1",
  manifest: undefined as NavigationManifest | undefined,
  refresh: vi.fn(async () => {}),
}));
vi.mock("@/lib/session", () => ({
  useSession: () => ({
    profiles: [],
    revealed: viewer.revealed,
    session: { profileID: viewer.profileID },
    manifest: viewer.manifest,
    refresh: viewer.refresh,
  }),
  useViewerIdentity: () => viewer.identity,
  useHomeMediaView: () => "all",
}));
vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchClientPrefs: vi.fn().mockResolvedValue([]),
  setClientPref: vi.fn().mockResolvedValue(undefined),
  fetchItemState: vi.fn().mockResolvedValue(null),
  fetchMedia: vi.fn().mockResolvedValue(null),
  fetchMediaForEntity: vi.fn().mockResolvedValue([]),
  fetchMemberOrder: vi.fn().mockResolvedValue([]),
  fetchPlaybackAdjustmentRanges: vi.fn().mockResolvedValue(null),
  fetchPlaybackMarkers: vi.fn().mockResolvedValue([]),
  fetchPrePlayQueue: vi.fn().mockResolvedValue([]),
  fetchRelatedMedia: vi.fn().mockResolvedValue([]),
  fetchSimilarMedia: vi.fn().mockResolvedValue([]),
  // Off the home network: the player does not listen for a lead party.
  calibrateWatchPartyClock: vi.fn().mockRejectedValue(new Error("not on the home network")),
  createWatchParty: vi.fn(),
  acceptWatchParty: vi.fn(),
  decideWatchPartyRequest: vi.fn(),
  fetchNotifications: vi.fn(),
  leaveWatchParty: vi.fn(async () => {}),
  leaveWatchPartyKeepalive: vi.fn(),
  reportWatchPartyDrift: vi.fn().mockResolvedValue({ groupID: "p1", action: "none", rate: 0 }),
  reportWatchPartyLeadPosition: vi.fn(async () => ({})),
  requestWatchPartyTransport: vi.fn(),
  watchPartyAutoSkip: vi.fn(),
  watchPartyTransport: vi.fn(),
}));
// Notifications renders the subscription settings form (CORE-3667); keep its
// load pending so it adds nothing to the Watch Party flows under test.
vi.mock("@/lib/graphql/subscriptionNotifications", () => ({
  fetchNotification: vi.fn(() => new Promise(() => {})),
  fetchSubscriptionNotificationSettings: vi.fn(() => new Promise(() => {})),
  saveSubscriptionNotificationSettings: vi.fn(),
  fetchNotificationPreferences: vi.fn(() => new Promise(() => {})),
  saveNotificationPreference: vi.fn(),
  registerBrowserPush: vi.fn(),
}));
vi.mock("../lib/mediaDetail", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/mediaDetail")>()),
  fetchMedia: vi.fn(),
  fetchMediaDetailFields: vi.fn(),
  fetchMediaRelations: vi.fn(),
  fetchMediaTracks: vi.fn(),
}));
vi.mock("../lib/playback", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/playback")>()),
  fetchPlaybackInfo: vi.fn(),
  endPlayback: vi.fn(),
}));
vi.mock("../player/PrePlayStage", () => ({
  PrePlayStage: vi.fn(({ items, onDone }: { items: { title: string }[]; onDone: () => void }) => (
    <section aria-label="pre-play stage">
      <span>{items.map((item) => item.title).join(", ")}</span>
      <button type="button" onClick={onDone}>
        Skip all
      </button>
    </section>
  )),
}));
vi.mock("../player/usePlayer", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../player/usePlayer")>()),
  usePlayer: vi.fn(),
  DEFAULT_ADJUSTMENT: { pitchShiftSemitones: 0, tempo: 1 },
}));
vi.mock("../player/PlayerTransport", () => ({ PlayerTransport: vi.fn(() => null) }));
vi.mock("../player/useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../player/useGaplessAudio")>();
  return {
    ...actual,
    handBack: vi.fn(actual.handBack),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
    rejoinSkip: vi.fn(actual.rejoinSkip),
    seekGapless: vi.fn(actual.seekGapless),
    skipJoin: vi.fn(actual.skipJoin),
    useGaplessAudio: vi.fn(actual.useGaplessAudio),
  };
});
vi.mock("../player/watchPartyStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../player/watchPartyStore")>();
  return {
    ...actual,
    useWatchPartyState: vi.fn(actual.useWatchPartyState),
    watchPartyDefersUpNext: vi.fn(() => false),
  };
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<T>((finish, fail) => {
    resolve = finish;
    reject = fail;
  });
  return { promise, resolve, reject };
}

function playerState(overrides: Partial<PlayerState>): PlayerState {
  return {
    phase: "loading",
    message: "",
    terminal: false,
    info: null,
    stream: null,
    decision: "",
    markers: [],
    trickplay: null,
    trickplayBaseURL: "",
    hlsActive: false,
    recovering: false,
    tracksVersion: 0,
    mediaID: "media-alpha",
    ...overrides,
  };
}

function renderPlayer(
  state: PlayerState,
  navState?: unknown,
  adjustment: PlaybackAdjustment = DEFAULT_ADJUSTMENT,
) {
  const retry = vi.fn();
  const adjust = vi.fn();
  vi.mocked(usePlayer).mockReturnValue({
    videoRef: { current: null },
    hlsRef: { current: null },
    state,
    retry,
    restart: vi.fn(),
    switchToHls: vi.fn(() => false as const),
    adjustment,
    adjust,
  });
  const tree = () => (
    <I18nProvider>
      <MemoryRouter
        initialEntries={[
          {
            pathname: "/watch/media-alpha",
            // These cases test the title's player, so they arrive as an
            // advance does: past any pre-play queue (CORE-1701).
            state:
              navState === null
                ? null
                : { skipPrePlay: true, ...((navState as object | undefined) ?? {}) },
          },
        ]}
      >
        <Routes>
          <Route path="/watch/*" element={<PlayerPage />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>
  );
  const view = render(tree());
  return { retry, adjust, unmount: view.unmount, rerender: () => view.rerender(tree()) };
}

function stageVideo(): HTMLVideoElement {
  const video = document.querySelector("video");
  if (!video) throw new Error("no <video> on the stage");
  return video;
}

// The player's always-mounted network status live region.
function playerStatus(): HTMLElement {
  const region = document.querySelector<HTMLElement>("[data-player-status]");
  if (!region) throw new Error("no player status region");
  return region;
}

// The <video> presented its first frame, so the loading spinner clears.
function presentFirstFrame(): HTMLVideoElement {
  const video = stageVideo();
  fireEvent.loadedData(video);
  return video;
}

// Plays the element, heard, into the last seconds of a 200 s track, where the
// Playing next card shows and Play now fades out before it skips. The page is
// muted under test (jsdom makes no sound); the fade reads the element's volume.
function playAudibly(video: HTMLMediaElement) {
  Object.defineProperty(video, "paused", { configurable: true, get: () => false });
  Object.defineProperty(video, "duration", { configurable: true, value: 200 });
  video.volume = 0.8;
  act(() => {
    video.currentTime = 195;
    video.dispatchEvent(new Event("timeupdate"));
  });
}

// Keep DOM queries and media callbacks on real timers. Only the fade clock
// stops so the test can relock or hide before the next animation frame.
function controlFadeFrames() {
  vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame", "performance"] });
  onTestFinished(() => {
    vi.useRealTimers();
  });
}

async function finishFadeFrames() {
  await act(async () => vi.advanceTimersByTimeAsync(TRACK_FADE_MS + 32));
}

describe("PlayerPage timestamp links", () => {
  afterEach(() => vi.unstubAllEnvs());

  it.each([
    ["media/alpha", "media%2Falpha"],
    ["media-sample1-a371bff46385f7ded", "media-sample1-a371bff46385f7ded"],
  ])("shares the exact ID of %s without the local origin", (id, token) => {
    vi.stubEnv("BASE_URL", "/web/");
    expect(playbackSharePath(id, 42)).toBe(`/watch/${token}?t=42`);
  });
});

describe("PlayerPage auto-skip (CORE-1803)", () => {
  afterEach(() => {
    resetWatchPartyForTest();
    window.sessionStorage.clear();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.mocked(watchPartyAutoSkip).mockReset();
    vi.mocked(watchPartyTransport).mockReset();
    vi.mocked(requestWatchPartyTransport).mockReset();
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
  });

  async function mountPartyPlayer(member = false, lead = false) {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval", "performance"] });
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    const partyID = member ? "member-play-party" : "p1";
    const publish = (
      paused: boolean,
      positionMS = 0,
      signal = "transition",
      item = "media-alpha",
    ) => {
      const anchor = { item, positionMS, presentAtMS: Date.now() };
      stream.mock.lastCall?.[0](
        new MessageEvent("group.sync", {
          data: JSON.stringify({ payload: { ...anchor, groupID: partyID, signal, paused, lead } }),
        }),
      );
      return anchor;
    };
    if (member) {
      vi.mocked(acceptWatchParty).mockImplementationOnce(async () => ({
        partyID,
        ...publish(true, 0, "roster"),
      }));
      expect(await joinWatchParty(partyID)).toBe("media-alpha");
    } else {
      vi.mocked(createWatchParty).mockResolvedValue({
        partyID,
        content: "media-alpha",
        relaxed: true,
        members: [],
      });
      expect(await startWatchParty("media-alpha", 0, !lead, lead)).toBe(true);
    }
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
    const view = renderPlayer(
      playerState({
        phase: "playing",
        markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 5, endSeconds: 30 }],
      }),
    );
    await act(async () => {});
    const video = stageVideo();
    Object.defineProperty(video, "readyState", { value: 4 });
    let paused = true;
    vi.spyOn(video, "paused", "get").mockImplementation(() => paused);
    const play = vi.spyOn(video, "play").mockImplementation(async () => {
      paused = false;
      fireEvent.play(video);
    });
    vi.spyOn(video, "pause").mockImplementation(() => {
      paused = true;
      fireEvent.pause(video);
    });
    return { video, play, publish, partyID, view };
  }

  it("seeks a paused member to the acknowledged skip before showing Undo", async () => {
    const { video, publish, partyID } = await mountPartyPlayer(true);
    await act(async () => {
      publish(true, 29_800);
    });
    expect(video.currentTime).toBe(29.8);
    vi.mocked(watchPartyAutoSkip).mockResolvedValueOnce({
      partyID,
      applied: true,
      item: "media-alpha",
      positionMS: 30_000,
      presentAtMS: Date.now(),
    });

    await act(async () => fireEvent.timeUpdate(video));

    expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
      partyID,
      item: "media-alpha",
      positionMS: 30_000,
    });
    expect(video.currentTime).toBe(30);
    expect(screen.getByRole("button", { name: "Undo" })).toBeVisible();
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    act(() => vi.advanceTimersByTime(500));
    expect(video.currentTime).toBe(30);
    expect(video.paused).toBe(true);
    expect(requestWatchPartyTransport).not.toHaveBeenCalled();
  });

  it("follows host Play after an approved member Pause misses its transition", async () => {
    const { video, play, publish, partyID } = await mountPartyPlayer(true);
    await act(async () => {
      publish(false);
    });
    expect(video.paused).toBe(false);
    vi.mocked(requestWatchPartyTransport).mockResolvedValueOnce({ partyID, approved: true });
    act(() => vi.advanceTimersByTime(1));
    fireEvent.pointerDown(video);
    await act(async () => video.pause());
    expect(requestWatchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID,
      item: "media-alpha",
      positionMS: 0,
      paused: true,
    });

    act(() => vi.advanceTimersByTime(PARTY_TRANSPORT_TIMEOUT_MS - 1));
    expect(video.paused).toBe(true);
    expect(play).toHaveBeenCalledTimes(1);
    await act(async () => {
      vi.advanceTimersByTime(1);
      publish(false, 2000);
    });
    expect(video.paused).toBe(false);
    expect(play).toHaveBeenCalledTimes(2);
    expect(requestWatchPartyTransport).toHaveBeenCalledTimes(1);
  });

  it.each(["response", "stream", "queued Pause"])(
    "lands a paused lead and its follower at the skip acknowledged by %s",
    async (ack) => {
      const { video, publish, partyID, view } = await mountPartyPlayer(false, true);
      vi.mocked(watchPartyTransport).mockImplementation(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: Date.now(),
      }));
      await act(async () => video.play());
      vi.mocked(watchPartyTransport).mockClear();
      const skip = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
      vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(skip.promise);
      video.currentTime = 10;
      fireEvent.timeUpdate(video);
      expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
        partyID,
        item: "media-alpha",
        positionMS: 30_000,
      });
      act(() => video.pause());
      expect(video.currentTime).toBe(10);
      expect(watchPartyTransport).not.toHaveBeenCalled();

      const anchor = { item: "media-alpha", positionMS: 30_000, presentAtMS: Date.now() };
      if (ack === "stream") {
        await act(async () => {
          publish(false, anchor.positionMS);
        });
        expect(video.currentTime).toBe(30);
        expect(watchPartyTransport).not.toHaveBeenCalled();
      }
      await act(async () => {
        if (ack === "queued Pause") skip.reject(new TypeError("Network unavailable"));
        else skip.resolve({ ...anchor, partyID, applied: true });
      });
      expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
        partyID,
        item: anchor.item,
        positionMS: anchor.positionMS,
        paused: true,
      });
      expect(video.paused).toBe(true);
      expect(video.currentTime).toBe(30);
      const pausedAnchor = getWatchParty().timeline;
      if (!pausedAnchor) throw new Error("no paused party anchor");
      expect(pausedAnchor).toMatchObject({ positionMS: 30_000, paused: true });

      view.unmount();
      resetWatchPartyForTest();
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      vi.mocked(acceptWatchParty).mockImplementationOnce(async () => ({
        partyID,
        ...publish(pausedAnchor.paused, pausedAnchor.positionMS, "roster"),
      }));
      expect(await joinWatchParty(partyID, { lead: true })).toBe("media-alpha");
      await act(async () => {
        renderPlayer(playerState({ phase: "playing" }));
      });
      const follower = stageVideo();
      Object.defineProperty(follower, "readyState", { value: 4 });
      act(() => vi.advanceTimersByTime(100));
      expect(follower.paused).toBe(true);
      expect(follower.currentTime).toBe(video.currentTime);
    },
  );

  it("keeps the player paused when Play is still in flight after 17 seconds", async () => {
    const { video, play } = await mountPartyPlayer();
    const started = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    const paused = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    vi.mocked(watchPartyTransport)
      .mockReturnValueOnce(started.promise)
      .mockReturnValueOnce(paused.promise);
    act(() => vi.advanceTimersByTime(1));
    fireEvent.pointerDown(video);
    await act(async () => video.play());
    fireEvent.pointerDown(video);
    act(() => video.pause());
    expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 0,
      paused: false,
    });

    act(() => vi.advanceTimersByTime(17_000));
    const anchor = { item: "media-alpha", positionMS: 0, presentAtMS: Date.now() };
    await act(async () => started.resolve(anchor));
    act(() => vi.advanceTimersByTime(500));
    expect(watchPartyTransport).toHaveBeenCalledTimes(2);
    expect(watchPartyTransport).toHaveBeenLastCalledWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 0,
      paused: true,
    });
    expect(play).toHaveBeenCalledTimes(1);
    await act(async () => paused.resolve(anchor));
    expect(getWatchParty().timeline?.paused).toBe(true);
    expect(video.paused).toBe(true);
  });

  it("applies a queued Pause and then auto-skips a scrub while an earlier Play is in flight", async () => {
    const { video, publish } = await mountPartyPlayer();
    const started = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    vi.mocked(watchPartyTransport)
      .mockReturnValueOnce(started.promise)
      .mockImplementation(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: Date.now(),
      }));
    const skipped = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
    vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(skipped.promise);
    act(() => vi.advanceTimersByTime(1));
    fireEvent.pointerDown(video);
    await act(async () => video.play());
    const anchor = { item: "media-alpha", positionMS: 0, presentAtMS: Date.now() };
    // The transition reached the player, but its mutation still occupies the slot.
    act(() => {
      publish(false);
    });
    fireEvent.pointerDown(video);
    act(() => video.pause());
    fireEvent.pointerDown(video);
    video.currentTime = 10;
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    expect(watchPartyTransport).toHaveBeenCalledTimes(1);
    expect(watchPartyAutoSkip).not.toHaveBeenCalled();

    await act(async () => started.resolve(anchor));
    expect(watchPartyTransport).toHaveBeenCalledTimes(2);
    expect(watchPartyTransport).toHaveBeenLastCalledWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 0,
      paused: true,
    });
    expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 30_000,
    });
    await act(async () =>
      skipped.resolve({ ...anchor, partyID: "p1", applied: true, positionMS: 30_000 }),
    );
    expect(getWatchParty().timeline).toMatchObject({ positionMS: 30_000, paused: true });
    expect(video.paused).toBe(true);
    expect(video.currentTime).toBe(30);
  });

  it("sends a relaxed member's queued Pause before auto-skip when Play's frame is late", async () => {
    const { video, publish, partyID } = await mountPartyPlayer(true);
    expect(getWatchParty().isHost).toBe(false);
    const started = deferred<Awaited<ReturnType<typeof requestWatchPartyTransport>>>();
    const paused = deferred<Awaited<ReturnType<typeof requestWatchPartyTransport>>>();
    vi.mocked(requestWatchPartyTransport)
      .mockReturnValueOnce(started.promise)
      .mockReturnValueOnce(paused.promise);
    const skipped = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
    vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(skipped.promise);

    act(() => vi.advanceTimersByTime(1));
    fireEvent.pointerDown(video);
    await act(async () => video.play());
    fireEvent.pointerDown(video);
    act(() => video.pause());
    fireEvent.pointerDown(video);
    video.currentTime = 10;
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    const approved = { partyID, approved: true };
    expect(requestWatchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID,
      item: "media-alpha",
      positionMS: 0,
      paused: false,
    });
    expect(watchPartyAutoSkip).not.toHaveBeenCalled();

    // The server has applied Play, but the only anchor this member has seen is paused.
    await act(async () => started.resolve(approved));
    expect(getWatchParty().timeline?.paused).toBe(true);
    expect(requestWatchPartyTransport).toHaveBeenCalledTimes(2);
    expect(requestWatchPartyTransport).toHaveBeenLastCalledWith({
      partyID,
      item: "media-alpha",
      positionMS: 0,
      paused: true,
    });
    expect(watchPartyAutoSkip).not.toHaveBeenCalled();
    await act(async () => {
      publish(false);
      paused.resolve(approved);
    });
    expect(video.paused).toBe(true);
    expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
      partyID,
      item: "media-alpha",
      positionMS: 30_000,
    });

    await act(async () => {
      publish(true);
      skipped.resolve({ ...publish(true, 30_000), partyID, applied: true });
    });
    expect(getWatchParty().timeline).toMatchObject({ positionMS: 30_000, paused: true });
    expect(video.paused).toBe(true);
    expect(video.currentTime).toBe(30);
  });

  it.each(["solo", "host", "relaxed member", "strict member"])(
    "handles an auto-skip as %s",
    async (mode) => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
      const applied = mode !== "strict member";
      if (mode !== "solo") {
        const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
        vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
        if (mode === "host") {
          vi.mocked(createWatchParty).mockResolvedValue({
            partyID: "p1",
            content: "media-alpha",
            relaxed: true,
            members: [],
          });
          expect(await startWatchParty("media-alpha")).toBe(true);
        } else {
          vi.mocked(acceptWatchParty).mockImplementation(async () => {
            const anchor = { item: "media-alpha", positionMS: 0, presentAtMS: 0 };
            stream.mock.lastCall?.[0](
              new MessageEvent("group.sync", {
                data: JSON.stringify({
                  payload: { groupID: "p1", signal: "roster", paused: true, ...anchor },
                }),
              }),
            );
            return { partyID: "p1", ...anchor };
          });
          expect(await joinWatchParty("p1")).toBe("media-alpha");
        }
        vi.mocked(watchPartyAutoSkip).mockResolvedValue({
          partyID: "p1",
          applied,
          item: "media-alpha",
          positionMS: applied ? 30_000 : 0,
          presentAtMS: 0,
        });
      }
      await act(async () => {
        renderPlayer(
          playerState({
            phase: "playing",
            info: { adjustment: { pitchShiftSemitones: 0, tempo: 1.25 } } as PlaybackInfo,
            markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 0, endSeconds: 30 }],
          }),
        );
      });
      const video = stageVideo();
      Object.defineProperty(video, "readyState", { value: 4 });
      video.currentTime = 0.1;
      fireEvent.timeUpdate(video);
      if (mode === "solo") {
        expect(watchPartyAutoSkip).not.toHaveBeenCalled();
        expect(video.currentTime).toBe(24);
      } else {
        expect(video.currentTime).toBe(0.1);
        expect(watchPartyAutoSkip).toHaveBeenCalledWith({
          partyID: "p1",
          item: "media-alpha",
          positionMS: 30_000,
        });
        await act(async () => {});
        act(() => vi.advanceTimersByTime(500));
        expect(video.currentTime).toBe(applied ? 24 : 0.1);
      }
    },
  );

  it.each([
    { order: "timeupdate first", transition: null, reject: false, target: 30 },
    { order: "seeked first", transition: 30_000, reject: false, target: 30 },
    { order: "timeupdate first", transition: 45_000, reject: false, target: 45 },
    { order: "timeupdate first", transition: null, reject: true, target: 30 },
    { order: "timeupdate first", transition: 45_000, reject: true, target: 30 },
    { order: "seeked first", transition: 30_000, reject: true, target: 30 },
  ])(
    "resolves a scrub into an intro ($order, stream position $transition, rejected $reject)",
    async ({ order, transition, reject, target }) => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "setTimeout", "clearTimeout"] });
      vi.mocked(watchPartyTransport).mockClear();
      vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
      const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      vi.mocked(createWatchParty).mockResolvedValue({
        partyID: "p1",
        content: "media-alpha",
        relaxed: true,
        members: [],
      });
      expect(await startWatchParty("media-alpha")).toBe(true);
      const response = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
      const applied = {
        partyID: "p1",
        applied: true,
        item: "media-alpha",
        positionMS: 30_000,
        presentAtMS: 0,
      };
      vi.mocked(watchPartyAutoSkip)
        .mockReturnValueOnce(response.promise)
        .mockResolvedValue(applied);
      vi.mocked(watchPartyTransport).mockImplementationOnce(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: 0,
      }));
      await act(async () => {
        renderPlayer(
          playerState({
            phase: "playing",
            markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 5, endSeconds: 30 }],
          }),
        );
      });

      const video = stageVideo();
      Object.defineProperty(video, "readyState", { value: 4 });
      fireEvent.pointerDown(video);
      video.currentTime = 10;
      fireEvent.seeking(video);
      if (order === "timeupdate first") fireEvent.timeUpdate(video);
      fireEvent.seeked(video);
      if (order === "seeked first") fireEvent.timeUpdate(video);

      expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
        partyID: "p1",
        item: "media-alpha",
        positionMS: 30_000,
      });
      expect(watchPartyTransport).not.toHaveBeenCalled();
      act(() => vi.advanceTimersByTime(500));
      expect(video.currentTime).toBe(10);

      const broadcast = (positionMS: number) =>
        act(async () => {
          stream.mock.lastCall?.[0](
            new MessageEvent("group.sync", {
              data: JSON.stringify({
                payload: {
                  groupID: "p1",
                  item: "media-alpha",
                  signal: "transition",
                  positionMS,
                  presentAtMS: 0,
                  paused: true,
                },
              }),
            }),
          );
        });
      const broadcastAfterError = reject && transition === 30_000;
      if (transition !== null && !broadcastAfterError) {
        await broadcast(transition);
        // An authoritative skip can move the player while the reply is delayed.
        if (transition === 30_000) expect(video.currentTime).toBe(30);
      }
      await act(async () => {
        if (reject) response.reject(new Error("Network unavailable"));
        else response.resolve(applied);
      });
      expect(watchPartyTransport).not.toHaveBeenCalled();
      if (broadcastAfterError) await broadcast(transition);
      if (reject) {
        await act(async () => vi.advanceTimersByTimeAsync(1000));
        expect(watchPartyAutoSkip).toHaveBeenCalledTimes(broadcastAfterError ? 1 : 2);
      }
      act(() => vi.advanceTimersByTime(500));
      expect(watchPartyTransport).not.toHaveBeenCalled();
      expect(video.currentTime).toBe(target);
    },
  );

  it.each([false, true])("handles a denied auto-skip (host also skips: %s)", async (hostSkips) => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    const anchor = { item: "media-alpha", positionMS: 0, presentAtMS: 0 };
    vi.mocked(acceptWatchParty).mockImplementationOnce(async () => {
      stream.mock.lastCall?.[0](
        new MessageEvent("group.sync", {
          data: JSON.stringify({
            payload: { groupID: "p1", signal: "roster", paused: true, ...anchor },
          }),
        }),
      );
      return { partyID: "p1", ...anchor };
    });
    expect(await joinWatchParty("p1")).toBe("media-alpha");
    const response = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
    vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(response.promise);
    vi.mocked(requestWatchPartyTransport).mockResolvedValueOnce({
      partyID: "p1",
      approved: false,
    });
    await act(async () => {
      renderPlayer(
        playerState({
          phase: "playing",
          markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 5, endSeconds: 30 }],
        }),
      );
    });
    const video = stageVideo();
    Object.defineProperty(video, "readyState", { value: 4 });
    fireEvent.pointerDown(video);
    video.currentTime = 10;
    fireEvent.seeking(video);
    fireEvent.timeUpdate(video);
    fireEvent.seeked(video);
    expect(watchPartyAutoSkip).toHaveBeenCalledTimes(1);
    expect(requestWatchPartyTransport).not.toHaveBeenCalled();

    if (hostSkips) {
      await act(async () => {
        stream.mock.lastCall?.[0](
          new MessageEvent("group.sync", {
            data: JSON.stringify({
              payload: {
                ...anchor,
                groupID: "p1",
                signal: "transition",
                positionMS: 30_000,
                paused: true,
              },
            }),
          }),
        );
      });
      expect(video.currentTime).toBe(30);
      expect(screen.queryByRole("button", { name: /undo/i })).not.toBeInTheDocument();
    }
    await act(async () => response.resolve({ partyID: "p1", applied: false, ...anchor }));
    if (hostSkips) {
      expect(requestWatchPartyTransport).not.toHaveBeenCalled();
      expect(screen.queryByRole("button", { name: /undo/i })).not.toBeInTheDocument();
      return;
    }
    expect(requestWatchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 10_000,
      paused: true,
    });
  });

  it("drops a member's scrub when the skip reply reveals a title change before sync", async () => {
    const { video, publish, partyID } = await mountPartyPlayer(true);
    const nextAnchor = { item: "media-beta", positionMS: 12_000, presentAtMS: Date.now() };
    vi.mocked(watchPartyAutoSkip).mockResolvedValueOnce({ partyID, applied: false, ...nextAnchor });
    vi.mocked(requestWatchPartyTransport).mockResolvedValueOnce({ partyID, approved: true });

    fireEvent.pointerDown(video);
    video.currentTime = 10;
    fireEvent.seeking(video);
    await act(async () => fireEvent.seeked(video));

    expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
      partyID,
      item: "media-alpha",
      positionMS: 30_000,
    });
    expect(getWatchParty().timeline?.item).toBe("media-alpha");
    expect(requestWatchPartyTransport).not.toHaveBeenCalled();

    await act(async () => publish(true, nextAnchor.positionMS, "transition", nextAnchor.item));
    expect(getWatchParty().timeline).toMatchObject(nextAnchor);
    expect(requestWatchPartyTransport).not.toHaveBeenCalled();
  });

  it.each([
    { delay: 1000, expired: false },
    { delay: 20_000, expired: true },
  ])(
    "handles a return to the current anchor while a skip is pending ($delay ms)",
    async ({ delay, expired }) => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
      vi.mocked(watchPartyTransport).mockClear();
      vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
      vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      vi.mocked(createWatchParty).mockResolvedValue({
        partyID: "p1",
        content: "media-alpha",
        relaxed: true,
        members: [],
      });
      expect(await startWatchParty("media-alpha")).toBe(true);
      const response = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
      vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(response.promise);
      vi.mocked(watchPartyTransport).mockImplementationOnce(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: 0,
      }));
      await act(async () => {
        renderPlayer(
          playerState({
            phase: "playing",
            markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 5, endSeconds: 30 }],
          }),
        );
      });
      const video = stageVideo();
      Object.defineProperty(video, "readyState", { value: 4 });
      for (const seconds of [10, 0]) {
        act(() => vi.advanceTimersByTime(1));
        fireEvent.pointerDown(video);
        video.currentTime = seconds;
        fireEvent.seeking(video);
        fireEvent.seeked(video);
      }
      expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
        partyID: "p1",
        item: "media-alpha",
        positionMS: 30_000,
      });
      expect(watchPartyTransport).not.toHaveBeenCalled();
      act(() => vi.advanceTimersByTime(delay));
      expect(video.currentTime).toBe(0);

      await act(async () =>
        response.resolve({
          partyID: "p1",
          applied: true,
          item: "media-alpha",
          positionMS: 30_000,
          presentAtMS: 0,
        }),
      );
      if (expired) {
        expect(watchPartyTransport).not.toHaveBeenCalled();
        act(() => vi.advanceTimersByTime(500));
        expect(video.currentTime).toBe(30);
      } else {
        expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
          partyID: "p1",
          item: "media-alpha",
          positionMS: 0,
          paused: true,
        });
        expect(video.currentTime).toBe(0);
      }
    },
  );

  it("holds a scrub to the auto-skip target until its anchor arrives", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "performance"] });
    vi.mocked(watchPartyTransport).mockClear();
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValue({
      partyID: "p1",
      content: "media-alpha",
      relaxed: true,
      members: [],
    });
    expect(await startWatchParty("media-alpha")).toBe(true);
    const response = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
    vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(response.promise);
    await act(async () => {
      renderPlayer(
        playerState({
          phase: "playing",
          markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 5, endSeconds: 30 }],
        }),
      );
    });
    const video = stageVideo();
    Object.defineProperty(video, "readyState", { value: 4 });
    video.currentTime = 10;
    fireEvent.timeUpdate(video);
    expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 30_000,
    });

    fireEvent.pointerDown(video);
    video.currentTime = 30;
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    act(() => vi.advanceTimersByTime(500));
    expect(video.currentTime).toBe(30);

    act(() => {
      stream.mock.lastCall?.[0](
        new MessageEvent("group.sync", {
          data: JSON.stringify({
            payload: {
              groupID: "p1",
              signal: "transition",
              item: "media-alpha",
              positionMS: 12_000,
              presentAtMS: 0,
              paused: true,
            },
          }),
        }),
      );
      vi.advanceTimersByTime(500);
    });
    expect(video.currentTime).toBe(30);

    await act(async () => {
      const anchor = { item: "media-alpha", positionMS: 30_000, presentAtMS: 0 };
      stream.mock.lastCall?.[0](
        new MessageEvent("group.sync", {
          data: JSON.stringify({
            payload: { groupID: "p1", signal: "transition", paused: true, ...anchor },
          }),
        }),
      );
      response.resolve({ partyID: "p1", applied: true, ...anchor });
    });
    expect(video.currentTime).toBe(30);
    expect(getWatchParty().timeline?.positionMS).toBe(30_000);
    expect(watchPartyTransport).not.toHaveBeenCalled();
    video.currentTime = 35;
    act(() => vi.advanceTimersByTime(500));
    expect(video.currentTime).toBe(30);
  });

  it.each(["transition", "response", "transition after lost response"])(
    "holds lead reports until the skip's %s",
    async (first) => {
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      vi.mocked(reportWatchPartyLeadPosition).mockClear();
      vi.mocked(watchPartyTransport).mockClear();
      vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.intro", value: "on" }]);
      const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      vi.mocked(createWatchParty).mockResolvedValue({
        partyID: "p1",
        content: "media-alpha",
        relaxed: false,
        members: [],
      });
      expect(await startWatchParty("media-alpha", 0, false, true)).toBe(true);

      const anchor = { item: "media-alpha", positionMS: 30_000, presentAtMS: Date.now() };
      const response = deferred<Awaited<ReturnType<typeof watchPartyAutoSkip>>>();
      vi.mocked(watchPartyAutoSkip).mockReturnValueOnce(response.promise);
      const broadcast = (positionMS: number) =>
        stream.mock.lastCall?.[0](
          new MessageEvent("group.sync", {
            data: JSON.stringify({
              payload: {
                ...anchor,
                groupID: "p1",
                signal: "transition",
                lead: true,
                positionMS,
                presentAtMS:
                  positionMS === anchor.positionMS ? anchor.presentAtMS : anchor.presentAtMS - 1,
              },
            }),
          }),
        );
      const reply = () => response.resolve({ ...anchor, partyID: "p1", applied: true });

      await act(async () => {
        renderPlayer(
          playerState({
            phase: "playing",
            markers: [{ title: "Intro", segmentKind: "intro", startSeconds: 0, endSeconds: 30 }],
          }),
        );
      });
      const video = stageVideo();
      Object.defineProperties(video, { readyState: { value: 4 }, paused: { value: false } });
      video.currentTime = 10;
      fireEvent.timeUpdate(video);
      expect(watchPartyAutoSkip).toHaveBeenCalledExactlyOnceWith({
        partyID: "p1",
        item: "media-alpha",
        positionMS: 30_000,
      });

      act(() => broadcast(12_000));
      act(() => vi.advanceTimersByTime(1000));
      expect(video.currentTime).toBe(10);
      expect(reportWatchPartyLeadPosition).not.toHaveBeenCalled();

      if (first === "transition after lost response") {
        await act(async () => response.reject(new Error("Network unavailable")));
        act(() => vi.advanceTimersByTime(1000));
        expect(video.currentTime).toBe(10);
        expect(reportWatchPartyLeadPosition).not.toHaveBeenCalled();
      }
      await act(async () => {
        if (first === "response") reply();
        else broadcast(30_000);
      });
      expect(video.currentTime).toBe(30);
      fireEvent.seeked(video);
      expect(watchPartyTransport).not.toHaveBeenCalled();
      act(() => vi.advanceTimersByTime(1000));
      expect(reportWatchPartyLeadPosition).toHaveBeenCalledExactlyOnceWith(
        "p1",
        expect.objectContaining({ positionMS: 30_000 }),
      );

      video.currentTime = 31;
      await act(async () => {
        if (first === "transition") reply();
        if (first === "response") broadcast(30_000);
      });
      expect(video.currentTime).toBe(31);
    },
  );
});

// feature:hls-error-recovery
describe("PlayerPage failure and recovery states", () => {
  beforeEach(() => vi.mocked(usePlayer).mockReset());

  it("offers Try again on a non-terminal message and routes it to the engine retry", () => {
    const { retry } = renderPlayer(
      playerState({ phase: "message", message: "Playback failed. Please try again." }),
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Playback failed. Please try again.");
    const tryAgain = screen.getByRole("button", { name: "Try again" });
    expect(retry).not.toHaveBeenCalled();
    fireEvent.click(tryAgain);
    expect(retry).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "Back to Browse" })).not.toBeInTheDocument();
  });

  it("starts the ASS fallback on the video mounted after Try again", () => {
    const state = playerState({ phase: "playing" });
    const { rerender, retry } = renderPlayer(state);
    const failedVideo = stageVideo();
    state.phase = "message";
    state.message = "Playback failed";
    rerender();
    expect(failedVideo).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(retry).toHaveBeenCalledOnce();
    state.phase = "playing";
    rerender();
    const video = stageVideo();
    expect(video).not.toBe(failedVideo);
    const track = { id: "styled", format: "ass", url: "/api/media/sidecar/grant/0.ass" };
    attachCaptionElements(video, [track], "en");
    act(() => showCaptionElement(video, track.id));
    expect(captionElement(video, track.id)).toHaveAttribute(
      "src",
      "/api/media/sidecar/grant/0.vtt",
    );
  });

  it("binds Up Next to the video mounted after Try again and hands focus across the swap (CORE-0600)", async () => {
    const state = playerState({
      phase: "playing",
      info: {
        mediaClass: "video",
        next: {
          mediaID: "media-v2",
          mediaClass: "video",
          title: "Sequel",
          streams: [{ kind: "direct-play", url: "/api/media/v2" }],
        },
      } as PlayerState["info"],
    });
    const { rerender } = renderPlayer(state);
    const failedVideo = presentFirstFrame();
    const failedStage = failedVideo.closest<HTMLElement>("[tabindex='-1']");
    act(() => failedStage?.focus());
    state.phase = "message";
    state.message = "Playback failed";
    rerender();
    // The message replaced the focused stage: its action takes focus.
    const tryAgain = screen.getByRole("button", { name: "Try again" });
    expect(tryAgain).toHaveFocus();
    fireEvent.click(tryAgain);
    state.phase = "playing";
    state.message = "";
    rerender();
    const video = presentFirstFrame();
    expect(video).not.toBe(failedVideo);
    // Try again unmounted itself: the new stage takes focus.
    expect(document.activeElement).not.toBe(document.body);
    expect(document.activeElement).toContainElement(video);
    // Up Next watches the new element's clock, not the detached one's.
    Object.defineProperty(video, "duration", { configurable: true, value: 200 });
    Object.defineProperty(video, "currentTime", { configurable: true, value: 195 });
    fireEvent.timeUpdate(video);
    expect(await screen.findByRole("region", { name: STRINGS.en.upNext })).toBeInTheDocument();
  });

  it("renders exactly one h1 on the player route (CORE-0089)", () => {
    renderPlayer(playerState({ phase: "playing" }));
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
  });

  it("keeps a reveal-terminal block terminal: Back to Browse, no retry", () => {
    const { retry } = renderPlayer(
      playerState({ phase: "terminal", terminal: true, message: "Unavailable" }),
    );
    expect(screen.getByRole("button", { name: "Back to Browse" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    expect(retry).not.toHaveBeenCalled();
  });

  it("renders a non-modal reconnecting status while hls.js recovers", () => {
    renderPlayer(playerState({ phase: "playing", hlsActive: true, recovering: true }));
    presentFirstFrame();
    expect(playerStatus()).toHaveAttribute("aria-live", "polite");
    expect(playerStatus()).toHaveTextContent("Reconnecting…");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the status live region mounted and changes only its text (CORE-0600)", () => {
    const state = playerState({ phase: "playing", hlsActive: true });
    const { rerender } = renderPlayer(state);
    presentFirstFrame();
    const region = playerStatus();
    expect(region).toBeEmptyDOMElement();
    state.recovering = true;
    rerender();
    expect(playerStatus()).toBe(region);
    expect(region).toHaveTextContent("Reconnecting…");
  });

  it("offers Back to Browse, not Try again, when another attempt cannot help (CORE-1146)", () => {
    const { retry } = renderPlayer(
      playerState({
        phase: "message",
        message: "This item is not available.",
        action: "back",
      }),
    );
    expect(screen.getByRole("alert")).toHaveTextContent("This item is not available.");
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Back to Browse" }));
    expect(retry).not.toHaveBeenCalled();
  });

  it("keeps the server's reason behind a Details disclosure (CORE-1146, CORE-2011)", () => {
    renderPlayer(
      playerState({
        phase: "message",
        message: "Playback unavailable.",
        detail: "playback info unavailable",
      }),
    );
    const reason = screen.getByText("Message from the server: playback info unavailable");
    expect(reason.closest("details")).not.toHaveAttribute("open");
    expect(screen.getByText("Details").tagName).toBe("SUMMARY");
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("explains an incomplete source with Back to Browse and no Try again (CORE-2380)", () => {
    const reason = unavailableReason("media-source-incomplete", {
      sourceEndsEarly: STRINGS.en.playbackSourceEndsEarly,
    });
    const { retry } = renderPlayer(playerState({ phase: "message", ...reason }));
    expect(screen.getByRole("alert")).toHaveTextContent(STRINGS.en.playbackSourceEndsEarly);
    expect(screen.queryByRole("button", { name: "Try again" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Back to Browse" }));
    expect(retry).not.toHaveBeenCalled();
  });

  it("passes copy for every unavailable reason to the engine", () => {
    renderPlayer(playerState({ phase: "loading" }));
    const messages = vi.mocked(usePlayer).mock.calls.at(-1)?.[1];
    expect(messages).toMatchObject({
      mediaFileMissing: expect.any(String),
      mediaNotAvailable: expect.any(String),
      transcodeDisallowed: expect.any(String),
      streamLimitReached:
        "This profile has reached its stream limit. Stop another stream, then try again.",
      transcodeCapacityReached: expect.any(String),
      dolbyVisionUnavailable: expect.any(String),
      hdrToneMapUnavailable: expect.any(String),
      hdrToneMapDisabled: expect.any(String),
      sourceEndsEarly: STRINGS.en.playbackSourceEndsEarly,
    });
  });

  it("shows Waiting for network instead of Reconnecting while offline (CORE-1362)", () => {
    renderPlayer(
      playerState({ phase: "playing", hlsActive: true, recovering: true, waitingForNetwork: true }),
    );
    presentFirstFrame();
    expect(playerStatus()).toHaveTextContent("Waiting for network…");
    expect(screen.queryByText("Reconnecting…")).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("PlayerPage loading spinner (CORE-1363)", () => {
  beforeEach(() => vi.mocked(usePlayer).mockReset());
  afterEach(() => vi.useRealTimers());

  it("shows while playback info loads", () => {
    renderPlayer(playerState({ phase: "loading" }));
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
  });

  it("shows from attach until the first frame", () => {
    renderPlayer(playerState({ phase: "playing" }));
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
    presentFirstFrame();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("shows when playback waits for data longer than 500 ms, and clears when it resumes", () => {
    vi.useFakeTimers();
    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    Object.defineProperty(video, "paused", { configurable: true, value: false });
    fireEvent.waiting(video);
    act(() => {
      vi.advanceTimersByTime(499);
    });
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
    fireEvent.playing(video);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("clears a stall once time moves again", () => {
    vi.useFakeTimers();
    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    Object.defineProperty(video, "paused", { configurable: true, value: false });
    fireEvent.stalled(video);
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
    video.currentTime = 5;
    fireEvent.timeUpdate(video);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("stays hidden for a wait while paused", () => {
    vi.useFakeTimers();
    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    fireEvent.waiting(video);
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("uses the backdrop as the video poster", async () => {
    vi.mocked(fetchMedia).mockResolvedValueOnce({
      id: "media-alpha",
      title: "Alpha",
      artworkSlots: { poster: "/art/poster.jpg", backdrop: "/art/backdrop.jpg" },
      credits: [],
    } as never);
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
    );
    await waitFor(() => expect(stageVideo()).toHaveAttribute("poster", "/art/backdrop.jpg"));
  });
});

describe("PlayerPage audio items (CORE-1143)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
  });

  const queue = [
    { id: "media-prev", title: "Before" },
    { id: "media-alpha", title: "Alpha" },
    { id: "media-next", title: "After" },
  ];

  it("shows the video surface, not the artwork stage, for a composed-picture audio item (CORE-1656)", () => {
    renderPlayer(
      playerState({
        phase: "playing",
        info: { mediaClass: "audio", reason: "composed-picture" } as PlayerState["info"],
      }),
      { title: "Alpha" },
    );
    expect(document.querySelector(".bf-audio-stage")).toBeNull();
    expect(document.querySelector("video")).not.toBeNull();
  });

  it("shows artwork, title and credits for an audio item, and declares the queue's next item", async () => {
    vi.mocked(fetchMedia).mockResolvedValueOnce({
      id: "media-alpha",
      title: "Alpha",
      artworkSlots: { poster: "/art/alpha.jpg" },
      credits: [
        { entityID: "p1", title: "Ann", kind: "artist", archetype: "person", relation: "by" },
        { entityID: "c1", title: "Record", kind: "album", archetype: "container", relation: "on" },
      ],
    } as never);
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Alpha", queue, queueIdentity: "viewer-1" },
    );

    expect(await screen.findByText("Ann")).toBeInTheDocument();
    expect(screen.getByText("Record")).toBeInTheDocument();
    expect(screen.getByText("2 of 3")).toBeInTheDocument();
    expect(document.querySelector(".bf-audio-artwork img")).toHaveAttribute(
      "src",
      "/art/alpha.jpg",
    );
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe("media-next");

    await waitFor(() => {
      const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
      expect(props?.onPreviousInQueue).toBeTypeOf("function");
      expect(props?.onNextInQueue).toBeTypeOf("function");
      expect(props?.showSkipIntervalCollection).toBe("Record");
    });
  });

  it("declares an empty next item on a card queue's last item, so Play all is not resumed", () => {
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Alpha", queue: queue.slice(0, 2), queueIdentity: "viewer-1" },
    );
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe("");
  });

  it("drops a queue listed for another viewer identity (relock or profile switch)", () => {
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Alpha", queue, queueIdentity: "viewer-revealed" },
    );
    expect(screen.queryByText("2 of 3")).toBeNull();
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBeUndefined();
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(props?.onPreviousInQueue).toBeUndefined();
    expect(props?.onNextInQueue).toBeUndefined();
  });

  it("keeps the video stage, and no queue controls, for a video item without a queue", () => {
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
    );
    expect(document.querySelector(".bf-audio-stage")).toBeNull();
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(props?.onPreviousInQueue).toBeUndefined();
    expect(props?.onNextInQueue).toBeUndefined();
    expect(props?.showSkipIntervalLabel).toBe("");
  });
});

describe("PlayerPage episode credits Up Next (CORE-5285)", () => {
  afterEach(() => {
    viewer.manifest = undefined;
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
  });

  it("honors the profile autoplay policy and lets the credits card own the range", async () => {
    viewer.manifest = {
      profileID: viewer.profileID,
      revealed: true,
      generatedAt: "",
      libraries: [{ id: "tv", title: "TV", pluginID: "filmtv", icon: "tv", previewClips: false }],
      navigation: [],
      layouts: [],
      theme: { accentColor: "" },
    };
    vi.mocked(fetchMedia).mockResolvedValueOnce({
      id: "media-alpha",
      title: "Current episode",
      libraryID: "tv",
      mediaClass: "video",
      favorited: false,
      credits: [
        { entityID: "show", title: "Show", archetype: "container", kind: "series", relation: "in" },
      ],
    });
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "autoskip.credits", value: "on" }]);
    renderPlayer(
      playerState({
        phase: "playing",
        info: {
          mediaClass: "video",
          playerSpec: { queue: { autoplayNext: false } },
          next: {
            mediaID: "media-v2",
            mediaClass: "video",
            title: "Next Episode",
            streams: [{ kind: "direct-play", url: "/api/media/v2" }],
          },
        } as PlayerState["info"],
        markers: [{ segmentKind: "credits", title: "Credits", startSeconds: 60, endSeconds: 80 }],
      }),
    );
    await act(async () => {});
    const video = presentFirstFrame();
    Object.defineProperty(video, "duration", { configurable: true, value: 100 });
    Object.defineProperty(video, "paused", { configurable: true, value: false });
    video.currentTime = 61;
    fireEvent.timeUpdate(video);
    const card = screen.getByRole("region", { name: STRINGS.en.upNext });
    expect(video.currentTime).toBe(61);
    expect(within(card).getByRole("button", { name: STRINGS.en.playNow })).toBeVisible();
    expect(within(card).queryByText(/Playing in/)).not.toBeInTheDocument();
    fireEvent.click(within(card).getByRole("button", { name: STRINGS.en.dismiss }));
    fireEvent.ended(video);
    expect(screen.queryByRole("region", { name: STRINGS.en.upNext })).not.toBeInTheDocument();
  });
});

describe("PlayerPage video sleep timer (CORE-3696)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
  });
  afterEach(() => {
    vi.mocked(PlayerTransport).mockImplementation(() => <></>);
  });

  const video = () =>
    playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] });

  it("hands the video settings sheet the sleep timer, not the listening controls", () => {
    renderPlayer(video());
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(props?.sleepTimer).toBeTypeOf("function");
    expect(props?.listening).toBeUndefined();
  });

  it("arms a minutes timer from the video sheet and cancels it with Off", async () => {
    vi.mocked(PlayerTransport).mockImplementation((props) => (
      <div>{props.sleepTimer?.({ current: null }, "left")}</div>
    ));
    renderPlayer(video());

    fireEvent.click(screen.getByRole("button", { name: "Sleep timer: Off" }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "15 min" }));
    expect(
      await screen.findByRole("button", { name: /^Sleep timer: 1[45]:\d\d left$/ }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Sleep timer: / }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "Off" }));
    expect(await screen.findByRole("button", { name: "Sleep timer: Off" })).toBeInTheDocument();
  });

  it("arms an end-of-item timer for the video", async () => {
    vi.mocked(PlayerTransport).mockImplementation((props) => (
      <div>{props.sleepTimer?.({ current: null }, "left")}</div>
    ));
    renderPlayer(video());
    fireEvent.click(screen.getByRole("button", { name: "Sleep timer: Off" }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "When this item ends" }));
    await waitFor(() =>
      expect(document.querySelector(".bf-settings-row[data-active]")).not.toBeNull(),
    );
    fireEvent.click(document.querySelector(".bf-settings-row") as HTMLElement);
    expect(
      await screen.findByRole("menuitemradio", { name: "When this item ends" }),
    ).toHaveAttribute("aria-checked", "true");
  });
});

describe("PlayerPage class-narrowed queue (CORE-1490, CORE-1309)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
  });

  const audioInfo = (next?: { mediaID: string; mediaClass: string }) =>
    ({ mediaClass: "audio", ...(next ? { next } : {}) }) as PlayerState["info"];
  const lastTransportProps = () => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
  const lastPlayedID = () => vi.mocked(usePlayer).mock.calls.at(-1)?.[0];

  const episode = {
    id: "media-alpha",
    title: "Current",
    mediaClass: "video",
    favorited: false,
    credits: [
      {
        entityID: "group",
        title: "Group",
        kind: "group",
        archetype: "container",
        relation: "member",
      },
    ],
  };
  const current = {
    id: episode.id,
    kind: "media",
    title: episode.title,
    mediaClass: "video",
  };
  const following = { ...current, id: "media-next", title: "Next" };

  it("declares the ordered successor on the first playback request on direct entry and reload", async () => {
    for (let load = 0; load < 2; load++) {
      vi.mocked(usePlayer).mockClear();
      vi.mocked(fetchMedia).mockResolvedValueOnce(episode);
      vi.mocked(fetchMediaForEntity).mockResolvedValueOnce([current, following]);
      vi.mocked(fetchMemberOrder).mockResolvedValueOnce([
        { media: current, sortOrder: 0 },
        { media: following, sortOrder: 7 },
      ]);
      const view = renderPlayer(playerState({}), null);
      await waitFor(() =>
        expect(vi.mocked(usePlayer).mock.calls.find(([id]) => id === episode.id)?.[3]).toBe(
          following.id,
        ),
      );
      view.unmount();
    }
  });

  it.each([
    [following, current, 2],
    [current, { ...following, locked: true }, 2],
    [current, following, 1],
    [current, following, undefined],
    [current, { ...following, playsAlone: true }, 2],
  ])(
    "does not infer a successor beyond a boundary or unsafe order %j",
    async (first, second, order) => {
      vi.mocked(fetchMemberOrder).mockResolvedValueOnce([
        { media: current, sortOrder: 1 },
        { media: following, sortOrder: order },
      ]);
      vi.mocked(usePlayer).mockClear();
      vi.mocked(fetchMedia).mockResolvedValueOnce(episode);
      vi.mocked(fetchMediaForEntity).mockResolvedValueOnce([first, second]);
      renderPlayer(playerState({}), null);
      await waitFor(() =>
        expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === episode.id)).toBe(true),
      );
      expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBeFalsy();
    },
  );

  it("cancels a direct video read when the player leaves", async () => {
    vi.mocked(fetchMedia).mockResolvedValueOnce(episode);
    vi.mocked(fetchMediaForEntity)
      .mockClear()
      .mockImplementationOnce(() => new Promise(() => {}));
    const view = renderPlayer(playerState({}), null);
    await waitFor(() => expect(fetchMediaForEntity).toHaveBeenCalled());
    const signal = vi.mocked(fetchMediaForEntity).mock.calls[0]?.[1];
    view.unmount();
    expect(signal?.aborted).toBe(true);
  });

  it.each([
    { lockedIndex: 2, position: 1 },
    { lockedIndex: 1, position: 2 },
  ])(
    "recovers the displayed order on a direct audio URL with locked index $lockedIndex",
    async ({ lockedIndex, position }) => {
      const alpha = {
        id: "media-alpha",
        title: "Alpha",
        mediaClass: "audio",
        favorited: false,
        credits: [
          {
            entityID: "container-a",
            relation: "member",
            title: "Container",
            archetype: "container",
            kind: "group",
          },
        ],
      };
      const next = { ...alpha, id: "media-next", title: "After" };
      vi.mocked(fetchMedia).mockResolvedValueOnce(alpha);
      vi.mocked(fetchMediaForEntity).mockResolvedValueOnce([
        { ...next, kind: "media", index: 3 },
        { ...alpha, kind: "media", index: 1 },
        { ...alpha, kind: "media", id: "locked", locked: true, index: lockedIndex },
      ]);
      const readRows = vi
        .spyOn(browse, "fetchMediaRows")
        .mockResolvedValueOnce({ [alpha.id]: alpha, [next.id]: next });
      try {
        renderPlayer(playerState({ phase: "playing", info: audioInfo() }), null);
        expect(await screen.findByText(`${position} of 2`)).toBeInTheDocument();
        expect(readRows).toHaveBeenCalledWith(
          ["media-next", "media-alpha"],
          expect.any(AbortSignal),
          { positions: true },
        );
        act(() => {
          if (position === 1) lastTransportProps()?.onNextInQueue?.();
          else lastTransportProps()?.onPreviousInQueue?.();
        });
        await waitFor(() => expect(lastPlayedID()).toBe("media-next"));
      } finally {
        readRows.mockRestore();
      }
    },
  );

  it("leaves direct standalone playback alone", async () => {
    vi.mocked(fetchMediaForEntity).mockClear();
    vi.mocked(fetchMedia).mockResolvedValueOnce({
      id: "media-alpha",
      title: "Alpha",
      mediaClass: "audio",
      favorited: false,
      playsAlone: true,
      credits: [
        {
          entityID: "container-a",
          relation: "member",
          title: "Container",
          archetype: "container",
          kind: "group",
        },
      ],
    });
    renderPlayer(playerState({ phase: "playing", info: audioInfo() }), null);
    await screen.findByRole("heading", { level: 1, name: "Alpha" });
    expect(fetchMediaForEntity).not.toHaveBeenCalled();
    expect(lastTransportProps()?.onNextInQueue).toBeUndefined();
  });

  it("steps only through tracks of a mixed queue whose rows report their class", async () => {
    renderPlayer(playerState({ phase: "playing", info: audioInfo() }), {
      title: "Alpha",
      queue: [
        { id: "media-prev", title: "Before", mediaClass: "audio" },
        { id: "media-v1", title: "Film", mediaClass: "video" },
        { id: "media-alpha", title: "Alpha", mediaClass: "audio" },
        { id: "media-v2", title: "Clip", mediaClass: "video" },
        { id: "media-next", title: "After", mediaClass: "audio" },
      ],
      queueIdentity: "viewer-1",
    });
    expect(screen.getByText("2 of 3")).toBeInTheDocument();
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe("media-next");

    act(() => lastTransportProps()?.onNextInQueue?.());
    await waitFor(() => expect(lastPlayedID()).toBe("media-next"));
    // The narrowed queue travels with it: the videos stay out.
    expect(screen.getByText("3 of 3")).toBeInTheDocument();
  });

  it("persists pinned playlist state, shifts audio stage, hides inline up next, and unpins on close", async () => {
    window.localStorage.setItem("beamfall.player.playlistPinned", "true");
    try {
      renderPlayer(playerState({ phase: "playing", info: audioInfo() }), {
        title: "Alpha",
        queue: [
          { id: "media-prev", title: "Before", mediaClass: "audio" },
          { id: "media-alpha", title: "Alpha", mediaClass: "audio" },
          { id: "media-next", title: "After", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
      });

      const drawer = screen.getByRole("complementary", { name: "Playlist" });
      expect(drawer).toHaveAttribute("data-pinned", "true");
      expect(document.querySelector(".bf-player-stage")).toHaveClass(
        "is-audio",
        "has-upnext-docked",
      );
      expect(document.querySelector(".bf-player-stage")).toHaveAttribute(
        "data-playlist-pinned",
        "true",
      );
      expect(document.querySelector(".bf-audio-stage")).toHaveAttribute(
        "data-playlist-pinned",
        "true",
      );
      expect(document.querySelector(".bf-audio-upnext")).toBeNull();

      // Remains open and pinned across track changes.
      act(() => lastTransportProps()?.onNextInQueue?.());
      await waitFor(() => expect(lastPlayedID()).toBe("media-next"));
      expect(screen.getByRole("complementary", { name: "Playlist" })).toBe(drawer);
      expect(drawer).toHaveAttribute("data-pinned", "true");
      expect(screen.getByRole("button", { name: "After" })).toHaveAttribute("aria-current", "true");

      // Clicking × unpins and closes the drawer, restoring the inline Up next glance.
      fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
      console.log(
        "STORAGE AFTER CLICK:",
        window.localStorage.getItem("beamfall.player.playlistPinned"),
      );
      expect(screen.queryByRole("complementary", { name: "Playlist" })).toBeNull();
      expect(window.localStorage.getItem("beamfall.player.playlistPinned")).toBeNull();
      expect(document.querySelector(".bf-player-stage")).toHaveClass("is-audio");
      expect(document.querySelector(".bf-player-stage")).not.toHaveClass("has-upnext-docked");
      expect(document.querySelector(".bf-player-stage")).not.toHaveAttribute(
        "data-playlist-pinned",
      );
      expect(document.querySelector(".bf-audio-stage")).not.toHaveAttribute("data-playlist-pinned");
    } finally {
      window.localStorage.removeItem("beamfall.player.playlistPinned");
    }
  });

  it("keeps the unpinned playlist mounted without duplicate previews across a pick", async () => {
    renderPlayer(playerState({ phase: "playing", info: audioInfo() }), {
      title: "Alpha",
      queue: [
        { id: "media-prev", title: "Before", mediaClass: "audio" },
        { id: "media-alpha", title: "Alpha", mediaClass: "audio" },
        { id: "media-next", title: "After", mediaClass: "audio" },
      ],
      queueIdentity: "viewer-1",
    });

    const stage = document.querySelector(".bf-player-stage");
    expect(stage).toHaveClass("is-audio");
    expect(stage).not.toHaveClass("has-upnext-docked");

    act(() => lastTransportProps()?.onUpNextToggle?.());
    const drawer = screen.getByRole("complementary", { name: "Playlist" });
    expect(document.querySelector(".bf-audio-upnext")).toBeNull();
    fireEvent.click(within(drawer).getByRole("button", { name: "After" }));
    await waitFor(() => expect(lastPlayedID()).toBe("media-next"));
    expect(screen.getByRole("complementary", { name: "Playlist" })).toBe(drawer);
    expect(within(drawer).getByRole("button", { name: "After" })).toHaveAttribute(
      "aria-current",
      "true",
    );
    expect(stage).toHaveClass("is-audio", "has-upnext-docked");

    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("complementary", { name: "Playlist" })).toBeNull();
    expect(stage).not.toHaveClass("has-upnext-docked");
  });

  it("drops the declared next item once playback-info reports it is a video", async () => {
    renderPlayer(
      playerState({
        phase: "playing",
        info: audioInfo({ mediaID: "media-v1", mediaClass: "video" }),
      }),
      {
        title: "Alpha",
        queue: [
          { id: "media-alpha", title: "Alpha" },
          { id: "media-v1", title: "Film" },
          { id: "media-t2", title: "Second" },
        ],
        queueIdentity: "viewer-1",
      },
    );
    expect(await screen.findByText("1 of 2")).toBeInTheDocument();

    act(() => lastTransportProps()?.onNextInQueue?.());
    await waitFor(() => expect(lastPlayedID()).toBe("media-t2"));
    expect(screen.getByText("2 of 2")).toBeInTheDocument();
  });

  it("never auto-advances into an issued next the learned class removed (CORE-1732)", async () => {
    // An unclassified queue of a track then a video: playback-info issues the
    // video as next (with streams) before its class is known.
    renderPlayer(
      playerState({
        phase: "playing",
        info: {
          mediaClass: "audio",
          next: {
            mediaID: "media-v1",
            mediaClass: "video",
            streams: [{ kind: "direct-play", url: "/api/media/v1" }],
          },
        } as PlayerState["info"],
      }),
      {
        title: "Alpha",
        queue: [
          { id: "media-alpha", title: "Alpha" },
          { id: "media-v1", title: "Film" },
        ],
        queueIdentity: "viewer-1",
      },
    );
    // Learning the video's class leaves the track alone in its queue.
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe(""));
    expect(lastTransportProps()?.onNextInQueue).toBeUndefined();

    fireEvent.ended(stageVideo());
    await act(async () => {});
    expect(lastPlayedID()).toBe("media-alpha");
    expect(vi.mocked(usePlayer).mock.calls.some((call) => call[0] === "media-v1")).toBe(false);
  });

  it("still advances into an issued next of the playing class without a card queue", async () => {
    renderPlayer(
      playerState({
        phase: "playing",
        info: {
          mediaClass: "audio",
          next: {
            mediaID: "media-t2",
            mediaClass: "audio",
            streams: [{ kind: "direct-play", url: "/api/media/t2" }],
          },
        } as PlayerState["info"],
      }),
      { title: "Alpha" },
    );
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(lastPlayedID()).toBe("media-t2"));
  });

  it("ignores a premature ended event mid-song and advances once at genuine end", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      renderPlayer(
        playerState({
          phase: "playing",
          info: {
            mediaClass: "audio",
            timeline: { durationSeconds: 200 },
            next: {
              mediaID: "media-t2",
              mediaClass: "audio",
              streams: [{ kind: "direct-play", url: "/api/media/t2" }],
            },
          } as PlayerState["info"],
        }),
        { title: "Alpha" },
      );
      const video = stageVideo();
      Object.defineProperty(video, "duration", { configurable: true, value: 200 });
      video.currentTime = 15;
      fireEvent.ended(video);
      await act(async () => {});
      expect(lastPlayedID()).toBe("media-alpha");
      expect(warn).toHaveBeenCalledWith(
        "[beamfall:player] ignored premature audio ended",
        expect.objectContaining({
          mediaId: "media-alpha",
          currentTime: 15,
          effectiveDuration: 200,
          elemDuration: 200,
        }),
      );

      video.currentTime = 199.5;
      fireEvent.ended(video);
      await waitFor(() => expect(lastPlayedID()).toBe("media-t2"));
      expect(
        vi.mocked(usePlayer).mock.calls.filter(([id]) => id === "media-t2").length,
      ).toBeGreaterThanOrEqual(1);
    } finally {
      warn.mockRestore();
    }
  });

  it("advances when ended fires at video.duration even if infoDuration is 5s longer", async () => {
    renderPlayer(
      playerState({
        phase: "playing",
        info: {
          mediaClass: "audio",
          timeline: { durationSeconds: 205 },
          next: {
            mediaID: "media-t2",
            mediaClass: "audio",
            streams: [{ kind: "direct-play", url: "/api/media/t2" }],
          },
        } as PlayerState["info"],
      }),
      { title: "Alpha" },
    );
    const video = stageVideo();
    Object.defineProperty(video, "duration", { configurable: true, value: 200 });
    video.currentTime = 200;
    fireEvent.ended(video);
    await waitFor(() => expect(lastPlayedID()).toBe("media-t2"));
  });

  it("ignores premature ended when video.duration is truncated (0.5s) against infoDuration (459s) and recovers at most once", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      renderPlayer(
        playerState({
          phase: "playing",
          info: {
            mediaClass: "audio",
            timeline: { durationSeconds: 459 },
            next: {
              mediaID: "media-t2",
              mediaClass: "audio",
              streams: [{ kind: "direct-play", url: "/api/media/t2" }],
            },
          } as PlayerState["info"],
        }),
        { title: "Alpha" },
      );
      const video = stageVideo();
      const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);
      Object.defineProperty(video, "duration", { configurable: true, value: 0.5 });
      video.currentTime = 0.5;
      fireEvent.ended(video);
      await act(async () => {});
      expect(lastPlayedID()).toBe("media-alpha");
      expect(playSpy).toHaveBeenCalledTimes(1);
      expect(video.currentTime).toBe(0);
      expect(warn).toHaveBeenCalledWith(
        "[beamfall:player] ignored premature audio ended",
        expect.objectContaining({
          mediaId: "media-alpha",
          currentTime: 0.5,
          effectiveDuration: 459,
          elemDuration: 0.5,
        }),
      );

      // A repeated premature ended for the same mediaId stays blocked without looping recovery.
      video.currentTime = 0.5;
      fireEvent.ended(video);
      await act(async () => {});
      expect(lastPlayedID()).toBe("media-alpha");
      expect(playSpy).toHaveBeenCalledTimes(1);

      // Once full duration metadata arrives and playback reaches EOF, it advances.
      Object.defineProperty(video, "duration", { configurable: true, value: 459 });
      video.currentTime = 459;
      fireEvent.ended(video);
      await waitFor(() => expect(lastPlayedID()).toBe("media-t2"));
    } finally {
      warn.mockRestore();
    }
  });

  it("ignores instant spurious ended (< 1500ms after play start from 0) on a 200s muted track even if currentTime jumped", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date("2026-12-15T15:00:00Z"));
      renderPlayer(
        playerState({
          phase: "playing",
          info: {
            mediaClass: "audio",
            timeline: { durationSeconds: 200 },
            next: {
              mediaID: "media-t2",
              mediaClass: "audio",
              streams: [{ kind: "direct-play", url: "/api/media/t2" }],
            },
          } as PlayerState["info"],
        }),
        { title: "Alpha" },
      );
      const video = stageVideo();
      const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);
      let paused = false;
      Object.defineProperty(video, "paused", { configurable: true, get: () => paused });
      Object.defineProperty(video, "duration", { configurable: true, value: 200 });
      setListenerMuted(video, true);
      video.currentTime = 0;
      fireEvent.play(video);
      fireEvent.playing(video);

      // Jump currentTime to 200 and fire ended 200ms after starting from 0.
      vi.advanceTimersByTime(200);
      video.currentTime = 200;
      fireEvent.ended(video);
      await act(async () => {});
      expect(lastPlayedID()).toBe("media-alpha");
      expect(playSpy).toHaveBeenCalledTimes(1);
      expect(video.currentTime).toBe(0);
      expect(warn).toHaveBeenCalledWith(
        "[beamfall:player] ignored premature audio ended",
        expect.objectContaining({
          mediaId: "media-alpha",
          currentTime: 200,
          effectiveDuration: 200,
          reason: "wall-clock",
        }),
      );

      // After real playback time (>= 1500ms), ending at 200 advances normally.
      vi.advanceTimersByTime(2000);
      video.currentTime = 200;
      fireEvent.ended(video);
      await act(async () => {});
      expect(lastPlayedID()).toBe("media-t2");
    } finally {
      vi.useRealTimers();
      warn.mockRestore();
    }
  });

  it("does not advance into an issued next once the media read says plays-alone (CORE-3147)", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Alpha",
      playsAlone: true,
      credits: [],
    } as never);
    renderPlayer(
      playerState({
        phase: "playing",
        info: {
          mediaClass: "audio",
          next: {
            mediaID: "media-t2",
            mediaClass: "audio",
            streams: [{ kind: "direct-play", url: "/api/media/t2" }],
          },
        } as PlayerState["info"],
      }),
      { title: "Alpha" },
    );
    await screen.findByRole("heading", { name: "Alpha", level: 1 });
    fireEvent.ended(stageVideo());
    await act(async () => {});
    expect(lastPlayedID()).not.toBe("media-t2");
    vi.mocked(fetchMedia).mockResolvedValue(null);
  });

  it("shows the audio stage while loading when the queue entry is a track", () => {
    renderPlayer(playerState({ phase: "loading" }), {
      title: "Alpha",
      queue: [
        { id: "media-alpha", title: "Alpha", mediaClass: "audio" },
        { id: "media-v1", title: "Film", mediaClass: "video" },
      ],
      queueIdentity: "viewer-1",
    });
    const stage = document.querySelector(".bf-audio-stage");
    expect(stage).not.toBeNull();
    // The history title stays off until the media read settles on the item.
    expect(stage).not.toHaveTextContent("Alpha");
    expect(stage?.querySelector("[data-visualizer-slot]")).not.toBeNull();
    // Only the track remains, so there is no "1 of 2" and no next to declare.
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe("");
  });

  it("keeps the video stage while loading a video or an item of unknown class", () => {
    renderPlayer(playerState({ phase: "loading" }), {
      title: "Alpha",
      queue: [
        { id: "media-alpha", title: "Alpha", mediaClass: "video" },
        { id: "media-t1", title: "Track" },
      ],
      queueIdentity: "viewer-1",
    });
    expect(document.querySelector(".bf-audio-stage")).toBeNull();
    // An entry of unknown class stays queued.
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe("media-t1");
  });
});

// An advance resets the engine for the next item, but the audio stage, its
// words and the transport stay up until that item's data arrives (CORE-2363).
describe("PlayerPage server Play Queue", () => {
  const a = { id: "track-a", title: "A", mediaClass: "audio" };
  const b = { id: "track-b", title: "B", mediaClass: "audio" };
  const c = { id: "track-c", title: "C", mediaClass: "audio" };
  const locked = { id: "track-locked", title: "Locked", mediaClass: "audio", locked: true };
  const videoRow = { id: "film", title: "Film", mediaClass: "video" };
  let rows = [a, locked, b, videoRow, c];
  let serverSession = { profileID: "profile-a", revealed: true };
  let queueMedia: GenericMediaInfo | null;
  let mediaSession: typeof serverSession | undefined;
  let readQueue: Mock<
    () => Promise<{ sourceItems: typeof rows; currentSession: typeof serverSession }>
  >;
  let graphql: MockInstance<typeof api.graphql>;
  let pause: MockInstance<HTMLMediaElement["pause"]>;
  let location: ReturnType<typeof useLocation>;
  let go: NavigateFunction;
  const restart = vi.fn();

  const controls = () => vi.mocked(PlayerTransport).mock.lastCall?.[0];
  const playingID = () => vi.mocked(usePlayer).mock.lastCall?.[0];
  const gapless = () => vi.mocked(useGaplessAudio).mock.lastCall?.[0];

  async function mockWithRealTransport() {
    const actual = await vi.importActual<typeof import("../player/PlayerTransport")>(
      "../player/PlayerTransport",
    );
    vi.mocked(PlayerTransport).mockImplementation((props) => <actual.PlayerTransport {...props} />);
  }

  function LocationProbe() {
    location = useLocation();
    go = useNavigate();
    return null;
  }

  function renderQueue(
    id = b.id,
    nextID = c.id,
    search = "?playQueue=profile-a",
    hosted = false,
    navState?: Record<string, unknown>,
  ) {
    const videoRef: { current: HTMLVideoElement | null } = { current: null };
    vi.mocked(usePlayer).mockImplementation((mediaID) => ({
      videoRef,
      hlsRef: { current: null },
      state: playerState({
        phase: mediaID ? "playing" : "loading",
        mediaID,
        info: mediaID
          ? {
              mediaClass: "audio",
              next: {
                mediaID: nextID,
                mediaClass: "audio",
                title: "Stale playback-info title",
                streams: [{ kind: "direct-play", url: "/api/next.mp3" }],
              },
            }
          : null,
      }),
      retry: vi.fn(),
      restart,
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    }));
    const routes = () => (
      <Routes>
        <Route path="/watch/*" element={<PlayerPage />} />
        <Route path="/search" element={<p>Search results</p>} />
      </Routes>
    );
    const initialEntry = navState
      ? { pathname: `/watch/${id}`, search, state: { skipPrePlay: true, ...navState } }
      : `/watch/${id}${search}`;
    const tree = () => (
      <I18nProvider>
        <MemoryRouter initialEntries={[initialEntry]}>
          <LocationProbe />
          {hosted ? <PlayerHost>{routes()}</PlayerHost> : routes()}
        </MemoryRouter>
      </I18nProvider>
    );
    const view = render(tree());
    return { rerender: () => view.rerender(tree()) };
  }

  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(useGaplessAudio).mockClear();
    vi.mocked(fetchPrePlayQueue).mockClear();
    viewer.refresh.mockClear();
    restart.mockClear();
    rows = [a, locked, b, videoRow, c];
    serverSession = { profileID: "profile-a", revealed: true };
    queueMedia = null;
    mediaSession = undefined;
    readQueue = vi.fn(async () => ({ sourceItems: rows, currentSession: serverSession }));
    graphql = vi.spyOn(api, "graphql").mockImplementation(async (query) => {
      if (query.startsWith("query MusicQueueMedia")) {
        return { media: queueMedia, currentSession: mediaSession ?? serverSession };
      }
      return readQueue();
    });
    pause = vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  });

  afterEach(() => {
    viewer.profileID = "profile-a";
    viewer.revealed = true;
    viewer.identity = "viewer-1";
    setIdentityEpochSignal();
    graphql.mockRestore();
    pause.mockRestore();
    vi.mocked(PlayerTransport).mockReset();
    vi.mocked(useGaplessAudio).mockReset();
    vi.mocked(fetchMedia).mockResolvedValue(null);
  });

  it("starts a server run explicitly from ordinary audio playback without serializing titles", async () => {
    renderQueue(b.id, c.id, "?t=0");
    await waitFor(() => expect(playingID()).toBe(b.id));
    expect(readQueue).not.toHaveBeenCalled();
    act(() => controls()?.onPlayMusicQueue?.());
    await waitFor(() => expect(playingID()).toBe(a.id));
    expect(location.search).toBe("?playQueue=profile-a");
    expect(location.state).toEqual({ selectPartyTitle: true });
    expect(vi.mocked(usePlayer).mock.lastCall?.[3]).toBe(b.id);
  });

  it("Play now on the Playing next card advances at once, on the same stage, with the next art and artist", async () => {
    // Once the card is up, queue reads hang: Play now must not wait on one.
    let queueHangs = false;
    graphql.mockImplementation(async (query, variables) => {
      if (!query.startsWith("query MusicQueueMedia")) {
        return queueHangs ? new Promise<never>(() => {}) : readQueue();
      }
      const id = (variables as { id: string }).id;
      return {
        media: {
          id,
          title: id === c.id ? "C" : "B",
          favorited: false,
          artworkSlots: { poster: `/art/${id}.jpg` },
          credits: [
            {
              entityID: `artist-${id}`,
              title: id === c.id ? "Cee" : "Bee",
              kind: "artist",
              archetype: "person",
              relation: "by",
            },
          ],
        },
        currentSession: serverSession,
      };
    });
    renderQueue();
    await screen.findByRole("heading", { name: "B" });
    const stage = document.querySelector(".bf-audio-stage");
    const video = document.querySelector("video");
    expect(stage).not.toBeNull();
    expect(video).not.toBeNull();
    if (!video) return;
    // The last seconds of B bring up the card.
    Object.defineProperty(video, "duration", { configurable: true, value: 200 });
    video.currentTime = 195;
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });
    const card = await screen.findByRole("region", { name: "Playing next: C by Cee" });
    expect(card.querySelector(".bf-playing-next-art")).toHaveAttribute("src", `/art/${c.id}.jpg`);
    expect(within(card).getByText("Cee")).toBeInTheDocument();

    queueHangs = true;
    vi.mocked(skipJoin).mockClear();
    fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
    expect(screen.queryByRole("region", { name: /Playing next/ })).toBeNull();
    // A gapless join already scheduled for C's start would play B out first
    // (CORE-3352): the skip retires it and takes the sound back to the element.
    expect(skipJoin).toHaveBeenCalledWith(video, b.id);
    await waitFor(() => expect(playingID()).toBe(c.id));
    await screen.findByRole("heading", { name: "C" });
    // The stage, and the visuals on it, stay mounted across the advance.
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
  });

  it("does not announce the queue's next title under repeat one (CORE-3240)", async () => {
    const { DEFAULT_PLAY_MODES, writePlayModes } = await import("../player/nowPlaying");
    writePlayModes({ ...DEFAULT_PLAY_MODES, repeat: "one" });
    try {
      renderQueue();
      await waitFor(() => expect(playingID()).toBe(b.id));
      const video = stageVideo();
      expect(controls()?.repeat?.mode).toBe("one");
      playAudibly(video);
      expect(screen.queryByRole("region", { name: /Playing next/ })).toBeNull();

      // The same position must show the card once repeat-one is switched off.
      act(() => controls()?.repeat?.onCycle());
      expect(controls()?.repeat?.mode).toBe("off");
      expect(await screen.findByRole("region", { name: /Playing next/ })).toBeInTheDocument();
    } finally {
      writePlayModes(DEFAULT_PLAY_MODES);
    }
  });

  it("drops a Play now still fading out when the identity relocks under it", async () => {
    graphql.mockImplementation(async (query, variables) => {
      if (!query.startsWith("query MusicQueueMedia")) return readQueue();
      const id = (variables as { id: string }).id;
      return {
        media: { id, title: id === c.id ? "C" : "B", favorited: false, credits: [] },
        currentSession: serverSession,
      };
    });
    const epoch = new AbortController();
    setIdentityEpochSignal(epoch.signal);
    try {
      renderQueue();
      await screen.findByRole("heading", { name: "B" });
      const video = stageVideo();
      playAudibly(video);
      const card = await screen.findByRole("region", { name: /Playing next: C/ });
      controlFadeFrames();
      fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
      expect(volumeHeld(video)).toBe(true);
      // The relock lands mid-fade, before anything renders again.
      epoch.abort();
      await finishFadeFrames();
      expect(playingID()).toBe(b.id);
      expect(vi.mocked(usePlayer).mock.calls.map(([id]) => id)).not.toContain(c.id);
    } finally {
      setIdentityEpochSignal();
    }
  });

  async function playNowThenLoseC(): Promise<HTMLVideoElement> {
    graphql.mockImplementation(async (query, variables) => {
      if (!query.startsWith("query MusicQueueMedia")) return readQueue();
      const id = (variables as { id: string }).id;
      return {
        media: { id, title: id === c.id ? "C" : "B", favorited: false, credits: [] },
        currentSession: serverSession,
      };
    });
    renderQueue();
    await screen.findByRole("heading", { name: "B" });
    const video = stageVideo();
    playAudibly(video);
    const card = await screen.findByRole("region", { name: /Playing next: C/ });
    fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
    vi.mocked(rejoinSkip).mockClear();
    return video;
  }

  it("declines a Play now whose item a queue read mid-fade locks: the track fades back in (CORE-3361)", async () => {
    const video = await playNowThenLoseC();
    // Another device locks C mid-fade, and a read lands before the skip does.
    rows = [a, b, { ...locked, id: c.id, title: c.title }];
    act(() => controls()?.onMusicQueueOpenChange?.(true));
    await waitFor(() => expect(controls()?.onNextInQueue).toBeUndefined());
    // The fade reaches its skip, which declines: B may join its next one again (CORE-3360).
    await waitFor(() => expect(rejoinSkip).toHaveBeenCalledWith(video, b.id));
    // B plays on, faded back to the listener's level.
    await waitFor(() => expect(video.volume).toBeCloseTo(0.8));
    expect(playingID()).toBe(b.id);
    expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === c.id)).toBe(false);
  });

  it("leaves the track's end to act as usual when Play now's item is gone (CORE-3361)", async () => {
    const d = { id: "track-d", title: "D", mediaClass: "audio" };
    const video = await playNowThenLoseC();
    rows = [a, b, d];
    act(() => controls()?.onMusicQueueOpenChange?.(true));
    await waitFor(() => expect(controls()?.onNextInQueue).toBeTypeOf("function"));
    // B ends under the fade: the declined skip does not swallow the end, whose own read picks D.
    video.currentTime = 199;
    fireEvent.ended(video);
    await waitFor(() => expect(playingID()).toBe(d.id));
    expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === c.id)).toBe(false);
  });

  it("reads the card afresh each time it shows, and the held title links to its own track (CORE-3353)", async () => {
    const reads: string[] = [];
    let holdC: Promise<never> | null = null;
    graphql.mockImplementation(async (query, variables) => {
      if (!query.startsWith("query MusicQueueMedia")) return readQueue();
      const id = (variables as { id: string }).id;
      reads.push(id);
      if (id === c.id && holdC) return holdC;
      return {
        media: {
          id,
          title: id === c.id ? "C" : "B",
          favorited: false,
          artworkSlots: { poster: `/art/${id}.jpg` },
          credits: [],
        },
        currentSession: serverSession,
      };
    });
    renderQueue();
    await screen.findByRole("heading", { name: "B" });
    const video = document.querySelector("video");
    if (!video) throw new Error("no media element");
    const art = () => document.querySelector(".bf-playing-next-art");
    Object.defineProperty(video, "duration", { configurable: true, value: 200 });
    const seek = (to: number) =>
      act(() => {
        video.currentTime = to;
        video.dispatchEvent(new Event("timeupdate"));
      });
    seek(195);
    await screen.findByRole("region", { name: /Playing next: C/ });
    await waitFor(() => expect(art()).toHaveAttribute("src", `/art/${c.id}.jpg`));
    seek(100);
    await waitFor(() => expect(screen.queryByRole("region", { name: /Playing next/ })).toBeNull());
    // The card comes back with its read still out: it shows no earlier read's picture.
    holdC = new Promise<never>(() => {});
    seek(195);
    await screen.findByRole("region", { name: /Playing next: C/ });
    await waitFor(() => expect(reads.filter((id) => id === c.id)).toHaveLength(2));
    expect(art()).toBeNull();

    // C's own read never returns: the stage keeps B, and B's title still leads to B.
    fireEvent.click(
      within(screen.getByRole("region", { name: /Playing next: C/ })).getByRole("button", {
        name: "Play now",
      }),
    );
    await waitFor(() => expect(playingID()).toBe(c.id));
    const title = document.querySelector(".bf-audio-title a");
    expect(title).toHaveAccessibleName("B");
    expect(title).toHaveAttribute("href", mediaPath("media", b.id));
  });

  it("waits for scoped metadata when starting a queue on the currently playing track", async () => {
    const catalogInfo = { id: a.id, title: "Catalog track title", favorited: false, credits: [] };
    vi.mocked(fetchMedia).mockResolvedValueOnce(catalogInfo);
    const readMedia = deferred<{ media: GenericMediaInfo; currentSession: typeof serverSession }>();
    graphql.mockImplementation(async (query) =>
      query.startsWith("query MusicQueueMedia") ? readMedia.promise : readQueue(),
    );
    renderQueue(a.id, b.id, "?t=0");
    await screen.findByRole("heading", { name: catalogInfo.title, level: 1 });
    act(() => controls()?.onPlayMusicQueue?.());
    await waitFor(() => expect(location.search).toBe("?playQueue=profile-a"));
    // The scoped read starts only after the queue read returns, which can land
    // after the route change (CORE-2890).
    await waitFor(() =>
      expect(graphql.mock.calls.some(([query]) => /^query MusicQueueMedia\b/.test(query))).toBe(
        true,
      ),
    );
    await screen.findByRole("heading", { name: STRINGS.en.brand, level: 1 });
    expect(screen.queryByRole("heading", { name: catalogInfo.title })).toBeNull();
    await act(async () =>
      readMedia.resolve({
        media: { ...catalogInfo, title: "Scoped title" },
        currentSession: serverSession,
      }),
    );
    await screen.findByRole("heading", { name: "Scoped title", level: 1 });
  });

  it("waits for a successful queue read before starting the requested route", async () => {
    readQueue.mockRejectedValueOnce(new Error("network"));
    renderQueue();
    expect(await screen.findByRole("alert")).toHaveTextContent(STRINGS.en.musicQueueReadFailed);
    expect(playingID()).toBe("");
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.tryAgain }));
    await waitFor(() => expect(playingID()).toBe(b.id));
  });

  it("shows the initial queue read failure and retry while docked (CORE-2852)", async () => {
    readQueue.mockRejectedValueOnce(new Error("network"));
    renderQueue(b.id, c.id, "?playQueue=profile-a", true);
    expect(await screen.findByRole("alert")).toHaveTextContent(STRINGS.en.musicQueueReadFailed);
    await act(async () => go("/search"));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(STRINGS.en.musicQueueReadFailed);
    fireEvent.click(within(alert).getByRole("button", { name: STRINGS.en.tryAgain }));
    await waitFor(() => expect(playingID()).toBe(b.id));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("reloads at B using only the route and moves Next to C", async () => {
    renderQueue();
    await waitFor(() => expect(controls()?.onNextInQueue).toBeTypeOf("function"));
    expect(fetchPrePlayQueue).not.toHaveBeenCalled();
    expect(vi.mocked(usePlayer).mock.lastCall?.[3]).toBe(c.id);
    expect(
      vi
        .mocked(usePlayer)
        .mock.calls.filter(([mediaID]) => mediaID === b.id)
        .every(([, , , nextID]) => nextID === c.id),
    ).toBe(true);
    act(() => controls()?.onNextInQueue?.());
    await waitFor(() => expect(playingID()).toBe(c.id));
    expect(location.search).toBe("?playQueue=profile-a");
    expect(location.state).toEqual({ selectPartyTitle: true });
  });

  it("goes Previous from B to A, skipping a locked row", async () => {
    renderQueue();
    await waitFor(() => expect(controls()?.onPreviousInQueue).toBeTypeOf("function"));
    act(() => controls()?.onPreviousInQueue?.());
    await waitFor(() => expect(playingID()).toBe(a.id));
  });

  it("uses the current row as the cursor even if it becomes locked while playing", async () => {
    renderQueue();
    await waitFor(() => expect(playingID()).toBe(b.id));
    rows = [a, { ...b, locked: true }, locked, c];
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(playingID()).toBe(c.id));
  });

  it("advances to C when a row is removed before the page boundary at B", async () => {
    const prefix = Array.from({ length: 199 }, (_, i) => ({ ...a, id: `prior-${i}` }));
    rows = [...prefix, b, c, { ...c, id: "track-d" }];
    let removeBeforeSecondPage = false;
    const offsets: number[] = [];
    graphql.mockImplementation(async (query, vars) => {
      if (query.startsWith("query MusicQueueMedia")) {
        return { media: null, currentSession: serverSession };
      }
      const { offset, limit } = vars as { offset: number; limit: number };
      offsets.push(offset);
      if (offset > 0 && removeBeforeSecondPage) {
        rows = rows.slice(1);
        removeBeforeSecondPage = false;
      }
      return { sourceItems: rows.slice(offset, offset + limit), currentSession: serverSession };
    });

    renderQueue();
    await waitFor(() => expect(controls()?.onNextInQueue).toBeTypeOf("function"));
    removeBeforeSecondPage = true;
    offsets.length = 0;
    act(() => controls()?.onNextInQueue?.());
    await waitFor(() => expect(playingID()).toBe(c.id));
    expect(offsets).toEqual([0, 199, 0, 199]);
  });

  it("finishes the current track when another device removes it before ended", async () => {
    renderQueue();
    await waitFor(() => expect(controls()?.onNextInQueue).toBeTypeOf("function"));
    rows = [a, c];
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(controls()?.onNextInQueue).toBeUndefined());
    expect(controls()?.onPreviousInQueue).toBeUndefined();
    expect(playingID()).toBe(b.id);
  });

  it.each([
    ["missing current", [a, c]],
    ["empty queue", []],
    ["end of queue", [a, b]],
  ])("stops automatic advance for %s, even with an issued next", async (_, serverRows) => {
    rows = serverRows;
    renderQueue();
    await waitFor(() => expect(playingID()).toBe(b.id));
    expect(vi.mocked(usePlayer).mock.lastCall?.[3]).toBe("");
    expect(controls()?.onNextInQueue).toBeUndefined();
    expect(gapless()?.enabled).toBe(false);
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(2));
    expect(playingID()).toBe(b.id);
  });

  it("keeps the server Play Queue's successor for a plays-alone track (CORE-3147)", async () => {
    queueMedia = {
      id: b.id,
      title: "Current track B",
      favorited: false,
      credits: [],
      playsAlone: true,
    };
    renderQueue();
    await screen.findByRole("heading", { name: "Current track B" });
    expect(gapless()?.next?.mediaID).toBe(c.id);
    expect(gapless()?.advanceID).toBe(c.id);
  });

  it("disarms the native gapless successor once a source queue owns playback", async () => {
    const next = vi.fn();
    const run = vi.spyOn(sourceQueues, "useLocalRun").mockReturnValue({
      adopted: true,
      native: {},
      start: vi.fn(),
      clear: vi.fn(),
      insert: vi.fn(),
      onNext: next,
      nextTitle: "Linked",
    });
    try {
      queueMedia = { id: b.id, title: "Current track B", favorited: false, credits: [] };
      renderQueue();
      await screen.findByRole("heading", { name: "Current track B" });
      expect(gapless()?.enabled).toBe(false);
      expect(gapless()?.next).toBeUndefined();
      expect(gapless()?.advanceID).toBeUndefined();
      fireEvent.ended(stageVideo());
      await waitFor(() => expect(next).toHaveBeenCalledTimes(1));
    } finally {
      run.mockRestore();
    }
  });

  it("withholds a stale gapless candidate and advances to the new server successor", async () => {
    const d = { id: "track-d", title: "D", mediaClass: "audio" };
    queueMedia = { id: b.id, title: "Current track B", favorited: false, credits: [] };
    renderQueue();
    await screen.findByRole("heading", { name: "Current track B" });
    expect(vi.mocked(usePlayer).mock.lastCall?.[3]).toBe(c.id);
    expect(gapless()?.advanceID).toBe(c.id);
    rows = [a, b, d, c];
    expect(gapless()?.waitForAdvance).toBe(true);
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(playingID()).toBe(d.id));
    expect(readQueue).toHaveBeenCalledTimes(2);
  });

  it.each([false, true])(
    "waits past C’s scheduled start for the final server decision (B remains: %s)",
    async (keepCurrent) => {
      const start = vi.fn();
      const decodeAudioData = vi.fn(async () => ({ duration: 2 }));
      const clock = { currentTime: 5 };
      vi.stubGlobal(
        "AudioContext",
        class {
          state = "running";
          get currentTime() {
            return clock.currentTime;
          }
          createGain = () => ({ gain: { value: 1 }, connect: vi.fn() });
          createConstantSource = () => ({ offset: { value: 0 }, connect: vi.fn(), start: vi.fn() });
          createBufferSource = () => ({
            connect: vi.fn(),
            disconnect: vi.fn(),
            start,
            stop: vi.fn(),
          });
          close = async () => {};
          decodeAudioData = decodeAudioData;
        },
      );
      vi.stubGlobal(
        "fetch",
        vi.fn(async () => new Response(new ArrayBuffer(8))),
      );
      const createElement = document.createElement.bind(document);
      const probe = vi.spyOn(document, "createElement").mockImplementation(((tag: string) => {
        const element = createElement(tag);
        if (element instanceof HTMLAudioElement) {
          element.load = vi.fn();
          Object.defineProperty(element, "duration", { value: 2 });
          Object.defineProperty(element, "src", {
            set: () => queueMicrotask(() => element.dispatchEvent(new Event("loadedmetadata"))),
          });
        }
        return element;
      }) as typeof document.createElement);
      try {
        renderQueue();
        const video = stageVideo();
        Object.defineProperties(video, {
          paused: { value: false },
          duration: { value: 10 },
          ended: { get: () => video.currentTime === 10 },
        });
        video.currentTime = 9.2;
        await waitFor(() => expect(decodeAudioData).toHaveBeenCalledOnce());
        expect(gapless()?.advanceID).toBe(c.id);
        const finalRead = deferred<{
          sourceItems: typeof rows;
          currentSession: typeof serverSession;
        }>();
        readQueue.mockReturnValueOnce(finalRead.promise);
        video.currentTime = 10;
        fireEvent.ended(video);
        await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(2));
        // The catalog bridge would already have started C at 5.8.
        clock.currentTime = 6;
        expect(start).not.toHaveBeenCalled();
        expect(location.pathname).toBe(`/watch/${b.id}`);

        await act(async () =>
          finalRead.resolve({
            sourceItems: keepCurrent ? [a, b, c] : [a, c],
            currentSession: serverSession,
          }),
        );
        if (keepCurrent) {
          expect(start).toHaveBeenCalledExactlyOnceWith(6 + START_LOOKAHEAD_SECONDS, 0, 2);
          expect(location.pathname).toBe(`/watch/${c.id}`);
        } else {
          expect(start).not.toHaveBeenCalled();
          expect(location.pathname).toBe(`/watch/${b.id}`);
          expect(controls()?.onNextInQueue).toBeUndefined();
        }
        expect(readQueue).toHaveBeenCalledTimes(2);
      } finally {
        probe.mockRestore();
        vi.unstubAllGlobals();
      }
    },
  );

  it.each(["Next", "ended"])("retries the failed %s without unloading B", async (trigger) => {
    renderQueue();
    await waitFor(() => expect(controls()?.onNextInQueue).toBeTypeOf("function"));
    const originalVideo = stageVideo();
    readQueue.mockRejectedValueOnce(new Error("network"));
    if (trigger === "Next") act(() => controls()?.onNextInQueue?.());
    else fireEvent.ended(originalVideo);
    expect(await screen.findByRole("alert")).toHaveTextContent(STRINGS.en.musicQueueReadFailed);
    expect(stageVideo()).toBe(originalVideo);
    expect(playingID()).toBe(b.id);
    expect(controls()?.onNextInQueue).toBeTypeOf("function");
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.tryAgain }));
    await waitFor(() => expect(playingID()).toBe(c.id));
    expect(screen.queryByText(STRINGS.en.musicQueueReadFailed)).not.toBeInTheDocument();
    expect(readQueue).toHaveBeenCalledTimes(3);
  });

  it("updates transport navigation when reopening the queue shows a newly appended track", async () => {
    await mockWithRealTransport();
    rows = [a, b];
    renderQueue();
    const queueButton = await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle });
    expect(controls()?.onNextInQueue).toBeUndefined();
    fireEvent.click(queueButton);
    const panel = await screen.findByRole("dialog", { name: STRINGS.en.musicQueueTitle });
    expect(await within(panel).findByText("B")).toHaveAttribute("aria-current", "true");
    fireEvent.click(within(panel).getByRole("button", { name: STRINGS.en.dialogClose }));

    rows = [b, c];
    fireEvent.click(queueButton);
    expect(await within(screen.getByRole("dialog")).findByText("C")).toBeInTheDocument();
    expect(controls()?.onPreviousInQueue).toBeUndefined();
    expect(controls()?.onNextInQueue).toBeTypeOf("function");
    act(() => controls()?.onNextInQueue?.());
    await waitFor(() => expect(playingID()).toBe(c.id));
  });

  it("retires a pending ended read when Play queue supersedes it on the same track", async () => {
    await mockWithRealTransport();
    rows = [b, c];
    renderQueue();
    fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
    const playQueue = await screen.findByRole("button", { name: STRINGS.en.musicQueuePlay });
    await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(2));
    const pending = deferred<{ sourceItems: typeof rows; currentSession: typeof serverSession }>();
    readQueue.mockReturnValueOnce(pending.promise);
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(3));
    fireEvent.click(playQueue);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await act(async () => pending.resolve({ sourceItems: rows, currentSession: serverSession }));
    expect(playingID()).toBe(b.id);
    expect(restart).toHaveBeenCalledExactlyOnceWith(0);
    expect(screen.queryByText(STRINGS.en.musicQueueReadFailed)).not.toBeInTheDocument();
  });

  it("starts the first queue row after docking while Play queue is pending", async () => {
    await mockWithRealTransport();
    renderQueue(b.id, c.id, "?t=0", true);
    fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
    const playQueue = await screen.findByRole("button", { name: STRINGS.en.musicQueuePlay });
    const pending = deferred<Awaited<ReturnType<typeof readQueue>>>();
    readQueue.mockReturnValueOnce(pending.promise);
    fireEvent.click(playQueue);
    expect(readQueue).toHaveBeenCalledTimes(2);

    await act(async () => go("/search"));
    await screen.findByRole("region", { name: "Now playing" });
    await act(async () =>
      pending.resolve({ sourceItems: [locked, videoRow, c, a], currentSession: serverSession }),
    );

    expect(playingID()).toBe(c.id);
    expect(location.pathname).toBe("/search");
    expect(screen.getByText("Search results")).toBeInTheDocument();
  });

  it.each([
    { playback: "server queue", search: "?playQueue=profile-a", initialReads: 2 },
    { playback: "catalog", search: "?t=0", initialReads: 1 },
  ])(
    "starts the queue on the browse route when docked $playback playback ends during Play queue",
    async ({ search, initialReads }) => {
      await mockWithRealTransport();
      rows = [a, b, c];
      renderQueue(b.id, c.id, search, true);
      fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
      const playQueue = await screen.findByRole("button", { name: STRINGS.en.musicQueuePlay });
      await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(initialReads));
      const pending = deferred<Awaited<ReturnType<typeof readQueue>>>();
      readQueue.mockReturnValueOnce(pending.promise);
      fireEvent.click(playQueue);
      expect(readQueue).toHaveBeenCalledTimes(initialReads + 1);

      await act(async () => go("/search"));
      await screen.findByRole("region", { name: "Now playing" });
      expect(playingID()).toBe(b.id);
      fireEvent.ended(stageVideo());
      await act(async () => pending.resolve({ sourceItems: rows, currentSession: serverSession }));

      expect(playingID()).toBe(a.id);
      expect(location.pathname).toBe("/search");
      expect(screen.getByText("Search results")).toBeInTheDocument();
      expect(readQueue).toHaveBeenCalledTimes(initialReads + 1);
    },
  );

  it("starts the queue after its panel closes while the read is pending", async () => {
    await mockWithRealTransport();
    renderQueue(b.id, c.id, "?t=0");
    fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
    const playQueue = await screen.findByRole("button", { name: STRINGS.en.musicQueuePlay });
    const pending = deferred<Awaited<ReturnType<typeof readQueue>>>();
    readQueue.mockReturnValueOnce(pending.promise);
    fireEvent.click(playQueue);
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.dialogClose }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await act(async () => pending.resolve({ sourceItems: rows, currentSession: serverSession }));
    expect(location.pathname).toBe(`/watch/${a.id}`);
  });

  it("aborts a queued start when the identity relocks", async () => {
    await mockWithRealTransport();
    const epoch = new AbortController();
    setIdentityEpochSignal(epoch.signal);
    const view = renderQueue(b.id, c.id, "?t=0");
    fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
    const playQueue = await screen.findByRole("button", { name: STRINGS.en.musicQueuePlay });
    const pending = deferred<Awaited<ReturnType<typeof readQueue>>>();
    readQueue.mockReturnValueOnce(pending.promise);
    fireEvent.click(playQueue);
    const signal = graphql.mock.lastCall?.[2];
    expect(signal?.aborted).toBe(false);

    epoch.abort();
    expect(signal?.aborted).toBe(true);
    setIdentityEpochSignal(new AbortController().signal);
    viewer.identity = "viewer-locked";
    viewer.revealed = false;
    const oldSession = serverSession;
    serverSession = { profileID: "profile-a", revealed: false };
    rows = [];
    view.rerender();
    await act(async () => pending.resolve({ sourceItems: [a, b], currentSession: oldSession }));

    expect(location.pathname).toBe(`/watch/${b.id}`);
    expect(location.search).toBe("?t=0");
    expect(await screen.findByText(STRINGS.en.musicQueueEmpty)).toBeInTheDocument();
  });

  it("falls back to the live album tracks in the Play Queue panel when the server queue is empty (CORE-3601)", async () => {
    await mockWithRealTransport();
    rows = [];
    const albumTracks = [
      { id: a.id, title: "Album Track 1", mediaClass: "audio" },
      { id: b.id, title: "Album Track 2", mediaClass: "audio" },
      { id: c.id, title: "Album Track 3", mediaClass: "audio" },
    ];
    renderQueue(a.id, b.id, "", false, {
      title: "Album Track 1",
      queue: albumTracks,
      queueIdentity: viewer.identity,
    });
    expect(readQueue).not.toHaveBeenCalled();

    fireEvent.click(await screen.findByRole("button", { name: STRINGS.en.musicQueueTitle }));
    const panel = await screen.findByRole("dialog", { name: STRINGS.en.musicQueueTitle });
    expect(await within(panel).findByText("Album Track 1")).toHaveAttribute("aria-current", "true");
    expect(within(panel).getByText("Album Track 1").closest("li")).toHaveAttribute(
      "data-current",
      "true",
    );
    expect(
      within(panel)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual(["Album Track 1", "Album Track 2", "Album Track 3"]);
    expect(within(panel).queryByText(STRINGS.en.musicQueueEmpty)).toBeNull();
    expect(within(panel).queryByRole("button", { name: STRINGS.en.musicQueuePlay })).toBeNull();
    expect(
      within(panel).queryByRole("button", { name: STRINGS.en.musicQueueClearUpcoming }),
    ).toBeNull();

    // Auto-advancing to track 2 keeps all three album tracks listed and moves the current highlight.
    fireEvent.ended(stageVideo());
    await waitFor(() => expect(playingID()).toBe(b.id));
    expect(within(panel).getByText("Album Track 2")).toHaveAttribute("aria-current", "true");
    expect(within(panel).getByText("Album Track 2").closest("li")).toHaveAttribute(
      "data-current",
      "true",
    );
    expect(within(panel).getByText("Album Track 1")).not.toHaveAttribute("aria-current");
    expect(within(panel).queryByText(STRINGS.en.musicQueueEmpty)).toBeNull();
  });

  it("keeps the docked track and retries when the ended read fails", async () => {
    renderQueue(b.id, c.id, "?playQueue=profile-a", true);
    await waitFor(() => expect(playingID()).toBe(b.id));
    const video = stageVideo();
    await act(async () => go("/search"));
    await screen.findByRole("region", { name: "Now playing" });
    readQueue.mockRejectedValueOnce(new Error("network"));
    fireEvent.ended(video);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(STRINGS.en.musicQueueReadFailed);
    expect(stageVideo()).toBe(video);
    expect(playingID()).toBe(b.id);
    fireEvent.click(within(alert).getByRole("button", { name: STRINGS.en.tryAgain }));
    await waitFor(() => expect(playingID()).toBe(c.id));
    expect(location.pathname).toBe("/search");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows the scoped metadata credit in playback details", async () => {
    await mockWithRealTransport();
    const metadataAttribution = {
      providerName: { en: "Fixture source" },
      text: { en: "Metadata provided by Fixture" },
      url: "https://fixture.example.test/",
    };
    graphql.mockImplementation(async (query) => {
      if (query.startsWith("query MusicQueueMedia")) {
        return {
          media: {
            id: b.id,
            title: "Track B",
            credits: [],
            metadataAttribution: query.includes("metadataAttribution { providerName text url }")
              ? metadataAttribution
              : undefined,
          },
          currentSession: serverSession,
        };
      }
      return readQueue();
    });
    renderQueue();
    await screen.findByRole("heading", { name: "Track B", level: 1 });
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playbackSettings }));
    fireEvent.click(screen.getByRole("button", { name: STRINGS.en.playbackDetails }));
    expect(await screen.findByRole("link", { name: metadataAttribution.text.en })).toHaveAttribute(
      "href",
      metadataAttribution.url,
    );
  });

  it("rejects now-playing metadata read under a different live profile", async () => {
    queueMedia = { id: b.id, title: "Other profile title", favorited: false, credits: [] };
    mediaSession = { profileID: "profile-b", revealed: true };
    renderQueue();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      STRINGS.en.playerTerminalUnavailable,
    );
    expect(document.body).not.toHaveTextContent("Other profile title");
    expect(playingID()).toBe("");
    expect(document.querySelector("video")).toBeNull();
  });

  it.each(["relock", "profile switch"])(
    "aborts the ended advance and drops live titles on %s",
    async (change) => {
      const confirm = vi.fn();
      vi.mocked(useGaplessAudio).mockReturnValue(confirm);
      const oldEpoch = new AbortController();
      setIdentityEpochSignal(oldEpoch.signal);
      queueMedia = {
        id: b.id,
        title: "Restricted track",
        favorited: false,
        credits: [],
      };
      const view = renderQueue();
      await waitFor(() => expect(controls()?.mediaTitle).toBe("Restricted track"));
      expect(screen.getByRole("heading", { name: "Restricted track" })).toBeInTheDocument();

      const finishing = deferred<{
        sourceItems: typeof rows;
        currentSession: typeof serverSession;
      }>();
      readQueue.mockReturnValueOnce(finishing.promise);
      fireEvent.ended(stageVideo());
      await waitFor(() => expect(readQueue).toHaveBeenCalledTimes(2));
      const endedSignal = graphql.mock.lastCall?.[2];
      expect(endedSignal?.aborted).toBe(false);
      const newEpoch = new AbortController();
      oldEpoch.abort();
      expect(endedSignal?.aborted).toBe(true);
      setIdentityEpochSignal(newEpoch.signal);
      const relocking = change === "relock";
      viewer.revealed = false;
      viewer.profileID = relocking ? "profile-a" : "profile-b";
      viewer.identity = relocking ? "viewer-locked" : "viewer-other";
      const oldSession = serverSession;
      serverSession = { profileID: viewer.profileID, revealed: false };
      queueMedia = null;
      rows = [];
      view.rerender();
      await act(async () =>
        finishing.resolve({ sourceItems: [a, b, c], currentSession: oldSession }),
      );

      expect(document.body).not.toHaveTextContent("Restricted track");
      expect(confirm).not.toHaveBeenCalled();
      expect(location.pathname).toBe(`/watch/${b.id}`);
      if (relocking) {
        await waitFor(() => expect(playingID()).toBe(b.id));
        expect(controls()?.mediaTitle).toBe("");
        expect(controls()?.onNextInQueue).toBeUndefined();
      } else {
        expect(playingID()).toBe("");
        expect(readQueue).toHaveBeenCalledTimes(2);
      }
    },
  );
});

describe("PlayerPage multipart audio (CORE-3011)", () => {
  const catalogMedia = {
    id: "media-alpha",
    title: "Recording",
    durationSeconds: 181,
    favorited: false,
    credits: [],
  };
  const info: PlaybackInfo = {
    mediaClass: "audio",
    decision: "direct-play",
    streams: [{ kind: "direct-play", url: "/api/media/direct/book-grant" }],
    timeline: { durationSeconds: 181 },
    parts: [
      { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: 60.25 },
      { ordinal: 1, selector: "two", startSeconds: 60.25, durationSeconds: 59.5 },
      { ordinal: 2, selector: "three", startSeconds: 119.75, durationSeconds: 60.5 },
    ],
  };
  let paused: WeakSet<HTMLMediaElement>;
  let ready: WeakSet<HTMLMediaElement>;
  let played: WeakMap<HTMLMediaElement, { start: number; end: number }>;
  let created: HTMLVideoElement[];
  let graphql: MockInstance<typeof api.graphql>;

  beforeEach(async () => {
    const actual =
      await vi.importActual<typeof import("../player/usePlayer")>("../player/usePlayer");
    const transport = await vi.importActual<typeof import("../player/PlayerTransport")>(
      "../player/PlayerTransport",
    );
    vi.mocked(usePlayer).mockImplementation(actual.usePlayer);
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(PlayerTransport).mockImplementation((props) => (
      <transport.PlayerTransport {...props} />
    ));
    vi.mocked(fetchPlaybackInfo).mockReset().mockResolvedValue(info);
    vi.mocked(fetchAddressMedia).mockResolvedValue(catalogMedia);
    vi.mocked(fetchPlaybackMarkers).mockResolvedValue([
      { segmentKind: "", title: "The crossing", startSeconds: 0, endSeconds: 75.25 },
      { segmentKind: "", title: "The arrival", startSeconds: 75.25, endSeconds: 180.25 },
    ]);
    graphql = vi
      .spyOn(api, "graphql")
      .mockResolvedValue({ reportPlayback: { mediaID: "media-alpha" } });
    paused = new WeakSet();
    ready = new WeakSet();
    played = new WeakMap();
    created = [];
    const create = document.createElement.bind(document);
    vi.spyOn(document, "createElement").mockImplementation((name, options) => {
      const element = create(name, options);
      if (element instanceof HTMLVideoElement) {
        created.push(element);
        paused.add(element);
      }
      return element;
    });
    vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      ready.delete(this);
      played.delete(this);
      this.currentTime = 0;
    });
    vi.spyOn(HTMLMediaElement.prototype, "readyState", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      return ready.has(this) ? HTMLMediaElement.HAVE_ENOUGH_DATA : HTMLMediaElement.HAVE_NOTHING;
    });
    vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      return (
        info.parts?.find(({ selector }) => this.src.endsWith(`/parts/${selector}`))
          ?.durationSeconds ?? 60
      );
    });
    vi.spyOn(HTMLMediaElement.prototype, "paused", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      return paused.has(this);
    });
    vi.spyOn(HTMLMediaElement.prototype, "played", "get").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      const range = played.get(this);
      return { length: range ? 1 : 0, start: () => range?.start ?? 0, end: () => range?.end ?? 0 };
    });
    vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.delete(this);
      return Promise.resolve();
    });
    vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      paused.add(this);
    });
  });

  afterEach(() => {
    cleanup();
    writeVersionChoice("profile-a", "media-alpha", "");
    vi.restoreAllMocks();
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport)
      .mockReset()
      .mockImplementation(() => null as never);
    vi.mocked(fetchPlaybackMarkers).mockResolvedValue([]);
    vi.mocked(fetchAddressMedia).mockReset();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
  });

  function getPart(selector: string) {
    const video = created.find((element) =>
      element.getAttribute("src")?.endsWith(`/parts/${selector}`),
    );
    if (!video) throw new Error(`Part ${selector} has no stream`);
    return video;
  }

  async function open() {
    render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={[{ pathname: "/watch/media-alpha", state: { skipPrePlay: true } }]}
        >
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
    return screen.findByRole("slider", { name: "Playback position" });
  }

  function loadPart(video: HTMLVideoElement) {
    ready.add(video);
    fireEvent.loadedMetadata(video);
    fireEvent.loadedData(video);
    fireEvent.canPlay(video);
  }

  function endPart(video: HTMLVideoElement) {
    video.currentTime = video.duration;
    paused.add(video);
    fireEvent.ended(video);
  }

  function playPartTo(video: HTMLVideoElement, seconds: number) {
    expect(video.paused).toBe(false);
    played.set(video, { start: video.currentTime, end: seconds });
    video.currentTime = seconds;
    fireEvent.timeUpdate(video);
  }

  function setBookSkips(edge: "first" | "last", seconds = "90") {
    const book: GenericMediaInfo = {
      ...catalogMedia,
      credits: [
        {
          entityID: "book-container",
          title: "Book series",
          kind: "series",
          archetype: "container",
          relation: "part-of",
        },
      ],
    };
    vi.mocked(fetchAddressMedia).mockResolvedValue(book);
    vi.mocked(fetchMedia).mockResolvedValue(book);
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: `playback.skip-${edge}.container.book-container`, value: seconds },
    ]);
  }

  it("skips the container's opening across Parts in the book timeline", async () => {
    setBookSkips("first");
    await open();
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.lastCall?.[0].showSkipIntervalCollection).toBe(
        "Book series",
      ),
    );
    const first = getPart("one");
    const second = getPart("two");
    loadPart(second);
    loadPart(first);
    fireEvent.playing(first);
    expect(second.currentTime).toBe(29.75);
    expect(second.paused).toBe(false);
  });

  it("finishes once and advances when a container outro begins in an earlier Part", async () => {
    setBookSkips("last");
    vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
      ...info,
      timeline: { positionSeconds: 80, durationSeconds: 181 },
      next: {
        mediaID: "media-next",
        mediaClass: "audio",
        title: "Next recording",
        streams: [{ kind: "direct-play", url: "/api/media/direct/next" }],
      },
    });
    await open();
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.lastCall?.[0].showSkipIntervalCollection).toBe(
        "Book series",
      ),
    );
    const second = getPart("two");
    const skipped = getPart("three");
    loadPart(second);
    fireEvent.playing(second);
    playPartTo(second, 30.25);
    await waitFor(() => {
      const finishes = graphql.mock.calls.filter(([, vars]) => vars?.finished);
      expect(finishes.map(([, vars]) => vars)).toEqual([
        expect.objectContaining({ positionSeconds: 180, durationSeconds: 181 }),
      ]);
    });
    await waitFor(() =>
      expect(
        vi.mocked(fetchPlaybackInfo).mock.calls.filter(([id]) => id === "media-next"),
      ).toHaveLength(1),
    );
    expect(vi.mocked(HTMLMediaElement.prototype.play).mock.contexts).not.toContain(skipped);
  });

  it("opens a saved position in Part 3 of the negotiated Version", async () => {
    writeVersionChoice("profile-a", "media-alpha", "alternate-version");
    vi.mocked(fetchPlaybackInfo).mockImplementation(
      async (_mediaID, _next, _adjustment, version) =>
        version === "alternate-version"
          ? { ...info, timeline: { ...info.timeline, positionSeconds: 125 } }
          : { decision: "unavailable" },
    );
    await open();
    const video = getPart("three");
    expect(video).toBe(stageVideo());
    loadPart(video);
    expect(video.currentTime).toBe(5.25);
    expect(document.querySelector("input.bf-scrubber-visual")).toHaveAttribute("max", "180.25");
    expect(document.querySelector("input.bf-scrubber-visual")).toHaveValue("125");
    fireEvent.seeked(video);
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("mutation ReportPlayback"),
        expect.objectContaining({ positionSeconds: 125, durationSeconds: 181, finished: false }),
        expect.any(AbortSignal),
      ),
    );
  });

  it("seeks a chapter tap into Part 2 and keeps the whole-book scrubber", async () => {
    await open();
    loadPart(getPart("one"));
    const second = getPart("two");
    loadPart(second);
    fireEvent.click(await screen.findByRole("button", { name: "Chapters" }));
    const chapter = screen.getByRole("button", { name: /The arrival/ });
    fireEvent.click(chapter);
    expect(second.currentTime).toBe(15);
    fireEvent.timeUpdate(second);
    expect(chapter).toHaveAttribute("aria-current", "true");
    expect(document.querySelector("input.bf-scrubber-visual")).toHaveValue("75.25");
    expect(document.querySelector(".bf-time.is-start")).toHaveTextContent("1:15");
    expect(document.querySelector(".bf-time.is-end")).toHaveTextContent("-1:45");
  });

  it("starts the preloaded Part at 1.5x and emits only a final-Part finish with zero skips", async () => {
    setBookSkips("first", "0");
    await open();
    const first = getPart("one");
    const second = getPart("two");
    expect(second.preload).toBe("auto");
    loadPart(first);
    loadPart(second);
    first.defaultPlaybackRate = 1.5;
    first.playbackRate = 1.5;
    first.preservesPitch = false;
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    const settingsAtPlay: Array<[number, number, boolean]> = [];
    play.mockImplementationOnce(function (this: HTMLMediaElement) {
      settingsAtPlay.push([this.playbackRate, this.defaultPlaybackRate, this.preservesPitch]);
      paused.delete(this);
      return Promise.resolve();
    });
    endPart(first);
    expect(play.mock.contexts.at(-1)).toBe(second);
    expect(settingsAtPlay).toEqual([[1.5, 1.5, false]]);
    expect(second.playbackRate).toBe(1.5);
    expect(second.preservesPitch).toBe(false);
    await waitFor(() =>
      expect(graphql.mock.calls.some(([, vars]) => vars?.positionSeconds === 60)).toBe(true),
    );
    expect(graphql.mock.calls.some(([, vars]) => vars?.finished)).toBe(false);

    const third = getPart("three");
    loadPart(third);
    endPart(second);
    await waitFor(() =>
      expect(graphql.mock.calls.some(([, vars]) => vars?.positionSeconds === 119)).toBe(true),
    );
    expect(graphql.mock.calls.some(([, vars]) => vars?.finished)).toBe(false);
    endPart(third);
    await waitFor(() =>
      expect(
        graphql.mock.calls.filter(([, vars]) => vars?.finished).map(([, vars]) => vars),
      ).toEqual([expect.objectContaining({ positionSeconds: 180, durationSeconds: 181 })]),
    );
  });

  it.each([
    { browserDuration: 990.25, partDuration: 990.25, tail: 10 },
    { browserDuration: 990.4996, partDuration: 990.5, tail: 9.5 },
  ])(
    "keeps a resumable position at the $browserDuration-second handoff",
    async ({ browserDuration, partDuration, tail }) => {
      const timedInfo = {
        ...info,
        parts: [
          { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: partDuration },
          { ordinal: 1, selector: "two", startSeconds: partDuration, durationSeconds: tail },
        ],
        timeline: { positionSeconds: 980, durationSeconds: 1000 },
      };
      vi.mocked(fetchAddressMedia).mockResolvedValue({ ...catalogMedia, durationSeconds: 1000 });
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce(timedInfo);
      vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(browserDuration);
      await open();
      const first = getPart("one");
      loadPart(first);
      // Browsers can emit pause at EOF before ended fires.
      first.currentTime = first.duration;
      paused.add(first);
      fireEvent.pause(first);
      fireEvent.ended(first);
      await waitFor(() => {
        const reports = graphql.mock.calls.filter(([query]) =>
          query.includes("mutation ReportPlayback"),
        );
        expect(reports.map(([, vars]) => vars)).toEqual([
          expect.objectContaining({ positionSeconds: 990, durationSeconds: 1000, finished: false }),
          expect.objectContaining({ positionSeconds: 990, durationSeconds: 1000, finished: false }),
        ]);
      });

      cleanup();
      created.length = 0;
      const saved = graphql.mock.calls.at(-1)?.[1]?.positionSeconds as number;
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
        ...timedInfo,
        timeline: { ...timedInfo.timeline, positionSeconds: saved },
      });
      await open();
      const reopened = getPart("one");
      expect(reopened).toBe(stageVideo());
      loadPart(reopened);
      expect(reopened.currentTime).toBe(990);
    },
  );

  it.each(["stop", "pagehide", "pause after a seek"] as const)(
    "keeps playback resumable on %s when final-Part autoplay is rejected",
    async (edge) => {
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
        ...info,
        parts: [
          { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: 990 },
          { ordinal: 1, selector: "two", startSeconds: 990, durationSeconds: 10 },
        ],
        timeline: { durationSeconds: 1000 },
      });
      vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockImplementation(function (
        this: HTMLMediaElement,
      ) {
        return this.src.endsWith("/parts/one") ? 990 : 10;
      });
      const keepalive = vi.spyOn(api, "postKeepalive").mockImplementation(() => {});
      await open();
      const first = getPart("one");
      const last = getPart("two");
      loadPart(first);
      loadPart(last);
      const play = vi.mocked(HTMLMediaElement.prototype.play);
      play.mockRejectedValueOnce(new DOMException("Autoplay blocked", "NotAllowedError"));
      endPart(first);
      expect(play.mock.contexts.at(-1)).toBe(last);
      expect(last.paused).toBe(true);
      expect(last.currentTime).toBe(0);
      await waitFor(() =>
        expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
          positionSeconds: 990,
          finished: false,
        }),
      );

      await act(async () => {
        if (edge === "stop") cleanup();
        else if (edge === "pagehide") fireEvent(window, new Event("pagehide"));
        else {
          last.currentTime = 5;
          fireEvent.pause(last);
        }
      });
      if (edge === "pause after a seek") {
        expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
          positionSeconds: 995,
          finished: false,
        });
      }
      expect(graphql.mock.calls.some(([, vars]) => vars?.finished)).toBe(false);
      expect(
        keepalive.mock.calls.some(([, body]) => JSON.stringify(body).includes("ReportPlayback")),
      ).toBe(false);
    },
  );

  it.each(["play", "seek", "cross-Part chapter seek and stop", "Version switch"] as const)(
    "reports ordinary progress after a near-end pause followed by %s",
    async (action) => {
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
        ...info,
        timeline: { positionSeconds: 169, durationSeconds: 181 },
      });
      if (action === "cross-Part chapter seek and stop") {
        vi.mocked(fetchPlaybackMarkers).mockResolvedValueOnce([
          { segmentKind: "", title: "The arrival", startSeconds: 60.25, endSeconds: 180.25 },
        ]);
      }
      await open();
      const last = getPart("three");
      loadPart(last);
      playPartTo(last, 170 - 119.75);
      paused.add(last);
      fireEvent.pause(last);
      await waitFor(() =>
        expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
          positionSeconds: 170,
          finished: true,
        }),
      );

      if (action === "play") {
        paused.delete(last);
        fireEvent.play(last);
        await waitFor(() =>
          expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
            positionSeconds: 170,
            paused: false,
            finished: false,
          }),
        );
      } else if (action === "cross-Part chapter seek and stop") {
        fireEvent.click(await screen.findByRole("button", { name: "Chapters" }));
        fireEvent.click(screen.getByRole("button", { name: /The arrival/ }));
        const second = getPart("two");
        expect(second.currentTime).toBe(0);
        expect(second.paused).toBe(true);
        await act(async () => cleanup());
        await waitFor(() =>
          expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
            positionSeconds: 60,
            paused: true,
            finished: false,
          }),
        );
        return;
      } else if (action === "Version switch") {
        vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
          ...info,
          streams: [{ kind: "direct-play", url: "/api/media/direct/alternate-grant" }],
          timeline: { durationSeconds: 220 },
          parts: [
            ...info.parts!.slice(0, 2),
            { ordinal: 2, selector: "three", startSeconds: 119.75, durationSeconds: 100 },
          ],
        });
        vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(100);
        act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSelectVersion?.("v-alt"));
        await waitFor(() =>
          expect(stageVideo()).toHaveAttribute(
            "src",
            "/api/media/direct/alternate-grant/parts/three",
          ),
        );
        const alternate = stageVideo();
        loadPart(alternate);
        paused.add(alternate);
        fireEvent.pause(alternate);
        await waitFor(() =>
          expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
            positionSeconds: 170,
            durationSeconds: 220,
            paused: true,
            finished: false,
          }),
        );
        return;
      }

      last.currentTime = 120 - 119.75;
      fireEvent.seeking(last);
      fireEvent.seeked(last);
      paused.add(last);
      fireEvent.pause(last);
      await waitFor(() =>
        expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
          positionSeconds: 120,
          paused: true,
          finished: false,
        }),
      );
    },
  );

  it.each(["pause", "stop", "pagehide"] as const)(
    "reports completion at 999/1000 during %s in the final Part",
    async (edge) => {
      vi.mocked(fetchAddressMedia).mockResolvedValue({ ...catalogMedia, durationSeconds: 1002 });
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
        ...info,
        parts: [
          { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: 990.25 },
          { ordinal: 1, selector: "two", startSeconds: 990.25, durationSeconds: 10 },
        ],
        timeline: { positionSeconds: 998, durationSeconds: 1000 },
      });
      vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(10);
      const keepalive = vi.spyOn(api, "postKeepalive").mockImplementation(() => {});
      vi.spyOn(api, "getExpectedProfile").mockReturnValue("profile-a");
      await open();
      const last = getPart("two");
      loadPart(last);
      expect(last.currentTime).toBe(7.75);
      playPartTo(last, 8.75);
      const progress = expect.objectContaining({
        positionSeconds: 999,
        durationSeconds: 1000,
        finished: true,
      });
      if (edge === "pagehide") {
        vi.spyOn(Date, "now").mockReturnValue(Date.now());
        fireEvent.seeked(last);
        const earlierEventTime = Number(graphql.mock.calls.at(-1)?.[1]?.eventTimeMS);
        fireEvent(window, new Event("pagehide"));
        expect(keepalive).toHaveBeenCalledWith(
          "/api/graphql",
          {
            query: expect.stringContaining("mutation ReportPlayback"),
            variables: progress,
          },
          "profile-a",
        );
        const body = keepalive.mock.calls.at(-1)?.[1] as { variables: { eventTimeMS: number } };
        expect(body.variables.eventTimeMS).toBeGreaterThan(earlierEventTime);
        return;
      }
      if (edge === "stop") {
        cleanup();
      } else {
        paused.add(last);
        fireEvent.pause(last);
      }
      await waitFor(() =>
        expect(graphql).toHaveBeenCalledWith(
          expect.stringContaining("mutation ReportPlayback"),
          progress,
          expect.any(AbortSignal),
        ),
      );
      if (edge === "pause") {
        paused.delete(last);
        fireEvent.play(last);
        expect(last.currentTime).toBe(8.75);
        expect(fetchPlaybackInfo).toHaveBeenCalledTimes(1);
        endPart(last);
        await waitFor(() =>
          expect(graphql.mock.calls.at(-1)?.[1]).toMatchObject({
            positionSeconds: 1000,
            finished: true,
          }),
        );
      }
    },
  );

  it.each(["timed", "fallback"] as const)(
    "keeps resume after 991.2 seconds through the %s stream",
    async (mode) => {
      const timed = mode === "timed";
      const parts = [
        { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: 330.4 },
        { ordinal: 1, selector: "two", startSeconds: 330.4, durationSeconds: 330.4 },
        { ordinal: 2, selector: "three", startSeconds: 660.8, durationSeconds: 330.4 },
        { ordinal: 3, selector: "four", startSeconds: 991.2, durationSeconds: 10 },
      ];
      vi.mocked(fetchAddressMedia).mockResolvedValue({ ...catalogMedia, durationSeconds: 1000 });
      vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
        ...info,
        parts: timed ? parts : parts.map(({ ordinal, selector }) => ({ ordinal, selector })),
        timeline: { positionSeconds: 980, durationSeconds: timed ? 1001 : 991 },
      });
      vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(
        timed ? 330.4 : 991.2,
      );
      await open();
      const current = timed ? getPart("three") : stageVideo();
      const advance = vi.fn();
      current.addEventListener("ended", advance);
      loadPart(current);
      endPart(current);
      await waitFor(() => {
        const reports = graphql.mock.calls.filter(([query]) =>
          query.includes("mutation ReportPlayback"),
        );
        expect(reports.map(([, vars]) => vars)).toEqual([
          expect.objectContaining({
            positionSeconds: 991,
            durationSeconds: timed ? 1001 : 991,
            finished: false,
          }),
        ]);
      });
      if (timed) expect(getPart("four")).not.toBe(current);
      expect(advance).not.toHaveBeenCalled();
    },
  );

  it("reports 40% and 80% against the selected Version's duration", async () => {
    vi.mocked(fetchAddressMedia).mockResolvedValue({ ...catalogMedia, durationSeconds: 1250 });
    vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
      ...info,
      parts: [
        { ordinal: 0, selector: "one", startSeconds: 0, durationSeconds: 900 },
        { ordinal: 1, selector: "two", startSeconds: 900, durationSeconds: 100 },
      ],
      timeline: { durationSeconds: 1000 },
    });
    vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(900);
    await open();
    const first = getPart("one");
    loadPart(first);
    paused.add(first);
    for (const positionSeconds of [400, 800]) {
      first.currentTime = positionSeconds;
      fireEvent.pause(first);
      await waitFor(() =>
        expect(graphql).toHaveBeenCalledWith(
          expect.stringContaining("mutation ReportPlayback"),
          expect.objectContaining({ positionSeconds, durationSeconds: 1000, finished: false }),
          expect.any(AbortSignal),
        ),
      );
    }
  });

  it("keeps the primary fallback when only one Part of the Version is available", async () => {
    vi.mocked(fetchAddressMedia).mockResolvedValue({ ...catalogMedia, durationSeconds: 1000 });
    vi.mocked(fetchPlaybackInfo).mockResolvedValueOnce({
      ...info,
      parts: [{ ordinal: 0, selector: "one" }],
      timeline: { durationSeconds: 991 },
    });
    vi.spyOn(HTMLMediaElement.prototype, "duration", "get").mockReturnValue(990.25);
    await open();
    const primary = stageVideo();
    expect(primary.getAttribute("src")).toBe("/api/media/direct/book-grant");
    const advance = vi.fn();
    primary.addEventListener("ended", advance);
    loadPart(primary);
    endPart(primary);
    await waitFor(() =>
      expect(graphql).toHaveBeenCalledWith(
        expect.stringContaining("mutation ReportPlayback"),
        expect.objectContaining({ positionSeconds: 990, durationSeconds: 991, finished: false }),
        expect.any(AbortSignal),
      ),
    );
    expect(graphql.mock.calls.some(([, vars]) => vars?.finished)).toBe(false);
    expect(advance).not.toHaveBeenCalled();
  });

  it("stops at a chapter end inside a later Part", async () => {
    await open();
    const first = getPart("one");
    const second = getPart("two");
    loadPart(first);
    loadPart(second);
    fireEvent.click(screen.getByRole("button", { name: "Settings" }));
    fireEvent.click(screen.getByRole("button", { name: "Sleep timer: Off" }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "When this chapter ends" }));
    endPart(first);
    expect(second.paused).toBe(false);
    second.currentTime = 14.9;
    fireEvent.timeUpdate(second);
    expect(second.paused).toBe(false);
    second.currentTime = 15;
    fireEvent.timeUpdate(second);
    expect(second.paused).toBe(true);
    expect(graphql.mock.calls.some(([, vars]) => vars?.finished)).toBe(false);
  });
});

describe("PlayerPage audio advance (CORE-2363)", () => {
  const queue = [
    { id: "media-prev", title: "Before" },
    { id: "media-alpha", title: "Alpha" },
    { id: "media-next", title: "After" },
  ];
  const audio = { mediaClass: "audio" } as PlayerState["info"];
  const videoRef: { current: HTMLVideoElement | null } = { current: null };
  let states: Record<string, PlayerState> = {};
  let releaseNext: (info: never) => void = () => undefined;

  function track(id: string, title: string, artist: string) {
    return {
      id,
      title,
      artworkSlots: { poster: `/art/${id}.jpg` },
      credits: [{ entityID: `p-${id}`, title: artist, kind: "artist", archetype: "person" }],
    } as never;
  }

  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    states = {
      "media-alpha": playerState({ phase: "playing", mediaID: "media-alpha", info: audio }),
    };
    // The engine for an item it has not loaded yet: playback-info in flight.
    vi.mocked(usePlayer).mockImplementation((mediaID) => ({
      videoRef,
      hlsRef: { current: null },
      state: states[mediaID] ?? playerState({ phase: "loading", mediaID: undefined }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    }));
    // The next item's media read waits until the test releases it.
    vi.mocked(fetchMedia).mockImplementation((id) =>
      id === "media-next"
        ? new Promise((resolve) => {
            releaseNext = resolve;
          })
        : Promise.resolve(track("media-alpha", "Alpha", "Ann")),
    );
  });
  afterEach(() => {
    vi.mocked(fetchMedia).mockResolvedValue(null);
    // Shuffle and repeat persist: a test that toggles them must not reorder the next one's queue.
    window.localStorage.clear();
  });

  // The queue reports no classes, so only the playing item's info names it a track.
  function renderAdvance() {
    const tree = () => (
      <I18nProvider>
        <MemoryRouter
          initialEntries={[
            {
              pathname: "/watch/media-alpha",
              state: { skipPrePlay: true, title: "Alpha", queue, queueIdentity: "viewer-1" },
            },
          ]}
        >
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>
    );
    const view = render(tree());
    return () => view.rerender(tree());
  }

  async function advanceFromFirstTrack(): Promise<HTMLElement> {
    const stage = document.querySelector<HTMLElement>(".bf-audio-stage");
    if (!stage) throw new Error("no audio stage");
    expect(await within(stage).findByText("Ann")).toBeInTheDocument();
    presentFirstFrame();
    expect(screen.queryByRole("status")).toBeNull();
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-next"));
    return stage;
  }

  it("keeps the stage and the item on it until the next item's data arrives, then swaps", async () => {
    renderAdvance();
    const stage = await advanceFromFirstTrack();

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Alpha");
    // Loading the next item: the same stage, the previous words and picture,
    // no spinner, and the transport still mounted.
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(within(stage).getByText("Ann")).toBeInTheDocument();
    expect(within(stage).getByText("2 of 3")).toBeInTheDocument();
    expect(stage.querySelector(".bf-audio-artwork img")).toHaveAttribute(
      "src",
      "/art/media-alpha.jpg",
    );
    expect(screen.queryByRole("status")).toBeNull();
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.state.phase).toBe("loading");

    await act(async () => releaseNext(track("media-next", "After", "Bo")));
    expect(await within(stage).findByText("Bo")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("After");
    expect(within(stage).getByText("3 of 3")).toBeInTheDocument();
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("holds the previous quality badge while advancing until the next playback-info settles", async () => {
    const flac16 = {
      codec: "flac",
      bitDepth: 16,
      sampleRate: 44100,
      lossless: true,
      delivery: "direct",
    };
    const mp3 = {
      codec: "mp3",
      sampleRate: 44100,
      lossless: false,
      delivery: "direct",
    };
    const stream = { kind: "direct" as const, url: "/a.flac", mimeType: "audio/flac" };
    states["media-alpha"] = playerState({
      phase: "playing",
      mediaID: "media-alpha",
      stream,
      info: {
        mediaClass: "audio",
        audioQuality: flac16,
        streams: [stream],
      } as PlayerState["info"],
    });
    const rerender = renderAdvance();
    const stage = await advanceFromFirstTrack();

    // While media-next is still loading (advancing = infoPending && audioStageUp),
    // the previous quality badge stays mounted and steady instead of dropping to null.
    const badgeWhileAdvancing = stage.querySelector(".bf-audio-quality");
    expect(badgeWhileAdvancing).not.toBeNull();
    expect(badgeWhileAdvancing).toHaveTextContent("FLAC");

    // Settling on the same format keeps the exact same .bf-audio-quality node.
    states["media-next"] = playerState({
      phase: "playing",
      mediaID: "media-next",
      stream,
      info: {
        mediaClass: "audio",
        audioQuality: { ...flac16 },
        streams: [stream],
      } as PlayerState["info"],
    });
    rerender();
    expect(stage.querySelector(".bf-audio-quality")).toBe(badgeWhileAdvancing);

    // Settling on a different format updates and re-keys the badge.
    states["media-next"] = playerState({
      phase: "playing",
      mediaID: "media-next",
      stream,
      info: {
        mediaClass: "audio",
        audioQuality: mp3,
        streams: [stream],
      } as PlayerState["info"],
    });
    rerender();
    const changedBadge = stage.querySelector(".bf-audio-quality");
    expect(changedBadge).not.toBeNull();
    expect(changedBadge).not.toBe(badgeWhileAdvancing);
    expect(changedBadge).toHaveTextContent("MP3");
  });

  it("swaps when the next item starts playing before its media read answers", async () => {
    const rerender = renderAdvance();
    const stage = await advanceFromFirstTrack();
    expect(within(stage).getByText("Ann")).toBeInTheDocument();

    states["media-next"] = playerState({ phase: "playing", mediaID: "media-next", info: audio });
    rerender();
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(within(stage).getByText("3 of 3")).toBeInTheDocument();
  });

  it("keeps AudioStage mounted and holds its artwork backdrop across manual Playlist picks", async () => {
    window.localStorage.setItem("beamfall.player.playlistPinned", "true");
    const rerender = renderAdvance();
    const stage = document.querySelector<HTMLElement>(".bf-audio-stage");
    if (!stage) throw new Error("no audio stage");
    expect(await within(stage).findByText("Ann")).toBeInTheDocument();
    presentFirstFrame();

    const backdropImg = stage.querySelector<HTMLImageElement>(".bf-audio-backdrop img");
    expect(backdropImg).toHaveAttribute("src", "/art/media-alpha.jpg");
    fireEvent.load(backdropImg!);
    fireEvent.load(stage.querySelector(".bf-audio-artwork img")!);
    await act(async () => new Promise((resolve) => setTimeout(resolve, 40)));

    // Manually pick a track in the pinned Playlist drawer while fetchMedia is still pending.
    fireEvent.click(screen.getByRole("button", { name: "After" }));
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-next"));
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(stage.querySelector(".bf-audio-backdrop img")).toHaveAttribute(
      "src",
      "/art/media-alpha.jpg",
    );

    // Playback-info arrives before fetchMedia: backdrop and artwork hold seamlessly (no black flash).
    states["media-next"] = playerState({ phase: "playing", mediaID: "media-next", info: audio });
    rerender();
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(stage.querySelector(".bf-audio-backdrop img")).toHaveAttribute(
      "src",
      "/art/media-alpha.jpg",
    );
    expect(stage.querySelector(".bf-audio-artwork img")).toHaveAttribute(
      "src",
      "/art/media-alpha.jpg",
    );

    // Media read resolves: previous backdrop stays underneath while the new artwork arrives.
    await act(async () => releaseNext(track("media-next", "After", "Bo")));
    expect(document.querySelector(".bf-audio-stage")).toBe(stage);
    expect(
      [...stage.querySelectorAll<HTMLImageElement>(".bf-audio-backdrop img")].map((img) =>
        img.getAttribute("src"),
      ),
    ).toEqual(["/art/media-alpha.jpg", "/art/media-next.jpg"]);
  });

  it("drops the stage once the next item's playback-info names a video", async () => {
    const rerender = renderAdvance();
    await advanceFromFirstTrack();
    expect(document.querySelector(".bf-audio-stage")).not.toBeNull();

    states["media-next"] = playerState({
      phase: "playing",
      mediaID: "media-next",
      info: { mediaClass: "video" } as PlayerState["info"],
    });
    rerender();
    expect(document.querySelector(".bf-audio-stage")).toBeNull();
  });

  async function playNowAudibly(controlFrames = false): Promise<HTMLVideoElement> {
    renderAdvance();
    const stage = document.querySelector<HTMLElement>(".bf-audio-stage");
    if (!stage) throw new Error("no audio stage");
    expect(await within(stage).findByText("Ann")).toBeInTheDocument();
    const video = presentFirstFrame();
    playAudibly(video);
    const card = await screen.findByRole("region", { name: /Playing next/ });
    if (controlFrames) controlFadeFrames();
    fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
    if (controlFrames) expect(volumeHeld(video)).toBe(true);
    return video;
  }
  const playingNow = () => vi.mocked(usePlayer).mock.calls.at(-1)?.[0];

  it("moves a Play now still fading out on at once, once, when the track ends under it", async () => {
    const video = await playNowAudibly(true);
    video.currentTime = 199;
    act(() => {
      video.dispatchEvent(new Event("ended"));
    });
    // The end moves the listener's skip on, not the queue's own next.
    await waitFor(() => expect(playingNow()).toBe("media-next"));
    await finishFadeFrames();
    const ids = vi.mocked(usePlayer).mock.calls.map(([id]) => id);
    expect(ids.slice(ids.indexOf("media-next"))).not.toContain("media-alpha");
    expect(playingNow()).toBe("media-next");
  });

  it("plays the named item once when the tab hides during a Play now and the track ends (CORE-3356)", async () => {
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(false);
    const random = vi.spyOn(Math, "random").mockReturnValue(0.3);
    try {
      const video = await playNowAudibly(true);
      // Shuffle mid-fade (this seed) would make the outgoing track's end play media-prev.
      act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.shuffle?.onToggle());
      // A hidden tab runs no animation frames: the skip cannot wait for them.
      hidden.mockReturnValue(true);
      video.currentTime = 199;
      act(() => {
        document.dispatchEvent(new Event("visibilitychange"));
        video.dispatchEvent(new Event("ended"));
      });
      await waitFor(() => expect(playingNow()).toBe("media-next"));
      hidden.mockReturnValue(false);
      act(() => {
        document.dispatchEvent(new Event("visibilitychange"));
      });
      await finishFadeFrames();
      const ids = vi.mocked(usePlayer).mock.calls.map(([id]) => id);
      expect(ids.slice(ids.indexOf("media-next"))).not.toContain("media-alpha");
      expect(playingNow()).toBe("media-next");
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === "media-prev")).toBe(false);
    } finally {
      random.mockRestore();
      hidden.mockRestore();
    }
  });

  it("drops a Play now when a Watch Party takes the lead under it (CORE-3352)", async () => {
    const rerender = renderAdvance();
    const stage = document.querySelector<HTMLElement>(".bf-audio-stage");
    if (!stage) throw new Error("no audio stage");
    expect(await within(stage).findByText("Ann")).toBeInTheDocument();
    const video = presentFirstFrame();
    playAudibly(video);
    const card = await screen.findByRole("region", { name: /Playing next/ });
    fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
    await waitFor(() => expect(video.volume).toBeLessThan(0.8));
    // Joining a party mid-fade withdraws the player's own Up next: the item
    // stays, back at the listener's level at once.
    vi.mocked(watchPartyDefersUpNext).mockReturnValue(true);
    vi.mocked(rejoinSkip).mockClear();
    try {
      rerender();
      expect(video.volume).toBe(0.8);
      // The item stays, so it joins its next one again (CORE-3360).
      expect(rejoinSkip).toHaveBeenCalledWith(video, "media-alpha");
      await act(async () => new Promise((resolve) => setTimeout(resolve, 600)));
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === "media-next")).toBe(false);
    } finally {
      vi.mocked(watchPartyDefersUpNext).mockReturnValue(false);
    }
  });

  it("plays the item the card named when the order changes under a Play now (CORE-3352)", async () => {
    const random = vi.spyOn(Math, "random").mockReturnValue(0.3);
    try {
      await playNowAudibly();
      // Shuffle mid-fade (this seed) puts media-prev next; the skip keeps the one named.
      act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.shuffle?.onToggle());
      await waitFor(() => expect(playingNow()).toBe("media-next"));
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === "media-prev")).toBe(false);
    } finally {
      random.mockRestore();
    }
  });

  it("drops a Play now still fading out when the identity relocks under it", async () => {
    const epoch = new AbortController();
    setIdentityEpochSignal(epoch.signal);
    const video = await playNowAudibly();
    epoch.abort();
    // The track ends before the relock renders: its end does not play the old queue's next.
    fireEvent.ended(video);
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 600));
    });
    expect(playingNow()).toBe("media-alpha");
    setIdentityEpochSignal();
  });

  it("shows a small cue, not a cover, while an audio item loads", () => {
    renderPlayer(playerState({ phase: "loading" }), {
      title: "Alpha",
      queue: [{ id: "media-alpha", title: "Alpha", mediaClass: "audio" }],
      queueIdentity: "viewer-1",
    });
    expect(document.querySelector(".bf-audio-stage")).not.toBeNull();
    const cue = screen.getByRole("status");
    expect(cue).toHaveTextContent("Loading…");
    expect(cue).not.toHaveClass("inset-0");
  });
});

describe("PlayerPage Back", () => {
  function renderAt(entries: string[]) {
    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({ phase: "playing" }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={entries.map((pathname) => ({ pathname, state: { skipPrePlay: true } }))}
          initialIndex={entries.length - 1}
        >
          <Routes>
            <Route path="/" element={<p>home route</p>} />
            <Route path="/entity/:entityId" element={<p>entity route</p>} />
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  it("returns to the page the player was opened from", () => {
    renderAt(["/", "/entity/e1", "/watch/media-alpha"]);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByText("entity route")).toBeInTheDocument();
  });

  it("falls back to Browse on a deep link with no in-app history", () => {
    renderAt(["/watch/media-alpha"]);
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByText("home route")).toBeInTheDocument();
  });
});

describe("PlayerPage Version choice (CORE-1676)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    window.localStorage.clear();
  });

  it("asks for the profile's remembered Version, and a new pick is remembered and reloads", async () => {
    writeVersionChoice("profile-a", "media-alpha", "v-remembered");
    const { retry } = renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
    );
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[4]).toBe("v-remembered");

    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    act(() => props?.onSelectVersion?.("v-uhd"));

    expect(readVersionChoice("profile-a", "media-alpha")).toBe("v-uhd");
    expect(retry).toHaveBeenCalledOnce();
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[4]).toBe("v-uhd"));

    // Choosing the Version already playing does nothing.
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSelectVersion?.("v-uhd"));
    expect(retry).toHaveBeenCalledOnce();
  });

  // Review finding P2-3: the detail page's Version rides the nav state with
  // its tracks, ahead of storage, so blocked storage cannot split them.
  it("plays the Version the detail page sent with its tracks, ahead of the remembered one", async () => {
    writeVersionChoice("profile-a", "media-alpha", "v-remembered");
    const { retry } = renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
      { tracks: { mediaID: "media-alpha", versionID: "v-sent", audioIndex: 2 } },
    );
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[4]).toBe("v-sent");
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[5]).toEqual({
      mediaID: "media-alpha",
      versionID: "v-sent",
      audioIndex: 2,
    });

    // A pick in the player still wins for this start.
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSelectVersion?.("v-uhd"));
    expect(retry).toHaveBeenCalledOnce();
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[4]).toBe("v-uhd"));
  });

  it("leaves the Version to the server when the detail page sent Auto", () => {
    writeVersionChoice("profile-a", "media-alpha", "v-remembered");
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
      { tracks: { mediaID: "media-alpha", versionID: "" } },
    );
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[4]).toBe("");
  });
});

// CORE-1701: the pre-play queue plays before the title unless the viewer
// arrived by a timestamped link or an advance.
describe("PlayerPage pre-play", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({ phase: "playing" }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    vi.mocked(fetchPrePlayQueue).mockReset();
  });

  function renderEntry(entry: { pathname: string; search?: string; state?: unknown }) {
    render(
      <I18nProvider>
        <MemoryRouter initialEntries={[entry]}>
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  it("plays the pre-play queue first, then the title on Skip all", async () => {
    vi.mocked(fetchPrePlayQueue).mockResolvedValue([
      { mediaID: "clip-1", title: "Intro clip", durationSeconds: 10, role: "clip", label: "" },
      {
        mediaID: "s-1",
        title: "Suggested one",
        durationSeconds: 90,
        role: "suggested",
        label: "Preview",
      },
    ]);
    renderEntry({ pathname: "/watch/media-alpha" });
    const stage = await screen.findByRole("region", { name: "pre-play stage" });
    expect(stage).toHaveTextContent("Intro clip, Suggested one");
    expect(vi.mocked(fetchPrePlayQueue).mock.calls[0]?.[0]).toBe("media-alpha");
    expect(usePlayer).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Skip all" }));
    expect(screen.queryByRole("region", { name: "pre-play stage" })).not.toBeInTheDocument();
    expect(usePlayer).toHaveBeenCalled();
  });

  it("starts the title when the queue is empty or cannot load", async () => {
    vi.mocked(fetchPrePlayQueue).mockRejectedValue(new Error("offline"));
    renderEntry({ pathname: "/watch/media-alpha" });
    await waitFor(() => expect(usePlayer).toHaveBeenCalled());
    expect(screen.queryByRole("region", { name: "pre-play stage" })).not.toBeInTheDocument();
  });

  it("skips pre-play for a timestamped link and for an advance", () => {
    renderEntry({ pathname: "/watch/media-alpha", search: "?t=42" });
    expect(fetchPrePlayQueue).not.toHaveBeenCalled();
    expect(usePlayer).toHaveBeenCalled();
  });
});

describe("PlayerPage subtitle appearance prefs (CORE-1681)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(setClientPref).mockReset();
  });
  afterEach(() => vi.mocked(fetchClientPrefs).mockResolvedValue([]));

  function transportProps() {
    const props = vi.mocked(PlayerTransport).mock.lastCall?.[0];
    if (!props) throw new Error("PlayerTransport not rendered");
    return props;
  }

  it("keeps a choice made before the Profile read returns", async () => {
    let answer: (prefs: { key: string; value: string }[]) => void = () => {};
    vi.mocked(fetchClientPrefs).mockReturnValue(new Promise((resolve) => (answer = resolve)));
    vi.mocked(setClientPref).mockResolvedValue({ key: "" });
    renderPlayer(playerState({ phase: "playing" }));
    act(() => transportProps().onSubtitleAppearanceChange?.("color", "#ffff00"));
    await act(async () =>
      answer([
        { key: "subtitle.color", value: "#00ff00" },
        { key: "subtitle.font", value: "serif" },
      ]),
    );
    expect(transportProps().subtitleAppearance).toMatchObject({ color: "#ffff00", font: "serif" });
  });

  it("clears every key on Reset, one write at a time", async () => {
    let finishFirst: () => void = () => {};
    vi.mocked(setClientPref)
      .mockReturnValueOnce(new Promise((resolve) => (finishFirst = () => resolve({ key: "" }))))
      .mockResolvedValue({ key: "" });
    renderPlayer(playerState({ phase: "playing" }));
    act(() => transportProps().onSubtitleAppearanceReset?.());
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
    await act(async () => finishFirst());
    await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(7));
    expect(vi.mocked(setClientPref).mock.calls.map(([key, value]) => `${key}=${value}`)).toEqual([
      "subtitle.size=",
      "subtitle.background=",
      "subtitle.font=",
      "subtitle.color=",
      "subtitle.opacity=",
      "subtitle.edge=",
      "subtitle.position=",
    ]);
  });

  it("drops writes still queued when the identity epoch ends", async () => {
    const epoch = new AbortController();
    setIdentityEpochSignal(epoch.signal);
    let finishFirst: () => void = () => {};
    vi.mocked(setClientPref)
      .mockReturnValueOnce(new Promise((resolve) => (finishFirst = () => resolve({ key: "" }))))
      .mockResolvedValue({ key: "" });
    try {
      renderPlayer(playerState({ phase: "playing" }));
      act(() => transportProps().onSubtitleAppearanceReset?.());
      await waitFor(() => expect(setClientPref).toHaveBeenCalledTimes(1));
      epoch.abort();
      await act(async () => finishFirst());
      expect(setClientPref).toHaveBeenCalledTimes(1);
    } finally {
      setIdentityEpochSignal();
    }
  });
});

// CORE-1659: key and tempo controls for a karaoke song.
describe("PlayerPage karaoke key and tempo controls", () => {
  const ranges = {
    pitchShiftSemitonesMin: -6,
    pitchShiftSemitonesMax: 6,
    tempoMin: 0.75,
    tempoMax: 1.25,
  };
  // A synthetic karaoke song: an audio item the server composes a picture for.
  const karaokeInfo = {
    mediaClass: "audio",
    reason: "composed-picture",
    streams: [],
  } as unknown as PlaybackInfo;

  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(fetchPlaybackAdjustmentRanges).mockResolvedValue(ranges);
  });
  afterEach(() => vi.mocked(fetchPlaybackAdjustmentRanges).mockResolvedValue(null));

  it("shows key and tempo controls for a karaoke song when the server advertises them", async () => {
    renderPlayer(playerState({ phase: "playing", info: karaokeInfo }));
    const group = await screen.findByRole("group", { name: "Key and tempo" });
    expect(group).toHaveTextContent("Key 0");
    expect(group).toHaveTextContent("Tempo 100%");
    for (const name of [
      "Lower the key by a semitone",
      "Raise the key by a semitone",
      "Reset the key",
      "Slow down by 5%",
      "Speed up by 5%",
      "Reset the tempo",
    ]) {
      expect(screen.getByRole("button", { name })).toBeInTheDocument();
    }
    expect(within(group).getByRole("status")).toHaveTextContent("Key 0, Tempo 100%");
  });

  it("hides the controls when the server does not advertise the capability", async () => {
    const readRanges = deferred<Awaited<ReturnType<typeof fetchPlaybackAdjustmentRanges>>>();
    vi.mocked(fetchPlaybackAdjustmentRanges).mockClear().mockReturnValue(readRanges.promise);
    renderPlayer(playerState({ phase: "playing", info: karaokeInfo }));
    await waitFor(() => expect(fetchPlaybackAdjustmentRanges).toHaveBeenCalled());
    await act(async () => readRanges.resolve(null));
    expect(screen.queryByRole("group", { name: "Key and tempo" })).not.toBeInTheDocument();
  });

  it("hides the controls for a Media that is not a karaoke song", async () => {
    await act(async () => {
      renderPlayer(
        playerState({
          phase: "playing",
          info: {
            mediaClass: "video",
            reason: "direct-play",
            streams: [],
          } as unknown as PlaybackInfo,
        }),
      );
    });
    expect(screen.queryByRole("group", { name: "Key and tempo" })).not.toBeInTheDocument();
  });

  it("applies a key and a tempo step through the player", async () => {
    const { adjust } = renderPlayer(playerState({ phase: "playing", info: karaokeInfo }));
    fireEvent.click(await screen.findByRole("button", { name: "Raise the key by a semitone" }));
    expect(adjust).toHaveBeenLastCalledWith({ pitchShiftSemitones: 1, tempo: 1 });
    fireEvent.click(screen.getByRole("button", { name: "Slow down by 5%" }));
    expect(adjust).toHaveBeenLastCalledWith({ pitchShiftSemitones: 0, tempo: 0.95 });
  });

  it("shows the applied key and tempo the server echoed", async () => {
    const adjustment = { pitchShiftSemitones: 2, tempo: 0.95 };
    renderPlayer(
      playerState({ phase: "playing", info: { ...karaokeInfo, adjustment }, adjustment }),
      undefined,
      adjustment,
    );
    const group = await screen.findByRole("group", { name: "Key and tempo" });
    expect(group).toHaveTextContent("Key +2");
    expect(group).toHaveTextContent("Tempo 95%");
    expect(group).not.toHaveTextContent("Not applied");
    expect(within(group).getByRole("status")).toHaveTextContent("Key +2, Tempo 95%");
  });

  it("says Not applied when the server did not echo the adjustment", async () => {
    const adjustment = { pitchShiftSemitones: 1, tempo: 1 };
    renderPlayer(
      playerState({ phase: "playing", info: karaokeInfo, adjustment }),
      undefined,
      adjustment,
    );
    const group = await screen.findByRole("group", { name: "Key and tempo" });
    expect(group).toHaveTextContent("Key +1");
    expect(group).toHaveTextContent("Not applied");
    expect(within(group).getByRole("status")).toHaveTextContent("Key +1, Tempo 100%: not applied");
  });

  it("keeps the controls mounted while a change restarts the stream", async () => {
    const adjustment = { pitchShiftSemitones: 1, tempo: 1 };
    const { adjust, rerender } = renderPlayer(playerState({ phase: "playing", info: karaokeInfo }));
    const up = await screen.findByRole("button", { name: "Raise the key by a semitone" });
    up.focus();
    fireEvent.click(up);
    expect(adjust).toHaveBeenCalledTimes(1);
    // The restart clears state.info; the song verdict stays for this Media.
    vi.mocked(usePlayer).mockReturnValue({
      ...vi.mocked(usePlayer).mock.results.at(-1)?.value,
      state: playerState({ phase: "loading" }),
      adjustment,
    });
    rerender();
    expect(up).toHaveFocus();
    expect(screen.getByRole("group", { name: "Key and tempo" })).toHaveTextContent("Key +1");
    expect(screen.getByRole("group", { name: "Key and tempo" })).not.toHaveTextContent(
      "Not applied",
    );
  });

  it("keeps the controls, focus and notice when a change is declined to bare audio", async () => {
    const adjustment = { pitchShiftSemitones: 1, tempo: 1 };
    const { adjust, rerender } = renderPlayer(playerState({ phase: "playing", info: karaokeInfo }));
    const up = await screen.findByRole("button", { name: "Raise the key by a semitone" });
    up.focus();
    fireEvent.click(up);
    expect(adjust).toHaveBeenCalledTimes(1);
    // The server declined: plain audio, no composed picture, no adjustment echo.
    vi.mocked(usePlayer).mockReturnValue({
      ...vi.mocked(usePlayer).mock.results.at(-1)?.value,
      state: playerState({
        phase: "playing",
        info: { mediaClass: "audio", reason: "direct-play", streams: [] },
        adjustment,
      }),
      adjustment,
    });
    rerender();
    const group = screen.getByRole("group", { name: "Key and tempo" });
    expect(up).toHaveFocus();
    expect(within(group).getByRole("status")).toHaveTextContent(/not applied/i);
  });

  it("does not carry a karaoke song's controls to the next Media", async () => {
    const karaokeState = playerState({ phase: "playing", info: karaokeInfo });
    let current = karaokeState;
    vi.mocked(usePlayer).mockImplementation(() => ({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: current,
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    }));
    let navigate: NavigateFunction | undefined;
    function Navigator() {
      navigate = useNavigate();
      return null;
    }
    const tree = () => (
      <I18nProvider>
        <MemoryRouter initialEntries={["/watch/media-alpha"]}>
          <Navigator />
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>
    );
    const view = render(tree());
    await screen.findByRole("group", { name: "Key and tempo" });

    // The new route renders first with the karaoke song's playback state.
    await act(async () => navigate?.("/watch/media-beta"));
    expect(screen.queryByRole("group", { name: "Key and tempo" })).not.toBeInTheDocument();

    // Then an ordinary track loads for it.
    current = playerState({
      phase: "playing",
      mediaID: "media-beta",
      info: { mediaClass: "audio", reason: "direct-play", streams: [] } as unknown as PlaybackInfo,
    });
    view.rerender(tree());
    expect(screen.queryByRole("group", { name: "Key and tempo" })).not.toBeInTheDocument();
  });

  it("clamps to the advertised range and keeps the control at its limit focusable", async () => {
    vi.mocked(fetchPlaybackAdjustmentRanges).mockResolvedValue({
      pitchShiftSemitonesMin: -2,
      pitchShiftSemitonesMax: 2,
      tempoMin: 0.9,
      tempoMax: 1.1,
    });
    const adjustment = { pitchShiftSemitones: 2, tempo: 0.9 };
    const { adjust } = renderPlayer(
      playerState({ phase: "playing", info: { ...karaokeInfo, adjustment }, adjustment }),
      undefined,
      adjustment,
    );
    const up = await screen.findByRole("button", { name: "Raise the key by a semitone" });
    const slower = screen.getByRole("button", { name: "Slow down by 5%" });
    expect(up).toHaveAttribute("aria-disabled", "true");
    expect(up).not.toBeDisabled();
    expect(slower).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(up);
    fireEvent.click(slower);
    expect(adjust).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Speed up by 5%" }));
    expect(adjust).toHaveBeenLastCalledWith({ pitchShiftSemitones: 2, tempo: 0.95 });
    fireEvent.click(screen.getByRole("button", { name: "Reset the key" }));
    expect(adjust).toHaveBeenLastCalledWith({ pitchShiftSemitones: 0, tempo: 0.9 });
  });
});

// feature:persistent-mini-player
describe("PlayerPage in the player host (CORE-1633)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
  });

  const queue = [
    { id: "media-alpha", title: "Track One" },
    { id: "media-next", title: "Track Two" },
  ];
  let go: NavigateFunction = () => undefined;
  let pathname = "";
  function Navigator() {
    go = useNavigate();
    pathname = useLocation().pathname;
    return null;
  }

  function renderHosted(
    playback: Partial<PlaybackInfo> | typeof usePlayer,
    extraState: object = {},
    initialPath = "/watch/media-alpha",
    home = <p>home route</p>,
    detail = <p>media route</p>,
  ) {
    vi.mocked(usePlayer).mockImplementation(
      typeof playback === "function"
        ? playback
        : (mediaID) => ({
            videoRef: { current: null },
            hlsRef: { current: null },
            state: playerState({ phase: "playing", mediaID, info: playback }),
            retry: vi.fn(),
            restart: vi.fn(),
            switchToHls: vi.fn(() => false as const),
            adjustment: DEFAULT_ADJUSTMENT,
            adjust: vi.fn(),
          }),
    );
    return render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={[
            { pathname: "/" },
            {
              pathname: initialPath,
              state: {
                skipPrePlay: true,
                title: "Track One",
                titleIdentity: "viewer-1",
                queue,
                queueIdentity: "viewer-1",
                ...extraState,
              },
            },
          ]}
          initialIndex={1}
        >
          <Navigator />
          <PlayerHost>
            <Routes>
              <Route path="/" element={home} />
              <Route path="/search" element={<p>search route</p>} />
              <Route
                path="/notifications"
                element={
                  <RegisterProvider>
                    <NotificationsPage />
                  </RegisterProvider>
                }
              />
              <Route path="/media/*" element={<RegisterProvider>{detail}</RegisterProvider>} />
              <Route path="/watch/*" element={<PlayerPage />} />
            </Routes>
          </PlayerHost>
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  const miniPlayer = () => screen.queryByRole("region", { name: "Now playing" });

  it("starts docked playback from a sampled track row even when the catalog is offline", async () => {
    const sampleHash = "a371bff46385f7ded";
    const item = { id: `media-sample1-${sampleHash}`, kind: "media", title: "Sampled track" };
    vi.mocked(fetchAddressMedia).mockClear().mockRejectedValueOnce(new TypeError("offline"));
    vi.mocked(fetchMedia).mockRejectedValueOnce(new TypeError("offline"));
    renderHosted(
      { mediaClass: "audio" },
      {},
      "/",
      <TrackList rows={[{ item, number: 1 }]} queue={[item]} label="Tracks" />,
    );

    expect(screen.getByRole("link", { name: /Sampled track/ })).toHaveAttribute(
      "href",
      `/watch/sample1.${sampleHash}`,
    );
    fireEvent.click(screen.getByRole("button", { name: "Play Sampled track" }));
    expect(pathname).toBe("/");
    expect(await waitFor(() => miniPlayer())).toBeVisible();
    await waitFor(() =>
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === item.id)).toBe(true),
    );
    await waitFor(() => expect(stageVideo()).toBeInTheDocument());
    expect(fetchAddressMedia).not.toHaveBeenCalled();
    vi.mocked(fetchAddressMedia).mockReset();
  });

  it("plays docked from TrackList, resumes and switches tracks while docked, and maximizes without interrupting audio", async () => {
    const items = [
      { id: "media-alpha", kind: "media", title: "Track One", mediaClass: "audio" },
      { id: "media-beta", kind: "media", title: "Track Two", mediaClass: "audio" },
    ];
    renderHosted(
      { mediaClass: "audio" },
      {},
      "/",
      <TrackList
        rows={items.map((item, i) => ({ number: i + 1, item, durationSeconds: 180 }))}
        queue={items}
        label="Tracks"
      />,
    );

    expect(miniPlayer()).toBeNull();
    fireEvent.click(screen.getByRole("link", { name: /Track One/ }));
    expect(pathname).toBe("/");
    const region = await waitFor(() => {
      const found = miniPlayer();
      if (!found) throw new Error("mini player not docked");
      return found;
    });
    const video = await waitFor(() => stageVideo());
    const firstCall = vi.mocked(usePlayer).mock.calls.at(-1);
    const firstStartID = firstCall?.[6];
    expect(firstCall?.[0]).toBe("media-alpha");
    expect(typeof firstStartID).toBe("string");
    expect(firstStartID).not.toBe("");

    // The active row controls the docked element without restarting its session.
    const resume = vi.spyOn(video, "play").mockResolvedValue(undefined);
    fireEvent.click(screen.getByRole("button", { name: "Play Track One" }));
    expect(resume).toHaveBeenCalledOnce();
    const resumed = vi.mocked(usePlayer).mock.calls.at(-1);
    expect(resumed?.[0]).toBe("media-alpha");
    expect(resumed?.[6]).toBe(firstStartID);
    resume.mockRestore();
    expect(stageVideo()).toBe(video);

    // Switching to another track while docked updates the docked player cleanly.
    fireEvent.click(screen.getByRole("link", { name: /Track Two/ }));
    await waitFor(() => {
      const switchCall = vi.mocked(usePlayer).mock.calls.at(-1);
      expect(switchCall?.[0]).toBe("media-beta");
    });
    const betaStartID = vi.mocked(usePlayer).mock.calls.at(-1)?.[6];
    expect(stageVideo()).toBe(video);
    expect(pathname).toBe("/");

    // Maximizing from MiniPlayer attaches to /watch/media-beta with skipPrePlay and same startID.
    vi.mocked(fetchPrePlayQueue).mockClear();
    fireEvent.click(within(region).getByRole("button", { name: "Open player" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(pathname).toBe("/watch/media-beta");
    expect(stageVideo()).toBe(video);
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[6]).toBe(betaStartID);
    expect(fetchPrePlayQueue).not.toHaveBeenCalled();
  });

  it("keeps audio playing on the same media element in a docked mini player across routes", async () => {
    renderHosted({ mediaClass: "audio" });
    const video = await waitFor(() => stageVideo());
    expect(miniPlayer()).toBeNull();

    act(() => {
      void go("/search");
    });
    expect(screen.getByText("search route")).toBeInTheDocument();
    const region = await waitFor(() => {
      const found = miniPlayer();
      if (!found) throw new Error("mini player not docked");
      return found;
    });
    expect(stageVideo()).toBe(video);
    expect(document.querySelector("main")).not.toBeVisible();
    expect(within(region).getByText("Track One")).toBeInTheDocument();
    expect(within(region).getByRole("slider", { name: "Playback position" })).toBeVisible();
    for (const name of ["Play", /^Next: /, "Open player", "Stop and close player"]) {
      expect(within(region).getByRole("button", { name })).toBeEnabled();
    }

    fireEvent.click(within(region).getByRole("button", { name: "Open player" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(screen.queryByText("search route")).toBeNull();
    expect(stageVideo()).toBe(video);
    expect(document.querySelector("main")).toBeVisible();
  });

  it("expands a sampled track on the same media element with the catalog offline", async () => {
    const sampleHash = "a371bff46385f7ded";
    vi.mocked(fetchAddressMedia).mockClear().mockRejectedValueOnce(new TypeError("offline"));
    vi.mocked(fetchMedia).mockRejectedValueOnce(new TypeError("offline"));
    renderHosted({ mediaClass: "audio" }, {}, `/watch/sample1.${sampleHash}`);
    const video = await waitFor(() => stageVideo());
    act(() => {
      void go("/search");
    });
    const region = await screen.findByRole("region", { name: "Now playing" });
    fireEvent.click(within(region).getByRole("button", { name: "Open player" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(pathname).toBe(`/watch/sample1.${sampleHash}`);
    expect(stageVideo()).toBe(video);
    expect(document.querySelector("main")).toBeVisible();
    expect(fetchAddressMedia).not.toHaveBeenCalled();
    vi.mocked(fetchAddressMedia).mockReset();
  });

  it("shows unavailable when a bare sampled address is forbidden", async () => {
    const sampledID = "media-sample1-a371bff46385f7ded";
    vi.mocked(fetchAddressMedia).mockClear().mockRejectedValueOnce(new ApiError("forbidden", 403));
    vi.mocked(fetchPrePlayQueue).mockClear();
    renderHosted({ mediaClass: "audio" }, {}, `/watch/${sampledID}`);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      STRINGS.en.playbackMediaNotAvailable,
    );
    expect(screen.getByRole("button", { name: "Back to Browse" })).toBeInTheDocument();
    expect(vi.mocked(fetchAddressMedia).mock.calls).toEqual([[sampledID, expect.any(AbortSignal)]]);
    expect(fetchPrePlayQueue).not.toHaveBeenCalled();
  });

  // Codex round 2, P2-2: the in-player Version pick belongs to the playback
  // start (its startID), which docking and expanding keep; a new start from
  // the detail page brings its own Version.
  it("keeps the player's Version pick across dock and expand, until a new start", async () => {
    renderHosted(
      { mediaClass: "audio" },
      { tracks: { mediaID: "media-alpha", versionID: "v-a" }, startID: "s1" },
    );
    await waitFor(() => stageVideo());
    const lastCall = () => vi.mocked(usePlayer).mock.calls.at(-1);
    expect(lastCall()?.[4]).toBe("v-a");
    expect(lastCall()?.[6]).toBe("s1");

    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSelectVersion?.("v-b"));
    await waitFor(() => expect(lastCall()?.[4]).toBe("v-b"));

    act(() => {
      void go("/search");
    });
    const region = await waitFor(() => {
      const found = miniPlayer();
      if (!found) throw new Error("mini player not docked");
      return found;
    });
    fireEvent.click(within(region).getByRole("button", { name: "Open player" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(lastCall()?.[4]).toBe("v-b");
    expect(lastCall()?.[6]).toBe("s1");

    act(() => {
      void go("/watch/media-alpha?t=0", {
        state: {
          skipPrePlay: true,
          tracks: { mediaID: "media-alpha", versionID: "v-c", audioIndex: 2 },
          startID: "s2",
        },
      });
    });
    await waitFor(() => expect(lastCall()?.[6]).toBe("s2"));
    expect(lastCall()?.[4]).toBe("v-c");
    expect(lastCall()?.[5]).toEqual({ mediaID: "media-alpha", versionID: "v-c", audioIndex: 2 });
  });

  it("advances to the next track in place while docked", async () => {
    renderHosted({ mediaClass: "audio" });
    await waitFor(() => stageVideo());
    act(() => {
      void go("/search");
    });
    const region = await waitFor(() => {
      const found = miniPlayer();
      if (!found) throw new Error("mini player not docked");
      return found;
    });

    fireEvent.click(within(region).getByRole("button", { name: /^Next: / }));
    await waitFor(() =>
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === "media-next")).toBe(true),
    );
    expect(screen.getByText("search route")).toBeInTheDocument();
    expect(within(miniPlayer() as HTMLElement).getByText("Track Two")).toBeInTheDocument();
  });

  it("pick song -> mute -> pick another song stays on the newly picked song even on premature ended", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      const items = [
        { id: "media-alpha", kind: "media", title: "Track One", mediaClass: "audio" },
        { id: "media-beta", kind: "media", title: "Track Two", mediaClass: "audio" },
        { id: "media-gamma", kind: "media", title: "Track Three", mediaClass: "audio" },
      ];
      renderHosted(
        (mediaID) => ({
          videoRef: { current: null },
          hlsRef: { current: null },
          state: playerState({
            phase: "playing",
            mediaID,
            info: {
              mediaClass: "audio",
              timeline: { durationSeconds: 459 },
              next:
                mediaID === "media-beta"
                  ? {
                      mediaID: "media-gamma",
                      mediaClass: "audio",
                      streams: [{ kind: "direct-play", url: "/api/media/gamma" }],
                    }
                  : undefined,
            } as PlayerState["info"],
          }),
          retry: vi.fn(),
          restart: vi.fn(),
          switchToHls: vi.fn(() => false as const),
          adjustment: DEFAULT_ADJUSTMENT,
          adjust: vi.fn(),
        }),
        {},
        "/",
        <TrackList
          rows={items.map((item, i) => ({ number: i + 1, item, durationSeconds: 459 }))}
          queue={items}
          label="Tracks"
        />,
      );

      // 1. Pick Track One (docked).
      fireEvent.click(screen.getByRole("button", { name: "Play Track One" }));
      await waitFor(() => expect(miniPlayer()).toBeVisible());
      const video = await waitFor(() => stageVideo());
      expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-alpha");

      // 2. Mute the player.
      setListenerMuted(video, true);
      expect(listenerMuted(video)).toBe(true);

      // 3. Pick Track Two while muted.
      fireEvent.click(screen.getByRole("button", { name: "Play Track Two" }));
      await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-beta"));
      expect(within(miniPlayer() as HTMLElement).getByText("Track Two")).toBeInTheDocument();
      expect(listenerMuted(video)).toBe(true);

      // Simulate Safari firing a truncated premature ended on the newly picked muted track.
      const playSpy = vi.spyOn(video, "play").mockResolvedValue(undefined);
      let paused = false;
      Object.defineProperty(video, "paused", { configurable: true, get: () => paused });
      Object.defineProperty(video, "duration", { configurable: true, value: 0.5 });
      video.currentTime = 0;
      fireEvent.play(video);
      video.currentTime = 0.5;
      fireEvent.ended(video);
      await act(async () => {});

      expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-beta");
      expect(within(miniPlayer() as HTMLElement).getByText("Track Two")).toBeInTheDocument();
      expect(listenerMuted(video)).toBe(true);
      expect(playSpy).toHaveBeenCalledTimes(1);
      expect(video.currentTime).toBe(0);
    } finally {
      warn.mockRestore();
    }
  });

  it("keeps a Play now still fading out when the player docks under it (CORE-3352)", async () => {
    renderHosted({ mediaClass: "audio" });
    const video = await waitFor(() => {
      const found = stageVideo();
      if (!found) throw new Error("no stage");
      return found;
    });
    playAudibly(video);
    const card = await screen.findByRole("region", { name: /Playing next/ });
    fireEvent.click(within(card).getByRole("button", { name: "Play now" }));
    act(() => {
      void go("/search");
    });
    await waitFor(() =>
      expect(vi.mocked(usePlayer).mock.calls.some(([id]) => id === "media-next")).toBe(true),
    );
    expect(screen.getByText("search route")).toBeInTheDocument();
    expect(within(miniPlayer() as HTMLElement).getByText("Track Two")).toBeInTheDocument();
  });

  it("stops and closes on the mini player's Stop", async () => {
    renderHosted({ mediaClass: "audio" });
    await waitFor(() => stageVideo());
    act(() => {
      void go("/search");
    });
    const region = await waitFor(() => {
      const found = miniPlayer();
      if (!found) throw new Error("mini player not docked");
      return found;
    });
    fireEvent.click(within(region).getByRole("button", { name: "Stop and close player" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(document.querySelector("video")).toBeNull();
  });

  it("stops and closes on a remote Stop while the audio is docked (CORE-1875)", async () => {
    renderHosted({ mediaClass: "audio" });
    await waitFor(() => stageVideo());
    act(() => {
      void go("/search");
    });
    await waitFor(() => {
      if (!miniPlayer()) throw new Error("mini player not docked");
    });
    act(() => deliverPlayerCommand({ command: "stop", mediaID: "media-alpha" }));
    await waitFor(() => expect(miniPlayer()).toBeNull());
    expect(document.querySelector("video")).toBeNull();
    expect(screen.getByText("search route")).toBeInTheDocument();
  });

  it("stops audio on a remote Stop in the full player instead of docking it (CORE-1875)", async () => {
    renderHosted({ mediaClass: "audio" });
    await waitFor(() => stageVideo());
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    act(() => props?.onRemoteStop?.());
    await waitFor(() => expect(screen.getByText("media route")).toBeInTheDocument());
    expect(miniPlayer()).toBeNull();
    expect(document.querySelector("video")).toBeNull();
  });

  it("stops a video Media when its watch route closes, keeping the full-screen route", async () => {
    renderHosted({ mediaClass: "video" });
    await waitFor(() => stageVideo());
    act(() => {
      void go("/search");
    });
    expect(screen.getByText("search route")).toBeInTheDocument();
    expect(miniPlayer()).toBeNull();
    expect(document.querySelector("video")).toBeNull();
  });

  it("drops a queued title switch when the host returns to the party title", async () => {
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "title-switch-party",
      content: "media-alpha",
      relaxed: true,
      members: [],
    });
    const first = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    vi.mocked(watchPartyTransport)
      .mockReset()
      .mockReturnValueOnce(first.promise)
      .mockImplementation(async ({ item, positionMS }) => ({ item, positionMS, presentAtMS: 0 }));
    const anchor = { item: "media-alpha", positionMS: 10_000, presentAtMS: 0 };
    try {
      expect(await startWatchParty("media-alpha")).toBe(true);
      await act(async () => renderHosted({ mediaClass: "video" }));
      const seek = sendPartyTransport("media-alpha", { positionMS: 10_000 });
      expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
        partyID: "title-switch-party",
        item: "media-alpha",
        positionMS: 10_000,
        paused: true,
      });
      await act(async () => go("/watch/media-next", { state: { skipPrePlay: true } }));
      expect(vi.mocked(usePlayer).mock.lastCall?.[0]).toBe("media-next");
      expect(pendingPartyTransport("media-next")?.itemId).toBe("media-next");
      expect(watchPartyTransport).toHaveBeenCalledTimes(1);
      await act(async () => go("/watch/media-alpha", { state: { skipPrePlay: true } }));
      expect(vi.mocked(usePlayer).mock.lastCall?.[0]).toBe("media-alpha");
      expect(pendingPartyTransport("media-next")).toBeUndefined();

      await act(async () => {
        first.resolve(anchor);
        expect(await seek).toBe(true);
      });
      expect(watchPartyTransport).toHaveBeenCalledTimes(1);
      expect(getWatchParty().timeline).toMatchObject(anchor);
    } finally {
      first.resolve(anchor);
      act(resetWatchPartyForTest);
      stream.mockRestore();
      vi.mocked(watchPartyTransport).mockReset();
    }
  });

  it.each(["response", "stream"])(
    "keeps the host's return selection after a submitted switch is acknowledged by %s",
    async (ack) => {
      const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      const partyID = "submitted-switch-party";
      vi.mocked(createWatchParty).mockResolvedValueOnce({
        partyID,
        content: "media-alpha",
        relaxed: true,
        members: [],
      });
      const first = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
      vi.mocked(watchPartyTransport)
        .mockReset()
        .mockReturnValueOnce(first.promise)
        .mockImplementation(async ({ item, positionMS }) => ({ item, positionMS, presentAtMS: 2 }));
      const anchor = { item: "media-next", positionMS: 0, presentAtMS: 1 };
      try {
        expect(await startWatchParty("media-alpha")).toBe(true);
        await act(async () => renderHosted({ mediaClass: "video" }));
        const next = vi.mocked(PlayerTransport).mock.lastCall?.[0].onNextInQueue;
        expect(next).toBeTypeOf("function");
        await act(async () => next?.());
        expect(pathname).toBe("/watch/media-next");
        expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
          partyID,
          item: "media-next",
          positionMS: 0,
          paused: false,
        });
        await act(async () => go("/watch/media-alpha", { state: { skipPrePlay: true } }));
        expect(pathname).toBe("/watch/media-alpha");
        expect(getWatchParty().timeline?.item).toBe("media-alpha");
        expect(watchPartyTransport).toHaveBeenCalledTimes(1);

        if (ack === "stream") {
          await act(async () => {
            stream.mock.lastCall?.[0](
              new MessageEvent("group.sync", {
                data: JSON.stringify({
                  payload: { ...anchor, groupID: partyID, signal: "transition", paused: false },
                }),
              }),
            );
          });
          expect(getWatchParty().timeline?.item).toBe("media-next");
          expect(pathname).toBe("/watch/media-alpha");
        }
        await act(async () => first.resolve(anchor));
        expect(watchPartyTransport).toHaveBeenCalledTimes(2);
        expect(watchPartyTransport).toHaveBeenLastCalledWith({
          partyID,
          item: "media-alpha",
          positionMS: 0,
          paused: false,
        });
        expect(pathname).toBe("/watch/media-alpha");
        expect(getWatchParty().timeline?.item).toBe("media-alpha");
      } finally {
        first.resolve(anchor);
        act(resetWatchPartyForTest);
        stream.mockRestore();
        vi.mocked(watchPartyTransport).mockReset();
      }
    },
  );

  it.each(["inaccessible", "superseded"])(
    "returns the host to the party title after an %s switch fails",
    async (kind) => {
      const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      const partyID = "failed-switch-party";
      vi.mocked(createWatchParty).mockResolvedValueOnce({
        partyID,
        content: "media-alpha",
        relaxed: true,
        members: [],
      });
      const request = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
      vi.mocked(watchPartyTransport).mockReset().mockReturnValueOnce(request.promise);
      const sharedTitle = kind === "superseded" ? "media-third" : "media-alpha";
      try {
        expect(await startWatchParty("media-alpha")).toBe(true);
        await act(async () => renderHosted({ mediaClass: "video" }));
        await act(async () => go("/watch/media-next", { state: { skipPrePlay: true } }));
        expect(pathname).toBe("/watch/media-next");
        expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
          partyID,
          item: "media-next",
          positionMS: 0,
          paused: false,
        });

        await act(async () => {
          if (kind === "superseded") {
            stream.mock.lastCall?.[0](
              new MessageEvent("group.sync", {
                data: JSON.stringify({
                  payload: {
                    groupID: partyID,
                    signal: "transition",
                    item: sharedTitle,
                    positionMS: 50_000,
                    presentAtMS: 0,
                    paused: true,
                  },
                }),
              }),
            );
            request.reject(new TypeError("Network unavailable"));
          } else {
            request.reject(
              new ApiError("cannot play this in the party: it is not visible to every member", 200),
            );
          }
        });
        expect(pathname).toBe(`/watch/${sharedTitle}`);
        expect(getWatchParty().timeline).toMatchObject({ item: sharedTitle, paused: true });
        expect(watchPartyTransport).toHaveBeenCalledTimes(1);
      } finally {
        act(resetWatchPartyForTest);
        stream.mockRestore();
        vi.mocked(watchPartyTransport).mockReset();
      }
    },
  );

  it("starts at the clicked playhead after opening Notifications during creation (CORE-1858)", async () => {
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    const creation = deferred<Awaited<ReturnType<typeof createWatchParty>>>();
    vi.mocked(calibrateWatchPartyClock).mockResolvedValue({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockClear().mockReturnValueOnce(creation.promise);
    vi.mocked(fetchNotifications).mockResolvedValue([]);
    vi.mocked(watchPartyTransport)
      .mockClear()
      .mockImplementationOnce(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: 0,
      }));
    try {
      await act(async () => renderHosted({ mediaClass: "video" }));
      const video = await waitFor(() => stageVideo());
      video.currentTime = 65;
      Object.defineProperty(video, "paused", { configurable: true, value: false });
      fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
      await act(async () =>
        fireEvent.click(screen.getByRole("button", { name: "Start a Watch Party" })),
      );
      expect(createWatchParty).toHaveBeenCalledTimes(1);
      expect(getWatchParty().status).toBe("starting");
      expect(watchPartyTransport).not.toHaveBeenCalled();

      await act(async () => go("/notifications"));
      expect(pathname).toBe("/notifications");
      expect(document.querySelector("video")).toBeNull();
      video.currentTime = 0;
      Object.defineProperty(video, "paused", { value: true });
      await act(async () => {
        creation.resolve({ partyID: "p1", content: "media-alpha", relaxed: true, members: [] });
      });

      expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
        partyID: "p1",
        item: "media-alpha",
        positionMS: 65_000,
        paused: false,
      });
      expect(getWatchParty()).toMatchObject({
        status: "active",
        timeline: { positionMS: 65_000, paused: false },
      });
    } finally {
      act(resetWatchPartyForTest);
      stream.mockRestore();
      vi.mocked(createWatchParty).mockReset();
      vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
      vi.mocked(watchPartyTransport).mockReset();
    }
  });

  it("keeps hosting while the viewer opens Notifications and approves a seek (CORE-1871)", async () => {
    const unsubscribe = vi.fn();
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(unsubscribe);
    try {
      vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
      vi.mocked(createWatchParty).mockResolvedValue({
        partyID: "p1",
        content: "media-alpha",
        relaxed: false,
        members: [],
      });
      vi.mocked(fetchNotifications).mockResolvedValue([
        {
          id: "n1",
          kind: "watch-party-request",
          title: "Viewer requested a seek",
          body: "Guest",
          ref: "p1:req-1",
          createdAt: "2026-11-20T10:00:00Z",
          read: true,
        },
      ]);
      vi.mocked(decideWatchPartyRequest).mockResolvedValue({
        item: "media-alpha",
        positionMS: 45_000,
        presentAtMS: 0,
      });
      expect(await startWatchParty("media-alpha", 0, false)).toBe(true);
      renderHosted({ mediaClass: "video" });
      await waitFor(() => stageVideo());

      await act(async () => go("/notifications"));
      await screen.findByText("Viewer requested a seek");
      expect(document.querySelector("video")).toBeNull();
      await act(async () => new Promise((resolve) => setTimeout(resolve, 0)));
      expect(leaveWatchParty).not.toHaveBeenCalled();
      expect(unsubscribe).not.toHaveBeenCalled();
      expect(getWatchParty()).toMatchObject({ partyID: "p1", status: "active", isHost: true });

      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Approve" })));
      expect(decideWatchPartyRequest).toHaveBeenCalledExactlyOnceWith("p1", "req-1", true);
      await act(async () => window.dispatchEvent(new Event("pagehide")));
      expect(leaveWatchPartyKeepalive).toHaveBeenCalledExactlyOnceWith("p1");
      expect(unsubscribe).toHaveBeenCalledTimes(1);
      expect(getWatchParty().status).toBe("idle");
    } finally {
      resetWatchPartyForTest();
      stream.mockRestore();
      vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
    }
  });

  it("follows the current party title and paused anchor on Back from Notifications", async () => {
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: "media-alpha",
      relaxed: true,
      members: [],
    });
    vi.mocked(fetchNotifications).mockResolvedValue([]);
    vi.mocked(watchPartyTransport)
      .mockReset()
      .mockImplementation(async ({ item, positionMS }) => ({ item, positionMS, presentAtMS: 1 }));
    const anchor = { item: "media-next", positionMS: 45_000, presentAtMS: 0, paused: true };
    try {
      expect(await startWatchParty("media-alpha")).toBe(true);
      renderHosted({ mediaClass: "video" });
      await waitFor(() => stageVideo());
      // A previously selected title is now a history entry.
      vi.mocked(fetchPrePlayQueue).mockResolvedValueOnce([]);
      await act(async () => go("/watch/media-alpha"));
      await waitFor(() => stageVideo());
      await act(async () => go("/notifications"));
      expect(document.querySelector("video")).toBeNull();
      vi.mocked(fetchPrePlayQueue).mockClear();
      await act(async () => {
        stream.mock.lastCall?.[0](
          new MessageEvent("group.sync", {
            data: JSON.stringify({
              payload: { ...anchor, groupID: "p1", signal: "transition" },
            }),
          }),
        );
      });
      expect(getWatchParty().timeline).toMatchObject(anchor);

      await act(async () => go(-1));
      expect(watchPartyTransport).not.toHaveBeenCalled();
      expect(fetchPrePlayQueue).not.toHaveBeenCalled();
      await waitFor(() => expect(pathname).toBe("/watch/media-next"));
      const video = stageVideo();
      Object.defineProperty(video, "readyState", { value: 4 });
      await waitFor(() => expect(video.currentTime).toBe(45));
      expect(video.paused).toBe(true);
      expect(getWatchParty().timeline).toMatchObject(anchor);
    } finally {
      act(resetWatchPartyForTest);
      stream.mockRestore();
      vi.mocked(fetchNotifications).mockReset();
      vi.mocked(watchPartyTransport).mockReset();
    }
  });

  it.each([
    {
      name: "restores a paused lead host on Back from Notifications without sending Play",
      explicitPause: true,
    },
    {
      name: "resumes a lead host from a silence hold on Back from Notifications",
      explicitPause: false,
    },
  ])("$name", async ({ explicitPause }) => {
    const { usePlayer: realUsePlayer } =
      await vi.importActual<typeof import("../player/usePlayer")>("../player/usePlayer");
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    const play = vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      Object.defineProperty(this, "paused", { configurable: true, value: false });
      this.dispatchEvent(new Event("play"));
      return Promise.resolve();
    });
    const pause = vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      Object.defineProperty(this, "paused", { configurable: true, value: true });
      this.dispatchEvent(new Event("pause"));
    });
    const load = vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: "media-alpha",
      relaxed: false,
      members: [],
    });
    vi.mocked(fetchNotifications).mockResolvedValue([]);
    vi.mocked(fetchPlaybackInfo).mockResolvedValue({
      mediaClass: "video",
      streams: [{ kind: "direct-play", url: "/stream/media-alpha" }],
    });
    vi.mocked(watchPartyTransport)
      .mockReset()
      .mockImplementation(async ({ item, positionMS }) => ({
        item,
        positionMS,
        presentAtMS: Date.now(),
      }));
    let unmount: (() => void) | undefined;
    try {
      expect(await startWatchParty("media-alpha", 45_000, false, true)).toBe(true);
      vi.mocked(watchPartyTransport).mockClear();
      ({ unmount } = renderHosted(realUsePlayer));
      const first = await waitFor(() => {
        const video = stageVideo();
        expect(video).toHaveAttribute("src", "/stream/media-alpha");
        return video;
      });
      fireEvent.loadedMetadata(first);
      await act(async () => first.play());
      expect(getWatchParty().timeline).toMatchObject({ paused: false });
      if (explicitPause) {
        await act(async () => first.pause());
        expect(getWatchParty().timeline).toMatchObject({ paused: true });
      }
      play.mockClear();
      vi.mocked(watchPartyTransport).mockClear();
      await act(async () => go("/notifications"));
      expect(document.querySelector("video")).toBeNull();
      const positionMS = explicitPause ? 45_000 : 47_000;
      if (!explicitPause) {
        await act(async () => {
          stream.mock.lastCall?.[0](
            new MessageEvent("group.sync", {
              data: JSON.stringify({
                payload: {
                  signal: "transition",
                  groupID: "p1",
                  item: "media-alpha",
                  positionMS,
                  presentAtMS: Date.now() + 3000,
                  paused: true,
                  lead: true,
                  ratePermille: 1000,
                },
              }),
            }),
          );
        });
        expect(getWatchParty().timeline).toMatchObject({ paused: true, positionMS });
      }
      await act(async () => go(-1));
      const video = await waitFor(() => {
        const reopened = stageVideo();
        expect(reopened).toHaveAttribute("src", "/stream/media-alpha");
        return reopened;
      });
      expect(video).not.toBe(first);
      Object.defineProperty(video, "readyState", { value: 4 });
      fireEvent.loadedMetadata(video);
      fireEvent.seeked(video);
      await act(async () => fireEvent.canPlay(video));
      expect(video.paused).toBe(explicitPause);
      expect(video.currentTime).toBe(positionMS / 1000);
      if (explicitPause) {
        expect(play).not.toHaveBeenCalled();
        expect(watchPartyTransport).not.toHaveBeenCalled();
        await act(async () => video.play());
      } else {
        expect(play).toHaveBeenCalledTimes(1);
      }
      expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
        partyID: "p1",
        item: "media-alpha",
        positionMS,
        paused: false,
      });
    } finally {
      unmount?.();
      act(resetWatchPartyForTest);
      stream.mockRestore();
      load.mockRestore();
      pause.mockRestore();
      play.mockRestore();
      vi.mocked(fetchNotifications).mockReset();
      vi.mocked(fetchPlaybackInfo).mockReset();
      vi.mocked(watchPartyTransport).mockReset();
    }
  });

  it("starts over from the detail page while the paused lead player is docked", async () => {
    const { usePlayer: realUsePlayer } =
      await vi.importActual<typeof import("../player/usePlayer")>("../player/usePlayer");
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    const load = vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      this.currentTime = 0;
    });
    const play = vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(function (
      this: HTMLMediaElement,
    ) {
      Object.defineProperty(this, "paused", { configurable: true, value: false });
      this.dispatchEvent(new Event("play"));
      return Promise.resolve();
    });
    const media = { id: "media-alpha", title: "Track One", mediaClass: "audio", favorited: false };
    vi.mocked(fetchAddressMedia).mockResolvedValue(media);
    vi.mocked(fetchNotifications).mockResolvedValue([]);
    vi.mocked(fetchMediaDetailFields).mockResolvedValue([]);
    vi.mocked(fetchMediaRelations).mockResolvedValue([]);
    vi.mocked(fetchMediaTracks).mockResolvedValue([]);
    vi.mocked(fetchPlaybackInfo)
      .mockReset()
      .mockResolvedValue({
        mediaClass: "audio",
        streams: [{ kind: "direct-play", url: "/stream/media-alpha" }],
      });
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: media.id,
      relaxed: false,
      members: [],
    });
    vi.mocked(watchPartyTransport)
      .mockReset()
      .mockImplementation(async ({ item, positionMS }) => ({ item, positionMS, presentAtMS: 1 }));
    let unmount: (() => void) | undefined;
    try {
      expect(await startWatchParty(media.id, 45_000, false, true)).toBe(true);
      ({ unmount } = renderHosted(realUsePlayer, {}, undefined, undefined, <MediaDetailPage />));
      const video = await waitFor(() => {
        const element = stageVideo();
        expect(element).toHaveAttribute("src", "/stream/media-alpha");
        return element;
      });
      fireEvent.loadedMetadata(video);
      expect(video.currentTime).toBe(45);
      expect(video.paused).toBe(true);
      expect(getWatchParty().timeline).toMatchObject({ positionMS: 45_000, paused: true });
      const card = {
        ...media,
        kind: "media",
        engagement: { positionSeconds: 45, durationSeconds: 120 },
      };
      await act(async () => go("/media/media-alpha", { state: mediaLinkState(card, "viewer-1") }));
      expect(miniPlayer()).toBeVisible();
      expect(stageVideo()).toBe(video);
      vi.mocked(watchPartyTransport).mockClear();

      fireEvent.click(
        await screen.findByRole("button", { name: "Start Track One from the beginning" }),
      );
      await waitFor(() => {
        expect(miniPlayer()).toBeVisible();
        expect(fetchPlaybackInfo).toHaveBeenCalledTimes(2);
        expect(video).toHaveAttribute("src", "/stream/media-alpha");
      });
      expect(stageVideo()).toBe(video);
      fireEvent.loadedMetadata(video);
      await act(async () => fireEvent.canPlay(video));
      expect(video.currentTime).toBe(0);
      expect(video.paused).toBe(false);
      expect(watchPartyTransport).toHaveBeenCalledWith({
        partyID: "p1",
        item: media.id,
        positionMS: 0,
        paused: false,
      });
    } finally {
      unmount?.();
      act(resetWatchPartyForTest);
      clearViewerCache();
      stream.mockRestore();
      load.mockRestore();
      play.mockRestore();
      vi.mocked(fetchAddressMedia).mockReset();
      vi.mocked(fetchMediaDetailFields).mockReset();
      vi.mocked(fetchMediaRelations).mockReset();
      vi.mocked(fetchMediaTracks).mockReset();
      vi.mocked(fetchNotifications).mockReset();
      vi.mocked(fetchPlaybackInfo).mockReset();
      vi.mocked(watchPartyTransport).mockReset();
    }
  });

  it("requires a confirmed departure before accepting another party's invite in Notifications", async () => {
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    const departure = deferred<void>();
    const retry = deferred<void>();
    vi.mocked(leaveWatchParty)
      .mockClear()
      .mockReturnValueOnce(departure.promise)
      .mockReturnValueOnce(retry.promise);
    vi.mocked(calibrateWatchPartyClock).mockResolvedValue({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: "media-alpha",
      relaxed: false,
      members: [],
    });
    vi.mocked(fetchNotifications).mockResolvedValue([
      {
        id: "invite-2",
        kind: "watch-party-invite",
        title: "Join the other party",
        body: "Guest",
        ref: "p2",
        createdAt: "2026-11-20T10:00:00Z",
        read: true,
      },
    ]);
    vi.mocked(acceptWatchParty)
      .mockClear()
      .mockImplementationOnce(async () => {
        const anchor = { partyID: "p2", item: "media-next", positionMS: 45_000, presentAtMS: 0 };
        stream.mock.lastCall?.[0](
          new MessageEvent("group.sync", {
            data: JSON.stringify({
              payload: { ...anchor, groupID: "p2", signal: "roster", paused: true },
            }),
          }),
        );
        return anchor;
      });
    try {
      expect(await startWatchParty("media-alpha")).toBe(true);
      renderHosted({ mediaClass: "video" });
      await waitFor(() => stageVideo());

      await act(async () => go("/notifications"));
      const switchParty = await screen.findByRole("button", { name: "Leave and join" });
      expect(getWatchParty().partyID).toBe("p1");
      expect(leaveWatchParty).not.toHaveBeenCalled();

      fireEvent.click(switchParty);
      expect(leaveWatchParty).toHaveBeenCalledExactlyOnceWith("p1");
      expect(acceptWatchParty).not.toHaveBeenCalled();
      expect(pathname).toBe("/notifications");
      expect(getWatchParty()).toMatchObject({ partyID: "p1", status: "active", isHost: true });

      await act(async () => departure.reject(new TypeError("Network unavailable")));
      expect(screen.getByRole("alert")).toHaveTextContent("Couldn't leave the Watch Party.");
      expect(acceptWatchParty).not.toHaveBeenCalled();
      expect(pathname).toBe("/notifications");
      expect(getWatchParty()).toMatchObject({ partyID: "p1", status: "active", isHost: true });

      fireEvent.click(screen.getByRole("button", { name: "Leave and join" }));
      expect(leaveWatchParty).toHaveBeenCalledTimes(2);
      expect(leaveWatchParty).toHaveBeenLastCalledWith("p1");
      expect(acceptWatchParty).not.toHaveBeenCalled();
      await act(async () => retry.resolve(undefined));
      expect(acceptWatchParty).toHaveBeenCalledExactlyOnceWith({
        partyID: "p2",
        clockOffsetMS: 0,
        renderLatencyMS: 0,
      });
      await waitFor(() => expect(pathname).toBe("/watch/media-next"));
      expect(getWatchParty()).toMatchObject({
        status: "active",
        partyID: "p2",
        timeline: { item: "media-next", positionMS: 45_000 },
      });
    } finally {
      act(resetWatchPartyForTest);
      stream.mockRestore();
      vi.mocked(acceptWatchParty).mockReset();
      vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
      vi.mocked(fetchNotifications).mockReset();
      vi.mocked(leaveWatchParty).mockClear();
    }
  });
});

// feature:watch-together-entry (CORE-1764)
describe("PlayerPage Watch together arrival", () => {
  it("opens the Watch Party panel when the detail page asks for the invite", () => {
    renderPlayer(playerState({ phase: "playing" }), { watchPartyIntent: "invite" });
    expect(screen.getByRole("region", { name: "Watch Party" })).toBeInTheDocument();
  });

  it("keeps the panel closed on an ordinary arrival", () => {
    renderPlayer(playerState({ phase: "playing" }));
    expect(screen.queryByRole("region", { name: "Watch Party" })).toBeNull();
  });
});

describe("PlayerPage Watch Party startup (CORE-1858)", () => {
  afterEach(() => {
    act(resetWatchPartyForTest);
    vi.restoreAllMocks();
    vi.mocked(watchPartyTransport).mockReset();
    vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
  });

  it("can leave the same party after startup transport and cleanup both fail", async () => {
    vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValue({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: "media-alpha",
      relaxed: true,
      members: [],
    });
    vi.mocked(watchPartyTransport).mockRejectedValueOnce(new Error("Transport unavailable"));
    vi.mocked(leaveWatchParty)
      .mockRejectedValueOnce(new Error("Network unavailable"))
      .mockResolvedValueOnce(undefined);
    await act(async () => {
      renderPlayer(playerState({ phase: "playing" }));
    });
    stageVideo().currentTime = 42;
    fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start a Watch Party" }));
    });
    expect(watchPartyTransport).toHaveBeenCalledTimes(1);
    expect(leaveWatchParty).toHaveBeenCalledExactlyOnceWith("p1");
    expect(getWatchParty().partyID).toBe("p1");
    expect(screen.queryByRole("button", { name: "Invite" })).toBeNull();

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Leave party" }));
    });
    expect(leaveWatchParty).toHaveBeenNthCalledWith(2, "p1");
    expect(getWatchParty()).toMatchObject({ status: "idle", partyID: "" });
  });

  it("publishes the live playhead and pause state after delayed creation", async () => {
    vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValue({ offsetMS: 0, roundTripMS: 1 });
    const creation = deferred<Awaited<ReturnType<typeof createWatchParty>>>();
    vi.mocked(createWatchParty).mockReturnValueOnce(creation.promise);
    vi.mocked(watchPartyTransport).mockImplementationOnce(async ({ item, positionMS }) => ({
      item,
      positionMS,
      presentAtMS: 0,
    }));
    await act(async () => {
      renderPlayer(playerState({ phase: "playing" }));
    });
    const video = stageVideo();
    Object.defineProperty(video, "paused", { configurable: true, value: false });
    video.currentTime = 42;
    fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start a Watch Party" }));
    });
    expect(getWatchParty().status).toBe("starting");
    expect(watchPartyTransport).not.toHaveBeenCalled();

    await act(async () => {
      video.currentTime = 65;
      fireEvent.seeked(video);
      Object.defineProperty(video, "paused", { value: true });
      fireEvent.pause(video);
      creation.resolve({ partyID: "p1", content: "media-alpha", relaxed: true, members: [] });
    });
    expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 65_000,
      paused: true,
    });
    expect(getWatchParty().timeline).toMatchObject({ positionMS: 65_000, paused: true });
  });

  it("publishes a pause during initial transport before enabling sync", async () => {
    vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValue({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(createWatchParty).mockResolvedValueOnce({
      partyID: "p1",
      content: "media-alpha",
      relaxed: true,
      members: [],
    });
    const initial = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    const pause = deferred<Awaited<ReturnType<typeof watchPartyTransport>>>();
    vi.mocked(watchPartyTransport)
      .mockReturnValueOnce(initial.promise)
      .mockReturnValueOnce(pause.promise);
    await act(async () => {
      renderPlayer(playerState({ phase: "playing" }));
    });
    const video = stageVideo();
    const play = vi.spyOn(video, "play").mockResolvedValue();
    Object.defineProperty(video, "readyState", { value: 4 });
    Object.defineProperty(video, "paused", { configurable: true, value: false });
    video.currentTime = 42;
    fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Start a Watch Party" }));
    });
    expect(watchPartyTransport).toHaveBeenCalledExactlyOnceWith({
      partyID: "p1",
      item: "media-alpha",
      positionMS: 42_000,
      paused: false,
    });

    video.currentTime = 45;
    Object.defineProperty(video, "paused", { value: true });
    fireEvent.pause(video);
    await act(async () => {
      initial.resolve({ item: "media-alpha", positionMS: 42_000, presentAtMS: 0 });
    });
    expect(watchPartyTransport).toHaveBeenNthCalledWith(2, {
      partyID: "p1",
      item: "media-alpha",
      positionMS: 45_000,
      paused: true,
    });
    expect(getWatchParty().status).toBe("starting");
    expect(play).not.toHaveBeenCalled();

    await act(async () => {
      pause.resolve({ item: "media-alpha", positionMS: 45_000, presentAtMS: 0 });
    });
    expect(getWatchParty()).toMatchObject({
      status: "active",
      timeline: { positionMS: 45_000, paused: true },
    });
    expect(play).not.toHaveBeenCalled();
  });
});

// feature:watch-party
describe("PlayerPage in a Watch Party (CORE-1766)", () => {
  beforeEach(() => {
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
  });
  afterEach(() => vi.mocked(watchPartyDefersUpNext).mockReturnValue(false));

  const queue = [
    { id: "media-prev", title: "Before" },
    { id: "media-alpha", title: "Alpha" },
    { id: "media-next", title: "After" },
  ];

  it("hands a member's next item and autoplay to the party", () => {
    vi.mocked(watchPartyDefersUpNext).mockReturnValue(true);
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Alpha", queue, queueIdentity: "viewer-1" },
    );
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(props?.onNextInQueue).toBeUndefined();
    // Only the forward step defers.
    expect(props?.onPreviousInQueue).toBeTypeOf("function");
  });

  it("keeps the host's next item, whose advance the party follows", () => {
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Alpha", queue, queueIdentity: "viewer-1" },
    );
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue).toBeTypeOf("function");
  });

  it("inserts Play next after the currently playing item in a catalogue-started session (CORE-3250)", async () => {
    let entries: { id: string; mediaID: string }[] = [];
    let currentEntryID: string | null = null;
    let seq = 0;
    const rowsFor = () => {
      const seen = new Set<string>();
      const out: { id: string; title: string; mediaClass: string }[] = [];
      for (const e of entries) {
        if (seen.has(e.mediaID)) continue;
        seen.add(e.mediaID);
        out.push({
          id: e.mediaID,
          title: e.mediaID === "media-inserted" ? "Inserted" : e.mediaID,
          mediaClass: "audio",
        });
      }
      return out;
    };
    const graphql = vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return {
          currentSession: { profileID: "profile-a", revealed: true },
          media: null,
        };
      }
      if (query.startsWith("query MusicQueue")) {
        return {
          currentSession: { profileID: "profile-a", revealed: true },
          sourceItems: rowsFor(),
          playQueue: { currentEntryID, entries },
        };
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        const added = (vars.mediaIDs as string[]).map((id) => ({ id: `e-${++seq}`, mediaID: id }));
        entries = [...entries, ...added];
        currentEntryID ??= entries[0]?.id ?? null;
        return { queueAddMany: { currentEntryID, entries } };
      }
      return {};
    });

    try {
      const { dispatchPlayNextToActivePlayer, resetPlayNextForTest } = await import(
        "../lib/watchQueue"
      );
      const { resetQueueCoordinatorForTest } = await import("../lib/musicQueue");
      try {
        renderPlayer(
          playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
          { title: "Alpha", queue, queueIdentity: "viewer-1" },
        );
        expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.nextTitle).toBe("After");

        await act(async () => {
          const handled = await dispatchPlayNextToActivePlayer(
            { id: "media-inserted", title: "Inserted", mediaClass: "audio" },
            "viewer-1",
          );
          expect(handled).toBe(true);
        });

        expect(graphql).toHaveBeenCalledWith(
          expect.stringContaining("mutation QueueAddManyEnd"),
          {
            mediaIDs: ["media-alpha", "media-inserted", "media-next", "media-prev"],
            expectedProfileID: "profile-a",
          },
          expect.any(AbortSignal),
        );
        const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
        expect(props?.nextTitle).toBe("Inserted");
      } finally {
        resetPlayNextForTest();
        resetQueueCoordinatorForTest();
      }
    } finally {
      graphql.mockRestore();
    }
  });
});

describe("PlayerPage autoskip.ad and container skip interval", () => {
  beforeEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
    vi.mocked(setClientPref).mockReset().mockResolvedValue({ key: "" });
  });

  afterEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.restoreAllMocks();
  });

  it("wires autoskip.ad into useAutoSkip to skip ad markers (ADR-0193)", async () => {
    const readPrefs = deferred<Awaited<ReturnType<typeof fetchClientPrefs>>>();
    vi.mocked(fetchClientPrefs).mockReturnValue(readPrefs.promise);
    renderPlayer(
      playerState({
        phase: "playing",
        markers: [{ title: "Ad", startSeconds: 10, endSeconds: 40, segmentKind: "ad" }],
      }),
    );

    await act(async () => readPrefs.resolve([{ key: "autoskip.ad", value: "on" }]));
    const video = stageVideo();
    act(() => {
      video.currentTime = 15;
      fireEvent.timeUpdate(video);
    });
    expect(video.currentTime).toBe(40);
  });

  it("keys the skip-interval override by container entity ID so it carries across items", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Part 1",
      favorited: false,
      credits: [
        {
          entityID: "container-series-1",
          title: "Series One",
          kind: "series",
          archetype: "container",
          relation: "part-of",
        },
      ],
    });
    renderPlayer(playerState({ phase: "playing" }));

    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.showSkipIntervalCollection).toBe(
        "Series One",
      ),
    );
    await act(async () => {
      vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onShowSkipIntervalChange?.("30");
    });
    expect(setClientPref).toHaveBeenCalledWith(
      "playback.skip-interval.show.container-series-1",
      "30",
    );
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]).toMatchObject({
      skipBack: 30,
      skipForward: 30,
    });
  });

  // CORE-3012: a book (resumable audio) keeps its own speed per Media, so a
  // speed chosen here roams to the Profile's other clients for that book only.
  it("stores a speed chosen on resumable audio under the item's own Media key", async () => {
    vi.mocked(fetchClientPrefs).mockResolvedValue([
      { key: "playback.speed-default", value: "1.2" },
    ]);
    const info = { mediaClass: "audio", timeline: { resumableAudio: true } };
    renderPlayer(playerState({ phase: "playing", info: info as PlayerState["info"] }));
    type Controls = { speed: number; onSpeed: (speed: number) => void };
    const controls = () =>
      (
        vi
          .mocked(PlayerTransport)
          .mock.calls.at(-1)?.[0]
          ?.listening?.({ current: null }, "left", { position: 0, seek: () => {} }) as
          | { props: Controls }
          | undefined
      )?.props;

    await waitFor(() => expect(controls()?.speed).toBe(1.2));
    await act(async () => controls()?.onSpeed(1.75));
    await waitFor(() =>
      expect(setClientPref).toHaveBeenCalledWith("playback.speed.media.media-alpha", "1.75"),
    );
    expect(setClientPref).not.toHaveBeenCalledWith("playback.speed-default", expect.anything());
    expect(controls()?.speed).toBe(1.75);
  });

  it("shows no history title for an item the read finds unavailable", async () => {
    viewer.revealed = false;
    const readMedia = deferred<Awaited<ReturnType<typeof fetchMedia>>>();
    vi.mocked(fetchMedia).mockReturnValue(readMedia.promise);
    renderPlayer(playerState({ phase: "playing" }), { title: "Restricted Title" });

    await waitFor(() => expect(fetchMedia).toHaveBeenCalled());
    await act(async () => readMedia.reject(new ApiError("unknown media", 200)));
    expect(document.body.textContent).not.toContain("Restricted Title");
    expect(document.title).not.toContain("Restricted Title");
  });

  it("shows no history title while the media read is still pending", async () => {
    viewer.revealed = false;
    vi.mocked(fetchMedia).mockReturnValue(new Promise(() => undefined));
    renderPlayer(playerState({ phase: "playing" }), { title: "Pending Title" });

    await waitFor(() => expect(fetchMedia).toHaveBeenCalled());
    expect(document.body.textContent).not.toContain("Pending Title");
    expect(document.title).not.toContain("Pending Title");
  });
});

describe("PlayerPage standalone playsAlone audio vs music Play Queue", () => {
  beforeEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
  });

  afterEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.restoreAllMocks();
  });

  it("suppresses onPlayMusicQueue for standalone playsAlone audio items", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Audiobook One",
      favorited: false,
      playsAlone: true,
    });
    renderPlayer(
      playerState({
        phase: "playing",
        info: { mediaClass: "audio", streams: [], assets: {} } as never,
      }),
    );

    await screen.findByRole("heading", { name: "Audiobook One", level: 1 });
    expect(vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onPlayMusicQueue).toBeUndefined();
  });

  it("keeps onPlayMusicQueue enabled for non-playsAlone audio items", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Track One",
      favorited: false,
      playsAlone: false,
    });
    renderPlayer(
      playerState({
        phase: "playing",
        info: { mediaClass: "audio", streams: [], assets: {} } as never,
      }),
    );

    await screen.findByRole("heading", { name: "Track One", level: 1 });
    expect(vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onPlayMusicQueue).toBeTypeOf("function");
  });
});

describe("PlayerPage CORE-2845 catalog conversion and serialization", () => {
  let loc: ReturnType<typeof useLocation>;
  function RouteProbe() {
    loc = useLocation();
    return null;
  }

  function renderAudioAt(path: string, navState: Record<string, unknown>, playingMediaID: string) {
    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({
        phase: "playing",
        mediaID: playingMediaID,
        info: { mediaClass: "audio", streams: [], assets: {} } as never,
      }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    return render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={[
            (() => {
              const [pathname, rawSearch] = path.split("?");
              return {
                pathname,
                ...(rawSearch ? { search: `?${rawSearch}` } : {}),
                state: { skipPrePlay: true, ...navState },
              };
            })(),
          ]}
        >
          <Routes>
            <Route
              path="/watch/*"
              element={
                <>
                  <PlayerPage />
                  <RouteProbe />
                </>
              }
            />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  function createServerQueueHarness() {
    let entries: { id: string; mediaID: string }[] = [];
    let currentEntryID: string | null = null;
    let seq = 0;
    const rows = () => {
      const seen = new Set<string>();
      const out: { id: string; title: string; mediaClass: string }[] = [];
      for (const entry of entries) {
        if (seen.has(entry.mediaID)) continue;
        seen.add(entry.mediaID);
        out.push({ id: entry.mediaID, title: `Track ${entry.mediaID}`, mediaClass: "audio" });
      }
      return out;
    };
    const applyAdd = (mediaID: string, position?: number) => {
      entries = entries.filter((e) => e.mediaID !== mediaID);
      const next = { id: `e-${++seq}`, mediaID };
      if (position === undefined || position >= entries.length) {
        entries.push(next);
      } else {
        entries.splice(Math.max(0, position), 0, next);
      }
      currentEntryID ??= entries[0]?.id ?? null;
    };
    const applyMany = (mediaIDs: string[]) => {
      for (const id of mediaIDs) applyAdd(id);
    };
    return {
      get rows() {
        return rows();
      },
      seed(ids: string[]) {
        entries = [];
        currentEntryID = null;
        applyMany(ids);
      },
      snapshot(offset = 0, limit = 200) {
        const allRows = rows();
        return {
          currentSession: { profileID: "profile-a", revealed: true },
          sourceItems: allRows.slice(offset, offset + limit),
          playQueue: { currentEntryID, entries: [...entries] },
        };
      },
      applyAdd,
      applyMany,
    };
  }

  beforeEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
  });

  afterEach(async () => {
    const { resetPlayNextForTest } = await import("../lib/watchQueue");
    const { resetQueueCoordinatorForTest } = await import("../lib/musicQueue");
    const { leavePlayQueue, playQueueHandle } = await import("../lib/playQueue");
    leavePlayQueue(playQueueHandle());
    resetPlayNextForTest();
    resetQueueCoordinatorForTest();
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.restoreAllMocks();
  });

  it("converts >500-row albums once, keeps track 520, preserves startID, and uses server edits afterwards", async () => {
    const {
      dispatchAddToQueueToActivePlayer,
      dispatchPlayNextToActivePlayer,
      queueWindow,
      rememberFullCatalogQueue,
    } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    const graphql = vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      if (query.startsWith("mutation QueueAddAt")) {
        server.applyAdd(vars.mediaID as string, vars.position as number | undefined);
        return { queueAdd: { id: vars.mediaID } };
      }
      return {};
    });

    const fullAlbum = Array.from({ length: 520 }, (_, i) => ({
      id: `alb-${i}`,
      title: `Track ${i}`,
      mediaClass: "audio",
    }));
    const windowed = queueWindow(fullAlbum, "alb-0");
    expect(windowed).toHaveLength(500);
    const catalogKey = rememberFullCatalogQueue("viewer-1", windowed, fullAlbum);

    renderAudioAt(
      "/watch/alb-0",
      {
        title: "Track 0",
        queue: windowed,
        queueIdentity: "viewer-1",
        catalogKey,
        startID: "start-keep-1",
      },
      "alb-0",
    );
    expect(vi.mocked(usePlayer).mock.lastCall?.[6]).toBe("start-keep-1");

    await act(async () => {
      await dispatchAddToQueueToActivePlayer(
        { id: "extra-end", title: "Extra End", mediaClass: "audio" },
        "viewer-1",
      );
    });

    expect(loc.search).toBe("?playQueue=profile-a");
    // Preserves effectiveStartID so usePlayer does not restart audio across navigation.
    expect(vi.mocked(usePlayer).mock.lastCall?.[6]).toBe("start-keep-1");
    expect(server.rows).toHaveLength(521);
    expect(server.rows[519]?.id).toBe("alb-519");
    expect(server.rows[520]?.id).toBe("extra-end");

    const batchCountAfterConversion = graphql.mock.calls.filter(([q]) =>
      q.startsWith("mutation QueueAddManyEnd"),
    ).length;
    expect(batchCountAfterConversion).toBe(2);

    // Subsequent edit edits the server queue rather than re-converting.
    await act(async () => {
      await dispatchPlayNextToActivePlayer(
        { id: "extra-next", title: "Extra Next", mediaClass: "audio" },
        "viewer-1",
      );
    });
    expect(
      graphql.mock.calls.filter(([q]) => q.startsWith("mutation QueueAddManyEnd")).length,
    ).toBe(batchCountAfterConversion);
    expect(graphql).toHaveBeenCalledWith(
      expect.stringContaining("mutation QueueAddAt"),
      expect.objectContaining({ mediaID: "extra-next", position: 1 }),
      expect.any(AbortSignal),
    );
  });

  it("converts a multi-page Play all run including track 201+ on first explicit edit", async () => {
    const { startPlayQueue } = await import("../lib/playQueue");
    const { dispatchPlayNextToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    const playAllIDs = Array.from({ length: 205 }, (_, i) => `pa-${i}`);

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.includes("libraryItems(")) {
        const offset = typeof vars.offset === "number" ? vars.offset : 0;
        const limit = typeof vars.limit === "number" ? vars.limit : 200;
        return {
          libraryItems: {
            total: playAllIDs.length,
            items: playAllIDs
              .slice(offset, offset + limit)
              .map((id) => ({ id, kind: "media", title: `Title ${id}`, mediaClass: "audio" })),
            facets: { groupings: [], decades: [], qualities: [], fields: [] },
            letters: [],
          },
        };
      }
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    await startPlayQueue({
      libraryID: "lib-a",
      state: {
        query: "",
        sort: "title",
        direction: "asc",
        watch: "",
        quality: "",
        minRating: 0,
        decade: 0,
        yearFrom: 0,
        yearTo: 0,
        groups: {},
      },
    });

    renderAudioAt("/watch/pa-0", { title: "Title pa-0" }, "pa-0");

    await act(async () => {
      const ok = await dispatchPlayNextToActivePlayer(
        { id: "pa-inserted", title: "Inserted", mediaClass: "audio" },
        "viewer-1",
      );
      expect(ok).toBe(true);
    });

    expect(loc.search).toBe("?playQueue=profile-a");
    expect(server.rows.slice(0, 3).map((r) => r.id)).toEqual(["pa-0", "pa-inserted", "pa-1"]);
    expect(server.rows.at(-1)?.id).toBe("pa-204");
    expect(server.rows).toHaveLength(206);
  });

  it("serializes delayed Add to queue across Next and rereads cleanly after partial import failure", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    const conversion = deferred<void>();
    let holdConvert = true;
    let partialBatchCount = 0;
    let failSecondChunk = false;

    const graphql = vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdConvert) await conversion.promise;
        partialBatchCount++;
        if (failSecondChunk && partialBatchCount === 2) {
          throw new Error("chunk 2 lost");
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    // 1. Delayed Add to queue (conversion) while user clicks Next: Next waits for conversion & reread.
    renderAudioAt(
      "/watch/s-1",
      {
        title: "One",
        queue: [
          { id: "s-1", title: "One", mediaClass: "audio" },
          { id: "s-2", title: "Two", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
      },
      "s-1",
    );

    let editDone = false;
    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "s-tail", title: "Tail", mediaClass: "audio" },
        "viewer-1",
      ).then((ok) => {
        editDone = true;
        return ok;
      });
    });

    await waitFor(() =>
      expect(
        graphql.mock.calls.some(([query]) => query.startsWith("mutation QueueAddManyEnd")),
      ).toBe(true),
    );
    // Trigger Next while conversion is still waiting on server response.
    act(() => {
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue?.();
    });
    await Promise.resolve();
    expect(editDone).toBe(false);
    expect(loc.pathname).toBe("/watch/s-1");

    await act(async () => {
      holdConvert = false;
      conversion.resolve();
      await editPromise;
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/s-2"));
    expect(loc.search).toBe("?playQueue=profile-a");
    expect(server.rows.map((r) => r.id)).toEqual(["s-1", "s-2", "s-tail"]);

    // 2. Partial import failure on >500 album commits batch 1 and syncs player to reread without replay.
    cleanup();
    server.seed([]);
    partialBatchCount = 0;
    failSecondChunk = true;
    const bigAlbum = Array.from({ length: 550 }, (_, i) => ({
      id: `p-${i}`,
      title: `P${i}`,
      mediaClass: "audio",
    }));
    renderAudioAt("/watch/p-0", { title: "P0", queue: bigAlbum, queueIdentity: "viewer-1" }, "p-0");

    await act(async () => {
      await expect(
        dispatchAddToQueueToActivePlayer(
          { id: "p-end", title: "End", mediaClass: "audio" },
          "viewer-1",
        ),
      ).rejects.toThrow("chunk 2 lost");
    });

    expect(partialBatchCount).toBe(2);
    expect(loc.search).toBe("?playQueue=profile-a");
    expect(server.rows).toHaveLength(500);
  });

  it("preserves timestamp params (?t=0) and suspends gapless handoff during pending catalog conversion", async () => {
    const { dispatchPlayNextToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let releaseWrite = () => {};
    let holdWrite = true;

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdWrite) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    renderAudioAt(
      "/watch/t-1?t=0",
      {
        title: "Track 1",
        queue: [
          { id: "t-1", title: "Track 1", mediaClass: "audio" },
          { id: "t-2", title: "Track 2", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
        startID: "start-t1",
      },
      "t-1",
    );

    expect(vi.mocked(usePlayer).mock.lastCall?.[2]).toBe(0);
    expect(vi.mocked(useGaplessAudio).mock.lastCall?.[0]?.waitForAdvance).toBe(false);

    let convertPromise!: Promise<boolean>;
    act(() => {
      convertPromise = dispatchPlayNextToActivePlayer(
        { id: "t-next", title: "Next", mediaClass: "audio" },
        "viewer-1",
      );
    });

    await waitFor(() =>
      expect(vi.mocked(useGaplessAudio).mock.lastCall?.[0]?.waitForAdvance).toBe(true),
    );
    expect(holdWrite).toBe(true);

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await convertPromise;
    });

    const params = new URLSearchParams(loc.search);
    expect(params.get("t")).toBe("0");
    expect(params.get("playQueue")).toBe("profile-a");
    expect(vi.mocked(usePlayer).mock.lastCall?.[2]).toBe(0);
    expect(vi.mocked(usePlayer).mock.lastCall?.[6]).toBe("start-t1");
  });

  it("does not deadlock when an edit arrives while an explicit Next queue read is in flight", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    server.seed(["q-1", "q-2"]);
    let holdAdvanceRead = false;
    let releaseAdvanceRead = () => {};
    let readCount = 0;

    const graphql = vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        readCount++;
        if (holdAdvanceRead && readCount === 2) {
          await new Promise<void>((resolve) => {
            releaseAdvanceRead = resolve;
          });
        }
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddAt")) {
        server.applyAdd(vars.mediaID as string, vars.position as number | undefined);
        return { queueAdd: { id: vars.mediaID } };
      }
      return {};
    });

    renderAudioAt("/watch/q-1?playQueue=profile-a", {}, "q-1");
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue).toBeTypeOf("function"),
    );

    // Start explicit Next whose queue read pauses in flight, then enqueue an edit mid-read.
    holdAdvanceRead = true;
    act(() => {
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue?.();
    });
    await waitFor(() => expect(readCount).toBe(2));

    let editSettled = false;
    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "q-3", title: "Track 3", mediaClass: "audio" },
        "viewer-1",
      ).then((ok) => {
        editSettled = true;
        return ok;
      });
    });

    await Promise.resolve();
    expect(editSettled).toBe(false);

    // Unblocking the advance read completes Next (q-1 -> q-2) and then unblocks q-3 without deadlocking.
    await act(async () => {
      holdAdvanceRead = false;
      releaseAdvanceRead();
      await editPromise;
    });

    expect(editSettled).toBe(true);
    await waitFor(() => expect(loc.pathname).toBe("/watch/q-2"));
    expect(server.rows.map((r) => r.id)).toEqual(["q-1", "q-2", "q-3"]);
    expect(graphql).toHaveBeenCalledWith(
      expect.stringContaining("mutation QueueAddAt"),
      expect.objectContaining({ mediaID: "q-3", expectedProfileID: "profile-a" }),
      expect.any(AbortSignal),
    );
  });

  it("places Play next after the newly playing track when queued behind an in-flight Next advance", async () => {
    const { dispatchPlayNextToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    server.seed(["q-1", "q-2", "q-4"]);
    let holdAdvanceRead = false;
    let releaseAdvanceRead = () => {};
    let readCount = 0;

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        readCount++;
        if (holdAdvanceRead && readCount === 2) {
          await new Promise<void>((resolve) => {
            releaseAdvanceRead = resolve;
          });
        }
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddAt")) {
        server.applyAdd(vars.mediaID as string, vars.position as number | undefined);
        return { queueAdd: { id: vars.mediaID } };
      }
      return {};
    });

    renderAudioAt("/watch/q-1?playQueue=profile-a", {}, "q-1");
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue).toBeTypeOf("function"),
    );

    holdAdvanceRead = true;
    act(() => {
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue?.();
    });
    await waitFor(() => expect(readCount).toBe(2));

    let playNextPromise!: Promise<boolean>;
    act(() => {
      playNextPromise = dispatchPlayNextToActivePlayer(
        { id: "q-3", title: "Track 3", mediaClass: "audio" },
        "viewer-1",
      );
    });

    await act(async () => {
      holdAdvanceRead = false;
      releaseAdvanceRead();
      await playNextPromise;
    });

    // q-3 must be placed after q-2 (new playing track), producing [q-1, q-2, q-3, q-4], NOT [q-1, q-3, q-2, q-4].
    await waitFor(() => expect(loc.pathname).toBe("/watch/q-2"));
    expect(server.rows.map((r) => r.id)).toEqual(["q-1", "q-2", "q-3", "q-4"]);
  });

  it("still advances a waiting Next even if a second edit arrives after conversion renders", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let holdFirstBatch = false;
    let releaseFirstBatch = () => {};
    let holdSecondWrite = false;
    let releaseSecondWrite = () => {};
    let addManyCount = 0;

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        addManyCount++;
        if (addManyCount === 1 && holdFirstBatch) {
          await new Promise<void>((resolve) => {
            releaseFirstBatch = resolve;
          });
        } else if (addManyCount > 1 && holdSecondWrite) {
          await new Promise<void>((resolve) => {
            releaseSecondWrite = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      if (query.startsWith("mutation QueueAddAt")) {
        if (holdSecondWrite) {
          await new Promise<void>((resolve) => {
            releaseSecondWrite = resolve;
          });
        }
        server.applyAdd(vars.mediaID as string, vars.position as number | undefined);
        return { queueAdd: { id: vars.mediaID } };
      }
      return {};
    });

    renderAudioAt(
      "/watch/s-1",
      {
        title: "One",
        queue: [
          { id: "s-1", title: "One", mediaClass: "audio" },
          { id: "s-2", title: "Two", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
      },
      "s-1",
    );

    holdFirstBatch = true;
    holdSecondWrite = true;
    let edit1!: Promise<boolean>;
    let edit2!: Promise<boolean>;
    act(() => {
      edit1 = dispatchAddToQueueToActivePlayer(
        { id: "s-3", title: "Three", mediaClass: "audio" },
        "viewer-1",
      );
      edit2 = dispatchAddToQueueToActivePlayer(
        { id: "s-4", title: "Four", mediaClass: "audio" },
        "viewer-1",
      );
    });
    await waitFor(() => expect(addManyCount).toBe(1));

    // User clicks Next (captures pre-conversion runCatalogAdvance).
    act(() => {
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue?.();
    });

    // Finish edit1 (conversion commits and renders ?playQueue=profile-a), while edit2 keeps
    // hasPendingQueueEdits() true across conversion's React commit!
    await act(async () => {
      holdFirstBatch = false;
      releaseFirstBatch();
      await edit1;
    });

    // React has now rendered ?playQueue=profile-a (clearing convertedProfileRef), while edit2 is still holding Next.
    expect(loc.search).toBe("?playQueue=profile-a");
    expect(loc.pathname).toBe("/watch/s-1");

    await act(async () => {
      holdSecondWrite = false;
      releaseSecondWrite();
      await edit2;
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/s-2"));
    expect(server.rows.map((r) => r.id)).toEqual(["s-1", "s-2", "s-3", "s-4"]);
  });

  it("keeps resumed Next alive if conversion route commits mid-read", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let holdEdit = false;
    let releaseEdit = () => {};
    let holdPostConvertRead = false;
    let releasePostConvertRead = () => {};
    let musicQueueReads = 0;

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        musicQueueReads++;
        if (holdPostConvertRead && musicQueueReads === 3) {
          await new Promise<void>((resolve) => {
            releasePostConvertRead = resolve;
          });
        }
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdEdit) {
          await new Promise<void>((resolve) => {
            releaseEdit = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    renderAudioAt(
      "/watch/c-1",
      {
        title: "One",
        queue: [
          { id: "c-1", title: "One", mediaClass: "audio" },
          { id: "c-2", title: "Two", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
      },
      "c-1",
    );

    holdEdit = true;
    holdPostConvertRead = true;
    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "c-3", title: "Three", mediaClass: "audio" },
        "viewer-1",
      );
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onNextInQueue?.();
    });

    // Release conversion without wrapping React commit yet, then commit and release post-convert read.
    await act(async () => {
      holdEdit = false;
      releaseEdit();
      await editPromise;
    });

    // Now flush post-conversion read after ?playQueue=profile-a route commit already ran cleanup.
    await act(async () => {
      holdPostConvertRead = false;
      releasePostConvertRead();
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/c-2"));
    expect(loc.search).toBe("?playQueue=profile-a");
  });

  it("does not convert video Play all sessions into the music Play Queue", async () => {
    const { startPlayQueue } = await import("../lib/playQueue");
    const { dispatchPlayNextToActivePlayer } = await import("../lib/watchQueue");
    const videoIDs = ["v-1", "v-2", "v-3"];
    const graphql = vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.includes("libraryItems(")) {
        const offset = typeof vars.offset === "number" ? vars.offset : 0;
        const limit = typeof vars.limit === "number" ? vars.limit : 200;
        return {
          libraryItems: {
            total: videoIDs.length,
            items: videoIDs
              .slice(offset, offset + limit)
              .map((id) => ({ id, kind: "media", title: `Film ${id}`, mediaClass: "video" })),
            facets: { groupings: [], decades: [], qualities: [], fields: [] },
            letters: [],
          },
        };
      }
      return {};
    });

    await startPlayQueue({
      libraryID: "lib-videos",
      state: {
        query: "",
        sort: "title",
        direction: "asc",
        watch: "",
        quality: "",
        minRating: 0,
        decade: 0,
        yearFrom: 0,
        yearTo: 0,
        groups: {},
      },
    });

    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({
        phase: "playing",
        mediaID: "v-1",
        info: { mediaClass: "video", streams: [], assets: {} } as never,
      }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={[
            { pathname: "/watch/v-1", state: { skipPrePlay: true, title: "Film v-1" } },
          ]}
        >
          <Routes>
            <Route
              path="/watch/*"
              element={
                <>
                  <PlayerPage />
                  <RouteProbe />
                </>
              }
            />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    await act(async () => {
      const handled = await dispatchPlayNextToActivePlayer(
        { id: "v-inserted", title: "Film Inserted", mediaClass: "video" },
        "viewer-1",
      );
      expect(handled).toBe(true);
    });

    expect(loc.search).toBe("");
    expect(graphql.mock.calls.some(([q]) => q.startsWith("mutation Queue"))).toBe(false);
  });

  it("advances from the last catalog track when it ends while conversion is in flight", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let holdWrite = true;
    let releaseWrite = () => {};

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdWrite) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({
        phase: "playing",
        mediaID: "last-1",
        info: { mediaClass: "audio", streams: [], assets: {} } as never,
      }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    render(
      <I18nProvider>
        <MemoryRouter
          initialEntries={[
            {
              pathname: "/watch/last-1",
              state: {
                skipPrePlay: true,
                title: "Last Track",
                queue: [{ id: "last-1", title: "Last Track", mediaClass: "audio" }],
                queueIdentity: "viewer-1",
              },
            },
          ]}
        >
          <Routes>
            <Route
              path="/watch/*"
              element={
                <>
                  <PlayerPage />
                  <RouteProbe />
                </>
              }
            />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "added-b", title: "Added B", mediaClass: "audio" },
        "viewer-1",
      );
    });

    // Track ends while conversion is still pending on a single-track/last-track catalog session.
    const renderedVideo = document.querySelector("video");
    expect(renderedVideo).not.toBeNull();
    act(() => {
      renderedVideo?.dispatchEvent(new Event("ended"));
    });
    expect(loc.pathname).toBe("/watch/last-1");

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await editPromise;
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/added-b"));
    expect(loc.search).toBe("?playQueue=profile-a");
  });

  it("advances on repeat-all when a single-track catalog ends while conversion is in flight", async () => {
    const { DEFAULT_PLAY_MODES, writePlayModes } = await import("../player/nowPlaying");
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let holdWrite = true;
    let releaseWrite = () => {};
    const restart = vi.fn();

    writePlayModes({ ...DEFAULT_PLAY_MODES, repeat: "all" });
    try {
      vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
        const vars = (variables ?? {}) as Record<string, unknown>;
        if (query.startsWith("query MusicQueueMedia")) {
          return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
        }
        if (query.startsWith("query MusicQueue")) {
          return server.snapshot(
            typeof vars.offset === "number" ? vars.offset : 0,
            typeof vars.limit === "number" ? vars.limit : 200,
          );
        }
        if (query.startsWith("mutation QueueAddManyEnd")) {
          if (holdWrite) {
            await new Promise<void>((resolve) => {
              releaseWrite = resolve;
            });
          }
          server.applyMany(vars.mediaIDs as string[]);
          return {
            queueAddMany: {
              currentEntryID: server.snapshot().playQueue.currentEntryID,
              entries: [],
            },
          };
        }
        return {};
      });

      vi.mocked(usePlayer).mockReturnValue({
        videoRef: { current: null },
        hlsRef: { current: null },
        state: playerState({
          phase: "playing",
          mediaID: "solo-1",
          info: { mediaClass: "audio", streams: [], assets: {} } as never,
        }),
        retry: vi.fn(),
        restart,
        switchToHls: vi.fn(() => false as const),
        adjustment: DEFAULT_ADJUSTMENT,
        adjust: vi.fn(),
      });
      render(
        <I18nProvider>
          <MemoryRouter
            initialEntries={[
              {
                pathname: "/watch/solo-1",
                state: {
                  skipPrePlay: true,
                  title: "Solo Track",
                  queue: [{ id: "solo-1", title: "Solo Track", mediaClass: "audio" }],
                  queueIdentity: "viewer-1",
                },
              },
            ]}
          >
            <Routes>
              <Route
                path="/watch/*"
                element={
                  <>
                    <PlayerPage />
                    <RouteProbe />
                  </>
                }
              />
            </Routes>
          </MemoryRouter>
        </I18nProvider>,
      );

      let editPromise!: Promise<boolean>;
      act(() => {
        editPromise = dispatchAddToQueueToActivePlayer(
          { id: "solo-2", title: "Added Track", mediaClass: "audio" },
          "viewer-1",
        );
      });

      const renderedVideo = document.querySelector("video");
      expect(renderedVideo).not.toBeNull();
      act(() => {
        renderedVideo?.dispatchEvent(new Event("ended"));
      });
      expect(restart).not.toHaveBeenCalled();

      await act(async () => {
        holdWrite = false;
        releaseWrite();
        await editPromise;
      });

      await waitFor(() => expect(loc.pathname).toBe("/watch/solo-2"));
      expect(loc.search).toBe("?playQueue=profile-a");
    } finally {
      writePlayModes(DEFAULT_PLAY_MODES);
    }
  });

  it("preserves detail-page selected version across catalog conversion and lets explicit Play queue beat pending ended", async () => {
    const { dispatchAddToQueueToActivePlayer, dispatchPlayNextToActivePlayer } = await import(
      "../lib/watchQueue"
    );
    const server = createServerQueueHarness();
    let holdWrite = false;
    let releaseWrite = () => {};

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      if (query.startsWith("mutation QueueAddAt")) {
        if (holdWrite) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
        server.applyAdd(vars.mediaID as string, vars.position as number | undefined);
        return { queueAdd: { id: vars.mediaID } };
      }
      return {};
    });

    // 1. Detail page selected version v-sent is kept across conversion when storage cannot save it.
    renderAudioAt(
      "/watch/ver-1",
      {
        title: "Versioned Track",
        queue: [
          { id: "ver-1", title: "Versioned Track", mediaClass: "audio" },
          { id: "ver-2", title: "Track Two", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
        tracks: { mediaID: "ver-1", versionID: "v-sent" },
        startID: "start-v",
      },
      "ver-1",
    );
    expect(vi.mocked(usePlayer).mock.lastCall?.[4]).toBe("v-sent");

    await act(async () => {
      await dispatchPlayNextToActivePlayer(
        { id: "ver-next", title: "Next", mediaClass: "audio" },
        "viewer-1",
      );
    });
    expect(loc.search).toBe("?playQueue=profile-a");
    expect(vi.mocked(usePlayer).mock.lastCall?.[4]).toBe("v-sent");

    // 2. Explicit "Play queue" clicked while an edit is pending is not overridden by track end.
    cleanup();
    server.seed(["a", "b", "c"]);
    holdWrite = true;
    renderAudioAt("/watch/b?playQueue=profile-a", {}, "b");
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onPlayMusicQueue).toBeTypeOf(
        "function",
      ),
    );

    const renderedVideo = document.querySelector("video");
    expect(renderedVideo).not.toBeNull();

    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "d", title: "D", mediaClass: "audio" },
        "viewer-1",
      );
    });

    act(() => {
      vi.mocked(PlayerTransport).mock.lastCall?.[0]?.onPlayMusicQueue?.();
      renderedVideo?.dispatchEvent(new Event("ended"));
    });
    expect(loc.pathname).toBe("/watch/b");

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await editPromise;
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/a"));
  });

  it("coordinates an Up Next pick behind pending catalog conversion so added tracks stay in the active queue", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let holdWrite = true;
    let releaseWrite = () => {};

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdWrite) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    renderAudioAt(
      "/watch/pick-a",
      {
        title: "Track A",
        queue: [
          { id: "pick-a", title: "Track A", mediaClass: "audio" },
          { id: "pick-b", title: "Track B", mediaClass: "audio" },
        ],
        queueIdentity: "viewer-1",
      },
      "pick-a",
    );

    let editPromise!: Promise<boolean>;
    act(() => {
      editPromise = dispatchAddToQueueToActivePlayer(
        { id: "pick-added", title: "Track Added", mediaClass: "audio" },
        "viewer-1",
      );
    });

    fireEvent.click(screen.getByRole("button", { name: "Play Track B" }));
    expect(loc.pathname).toBe("/watch/pick-a");

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await editPromise;
    });

    await waitFor(() => expect(loc.pathname).toBe("/watch/pick-b"));
    expect(loc.search).toBe("?playQueue=profile-a");
    expect(server.rows.map((r) => r.id)).toEqual(["pick-a", "pick-b", "pick-added"]);
  });

  it("uses live docked/expanded mode in onConverted when dock state toggles mid-conversion", async () => {
    const { dispatchAddToQueueToActivePlayer } = await import("../lib/watchQueue");
    const server = createServerQueueHarness();
    let releaseWrite = () => {};
    let holdWrite = true;

    vi.spyOn(api, "graphql").mockImplementation(async (query, variables) => {
      const vars = (variables ?? {}) as Record<string, unknown>;
      if (query.startsWith("query MusicQueueMedia")) {
        return { currentSession: { profileID: "profile-a", revealed: true }, media: null };
      }
      if (query.startsWith("query MusicQueue")) {
        return server.snapshot(
          typeof vars.offset === "number" ? vars.offset : 0,
          typeof vars.limit === "number" ? vars.limit : 200,
        );
      }
      if (query.startsWith("mutation QueueAddManyEnd")) {
        if (holdWrite) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
        server.applyMany(vars.mediaIDs as string[]);
        return {
          queueAddMany: { currentEntryID: server.snapshot().playQueue.currentEntryID, entries: [] },
        };
      }
      return {};
    });

    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({
        phase: "playing",
        mediaID: "dock-a",
        info: { mediaClass: "audio", streams: [], assets: {} } as never,
      }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });

    const entry = {
      mediaId: "dock-a",
      search: "",
      state: {
        skipPrePlay: true,
        title: "Track A",
        queue: [{ id: "dock-a", title: "Track A", mediaClass: "audio" }],
        queueIdentity: "viewer-1",
      },
    };
    const onAdvanceDocked = vi.fn();
    const onAudioChange = vi.fn();
    const onStop = vi.fn();

    // 1. Start conversion undocked -> dock while conversion is in flight -> calls onAdvanceDocked, keeps current browse URL.
    const view = render(
      <I18nProvider>
        <MemoryRouter initialEntries={["/library"]}>
          <HostedPlayer
            entry={entry}
            docked={false}
            onAudioChange={onAudioChange}
            onAdvanceDocked={onAdvanceDocked}
            onStop={onStop}
          />
          <RouteProbe />
        </MemoryRouter>
      </I18nProvider>,
    );

    let edit1!: Promise<boolean>;
    act(() => {
      edit1 = dispatchAddToQueueToActivePlayer(
        { id: "dock-added", title: "Track Added", mediaClass: "audio" },
        "viewer-1",
      );
    });

    // User leaves /watch into mini-player (docked becomes true) while QueueAddManyEnd is pending.
    view.rerender(
      <I18nProvider>
        <MemoryRouter initialEntries={["/library"]}>
          <HostedPlayer
            entry={entry}
            docked={true}
            onAudioChange={onAudioChange}
            onAdvanceDocked={onAdvanceDocked}
            onStop={onStop}
          />
          <RouteProbe />
        </MemoryRouter>
      </I18nProvider>,
    );

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await edit1;
    });

    expect(onAdvanceDocked).toHaveBeenCalledWith({
      mediaId: "dock-a",
      state: { selectPartyTitle: false },
      search: "?playQueue=profile-a",
    });
    expect(loc.pathname).toBe("/library");
    view.unmount();

    // 2. Start conversion docked -> expand to full watch page while conversion is in flight -> navigates instead of onAdvanceDocked.
    server.seed([]);
    onAdvanceDocked.mockClear();
    holdWrite = true;
    const expandView = render(
      <I18nProvider>
        <MemoryRouter initialEntries={["/watch/dock-a"]}>
          <HostedPlayer
            entry={entry}
            docked={true}
            onAudioChange={onAudioChange}
            onAdvanceDocked={onAdvanceDocked}
            onStop={onStop}
          />
          <RouteProbe />
        </MemoryRouter>
      </I18nProvider>,
    );

    let edit2!: Promise<boolean>;
    act(() => {
      edit2 = dispatchAddToQueueToActivePlayer(
        { id: "dock-added-2", title: "Track Added 2", mediaClass: "audio" },
        "viewer-1",
      );
    });

    expandView.rerender(
      <I18nProvider>
        <MemoryRouter initialEntries={["/watch/dock-a"]}>
          <HostedPlayer
            entry={entry}
            docked={false}
            onAudioChange={onAudioChange}
            onAdvanceDocked={onAdvanceDocked}
            onStop={onStop}
          />
          <RouteProbe />
        </MemoryRouter>
      </I18nProvider>,
    );

    await act(async () => {
      holdWrite = false;
      releaseWrite();
      await edit2;
    });

    expect(onAdvanceDocked).not.toHaveBeenCalled();
    expect(loc.pathname).toBe("/watch/dock-a");
    expect(loc.search).toBe("?playQueue=profile-a");
    expandView.unmount();
  });
});

describe("PlayerPage identity-bound navState title (CORE-0975)", () => {
  beforeEach(() => {
    viewer.revealed = false;
    viewer.profileID = "profile-b";
    viewer.identity = "viewer-2";
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
    vi.mocked(setClientPref).mockReset().mockResolvedValue({ key: "" });
  });

  afterEach(() => {
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.restoreAllMocks();
  });

  it("ignores a previous identity's location.state title after a profile switch", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Current Profile Title",
      favorited: false,
      credits: [],
    });
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Previous Profile Title", titleIdentity: "viewer-1" },
    );

    await waitFor(() => expect(fetchMedia).toHaveBeenCalled());
    await waitFor(() =>
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Current Profile Title"),
    );
    expect(document.body.textContent).not.toContain("Previous Profile Title");
    expect(document.title).not.toContain("Previous Profile Title");
  });

  it("ignores an unbound location.state title written without a viewer identity", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Current Profile Title",
      favorited: false,
      credits: [],
    });
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Unbound Stale Title" },
    );

    await waitFor(() => expect(fetchMedia).toHaveBeenCalled());
    await waitFor(() =>
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Current Profile Title"),
    );
    expect(document.body.textContent).not.toContain("Unbound Stale Title");
  });

  it("drops a docked player's navState title immediately after relock before playback-info refuses", async () => {
    vi.mocked(fetchMedia).mockReturnValue(new Promise(() => undefined));
    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({
        phase: "loading",
        info: { mediaClass: "audio" } as PlayerState["info"],
      }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    render(
      <I18nProvider>
        <MemoryRouter initialEntries={["/"]}>
          <HostedPlayer
            entry={{
              mediaId: "media-alpha",
              state: {
                skipPrePlay: true,
                title: "Previous Identity Title",
                titleIdentity: "viewer-1",
              },
              search: "",
            }}
            docked={true}
            onAudioChange={vi.fn()}
            onAdvanceDocked={vi.fn()}
            onStop={vi.fn()}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(screen.getByRole("region", { name: "Now playing" })).not.toHaveTextContent(
      "Previous Identity Title",
    );
    expect(document.body.textContent).not.toContain("Previous Identity Title");
  });

  it("uses location.state title when written under the current viewer identity", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Bare Title",
      favorited: false,
      credits: [],
    });
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
      { title: "Show · Episode 1", titleIdentity: "viewer-2" },
    );

    await waitFor(() =>
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Show · Episode 1"),
    );
  });
});

describe("PlayerPage video click-to-play/pause", () => {
  afterEach(() => {
    resetWatchPartyForTest();
    window.sessionStorage.clear();
    vi.restoreAllMocks();
    vi.mocked(calibrateWatchPartyClock).mockRejectedValue(new Error("not on the home network"));
    vi.mocked(acceptWatchParty).mockReset();
  });

  function stubVideoPlayback(video: HTMLVideoElement, initialPaused = true) {
    let paused = initialPaused;
    Object.defineProperty(video, "paused", { configurable: true, get: () => paused });
    const play = vi.spyOn(video, "play").mockImplementation(async () => {
      paused = false;
      fireEvent.play(video);
    });
    const pause = vi.spyOn(video, "pause").mockImplementation(() => {
      paused = true;
      fireEvent.pause(video);
    });
    return { play, pause, isPaused: () => paused };
  }

  it("toggles play and pause when clicking the video element", () => {
    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    const { play, pause, isPaused } = stubVideoPlayback(video, true);

    fireEvent.click(video);
    expect(play).toHaveBeenCalledOnce();
    expect(isPaused()).toBe(false);

    fireEvent.click(video);
    expect(pause).toHaveBeenCalledOnce();
    expect(isPaused()).toBe(true);
  });

  it("ignores touch taps on video so stage touch gestures and tap-to-reveal stay intact", () => {
    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    const { play, pause } = stubVideoPlayback(video, false);

    const down = new MouseEvent("pointerdown", { bubbles: true, cancelable: true });
    Object.defineProperty(down, "pointerType", { value: "touch" });
    fireEvent(video, down);
    const up = new MouseEvent("pointerup", { bubbles: true, cancelable: true });
    Object.defineProperty(up, "pointerType", { value: "touch" });
    fireEvent(video, up);
    fireEvent.click(video);

    expect(play).not.toHaveBeenCalled();
    expect(pause).not.toHaveBeenCalled();

    // A subsequent mouse click still toggles normally.
    const mouseDown = new MouseEvent("pointerdown", { bubbles: true, cancelable: true });
    Object.defineProperty(mouseDown, "pointerType", { value: "mouse" });
    fireEvent(video, mouseDown);
    fireEvent.click(video);
    expect(pause).toHaveBeenCalledOnce();
  });

  it("does not toggle play/pause when clicking video while a panel or menu is open, or on audio stage", () => {
    const view = renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    const { play, pause } = stubVideoPlayback(video, false);

    // Open Watch Party panel -> clicking video stays ignored.
    fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
    fireEvent.click(video);
    expect(pause).not.toHaveBeenCalled();

    // Close Watch Party panel -> clicking video works again.
    fireEvent.click(screen.getByRole("button", { name: "Watch Party" }));
    fireEvent.click(video);
    expect(pause).toHaveBeenCalledOnce();

    // A menu/dialog dismissed during pointerdown must not also toggle playback on click.
    const menu = document.createElement("div");
    menu.setAttribute("role", "dialog");
    document.body.append(menu);
    const down = new MouseEvent("pointerdown", { bubbles: true, cancelable: true });
    Object.defineProperty(down, "pointerType", { value: "mouse" });
    fireEvent(video, down);
    menu.remove();
    fireEvent.click(video);
    expect(play).not.toHaveBeenCalled();

    view.unmount();

    // Audio stage does not treat background clicks as video play/pause.
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "audio" } as PlayerState["info"] }),
    );
    const audioVideo = stageVideo();
    const audioPlayback = stubVideoPlayback(audioVideo, false);
    fireEvent.click(audioVideo);
    expect(audioPlayback.pause).not.toHaveBeenCalled();
  });

  it("does not toggle play/pause on video click when locked as a Watch Party follower", async () => {
    const stream = vi.spyOn(api, "subscribeEvents").mockReturnValue(() => {});
    vi.mocked(calibrateWatchPartyClock).mockResolvedValueOnce({ offsetMS: 0, roundTripMS: 1 });
    vi.mocked(acceptWatchParty).mockImplementationOnce(async () => ({
      partyID: "p-follow",
      item: "media-alpha",
      positionMS: 1000,
      presentAtMS: Date.now(),
    }));
    await joinWatchParty("p-follow", { lead: true });
    stream.mock.lastCall?.[0](
      new MessageEvent("group.sync", {
        data: JSON.stringify({
          payload: {
            groupID: "p-follow",
            signal: "roster",
            item: "media-alpha",
            positionMS: 1000,
            presentAtMS: Date.now(),
            paused: false,
            lead: true,
          },
        }),
      }),
    );

    renderPlayer(playerState({ phase: "playing" }));
    const video = presentFirstFrame();
    const { play, pause } = stubVideoPlayback(video, false);

    fireEvent.click(video);
    expect(play).not.toHaveBeenCalled();
    expect(pause).not.toHaveBeenCalled();
  });
});

describe("PlayerPage standalone movie queue suppression and skip interval persistence", () => {
  beforeEach(() => {
    window.localStorage.clear();
    viewer.revealed = true;
    viewer.profileID = "profile-a";
    viewer.identity = "viewer-1";
    vi.mocked(usePlayer).mockReset();
    vi.mocked(PlayerTransport).mockClear();
    vi.mocked(fetchMedia).mockReset().mockResolvedValue(null);
    vi.mocked(fetchClientPrefs).mockReset().mockResolvedValue([]);
    vi.mocked(setClientPref).mockReset().mockResolvedValue({ key: "" });
  });

  afterEach(() => {
    window.localStorage.clear();
    vi.restoreAllMocks();
  });

  it("drops unrelated shelf items from Next/upNext when playing a standalone movie", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Musk",
      mediaClass: "video",
      favorited: false,
      credits: [],
    });
    const shelfQueue = [
      { id: "media-alpha", title: "Musk", mediaClass: "video" },
      { id: "media-ep1", title: "TV Episode 1", mediaClass: "video" },
    ];
    renderPlayer(
      playerState({
        mediaID: "media-alpha",
        phase: "playing",
        info: {
          mediaClass: "video",
          next: {
            mediaID: "media-ep1",
            title: "TV Episode 1",
            mediaClass: "video",
            streams: [{ kind: "direct-play", url: "/api/media/ep1" }],
          },
        } as PlayerState["info"],
      }),
      {
        title: "Musk",
        queue: shelfQueue,
        queueIdentity: "viewer-1",
        queueScope: "shelf",
      },
    );

    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[3]).toBe(""));
    const props = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(props?.onNextInQueue).toBeUndefined();
    expect(props?.onPreviousInQueue).toBeUndefined();
    expect(props?.nextTitle).toBeUndefined();
  });

  it("keeps explicit playlist/collection queues and TV episodes advancing to Next", async () => {
    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Musk",
      mediaClass: "video",
      favorited: false,
      credits: [],
    });
    const explicit = renderPlayer(
      playerState({
        mediaID: "media-alpha",
        phase: "playing",
        info: { mediaClass: "video" } as PlayerState["info"],
      }),
      {
        title: "Musk",
        queue: [
          { id: "media-alpha", title: "Musk", mediaClass: "video" },
          { id: "media-next", title: "Second Film", mediaClass: "video" },
        ],
        queueIdentity: "viewer-1",
        explicitQueue: true,
      },
    );

    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.nextTitle).toBe("Second Film"),
    );
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue).toBeTypeOf("function");
    explicit.unmount();

    vi.mocked(fetchMedia).mockResolvedValue({
      id: "media-alpha",
      title: "Episode 1",
      mediaClass: "video",
      favorited: false,
      credits: [
        {
          entityID: "series-1",
          title: "Show One",
          kind: "series",
          archetype: "container",
          relation: "episode",
        },
      ],
    });
    renderPlayer(
      playerState({
        mediaID: "media-alpha",
        phase: "playing",
        info: { mediaClass: "video" } as PlayerState["info"],
      }),
      {
        title: "Episode 1",
        queue: [
          { id: "media-alpha", title: "Episode 1", mediaClass: "video" },
          { id: "media-ep2", title: "Episode 2", mediaClass: "video" },
        ],
        queueIdentity: "viewer-1",
        queueScope: "shelf",
      },
    );

    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.nextTitle).toBe("Episode 2"),
    );
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue).toBeTypeOf("function");
  });

  it("persists skip interval selections to localStorage per profile and Core clientPrefs across reloads", async () => {
    const view = renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
    );
    await act(async () => {
      vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSkipBackChange?.("30");
      vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onSkipForwardChange?.("45");
    });

    expect(setClientPref).toHaveBeenCalledWith("playback.skip-back", "30");
    expect(setClientPref).toHaveBeenCalledWith("playback.skip-forward", "45");
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]).toMatchObject({
      skipBack: 30,
      skipForward: 45,
    });

    view.unmount();

    // Reload with empty server clientPrefs still restores from per-profile localStorage.
    renderPlayer(
      playerState({ phase: "playing", info: { mediaClass: "video" } as PlayerState["info"] }),
    );
    await waitFor(() =>
      expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]).toMatchObject({
        skipBack: 30,
        skipForward: 45,
      }),
    );
  });
});

describe("PlayerPage always-skip tracks", () => {
  const albumQueue = [
    { id: "media-t1", title: "Track 1", mediaClass: "audio" },
    { id: "media-t2", title: "Track 2", mediaClass: "audio" },
    { id: "media-t3", title: "Track 3", mediaClass: "audio" },
    { id: "media-t4", title: "Track 4", mediaClass: "audio" },
  ];

  function setupAudioRender(
    initialID: string,
    skipped: string[],
    repeat: "off" | "all" | "one" = "off",
    extraState?: Record<string, unknown>,
  ) {
    window.localStorage.setItem(
      "beamfall.player.alwaysSkipTracks.viewer-1",
      JSON.stringify(skipped),
    );
    window.localStorage.setItem(
      "beamfall.player.playModes",
      JSON.stringify({ shuffle: false, repeat, seed: 1, anchor: "" }),
    );
    vi.mocked(fetchClientPrefs).mockResolvedValue(
      skipped.length > 0
        ? [{ key: "player.alwaysSkipTracks", value: JSON.stringify(skipped) }]
        : [],
    );
    vi.mocked(setClientPref).mockResolvedValue({ key: "player.alwaysSkipTracks" });
    vi.mocked(PlayerTransport).mockClear();

    const activeState: Record<string, PlayerState> = {};
    for (const item of albumQueue) {
      activeState[item.id] = playerState({
        phase: "playing",
        mediaID: item.id,
        stream: { kind: "direct", url: `/media/${item.id}.flac` },
        info: {
          mediaID: item.id,
          mediaClass: "audio",
          streams: [{ kind: "direct", url: `/media/${item.id}.flac` }],
          playerSpec: {
            skip: { back: 10, forward: 10 },
            inputs: {},
          },
        } as unknown as PlayerState["info"],
      });
    }

    const sharedVideoRef = { current: null as HTMLVideoElement | null };
    vi.mocked(usePlayer).mockImplementation((id) => ({
      videoRef: sharedVideoRef,
      hlsRef: { current: null },
      state: activeState[id] ?? activeState[initialID]!,
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjust: vi.fn(),
      adjustment: DEFAULT_ADJUSTMENT,
    }));

    return render(
      <I18nProvider initialLocale="en">
        <MemoryRouter
          initialEntries={[
            {
              pathname: `/watch/${initialID}`,
              state: {
                skipPrePlay: true,
                title: albumQueue.find((i) => i.id === initialID)?.title ?? "",
                titleIdentity: "viewer-1",
                queue: albumQueue,
                queueIdentity: "viewer-1",
                explicitQueue: true,
                ...extraState,
              },
            },
          ]}
        >
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  afterEach(() => {
    cleanup();
    clearViewerCache();
    window.localStorage.clear();
    vi.mocked(fetchClientPrefs).mockResolvedValue([]);
    vi.restoreAllMocks();
  });

  it("skips consecutive marked tracks on Next, Previous, and track end, and filters UP NEXT glance", async () => {
    setupAudioRender("media-t1", ["media-t2", "media-t3"]);

    // Inline UP NEXT glance skips Track 2 and Track 3, showing Track 4 directly.
    const upNext = await screen.findByRole("region", { name: "Up next" });
    expect(
      within(upNext)
        .getAllByRole("listitem")
        .map((el) => el.textContent),
    ).toEqual(["Track 4"]);

    const transport = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(transport?.nextTitle).toBe("Track 4");

    // Advancing on Next jumps straight to Track 4.
    act(() => transport?.onNextInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t4"));

    // Previous from Track 4 jumps back over Track 3 & Track 2 to Track 1.
    const transportOn4 = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(transportOn4?.previousTitle).toBe("Track 1");
    act(() => transportOn4?.onPreviousInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t1"));

    // Ended on Track 1 also advances straight to Track 4.
    const video = document.querySelector("video");
    expect(video).not.toBeNull();
    act(() => {
      if (video) fireEvent.ended(video);
    });
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t4"));
  });

  it("wraps around under repeat-all and skips marked tracks on album queue start", async () => {
    // Starting on Track 1 when Track 1 is marked skip immediately starts on Track 2.
    setupAudioRender("media-t1", ["media-t1", "media-t4"], "all");
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t2"));

    // From Track 3 under repeat-all, Next wraps past Track 4 and Track 1 straight to Track 2.
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t3"));
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onNextInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t2"));
  });

  it("plays a skipped track on demand from UpNextDrawer and advances immediately when marking the playing track", async () => {
    setupAudioRender("media-t1", ["media-t2"]);

    // Open Playlist drawer.
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onUpNextToggle?.());
    const drawer = await screen.findByRole("complementary", { name: "Playlist" });

    // Clicking skipped Track 2 in the drawer plays it on demand.
    fireEvent.click(within(drawer).getByRole("button", { name: "Track 2" }));
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t2"));

    // Marking the currently playing track (Track 1 in a fresh step) as Always skip immediately advances.
    fireEvent.click(within(drawer).getByRole("button", { name: "Track 1" }));
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t1"));

    fireEvent.click(within(drawer).getByRole("button", { name: "Always skip Track 1" }));
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t3"));
  });

  it("gates useGaplessAudio on playback.gapless and persists changes from PlayerTransport", async () => {
    vi.mocked(useGaplessAudio).mockClear();
    setupAudioRender("media-t1", []);

    await waitFor(() => {
      expect(vi.mocked(useGaplessAudio).mock.lastCall?.[0]?.enabled).toBe(true);
    });
    const transport = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(transport?.gaplessPlayback).toBe(true);

    act(() => transport?.onGaplessPlaybackChange?.(false));
    await waitFor(() => {
      expect(setClientPref).toHaveBeenCalledWith("playback.gapless", "off");
      expect(vi.mocked(useGaplessAudio).mock.lastCall?.[0]?.enabled).toBe(false);
    });
    expect(vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.gaplessPlayback).toBe(false);
  });

  it("disables useGaplessAudio while trimSilence is active with a silence map", async () => {
    vi.mocked(useGaplessAudio).mockClear();
    setupAudioRender("media-t1", []);
    vi.mocked(fetchClientPrefs).mockResolvedValue([{ key: "playback.trim-silence", value: "on" }]);
    const baseUsePlayer = vi.mocked(usePlayer).getMockImplementation()!;
    vi.mocked(usePlayer).mockImplementation((id, ...rest) => {
      const result = baseUsePlayer(id, ...rest);
      return {
        ...result,
        state: {
          ...result.state,
          info: result.state.info
            ? ({
                ...result.state.info,
                assets: { silenceMap: "/silence-t1.json" },
              } as PlayerState["info"])
            : null,
        },
      };
    });

    // Re-render to pick up the updated mocks.
    cleanup();
    const view = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter
          initialEntries={[
            {
              pathname: "/watch/media-t1",
              state: {
                skipPrePlay: true,
                title: "Track 1",
                titleIdentity: "viewer-1",
                queue: albumQueue,
                queueIdentity: "viewer-1",
                explicitQueue: true,
              },
            },
          ]}
        >
          <Routes>
            <Route path="/watch/*" element={<PlayerPage />} />
          </Routes>
        </MemoryRouter>
      </I18nProvider>,
    );

    await waitFor(() => {
      expect(vi.mocked(useGaplessAudio).mock.lastCall?.[0]?.enabled).toBe(false);
    });
    view.unmount();
  });

  it("restarts the current music track to 0:00 on Previous when elapsed > 3s, and steps back when <= 3s", async () => {
    setupAudioRender("media-t2", []);
    const video = document.querySelector("video") as HTMLVideoElement;
    expect(video).not.toBeNull();
    Object.defineProperty(video, "currentTime", { configurable: true, writable: true, value: 8 });

    const transport = vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0];
    expect(transport?.onPreviousInQueue).toBeTypeOf("function");

    // > 3s on <video>: restarts current track to 0:00 without navigating.
    act(() => transport?.onPreviousInQueue?.());
    expect(video.currentTime).toBe(0);
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t2");

    // > 3s via gapless heardTime while shadow <video> is at 0s: seeks gapless to 0:00.
    vi.mocked(isGaplessPlaying).mockImplementation((_v, id) => id === "media-t2");
    vi.mocked(heardTime).mockImplementation(() => 12);
    vi.mocked(seekGapless).mockImplementation(() => true);
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onPreviousInQueue?.());
    expect(seekGapless).toHaveBeenCalledWith(video, "media-t2", 0);
    expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t2");

    // <= 3s: steps back to previous track.
    vi.mocked(isGaplessPlaying).mockReturnValue(false);
    video.currentTime = 2.5;
    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0]?.onPreviousInQueue?.());
    await waitFor(() => expect(vi.mocked(usePlayer).mock.calls.at(-1)?.[0]).toBe("media-t1"));
  });

  it("suppresses idle chrome auto-hide and dimming when look.chromeBehavior is always-visible", () => {
    vi.useFakeTimers();
    try {
      window.localStorage.setItem(
        "beamfall.player.look.music",
        JSON.stringify({ chromeBehavior: "always-visible" }),
      );
      setupAudioRender("media-t1", []);
      const video = document.querySelector("video") as HTMLVideoElement;
      Object.defineProperty(video, "paused", { configurable: true, get: () => false });
      act(() => {
        video.dispatchEvent(new Event("play"));
        vi.advanceTimersByTime(5000);
      });
      const stage = document.querySelector(".bf-player-stage");
      expect(stage).not.toBeNull();
      expect(stage?.className).not.toContain("is-chrome-dim");
      expect(stage?.className).not.toContain("is-chrome-hidden");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("a player inside another page (CORE-4977)", () => {
  it("is a region that leaves the page's heading, title and address alone", async () => {
    vi.mocked(usePlayer).mockReturnValue({
      videoRef: { current: null },
      hlsRef: { current: null },
      state: playerState({ phase: "playing" }),
      retry: vi.fn(),
      restart: vi.fn(),
      switchToHls: vi.fn(() => false as const),
      adjustment: DEFAULT_ADJUSTMENT,
      adjust: vi.fn(),
    });
    document.title = "Training";
    const readParty = vi.mocked(useWatchPartyState).getMockImplementation();
    onTestFinished(() => {
      vi.mocked(useWatchPartyState).mockImplementation(readParty ?? getWatchParty);
    });
    vi.mocked(useWatchPartyState).mockImplementation(() => ({
      ...getWatchParty(),
      notice: "ended",
      noticeName: "Den",
    }));
    const onStop = vi.fn();
    const onAdvanceDocked = vi.fn();
    let pathname = "";
    function Where() {
      pathname = useLocation().pathname;
      return null;
    }
    render(
      <I18nProvider>
        <MemoryRouter initialEntries={["/n/training/all"]}>
          <HostedPlayer
            entry={{
              mediaId: "media-alpha",
              search: "",
              state: {
                skipPrePlay: true,
                queue: [
                  { id: "media-alpha", title: "Alpha", mediaClass: "video" },
                  { id: "media-next", title: "After", mediaClass: "video" },
                ],
                queueIdentity: "viewer-1",
              },
            }}
            docked={false}
            inline
            onAudioChange={vi.fn()}
            onAdvanceDocked={onAdvanceDocked}
            onStop={onStop}
          />
          <Where />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("region")).toHaveClass("bf-inline-player");
    // The player's keys work from the stage, which its buttons cannot stand in for.
    expect(screen.getByRole("group", { name: "Player" })).toHaveAttribute("tabindex", "0");
    // A party's notices belong to the player that is in it.
    expect(document.querySelector("[data-party-notice]")).toBeNull();
    expect(screen.queryByRole("main")).toBeNull();
    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    expect(document.title).toBe("Training");
    expect(pathname).toBe("/n/training/all");

    act(() => vi.mocked(PlayerTransport).mock.calls.at(-1)?.[0].onNextInQueue?.());
    expect(onAdvanceDocked).toHaveBeenCalledWith(
      expect.objectContaining({ mediaId: "media-next" }),
    );
    expect(pathname).toBe("/n/training/all");
  });
});

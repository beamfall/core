import "@testing-library/jest-dom/vitest";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { expectNoAxeViolations } from "@/test/axe";
import { fakeCast, installCast, uninstallCast } from "../player/cast/castFake";
import { resetCastSdkForTests } from "../player/cast/castSdk";
import { resetCastContextForTests } from "../player/cast/useCast";
import { GuestLinkPage } from "./GuestLinkPage";
import { GUEST_HEARTBEAT_MS } from "./useGuestPlace";

// feature:casting

const LINK = "link-token";
const CREDENTIAL = "guest-credential";
const STORAGE_KEY = `beamfall.guestLink.${LINK}`;

const episode = (n: number, group: string) => ({
  mediaID: `m-${n}`,
  title: `Part ${n}`,
  group,
  ordinal: n,
  durationSeconds: 60 * n,
  mediaClass: "video",
});

const film = {
  title: "Sample Film",
  kind: "media",
  expiresAt: "2026-12-25T10:00:00Z",
  items: [{ mediaID: "m-1", title: "Sample Film", durationSeconds: 90, mediaClass: "video" }],
};
const show = {
  title: "Sample Show",
  kind: "entity",
  expiresAt: "2026-12-25T10:00:00Z",
  items: [episode(1, "Season 1"), episode(2, "Season 1"), episode(3, "Season 2")],
};

interface Call {
  path: string;
  body: Record<string, unknown> | undefined;
  init: RequestInit;
}

let calls: Call[];
let routes: Record<string, () => Response>;

const reply = (status: number, body?: unknown, headers?: Record<string, string>) =>
  new Response(body === undefined ? null : JSON.stringify(body), { status, headers });

const playbackInfo = {
  mediaClass: "video",
  decision: "direct-play",
  streams: [{ kind: "direct-play", url: "/api/media/direct/signed-grant" }],
  audioTracks: [
    { streamIndex: 1, codec: "aac", language: "en", selected: true },
    { streamIndex: 2, codec: "aac", language: "fr" },
  ],
  captionTracks: [
    { id: "s-3", url: "/api/media/subtitle/signed", format: "webvtt", language: "en" },
    { id: "p-4", format: "pgs", streamIndex: 4, language: "en" },
  ],
};

const callsTo = (path: string) => calls.filter((call) => call.path === path);
const video = () => document.querySelector("video") as HTMLVideoElement;

function renderPage() {
  return render(
    <MemoryRouter initialEntries={[`/guest/${LINK}`]}>
      <I18nProvider initialLocale="en">
        <Routes>
          <Route path="/guest/:link" element={<GuestLinkPage />} />
        </Routes>
      </I18nProvider>
    </MemoryRouter>,
  );
}

async function enterPassword(password = "abcde-fghjk") {
  await userEvent.type(screen.getByLabelText("Password"), password);
  await userEvent.click(screen.getByRole("button", { name: "Open" }));
}

beforeEach(() => {
  window.history.replaceState(null, "", `/web/guest/${LINK}`);
  calls = [];
  routes = {
    "/api/guest/open": () => reply(200, { token: CREDENTIAL, expiresAt: film.expiresAt }),
    "/api/guest/view": () => reply(200, film),
    "/api/guest/playback-info": () => reply(200, playbackInfo),
    "/api/guest/heartbeat": () => reply(204),
  };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init: RequestInit = {}) => {
      calls.push({ path, init, body: init.body ? JSON.parse(String(init.body)) : undefined });
      return (routes[path] ?? (() => reply(404)))();
    }),
  );
  vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  resetCastSdkForTests();
  resetCastContextForTests();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  sessionStorage.clear();
  uninstallCast();
});

describe("GuestLinkPage password", () => {
  it("opens on a browser without AbortSignal.any", async () => {
    vi.spyOn(AbortSignal, "any").mockImplementation(() => {
      throw new TypeError("AbortSignal.any is not a function");
    });
    renderPage();
    await enterPassword();
    expect(await screen.findByRole("button", { name: "Play" })).toBeVisible();
  });

  it("offers another try when the server stops answering", async () => {
    const deadline = new AbortController();
    const timeout = vi.spyOn(AbortSignal, "timeout").mockReturnValue(deadline.signal);
    vi.stubGlobal(
      "fetch",
      vi.fn(
        (_path: string, init: RequestInit) =>
          new Promise((_, reject) => {
            init.signal?.addEventListener("abort", () => reject(init.signal?.reason));
          }),
      ),
    );
    renderPage();
    await enterPassword();
    expect(screen.queryByRole("button", { name: "Open" })).toBeNull();
    act(() => deadline.abort());
    await waitFor(() => expect(screen.getByRole("button", { name: "Open" })).toBeEnabled());
    expect(screen.getByRole("alert")).toBeVisible();
    timeout.mockRestore();
  });

  it("shows only a password form and asks the server nothing", async () => {
    const { container } = renderPage();
    expect(screen.getByRole("heading", { name: "Enter the password" })).toBeVisible();
    expect(container).not.toHaveTextContent("Sample");
    expect(calls).toEqual([]);
    await expectNoAxeViolations(container);
  });

  it("reports a refused password without saying why", async () => {
    routes["/api/guest/open"] = () => reply(401, { error: "refused" });
    renderPage();
    await enterPassword();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The password is wrong or the link has ended.",
    );
    expect(sessionStorage.getItem(STORAGE_KEY)).toBeNull();
  });

  it("counts down the wait when tries are throttled", async () => {
    routes["/api/guest/open"] = () => reply(429, {}, { "Retry-After": "2" });
    renderPage();
    await enterPassword();
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many tries. Wait 2 seconds.");
    const open = screen.getByRole("button", { name: "Open" });
    expect(open).toBeDisabled();
    await waitFor(() => expect(open).toBeEnabled(), { timeout: 4000 });
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says when the server is busy", async () => {
    routes["/api/guest/open"] = () => reply(503);
    renderPage();
    await enterPassword();
    expect(await screen.findByRole("alert")).toHaveTextContent("The server is busy.");
  });
});

describe("GuestLinkPage opened", () => {
  it("opens, plays with the guest credential only, and keeps it for a reload", async () => {
    renderPage();
    await enterPassword();
    expect(await screen.findByRole("heading", { name: "Sample Film" })).toBeVisible();
    expect(screen.getByText(/^Available until /)).toBeVisible();
    expect(callsTo("/api/guest/open")[0].body).toEqual({ link: LINK, password: "abcde-fghjk" });
    expect(sessionStorage.getItem(STORAGE_KEY)).toBe(CREDENTIAL);

    await userEvent.click(screen.getByRole("button", { name: "Play" }));
    await waitFor(() => expect(video().src).toContain("/api/media/direct/signed-grant"));
    expect(callsTo("/api/guest/playback-info")[0].body).toMatchObject({ mediaID: "m-1" });
    for (const call of calls) {
      expect(call.path).toMatch(/^\/api\/guest\//);
      expect(call.path).not.toContain(CREDENTIAL);
      // An admin's own session never rides along; the header is what the relay admits.
      expect(call.init.credentials).toBe("omit");
      expect(new Headers(call.init.headers).get("X-Beamfall-Guest-Link")).toBe(LINK);
    }

    cleanup();
    renderPage();
    expect(await screen.findByRole("heading", { name: "Sample Film" })).toBeVisible();
  });

  it("lists a show by season and offers the next episode without starting it", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    routes["/api/guest/view"] = () => reply(200, show);
    const { container } = renderPage();
    const season = await screen.findByRole("region", { name: "Season 1" });
    expect(within(season).getAllByRole("listitem")).toHaveLength(2);
    await expectNoAxeViolations(container);

    await userEvent.click(within(season).getByRole("button", { name: "Play Part 1" }));
    const next = await screen.findByRole("button", { name: "Next: Part 2" });
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    fireEvent.ended(video());
    expect(callsTo("/api/guest/playback-info")).toHaveLength(1);

    await userEvent.click(next);
    await waitFor(() => expect(callsTo("/api/guest/playback-info")).toHaveLength(2));
    expect(callsTo("/api/guest/playback-info")[1].body).toMatchObject({ mediaID: "m-2" });
    // Moving on keeps the viewer place; closing gives it up.
    expect(callsTo("/api/guest/heartbeat")).toHaveLength(0);
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(callsTo("/api/guest/heartbeat").map((call) => call.body)).toEqual([
      { mediaID: "m-2", watching: false },
    ]);
  });

  it("asks the server for another audio track and for a picture subtitle", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await userEvent.selectOptions(await screen.findByRole("combobox", { name: "Audio" }), "2");
    await waitFor(() =>
      expect(callsTo("/api/guest/playback-info")[1]?.body).toMatchObject({ selectedAudioIndex: 2 }),
    );
    const subtitles = screen.getByRole("combobox", { name: "Subtitles" });
    await userEvent.selectOptions(subtitles, "s-3");
    expect(callsTo("/api/guest/playback-info")).toHaveLength(2);
    await waitFor(() =>
      expect(video().querySelector("track")?.src).toContain("/api/media/subtitle/signed"),
    );
    await userEvent.selectOptions(subtitles, "p-4");
    await waitFor(() =>
      expect(callsTo("/api/guest/playback-info")[2]?.body).toMatchObject({
        selectedAudioIndex: 2,
        selectedSubtitleIndex: 4,
      }),
    );
  });

  it("says someone else is watching, and tries again on request", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    routes["/api/guest/playback-info"] = () => reply(409);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Someone else is watching with this link.",
    );
    expect(video()).toBeNull();
    routes["/api/guest/playback-info"] = () => reply(200, playbackInfo);
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
  });

  it("stops when a heartbeat says the link has ended", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    const play = await screen.findByRole("button", { name: "Play" });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireEvent.click(play);
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    await act(() => vi.advanceTimersByTimeAsync(GUEST_HEARTBEAT_MS));
    expect(callsTo("/api/guest/heartbeat")[0].body).toEqual({ mediaID: "m-1", watching: true });

    routes["/api/guest/heartbeat"] = () => reply(401);
    await act(() => vi.advanceTimersByTimeAsync(GUEST_HEARTBEAT_MS));
    expect(await screen.findByRole("alert")).toHaveTextContent("This link has ended.");
    expect(video()).toBeNull();
    expect(sessionStorage.getItem(STORAGE_KEY)).toBeNull();
  });

  it("stops when a heartbeat says the item is gone", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    const play = await screen.findByRole("button", { name: "Play" });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireEvent.click(play);
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    routes["/api/guest/heartbeat"] = () => reply(404);
    await act(() => vi.advanceTimersByTimeAsync(GUEST_HEARTBEAT_MS));
    expect(await screen.findByRole("alert")).toHaveTextContent("not available");
    expect(video()).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(await screen.findByRole("button", { name: "Play" })).toBeVisible();
  });

  it("sends no heartbeat for the next episode before the server grants it", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    routes["/api/guest/view"] = () => reply(200, show);
    renderPage();
    const play = await screen.findByRole("button", { name: /Play .*1/ });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireEvent.click(play);
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    routes["/api/guest/playback-info"] = () => reply(404);
    routes["/api/guest/heartbeat"] = () => reply(409);
    fireEvent.click(screen.getByRole("button", { name: /Next/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("This item is not available");
    const before = callsTo("/api/guest/heartbeat").length;
    await act(() => vi.advanceTimersByTimeAsync(2 * GUEST_HEARTBEAT_MS));
    expect(callsTo("/api/guest/heartbeat")).toHaveLength(before);
    expect(screen.getByRole("alert")).toHaveTextContent("This item is not available");
  });

  it("switches to the converted stream when the browser cannot play the file", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("maybe");
    const converted = { kind: "hls", url: "/api/media/hls/signed-hls/master.m3u8" };
    routes["/api/guest/playback-info"] = () =>
      reply(200, { ...playbackInfo, streams: [...playbackInfo.streams, converted] });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    // A network failure keeps the file.
    Object.defineProperty(video(), "error", { configurable: true, value: { code: 2 } });
    fireEvent.error(video());
    await waitFor(() => expect(callsTo("/api/guest/playback-info")).toHaveLength(2));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    Object.defineProperty(video(), "error", { configurable: true, value: { code: 4 } });
    fireEvent.error(video());
    await waitFor(() => expect(video().src).toContain("signed-hls"));
  });

  it("tells an ended link from a failed stream", async () => {
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    // The link still stands: the stream is negotiated again.
    fireEvent.error(video());
    await waitFor(() => expect(callsTo("/api/guest/playback-info")).toHaveLength(2));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    routes["/api/guest/heartbeat"] = () => reply(401);
    fireEvent.error(video());
    expect(await screen.findByRole("alert")).toHaveTextContent("This link has ended.");
  });
});

describe("GuestLinkPage casting", () => {
  it("gives the receiver signed media only, and keeps the place while casting", async () => {
    const cast = fakeCast("NOT_CONNECTED");
    installCast(cast);
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await waitFor(() => expect(video().src).toContain("signed-grant"));
    await userEvent.click(await screen.findByRole("button", { name: /cast/i }));
    await waitFor(() => expect(cast.loadMedia).toHaveBeenCalled());

    const sent = JSON.stringify(cast.loadMedia.mock.calls);
    expect(sent).toContain("/api/media/direct/signed-grant");
    expect(sent).not.toContain(CREDENTIAL);
    expect(sent).not.toContain(LINK);
    const negotiated = callsTo("/api/guest/playback-info");
    expect(negotiated).toHaveLength(2);
    expect(negotiated[1].body?.capabilityProfile).not.toEqual(
      negotiated[0].body?.capabilityProfile,
    );

    // Leaving the page does not give the place up: the receiver plays on.
    fireEvent(window, new Event("pagehide"));
    expect(callsTo("/api/guest/heartbeat")).toHaveLength(0);
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(cast.context.endCurrentSession).toHaveBeenCalledWith(true);
    expect(callsTo("/api/guest/heartbeat")[0].body).toMatchObject({ watching: false });
  });

  it("leaves another tab's cast alone until this player loads its own item", async () => {
    const cast = fakeCast("NOT_CONNECTED");
    installCast(cast);
    await cast.context.requestSession();
    cast.remoteChange({ isMediaLoaded: true, currentTime: 900, duration: 1800 });
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    const castButton = await screen.findByRole("button", { name: /cast/i });
    expect(document.querySelector("video")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(cast.controller.stop).not.toHaveBeenCalled();
    expect(cast.context.endCurrentSession).not.toHaveBeenCalled();
    expect(castButton).not.toBeInTheDocument();

    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await userEvent.click(await screen.findByRole("button", { name: /cast/i }));
    await waitFor(() => expect(document.querySelector("video")).not.toBeVisible());
    expect(cast.loadMedia).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(cast.context.endCurrentSession).toHaveBeenCalledWith(true);
  });

  it("stops a cast that is still loading when the player closes", async () => {
    const cast = fakeCast("NOT_CONNECTED");
    installCast(cast);
    await cast.context.requestSession();
    cast.loadMedia.mockReturnValue(new Promise(() => {}));
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await userEvent.click(await screen.findByRole("button", { name: /cast/i }));
    await waitFor(() => expect(cast.loadMedia).toHaveBeenCalled());
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(cast.context.endCurrentSession).toHaveBeenCalledWith(true);
  });

  it("does not start a cast whose receiver is picked after the player closed", async () => {
    const cast = fakeCast("NOT_CONNECTED");
    installCast(cast);
    const connect = cast.context.requestSession.getMockImplementation();
    let pick = () => {};
    cast.context.requestSession.mockImplementation(async () => {
      await new Promise<void>((resolve) => {
        pick = resolve;
      });
      return connect?.();
    });
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await userEvent.click(await screen.findByRole("button", { name: /cast/i }));
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    pick();
    await waitFor(() => expect(cast.context.endCurrentSession).toHaveBeenCalledWith(true));
    expect(cast.loadMedia).not.toHaveBeenCalled();
  });

  it("does not own a later cast after its own ended while loading", async () => {
    const cast = fakeCast("NOT_CONNECTED");
    installCast(cast);
    let fail = () => {};
    cast.loadMedia.mockReturnValue(
      new Promise((_, reject) => {
        fail = () => reject(new Error("receiver gone"));
      }),
    );
    sessionStorage.setItem(STORAGE_KEY, CREDENTIAL);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Play" }));
    await userEvent.click(await screen.findByRole("button", { name: /cast/i }));
    await waitFor(() => expect(cast.loadMedia).toHaveBeenCalled());
    await act(async () => {
      cast.context.endCurrentSession();
      fail();
    });
    await act(async () => {
      await cast.context.requestSession();
    });
    cast.context.endCurrentSession.mockClear();
    await userEvent.click(screen.getByRole("button", { name: "Close player" }));
    expect(cast.context.endCurrentSession).not.toHaveBeenCalled();
  });
});

import { fireEvent, render, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import * as actions from "../actions/SourceActions";
import { mediaPath } from "../lib/mediaAddress";
import { CircleCover, chooseRoute, combine, Player } from "./CirclesPage";

const stopDocked = vi.hoisted(() => vi.fn());
vi.mock("../player/PlayerHost", () => ({ usePlayerHost: () => ({ stop: stopDocked }) }));
const item = { id: "media-sha256-123", title: "Sample" };
const catalog = { items: [item], libraries: {}, more: false };
const select = () =>
  chooseRoute(
    "/api/media/direct/test",
    "/circles/stream/test",
    "Production",
    new AbortController().signal,
  );
describe("Circles", () => {
  afterEach(() => vi.unstubAllGlobals());
  it("offers both sources for content IDs and separates provisional IDs", () => {
    expect(combine({ Production: catalog, Development: catalog })[0].map((i) => i.source)).toEqual([
      "Production",
      "Development",
    ]);
    const other = { ...catalog, items: [{ ...item, id: "media-prov-1" }] };
    expect(combine({ Production: other, Development: other })).toHaveLength(2);
  });
  it("keeps local grants on the browser's current server", async () => {
    const get = vi.fn().mockResolvedValue(new Response("x", { status: 206 }));
    vi.stubGlobal("fetch", get);
    const path = "/api/media/direct/test";
    const url = await chooseRoute(path, undefined, "Development", new AbortController().signal);
    expect(url).toBe(window.location.origin + path);
    expect(get.mock.calls[0][0].origin).toBe(window.location.origin);
  });
  it("prefers the owner without browser credentials", async () => {
    const get = vi.fn().mockResolvedValue(new Response("x", { status: 206 }));
    vi.stubGlobal("fetch", get);
    expect(await select()).toBe("http://127.0.0.1:18800/api/media/direct/test");
    expect(get.mock.calls[0][1].credentials).toBe("omit");
  });
  it("allows a fallback on network failure only when offered", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("unreachable")));
    expect(await select()).toBe("/circles/stream/test");
    await expect(
      chooseRoute("/api/media/direct/test", undefined, "Production", new AbortController().signal),
    ).rejects.toThrow();
  });
  it("refuses fallback on a policy response", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 403 })));
    await expect(select()).rejects.toThrow("refused");
  });
});

it("reveals a cover on load and resets it for another title", () => {
  const cover = (id: string) => <CircleCover source="Development" id={id} className="size-14" />;
  const { container, rerender } = render(cover("one"));
  const img = container.querySelector("img")!;
  expect(img.dataset.loaded).toBe("false");
  fireEvent.load(img);
  expect(img.dataset.loaded).toBe("true");
  rerender(cover("two"));
  expect(container.querySelector("img")?.dataset.loaded).toBe("false");
});
it("reveals cached artwork on mount", () => {
  const complete = vi.spyOn(HTMLImageElement.prototype, "complete", "get").mockReturnValue(true);
  const width = vi.spyOn(HTMLImageElement.prototype, "naturalWidth", "get").mockReturnValue(100);
  try {
    const { container } = render(<CircleCover source="Development" id="one" className="size-14" />);
    expect(container.querySelector("img")?.dataset.loaded).toBe("true");
  } finally {
    complete.mockRestore();
    width.mockRestore();
  }
});

it("stops access checks and unloads the stream on a video error", () => {
  vi.useFakeTimers();
  const pause = vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  const load = vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  const clear = vi.spyOn(window, "clearInterval");
  const interval = vi.spyOn(window, "setInterval");
  try {
    const { unmount } = render(
      <I18nProvider>
        <Player choice={{ source: "Production", item }} close={() => {}} />
      </I18nProvider>,
    );
    const video = document.querySelector("video")!;
    expect(stopDocked).toHaveBeenCalled();
    const check = interval.mock.calls.findIndex(([, ms]) => ms === 55000);
    expect(check).toBeGreaterThanOrEqual(0);
    fireEvent.error(video);
    expect(clear).toHaveBeenCalledWith(interval.mock.results[check].value);
    expect(pause).toHaveBeenCalled();
    expect(load).toHaveBeenCalledTimes(1);
    expect(document.querySelector("video")).toBeNull();
    unmount();
    expect(load).toHaveBeenCalledTimes(1);
  } finally {
    vi.restoreAllMocks();
    vi.useRealTimers();
  }
});

vi.mock("../lib/capabilityProfile", () => ({ probeCapabilityProfile: async () => ({}) }));

it("releases a remote grant even when it arrives after close", async () => {
  let grant!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    grant = resolve;
  });
  const request = vi
    .fn()
    .mockReturnValueOnce(pending)
    .mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", request);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  try {
    const { unmount } = render(
      <I18nProvider>
        <Player choice={{ source: "Production", item }} close={() => {}} />
      </I18nProvider>,
    );
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith("/circles/play/" + item.id, expect.anything()),
    );
    unmount();
    grant(Response.json({ kind: "hls", stopKey: "handle" }));
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        "/circles/stop/" + item.id,
        expect.objectContaining({
          method: "POST",
          keepalive: true,
          body: JSON.stringify({ key: "handle" }),
        }),
      ),
    );
    expect(request).toHaveBeenCalledTimes(2);
  } finally {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

it("hands local selections to the watch route without opening another stream", async () => {
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  try {
    const { findByText, unmount } = render(
      <MemoryRouter initialEntries={["/circles"]}>
        <Routes>
          <Route
            path="/circles"
            element={<Player choice={{ source: "Development", item }} close={() => {}} />}
          />
          <Route path={mediaPath("watch", item.id)} element={<span>Hosted player</span>} />
        </Routes>
      </MemoryRouter>,
    );
    await findByText("Hosted player");
    expect(request).not.toHaveBeenCalled();
    unmount();
  } finally {
    vi.unstubAllGlobals();
  }
});

it.each(["failed request", "page cache restore"])(
  "retries the same peer title after a %s",
  async (scenario) => {
    const request = vi.fn();
    const grant = () => Response.json({ directPath: "/api/media/direct/recovered" });
    if (scenario === "failed request")
      request.mockResolvedValueOnce(new Response(null, { status: 503 }));
    else
      request
        .mockResolvedValueOnce(grant())
        .mockResolvedValueOnce(new Response(null, { status: 206 }));
    request
      .mockResolvedValueOnce(grant())
      .mockResolvedValueOnce(new Response(null, { status: 206 }));
    const play = vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);
    vi.stubGlobal("fetch", request);
    vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
    vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
    const { findByRole, unmount } = render(
      <I18nProvider>
        <Player choice={{ source: "Production", item }} close={() => {}} />
      </I18nProvider>,
    );
    try {
      if (scenario === "page cache restore") {
        await waitFor(() => expect(play).toHaveBeenCalledTimes(1));
        fireEvent(window, new PageTransitionEvent("pagehide", { persisted: true }));
        fireEvent(window, new PageTransitionEvent("pageshow", { persisted: true }));
        play.mockClear();
      } else await waitFor(() => expect(request).toHaveBeenCalledTimes(1));
      await waitFor(() => expect(document.querySelector("video")).toBeNull());
      fireEvent.click(await findByRole("button", { name: "Retry" }));
      await waitFor(() => expect(play).toHaveBeenCalledTimes(1));
      expect(request.mock.calls.at(-2)?.[0]).toBe("/circles/play/" + item.id);
      expect(document.querySelector("video")?.src).toBe(
        "http://127.0.0.1:18800/api/media/direct/recovered",
      );
    } finally {
      unmount();
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    }
  },
);

it("plays the selected peer with Beamfall transport and releases it on Back", async () => {
  const request = vi
    .fn()
    .mockResolvedValueOnce(
      Response.json({ directPath: "/api/media/direct/sample", stopKey: "sample-key" }),
    )
    .mockResolvedValueOnce(new Response(null, { status: 206 }))
    .mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", request);
  const play = vi.spyOn(HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  const close = vi.fn();
  const view = render(
    <I18nProvider>
      <Player
        choice={{ source: "Production", item: { ...item, mediaClass: "video" } }}
        close={close}
      />
    </I18nProvider>,
  );
  try {
    await view.findByRole("button", { name: "Fullscreen" }, { timeout: 6000 });
    const video = document.querySelector<HTMLVideoElement>(".bf-player-stage video")!;
    expect(video.controls).toBe(false);
    expect(video.src).toBe("http://127.0.0.1:18800/api/media/direct/sample");
    play.mockClear();
    fireEvent.click(view.getByRole("button", { name: "Play" }));
    expect(play).toHaveBeenCalledOnce();
    fireEvent.keyDown(document.activeElement!, { key: "m", code: "KeyM" });
    expect(video.muted).toBe(true);
    fireEvent.click(view.getByRole("button", { name: "Back" }));
    expect(close).toHaveBeenCalledOnce();
    view.unmount();
    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        "/circles/stop/" + item.id,
        expect.objectContaining({ body: JSON.stringify({ key: "sample-key" }) }),
      ),
    );
  } finally {
    view.unmount();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
}, 12000);

it("does not open a grant or overwrite progress after a failed profile read", async () => {
  const load = vi.fn().mockRejectedValue(Error("offline"));
  const update = vi.fn();
  vi.spyOn(actions, "usePersonal").mockReturnValue({
    load,
    update,
    get: () => ({}),
    lists: [],
    failed: () => true,
    retry: vi.fn(),
    pending: () => false,
  });
  const request = vi.fn();
  vi.stubGlobal("fetch", request);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
  const view = render(
    <I18nProvider>
      <Player
        choice={{ source: "Production", item: { ...item, mediaClass: "video" } }}
        close={() => {}}
      />
    </I18nProvider>,
  );
  try {
    await waitFor(() => expect(load).toHaveBeenCalledOnce());
    expect(request.mock.calls.some(([url]) => String(url).includes("/play/"))).toBe(false);
    expect(update).not.toHaveBeenCalled();
  } finally {
    view.unmount();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  }
});

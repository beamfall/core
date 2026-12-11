import { act, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { publishSubtitleOffset } from "./playbackSync";
import { attachCaptionElements, captionElement, showCaptionElement } from "./streamTracks";
import { startStyledCaption } from "./styledCaptionRenderer";
import { useCaptionLoad } from "./useCaptionLoad";

const { draw, frame, instances, start, terminate } = vi.hoisted(() => ({
  draw: vi.fn<() => Promise<void>>(),
  instances: [] as { timeOffset: number }[],
  frame: { render: async () => {} },
  start: vi.fn(),
  terminate: vi.fn(),
}));

vi.mock("jassub", () => ({
  default: class {
    ready = Promise.resolve();
    timeOffset = 0;
    renderer = new Proxy(
      { _draw: draw },
      {
        set: () => {
          throw new Error("Assignments on the RPC proxy reach the worker");
        },
      },
    );
    _worker = Object.assign(new EventTarget(), { terminate });

    constructor(private readonly options: { canvas: HTMLCanvasElement; subContent: string }) {
      start(options);
      instances.push(this);
    }

    async setVideo() {
      frame.render = async () => {
        // JASSUB 2.5.36 catches the rejected RPC and only logs the failure.
        await this.renderer._draw().catch(console.error);
      };
    }

    async destroy() {
      this.options.canvas.remove();
    }
  },
}));

const track = { id: "styled", format: "ass", url: "/api/media/sidecar/grant/0.ass" };

/** Serves the ASS text, and the sidecar font routes from `fonts` (404 when absent). */
function stubSidecarFetch(body: BodyInit, fonts?: Record<string, Response>) {
  const fetched: string[] = [];
  vi.stubGlobal("fetch", async (input: URL | string) => {
    const path = new URL(input, "http://localhost").pathname.replace(
      "/api/media/sidecar/grant/",
      "",
    );
    fetched.push(path);
    if (path === "0.ass") return new Response(body);
    return fonts?.[path] ?? new Response("missing", { status: 404 });
  });
  return fetched;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("styled caption renderer", () => {
  it.each(["UTF-8", "Windows-1252"])("preserves %s sidecar text", async (encoding) => {
    // The ASS payload from TestSidecarsRawASSDoesNotClaimUTF8ForCP1252Bytes.
    const prefix =
      "[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,caf";
    const encoder = new TextEncoder();
    const bytes =
      encoding === "UTF-8"
        ? encoder.encode(`${prefix}é\n`)
        : new Uint8Array([...encoder.encode(prefix), 0xe9, 0x0a]);
    stubSidecarFetch(bytes);

    const controller = new AbortController();
    await startStyledCaption(
      document.createElement("video"),
      track.url,
      controller.signal,
      vi.fn(),
    );
    controller.abort();
    expect(start).toHaveBeenLastCalledWith(expect.objectContaining({ subContent: `${prefix}é\n` }));
  });

  it("follows the published subtitle offset (CORE-1671)", async () => {
    stubSidecarFetch("[Events]");
    const video = document.createElement("video");
    publishSubtitleOffset(video, 1.5);
    const controller = new AbortController();
    await startStyledCaption(video, track.url, controller.signal, vi.fn());
    const renderer = instances[instances.length - 1];
    // JASSUB draws at mediaTime + timeOffset: showing cues 1.5 s later looks back 1.5 s.
    expect(renderer.timeOffset).toBe(-1.5);
    publishSubtitleOffset(video, -0.3);
    expect(renderer.timeOffset).toBe(0.3);
    controller.abort();
    publishSubtitleOffset(video, 2);
    expect(renderer.timeOffset).toBe(0.3);
  });

  it("switches to WebVTT when a frame draw rejects after startup", async () => {
    vi.stubGlobal("Worker", class {});
    stubSidecarFetch("[Events]");
    vi.stubGlobal(
      "HTMLCanvasElement",
      class {
        transferControlToOffscreen() {}
      },
    );
    const logged = vi.spyOn(console, "error").mockImplementation(() => {});
    const video = document.createElement("video");
    function Status() {
      return <output>{useCaptionLoad(video).status}</output>;
    }
    const { container } = render(<Status />);
    container.appendChild(video);
    attachCaptionElements(video, [track], "en");
    await act(async () => showCaptionElement(video, track.id));
    expect(screen.getByRole("status").textContent).toBe("loaded");
    const element = captionElement(video, track.id);
    expect(element?.getAttribute("src")).toBeNull();

    const error = new Error("Frame draw failed");
    draw.mockRejectedValueOnce(error);
    terminate.mockClear();
    await act(frame.render);
    expect(logged).toHaveBeenCalledWith(error);
    expect(terminate).toHaveBeenCalledOnce();
    expect(element?.getAttribute("src")).toBe("/api/media/sidecar/grant/0.vtt");
    expect(screen.getByRole("status").textContent).toBe("loading");
    act(() => element?.dispatchEvent(new Event("load")));
    expect(screen.getByRole("status").textContent).toBe("loaded");
  });

  it("loads the selected file's fonts for an external ASS sidecar (CORE-2907)", async () => {
    const fetched = stubSidecarFetch("[Events]", {
      "0.ass/fonts": Response.json([3, 5]),
      "0.ass/fonts/3": new Response(new Uint8Array([3])),
      "0.ass/fonts/5": new Response(new Uint8Array([5])),
    });
    const controller = new AbortController();
    await startStyledCaption(
      document.createElement("video"),
      track.url,
      controller.signal,
      vi.fn(),
    );
    controller.abort();
    expect(fetched).toEqual(["0.ass", "0.ass/fonts", "0.ass/fonts/3", "0.ass/fonts/5"]);
    expect(start).toHaveBeenLastCalledWith(
      expect.objectContaining({
        fonts: [new Uint8Array([3]), new Uint8Array([5])],
      }),
    );
  });

  it("renders a sidecar without fonts when its file has no font route", async () => {
    stubSidecarFetch("[Events]");
    const controller = new AbortController();
    await startStyledCaption(
      document.createElement("video"),
      track.url,
      controller.signal,
      vi.fn(),
    );
    controller.abort();
    expect(start).toHaveBeenLastCalledWith(expect.objectContaining({ fonts: [] }));
  });

  describe("font requests refused for an extraction slot (CORE-2911)", () => {
    afterEach(() => vi.useRealTimers());

    function stubFonts(fontStatuses: number[]) {
      let fontCalls = 0;
      vi.stubGlobal("fetch", async (input: URL | string) => {
        const path = new URL(input, "http://localhost").pathname;
        if (path.endsWith("/0.ass")) return new Response("[Events]");
        if (path.endsWith("/fonts")) return Response.json([3]);
        const status = fontStatuses[Math.min(fontCalls++, fontStatuses.length - 1)] ?? 200;
        return status === 200
          ? new Response(new Uint8Array([7]))
          : new Response("subtitle unavailable", { status });
      });
      return () => fontCalls;
    }

    it("tries a refused font again and renders with it", async () => {
      vi.useFakeTimers();
      const fontCalls = stubFonts([503, 200]);
      const controller = new AbortController();
      const started = startStyledCaption(
        document.createElement("video"),
        track.url,
        controller.signal,
        vi.fn(),
      );
      await vi.runAllTimersAsync();
      await started;
      controller.abort();
      expect(fontCalls()).toBe(2);
      expect(start).toHaveBeenLastCalledWith(
        expect.objectContaining({ fonts: [new Uint8Array([7])] }),
      );
    });

    it("rejects when the refusal persists, so the track switches to WebVTT", async () => {
      vi.useFakeTimers();
      start.mockClear();
      const fontCalls = stubFonts([503]);
      const controller = new AbortController();
      const started = startStyledCaption(
        document.createElement("video"),
        track.url,
        controller.signal,
        vi.fn(),
      );
      const rejected = expect(started).rejects.toThrow("font");
      await vi.runAllTimersAsync();
      await rejected;
      expect(fontCalls()).toBe(3);
      expect(start).not.toHaveBeenCalled();
    });

    it("does not retry a font the server does not have", async () => {
      const fontCalls = stubFonts([404]);
      await expect(
        startStyledCaption(
          document.createElement("video"),
          track.url,
          new AbortController().signal,
          vi.fn(),
        ),
      ).rejects.toThrow("font");
      expect(fontCalls()).toBe(1);
    });
  });
});

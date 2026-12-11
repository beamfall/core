import JASSUB from "jassub";
import { publishedSubtitleOffset, SUBTITLE_OFFSET_EVENT } from "./playbackSync";

async function fetchCaption(url: URL, signal: AbortSignal): Promise<Response> {
  const response = await fetch(url, { signal, credentials: "same-origin", cache: "no-store" });
  if (!response.ok) throw new Error("Could not load styled subtitle resource");
  return response;
}

const FONT_ATTEMPTS = 3;
const FONT_RETRY_MS = 250;

/**
 * Fetches one font attachment. The server answers 503 when both extraction
 * slots stay busy, so a refusal is tried again a few times; one that persists
 * throws, which switches the track to WebVTT instead of rendering a styled
 * track without its font (CORE-2911).
 */
async function fetchFont(url: string, signal: AbortSignal): Promise<Uint8Array> {
  for (let attempt = 1; ; attempt++) {
    const response = await fetch(url, { signal, credentials: "same-origin", cache: "no-store" });
    if (response.ok) return new Uint8Array(await response.arrayBuffer());
    if (response.status !== 503 || attempt === FONT_ATTEMPTS) {
      throw new Error("Could not load styled subtitle font");
    }
    await new Promise((resolve) => setTimeout(resolve, FONT_RETRY_MS * attempt));
    signal.throwIfAborted();
  }
}

export async function startStyledCaption(
  video: HTMLVideoElement,
  source: string,
  signal: AbortSignal,
  onRendererError: () => void,
): Promise<void> {
  const url = new URL(source, document.baseURI);
  const bytes = await (await fetchCaption(url, signal)).arrayBuffer();
  let subContent: string;
  try {
    subContent = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    // Raw sidecars preserve their original encoding on the wire.
    subContent = new TextDecoder("windows-1252").decode(bytes);
  }
  const fontURLs: string[] = [];
  // A muxed track and a raw ASS sidecar both take the fonts attached to the
  // selected media file (CORE-2907).
  const sidecar = url.pathname.includes("/api/media/sidecar/");
  if (sidecar || url.pathname.includes("/api/media/subtitle/")) {
    url.pathname += "/fonts";
    // A sidecar's file may have no font route (no converter, encrypted library):
    // render it without fonts, as before.
    const manifest = await fetch(url, { signal, credentials: "same-origin", cache: "no-store" });
    if (!(sidecar && manifest.status === 404)) {
      if (!manifest.ok) throw new Error("Could not load styled subtitle resource");
      const indexes: number[] = await manifest.json();
      for (const index of indexes) {
        fontURLs.push(new URL(`${url.pathname}/${index}`, url).href);
      }
    }
  }
  // One at a time: the server extracts fonts through two shared slots, and the
  // renderer must not see a font it never received.
  const fonts: Uint8Array[] = [];
  for (const fontURL of fontURLs) fonts.push(await fetchFont(fontURL, signal));
  signal.throwIfAborted();

  const canvas = document.createElement("canvas");
  canvas.style.position = "absolute";
  canvas.style.pointerEvents = "none";
  video.insertAdjacentElement("afterend", canvas);
  try {
    // Attach the video only after WASM is ready so a failed initialization
    // never leaves JASSUB's frame loop waiting on the worker.
    const renderer = new JASSUB({ canvas, subContent, fonts, queryFonts: false });
    const worker = renderer._worker;
    const dispose = () => {
      worker.removeEventListener("error", onRendererError);
      worker.removeEventListener("messageerror", onRendererError);
      // destroy() waits on an RPC, which may never finish after a worker failure.
      void renderer.destroy().catch(() => {});
      worker.terminate();
    };
    signal.addEventListener("abort", dispose, { once: true });
    worker.addEventListener("error", onRendererError);
    worker.addEventListener("messageerror", onRendererError);
    await renderer.ready;
    signal.throwIfAborted();
    // JASSUB 2.5.36 logs rejected draws without surfacing them. Wrap the
    // local RPC proxy so assignments never modify methods in the worker.
    const remote = renderer.renderer;
    const draw = async (...args: Parameters<typeof remote._draw>) => {
      try {
        await remote._draw(...args);
      } catch (error) {
        if (!signal.aborted) onRendererError();
        throw error;
      }
    };
    renderer.renderer = new Proxy(remote, {
      get: (target, key) => (key === "_draw" ? draw : Reflect.get(target, key)),
    });
    await renderer.setVideo(video);
    signal.throwIfAborted();
    const repaintIfPaused = async () => {
      if (!video.paused || video.videoWidth <= 0 || video.videoHeight <= 0) return;
      await renderer.manualRender(
        {
          expectedDisplayTime: performance.now(),
          width: video.videoWidth,
          height: video.videoHeight,
          mediaTime: video.currentTime,
        },
        true,
      );
    };
    // JASSUB draws at mediaTime + timeOffset; a positive subtitle offset shows
    // cues later (CORE-1671), so it looks the cue up that far back.
    const followOffset = () => {
      renderer.timeOffset = -publishedSubtitleOffset(video);
    };
    const onOffset = () => {
      followOffset();
      void repaintIfPaused().catch(() => {});
    };
    followOffset();
    video.addEventListener(SUBTITLE_OFFSET_EVENT, onOffset);
    signal.addEventListener(
      "abort",
      () => video.removeEventListener(SUBTITLE_OFFSET_EVENT, onOffset),
      {
        once: true,
      },
    );
    await repaintIfPaused();
  } catch (error) {
    canvas.remove();
    throw error;
  }
}

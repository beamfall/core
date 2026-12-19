// Software WebGL detection for decorative full-frame GPU work (CORE-1309). A
// software rasterizer such as SwiftShader runs every pass on the CPU and stalls
// the page. Browsers used to refuse it through failIfMajorPerformanceCaveat, but
// Chromium 161 (Playwright 1.66) hands back SwiftShader even with that flag, so
// callers also check the renderer string.

const SOFTWARE_RENDERER = /swiftshader|llvmpipe|softpipe|software|basic render driver/i;

/** The context's renderer name: the unmasked one where the browser exposes it. */
function rendererName(gl: WebGL2RenderingContext): string {
  const info = gl.getExtension("WEBGL_debug_renderer_info");
  const name = info ? gl.getParameter(info.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER);
  return typeof name === "string" ? name : "";
}

/** Whether the context renders on the CPU rather than a GPU. */
export function isSoftwareWebgl(gl: WebGL2RenderingContext): boolean {
  return SOFTWARE_RENDERER.test(rendererName(gl));
}

/**
 * The context, or null when it is missing or software-rendered. A refused
 * context is released so the browser can reclaim it.
 */
export function hardwareWebgl(gl: WebGL2RenderingContext | null): WebGL2RenderingContext | null {
  if (!gl) return null;
  if (!isSoftwareWebgl(gl)) return gl;
  gl.getExtension("WEBGL_lose_context")?.loseContext();
  return null;
}

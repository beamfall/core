import { describe, expect, it, vi } from "vitest";
import { hardwareWebgl, isSoftwareWebgl } from "./softwareWebgl";

const UNMASKED = 0x9246;

function fakeGl(renderer: string, unmasked = true) {
  const loseContext = vi.fn();
  const gl = {
    RENDERER: 0x1f01,
    getExtension: (name: string) => {
      if (name === "WEBGL_debug_renderer_info")
        return unmasked ? { UNMASKED_RENDERER_WEBGL: UNMASKED } : null;
      if (name === "WEBGL_lose_context") return { loseContext };
      return null;
    },
    getParameter: (p: number) => (p === UNMASKED || p === 0x1f01 ? renderer : null),
  };
  return { gl: gl as unknown as WebGL2RenderingContext, loseContext };
}

describe("isSoftwareWebgl", () => {
  it("flags SwiftShader as Chromium 161 reports it", () => {
    const { gl } = fakeGl(
      "ANGLE (Google, Vulkan 1.3.0 (SwiftShader Device (LLVM 10.0.0) (0x0000C0DE)), SwiftShader driver)",
    );
    expect(isSoftwareWebgl(gl)).toBe(true);
  });

  it("flags Mesa llvmpipe through the plain renderer name", () => {
    const { gl } = fakeGl("llvmpipe (LLVM 15.0.7, 256 bits)", false);
    expect(isSoftwareWebgl(gl)).toBe(true);
  });

  it("accepts a hardware GPU", () => {
    const { gl } = fakeGl("ANGLE (Apple, ANGLE Metal Renderer: Apple M3 Pro, Unspecified Version)");
    expect(isSoftwareWebgl(gl)).toBe(false);
  });
});

describe("hardwareWebgl", () => {
  it("refuses and releases a software context", () => {
    const { gl, loseContext } = fakeGl("Google SwiftShader");
    expect(hardwareWebgl(gl)).toBeNull();
    expect(loseContext).toHaveBeenCalledOnce();
  });

  it("passes a hardware context and a missing one through", () => {
    const { gl, loseContext } = fakeGl("NVIDIA GeForce RTX 4080");
    expect(hardwareWebgl(gl)).toBe(gl);
    expect(hardwareWebgl(null)).toBeNull();
    expect(loseContext).not.toHaveBeenCalled();
  });
});

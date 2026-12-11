import { describe, expect, it } from "vitest";
import { limiterSources, linkLimiter } from "./limiter";

// CORE-3588: each limiter pass binds the samplers its vendored Oscillux source declares, in
// declaration order, which is the generated texture index. Oscillux 0.2.24 (limiter-local-hold)
// gave the output pass a fifth input, uW, the windows pass's texture.
describe("linkLimiter", () => {
  it("binds each vendored pass's samplers to their texture indices", async () => {
    const sources = await limiterSources();
    const bound: string[][] = sources.map(() => []);
    let current = -1;
    const gl = {
      useProgram: (p: { i: number }) => {
        current = p.i;
      },
      getUniformBlockIndex: () => 0,
      uniformBlockBinding: () => {},
      getUniformLocation: (_p: unknown, name: string) => name,
      uniform1i: (name: string, unit: number) => {
        (bound[current] as string[])[unit] = name;
      },
    } as unknown as WebGL2RenderingContext;
    let next = 0;
    linkLimiter(gl, sources, () => ({ i: next++ }) as unknown as WebGLProgram);
    const declared = sources.map((s) =>
      [...s.matchAll(/^uniform\s+highp\s+u?sampler2D\s+(\w+);/gm)].map((m) => m[1]),
    );
    expect(bound).toEqual(declared);
    expect(bound[5]).toEqual(["uFrame", "uHist", "uTrack", "uG", "uW"]);
  });
});

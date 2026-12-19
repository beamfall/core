import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import * as media from "../../../../../vendor/oscillux/wasm/media.js";
import * as oscillux from "../../../../../vendor/oscillux/wasm/oscillux.js";

const WASM = resolve(__dirname, "../../../../../vendor/oscillux/wasm");

// CORE-4757: the pinned release's wasm and the JS glue vendored with it must come from one
// build. A binary from another build declares imports, named by hash, that this glue does not
// supply, and the visualizer fails to start with a LinkError.
describe.each([
  ["oscillux", oscillux.initSync],
  ["media", media.initSync],
])("vendored Oscillux %s wasm", (name, initSync) => {
  it("declares only imports its glue supplies, and links against them", () => {
    const module = new WebAssembly.Module(readFileSync(`${WASM}/${name}_bg.wasm`));
    const declared = WebAssembly.Module.imports(module);
    expect(declared.length).toBeGreaterThan(0);
    // The import object the glue hands to the instance.
    const Original = WebAssembly.Instance;
    let supplied: WebAssembly.Imports | undefined;
    WebAssembly.Instance = class extends Original {
      constructor(m: WebAssembly.Module, imports?: WebAssembly.Imports) {
        super(m, imports);
        supplied = imports;
      }
    };
    try {
      initSync({ module });
    } finally {
      WebAssembly.Instance = Original;
    }
    const missing = declared.filter(
      ({ module: from, name: field }) => typeof supplied?.[from]?.[field] !== "function",
    );
    expect(missing).toEqual([]);
  });
});

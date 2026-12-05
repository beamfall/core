// @vitest-environment node

import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import { build, type Plugin } from "vite";
import { describe, expect, it } from "vitest";
import { packLocaleCatalogs, renderPackedCatalogs } from "../../locale-catalog-plugin";

async function importCatalogs(code: string): Promise<Record<string, unknown>> {
  return import(`data:text/javascript;base64,${Buffer.from(code).toString("base64")}`);
}

async function bundleCatalogs(plugins: Plugin[]) {
  const output = await build({
    configFile: false,
    logLevel: "silent",
    plugins,
    build: {
      lib: { entry: fileURLToPath(new URL("../strings.ts", import.meta.url)), formats: ["es"] },
      minify: "oxc",
      write: false,
    },
  });
  const result = Array.isArray(output) ? output[0] : output;
  if (!("output" in result)) throw new Error("Missing catalog bundle output");
  const chunk = result.output.find((item) => item.type === "chunk" && item.isEntry);
  if (chunk?.type !== "chunk") throw new Error("Missing catalog entry chunk");
  return chunk.code;
}

describe("production locale catalog packing", () => {
  it("retains every shipped message while reducing the raw and gzipped payloads", async () => {
    const plain = await bundleCatalogs([]);
    const packed = await bundleCatalogs([packLocaleCatalogs()]);
    const original = await importCatalogs(plain);
    const unpacked = await importCatalogs(packed);
    for (const key of ["STRINGS", "PARTIAL_CATALOGS"]) {
      expect(JSON.stringify(unpacked[key]), key).toBe(JSON.stringify(original[key]));
    }
    expect(Buffer.byteLength(packed)).toBeLessThan(Buffer.byteLength(plain));
    expect(gzipSync(packed).length).toBeLessThan(gzipSync(plain).length);
  }, 20_000);

  it("preserves partial rows and empty messages for the existing fallback logic", async () => {
    const source = { greeting: "Hello", title: "Title" };
    const partial = { greeting: "", extra: "Keeps the parity check valid" };
    const packed = renderPackedCatalogs({ en: source, "fr-CA": partial }, source);
    const unpacked = await importCatalogs(packed);
    expect(unpacked.en).toEqual(source);
    expect(unpacked["fr-CA"]).toEqual(partial);
    expect(unpacked["fr-CA"]).not.toHaveProperty("title");
  });
});

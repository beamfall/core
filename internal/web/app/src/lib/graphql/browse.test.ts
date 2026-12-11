import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchMediaRow, fetchMediaRows } from "./browse";

// Request-shape tests for the listening row reads (CORE-1635): the plain row
// read sends only media(id), and the positioned read adds the Media's stored
// fields under the same $id and keeps only core's generic ordinals.

interface Recorded {
  query: string;
  variables: Record<string, unknown>;
}

const recorded: Recorded[] = [];
let fields: { name: string; value: string }[] | null = [];
let fieldsByID: Record<string, { name: string; value: string }[] | null> | null = null;
let missingIDs: Set<string> = new Set();

function makeMedia(id: string) {
  if (missingIDs.has(id)) return null;
  return {
    id,
    title: `Track ${id}`,
    durationSeconds: 61,
    mediaClass: "audio",
    credits: [],
  };
}

function resolveGraphQLData(body: Recorded): Record<string, unknown> {
  const withFields = body.query.includes("mediaFields");
  if ("id" in body.variables) {
    const id = String(body.variables.id);
    const media = makeMedia(id);
    const mediaFields = fieldsByID && id in fieldsByID ? fieldsByID[id] : fields;
    return withFields ? { media, mediaFields } : { media };
  }
  const data: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(body.variables)) {
    const match = /^id(\d+)$/.exec(key);
    if (!match) continue;
    const idx = match[1];
    const id = String(value);
    data[`m${idx}`] = makeMedia(id);
    if (withFields) {
      data[`f${idx}`] = fieldsByID && id in fieldsByID ? fieldsByID[id] : fields;
    }
  }
  return data;
}

beforeEach(() => {
  recorded.length = 0;
  fieldsByID = null;
  missingIDs = new Set();
  fields = [
    { name: "sequence", value: "2" },
    { name: "index", value: "7" },
    { name: "title", value: "Track Seven" },
  ];
  vi.stubGlobal(
    "fetch",
    vi.fn((_url: string, init?: RequestInit) => {
      const body = JSON.parse(init?.body as string) as Recorded;
      recorded.push(body);
      const data = resolveGraphQLData(body);
      return Promise.resolve({
        ok: true,
        status: 200,
        json: () => Promise.resolve({ data }),
      } as Response);
    }),
  );
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("listening row reads", () => {
  it("reads only the row unless positions are asked for", async () => {
    const row = await fetchMediaRow("m-1");
    expect(recorded[0].query).not.toContain("mediaFields");
    expect(recorded[0].variables).toEqual({ id: "m-1" });
    expect(row).toEqual(expect.objectContaining({ id: "m-1", title: "Track m-1" }));
    expect(row).not.toHaveProperty("sequence");
  });

  it("reads the stored sequence and index with the row", async () => {
    const single = await fetchMediaRow("m-1", undefined, { positions: true });
    expect(recorded[0].query).toContain("mediaFields(mediaID: $id) { name value }");
    expect(recorded[0].variables).toEqual({ id: "m-1" });
    expect(single).toEqual(expect.objectContaining({ sequence: 2, index: 7 }));

    recorded.length = 0;
    const rows = await fetchMediaRows(["m-1"], undefined, { positions: true });
    expect(recorded[0].query).toContain("f0: mediaFields(mediaID: $id0) { name value }");
    expect(recorded[0].variables).toEqual({ id0: "m-1" });
    expect(rows["m-1"]).toEqual(expect.objectContaining({ sequence: 2, index: 7 }));
  });

  it("leaves out positions that are missing, zero or not numbers", async () => {
    fields = [
      { name: "sequence", value: "0" },
      { name: "index", value: "side" },
    ];
    const row = await fetchMediaRow("m-1", undefined, { positions: true });
    expect(row).not.toHaveProperty("sequence");
    expect(row).not.toHaveProperty("index");
    fields = null;
    expect(await fetchMediaRow("m-1", undefined, { positions: true })).toEqual(
      expect.objectContaining({ id: "m-1" }),
    );
  });

  it("batches 40 ids without positions into 2 requests and returns all 40 rows", async () => {
    const ids = Array.from({ length: 40 }, (_, i) => `m-${i}`);
    const rows = await fetchMediaRows(ids);
    expect(recorded).toHaveLength(2);
    for (const req of recorded) {
      expect(req.query).not.toContain("mediaFields");
    }
    expect(Object.keys(rows)).toHaveLength(40);
    for (const id of ids) {
      expect(rows[id]).toEqual(expect.objectContaining({ id, title: `Track ${id}` }));
      expect(rows[id]).not.toHaveProperty("sequence");
    }
  });

  it("deduplicates ids and omits missing media in batched reads", async () => {
    missingIDs = new Set(["m-2"]);
    const rows = await fetchMediaRows(["m-1", "m-2", "m-1", "m-3", "m-3"]);
    expect(recorded).toHaveLength(1);
    expect(recorded[0].variables).toEqual({ id0: "m-1", id1: "m-2", id2: "m-3" });
    expect(Object.keys(rows).sort()).toEqual(["m-1", "m-3"]);
    expect(rows["m-2"]).toBeUndefined();
  });

  it("requests mediaFields aliases and parses sequence and index per row when positions is true", async () => {
    fieldsByID = {
      "m-1": [
        { name: "sequence", value: "1" },
        { name: "index", value: "3" },
      ],
      "m-2": [
        { name: "sequence", value: "2" },
        { name: "index", value: "0" },
      ],
      "m-3": null,
    };
    const rows = await fetchMediaRows(["m-1", "m-2", "m-3"], undefined, { positions: true });
    expect(recorded).toHaveLength(1);
    expect(recorded[0].query).toContain("m0: media(id: $id0)");
    expect(recorded[0].query).toContain("f0: mediaFields(mediaID: $id0) { name value }");
    expect(recorded[0].query).toContain("m1: media(id: $id1)");
    expect(recorded[0].query).toContain("f1: mediaFields(mediaID: $id1) { name value }");
    expect(recorded[0].query).toContain("m2: media(id: $id2)");
    expect(recorded[0].query).toContain("f2: mediaFields(mediaID: $id2) { name value }");
    expect(rows["m-1"]).toEqual(expect.objectContaining({ id: "m-1", sequence: 1, index: 3 }));
    expect(rows["m-2"]).toEqual(expect.objectContaining({ id: "m-2", sequence: 2 }));
    expect(rows["m-2"]).not.toHaveProperty("index");
    expect(rows["m-3"]).toEqual(expect.objectContaining({ id: "m-3" }));
    expect(rows["m-3"]).not.toHaveProperty("sequence");
    expect(rows["m-3"]).not.toHaveProperty("index");
  });

  it("falls back to per-id reads when a batch rejects with a non-abort error", async () => {
    const ids = Array.from({ length: 23 }, (_, i) => `m-${i}`);
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init?: RequestInit) => {
        const body = JSON.parse(init?.body as string) as Recorded;
        recorded.push(body);
        const values = Object.values(body.variables);
        if (values.includes("m-21")) {
          return Promise.resolve({
            ok: true,
            status: 200,
            json: () => Promise.resolve({ errors: [{ message: "unknown media" }] }),
          } as Response);
        }
        const data = resolveGraphQLData(body);
        return Promise.resolve({
          ok: true,
          status: 200,
          json: () => Promise.resolve({ data }),
        } as Response);
      }),
    );

    const rows = await fetchMediaRows(ids);
    expect(rows["m-21"]).toBeUndefined();
    expect(Object.keys(rows)).toHaveLength(22);
    for (const id of ids) {
      if (id === "m-21") continue;
      expect(rows[id]).toEqual(expect.objectContaining({ id, title: `Track ${id}` }));
    }
    // 1 successful batch for m-0..m-19, 1 failed batch for m-20..m-22, 3 per-id fallbacks
    expect(recorded).toHaveLength(5);
  });

  it("rejects when aborted without falling back to per-id reads", async () => {
    const controller = new AbortController();
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init?: RequestInit) => {
        const body = JSON.parse(init?.body as string) as Recorded;
        recorded.push(body);
        controller.abort();
        return Promise.reject(new DOMException("The operation was aborted.", "AbortError"));
      }),
    );

    await expect(fetchMediaRows(["m-1", "m-2", "m-3"], controller.signal)).rejects.toThrow(
      /aborted/i,
    );
    expect(recorded).toHaveLength(1);
  });
});

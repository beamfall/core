import { afterEach, expect, it, vi } from "vitest";
import { matchedPersonal, personalState } from "./personalState";

afterEach(() => vi.unstubAllGlobals());
it("orders updates after reads and keeps profile data on the guest", async () => {
  const calls: string[] = [];
  const record = {};
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    expect(url).toMatch(/^\/[^/]+\/personal$/);
    const json = JSON.parse(String(init.body));
    expect(json.profile).toBe("p");
    expect(json.revealed).toBe(false);
    expect(String(init.body)).not.toContain("media-private");
    calls.push(json.keys ? "read" : Object.keys(json.patch)[0]);
    return Response.json(json.keys ? [record] : Object.assign(record, json.patch));
  });
  const ctrl = new AbortController();
  const db = personalState("p", false, ctrl.signal);
  const id = "media-private";
  await Promise.all([
    db.load([id, id]),
    db.save(id, { favorite: true }),
    db.save(id, { rating: 6 }),
  ]);
  expect(calls).toEqual(["read", "favorite", "rating"]);
  expect(db.records.get(id)).toEqual({ favorite: true, rating: 6 });
  ctrl.abort();
  expect(db.records.size).toBe(0);
  await expect(db.save(id, { rating: 8 })).rejects.toThrow();
  expect(calls).toHaveLength(3);
});

it("retries a failed edit even when the previous value is cached", async () => {
  const request = vi
    .fn()
    .mockResolvedValueOnce(Response.json([{ rating: 2 }]))
    .mockRejectedValueOnce(Error("offline"))
    .mockResolvedValueOnce(Response.json({ rating: 8 }));
  vi.stubGlobal("fetch", request);
  const db = personalState("p", false);
  await db.load(["key"]);
  await expect(db.save("key", { rating: 8 })).rejects.toThrow("offline");
  expect(db.failed.has("key")).toBe(true);
  await db.retry("key");
  expect(JSON.parse(request.mock.calls[2][1].body).patch).toEqual({ rating: 8 });
  expect(db.records.get("key")?.rating).toBe(8);
  expect(db.failed.size).toBe(0);
});

it("never inherits an owner's progress or watched status", async () => {
  const { viewerCopy } = await import("./personalState");
  const copy = {
    source: "Production",
    libraryTitle: "Books",
    item: { id: "book", title: "Book", engagement: { positionSeconds: 12, completed: true } },
  };
  expect(viewerCopy(copy, {}).item.engagement).toBeUndefined();
  expect(viewerCopy(copy, { watched: false }).item.engagement).toEqual({ completed: false });
});

it.each([true, false])(
  "a played toggle (%s) clears a stale remote resume point",
  async (watched) => {
    const request = vi
      .fn()
      .mockResolvedValueOnce(
        Response.json([
          { engagement: { positionSeconds: 41, durationSeconds: 500, completed: false } },
        ]),
      )
      .mockImplementation(async (_url, init) => Response.json(JSON.parse(init.body).patch));
    vi.stubGlobal("fetch", request);
    const db = personalState("p", false);
    await db.load(["book"]);
    await db.save("book", { watched });
    expect(db.records.get("book")?.engagement).toEqual({
      positionSeconds: watched ? 500 : 0,
      durationSeconds: 500,
      completed: watched,
    });
  },
);

it("discovers off-page playlists, refreshes after edits and clears on profile change", async () => {
  const ctrl = new AbortController();
  const db = personalState("p", false, ctrl.signal);
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    const body = JSON.parse(String(init.body));
    expect(body.includeLists).toBe(true);
    return Response.json(
      body.keys ? { value: [{}], lists: ["Deep"] } : { value: body.patch, lists: ["Deep", "New"] },
    );
  });
  await db.load(["first"]);
  expect(db.lists).toEqual(["Deep"]);
  await db.save("first", { lists: ["New"] });
  expect(db.lists).toEqual(["Deep", "New"]);
  ctrl.abort();
  expect(db.lists).toEqual([]);
});

it("retains guest choices after an authorized local match without overwriting native history", () => {
  const guest = {
    favorite: true,
    watchlisted: true,
    rating: 8,
    lists: ["Friday"],
    watched: true,
    engagement: { completed: true, positionSeconds: 100, durationSeconds: 100 },
  };
  expect(matchedPersonal(guest, { rating: 0 })).toEqual(guest);
  const engagement = { completed: false, positionSeconds: 20, durationSeconds: 100 };
  expect(matchedPersonal(guest, { rating: 4, engagement })).toEqual({
    ...guest,
    rating: 4,
    engagement,
    watched: false,
  });
});

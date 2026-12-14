import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, graphql, setIdentityEpochSignal } from "@/lib/api";
import { playOrder } from "../player/nowPlaying";
import {
  activeRadio,
  deleteSavedStation,
  fetchSavedStations,
  keepDiscoveryTrack,
  libraryOffersStations,
  radioNeedsTopUp,
  recordEarlySkip,
  saveStation,
  saveStationPlaylist,
  serializeTuning,
  startRadio,
  steerActiveRadio,
  stopRadio,
  swapDiscoveryTrack,
  topUpRadio,
} from "./radio";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, graphql: vi.fn() };
});

const candidates = (...ids: string[]) =>
  ids.map((id) => ({ mediaID: id, title: id, explanation: `Why ${id}` }));

const QUEUE_REPLACE_PAYLOAD = {
  errors: [
    {
      message: "queue has items; pass confirmReplace to replace it",
      extensions: { code: "CONFLICT", reason: "QUEUE_REPLACE_UNCONFIRMED" },
    },
  ],
};
const queued = (...ids: string[]) => ids.map((id) => ({ id }));

let epoch: AbortController;

beforeEach(() => {
  epoch = new AbortController();
  setIdentityEpochSignal(epoch.signal);
});

afterEach(() => {
  vi.mocked(graphql).mockReset();
  stopRadio();
  setIdentityEpochSignal(undefined);
});

async function started(...ids: string[]) {
  vi.mocked(graphql)
    .mockResolvedValueOnce({ stationGenerate: { candidates: candidates(...ids), explanation: "" } })
    .mockResolvedValueOnce({ stationStart: queued(...ids) });
  const result = await startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });
  if (result.status !== "started") throw new Error("not started");
  vi.mocked(graphql).mockReset();
  return result.station;
}

describe("radio", () => {
  it("starts with the previewed seed, bound to the starting Profile", async () => {
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("a", "b"), explanation: "" },
      })
      .mockResolvedValueOnce({ stationStart: queued("a", "b") });

    const result = await startRadio({
      profileID: "p1",
      seedKind: "entity",
      seedID: "e1",
      rules: { decades: [1990] },
    });

    expect(result).toMatchObject({ status: "started", firstMediaID: "a" });
    const [, preview] = vi.mocked(graphql).mock.calls[0];
    const [startQuery, start] = vi.mocked(graphql).mock.calls[1];
    expect(startQuery).toContain("stationStart");
    expect(startQuery).toContain("expectedProfileID");
    expect(start).toMatchObject({
      seedKind: "entity",
      seedID: "e1",
      seed: preview?.seed,
      rulesJSON: '{"decades":[1990]}',
      confirmReplace: false,
      expectedProfileID: "p1",
    });
    expect(activeRadio("p1")?.reasons).toEqual({ a: "Why a", b: "Why b" });
    expect(activeRadio("p2")).toBeNull();
  });

  // Review finding P2: play what the server queued, not the preview.
  it("plays and explains only the Media the server queued", async () => {
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("gone", "b", "c"), explanation: "" },
      })
      .mockResolvedValueOnce({ stationStart: queued("b", "c") });

    const result = await startRadio({ profileID: "p1", seedKind: "entity", seedID: "e1" });

    expect(result).toMatchObject({ status: "started", firstMediaID: "b" });
    expect(activeRadio("p1")?.reasons).toEqual({ b: "Why b", c: "Why c" });
  });

  it("asks before replacing a queue that holds the listener's own items", async () => {
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("a"), explanation: "" } })
      .mockRejectedValueOnce(
        new ApiError(
          "queue has items; pass confirmReplace to replace it",
          400,
          QUEUE_REPLACE_PAYLOAD,
        ),
      );

    const result = await startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });

    expect(result).toEqual({ status: "needs-confirm" });
    expect(activeRadio("p1")).toBeNull();
  });

  it("reports an empty Station without touching the queue", async () => {
    vi.mocked(graphql).mockResolvedValueOnce({
      stationGenerate: { candidates: [], explanation: "Nothing matched." },
    });

    const result = await startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });

    expect(result).toEqual({ status: "empty", message: "Nothing matched." });
    expect(graphql).toHaveBeenCalledTimes(1);
  });

  // Review finding P1: titles and reasons never reach storage, and a relock
  // forgets the Station.
  it("keeps the Station in memory and drops it when the identity epoch ends", async () => {
    const setItem = vi.spyOn(Storage.prototype, "setItem");
    await started("a");
    expect(activeRadio("p1")).not.toBeNull();
    expect(setItem).not.toHaveBeenCalled();
    setItem.mockRestore();

    epoch.abort();

    expect(activeRadio("p1")).toBeNull();
  });

  it("tops up with unqueued items, excluding the queue on the server and naming the Profile", async () => {
    const station = await started("a");
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("a", "b", "c", "d"), explanation: "" },
      })
      .mockResolvedValue({ queueAdd: [] });

    const added = await topUpRadio(station, new Set(["a", "b"]));

    expect(added).toBe(2);
    const [, generateVars] = vi.mocked(graphql).mock.calls[0];
    expect(JSON.parse(String(generateVars?.rulesJSON))).toEqual({ excludeQueued: true });
    const adds = vi.mocked(graphql).mock.calls.slice(1);
    expect(adds.map(([, vars]) => vars?.mediaID)).toEqual(["c", "d"]);
    expect(adds.every(([, vars]) => vars?.expectedProfileID === "p1")).toBe(true);
    expect(adds[0][0]).toContain("expectedProfileID");
    expect(activeRadio("p1")?.reasons).toMatchObject({ c: "Why c", d: "Why d" });
  });

  // Review finding P2: a stop while a top-up generates writes nothing.
  it("stops an in-flight top-up before its next queue write", async () => {
    const station = await started("a");
    let release: (value: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockReturnValueOnce(new Promise((resolve) => (release = resolve)))
      .mockResolvedValue({ queueAdd: [] });

    const pending = topUpRadio(station, new Set(["a"]));
    stopRadio();
    release({ stationGenerate: { candidates: candidates("b", "c"), explanation: "" } });

    expect(await pending).toBe(0);
    expect(graphql).toHaveBeenCalledTimes(1);
  });

  it("stops an in-flight top-up when a new Station starts", async () => {
    const station = await started("a");
    let release: (value: unknown) => void = () => {};
    vi.mocked(graphql).mockReturnValueOnce(new Promise((resolve) => (release = resolve)));
    const pending = topUpRadio(station, new Set(["a"]));
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockResolvedValueOnce({ stationStart: queued("x") });
    await startRadio({ profileID: "p1", seedKind: "media", seedID: "m2", confirmReplace: true });
    vi.mocked(graphql).mockResolvedValue({ queueAdd: [] });

    release({ stationGenerate: { candidates: candidates("b"), explanation: "" } });

    expect(await pending).toBe(0);
    const writes = vi.mocked(graphql).mock.calls.filter(([query]) => query.includes("queueAdd"));
    expect(writes).toHaveLength(0);
    expect(activeRadio("p1")?.seedID).toBe("m2");
  });

  // Review round 2, P1: a start overtaken by a relock or Profile switch
  // activates nothing, so its titles never reach the next identity.
  it("cancels a start whose identity epoch ended before the reply", async () => {
    let release: (value: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("a"), explanation: "" } })
      .mockReturnValueOnce(new Promise((resolve) => (release = resolve)));
    const pending = startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));

    epoch.abort();
    const next = new AbortController();
    setIdentityEpochSignal(next.signal);
    release({ stationStart: queued("a") });

    expect(await pending).toEqual({ status: "cancelled" });
    expect(activeRadio("p1")).toBeNull();
  });

  // Review round 2, P2: Stop while a start waits keeps radio stopped.
  it("keeps radio stopped when Stop lands while a start waits", async () => {
    await started("a");
    let release: (value: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockReturnValueOnce(new Promise((resolve) => (release = resolve)));
    const pending = startRadio({ profileID: "p1", seedKind: "media", seedID: "m2" });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    expect(activeRadio("p1")?.seedID).toBe("m1");

    stopRadio();
    release({ stationStart: queued("x") });

    expect(await pending).toEqual({ status: "cancelled" });
    expect(activeRadio("p1")).toBeNull();
  });

  // Review round 4, P2: radio's queue writes run one at a time, so a retune's
  // replace waits for an add already sent and the old Station adds no more.
  it("holds a retune's replace until an add already sent returns", async () => {
    const playing = await started("a");
    let releaseAdd: (value: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("b", "c"), explanation: "" },
      })
      .mockReturnValueOnce(new Promise((resolve) => (releaseAdd = resolve)));
    const topUp = topUpRadio(playing, new Set(["a"]));
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockResolvedValueOnce({ stationStart: queued("x") })
      .mockResolvedValue({ queueAdd: [] });
    const retune = startRadio({
      profileID: "p1",
      seedKind: "media",
      seedID: "m2",
      confirmReplace: true,
    });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(3));
    const queries = () => vi.mocked(graphql).mock.calls.map(([query]) => query);
    expect(queries().some((q) => q.includes("stationStart"))).toBe(false);

    releaseAdd({ queueAdd: [] });

    expect(await retune).toMatchObject({ status: "started" });
    expect(await topUp).toBe(1);
    const writes = queries().filter((q) => q.includes("queueAdd") || q.includes("stationStart"));
    expect(writes.map((q) => (q.includes("stationStart") ? "start" : "add"))).toEqual([
      "add",
      "start",
    ]);
  });

  // Review round 4, P2: a top-up asked for while a retune waits still runs
  // once the server asks to confirm, so a declined retune leaves radio going.
  it("tops up after a retune the server asks to confirm", async () => {
    const playing = await started("a");
    let rejectStart: (reason: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockReturnValueOnce(new Promise((_, fail) => (rejectStart = fail)))
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("b"), explanation: "" } })
      .mockResolvedValue({ queueAdd: [] });
    const retune = startRadio({ profileID: "p1", seedKind: "media", seedID: "m2" });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    const topUp = topUpRadio(playing, new Set(["a"]));

    rejectStart(
      new ApiError(
        "queue has items; pass confirmReplace to replace it",
        400,
        QUEUE_REPLACE_PAYLOAD,
      ),
    );

    expect(await retune).toEqual({ status: "needs-confirm" });
    expect(await topUp).toBe(1);
    expect(activeRadio("p1")?.reasons).toMatchObject({ b: "Why b" });
  });

  // Review round 4, P2: a start overtaken before its write sends none.
  it("sends no queue write for a start a newer one overtook", async () => {
    let releasePreview: (value: unknown) => void = () => {};
    vi.mocked(graphql).mockReturnValueOnce(new Promise((resolve) => (releasePreview = resolve)));
    const first = startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("b"), explanation: "" } })
      .mockResolvedValueOnce({ stationStart: queued("b") });
    await startRadio({ profileID: "p1", seedKind: "media", seedID: "m2", confirmReplace: true });

    releasePreview({ stationGenerate: { candidates: candidates("a"), explanation: "" } });

    expect(await first).toEqual({ status: "cancelled" });
    const starts = vi
      .mocked(graphql)
      .mock.calls.filter(([query]) => query.includes("stationStart"));
    expect(starts).toHaveLength(1);
    expect(activeRadio("p1")?.seedID).toBe("m2");
  });

  // Review round 5-6, P2: a retune whose replace landed starts even when a
  // newer start overtook it, so a declined newer start leaves the queue's Station.
  it("activates a landed retune that a newer start overtook", async () => {
    await started("a");
    let releaseStart: (value: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("b"), explanation: "" } })
      .mockReturnValueOnce(new Promise((resolve) => (releaseStart = resolve)));
    const retune = startRadio({
      profileID: "p1",
      seedKind: "media",
      seedID: "m2",
      confirmReplace: true,
    });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("c"), explanation: "" } })
      .mockRejectedValueOnce(
        new ApiError(
          "queue has items; pass confirmReplace to replace it",
          400,
          QUEUE_REPLACE_PAYLOAD,
        ),
      );
    const newer = startRadio({ profileID: "p1", seedKind: "media", seedID: "m3" });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(3));

    releaseStart({ stationStart: queued("b") });

    expect(await retune).toMatchObject({ status: "started", firstMediaID: "b" });
    expect(await newer).toEqual({ status: "needs-confirm" });
    expect(activeRadio("p1")?.seedID).toBe("m2");
  });

  // Review round 6, P2: once the replace was sent and answered with nothing or
  // an error, the queue may no longer be the old Station's, so it ends.
  it("ends the playing Station when a retune's replace returns empty or fails", async () => {
    await started("a");
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockResolvedValueOnce({ stationStart: [] });
    const empty = await startRadio({ profileID: "p1", seedKind: "media", seedID: "m2" });
    expect(empty).toMatchObject({ status: "empty" });
    expect(activeRadio("p1")).toBeNull();

    await started("a");
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockRejectedValueOnce(new Error("timeout"));
    await expect(
      startRadio({ profileID: "p1", seedKind: "media", seedID: "m2", confirmReplace: true }),
    ).rejects.toThrow("timeout");
    expect(activeRadio("p1")).toBeNull();
  });

  // Review round 2, P2: what earlier builds kept in sessionStorage is cleared.
  it("clears the Station an earlier build left in sessionStorage", async () => {
    sessionStorage.setItem("beamfall.radio", '{"reasons":{"a":"Secret title"}}');
    vi.resetModules();
    await import("./radio");
    expect(sessionStorage.getItem("beamfall.radio")).toBeNull();
  });

  // Review round 3, P1: a retune the server asks to confirm keeps the playing
  // Station, so the tuning and its confirmation stay on screen.
  it("keeps the playing Station while a retune waits for confirmation", async () => {
    await started("a");
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("x"), explanation: "" } })
      .mockRejectedValueOnce(
        new ApiError(
          "queue has items; pass confirmReplace to replace it",
          400,
          QUEUE_REPLACE_PAYLOAD,
        ),
      );

    const result = await startRadio({ profileID: "p1", seedKind: "media", seedID: "m2" });

    expect(result).toEqual({ status: "needs-confirm" });
    expect(activeRadio("p1")?.seedID).toBe("m1");
  });

  // Review round 3, P2: a start overtaken by a newer one never asks to confirm.
  it("cancels rather than asks when a newer start overtook this one", async () => {
    let reject: (reason: unknown) => void = () => {};
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("a"), explanation: "" } })
      .mockReturnValueOnce(new Promise((_, fail) => (reject = fail)));
    const first = startRadio({ profileID: "p1", seedKind: "media", seedID: "m1" });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(2));
    vi.mocked(graphql)
      .mockResolvedValueOnce({ stationGenerate: { candidates: candidates("b"), explanation: "" } })
      .mockResolvedValueOnce({ stationStart: queued("b") });
    const second = startRadio({
      profileID: "p1",
      seedKind: "media",
      seedID: "m2",
      confirmReplace: true,
    });
    await vi.waitFor(() => expect(graphql).toHaveBeenCalledTimes(3));

    reject(
      new ApiError(
        "queue has items; pass confirmReplace to replace it",
        400,
        QUEUE_REPLACE_PAYLOAD,
      ),
    );

    expect(await first).toEqual({ status: "cancelled" });
    expect(await second).toMatchObject({ status: "started" });
    expect(activeRadio("p1")?.seedID).toBe("m2");
  });
});

describe("startRadio refusal detection", () => {
  it("does not treat the old message text without a reason as needs-confirm", async () => {
    const { graphqlErrorHasReason } = await import("@/lib/api");
    expect(
      graphqlErrorHasReason(
        new ApiError("queue has items; pass confirmReplace to replace it", 400),
        "QUEUE_REPLACE_UNCONFIRMED",
      ),
    ).toBe(false);
  });
});

describe("radioNeedsTopUp", () => {
  const rows = queued(...Array.from({ length: 16 }, (_, i) => `m${i}`));
  const always = () => true;
  const inOrder = { shuffle: false, seed: 0, anchor: "" };

  it("counts the playable items after the current one in server order (< 10 triggers)", () => {
    expect(radioNeedsTopUp(rows, "m5", inOrder, always)).toBe(false);
    expect(radioNeedsTopUp(rows, "m6", inOrder, always)).toBe(true);
    expect(radioNeedsTopUp(rows, "m1", inOrder, (row) => row.id < "m3")).toBe(true);
    expect(radioNeedsTopUp(rows, "gone", inOrder, always)).toBe(false);
  });

  // Codex stack 5 review: under shuffle the server order says nothing about
  // what is still to play.
  it("counts in the shuffled order playback follows", () => {
    const serverIndex = (id: string) => rows.findIndex((row) => row.id === id);
    // A seed whose shuffled order puts a late server item second, so the two
    // orders disagree about what is left after it.
    let picked: { modes: typeof inOrder; id: string } | null = null;
    for (let seed = 1; seed < 100 && !picked; seed++) {
      const modes = { shuffle: true, seed, anchor: "m0" };
      const second = playOrder(rows, { ...modes, repeat: "off" })[1]!.id;
      if (serverIndex(second) >= 12) picked = { modes, id: second };
    }
    if (!picked) throw new Error("no seed shuffles a late item early");
    const order = playOrder(rows, { ...picked.modes, repeat: "off" }).map((row) => row.id);
    expect(radioNeedsTopUp(rows, picked.id, inOrder, always)).toBe(true);
    expect(radioNeedsTopUp(rows, picked.id, picked.modes, always)).toBe(false);
    expect(radioNeedsTopUp(rows, order[order.length - 2]!, picked.modes, always)).toBe(true);
  });
});

describe("libraryOffersStations (CORE-3115)", () => {
  const manifest = {
    libraries: [
      { id: "lib-stations", pluginID: "plugin-stations" },
      { id: "lib-plain", pluginID: "plugin-plain" },
      { id: "lib-bare", pluginID: null },
    ],
  };
  const plugins = [
    { id: "plugin-stations", capabilities: ["audio-station", "metadata"] },
    { id: "plugin-plain", capabilities: ["metadata"] },
  ];

  it("reads the audio-station capability of the Library's plugin and fails closed otherwise", () => {
    expect(libraryOffersStations(manifest, plugins, "lib-stations")).toBe(true);
    expect(libraryOffersStations(manifest, plugins, "lib-plain")).toBe(false);
    expect(libraryOffersStations(manifest, plugins, "lib-bare")).toBe(false);
    expect(libraryOffersStations(manifest, plugins, "missing")).toBe(false);
    expect(libraryOffersStations(manifest, plugins, "")).toBe(false);
    expect(libraryOffersStations(manifest, plugins, undefined)).toBe(false);
    expect(libraryOffersStations(manifest, [], "lib-stations")).toBe(false);
    expect(libraryOffersStations(null, plugins, "lib-stations")).toBe(false);
  });
});

describe("Smart Radio tuning, live steering, early skips, and saved stations", () => {
  it("serializes Live Vibe Tuner, multi-seed, Sonic Adventure, and Guest DJ tuning cleanly", () => {
    expect(serializeTuning({})).toBe("");
    expect(
      serializeTuning({ familiarity: "balanced", energy: "balanced", spread: "balanced" }),
    ).toBe("");
    const encoded = JSON.parse(
      serializeTuning({
        familiarity: "discovery",
        energy: "energetic",
        spread: "wild",
        extraSeeds: [
          { kind: "entity", id: "e1" },
          { kind: "entity", id: "e2" },
          { kind: "entity", id: "e3" },
          { kind: "entity", id: "e4" },
        ],
        destinationSeed: { kind: "media", id: "dest-1" },
        guestDJ: "twofer",
        shuffleMode: "discovery",
      }),
    );
    expect(encoded.extraSeeds).toHaveLength(3);
    expect(encoded.destinationSeed).toEqual({ kind: "media", id: "dest-1" });
    expect(encoded.guestDJ).toBe("twofer");
    expect(encoded.shuffleMode).toBe("discovery");
  });

  it("steers upcoming tracks without interrupting current playback and records <20s early skips", async () => {
    const station = await started("a", "b", "c");
    expect(activeRadio("p1")).toBe(station);
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: {
          candidates: candidates("d", "e", "f"),
          explanation: "",
        },
      })
      .mockResolvedValueOnce({ queueRemove: { id: "b" } })
      .mockResolvedValueOnce({ queueRemove: { id: "c" } })
      .mockResolvedValueOnce({ queueAddMany: { currentEntryID: "entry-a" } });

    const ok = await steerActiveRadio(
      station,
      { energy: "chill", preferMediaIDs: ["a"] },
      ["b", "c"],
      "a",
    );
    expect(ok).toBe(true);
    expect(activeRadio("p1")?.tuning?.energy).toBe("chill");
    expect(activeRadio("p1")?.reasons).toMatchObject({ d: "Why d", e: "Why e" });

    // Early skip >= 20s does not trigger negative signal; < 20s does.
    expect(await recordEarlySkip(activeRadio("p1")!, "a", 25, ["d"], "a")).toBe(false);

    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("g", "h"), explanation: "" },
      })
      .mockResolvedValueOnce({ queueRemove: { id: "d" } })
      .mockResolvedValueOnce({ queueAddMany: { currentEntryID: "entry-a" } });
    expect(await recordEarlySkip(activeRadio("p1")!, "x", 8, ["d"], "a")).toBe(true);
    expect(activeRadio("p1")?.tuning?.earlySkipMediaIDs).toContain("x");

    keepDiscoveryTrack(activeRadio("p1")!, "g");
    expect(activeRadio("p1")?.tuning?.preferMediaIDs).toContain("g");

    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationGenerate: { candidates: candidates("i", "j"), explanation: "" },
      })
      .mockResolvedValueOnce({ queueRemove: { id: "g" } })
      .mockResolvedValueOnce({ queueAddMany: { currentEntryID: "entry-a" } });
    expect(await swapDiscoveryTrack(activeRadio("p1")!, "h", ["g"], "a")).toBe(true);
    expect(activeRadio("p1")?.tuning?.avoidMediaIDs).toContain("h");
  });

  it("saves stations, deletes stations, and materializes a station as a playlist", async () => {
    vi.mocked(graphql)
      .mockResolvedValueOnce({
        stationSave: {
          id: "st-1",
          profileID: "p1",
          libraryID: "lib-1",
          name: "Night Mix",
          seedJSON: '{"kind":"preset","id":"time-of-day"}',
          rulesJSON: "{}",
          tuningJSON: '{"energy":"chill"}',
        },
      })
      .mockResolvedValueOnce({
        stations: [{ id: "st-1", profileID: "p1", libraryID: "lib-1", name: "Night Mix" }],
      })
      .mockResolvedValueOnce({ stationDelete: { id: "st-1" } })
      .mockResolvedValueOnce({ createCollection: { id: "col-9", name: "My Mix" } })
      .mockResolvedValueOnce({ addCollectionMedia: { id: "col-9", memberCount: 2 } });

    const saved = await saveStation({
      libraryID: "lib-1",
      name: "Night Mix",
      seedKind: "preset",
      seedID: "time-of-day",
      tuning: { energy: "chill" },
    });
    expect(saved.id).toBe("st-1");
    expect(await fetchSavedStations("lib-1")).toHaveLength(1);
    await deleteSavedStation("st-1");
    const colID = await saveStationPlaylist("lib-1", "My Mix", ["m1", "m2", "m1"]);
    expect(colID).toBe("col-9");
  });
});

import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ApiError, graphql, setExpectedProfile } from "@/lib/api";
import { fetchSourceItems, reportPlayback } from "@/lib/graphql/viewer";
import { peerParts } from "../player/partTimeline";
import { seekFromControls } from "../player/viewerSeek";
import {
  drainHistory,
  followPlayback,
  matchingCard,
  matchKey,
  matchPage,
  useMatchingCard,
} from "./circleHistory";

vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  graphql: vi.fn(),
}));
vi.mock("@/lib/graphql/viewer", () => ({ fetchSourceItems: vi.fn(), reportPlayback: vi.fn() }));
vi.mock("../actions/engagementSync", () => ({ notifyEngagementChanged: vi.fn() }));
const id = "media-sha256-0123456789abcdef1";
const item = { id, kind: "media", title: "Test", mediaClass: "video", libraryID: "remote" };
const choice = { source: "Production", item };
const members = [
  { id: "remote", source: "Production", pluginID: "demo", title: "Peer" },
  { id: "home", source: "Development", pluginID: "demo", title: "Local" },
];
const card = {
  ...item,
  libraryID: "home",
  engagement: { positionSeconds: 95, durationSeconds: 300 },
};
function video() {
  const v = document.createElement("video");
  Object.defineProperty(v, "duration", { value: 300 });
  return v;
}
beforeEach(() => {
  setExpectedProfile("first");
  vi.mocked(reportPlayback).mockResolvedValue({ mediaID: id });
});
afterEach(() => {
  setExpectedProfile();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});
it("requires an unlocked exact content match in a compatible library", async () => {
  const signal = new AbortController().signal;
  vi.mocked(graphql)
    .mockResolvedValueOnce({ media: { ...card, locked: true } })
    .mockResolvedValueOnce({ media: { ...card, libraryID: "other" } })
    .mockResolvedValue({ media: card });
  expect(await matchingCard(choice, members, signal)).toBeUndefined();
  expect(await matchingCard(choice, members, signal)).toBeUndefined();
  expect(fetchSourceItems).not.toHaveBeenCalled();
  vi.mocked(fetchSourceItems).mockResolvedValue([{ ...card, id: "other" }, card]);
  expect(await matchingCard(choice, members, signal)).toEqual(card);
  expect(
    await matchingCard({ ...choice, item: { ...item, id: "provisional" } }, members, signal),
  ).toBeUndefined();
});
it.each([
  [undefined, 65],
  [0, 0],
  [92, 92],
])(
  "resumes from guest history only when native history is absent (%s)",
  (positionSeconds, expected) => {
    const v = video();
    const stop = followPlayback(
      v,
      choice,
      { positionSeconds: 11 },
      {
        ...card,
        engagement:
          positionSeconds === undefined ? undefined : { positionSeconds, durationSeconds: 300 },
      },
      vi.fn(),
      vi.fn(),
      { positionSeconds: 65, durationSeconds: 300 },
    );
    v.dispatchEvent(new Event("loadedmetadata"));
    expect(v.currentTime).toBe(expected);
    stop();
  },
);

it("seeks to local progress, drains the peer pause, and resumes another copy at that point", async () => {
  const v = video(),
    changed = vi.fn(),
    failed = vi.fn();
  const stop = followPlayback(v, choice, { positionSeconds: 2 }, card, changed, failed);
  v.dispatchEvent(new Event("loadedmetadata"));
  expect(v.currentTime).toBe(95);
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 145;
  v.dispatchEvent(new Event("pause"));
  stop();
  await drainHistory(id);
  expect(reportPlayback).toHaveBeenCalledWith(
    expect.objectContaining({
      mediaID: id,
      positionSeconds: 145,
      durationSeconds: 300,
      paused: true,
    }),
  );
  const second = video();
  const finish = followPlayback(
    second,
    choice,
    {},
    { ...card, engagement: changed.mock.lastCall?.[0] },
    changed,
    failed,
  );
  second.dispatchEvent(new Event("loadedmetadata"));
  expect(second.currentTime).toBe(145);
  second.dispatchEvent(new Event("playing"));
  second.dispatchEvent(new Event("ended"));
  finish();
  await drainHistory(id);
  expect(reportPlayback).toHaveBeenLastCalledWith(
    expect.objectContaining({ finished: true, positionSeconds: 300 }),
  );
  expect(failed).not.toHaveBeenCalled();
});
it("records the close position after replay in the same player", async () => {
  const v = video();
  const save = vi.fn().mockResolvedValue(undefined);
  const close = followPlayback(
    v,
    choice,
    { durationSeconds: 300 },
    undefined,
    vi.fn(),
    vi.fn(),
    undefined,
    save,
  );
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 300;
  v.dispatchEvent(new Event("ended"));
  v.dispatchEvent(new Event("pause"));
  expect(save).toHaveBeenCalledTimes(1);
  expect(save).toHaveBeenCalledWith(expect.objectContaining({ completed: true }));
  v.currentTime = 0;
  v.dispatchEvent(new Event("playing"));
  Object.defineProperty(v, "seeking", { value: true });
  seekFromControls(v, 60);
  close();
  await drainHistory(id);
  expect(save).toHaveBeenLastCalledWith({
    positionSeconds: 60,
    durationSeconds: 300,
    completed: false,
  });
});
it("never writes before playback or after a profile change", () => {
  const v = video(),
    stop = followPlayback(v, choice, {}, card, vi.fn(), vi.fn());
  v.currentTime = 101;
  v.dispatchEvent(new Event("pause"));
  v.dispatchEvent(new Event("playing"));
  setExpectedProfile("second");
  stop();
  expect(reportPlayback).not.toHaveBeenCalled();
});
it("routes unmatched history to the authorized owner and accepts a source handoff", async () => {
  const read = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", read);
  const v = video(),
    stop = followPlayback(
      v,
      choice,
      { durationSeconds: 300, stopKey: "handle", positionSeconds: 32 },
      undefined,
      vi.fn(),
      vi.fn(),
      { positionSeconds: 52 },
    );
  v.dispatchEvent(new Event("loadedmetadata"));
  expect(v.currentTime).toBe(52);
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 64;
  stop();
  await drainHistory(id);
  expect(read.mock.calls[0][0]).toBe("/circles/progress/" + id);
  expect(JSON.parse(read.mock.calls[0][1].body)).toMatchObject({
    key: "handle",
    positionSeconds: 64,
  });
  expect(reportPlayback).not.toHaveBeenCalled();
});
it.each([true, false])("honors the audio plugin resume policy %s", async (resumableAudio) => {
  const v = video(),
    changed = vi.fn();
  const stop = followPlayback(
    v,
    { ...choice, item: { ...item, mediaClass: "audio" } },
    { resumableAudio },
    card,
    changed,
    vi.fn(),
  );
  v.dispatchEvent(new Event("loadedmetadata"));
  expect(v.currentTime).toBe(resumableAudio ? 95 : 0);
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 120;
  stop();
  await drainHistory(id);
  expect(changed).toHaveBeenCalledTimes(resumableAudio ? 1 : 0);
});

it("allows a local provisional file to keep native controls only for its actual library", async () => {
  const signal = new AbortController().signal;
  const entry = { ...card, id: "media-sample1-aabbddeeff0123456" };
  vi.mocked(graphql).mockResolvedValue({ media: entry });
  vi.mocked(fetchSourceItems).mockResolvedValue([entry]);
  const home = { source: "Development", item: entry };
  expect(await matchingCard(home, members, signal)).toEqual(entry);
  expect(
    await matchingCard(
      { ...home, source: "Production", item: { ...entry, libraryID: "remote" } },
      members,
      signal,
    ),
  ).toBeUndefined();
  const wrong = [...members, { ...members[1], id: "other" }];
  expect(
    await matchingCard({ ...home, item: { ...entry, libraryID: "other" } }, wrong, signal),
  ).toBeUndefined();
});

vi.mock("@/lib/circleDirectory", async (original) => ({
  ...(await original<typeof import("@/lib/circleDirectory")>()),
  useDirectory: () => ({ members, loading: false }),
}));
it("waits for matching before offering guest writes, including on selection changes", async () => {
  vi.mocked(graphql).mockResolvedValueOnce({ media: card }).mockResolvedValueOnce({ media: null });
  vi.mocked(fetchSourceItems).mockResolvedValueOnce([card]);
  const { result, rerender, unmount } = renderHook(useMatchingCard, { initialProps: choice });
  expect(result.current.resolving).toBe(true);
  await waitFor(() => expect(result.current).toEqual({ card, resolving: false }));
  rerender({ ...choice, item: { ...item, id: "media-sha256-aaaaaaaaaaaaaaaa" } });
  expect(result.current.resolving).toBe(true);
  await waitFor(() => expect(result.current).toEqual({ card: undefined, resolving: false }));
  unmount();
});

it("keeps failed lookups distinct from guest records and retries the same selection", async () => {
  vi.mocked(graphql).mockRejectedValueOnce(Error("offline")).mockResolvedValueOnce({ media: card });
  vi.mocked(fetchSourceItems).mockResolvedValueOnce([card]);
  const { result, unmount } = renderHook(useMatchingCard, { initialProps: choice });
  await waitFor(() => expect(result.current.retry).toBeTypeOf("function"));
  act(() => result.current.retry?.());
  expect(result.current.resolving).toBe(true);
  await waitFor(() => expect(result.current.card).toEqual(card));
  expect(result.current.retry).toBeUndefined();
  unmount();
});

it.each(["matched", "guest", "owner"])(
  "closes a %s stream at the latest explicit seek before seeked",
  async (mode) => {
    const v = video(),
      save = vi.fn().mockResolvedValue(undefined),
      changed = vi.fn();
    const send = vi.fn().mockResolvedValue({ ok: true });
    vi.stubGlobal("fetch", send);
    const close = followPlayback(
      v,
      choice,
      { durationSeconds: 300, stopKey: "handle" },
      mode === "matched" ? card : undefined,
      changed,
      vi.fn(),
      undefined,
      mode === "guest" ? save : undefined,
    );
    v.dispatchEvent(new Event("playing"));
    Object.defineProperty(v, "seeking", { value: true });
    seekFromControls(v, 95);
    seekFromControls(v, 42.8);
    v.dispatchEvent(new Event("pause"));
    expect(changed).not.toHaveBeenCalled();
    close();
    await drainHistory(id);
    expect(changed).toHaveBeenCalledWith({
      positionSeconds: 42,
      completed: false,
      durationSeconds: 300,
    });
    if (mode === "guest")
      expect(save).toHaveBeenCalledWith(expect.objectContaining({ positionSeconds: 42 }));
    if (mode === "matched")
      expect(reportPlayback).toHaveBeenCalledWith(
        expect.objectContaining({ positionSeconds: 42, paused: true, finished: false }),
      );
    if (mode === "owner")
      expect(JSON.parse(send.mock.calls[0][1].body)).toMatchObject({
        positionSeconds: 42,
        paused: true,
        finished: false,
      });
  },
);

it.each(["automatic", "inactive", "profile", "error", "settled"])(
  "does not save an obsolete or unsafe target (%s)",
  async (reason) => {
    const v = video(),
      changed = vi.fn();
    const close = followPlayback(v, choice, {}, card, changed, vi.fn());
    if (reason !== "inactive") v.dispatchEvent(new Event("playing"));
    Object.defineProperty(v, "seeking", { value: true, configurable: true });
    if (reason !== "automatic") seekFromControls(v, 75);
    if (reason === "profile") setExpectedProfile("second");
    if (reason === "error") {
      Object.defineProperty(v, "seeking", { value: false });
      Object.defineProperty(v, "error", { value: { code: 3 } });
    }
    if (reason === "settled") {
      Object.defineProperty(v, "seeking", { value: false });
      v.dispatchEvent(new Event("seeked"));
      v.currentTime = 90;
    }
    close();
    await drainHistory(id);
    if (reason === "settled")
      expect(changed).toHaveBeenCalledWith(expect.objectContaining({ positionSeconds: 90 }));
    else expect(changed).not.toHaveBeenCalled();
  },
);

it("clears a saved position when a paused seek to zero settles just before close", async () => {
  const v = video(),
    changed = vi.fn();
  const close = followPlayback(v, choice, {}, card, changed, vi.fn());
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 60;
  v.dispatchEvent(new Event("pause"));
  seekFromControls(v, 0);
  v.dispatchEvent(new Event("seeked"));
  close();
  await drainHistory(id);
  expect(changed).toHaveBeenLastCalledWith({
    positionSeconds: 0,
    durationSeconds: 300,
    completed: false,
  });
});

it("finds the exact authorized card beyond a page of duplicate titles", async () => {
  const signal = new AbortController().signal;
  vi.mocked(graphql).mockResolvedValueOnce({ media: card });
  vi.mocked(fetchSourceItems).mockImplementation(async ({ offset, limit }) =>
    offset === 0 ? Array.from({ length: limit }, (_, i) => ({ ...card, id: "other" + i })) : [card],
  );
  expect(await matchingCard(choice, members, signal)).toEqual(card);
  expect(fetchSourceItems).toHaveBeenCalledTimes(2);
  expect(vi.mocked(fetchSourceItems).mock.calls[1][0].offset).toBe(
    vi.mocked(fetchSourceItems).mock.calls[0][0].limit,
  );
});

it("isolates absent IDs in a batch without treating an outage as a guest match", async () => {
  const missing = { ...choice, item: { ...item, id: "media-sha256-aaaaaaaaaaaaaaaa" } };
  const signal = new AbortController().signal;
  vi.mocked(graphql)
    .mockRejectedValueOnce(new ApiError("unknown media", 200))
    .mockImplementation(async (_, args) => {
      if (args?.id === id) return { media: card };
      throw new ApiError("unknown media", 200);
    });
  vi.mocked(fetchSourceItems).mockResolvedValue([card]);
  const found = await matchPage([choice, missing], members, signal, false);
  expect(found.get(matchKey(choice))?.card).toEqual(card);
  expect(found.has(matchKey(missing))).toBe(false);
  vi.mocked(graphql).mockRejectedValueOnce(Error("offline"));
  await expect(matchPage([choice], members, signal, false)).rejects.toThrow("offline");
});

it.each([0, 75])("honors an explicit peer chapter at %i over matched progress", (seconds) => {
  const v = video();
  const stop = followPlayback(v, choice, {}, card, vi.fn(), vi.fn(), undefined, undefined, seconds);
  v.dispatchEvent(new Event("loadedmetadata"));
  expect(v.currentTime).toBe(seconds);
  stop();
});

it.each([52, -10])(
  "advances a peer book and commits a clamped seek to %i on close",
  async (target) => {
    const v = video();
    v.play = vi.fn().mockResolvedValue(undefined);
    const changed = vi.fn();
    const next = vi.fn();
    const parts = peerParts(
      v,
      {
        durationSeconds: 300,
        parts: [
          { url: "/first", startSeconds: 0, durationSeconds: 100 },
          { url: "/last", startSeconds: 100, durationSeconds: 200 },
        ],
      },
      new AbortController().signal,
      vi.fn(),
      next,
    );
    const stop = followPlayback(
      v,
      { ...choice, item: { ...item, mediaClass: "audio" } },
      { resumableAudio: true, durationSeconds: 300 },
      card,
      changed,
      vi.fn(),
      undefined,
      undefined,
      undefined,
      parts,
    );
    v.dispatchEvent(new Event("loadedmetadata"));
    expect(v.currentTime).toBe(95);
    v.dispatchEvent(new Event("playing"));
    v.dispatchEvent(new Event("ended"));
    expect(v.src).toMatch(/last$/);
    expect(next).not.toHaveBeenCalled();
    expect(changed).not.toHaveBeenCalled();
    v.dispatchEvent(new Event("loadedmetadata"));
    v.dispatchEvent(new Event("playing"));
    v.currentTime = 13;
    v.dispatchEvent(new Event("pause"));
    expect(changed).toHaveBeenLastCalledWith(
      expect.objectContaining({ positionSeconds: 113, completed: false }),
    );
    seekFromControls(v, target, parts);
    expect(v.src).toMatch(/first$/);
    stop();
    await drainHistory(id);
    expect(changed).toHaveBeenLastCalledWith(
      expect.objectContaining({ positionSeconds: Math.max(0, target), completed: false }),
    );
    parts.advance();
    parts.advance();
    expect(next).toHaveBeenCalledOnce();
  },
);

it.each([true, false])(
  "saves presented time on close during automatic seek (paused %s)",
  async (paused) => {
    const v = video(),
      changed = vi.fn();
    const close = followPlayback(v, choice, {}, card, changed, vi.fn());
    Object.defineProperty(v, "paused", { value: false });
    v.dispatchEvent(new Event("playing"));
    for (const time of [30, 40]) {
      v.currentTime = time;
      v.dispatchEvent(new Event("timeupdate"));
    }
    Object.defineProperty(v, "seeking", { value: true });
    v.currentTime = 200;
    if (paused) {
      v.dispatchEvent(new Event("pause"));
      expect(changed).toHaveBeenLastCalledWith(expect.objectContaining({ positionSeconds: 40 }));
    }
    close();
    expect(changed).toHaveBeenLastCalledWith(expect.objectContaining({ positionSeconds: 40 }));
    await drainHistory(id);
  },
);

it("keeps presented time on pause and commits an explicit pending target on close", async () => {
  const v = video(),
    changed = vi.fn();
  const close = followPlayback(v, choice, {}, card, changed, vi.fn());
  Object.defineProperty(v, "paused", { value: false });
  v.dispatchEvent(new Event("playing"));
  v.currentTime = 40;
  v.dispatchEvent(new Event("timeupdate"));
  Object.defineProperty(v, "seeking", { value: true });
  seekFromControls(v, 80);
  v.dispatchEvent(new Event("pause"));
  expect(changed).toHaveBeenLastCalledWith(expect.objectContaining({ positionSeconds: 40 }));
  close();
  await drainHistory(id);
  expect(changed).toHaveBeenLastCalledWith(expect.objectContaining({ positionSeconds: 80 }));
});

it("does not complete a whole book from a primary-only stream", () => {
  const v = video(),
    changed = vi.fn();
  const close = followPlayback(
    v,
    choice,
    { primaryOnly: true, durationSeconds: 300 },
    card,
    changed,
    vi.fn(),
  );
  v.dispatchEvent(new Event("playing"));
  v.dispatchEvent(new Event("ended"));
  close();
  expect(changed).not.toHaveBeenCalled();
  expect(reportPlayback).not.toHaveBeenCalled();
});
